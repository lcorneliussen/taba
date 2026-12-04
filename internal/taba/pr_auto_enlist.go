package taba

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"taba.sh/taba/internal/gitref"
)

// Automatic enlistment: an ordinary status pass or catch-up of this
// collection that finds an open or draft PR for a branch checked out here adds
// it to the collection's PR file, with the URL and title the forge reports.
// It settles only what this collection evidently owns. Anything else is held
// back with a reason, and the manual `pr enlist` command stays the fallback:
//
//   - the forge must confirm, live, that the PR is open or draft and that its
//     head is this branch;
//   - no other worktree of the repository may have the branch checked out;
//   - no other collection in the workspace may have enlisted the PR, and a
//     sibling whose enlistment cannot be read holds it back too.
//
// Callers decide when writing is allowed: never in a standalone checkout, a
// workspace sweep, a preview or a dry run.

// autoEnlistResult is the outcome of one automatic enlistment: the record now
// enlisted for the PR, whether this call wrote it, or the hold that left the PR
// for the manual command.
type autoEnlistResult struct {
	Record  PRRecord
	Written bool
	Hold    string
}

// autoEnlistBranchPR enlists PR number of the repository named repoName,
// checked out at dir on branch, unless ownership is not evidently this
// collection's. A record already present for the PR is returned as is, without
// a forge read or rewriting the file.
func (c *Context) autoEnlistBranchPR(ctx context.Context, repoName, dir, branch, forge, slug, number string) (autoEnlistResult, error) {
	held := func(hold string) (autoEnlistResult, error) { return autoEnlistResult{Hold: hold}, nil }
	if c.Standalone || c.statusSweep {
		return held("this view does not enlist")
	}
	key, valid := statusPRInventoryKey(forge, slug, number)
	if !valid || dir == "" || branch == "" || ValidatePRIdentity(repoName, number) != nil {
		return held("its forge identity cannot be verified")
	}
	// Local checks first: an existing entry or a lasting ambiguity needs no
	// live PR read on later passes (the open-PR list that found the PR is read
	// before this). The lock below settles races with writers.
	if records, err := c.ListPRs(); err == nil {
		if claimed, _ := c.prRecordsClaim(records, repoName, dir, key, number); claimed != nil {
			return autoEnlistResult{Record: *claimed}, nil
		}
	}
	if hold := c.autoEnlistOtherWorktree(ctx, dir, branch); hold != "" {
		return held(hold)
	}
	if hold := c.autoEnlistSiblingClaim(ctx, repoName, dir, key, number); hold != "" {
		return held(hold)
	}
	// The live read shares status's forge budget and cooldown: a refused
	// allowance dispatches nothing, and the next pass tries again.
	var head prForgeHead
	_, _, refused, err := statusWithForgeAdmissionContext(ctx, StatusRefreshBackground, forge, nil, func() ([]byte, error) {
		var lookupErr error
		head, lookupErr = enlistForgeLookup(statusProfileKind(ctx, statusCallPR), forge, slug, number)
		return nil, lookupErr
	})
	if err != nil && refused.reason != "" {
		return held("forge reads are paused; a later pass tries again")
	}
	head.Branch, head.URL, head.Title = cleanPRField(head.Branch), cleanPRField(head.URL), cleanPRField(head.Title)
	if err != nil || head.Branch == "" {
		return held("its state could not be confirmed with " + forge)
	}
	if head.State != "OPEN" && head.State != "DRAFT" {
		return held("it is not open on " + forge)
	}
	if !c.enlistBranchIsHead(dir, branch, head.Branch) {
		return held("its head branch is not " + branch)
	}
	result := autoEnlistResult{Record: PRRecord{Repo: repoName, Number: number, Branch: branch, URL: prURLForStatus(forge, slug, number), Title: head.Title}}
	// Prefer the forge's own link when it names the same pull request.
	if urlSlug, urlForge, err := statusParsePRURL(head.URL, number); err == nil {
		if same, ok := statusPRInventoryKey(urlForge, urlSlug, number); ok && same == key {
			result.Record.URL = head.URL
		}
	}
	err = c.withPRLock(func() error {
		records, err := c.ListPRs()
		if err != nil {
			return err
		}
		switch claimed, unverifiable := c.prRecordsClaim(records, repoName, dir, key, number); {
		case claimed != nil:
			result.Record = *claimed
			return nil
		case unverifiable:
			result = autoEnlistResult{Hold: "an enlisted entry with the same number cannot be verified"}
			return nil
		}
		if err := c.rewritePRsLocked(result.Record.Repo, result.Record.Number, &result.Record); err != nil {
			return err
		}
		records, err = c.ListPRs()
		if err != nil {
			return err
		}
		if claimed, _ := c.prRecordsClaim(records, repoName, dir, key, number); claimed != nil {
			result.Record, result.Written = *claimed, true
			return nil
		}
		return fmt.Errorf("enlisted PR was not present after writing")
	})
	if err != nil {
		return autoEnlistResult{}, err
	}
	return result, nil
}

