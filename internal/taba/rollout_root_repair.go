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
//   - the collection's agent is idle when the sweep is idle-only.
//
// Anything else keeps the refusal row ordinary catch-up writes, except that a
// stale local env is needs-owner: only its owner may change it. A dry run
// records `would repair control root <old> → <new>` and writes nothing; a
// real run rewrites the generated file through RepairGeneratedEnvironment,
// which runs no hooks and reads no secret, records `repaired-root`, and
// returns true so the caller reopens the collection and sweeps it as usual.
func (c *Context) rolloutRepairGeneratedRoot(report *CatchUpReport, name string, opt CatchUpOptions) bool {
	refuse := func(reason string) bool {
		report.add("collection", name, "", "failed", catchUpOpenFailurePrefix+reason, "", "", "")
		return false
	}
	collection := filepath.Join(c.Workspace, name)
	location, err := DiscoverLocationContext(c.resourceContext(), collection)
	if err != nil || location.Collection == "" || !sameCanonicalPath(location.Collection, collection) {
		return refuse(unreadableGeneratedRoot)
	}
	// Policy and the local env are checked, the stale generated file is not.
	// The policy grammar names one root, so a successful resolution is the
	// single allowed root; a local env naming another root fails here.
	scope, err := (ReceivingContext{Project: location.Project, Collection: location.Collection}).resolveEnvironment(false, false)
	if err != nil {
		reason := collectionOpenFailure(err)
		if reason == unreadableLocalRoot {
			// User-local configuration is the owner's to change.
			report.add("collection", name, "", "needs-owner", catchUpOpenFailurePrefix+reason, "", "", "")
			return false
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
			return false
		}
	}
	change := runtimeTextSafe(old) + " → " + runtimeTextSafe(scope.Root)
	result, err := RepairGeneratedEnvironment(location.Collection, opt.DryRun)
	if err != nil {
		return refuse(rolloutRootRepairRefused)
	}
	if opt.DryRun {
		report.add("collection", name, "control-root", "planned", "would repair control root "+change+"; the rest of this collection's rollout runs after the repair", "", "", "")
		return false
	}
	if !result.Changed {
		return refuse(unreadableGeneratedRoot)
	}
	report.add("collection", name, "control-root", "repaired-root", "repaired control root "+change, "", "", "")
	return true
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
