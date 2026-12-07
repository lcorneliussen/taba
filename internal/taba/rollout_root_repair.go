package taba

import (
	"os"
	"path/filepath"

	"taba.sh/taba/internal/envcompat"
)

// rolloutRootRepairRefused is the reason a rollout keeps when a generated
// control root cannot be repaired from the receiving policy as it stands.
const rolloutRootRepairRefused = "generated-root repair refused; preview `env setup --repair-generated-roots --dry-run` in that collection after reviewing receiving policy"

// rolloutRepairGeneratedRoot handles one collection that could not be opened
// because its generated .env.collection names a control root the receiving
// policy rejects. The rollout repairs it only when the repair is unambiguous:
//
//   - the receiving policy resolves exactly one root (its [secrets].root, or
//     the owner's .config default) and the generated root is not that root;
//   - every generated root alias names the same old root;
//   - the user-local .env.collection.local agrees with the policy, since it is
//     never rewritten here;
//   - the collection's agent is idle when the sweep is idle-only (except
//     the invoking collection, whose agent is the one running the sweep).
//
// A stale local env and a busy, blocked or unknown agent are needs-owner rows;
// every other case keeps the failed refusal row ordinary catch-up writes. A
// dry run records `would repair control root <old> → <new>` and writes
// nothing. A real run rewrites the generated file through
// RepairGeneratedEnvironment, which runs no hooks and reads no secret, records
// `repaired-root`, re-renders the generated env from the reopened collection
// without hooks, and returns that collection for the caller to sweep as usual.
// It returns nil whenever the caller should not sweep the collection.
func (c *Context) rolloutRepairGeneratedRoot(report *CatchUpReport, name string, opt CatchUpOptions) *Context {
	refuse := func(reason string) *Context {
		report.add("collection", name, "", "failed", catchUpOpenFailurePrefix+reason, "", "", "")
		return nil
	}
	collection := filepath.Join(c.Workspace, name)
	location, err := DiscoverLocationContext(c.resourceContext(), collection)
	if err != nil || location.Collection == "" || !sameCanonicalPath(location.Collection, collection) {
		return refuse(unreadableGeneratedRoot)
	}
	// Resolve policy and the local env first, skipping the stale generated file;
	// its old root is read below.
	// The policy grammar names one root, so a successful resolution is the
	// single allowed root; a local env naming another root fails here.
	scope, err := (ReceivingContext{Project: location.Project, Collection: location.Collection}).resolveEnvironment(false, false)
	if err != nil {
		reason := collectionOpenFailure(err)
		if reason == unreadableLocalRoot {
			// User-local configuration is the owner's to change.
			report.add("collection", name, "", "needs-owner", catchUpOpenFailurePrefix+reason, "", "", "")
			return nil
		}
		return refuse(reason)
	}
	old, ok := generatedControlRoot(location.Collection)
	if !ok {
		return refuse(unreadableGeneratedRoot)
	}
	if resolved, err := canonicalPath(old); err == nil && resolved == scope.Root {
		// The old root is still the allowed one; something else is wrong.
		return refuse(unreadableGeneratedRoot)
	}
	// As in the sweep's own busy check, the invoking collection's agent is the
	// one running this sweep. (CatchUp has already validated its root, so it
	// never needs this repair.)
	if opt.IdleOnly && name != filepath.Base(c.Collection) {
		var panes CatchUpPanes = herdrCatchUpPanes{session: catchUpSession(c)}
		if opt.Panes != nil {
			panes = opt.Panes
		}
		status, err := panes.AgentBusy(name)
		if err != nil {
			status = "unknown: " + err.Error()
		}
		if status != "" {
			report.add("collection", name, "control-root", "needs-owner", "agent "+status+"; idle-only leaves its generated control root unrepaired", "", "", "")
			return nil
		}
	}
	change := runtimeTextSafe(old) + " → " + runtimeTextSafe(scope.Root)
	result, err := RepairGeneratedEnvironment(location.Collection, opt.DryRun)
	if err != nil {
		return refuse(rolloutRootRepairRefused)
	}
	if opt.DryRun {
		report.add("collection", name, "control-root", "planned", "would repair control root "+change+"; the rest of this collection's rollout runs after the repair", "", "", "")
		return nil
	}
	if !result.Changed {
		return refuse(unreadableGeneratedRoot)
	}
	report.add("collection", name, "control-root", "repaired-root", "repaired control root "+change, "", "", "")
	target, err := OpenCollectionContext(c.resourceContext(), location.Collection)
	if err != nil {
		return refuse(collectionOpenFailure(err))
	}
	// The minimal repair omits provider identity hints (GH_CONFIG_DIR,
	// JIRA_CONFIG_FILE, TWG_SITE). Render the generated env now, without
	// hooks, so they return even when this collection's env stage never runs,
	// for example because its harness is dirty or its fetch fails.
	data, err := target.RenderEnv()
	if err == nil {
		err = target.WriteEnv(data)
	}
	if err != nil {
		report.add("collection", name, "control-root", "needs-owner", "control root repaired but provider identity hints were not regenerated; run `env setup` in that collection", "", "", "")
	}
	return target
}

// generatedControlRoot returns the one control root a generated environment
// names under any root alias. It reports false when the file is unreadable,
// names none, or names different roots under different aliases.
func generatedControlRoot(collection string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(collection, ".env.collection"))
	if err != nil {
		return "", false
	}
	values := envcompat.Assignments(data)
	root := ""
	for _, alias := range rootAliases {
		value := values[alias]
		if value == "" {
			continue
		}
		if root != "" && root != value {
			return "", false
		}
		root = value
	}
	return root, root != ""
}
