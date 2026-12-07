package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"taba.sh/taba/internal/openclaw"
)

// Missing checkouts of a gateway collection after idle eviction (#327):
// status, services and add-repo, against synthetic native worktree records.
// Nothing here reaches a gateway: the listing is replaced, and every
// repository is a local fixture.

func stubNativeWorktrees(t *testing.T, listing string, err error) {
	t.Helper()
	saved := listNativeWorktrees
	t.Cleanup(func() { listNativeWorktrees = saved })
	listNativeWorktrees = func() ([]byte, error) {
		if err != nil {
			return nil, err
		}
		return []byte(listing), nil
	}
}

// nativeRecord is a synthetic record shaped like `openclaw worktrees list
// --json` reports one. A zero removedAt means not evicted.
func nativeRecord(id, path, repoRoot, branch string, removedAt int64, snapshot string) map[string]any {
	r := map[string]any{"id": id, "ownerKind": "session", "ownerId": "agent:main:subagent:" + id,
		"path": path, "repoRoot": repoRoot, "branch": branch, "snapshotRef": snapshot}
	if removedAt != 0 {
		r["removedAt"] = removedAt
	}
	return r
}

func nativeListing(t *testing.T, records ...map[string]any) string {
	t.Helper()
	if records == nil {
		records = []map[string]any{}
	}
	data, err := json.Marshal(map[string]any{"worktrees": records})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func captureStdout(t *testing.T, run func() error) (string, error) {
	t.Helper()
	saved := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	done := make(chan []byte)
	go func() { data, _ := io.ReadAll(r); done <- data }()
	runErr := run()
	w.Close()
	os.Stdout = saved
	out := <-done
	r.Close()
	return string(out), runErr
}

func evictedPath(state, repo, name string) string {
	return filepath.Join(state, "worktrees", "synthetic-"+repo, name)
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	out, err := execGit(dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func execGit(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	return string(out), err
}

// liveWorktree makes a managed worktree of repo for the collection, as the
// gateway does for a live owner.
func liveWorktree(t *testing.T, state, repo, name string) string {
	t.Helper()
	dir := evictedPath(state, repo, name)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, filepath.Join(state, "repos", repo), "worktree", "add", "-q", "-b", "openclaw/"+name, dir)
	return dir
}

// The eviction cases each test checks: what the gateway's records show for
// the missing checkouts, api in every case and the harness too in the first.
type evictionCase struct {
	name     string
	missing  map[string]bool
	records  func(state string) []map[string]any
	listErr  error
	recovery map[string]string // repo -> recovery state
}

func evictionCases() []evictionCase {
	const name = "327-probe"
	branch := "openclaw/" + name
	return []evictionCase{
		{name: "all-missing-restorable", missing: map[string]bool{"api": true, "platform-harness": true},
			records: func(state string) []map[string]any {
				return []map[string]any{
					nativeRecord("wt-api", evictedPath(state, "api", name), filepath.Join(state, "repos", "api"), branch, 1700, "HEAD"),
					nativeRecord("wt-harness", evictedPath(state, "platform-harness", name), filepath.Join(state, "repos", "platform-harness"), branch, 1700, "HEAD"),
				}
			},
			recovery: map[string]string{"api": RecoveryRestorable, "platform-harness": RecoveryRestorable}},
		{name: "one-missing-restorable", missing: map[string]bool{"api": true},
			records: func(state string) []map[string]any {
				return []map[string]any{nativeRecord("wt-api", evictedPath(state, "api", name), filepath.Join(state, "repos", "api"), branch, 1700, "HEAD")}
			},
			recovery: map[string]string{"api": RecoveryRestorable}},
		{name: "expired-snapshot", missing: map[string]bool{"api": true},
			records: func(state string) []map[string]any {
				return []map[string]any{nativeRecord("wt-api", evictedPath(state, "api", name), filepath.Join(state, "repos", "api"), branch, 1700, "refs/openclaw/snapshots/gone")}
			},
			recovery: map[string]string{"api": RecoverySnapshotExpired}},
		{name: "no-snapshot", missing: map[string]bool{"api": true},
			records: func(state string) []map[string]any {
				return []map[string]any{nativeRecord("wt-api", evictedPath(state, "api", name), filepath.Join(state, "repos", "api"), branch, 1700, "")}
			},
			recovery: map[string]string{"api": RecoverySnapshotUnavailable}},
		{name: "owner-gone", missing: map[string]bool{"api": true},
			records:  func(string) []map[string]any { return nil },
			recovery: map[string]string{"api": RecoveryNoRecord}},
		{name: "listing-unreadable", missing: map[string]bool{"api": true}, listErr: errNoOpenClaw,
			recovery: map[string]string{"api": RecoveryUnknown}},
		{name: "not-evicted-record", missing: map[string]bool{"api": true},
			records: func(state string) []map[string]any {
				return []map[string]any{nativeRecord("wt-api", evictedPath(state, "api", name), filepath.Join(state, "repos", "api"), branch, 0, "HEAD")}
			},
			recovery: map[string]string{"api": RecoveryUnknown}},
		{name: "other-branch", missing: map[string]bool{"api": true},
			records: func(state string) []map[string]any {
				return []map[string]any{nativeRecord("wt-api", evictedPath(state, "api", name), filepath.Join(state, "repos", "api"), "openclaw/other", 1700, "HEAD")}
			},
			recovery: map[string]string{"api": RecoveryUnknown}},
		{name: "duplicate-records", missing: map[string]bool{"api": true},
			records: func(state string) []map[string]any {
				p := evictedPath(state, "api", name)
				return []map[string]any{nativeRecord("wt-a", p, "", branch, 1700, "HEAD"), nativeRecord("wt-b", p, "", branch, 1700, "HEAD")}
			},
			recovery: map[string]string{"api": RecoveryUnknown}},
	}
}

func (c evictionCase) setup(t *testing.T) string {
	t.Helper()
	state := evictionGateway(t)
	var records []map[string]any
	if c.records != nil {
		records = c.records(state)
	}
	stubNativeWorktrees(t, nativeListing(t, records...), c.listErr)
	retainedFixture(t, state, "327-probe", c.missing)
	return state
}

func TestGatewayStatusReportsMissingCheckouts(t *testing.T) {
	for _, c := range evictionCases() {
		t.Run(c.name, func(t *testing.T) {
			state := c.setup(t)
			before := evictionSnapshot(t, filepath.Join(state, "repos"))
			out, err := captureStdout(t, func() error { return gatewayStatus([]string{"327-probe"}, nil, true) })
			if err != nil {
				t.Fatalf("status: %v\n%s", err, out)
			}
			var result map[string]gatewayCollection
			if err := json.Unmarshal([]byte(out), &result); err != nil {
				t.Fatalf("status JSON: %v\n%s", err, out)
			}
			got := map[string]string{}
			for _, m := range result["327-probe"].Missing {
				got[m.Repo] = m.Recovery
				if m.Recover == "" || m.Branch != "openclaw/327-probe" {
					t.Errorf("%s: no recovery advice or wrong branch: %+v", m.Repo, m)
				}
				if m.Recovery == RecoveryRestorable && (m.WorktreeID == "" || !strings.Contains(m.Recover, "openclaw worktrees restore "+m.WorktreeID) || !strings.Contains(m.Recover, "Collection card")) {
					t.Errorf("%s: restorable without restore instruction: %+v", m.Repo, m)
				}
				if (m.Recovery == RecoverySnapshotExpired || m.Recovery == RecoveryNoRecord || m.Recovery == RecoverySnapshotUnavailable) && !strings.Contains(m.Recover, "--replace-missing") {
					t.Errorf("%s: nothing restorable, but no way on: %+v", m.Repo, m)
				}
			}
			if !reflect.DeepEqual(got, c.recovery) {
				t.Errorf("recovery = %v, want %v", got, c.recovery)
			}
			if !reflect.DeepEqual(before, evictionSnapshot(t, filepath.Join(state, "repos"))) {
				t.Error("status changed the gateway's clones")
			}
		})
	}
}

func TestGatewayStatusTextNamesRestore(t *testing.T) {
	c := evictionCases()[1] // one missing, restorable
	c.setup(t)
	out, err := captureStdout(t, func() error { return gatewayStatus([]string{"327-probe"}, nil, false) })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"missing api", "recovery restorable", "worktree wt-api", "openclaw worktrees restore wt-api"} {
		if !strings.Contains(out, want) {
			t.Errorf("status text lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "missing platform-harness") {
		t.Errorf("a live checkout reported missing:\n%s", out)
	}
}

// A collection whose worktrees were all evicted has no managed worktree left;
// status without a name must still list it.
func TestGatewayStatusListsFullyEvictedCollection(t *testing.T) {
	c := evictionCases()[0]
	c.setup(t)
	out, err := captureStdout(t, func() error { return gatewayStatus(nil, nil, true) })
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]gatewayCollection
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(result["327-probe"].Missing) != 2 {
		t.Fatalf("fully evicted collection not listed with both checkouts: %s", out)
	}
}

func TestServicesRefuseMissingCheckouts(t *testing.T) {
	for _, c := range evictionCases() {
		t.Run(c.name, func(t *testing.T) {
			state := c.setup(t)
			t.Chdir(openclaw.CollectionFolder(state, "327-probe"))
			_, err := serviceContext()
			if err == nil || !strings.Contains(err.Error(), "services need every checkout") || !strings.Contains(err.Error(), "recovery "+c.recovery["api"]) {
				t.Fatalf("want an explanation of the missing checkout, got %v", err)
			}
			if strings.Contains(err.Error(), "no such file") {
				t.Errorf("bare missing-path error: %v", err)
			}
		})
	}
	t.Run("all-present", func(t *testing.T) {
		state := evictionGateway(t)
		retainedFixture(t, state, "327-probe", nil)
		t.Chdir(openclaw.CollectionFolder(state, "327-probe"))
		if err := refuseMissingGatewayCheckouts(openclaw.CollectionFolder(state, "327-probe"), "x"); err != nil {
			t.Fatalf("present checkouts refused: %v", err)
		}
	})
}

func evictionPlanWith(t *testing.T, repos []string, replace bool) (string, error) {
	t.Helper()
	discard, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	savedErr := os.Stderr
	os.Stderr = discard
	defer func() { os.Stderr = savedErr; discard.Close() }()
	return captureStdout(t, func() error {
		return addRepoIntents(repos, "327-probe", "origin/main", "", false, false, "", "", replace)
	})
}

func TestAddRepoMissingCheckoutsByRecovery(t *testing.T) {
	for _, c := range evictionCases() {
		for _, replace := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/replace=%v", c.name, replace), func(t *testing.T) {
				state := c.setup(t)
				// The collection's branch was pushed before eviction.
				gitIn(t, filepath.Join(state, "repos", "api"), "update-ref", "refs/remotes/origin/openclaw/327-probe", "HEAD")
				if !c.missing["platform-harness"] {
					liveWorktree(t, state, "platform-harness", "327-probe")
				}
				before := evictionSnapshot(t, state)
				out, err := evictionPlanWith(t, []string{"api"}, replace)
				replaceable := true
				for _, r := range c.recovery {
					replaceable = replaceable && r != RecoveryRestorable && r != RecoveryUnknown
				}
				if !replace || !replaceable {
					if err == nil || out != "" {
						t.Fatalf("want a refusal and no plan: %s %v", out, err)
					}
					if !strings.Contains(err.Error(), "missing checkout") || !strings.Contains(err.Error(), "recovery "+c.recovery["api"]) || !strings.Contains(err.Error(), "Do not rerun add-repo") {
						t.Errorf("refusal does not explain the checkout: %v", err)
					}
					if c.recovery["api"] == RecoveryRestorable && !strings.Contains(err.Error(), "openclaw worktrees restore wt-api") {
						t.Errorf("restorable refusal lacks the restore instruction: %v", err)
					}
					if replaceable && !strings.Contains(err.Error(), "origin/openclaw/327-probe") {
						t.Errorf("refusal does not name the pushed branch to continue from: %v", err)
					}
					if !reflect.DeepEqual(before, evictionSnapshot(t, state)) {
						t.Error("refusal changed state")
					}
					return
				}
				if err != nil {
					t.Fatalf("replace refused: %v", err)
				}
				var plan struct {
					Intents  []spawned `json:"intents"`
					Warnings []string  `json:"warnings"`
				}
				if err := json.Unmarshal([]byte(out[:strings.LastIndex(out, "}")+1]), &plan); err != nil {
					t.Fatalf("plan: %v\n%s", err, out)
				}
				if len(plan.Intents) != 1 || plan.Intents[0].Args.WorktreeName != "327-probe" || plan.Intents[0].Args.WorktreeBaseRef != "origin/openclaw/327-probe" {
					t.Fatalf("want one fresh api worktree continuing from the pushed branch: %s", out)
				}
				if !strings.Contains(strings.Join(plan.Warnings, "\n"), "continues from origin/openclaw/327-probe") {
					t.Errorf("plan does not say it replaces the checkout: %v", plan.Warnings)
				}
			})
		}
	}
}

