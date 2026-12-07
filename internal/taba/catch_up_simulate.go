package taba

import (
	"errors"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strings"

	"taba.sh/taba/internal/gitref"
)

type catchUpPathConflict struct {
	path, reason string
}

type catchUpDirtyPlan struct {
	tracked     []string
	upstream    map[string]string
	conflicts   []catchUpPathConflict
	overlapping []string
	snapshot    string
}

func catchUpGitRaw(worktree string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", worktree}, args...)...).Output()
	return string(out), err
}

func catchUpNulFields(out string) []string {
	fields := strings.Split(out, "\x00")
	if len(fields) > 0 && fields[len(fields)-1] == "" {
		fields = fields[:len(fields)-1]
	}
	return fields
}

func catchUpUpstreamReason(status string) string {
	switch status {
	case "D":
		return "deleted upstream"
	case "A":
		return "added upstream"
	default:
		return "modified upstream"
	}
}

func catchUpConflictList(conflicts []catchUpPathConflict) string {
	parts := make([]string, 0, len(conflicts))
	for _, conflict := range conflicts {
		parts = append(parts, conflict.path+" ("+conflict.reason+")")
	}
	return strings.Join(parts, ", ")
}

var errCatchUpMergeTreeUnavailable = errors.New("merge simulation unavailable; git 2.40 or newer runs merge-tree --write-tree --merge-base")

func catchUpMergeTree(worktree, base, ours, theirs string) ([]string, error) {
	cmd := exec.Command("git", "-C", worktree, "merge-tree", "-z", "--write-tree", "--name-only", "--no-messages", "--merge-base", base, ours, theirs)
	out, err := cmd.Output()
	if err == nil {
		return nil, nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return nil, errCatchUpMergeTreeUnavailable
	}
	lines := strings.Split(string(out), "\x00")
	seen := map[string]bool{}
	var paths []string
	for _, line := range lines[1:] {
		if line == "" {
			break
		}
		if !seen[line] {
			seen[line] = true
			paths = append(paths, line)
		}
	}
	if len(paths) == 0 {
		return nil, errCatchUpMergeTreeUnavailable
	}
	return paths, nil
}

func catchUpPlanDirty(t catchUpTarget, target string) (catchUpDirtyPlan, error) {
	plan := catchUpDirtyPlan{upstream: map[string]string{}}
	tracked, err := catchUpGitRaw(t.path, "diff", "-z", "--name-only", "--no-renames", "HEAD")
	if err != nil {
		return plan, err
	}
	staged, err := catchUpGitRaw(t.path, "diff", "-z", "--name-only", "--no-renames", "--cached", "HEAD")
	if err != nil {
		return plan, err
	}
	upstream, err := catchUpGitRaw(t.path, "diff", "-z", "--name-status", "--no-renames", "HEAD", target)
	if err != nil {
		return plan, err
	}
	fields := catchUpNulFields(upstream)
	for i := 0; i+1 < len(fields); i += 2 {
		if fields[i] != "" {
			plan.upstream[fields[i+1]] = fields[i][:1]
		}
	}
	seen := map[string]bool{}
	for _, path := range append(catchUpNulFields(tracked), catchUpNulFields(staged)...) {
		if !seen[path] {
			seen[path] = true
			plan.tracked = append(plan.tracked, path)
		}
	}
	sort.Strings(plan.tracked)
	inTheWay := map[string]string{}
	for path, status := range plan.upstream {
		if status != "A" || seen[path] {
			continue
		}
		if _, err := os.Lstat(filepath.Join(t.path, filepath.FromSlash(path))); err == nil {
			inTheWay[path] = "untracked locally; added upstream"
		}
		for parent := pathpkg.Dir(path); parent != "."; parent = pathpkg.Dir(parent) {
			if plan.upstream[parent] == "D" {
				continue
			}
			if info, err := os.Lstat(filepath.Join(t.path, filepath.FromSlash(parent))); err == nil && !info.IsDir() {
				inTheWay[parent] = "untracked locally; upstream adds paths beneath it"
			}
		}
	}
	for path, reason := range inTheWay {
		plan.conflicts = append(plan.conflicts, catchUpPathConflict{path, reason})
	}
	sort.Slice(plan.conflicts, func(i, j int) bool { return plan.conflicts[i].path < plan.conflicts[j].path })
	for _, path := range plan.tracked {
		if _, ok := plan.upstream[path]; ok {
			plan.overlapping = append(plan.overlapping, path)
		}
	}
	if len(plan.overlapping) == 0 {
		return plan, nil
	}
	unstaged, err := catchUpGitRaw(t.path, "diff", "-z", "--name-only", "--no-renames")
	if err != nil {
		return plan, err
	}
	stagedSet := map[string]bool{}
	for _, path := range catchUpNulFields(staged) {
		stagedSet[path] = true
	}
	for _, path := range catchUpNulFields(unstaged) {
		if stagedSet[path] {
			plan.conflicts = append(plan.conflicts, catchUpPathConflict{path, "staged differently from the working tree; reapplying would keep only the working tree"})
		}
	}
	removed, err := catchUpGitRaw(t.path, "diff", "-z", "--name-only", "--no-renames", "--cached", "--diff-filter=D", "HEAD")
	if err != nil {
		return plan, err
	}
	for _, path := range catchUpNulFields(removed) {
		if _, err := os.Lstat(filepath.Join(t.path, filepath.FromSlash(path))); err == nil {
			plan.conflicts = append(plan.conflicts, catchUpPathConflict{path, "removed from the index but kept on disk; reapplying would not keep it"})
		}
	}
	plan.snapshot, err = catchUpGit(t.path, "stash", "create")
	if err != nil || plan.snapshot == "" {
		return plan, errors.New("local changes could not be snapshotted")
	}
	conflicted, err := catchUpMergeTree(t.path, "HEAD", target, plan.snapshot)
	if err != nil {
		return plan, err
	}
	for _, path := range conflicted {
		reason := "changed locally and " + catchUpUpstreamReason(plan.upstream[path])
		if _, ok := plan.upstream[path]; !ok {
			reason = "changed locally; conflicts with upstream"
		}
		plan.conflicts = append(plan.conflicts, catchUpPathConflict{path, reason})
	}
	return plan, nil
}

