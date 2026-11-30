// Restore an evicted collection checkout through OpenClaw's native
// worktrees.restore under the admitted request's own identity (#494).
//
// A session action cannot dispatch Gateway methods, and the `openclaw
// worktrees restore` CLI authenticates with whatever credential the gateway
// host's CLI holds, not the person's. So restoration is a plugin Gateway
// method that requires operator.admin and dispatches through the SDK, which
// refuses synthetic clients; the host checks the caller's own scopes again.
import { existsSync, lstatSync, readdirSync } from "node:fs";
import path from "node:path";

export const RESTORE_METHOD = "wtc.checkout.restore";

const nativeDispatch = async (...args) => (await import("openclaw/plugin-sdk/gateway-method-runtime")).dispatchGatewayMethod(...args);
const probeNativeDispatch = async () => typeof (await import("openclaw/plugin-sdk/gateway-method-runtime")).dispatchGatewayMethod === "function";

const UNAVAILABLE = "This gateway cannot restore checkouts from Collection";
const text = (error) => [error?.code, error?.details?.code, error?.details?.reason, error?.message ?? error].filter(Boolean).join(" ");

// Something other than the checkout stands at its recorded path, such as a
// build cache a running dev server wrote after eviction. The native restore
// refuses such a destination without touching it or the snapshot.
const occupied = (destination, what) => ({ kind: "occupied", message: `The restore destination ${destination ? `${destination} ` : ""}${what}; nothing changed and the saved snapshot is preserved. Move it aside, then restore again` });

// Whether anything, even a dangling symbolic link, is at the path.
const exists = (p) => { try { lstatSync(p); return true; } catch { return false; } };

// Why the native restore would refuse the destination's contents, or null to
// leave the destination to it: a missing path or an empty directory, and a
// present checkout (.git), which the caller reports itself. Mirrors the native
// check on contents: a non-empty directory is occupied, and anything that is
// not itself a directory (lstat, so a symbolic link too) is refused. The native
// check also refuses a path git still lists as a worktree, even when empty;
// only it can see that, and reconciliation reports it. A path that cannot be
// inspected is left to the native restore to judge.
function occupant(destination) {
  let stat, names;
  try { stat = lstatSync(destination); } catch { return null; }
  if (!stat.isDirectory()) return "is not a directory";
  try { names = readdirSync(destination); } catch { return null; }
  return names.length && !names.includes(".git") ? "is not empty and holds no checkout" : null;
}

// The cause of a failed native call, in words for the person. Whether anything
// changed is not decided here: the caller uses refusedBeforeEffects or reads
// the native record back. The occupied message says nothing changed, so it is
// returned only for an error raised before dispatch, a refusal before effects,
// or a record read back that shows the checkout still evicted.
export function classifyRestoreFailure(error, destination) {
  const t = text(error);
  if (/unknown method|method not found|METHOD_NOT_FOUND|dispatch is reserved|Cannot find (?:module|package)|ERR_MODULE_NOT_FOUND|ERR_PACKAGE_PATH_NOT_EXPORTED/i.test(t))
    return { kind: "capability", message: `${UNAVAILABLE}: update OpenClaw and the taba plugin together, or restore it from OpenClaw's Worktrees settings` };
  if (/MISSING_SCOPE|missing scope|FORBIDDEN|not authorized|permission denied/i.test(t))
    return { kind: "permission", message: "Permission denied: restoring a checkout requires gateway admin permission" };
  if (/unauthori[sz]ed|AUTH_|authenticat|requires an authenticated plugin request scope|ECONNREFUSED|connect failed/i.test(t))
    return { kind: "authentication", message: "Gateway authentication failed; reconnect and refresh before restoring" };
  // Before the snapshot case: the occupied refusal says the snapshot was preserved.
  if (/destination is occupied/i.test(t)) return occupied(destination, "is occupied");
  if (/destination is not a directory/i.test(t)) return occupied(destination, "is not a directory");
  if (/not restorable|snapshot/i.test(t))
    return { kind: "snapshot", message: "The saved snapshot is no longer available; the checkout was not restored" };
  return { kind: "unknown", message: "Native restore did not confirm a result" };
}

