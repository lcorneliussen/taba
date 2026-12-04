package taba

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type StatusFetchReport struct {
	Attempted int `json:"attempted"`
	Failed    int `json:"failed"`
}

func statusCommonDir(worktree string) (string, error) {
	return statusCommonDirContext(context.Background(), worktree)
}

func statusCommonDirContext(ctx context.Context, worktree string) (string, error) {
	common, err := statusGitContext(ctx, worktree, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(worktree, common)
	}
	return filepath.Clean(common), nil
}

func (c *Context) StatusRefreshRefs(all bool) (StatusFetchReport, error) {
	return c.StatusRefreshRefsWithAge(all, 5*time.Minute)
}

func (c *Context) StatusRefreshRefsWithAge(all bool, maxAge time.Duration) (StatusFetchReport, error) {
	var report StatusFetchReport
	if c.Standalone {
		// A standalone checkout is read as it is: its refs are the user's.
		return report, nil
	}
	defer statusProfilePhase(c.resourceContext(), statusPhaseFetch)()
	inventory, targets, err := c.CatchUpInventory(CatchUpOptions{All: all, DryRun: true})
	if err != nil {
		return report, err
	}
	if err := statusCanceled(c.resourceContext(), nil); err != nil {
		return report, err
	}
	// A workspace sweep refreshes the owners of every readable target. A
	// collection that cannot be opened contributes none and is reported by the
	// sweep itself; a repository without an owner is skipped alone. A scoped
	// status still requires its own inventory.
	if inventory.ExitStatus != 0 && !all {
		return report, fmt.Errorf("cannot read status worktree inventory")
	}
	seen := map[string]bool{}
	c.statusProgress("Checking remote refs")
	for _, target := range targets {
		if err := statusCanceled(c.resourceContext(), nil); err != nil {
			return report, err
		}
		if target.noRemote {
			continue // No remote to fetch from; local branches are the only refs.
		}
		common, err := statusCommonDirContext(c.resourceContext(), target.path)
		if err != nil {
			report.Failed++
			continue
		}
		if seen[common] {
			continue
		}
		seen[common] = true
		attempted, err := statusFetchOwner(c.resourceContext(), common, maxAge, func() {
			c.statusProgress(fmt.Sprintf("Fetching remote refs %d", report.Attempted+1))
		})
		if attempted {
			report.Attempted++
		}
		if err != nil {
			report.Failed++
		}
	}
	return report, nil
}

// statusFetchTimeout bounds one owner fetch: git and the transport helpers
// that stay in its process group.
var statusFetchTimeout = 30 * time.Second

// statusFetchOwner fetches one shared owner unless its refs or its last
// attempt are younger than maxAge, or another process is fetching it now. An
// attempt counts whether or not it succeeded, so a remote that stalls is tried
// once per maxAge across every status process, not on every pass of each
// (#583). The lock and the attempt marker live in the status cache directory;
// without it the fetch runs uncoordinated. It reports whether it started a
// fetch.
func statusFetchOwner(ctx context.Context, common string, maxAge time.Duration, starting func()) (bool, error) {
	if info, err := os.Stat(filepath.Join(common, "FETCH_HEAD")); err == nil && time.Since(info.ModTime()) < maxAge {
		return false, nil
	}
	if !statusSecureCacheDir(statusForgeCacheDir()) {
		// Without the cache there is nothing to coordinate through; the fetch
		// itself is still bounded.
		if starting != nil {
			starting()
		}
		return true, statusFetchGit(ctx, common)
	}
	digest := sha256.Sum256([]byte(common))
	path := filepath.Join(statusForgeCacheDir(), "fetch-"+hex.EncodeToString(digest[:16]))
	fd, err := unix.Open(path+".lock", unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return false, err
	}
	lock := os.NewFile(uintptr(fd), path+".lock")
	defer lock.Close()
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return false, nil // Another status process is fetching this owner.
		}
		return false, err
	}
	defer unix.Flock(fd, unix.LOCK_UN)
	attempt := path + ".attempt"
	if info, err := os.Lstat(attempt); err == nil && time.Since(info.ModTime()) < maxAge {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err // Canceled before contacting the remote: no attempt.
	}
	if err := os.WriteFile(attempt, nil, 0600); err != nil {
		return false, err
	}
	now := time.Now()
	if err := os.Chtimes(attempt, now, now); err != nil {
		return false, err
	}
	if starting != nil {
		starting()
	}
	err = statusFetchGit(ctx, common)
	if ctx.Err() != nil {
		// Canceled, not finished or timed out: the remote was not shown to
		// fail, so the next pass may try it again.
		_ = os.Remove(attempt)
	}
	return true, err
}

