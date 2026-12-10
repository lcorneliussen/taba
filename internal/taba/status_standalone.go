package taba

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"taba.sh/taba/internal/gitref"
)

// A standalone context is status's view of one ordinary Git checkout outside
// every collection: a collection of one repository whose folder is the
// checkout itself. It feeds the same status collectors and renderers as a
// collection, with these differences:
//
//   - the repository is the context's own folder, not a subfolder of it;
//   - the checkout stays as it was: status fetches nothing into it and writes
//     no snapshot, watcher lease, PR registry or lock there, records no
//     merges and moves no branch;
//   - it reads what is already there: a PR registry, service declarations and
//     runner state show up when present;
//   - collection steps (catch-up, retire, branch returns, build hooks) and
//     next-step actions are left out, since they act on a collection.
//
// It has no harness and no receiving scope, so anything that needs one
// refuses as it would for an unreadable collection.

// StatusStandaloneLabel follows a standalone checkout's name in status
// headers; Markdown adds StatusStandaloneNote.
const (
	StatusStandaloneLabel = "standalone repository"
	StatusStandaloneNote  = StatusStandaloneLabel + ", not a worktree collection"
	StatusAdHocLabel      = "ad-hoc"
	StatusAdHocNote       = "ad-hoc collection, not a member of a project"
)

// StatusOutsideCollection reports whether discovery from start would end
// uninitialized: no project, collection, retired or legacy collection marker
// at start or above it. It only looks for markers, so it is cheap enough to
// run before the live view starts; anything it cannot read is left to full
// discovery, which reports it.
func StatusOutsideCollection(start string) bool {
	dir, err := canonicalPath(start)
	if err != nil {
		return false
	}
	for {
		if RetiredFolder(dir) || descriptorPresent(dir, ProjectDescriptorFile) || descriptorPresent(dir, CollectionDescriptorFile) {
			return false
		}
		if present, err := legacyCollectionMarker(dir); err != nil || present {
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return true
		}
		dir = parent
	}
}

// StatusGitCheckoutLikely reports, from the file system alone, whether start
// may lie in a Git work tree: a .git entry at start or above it, an entry it
// cannot inspect, or Git's own environment naming a repository. It runs no
// Git, so the live view can decide before its first paint whether to open the
// checkout itself (#455); OpenStandaloneContext still decides what it is.
func StatusGitCheckoutLikely(start string) bool {
	if os.Getenv("GIT_DIR") != "" || os.Getenv("GIT_WORK_TREE") != "" {
		return true
	}
	dir, err := filepath.Abs(start)
	if err != nil {
		return false
	}
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// OpenStandaloneContext opens the Git checkout containing start as a
// standalone status context. ok is false, with no error, when start is inside
// a collection or outside every Git work tree.
func OpenStandaloneContext(ctx context.Context, start string) (c *Context, ok bool, err error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if !StatusOutsideCollection(start) {
		return nil, false, nil
	}
	top, err := gitOutputContext(ctx, "-C", start, "rev-parse", "--show-toplevel")
	if err != nil || top == "" || !filepath.IsAbs(top) {
		return nil, false, ctx.Err()
	}
	root, err := canonicalPath(top)
	if err != nil {
		return nil, false, err
	}
	// The checkout's own folder must not be a collection either.
	if !StatusOutsideCollection(root) {
		return nil, false, nil
	}
	// An absent path: the ad-hoc config folder is a collection marker, which
	// the check above found missing. Nothing is read from or written to it.
	harness, err := collectionDirectoryInput(root, "config")
	if err != nil {
		return nil, false, err
	}
	remote, _ := gitOutputContext(ctx, "-C", root, "remote", "get-url", "origin")
	repo := Repo{Name: filepath.Base(root), Remote: remote}
	c = &Context{readCtx: ctx, Collection: root, Workspace: filepath.Dir(root), Harness: harness,
		Registry: Registry{SchemaVersion: 1, Repos: []Repo{repo}}, AdHoc: true, Standalone: true}
	return c, true, ctx.Err()
}

// reopenStatusContext re-reads the receiver at an observation boundary: the
// collection, or the standalone checkout, which must still be one.
func (c *Context) reopenStatusContext(ctx context.Context) (*Context, error) {
	if !c.Standalone {
		return OpenCollectionContext(ctx, c.Collection)
	}
	fresh, ok, err := OpenStandaloneContext(ctx, c.Collection)
	if err != nil {
		return nil, err
	}
	if !ok || !sameCanonicalPath(fresh.Collection, c.Collection) {
		return nil, fmt.Errorf("%s is no longer a standalone Git checkout", filepath.Base(c.Collection))
	}
	return fresh, nil
}

// standaloneInventory is the one target of a standalone context: the checkout.
// As for any row, ↓ counts against the development tip from
// statusStandaloneTip, and ↑ against the branch's upstream when it tracks one,
// else that tip. The target is unmanaged: no registry entry promises its tip
// exists, so a tip that does not resolve leaves the counts unknown.
func (c *Context) standaloneInventory(report CatchUpReport) (CatchUpReport, []catchUpTarget, error) {
	ctx := c.resourceContext()
	root := c.Collection
	owner, err := gitOutputContext(ctx, "-C", root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		if ctx.Err() != nil {
			return report, nil, ctx.Err()
		}
		return report, nil, fmt.Errorf("%s: cannot find its Git directory", filepath.Base(root))
	}
	remotes, remoteErr := gitOutputContext(ctx, "--git-dir="+owner, "remote")
	t := catchUpTarget{collection: filepath.Base(root), path: root, repo: c.Registry.Repos[0].Name, owner: owner,
		noRemote: remoteErr == nil && remotes == ""}
	t.ref = statusStandaloneTip(ctx, t)
	return report, []catchUpTarget{t}, nil
}

// statusStandaloneTip is the development tip a standalone checkout is
// compared with: origin's default branch, else origin/main or origin/master;
// without any remote, the local main or master. A tip that does not resolve
// leaves the counts unknown rather than failing.
func statusStandaloneTip(ctx context.Context, t catchUpTarget) gitref.Ref {
	if head, err := statusGitContext(ctx, t.path, "symbolic-ref", "--quiet", gitref.RemoteBranch("origin", "HEAD").String()); err == nil {
		if ref, err := gitref.Parse(head); err == nil && strings.HasPrefix(ref.String(), gitref.RemotePrefix("origin")) {
			return ref
		}
	}
	for _, branch := range []string{"main", "master"} {
		if ref := catchUpLocalRef(t, gitref.RemoteBranch("origin", branch)); !statusRefMissing(ctx, t.path, ref) {
			return ref
		}
	}
	return catchUpLocalRef(t, gitref.RemoteBranch("origin", "main"))
}

// statusStandaloneRows drops what only a collection can act on: next steps
// and their choices run collection commands or skills, and a not-enlisted PR's
// enlist command would write a PR registry into the checkout.
func statusStandaloneRows(snapshot *StatusSnapshot) {
	for i := range snapshot.Repos {
		snapshot.Repos[i].Next, snapshot.Repos[i].Choices = nil, nil
	}
	for i := range snapshot.PRs {
		if snapshot.PRs[i].NotEnlisted {
			snapshot.PRs[i].EnlistCommand = ""
			snapshot.PRs[i].DisplayTitle = snapshot.PRs[i].Title
		}
	}
	snapshot.PRsEmptyHint = false
	snapshot.Retirement = nil
}