func TestAddRepoReplaceWithoutPushedBranchSaysWorkIsLost(t *testing.T) {
	c := evictionCases()[4] // owner gone, no record
	state := c.setup(t)
	liveWorktree(t, state, "platform-harness", "327-probe")
	_, err := evictionPlanWith(t, []string{"api"}, false)
	if err == nil || !strings.Contains(err.Error(), "no pushed openclaw/327-probe exists") {
		t.Fatalf("refusal should say nothing was pushed: %v", err)
	}
	out, err := evictionPlanWith(t, []string{"api"}, true)
	if err != nil || !strings.Contains(out, `"worktreeBaseRef": "origin/main"`) || !strings.Contains(out, "never pushed") {
		t.Fatalf("fresh worktree from the base: %s %v", out, err)
	}
}

func TestAddRepoReplaceMissingNeedsAMissingCheckout(t *testing.T) {
	state := evictionGateway(t)
	retainedFixture(t, state, "327-probe", nil)
	if out, err := evictionPlanWith(t, []string{"api"}, true); err == nil || out != "" {
		t.Fatalf("--replace-missing without a missing checkout: %s %v", out, err)
	}
}

// A repository whose worktree of this name is live is already in the
// collection: planning it again would collide with its owner.
func TestAddRepoLiveOwnerIsNoOp(t *testing.T) {
	state := evictionGateway(t)
	for _, repo := range []string{"platform-harness", "api"} {
		liveWorktree(t, state, repo, "327-probe")
	}
	retainedFixture(t, state, "327-probe", map[string]bool{"api": true, "platform-harness": true})
	// The links now point at the live worktrees, as status keeps them.
	before := evictionSnapshot(t, state)
	out, err := evictionPlanWith(t, []string{"api"}, false)
	if err != nil {
		t.Fatalf("live owner refused: %v", err)
	}
	if strings.Contains(out, "sessions_spawn") || !strings.Contains(out, "api already in collection 327-probe: nothing to add") {
		t.Fatalf("want a no-op plan: %s", out)
	}
	if !reflect.DeepEqual(before, evictionSnapshot(t, state)) {
		t.Error("no-op plan changed state")
	}
	// Another repository is still planned beside the live one.
	out, err = evictionPlanWith(t, []string{"api", "web"}, false)
	if err != nil || strings.Count(out, `"tool": "sessions_spawn"`) != 1 || !strings.Contains(out, `"repo": "web"`) || !strings.Contains(out, "not added again") {
		t.Fatalf("want web only: %s %v", out, err)
	}
}