// statusFetchGit runs git fetch as the leader of its own process group and
// stops the whole group on timeout or cancellation: killing git alone leaves
// its git-remote-https helper waiting on a stalled remote forever. Over
// http(s), git also gives up on a stalled transfer by itself and never
// prompts, so the fetch ends even if status is killed first; an ssh transport
// has only the group kill.
func statusFetchGit(parent context.Context, common string) error {
	timeout := statusFetchTimeout
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	args := []string{"-c", "http.lowSpeedLimit=1000", "-c", "http.lowSpeedTime=" + strconv.Itoa(int((timeout+time.Second-1)/time.Second)),
		"--git-dir=" + common, "fetch", "--prune", "origin"}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
			return err
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 200 * time.Millisecond
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		// Wait may have reaped the leader before its group was empty; the
		// leader's pid still names that group (see stopReviewGroup).
		stopReviewGroup(cmd)
	}
	_, err = statusOutcome(parent, ctx, timeout, "git", args, out, err)
	return err
}

// StatusLivePreview refreshes stale refs before gathering local and forge
// facts. A failed fetch is reported but does not erase the last known refs.
func (c *Context) StatusLivePreview(noFetch bool) (StatusSnapshot, StatusFetchReport, error) {
	return c.StatusLivePreviewWithFetchAge(noFetch, 5*time.Minute)
}

func (c *Context) StatusLivePreviewWithFetchAge(noFetch bool, maxAge time.Duration) (StatusSnapshot, StatusFetchReport, error) {
	var report StatusFetchReport
	if !noFetch {
		var err error
		report, err = c.StatusRefreshRefsWithAge(false, maxAge)
		if err != nil {
			return StatusSnapshot{}, report, err
		}
	}
	snapshot, err := c.StatusForgePreview()
	return snapshot, report, err
}

// StatusLiveSnapshot runs the complete public one-shot collector. A scoped
// result updates the three collection caches; an explicit workspace sweep
// stays read-only across collection boundaries and omits enlisted PR sections.
func (c *Context) StatusLiveSnapshot(all, noFetch bool) (StatusSnapshot, StatusFetchReport, error) {
	return c.StatusLiveSnapshotWithFetchAge(all, noFetch, 5*time.Minute)
}