// prRecordsClaim finds the record among records that names the PR with
// inventory key. unverifiable reports a record with the same number whose
// repository is named like this one (by repository or directory name) and whose
// forge identity cannot be read: it may be this PR.
func (c *Context) prRecordsClaim(records []PRRecord, repoName, dir, key, number string) (claimed *PRRecord, unverifiable bool) {
	for i, record := range records {
		if record.Number != number {
			continue
		}
		slug, forge, err := c.statusReadOnlyPRForge(c.prRepositories(record.Repo), record)
		other, ok := statusPRInventoryKey(forge, slug, number)
		if err != nil || !ok {
			if record.Repo == repoName || record.Repo == dir {
				unverifiable = true
			}
			continue
		}
		if other == key {
			return &records[i], false
		}
	}
	return nil, unverifiable
}

// autoEnlistOtherWorktree names another worktree of this repository's shared
// owner with branch checked out. Git normally refuses a branch in two worktrees,
// but a forced checkout can do it, and then ownership is ambiguous.
func (c *Context) autoEnlistOtherWorktree(ctx context.Context, dir, branch string) string {
	path := filepath.Join(c.Collection, dir)
	self, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "its checkout cannot be read"
	}
	out, err := gitOutputContext(ctx, "-C", path, "worktree", "list", "--porcelain")
	if err != nil {
		return "the repository's worktrees cannot be listed"
	}
	want := "branch " + gitref.LocalBranch(branch).String()
	for _, block := range strings.Split(strings.TrimSpace(out), "\n\n") {
		worktree, checkedOut, prunable := "", false, false
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "worktree "):
				worktree = strings.TrimPrefix(line, "worktree ")
			case line == want:
				checkedOut = true
			case line == "prunable" || strings.HasPrefix(line, "prunable "):
				prunable = true
			}
		}
		if !checkedOut || prunable || worktree == "" {
			continue
		}
		if real, err := filepath.EvalSymlinks(worktree); err == nil && real == self {
			continue
		}
		return "branch " + branch + " is also checked out in " + c.autoEnlistPlace(worktree)
	}
	return ""
}

// autoEnlistPlace names a worktree by its collection when it is in this
// workspace, without printing paths outside it.
func (c *Context) autoEnlistPlace(path string) string {
	workspace, err := filepath.EvalSymlinks(c.Workspace)
	if c.Workspace != "" && err == nil {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			path = real
		}
		if rel, err := filepath.Rel(workspace, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return "collection " + runtimeTextSafe(strings.Split(filepath.ToSlash(rel), "/")[0])
		}
	}
	return "another worktree"
}

// autoEnlistSiblingClaim names another collection in the workspace that has
// enlisted the PR, or that cannot be checked. Sibling collections are only
// read.
func (c *Context) autoEnlistSiblingClaim(ctx context.Context, repoName, dir, key, number string) string {
	if c.Workspace == "" {
		return ""
	}
	collections, err := c.WorkspaceSweepCollections()
	if err != nil {
		return "the workspace's other collections cannot be listed"
	}
	for _, other := range collections {
		if sameCanonicalPath(other, c.Collection) {
			continue
		}
		name := "collection " + runtimeTextSafe(filepath.Base(other))
		sibling, err := OpenCollectionContext(ctx, other)
		if err != nil {
			// A collection that cannot be opened holds nothing it could
			// enlist, unless a PR file is there to say otherwise.
			for _, file := range []string{".wtc-prs", ".taba-prs"} {
				if _, statErr := os.Lstat(filepath.Join(other, file)); statErr == nil || !os.IsNotExist(statErr) {
					return name + " cannot be checked for this PR"
				}
			}
			continue
		}
		records, err := sibling.ListPRs()
		if err != nil {
			return name + " cannot be checked for this PR"
		}
		claimed, unverifiable := sibling.prRecordsClaim(records, repoName, dir, key, number)
		if claimed != nil {
			return "it is enlisted in " + name
		}
		if unverifiable {
			return name + " has an entry with the same number that cannot be verified"
		}
	}
	return ""
}
