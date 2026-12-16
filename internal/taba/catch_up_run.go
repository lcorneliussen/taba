package taba

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/forgecli"
	"taba.sh/taba/internal/gitref"
)

type catchUpPR struct {
	state, mergeCommit, head, base string
	// branch, when set, is the local branch these facts were read for.
	// Reconciliation refuses a worktree that has moved to another branch.
	branch        string
	lookupFailure string
}

func catchUpGit(path string, args ...string) (string, error) {
	return gitOutput(append([]string{"-C", path}, args...)...)
}

func catchUpGitOK(path string, args ...string) bool {
	_, err := catchUpGit(path, args...)
	return err == nil
}

func (c *Context) catchUpDefaultRef(t catchUpTarget) (gitref.Ref, error) {
	target, err := OpenCollection(filepath.Join(c.Workspace, t.collection))
	if err != nil {
		return gitref.Ref{}, err
	}
	if _, err := target.Repository(t.repo); err != nil {
		base, err := target.RepositoryBase(filepath.Base(t.path), true)
		if err != nil {
			return catchUpLocalRef(t, gitref.RemoteBranch("origin", "main")), nil
		}
		return catchUpLocalRef(t, unmanagedDevelopmentRef(base)), nil
	}
	base, err := target.RepositoryBase(t.repo)
	if err != nil {
		return gitref.Ref{}, err
	}
	ref, err := gitref.Parse(base.EffectiveRef)
	return catchUpLocalRef(t, ref), err
}

// catchUpOriginRepo is the registry entry whose remote a shared owner should
// follow. Ad-hoc collections and unmanaged siblings are left alone.
func (c *Context) catchUpOriginRepo(t catchUpTarget) (Repo, bool) {
	if !t.managed {
		return Repo{}, false
	}
	target, err := OpenCollection(filepath.Join(c.Workspace, t.collection))
	if err != nil || target.AdHoc {
		return Repo{}, false
	}
	repo, err := target.Repository(t.repo)
	return repo, err == nil
}

// catchUpFetch fetches origin into an owner and reduces a failure to git's
// own cause line, which says why the configured remote cannot be reached.
func catchUpFetch(owner string) error {
	out, err := exec.Command("git", "--git-dir="+owner, "fetch", "--prune", "origin").CombinedOutput()
	if err == nil {
		return nil
	}
	first := ""
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "fatal:") || strings.HasPrefix(line, "error:") {
			return errors.New(line)
		}
		if first == "" {
			first = line
		}
	}
	if first != "" {
		return errors.New(first)
	}
	return err
}

// catchUpForgeTimeout bounds one forge CLI call, as status bounds its own.
var catchUpForgeTimeout = 30 * time.Second

// catchUpJSON runs the gh CLI for catch-up. A stalled gh fails the lookup,
// which leaves the branch untouched, instead of blocking a sweep or status
// refresh. Bitbucket reads are bounded the same way by catchUpClientRun.
func catchUpJSON(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), catchUpForgeTimeout)
	defer cancel()
	cmd := forgecli.CommandContext(ctx, args[0], args[1:]...)
	cmd.WaitDelay = 200 * time.Millisecond
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s timed out after %s", args[0], catchUpForgeTimeout)
	}
	return out, err
}

// catchUpClientRun runs one migrated forge client read under the same bound
// as catchUpJSON.
func catchUpClientRun(env []string, args ...string) ([]byte, error) {
	return bitbucketCommand(catchUpForgeTimeout, env, args...)
}

func catchUpForge(remote string) (string, string) {
	remote = normalizeCatchUpRemote(remote)
	for _, host := range []string{"github.com", "bitbucket.org"} {
		if strings.HasPrefix(remote, host+"/") {
			slug := strings.TrimPrefix(remote, host+"/")
			if strings.Count(slug, "/") == 1 {
				return slug, host
			}
		}
	}
	return "", ""
}

func catchUpValidPRState(state string) bool {
	switch state {
	case "OPEN", "DRAFT", "MERGED", "CLOSED", "DECLINED", "SUPERSEDED":
		return true
	}
	return false
}

func catchUpRefForPR(worktree string, defaultRef gitref.Ref, pr catchUpPR) (gitref.Ref, error) {
	if pr.state != "OPEN" && pr.state != "DRAFT" {
		return defaultRef, nil
	}
	if pr.base == "" || !catchUpGitOK(worktree, "check-ref-format", "--branch", pr.base) {
		return gitref.Ref{}, fmt.Errorf("open PR merge target unavailable or invalid")
	}
	return gitref.RemoteBranch("origin", pr.base), nil
}

var catchUpLookupAuthStatus = regexp.MustCompile(`(?i)\b(?:HTTP(?:/[0-9.]+)?[ \t]+|status(?: code)?[ :=\t]+)(?:401|403)\b`)