func (c *Context) StatusLiveSnapshotWithFetchAge(all, noFetch bool, maxAge time.Duration) (StatusSnapshot, StatusFetchReport, error) {
	ctx := statusAuthOperation(c.resourceContext())
	c = c.WithStatusContext(ctx)
	var report StatusFetchReport
	if all {
		if err := c.RequireWorkspace("status --all"); err != nil {
			return StatusSnapshot{}, report, err
		}
	}
	if !noFetch {
		var err error
		report, err = c.StatusRefreshRefsWithAge(all, maxAge)
		if err != nil {
			return StatusSnapshot{}, report, err
		}
	}
	if !all {
		snapshot, err := c.statusForgePreviewFinalized(c.resourceContext(), StatusRefreshBackground, true, true, 0, c.statusFinalizePublication)
		return snapshot, report, err
	}
	collections, err := c.WorkspaceSweepCollections()
	if err != nil {
		return StatusSnapshot{}, report, err
	}
	snapshot := StatusSnapshot{Schema: 1, GeneratedAt: time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		CLIVersion:           RunningCLIVersion(),
		ShowCollectionColumn: true, Repos: []StatusRepo{}, PRs: []StatusPRRow{}, Orphans: []StatusOrphan{}}
	for i, dir := range collections {
		collection, err := OpenCollectionContext(c.resourceContext(), dir)
		if err != nil {
			if err := statusCanceled(c.resourceContext(), err); err != nil {
				return snapshot, report, err
			}
			// A rejected context stays closed: beyond the files its rejection
			// was read from, nothing of it is run, fetched or written.
			snapshot.Unreadable = append(snapshot.Unreadable, StatusUnreadable{Collection: runtimeTextSafe(filepath.Base(dir)), Reason: collectionOpenFailure(err)})
			continue
		}
		collection.StatusProgress = c.StatusProgress
		// Its services are read below, with this collection's dekit, never
		// with a binary named by its own manifest.
		collection.statusSweep = true
		c.statusProgress(fmt.Sprintf("Checking collection %d/%d", i+1, len(collections)))
		// A workspace sweep must not execute hooks from other collections.
		// A workspace sweep may read collection siblings but must not rewrite
		// their local PR registries.
		part, err := collection.statusForgePreview(false, false)
		if err != nil {
			if err := statusSweepFatal(ctx, err); err != nil {
				return snapshot, report, err
			}
			snapshot.Unreadable = append(snapshot.Unreadable, StatusUnreadable{Collection: runtimeTextSafe(filepath.Base(dir)), Reason: unreadableStatus})
			continue
		}
		snapshot.Repos = append(snapshot.Repos, part.Repos...)
		// Its own unreadable repositories keep the sweep partial.
		snapshot.Unreadable = append(snapshot.Unreadable, part.Unreadable...)
		snapshot.Retirement = append(snapshot.Retirement, part.Retirement...)
		snapshot.StaleCount += part.StaleCount
	}
	snapshot.authInputs = statusAuthSnapshotScope(ctx)
	snapshot.authContext = statusSnapshotAuthStamp(ctx, snapshot)
	c.statusRetired(&snapshot)
	c.statusRuntime(&snapshot, true)
	// Read leftover assessments too, without rerunning the complete status collector.
	for _, retired := range snapshot.Retired {
		c.appendRetirement(&snapshot, retired.Folder)
	}
	statusRetirementFacts(&snapshot)
	return snapshot, report, nil
}

// StatusForegroundSnapshot explicitly observes active enlisted PR metadata.
// Periodic/one-shot collection retains branch discovery, refs and build coverage.
// This intent does not imply cancellation of legacy local/runtime/build reads.
func (c *Context) StatusForegroundSnapshot(ctx context.Context) (StatusSnapshot, error) {
	return c.statusForegroundSnapshot(ctx, statusForegroundTimeout)
}

func (c *Context) statusForegroundSnapshot(ctx context.Context, metadataBudget time.Duration) (StatusSnapshot, error) {
	ctx = statusResourceOperation(ctx)
	c = c.WithStatusContext(ctx)
	// A metadata-phase deadline is a deferred per-record outcome. The caller's
	// cancellation still prevents subsequent snapshot publication.
	return c.statusForgePreviewFinalized(ctx, StatusRefreshForeground, true, true, metadataBudget, c.statusFinalizePublication)
}

// StatusLiveSnapshotContext retains the complete collector and its accounting;
// cancellation applies to context-aware reads and prevents queued publication.
func (c *Context) StatusLiveSnapshotContext(ctx context.Context, all, noFetch bool, maxAge time.Duration) (StatusSnapshot, StatusFetchReport, error) {
	receiver, err := c.StatusReadContext(ctx)
	if err != nil {
		return StatusSnapshot{}, StatusFetchReport{}, err
	}
	return receiver.StatusLiveSnapshotWithFetchAge(all, noFetch, maxAge)
}