// Failures that prove the native operation never started, so nothing changed.
// Anything else is reconciled by reading the native record back.
export function refusedBeforeEffects(error) {
  const code = String(error?.details?.code ?? ""), message = String(error?.message ?? "");
  // Structured host refusals before the method handler runs.
  if (error?.details?.mutationAccepted === false || code === "MISSING_SCOPE" || code.startsWith("AUTH_")) return true;
  // Loading the dispatcher module failed, before any dispatch.
  if (error?.code === "ERR_MODULE_NOT_FOUND" || error?.code === "ERR_PACKAGE_PATH_NOT_EXPORTED") return true;
  // These carry no structured code, so they are matched by the exact leading
  // text the host uses: the router's unknown-method reply, and the SDK's two
  // refusals to dispatch outside an authenticated plugin request.
  if (error?.code === "INVALID_REQUEST" && /^unknown method: /.test(message)) return true;
  return error?.code === undefined && /^(?:Gateway method dispatch is reserved|In-process gateway dispatch requires an authenticated plugin request scope)/.test(message);
}

const sanitize = (error) => String(error?.message ?? error ?? "").replace(/\s+/g, " ").trim().slice(-600);

export function registerCheckoutRestore(api, { collectionOf, collectionIdentity, getSessionEntry, worktreeOf, worktreeRecovery, run, onSettled = () => {}, dispatch = nativeDispatch, probe = probeNativeDispatch }) {
  // Execution capability, separate from whether a snapshot is recorded.
  let capability = typeof api.registerGatewayMethod === "function"
    ? { state: "unknown" } : { state: "unavailable", reason: `${UNAVAILABLE}: this OpenClaw has no plugin Gateway methods` };
  if (capability.state === "unknown") {
    Promise.resolve().then(probe).then(
      (ok) => { capability = ok ? { state: "available" } : { state: "unavailable", reason: `${UNAVAILABLE}: the native dispatcher is missing` }; },
      () => { capability = { state: "unavailable", reason: `${UNAVAILABLE}: the native dispatcher is missing` }; });
  }
  const restoring = new Set();
  const native = async (method, params, options) => {
    const res = await dispatch(method, params, { expectFinal: true, ...options });
    if (!res?.ok) throw Object.assign(new Error(res?.error?.message ?? `${method} failed`), { code: res?.error?.code, details: res?.error?.details });
    return res.payload;
  };
  const records = async () => {
    const out = await native("worktrees.list", {}, { timeoutMs: 30000 });
    if (!Array.isArray(out?.worktrees)) throw Error("Native worktree records unavailable");
    return out.worktrees;
  };
  // Read-only check that the recorded snapshot still resolves in its
  // repository: true it does, false it does not, null the check could not run
  // (the native restore then decides).
  const snapshotPresent = async (record) => {
    if (!record?.snapshotRef || !record.repoRoot) return false;
    const r = await run(["git", "-C", record.repoRoot, "rev-parse", "--verify", "--quiet", `${record.snapshotRef}^{commit}`], { timeoutMs: 10000 }).catch(() => null);
    return r ? r.code === 0 : null;
  };

  // Validates everything the person saw before anything is dispatched.
  async function restore(params, assertCurrent) {
    const { agentId, sessionKey, ownerSessionKey, key } = params ?? {};
    if (typeof sessionKey !== "string" || !sessionKey || typeof agentId !== "string" || !agentId || typeof ownerSessionKey !== "string" || typeof key !== "string")
      return { status: "refused", kind: "invalid", message: "A collection checkout and recovery key are required", mutation: "none" };
    const { children } = await collectionOf(agentId, sessionKey);
    const { collectionName, task } = collectionIdentity(children);
    const child = children.find(c => c.sessionKey === ownerSessionKey && collectionName(c.entry) === task);
    if (!child?.entry.worktree?.id) return { status: "refused", kind: "changed", message: "The checkout is no longer in this collection", mutation: "none" };
    const entry = child.entry, id = entry.worktree.id, destination = worktreeOf(entry);
    if (restoring.has(id)) return { status: "refused", kind: "busy", message: "This checkout is already being restored", mutation: "none" };
    restoring.add(id);
    try {
      if (existsSync(path.join(destination, ".git"))) return { status: "refused", kind: "changed", message: "The checkout is already present; refresh the collection", mutation: "none" };
      let before;
      try { before = await records(); } catch (error) { return { status: "failed", ...classifyRestoreFailure(error), mutation: "none", detail: sanitize(error) }; }
      const current = worktreeRecovery(entry, ownerSessionKey, before);
      if (current.state !== "restorable" || current.key !== key) return { status: "refused", kind: "changed", message: "Recovery changed; refresh the collection before restoring", mutation: "none" };
      const fresh = await getSessionEntry({ agentId, sessionKey: ownerSessionKey });
      if (!fresh || fresh.parentSessionKey !== entry.parentSessionKey || fresh.worktree?.id !== id || worktreeOf(fresh) !== destination || fresh.worktree?.repoRoot !== entry.worktree.repoRoot || fresh.worktree?.branch !== entry.worktree.branch)
        return { status: "refused", kind: "changed", message: "The checkout owner changed; refresh before restoring", mutation: "none" };
      if (fresh.hasActiveRun || fresh.hasActiveSubagentRun || fresh.activeRunIds?.length) return { status: "refused", kind: "busy", message: "Wait for this checkout's active run to finish before restoring", mutation: "none" };
      const record = before.find(r => r.id === id);
      if (await snapshotPresent(record) === false) return { status: "failed", kind: "snapshot", message: "The saved snapshot is no longer available; the checkout was not restored", mutation: "none" };
      const blocked = occupant(destination);
      if (blocked) return { status: "refused", ...occupied(destination, blocked), mutation: "none" };
      assertCurrent();
      let restored, failure;
      try { restored = await native("worktrees.restore", { id }, { timeoutMs: 300000 }); } catch (error) { failure = error; }
      const verified = (r) => r && r.id === id && r.path === destination && r.ownerId === ownerSessionKey && r.branch === entry.worktree.branch && r.removedAt == null && existsSync(path.join(destination, ".git"));
      if (!failure) return verified(restored)
        ? { status: "restored", message: "Checkout restored from its saved snapshot", mutation: "applied" }
        : { status: "failed", kind: "unknown", message: "Native restore returned an unexpected result; inspect the checkout before retrying", mutation: "unknown" };
      const classified = classifyRestoreFailure(failure, destination);
      // A refusal before effects changed nothing; anything else is reconciled
      // against what the native service now records, and never replayed.
      if (refusedBeforeEffects(failure)) return { status: "failed", ...classified, mutation: "none", detail: sanitize(failure) };
      let after;
      try { after = (await records()).find(r => r.id === id); } catch { after = undefined; }
      if (verified(after)) return { status: "restored", message: "Checkout restored from its saved snapshot (confirmed after an unclear reply)", mutation: "applied", detail: sanitize(failure) };
      // A destination the native service refused as occupied is still there, so
      // it does not by itself mean the restore did something: the record read
      // back decides, as it does for an absent destination. That includes an
      // empty directory, which the native check refuses when git still lists
      // it as a worktree.
      const refusedOccupied = classified.kind === "occupied" && exists(destination) && !existsSync(path.join(destination, ".git"));
      if (after && Number.isFinite(after.removedAt) && after.snapshotRef && (refusedOccupied || !existsSync(destination))) {
        const present = await snapshotPresent(after);
        if (present === false) return { status: "failed", kind: "snapshot", message: "The saved snapshot is no longer available; the checkout was not restored", mutation: "none", detail: sanitize(failure) };
        if (refusedOccupied) return { status: "failed", ...classified, mutation: "none", detail: sanitize(failure) };
        // The snapshot was not shown to be missing, whatever the native text says.
        return { status: "failed", kind: "unknown", message: "Native restore failed; the checkout is still evicted and its snapshot is recorded", mutation: "none", detail: sanitize(failure) };
      }
      return { status: "failed", kind: "unknown", message: "Restore outcome unknown; inspect the checkout and refresh before retrying", mutation: "unknown", detail: sanitize(failure) };
    } finally { restoring.delete(id); onSettled(); }
  }

  if (capability.state !== "unavailable") {
    api.registerGatewayMethod(RESTORE_METHOD, async ({ params = {}, respond, sessionAccessAuthority }) => {
      const assertCurrent = () => sessionAccessAuthority?.assertCurrent?.();
      try {
        assertCurrent();
        respond(true, await restore(params, assertCurrent));
      } catch (error) {
        // restore() handles every failure after dispatch itself: this one came first.
        respond(true, { status: "failed", ...classifyRestoreFailure(error), mutation: "none", detail: sanitize(error) });
      }
    // Admin only. OpenClaw admits session-scoped plugin methods (sessionAccess)
    // only at operator.write, so membership is checked here instead.
    }, { scope: "operator.admin", profileAccess: "required" });
  }
  return { restore, capability: () => capability };
}