// Lookup diagnostics use fixed cause categories instead of echoing forge stderr,
// response bodies or remote URLs: each can carry credentials or terminal controls.
func catchUpLookupCause(err error) string {
	if errors.Is(err, exec.ErrNotFound) {
		return "forge CLI not installed; install it and retry"
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		detail := exit.Stderr
		if len(detail) > 8192 {
			detail = detail[:8192]
		}
		text := strings.ToLower(string(detail))
		if catchUpLookupAuthStatus.MatchString(text) {
			return "authentication or authorization failed; check CLI login and repository access, then retry"
		}
		for _, marker := range []string{"unauthorized", "forbidden", "authentication", "not logged", "auth login"} {
			if strings.Contains(text, marker) {
				return "authentication or authorization failed; check CLI login and repository access, then retry"
			}
		}
		for _, marker := range []string{"could not resolve host", "no such host", "connection refused", "connection reset", "dial tcp", "tls handshake", "tls:", "timeout", "timed out", "network is unreachable"} {
			if strings.Contains(text, marker) {
				return "transport failure; check network connectivity and retry"
			}
		}
		return fmt.Sprintf("forge CLI exited with status %d; inspect the operation locally and retry", exit.ExitCode())
	}
	if strings.Contains(err.Error(), "timed out after") {
		return "forge lookup timed out; check connectivity and retry"
	}
	return "forge command could not run; check CLI installation and local configuration, then retry"
}

func catchUpLookupLabel(value string) string {
	if len(value) > 160 {
		value = value[:160] + "..."
	}
	return strconv.QuoteToASCII(value)
}

func catchUpLookupUnavailable(operation, cause string) catchUpPR {
	return catchUpPR{state: "UNKNOWN", lookupFailure: operation + ": " + cause}
}

func (c *Context) catchUpPRState(t catchUpTarget, branch string) catchUpPR {
	target, err := OpenCollection(filepath.Join(c.Workspace, t.collection))
	if err != nil {
		return catchUpLookupUnavailable("open target collection", "collection unavailable; inspect its local configuration and retry")
	}
	records, err := target.ListPRs()
	if err != nil {
		return catchUpLookupUnavailable("read enlisted PR records", "records unavailable; inspect local PR enlistment and retry")
	}
	selected := []PRRecord{}
	repos := target.prRepositories()
	for _, record := range records {
		if record.Branch != branch {
			continue
		}
		match, err := repos.matchesDir(record.Repo, filepath.Base(t.path))
		if err != nil {
			return catchUpLookupUnavailable("resolve enlisted PR repository", "repository identity unavailable; inspect local registry and PR enlistment, then retry")
		}
		if match {
			selected = append(selected, record)
		}
	}
	remote, err := catchUpGit(t.path, "remote", "get-url", "origin")
	if err != nil {
		return catchUpLookupUnavailable("git remote get-url origin", "origin unavailable; inspect repository remote configuration and retry")
	}
	slug, forge := catchUpForge(remote)
	if forge == "" {
		return catchUpLookupUnavailable("identify origin forge", "unsupported or invalid remote; configure a supported GitHub or Bitbucket origin and retry")
	}
	// Only validated forge repository identifiers are included in diagnostics.
	identity := forge + "/" + slug
	for _, ch := range slug {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.ContainsRune("_./-", ch)) {
			identity = forge + "/[repository redacted]"
			break
		}
	}
	if len(identity) > 200 {
		identity = forge + "/[repository redacted]"
	}
	operation := identity + " branch " + catchUpLookupLabel(branch) + ": gh pr list"
	if len(selected) == 0 {
		if forge != "github.com" {
			return catchUpLookupUnavailable(identity+" branch "+catchUpLookupLabel(branch), branding.Text("branch PR lookup unsupported; enlist the PR number with {{command}} pr enlist and retry"))
		}
		out, err := catchUpJSON("gh", "pr", "list", "--repo", slug, "--head", branch, "--state", "all", "--json", "state,isDraft,baseRefName")
		if err != nil {
			return catchUpLookupUnavailable(operation+" failed", catchUpLookupCause(err))
		}
		var rows []struct {
			State       string `json:"state"`
			IsDraft     bool   `json:"isDraft"`
			BaseRefName string `json:"baseRefName"`
		}
		if json.Unmarshal(out, &rows) != nil {
			return catchUpLookupUnavailable(operation+" failed", "invalid JSON response; check forge CLI compatibility and retry")
		}
		if len(rows) == 0 {
			return catchUpPR{state: "NONE"}
		}
		chosen := catchUpPR{state: "NONE"}
		for _, row := range rows {
			state := row.State
			if !catchUpValidPRState(state) {
				return catchUpLookupUnavailable(operation+" failed", "unrecognized PR state; check forge CLI compatibility and retry")
			}
			if row.IsDraft && state == "OPEN" {
				state = "DRAFT"
			}
			if state == "OPEN" || state == "DRAFT" {
				if chosen.state == "OPEN" || chosen.state == "DRAFT" {
					if chosen.base != row.BaseRefName {
						return catchUpLookupUnavailable(operation+" failed", "ambiguous open PR merge targets; inspect matching PRs and enlist the intended PR")
					}
				} else {
					chosen = catchUpPR{state: state, base: row.BaseRefName}
				}
			} else if chosen.state == "NONE" {
				chosen = catchUpPR{state: state}
			}
		}
		return chosen
	}
	chosen := catchUpPR{state: "UNKNOWN"}
	liveState := ""
	liveBase := ""
	var bitbucket bitbucketPRReader
	if forge == "bitbucket.org" {
		selection, err := selectedBitbucketClient(c.ConfigRoot)
		if errors.Is(err, errBitbucketClientDefaults) {
			return catchUpLookupUnavailable(identity+" select Bitbucket client", "selection unavailable; machine defaults cannot be read safely, inspect the control root and retry")
		}
		if err != nil {
			where := ""
			if selection.Source != "environment" {
				where = " in " + selection.Source
			}
			return catchUpLookupUnavailable(identity+" select Bitbucket client", "unsupported "+bitbucketClientVariable+" value"+where+"; set it to bb or twg, or unset it, and retry")
		}
		bitbucket = newBitbucketPRReader(selection.Client, catchUpClientRun)
	}
	for _, record := range selected {
		number := record.Number
		if _, err := strconv.ParseUint(number, 10, 64); err != nil {
			number = "[invalid number]"
		}
		operation = identity + " PR #" + number + ": gh pr view"
		if bitbucket != nil {
			operation = identity + " PR #" + number + ": " + bitbucket.Operation()
			parts := strings.SplitN(slug, "/", 2)
			facts, err := bitbucket.PullRequest(parts[0], parts[1], record.Number)
			if err != nil {
				var classified *bitbucketReadError
				if errors.As(err, &classified) {
					return catchUpLookupUnavailable(operation+" failed", classified.cause)
				}
				return catchUpLookupUnavailable(operation+" failed", catchUpLookupCause(err))
			}
			state := facts.State
			if state == "OPEN" || state == "DRAFT" {
				base := facts.Destination
				if liveState != "" && liveBase != base {
					return catchUpLookupUnavailable(operation+" failed", "ambiguous open PR merge targets; inspect enlisted PRs and correct enlistment")
				}
				liveBase = base
				if state == "DRAFT" || liveState == "" {
					liveState = state
				}
				continue
			}
			if chosen.state == "UNKNOWN" || chosen.state == "NONE" {
				chosen = catchUpPR{state: state, head: facts.Head, mergeCommit: facts.MergeCommit}
			}
			continue
		}
		out, err := catchUpJSON("gh", "pr", "view", record.Number, "--repo", slug, "--json", "state,isDraft,headRefOid,mergeCommit,baseRefName")
		if err != nil {
			return catchUpLookupUnavailable(operation+" failed", catchUpLookupCause(err))
		}
		var facts struct {
			State       string `json:"state"`
			IsDraft     bool   `json:"isDraft"`
			HeadRefOid  string `json:"headRefOid"`
			BaseRefName string `json:"baseRefName"`
			Merge       struct {
				OID string `json:"oid"`
			} `json:"mergeCommit"`
		}
		if json.Unmarshal(out, &facts) != nil {
			return catchUpLookupUnavailable(operation+" failed", "invalid JSON response; check forge CLI compatibility and retry")
		}
		if !catchUpValidPRState(facts.State) {
			return catchUpLookupUnavailable(operation+" failed", "unrecognized PR state; check forge CLI compatibility and retry")
		}
		state := facts.State
		if facts.IsDraft && state == "OPEN" {
			state = "DRAFT"
		}
		if state == "OPEN" || state == "DRAFT" {
			if liveState != "" && liveBase != facts.BaseRefName {
				return catchUpLookupUnavailable(operation+" failed", "ambiguous open PR merge targets; inspect enlisted PRs and correct enlistment")
			}
			liveBase = facts.BaseRefName
			if state == "DRAFT" || liveState == "" {
				liveState = state
			}
			continue
		}
		if chosen.state == "UNKNOWN" || chosen.state == "NONE" {
			chosen = catchUpPR{state: state, head: facts.HeadRefOid, mergeCommit: facts.Merge.OID}
		}
	}
	if liveState != "" {
		return catchUpPR{state: liveState, base: liveBase}
	}
	return chosen
}