func catchUpDirtyDetached(t catchUpTarget, ref gitref.Ref, target string, opt CatchUpOptions) (string, string) {
	if head, err := catchUpGit(t.path, "rev-parse", "HEAD"); err == nil && head == target {
		return "current", "already at default tip; local changes left in place"
	}
	plan, err := catchUpPlanDirty(t, target)
	if err != nil {
		return "needs-owner", "dirty worktree; " + err.Error() + "; untouched"
	}
	if len(plan.conflicts) != 0 {
		return "needs-owner", "local changes conflict with " + ref.Short() + "; untouched; paths: " + catchUpConflictList(plan.conflicts)
	}
	if len(plan.overlapping) == 0 {
		if opt.DryRun {
			return "planned", "would fast-forward to local " + ref.Short() + "; no locally changed path changed upstream (remote not fetched)"
		}
		if !catchUpGitOK(t.path, "merge", "--ff-only", "--no-stat", target) {
			return "needs-owner", "dirty worktree; fast-forward refused; untouched"
		}
		return "updated", "fast-forwarded to default tip; local changes kept, none changed upstream"
	}
	pin := catchUpStashRef(t)
	if earlier, err := catchUpGit(t.path, "rev-parse", "-q", "--verify", pin); err == nil {
		return "needs-owner", "earlier recovery snapshot " + earlier + " still pinned at " + pin + "; restore it with git stash apply " + earlier + " or delete the ref, then retry; untouched"
	}
	if opt.DryRun {
		return "planned", "would update to local " + ref.Short() + " and reapply local changes; simulated merge is clean for " + strings.Join(plan.overlapping, ", ") + " (remote not fetched)"
	}
	if !catchUpGitOK(t.path, "update-ref", pin, plan.snapshot, "") {
		return "needs-owner", "dirty worktree; local changes could not be pinned; untouched"
	}
	if !catchUpGitOK(t.path, "reset", "--hard", "-q", "HEAD") || !catchUpGitOK(t.path, "checkout", "-q", "--detach", target) {
		return "needs-owner", "update interrupted; local changes pinned at " + pin + " (" + plan.snapshot + "); restore with git stash apply " + plan.snapshot
	}
	if !catchUpGitOK(t.path, "stash", "apply", "-q", plan.snapshot) {
		return "needs-owner", "reapplying local changes failed after a clean simulation; pinned at " + pin + " (" + plan.snapshot + ")"
	}
	_, _ = catchUpGit(t.path, "update-ref", "-d", pin)
	return "updated", "updated to default tip; local changes reapplied, simulated merge clean for " + strings.Join(plan.overlapping, ", ")
}

func catchUpLocalOnlyBranch(t catchUpTarget, branch string) bool {
	for _, key := range []string{"remote", "merge"} {
		if catchUpGitOK(t.path, "config", "--get", "branch."+branch+"."+key) {
			return false
		}
	}
	return !catchUpGitOK(t.path, "rev-parse", "-q", "--verify", gitref.RemoteBranch("origin", branch).String())
}

func catchUpPredictBranchMerge(t catchUpTarget, target string) (string, bool) {
	base, err := catchUpGit(t.path, "merge-base", "HEAD", target)
	if err != nil {
		return "merge base unavailable; branch left untouched", false
	}
	paths, err := catchUpMergeTree(t.path, base, "HEAD", target)
	if errors.Is(err, errCatchUpMergeTreeUnavailable) {
		return "", true
	}
	if err != nil {
		return err.Error() + "; branch left untouched", false
	}
	if len(paths) != 0 {
		return "merge conflict; predicted by simulation, nothing written; paths: " + strings.Join(paths, ", "), false
	}
	return "", true
}

func catchUpBranchMayStay(state string) bool {
	switch state {
	case "OPEN", "DRAFT", "NONE", "UNKNOWN":
		return true
	}
	return false
}
