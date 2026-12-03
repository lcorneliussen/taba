package taba

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/gitref"
)

// statusRepoReadError is a failed read of one worktree. Error keeps the path
// and Git error for callers that log it; a status report shows only the fixed
// phase label, through statusUnreadableRepo.
type statusRepoReadError struct {
	path, phase string
	err         error
}

func (e *statusRepoReadError) Error() string { return e.path + " " + e.phase + ": " + e.err.Error() }
func (e *statusRepoReadError) Unwrap() error { return e.err }

// statusCountUnknownReason explains a failed ahead or behind count that
// leaves the count unknown rather than failing the row: HEAD is on a branch
// with no commit yet, or ref names no commit. It returns "" for any other
// failure, including a HEAD that does not resolve for another reason and a
// canceled read, which is not evidence of either.
func statusCountUnknownReason(ctx context.Context, t catchUpTarget, ref gitref.Ref) string {
	if ctx.Err() != nil {
		return ""
	}
	if _, err := statusGitContext(ctx, t.path, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		if statusHeadUnborn(ctx, t.path) {
			return "HEAD has no commits yet"
		}
		return ""
	}
	if !statusRefMissing(ctx, t.path, ref) {
		return ""
	}
	missing := ref.Short() + " does not resolve: "
	if remote, ok := statusRefRemote(ref); ok {
		// An owner whose remote has no fetched branch at all has not been
		// pushed to or fetched; nothing about its base setting is wrong yet.
		if fetched, err := statusGitContext(ctx, t.path, "for-each-ref", "--count=1", "--format=%(refname)", gitref.RemotePrefix(remote)); err == nil && fetched == "" {
			return missing + remote + " has no fetched branches yet; push or fetch it"
		}
	}
	set := "`" + branding.Text("{{command}}") + " repo base set " + filepath.Base(t.path) + " <ref>`"
	if t.managed {
		return missing + "check default_ref or " + set
	}
	return missing + "set a base with " + set
}

// statusHeadUnborn reports a HEAD that names a local branch which does not
// exist yet, as after init or switch --orphan. A failed probe of that branch
// is not evidence that it is absent.
func statusHeadUnborn(ctx context.Context, worktree string) bool {
	name, err := statusGitContext(ctx, worktree, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return false
	}
	branch, err := gitref.Parse(name)
	if err != nil || !branch.IsLocalBranch() {
		return false
	}
	// for-each-ref also lists refs below the name (refs/heads/x/y for
	// refs/heads/x), so only an exact line means the branch exists.
	found, err := statusGitContext(ctx, worktree, "for-each-ref", "--format=%(refname)", branch.String())
	if err != nil {
		return false
	}
	for _, line := range strings.Split(found, "\n") {
		if line == branch.String() {
			return false
		}
	}
	return true
}

// statusRefRemote is the remote a remote-tracking ref belongs to. A local
// branch, a tag and any other ref have none.
func statusRefRemote(ref gitref.Ref) (string, bool) {
	branch := ref.Branch()
	if branch == "" || ref.IsLocalBranch() {
		return "", false
	}
	remote := strings.TrimSuffix(ref.Short(), "/"+branch)
	return remote, remote != "" && remote != ref.Short()
}

// statusUnreadableRepo is the row kept for a worktree that could not be read:
// its identity and base from the inventory, every Git fact unknown.
func statusUnreadableRepo(t catchUpTarget, err error) StatusRepo {
	diagnostic := "worktree could not be read"
	var read *statusRepoReadError
	if errors.As(err, &read) {
		diagnostic += " (" + read.phase + ")"
	}
	return StatusRepo{Collection: t.collection, Dir: filepath.Base(t.path), Repo: t.repo, Worktree: t.path,
		RenamedTo: t.renamed, ComparisonRef: t.ref.Short(), DevelopmentBase: t.developmentBase, baseRef: t.ref,
		BranchKind: "unknown", BranchDisplay: "?", Tree: "?",
		AheadUnknown: true, BehindUnknown: true, Unreadable: true, Diagnostic: diagnostic}
}