func catchUpLanded(t catchUpTarget, target string, pr catchUpPR) bool {
	extra, err := catchUpGit(t.path, "rev-list", "--count", target+"..HEAD")
	if err != nil {
		return false
	}
	if extra == "0" {
		return true
	}
	if pr.mergeCommit != "" && catchUpGitOK(t.path, "merge-base", "--is-ancestor", pr.mergeCommit, target) {
		if pr.head != "" {
			prHead, err := catchUpGit(t.path, "rev-parse", "--verify", pr.head+"^{commit}")
			if head, headErr := catchUpGit(t.path, "rev-parse", "HEAD"); err == nil && headErr == nil && head == prHead {
				return true
			}
		}
		// A squash merge rewrites the branch's commits into one, so cherry
		// finds no equivalents. It still carries the branch's content.
		if catchUpSquashCarries(t.path, pr.mergeCommit) {
			return true
		}
	}
	cherry, err := catchUpGit(t.path, "cherry", target, "HEAD")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(cherry, "\n") {
		if strings.HasPrefix(line, "+") {
			return false
		}
	}
	return true
}

// catchUpSquashCarries reports whether a merge commit on the target carries
// the branch at HEAD: either both have the same tree, or the merge commit's
// own change has the same patch-id as the branch's cumulative change since it
// forked (whitespace and line numbers aside).
func catchUpSquashCarries(worktree, merge string) bool {
	head, err := catchUpGit(worktree, "rev-parse", "--verify", "HEAD^{tree}")
	if err != nil {
		return false
	}
	if tree, err := catchUpGit(worktree, "rev-parse", "--verify", merge+"^{tree}"); err == nil && tree == head {
		return true
	}
	parent, err := catchUpGit(worktree, "rev-parse", "--verify", merge+"^1")
	if err != nil {
		return false
	}
	base, err := catchUpGit(worktree, "merge-base", "HEAD", parent)
	if err != nil {
		return false
	}
	branch := catchUpPatchID(worktree, base, "HEAD")
	return branch != "" && branch == catchUpPatchID(worktree, parent, merge)
}