func TestServicesRenderRefusesAndProjectTunnelIsNotGated(t *testing.T) {
	c := evictionCases()[1]
	state := c.setup(t)
	t.Chdir(openclaw.CollectionFolder(state, "327-probe"))
	var asJSON bool
	root := &cobra.Command{Use: "taba", SilenceUsage: true, SilenceErrors: true}
	addRuntimeCommands(root, &asJSON)
	root.SetArgs([]string{"svc", "render", "--dry-run"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "rendering reads every checkout") || !strings.Contains(err.Error(), "recovery restorable") {
		t.Fatalf("render: want the missing-checkout explanation, got %v", err)
	}
	// Configuring a project tunnel needs no checkout.
	if _, err := startContext(); err != nil {
		t.Fatalf("startContext gated by a missing checkout: %v", err)
	}
}

func TestAddRepoReplaceKeepsRecordedBase(t *testing.T) {
	c := evictionCases()[2] // expired snapshot
	state := c.setup(t)
	liveWorktree(t, state, "platform-harness", "327-probe")
	api := filepath.Join(state, "repos", "api")
	gitIn(t, api, "update-ref", "refs/remotes/origin/release/2", "HEAD")
	if err := openclaw.RecordBase(api, "327-probe", "release/2"); err != nil {
		t.Fatal(err)
	}
	recorded := openclaw.RecordedBase(api, "327-probe")
	out, err := evictionPlanWith(t, []string{"api"}, true)
	if err != nil || !strings.Contains(out, "sessions_spawn") {
		t.Fatalf("replace: %s %v", out, err)
	}
	if got := openclaw.RecordedBase(api, "327-probe"); got != recorded || recorded == "" {
		t.Fatalf("publication base changed from %q to %q", recorded, got)
	}
}

func TestAddRepoReplaceMissingHarnessAndWarnsForTheRest(t *testing.T) {
	t.Run("harness-replaced", func(t *testing.T) {
		c := evictionCase{name: "all-gone", missing: map[string]bool{"api": true, "platform-harness": true},
			records: func(string) []map[string]any { return nil }}
		state := c.setup(t)
		gitIn(t, filepath.Join(state, "repos", "api"), "update-ref", "refs/remotes/origin/openclaw/327-probe", "HEAD")
		out, err := evictionPlanWith(t, []string{"api"}, true)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(out, `"tool": "sessions_spawn"`) != 2 || !strings.Contains(out, "api continues from origin/openclaw/327-probe") ||
			!strings.Contains(out, "platform-harness starts afresh") || strings.Contains(out, "still missing") {
			t.Fatalf("want the harness and api replaced: %s", out)
		}
	})
	t.Run("unrequested-still-missing", func(t *testing.T) {
		c := evictionCases()[4] // api: no record
		state := c.setup(t)
		liveWorktree(t, state, "platform-harness", "327-probe")
		out, err := evictionPlanWith(t, []string{"web"}, true)
		if err != nil || !strings.Contains(out, `"repo": "web"`) || !strings.Contains(out, "api is still missing: add it too to replace it") {
			t.Fatalf("want web planned and api still missing: %s %v", out, err)
		}
	})
}

func TestAddRepoReplaceWithoutPushStartsFromRecordedBase(t *testing.T) {
	c := evictionCases()[4] // owner gone, nothing pushed
	state := c.setup(t)
	liveWorktree(t, state, "platform-harness", "327-probe")
	api := filepath.Join(state, "repos", "api")
	gitIn(t, api, "update-ref", "refs/remotes/origin/release/2", "HEAD")
	if err := openclaw.RecordBase(api, "327-probe", "release/2"); err != nil {
		t.Fatal(err)
	}
	out, err := evictionPlanWith(t, []string{"api"}, true)
	if err != nil || !strings.Contains(out, `"worktreeBaseRef": "origin/release/2"`) || !strings.Contains(out, "starts afresh from origin/release/2") {
		t.Fatalf("want the fresh worktree to start from the recorded base: %s %v", out, err)
	}
	if got := openclaw.RecordedBase(api, "327-probe"); got != "release/2" {
		t.Fatalf("recorded base changed to %q", got)
	}
}

func TestGatewayStatusInSandboxReadsNoRecords(t *testing.T) {
	c := evictionCases()[1]
	c.setup(t)
	stubNativeWorktrees(t, "", nil)
	listNativeWorktrees = func() ([]byte, error) { t.Fatal("a sandbox read the gateway's worktree records"); return nil, nil }
	t.Setenv(openclaw.GatewayGitEnv, "http://127.0.0.1:9/sandbox-gateway")
	out, err := captureStdout(t, func() error { return gatewayStatus([]string{"327-probe"}, nil, true) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, `"missing"`) {
		t.Fatalf("sandbox status reported local evidence: %s", out)
	}
}

func TestMissingForMatchesTheSameRepositoryOnly(t *testing.T) {
	missing := []missingCheckout{{Repo: "api", remote: "https://github.com/example-org/api.git"}}
	if missingFor(missing, "api", "https://github.com/other-org/api.git") != nil {
		t.Error("a different repository with the same short name replaced the checkout")
	}
	if missingFor(missing, "service-api", "git@github.com:example-org/api.git") == nil {
		t.Error("the same repository by another URL form was not matched")
	}
	if missingFor(missing, "api", "") == nil {
		t.Error("a project name without a URL was not matched by name")
	}
}

// A worker's fresh worktree starts from its task's work, not from the
// worker's recorded publication base, when nothing of its own was pushed.
func TestAddRepoReplaceWorkerKeepsTaskStart(t *testing.T) {
	state := evictionGateway(t)
	stubNativeWorktrees(t, nativeListing(t), nil) // no record: owner gone
	retainedFixture(t, state, "327-probe--probe", map[string]bool{"api": true})
	api := filepath.Join(state, "repos", "api")
	gitIn(t, api, "branch", "openclaw/327-probe", "HEAD") // the task's unpushed work
	gitIn(t, api, "update-ref", "refs/remotes/origin/release/2", "HEAD")
	for _, name := range []string{"327-probe", "327-probe--probe"} {
		if err := openclaw.RecordBase(api, name, "release/2"); err != nil {
			t.Fatal(err)
		}
	}
	var out string
	var err error
	out, err = captureStdout(t, func() error {
		return addRepoIntents([]string{"api"}, "327-probe", "", "", false, false, "probe", "synthetic task", true)
	})
	if err != nil || !strings.Contains(out, `"worktreeBaseRef": "openclaw/327-probe"`) {
		t.Fatalf("worker replacement should start from the task's branch: %s %v", out, err)
	}
}