// catchUpPatchID identifies the change between two commits independently of
// how it was committed. An empty change has no identity.
func catchUpPatchID(worktree, from, to string) string {
	diff, err := exec.Command("git", "-C", worktree, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--binary", from, to).Output()
	if err != nil || len(diff) == 0 {
		return ""
	}
	cmd := exec.Command("git", "-C", worktree, "patch-id", "--stable")
	cmd.Stdin = bytes.NewReader(diff)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func catchUpOperation(t catchUpTarget) string {
	for _, marker := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer"} {
		path, err := catchUpGit(t.path, "rev-parse", "--git-path", marker)
		if err != nil {
			return marker
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(t.path, path)
		}
		if _, err := os.Lstat(path); err == nil {
			return marker
		}
	}
	return ""
}

func catchUpStashRef(t catchUpTarget) string {
	return "refs/wtc-catch-up/" + t.collection + "/" + t.repo
}

func catchUpRestoreStash(t catchUpTarget, stash string) (string, bool) {
	if stash == "" {
		return "", true
	}
	if !catchUpGitOK(t.path, "stash", "apply", stash) {
		return "stash restore conflicted; retained " + stash + " pinned under refs/wtc-catch-up/", false
	}
	latest, _ := catchUpGit(t.path, "rev-parse", "-q", "--verify", "refs/stash")
	if latest != stash || !catchUpGitOK(t.path, "stash", "drop", "stash@{0}") {
		return "changes restored; retained stash " + stash + " because stack changed or drop failed", false
	}
	_, _ = catchUpGit(t.path, "update-ref", "-d", catchUpStashRef(t))
	return "", true
}

func (c *Context) catchUpReconcile(t catchUpTarget, ref gitref.Ref, target string, pr catchUpPR, opt CatchUpOptions) (string, string) {
	if marker := catchUpOperation(t); marker != "" {
		reason := "in-progress " + marker + "; untouched"
		if marker == "MERGE_HEAD" {
			if paths, err := catchUpGit(t.path, "diff", "--name-only", "--diff-filter=U"); err == nil && paths != "" {
				reason += "; unmerged: " + strings.ReplaceAll(paths, "\n", ", ")
			}
		}
		return "needs-owner", reason
	}
	status, err := catchUpGit(t.path, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return "failed", "worktree status unreadable"
	}
	branch, _ := catchUpGit(t.path, "symbolic-ref", "-q", "--short", "HEAD")
	if opt.SimulateUpdates && branch != "" && (pr.branch == "" || branch == pr.branch) && catchUpBranchMayStay(pr.state) &&
		catchUpGitOK(t.path, "merge-base", "--is-ancestor", target, "HEAD") {
		reason := "already contains " + ref.Short() + "; branch left untouched"
		if pr.state == "UNKNOWN" {
			reason = "already contains " + ref.Short() + "; PR state unavailable, branch left untouched"
			if pr.lookupFailure != "" {
				reason += "; " + pr.lookupFailure
			}
		}
		return "current", reason
	}
	if (opt.All || opt.CleanOnly) && status != "" && (!opt.SimulateUpdates || branch != "") {
		return "needs-owner", "dirty worktree; clean-only leaves it untouched"
	}
	if pr.branch != "" && branch != pr.branch {
		return "needs-owner", "worktree left " + pr.branch + " while its PR was read; untouched"
	}
	if branch == "" && !catchUpGitOK(t.path, "merge-base", "--is-ancestor", "HEAD", target) {
		return "needs-owner", "detached commits not contained in default tip; preserve them on an owner branch"
	}
	if opt.SimulateUpdates && branch == "" && status != "" {
		return catchUpDirtyDetached(t, ref, target, opt)
	}
	localOnlyMerge := false
	if opt.SimulateUpdates && pr.state == "UNKNOWN" && branch != "" {
		localOnlyMerge = catchUpLocalOnlyBranch(t, branch)
	}
	if branch != "" && pr.state != "MERGED" && reviewOnlyWorktree(t.path) {
		return "current", "review-only PR worktree; `wtc review bundle` follows the PR head"
	}
	switch pr.state {
	case "UNKNOWN":
		if localOnlyMerge {
			break
		}
		reason := "PR state unavailable; branch left untouched"
		if pr.lookupFailure != "" {
			reason += "; " + pr.lookupFailure
		}
		return "needs-owner", reason
	case "CLOSED", "DECLINED", "SUPERSEDED":
		return "needs-owner", "closed PR branch; owner must decide continuation"
	case "MERGED":
		if !catchUpLanded(t, target, pr) {
			return "needs-owner", "merged PR landing not established; owner must inspect remaining commits or unavailable Git evidence"
		}
	default:
		if branch != "" && catchUpGitOK(t.path, "merge-base", "--is-ancestor", target, "HEAD") {
			return "current", "already contains " + ref.Short()
		}
	}
	if branch == "" {
		if head, err := catchUpGit(t.path, "rev-parse", "HEAD"); err == nil && head == target {
			return "current", "already contains default tip"
		}
	}
	simulateBranchMerge := opt.SimulateUpdates && branch != "" && branch != ref.Branch() && pr.state != "MERGED"
	if simulateBranchMerge {
		if reason, ok := catchUpPredictBranchMerge(t, target); !ok {
			return "needs-owner", reason
		}
	}
	if status != "" {
		if earlier, err := catchUpGit(t.path, "rev-parse", "-q", "--verify", catchUpStashRef(t)); err == nil {
			return "needs-owner", "earlier recovery snapshot " + earlier + " still pinned at " + catchUpStashRef(t) + "; restore it with git stash apply " + earlier + " or delete the ref, then retry; untouched"
		}
	}
	if opt.DryRun {
		if localOnlyMerge {
			return "planned", "would merge local " + ref.Short() + " into local-only " + branch + " without pushing; simulated merge is clean (remote not fetched)"
		}
		return "planned", "would update against local " + ref.Short() + " (remote not fetched)"
	}
	stash := ""
	if status != "" {
		before, _ := catchUpGit(t.path, "rev-parse", "-q", "--verify", "refs/stash")
		if !catchUpGitOK(t.path, "stash", "push", "--include-untracked", "-m", "wtc-catch-up "+t.collection+"/"+t.repo) {
			return "needs-owner", "stash failed; update skipped"
		}
		after, _ := catchUpGit(t.path, "rev-parse", "-q", "--verify", "refs/stash")
		if after != before {
			stash = after
			if !catchUpGitOK(t.path, "update-ref", catchUpStashRef(t), stash, "") {
				if restoreReason, ok := catchUpRestoreStash(t, stash); !ok {
					return "needs-owner", "recovery stash pin failed; " + restoreReason
				}
				return "needs-owner", "recovery stash pin failed; update skipped"
			}
		}
	}
	outcome, reason := "updated", ""
	if branch == "" || pr.state == "MERGED" {
		if !catchUpGitOK(t.path, "checkout", "--detach", target) {
			outcome, reason = "needs-owner", "checkout refused"
		} else {
			reason = "detached at default tip"
			if branch != "" && !catchUpGitOK(t.path, "branch", "-d", branch) {
				reason += "; local branch retained because safe pruning refused"
			}
		}
	} else if branch == ref.Branch() {
		if catchUpGitOK(t.path, "merge", "--ff-only", target) {
			reason = "fast-forwarded default branch"
		} else {
			outcome, reason = "needs-owner", "default branch could not fast-forward"
		}
	} else if !catchUpGitOK(t.path, "merge", "--no-edit", target) {
		outcome, reason = "needs-owner", "merge refused before creating merge state"
		if catchUpGitOK(t.path, "rev-parse", "-q", "--verify", "MERGE_HEAD") {
			paths, _ := catchUpGit(t.path, "diff", "--name-only", "--diff-filter=U")
			if catchUpGitOK(t.path, "merge", "--abort") {
				reason = "merge conflict; aborted to original tree"
				if paths != "" {
					reason += "; paths: " + strings.ReplaceAll(paths, "\n", ", ")
				}
			} else {
				reason = "merge abort failed; owner must restore worktree"
			}
		}
	} else {
		reason = "merged " + ref.Short() + " into " + branch
		if localOnlyMerge {
			reason += " locally; not pushed: no remote branch and PR state unavailable"
		}
		if (pr.state == "OPEN" || pr.state == "DRAFT") && !catchUpGitOK(t.path, "push") {
			outcome, reason = "needs-owner", "merge succeeded but push refused"
		}
	}
	if restoreReason, ok := catchUpRestoreStash(t, stash); !ok {
		return "needs-owner", restoreReason
	}
	return outcome, reason
}

// CatchUp performs a collected sweep. Its report is returned even when one
// target fails, so callers can emit the full result before a nonzero exit.
func (c *Context) CatchUp(opt CatchUpOptions) (CatchUpReport, error) {
	report := c.newCatchUpReport()
	report.ExitStatus = 1
	if _, err := c.ValidateControlRoot(); err != nil {
		return report, err
	}
	if opt.Report == "" && !opt.DryRun {
		// The report stays where the run was started: in the initiating
		// collection, or at the project root a selection was made at.
		opt.Report = filepath.Join(report.Initiator, ".wtc-catch-up.json")
	}
	var err error
	if opt.Report != "" {
		opt.Report, err = filepath.Abs(opt.Report)
		if err != nil {
			return report, err
		}
		if info, statErr := os.Stat(filepath.Dir(opt.Report)); statErr != nil || !info.IsDir() {
			return report, fmt.Errorf("report parent directory does not exist")
		}
	}
	report, targets, inventoryErr := c.CatchUpInventory(opt)
	if inventoryErr != nil {
		report.ExitStatus = 1
		if err := SaveCatchUpReport(&report, opt.Report); err != nil {
			return report, fmt.Errorf("%w; report persistence failed: %v", inventoryErr, err)
		}
		return report, inventoryErr
	}
	// Every collection sharing an owner gets a say before the fetch: one whose
	// registry predates a rename cannot repoint origin, so a later one with the
	// alias must still be asked. Once origin moved, the others are no-ops.
	if !opt.DryRun {
		for _, t := range targets {
			repo, ok := c.catchUpOriginRepo(t)
			if !ok || t.noRemote {
				continue
			}
			if changed, err := syncOwnerOrigin(t.owner, repo); err != nil {
				report.add("origin", t.collection, t.repo, "failed", err.Error(), "", "", "")
			} else if changed {
				report.add("origin", t.collection, t.repo, "updated", "origin now follows the registry remote "+repo.Remote, "", "", "")
			}
		}
	}
	fetched := map[string]string{}
	for _, t := range targets {
		if _, ok := fetched[t.owner]; ok {
			continue
		}
		state, reason := "planned", t.owner
		if t.noRemote {
			// Reported on its own outcome, which callers may treat as they
			// choose; it does not fail the sweep by itself.
			state, reason = "no-remote", "no remote; reconciling against local branches"
		}
		if !t.noRemote && !opt.DryRun {
			opt.progress("fetching " + t.repo)
			if err := catchUpFetch(t.owner); err != nil {
				state, reason = "failed", err.Error()
			} else {
				state = "ok"
			}
		}
		fetched[t.owner] = state
		report.add("fetch", t.collection, t.repo, state, reason, "", "", "")
	}
	// The initiating collection's own agent is the one running this sweep.
	// From a project root no member's agent is: each one is checked.
	self := filepath.Base(c.Collection)
	if c.selectedAtRoot != "" {
		self = ""
	}
	busy := map[string]string{}
	if opt.IdleOnly {
		var panes CatchUpPanes = herdrCatchUpPanes{session: catchUpSession(c)}
		if opt.Panes != nil {
			panes = opt.Panes
		}
		for _, t := range targets {
			if _, seen := busy[t.collection]; seen || t.collection == self {
				continue
			}
			opt.progress("checking the agent in " + t.collection)
			status, err := panes.AgentBusy(t.collection)
			if err != nil {
				status = "unknown: " + err.Error()
			}
			busy[t.collection] = status
		}
	}
	for _, t := range targets {
		opt.progress("catching up " + t.collection + "/" + t.repo)
		source, err := catchUpGit(t.path, "rev-parse", "--verify", "HEAD")
		if status := busy[t.collection]; status != "" {
			report.add("repo", t.collection, t.repo, "needs-owner", "agent "+status+"; idle-only leaves it untouched", source, "", source)
			catchUpHarnessRetry(&report.Outcomes[len(report.Outcomes)-1], t)
			if t.harness && opt.ReloadStatus {
				report.add("pane", t.collection, "status", "skipped", "agent "+status+"; status pane left running on its current binary", "", "", "")
			}
			continue
		}
		if fetched[t.owner] == "failed" {
			// Nothing is reconciled from stale refs, so no PR or ref check can
			// change the outcome. Repo-scoped hooks never needed the remote;
			// collection-level renders wait for a harness known to be current.
			report.add("repo", t.collection, t.repo, "failed", "owner fetch failed; stale refs not used", source, "", source)
			report.Outcomes[len(report.Outcomes)-1].TargetRef = t.ref.Short()
			c.catchUpHooks(&report, t, opt, true)
			if t.harness && opt.ReloadStatus {
				report.add("pane", t.collection, "status", "skipped", "harness update needs attention; pane left running", "", "", "")
			}
			continue
		}
		if err != nil {
			report.add("repo", t.collection, t.repo, "failed", "worktree HEAD unreadable; target may have moved or disappeared", "", "", "")
			continue
		}
		ref, refErr := c.catchUpDefaultRef(t)
		if refErr != nil {
			report.add("repo", t.collection, t.repo, "failed", "target harness registry unavailable after update", source, "", source)
			continue
		}
		pr := catchUpPR{state: "NONE"}
		branch, _ := catchUpGit(t.path, "symbolic-ref", "-q", "--short", "HEAD")
		// An owner without a remote has no forge, so no PR to consult.
		if branch != "" && branch != ref.Branch() && !t.noRemote && catchUpOperation(t) == "" {
			if catchUpMayEnlist(c, t, opt) {
				c.catchUpAutoEnlist(&report, t, branch)
			}
			pr = c.catchUpPRState(t, branch)
		}
		ref, refErr = catchUpRefForPR(t.path, ref, pr)
		if refErr != nil {
			report.add("repo", t.collection, t.repo, "needs-owner", refErr.Error()+"; branch left untouched", source, "", source)
			catchUpHarnessRetry(&report.Outcomes[len(report.Outcomes)-1], t)
			if t.harness && opt.ReloadStatus {
				report.add("pane", t.collection, "status", "skipped", "harness update needs attention; pane left running", "", "", "")
			}
			continue
		}
		target, targetErr := catchUpGit(t.path, "rev-parse", "--verify", ref.String()+"^{commit}")
		outcome, reason := "failed", ref.Short()+" unavailable"
		if targetErr != nil && (pr.state == "OPEN" || pr.state == "DRAFT") {
			outcome, reason = "needs-owner", "open PR merge target "+ref.Short()+" is unavailable; branch left untouched"
		} else if targetErr == nil {
			outcome, reason = c.catchUpReconcile(t, ref, target, pr, opt)
		}
		result, resultErr := catchUpGit(t.path, "rev-parse", "--verify", "HEAD")
		if resultErr != nil {
			outcome, reason = "failed", "worktree HEAD unreadable after update"
		}
		report.add("repo", t.collection, t.repo, outcome, reason, source, target, result)
		row := &report.Outcomes[len(report.Outcomes)-1]
		row.TargetRef = ref.Short()
		if strings.HasPrefix(reason, "merge conflict;") {
			row.NextAction = strings.Replace(row.NextAction, "merge the target ref", "merge "+ref.Short(), 1)
		}
		catchUpHarnessRetry(row, t)
		if outcome == "updated" || outcome == "current" || outcome == "planned" {
			c.catchUpHooks(&report, t, opt, false)
		} else if t.harness && opt.ReloadStatus {
			report.add("pane", t.collection, "status", "skipped", "harness update needs attention; pane left running", "", "", "")
		}
	}
	if opt.ReportCLI {
		for _, t := range targets {
			if t.harness {
				c.catchUpResolvedCLI(&report, t, opt)
			}
		}
	}
	if err := SaveCatchUpReport(&report, opt.Report); err != nil {
		return report, fmt.Errorf("report persistence failed: %w", err)
	}
	if report.ExitStatus != 0 {
		return report, fmt.Errorf("catch-up needs attention; see report")
	}
	return report, nil
}

func catchUpHarnessRetry(row *CatchUpRow, t catchUpTarget) {
	if row.Outcome != "needs-owner" || !t.harness {
		return
	}
	retry := catchUpRetryCommand(t.collection, t.repo, true)
	row.NextAction = strings.Replace(row.NextAction, catchUpRetryCommand(t.collection, t.repo, false), retry, 1)
	if !strings.Contains(row.NextAction, retry) {
		row.NextAction += " Once the harness is settled, `" + retry + "` refreshes the environment and restarts the status pane."
	}
}

// catchUpHooks runs the repo-scoped hooks, then, unless repoOnly, the
// collection-level renders a harness target governs.
func (c *Context) catchUpHooks(report *CatchUpReport, t catchUpTarget, opt CatchUpOptions, repoOnly bool) {
	targetDir := filepath.Join(c.Workspace, t.collection)
	// The harness updates first and may have changed registry membership, so
	// decide from the current target registry.
	managed := t.managed
	target, openErr := OpenCollection(targetDir)
	if openErr == nil {
		_, repoErr := target.Repository(t.repo)
		managed = t.harness || repoErr == nil
	}
	run := func(label string, action func(*Context) error) {
		if openErr != nil {
			report.add("hook", t.collection, label, "failed", "cannot open target collection: "+openErr.Error(), "", "", "")
			return
		}
		if opt.DryRun {
			report.add("hook", t.collection, label, "planned", "would run native collection action", "", "", "")
			return
		}
		// Hooks write to the terminal themselves.
		opt.progress("")
		if err := action(target); err != nil {
			report.add("hook", t.collection, label, "failed", "native collection action failed: "+err.Error(), "", "", "")
		} else {
			report.add("hook", t.collection, label, "ok", "completed", "", "", "")
		}
	}
	if !opt.NoSecrets {
		if managed {
			run("secrets:"+t.repo, func(target *Context) error {
				values := map[string]string{"repo": t.repo, "include_prod": "false"}
				if err := target.RunHook("secrets.link.pre", values); err != nil {
					return err
				}
				var refused *SecretRefusalError
				_, linkErr := target.LinkSecrets(SecretLinkOptions{Repo: t.repo})
				if err := deferSecretRefusal(linkErr, &refused); err != nil {
					return JoinSecretRefusal(err, refused)
				}
				return errors.Join(target.RunHook("secrets.link.post", values), refusalError(refused))
			})
		} else {
			report.add("hook", t.collection, "secrets:"+t.repo, "skipped", "unmanaged sibling; no registry secrets to link", "", "", "")
		}
	}
	if !t.harness || repoOnly {
		return
	}
	if !opt.NoEnv {
		run("env", (*Context).refreshEnv)
	}
	if opt.InstallTools {
		if last := report.Outcomes[len(report.Outcomes)-1]; !opt.NoEnv && last.Repo == "env" && last.Outcome == "failed" {
			report.add("hook", t.collection, "tools", "skipped", "environment refresh failed; nothing installed", "", "", "")
		} else if _, err := exec.LookPath("mise"); err != nil {
			report.add("hook", t.collection, "tools", "skipped", "mise not installed", "", "", "")
		} else {
			run("tools", (*Context).InstallMise)
		}
	}
	if !opt.NoSkills {
		run("skills", func(target *Context) error {
			_, err := target.RenderSkillsWithHooks(SkillRenderOptions{})
			return err
		})
	}
	if !opt.NoMCP {
		if _, err := os.Stat(filepath.Join(targetDir, "harness", ".mcp-servers.yml")); os.IsNotExist(err) {
			report.add("hook", t.collection, "mcp", "skipped", "no MCP registry in target harness", "", "", "")
		} else {
			run("mcp", func(target *Context) error {
				outputs, err := target.RenderMCP()
				if err != nil {
					return err
				}
				if err := target.RunHook("mcp.render.pre", nil); err != nil {
					return err
				}
				if _, err := target.WriteMCP(outputs, false); err != nil {
					return err
				}
				return target.RunHook("mcp.render.post", nil)
			})
		}
	}
	if opt.UpgradeDoctor {
		c.catchUpUpgradeDoctor(report, t, opt, target, openErr)
	}
	if opt.ReloadStatus {
		// Keep the old process alive when the target environment/tools did not
		// become usable. Installing alone does not restart a pane; the guarded
		// reload below runs only after the requested env/tool stages succeeded.
		for _, row := range report.Outcomes {
			if row.Collection != t.collection || row.Kind != "hook" {
				continue
			}
			if (row.Repo == "env" && row.Outcome == "failed") ||
				(opt.InstallTools && row.Repo == "tools" && row.Outcome != "ok" && row.Outcome != "planned") {
				report.add("pane", t.collection, "status", "skipped", "environment or tools unavailable; pane left running", "", "", "")
				return
			}
		}
		if opt.InstallTools {
			// The installed-target restart bypasses dev handover for its lifetime.
			// Preserve configured following; the owner can select OFF explicitly.
			follow, err := DevFollowConfiguration(targetDir)
			if err != nil {
				report.add("pane", t.collection, "status", "needs-owner", "dev follow policy unavailable; status reload skipped; check dev status before stable rollout", "", "", "")
				return
			}
			if follow.Active {
				report.add("pane", t.collection, "status", "needs-owner", "dev following is active; status reload skipped; run dev mode off before stable rollout", "", "", "")
				return
			}
		}
		c.catchUpReloadStatus(report, t, opt)
	}
}

// refreshEnv regenerates the collection env and mise config between the env
// hooks, writing .env.collection only when its content changed.
func (c *Context) refreshEnv() error {
	if _, err := c.ValidateControlRoot(); err != nil {
		return err
	}
	data, err := c.RenderEnv()
	if err != nil {
		return err
	}
	mise, err := c.RenderMise()
	if err != nil {
		return err
	}
	oldEnv, _ := os.ReadFile(filepath.Join(c.Collection, ".env.collection"))
	oldMise, _ := os.ReadFile(filepath.Join(c.Collection, "mise.toml"))
	changed := !bytes.Equal(oldEnv, data) || !bytes.Equal(oldMise, mise)
	if err := c.ValidateEnvSupport(); err != nil {
		return err
	}
	if err := c.RunHook("env.pre", nil); err != nil {
		return err
	}
	if changed {
		if err := c.WriteEnv(data); err != nil {
			return err
		}
	}
	if err := c.EnsureEnvSupport(); err != nil {
		return err
	}
	if err := c.TrustMise(); err != nil {
		return err
	}
	return c.RunHook("env.post", nil)
}

// catchUpMayEnlist allows automatic enlistment only for this
// collection's own repositories in a catch-up that changes things: never in a
// dry run, a workspace sweep, another collection, a standalone checkout or a
// selection made at a project root.
func catchUpMayEnlist(c *Context, t catchUpTarget, opt CatchUpOptions) bool {
	return !opt.DryRun && !opt.All && !c.Standalone && c.selectedAtRoot == "" && t.collection == filepath.Base(c.Collection)
}

// catchUpAutoEnlist enlists an open or draft PR found for branch when none is
// enlisted for it yet, so the PR state read that follows uses it. A held-back
// PR is reported with the manual command; the state read then proceeds as it
// would have without enlistment.
func (c *Context) catchUpAutoEnlist(report *CatchUpReport, t catchUpTarget, branch string) {
	dir := filepath.Base(t.path)
	records, err := c.ListPRs()
	if err != nil {
		// The state read reports unreadable records.
		return
	}
	repos := c.prRepositories()
	for _, record := range records {
		if record.Branch != branch {
			continue
		}
		if match, err := repos.matchesDir(record.Repo, dir); err != nil || match {
			return
		}
	}
	name := ""
	seen := map[*prRepository]bool{}
	for _, candidates := range repos {
		for _, repo := range candidates {
			if seen[repo] || !slices.Contains(repo.dirs, dir) {
				continue
			}
			seen[repo] = true
			name = repo.name
		}
	}
	if len(seen) != 1 {
		return
	}
	if resolved, err := repos.resolve(name); err != nil || resolved == nil || resolved.dir() != dir {
		return
	}
	slug, forge := repos.forge(name)
	ctx := c.resourceContext()
	number, err := statusDiscoverBranchContext(ctx, forge, slug, branch)
	if err != nil || number == "" {
		return
	}
	command := branding.Text("{{command}} pr enlist ") + shellQuote(name) + " " + number + " --branch " + shellQuote(branch)
	result, err := c.autoEnlistBranchPR(ctx, name, dir, branch, forge, slug, number)
	switch {
	case err != nil:
		report.add("enlist", t.collection, t.repo, "skipped", "PR #"+number+" on branch "+catchUpLookupLabel(branch)+" not enlisted: the PR file could not be written; run "+command, "", "", "")
	case result.Hold != "":
		report.add("enlist", t.collection, t.repo, "skipped", "PR #"+number+" on branch "+catchUpLookupLabel(branch)+" not enlisted: "+result.Hold+"; run "+command+" if it belongs here", "", "", "")
	case result.Written:
		report.add("enlist", t.collection, t.repo, "updated", "enlisted PR #"+result.Record.Number+" found on branch "+catchUpLookupLabel(branch), "", "", "")
	}
}
