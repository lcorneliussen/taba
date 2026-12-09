package taba

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func addRefusedSecret(t *testing.T, c *Context) {
	t.Helper()
	fixtureFile(t, filepath.Join(c.ConfigRoot, "widget", "secrets.txt"), "fixture secret\n", 0600)
	fixtureFile(t, filepath.Join(c.ConfigRoot, "widget", "public.txt"), "fixture secret\n", 0600)
	source := filepath.Join(c.Workspace, "source-widget")
	fixtureGit(t, "-C", source, "checkout", "-q", "-b", "beta")
	fixtureFile(t, filepath.Join(source, ".gitignore"), "secrets.txt\npublic.txt\n", 0644)
	fixtureGit(t, "-C", source, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qam", "ignore public.txt")
	fixtureGit(t, "-C", source, "checkout", "-q", "main")
	fixtureGit(t, "--git-dir="+filepath.Join(c.Workspace, ".bare", "widget.git"), "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*")
}

func TestAddRepositoriesFinishesSetupAndReportsRefusedSecrets(t *testing.T) {
	c := newWorkspaceFixture(t)
	t.Setenv("TABA_CONFIG_ROOT", c.ConfigRoot)
	addRefusedSecret(t, c)
	base, err := c.NewCollection(NewOptions{Slug: "existing"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := OpenCollection(base.Collection)
	if err != nil {
		t.Fatal(err)
	}
	result, err := target.AddRepositories(AddRepoOptions{Repos: []string{"widget"}})
	var refusal *SecretRefusalError
	if !errors.As(err, &refusal) || !slices.Equal(refusal.Paths, []string{"widget/public.txt"}) {
		t.Fatalf("want a refusal naming widget/public.txt, got %v", err)
	}
	if !strings.Contains(err.Error(), "REFUSED (not gitignored): widget/public.txt") {
		t.Fatalf("refusal does not name the path: %v", err)
	}
	if len(result.Added) != 1 {
		t.Fatalf("added repositories lost: %+v", result)
	}
	worktree := filepath.Join(base.Collection, "widget")
	if info, err := os.Lstat(filepath.Join(worktree, "secrets.txt")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("ignored secret not linked: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(worktree, "public.txt")); !os.IsNotExist(err) {
		t.Fatalf("refused secret was linked: %v", err)
	}
	if init, err := os.ReadFile(filepath.Join(worktree, "init-ran")); err != nil || !strings.HasSuffix(string(init), "secret-present") {
		t.Fatalf("init hook did not run after the refusal: %q %v", init, err)
	}
	if _, err := os.Stat(filepath.Join(base.Collection, ".claude", "skills")); err != nil {
		t.Fatalf("skills were not rendered: %v", err)
	}
	drift := target.SetupDrift()
	if !slices.Contains(drift.Findings, "secrets refused (not gitignored): widget/public.txt") {
		t.Fatalf("doctor drift misses the refusal: %+v", drift)
	}
	for _, finding := range drift.Findings {
		if strings.HasPrefix(finding, "init hook") {
			t.Fatalf("completed init reported as drift: %+v", drift)
		}
	}
}

func TestAddRepositoriesKeepsRefusalWhenALaterStepFails(t *testing.T) {
	c := newWorkspaceFixture(t)
	t.Setenv("TABA_CONFIG_ROOT", c.ConfigRoot)
	addRefusedSecret(t, c)
	base, err := c.NewCollection(NewOptions{Slug: "existing"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := OpenCollection(base.Collection)
	if err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, filepath.Join(target.Harness, ".mcp-servers.yml"), "schema_version: 99\n", 0644)
	_, err = target.AddRepositories(AddRepoOptions{Repos: []string{"widget"}})
	refused, rest := SplitSecretRefusal(err)
	if rest == nil || !strings.Contains(rest.Error(), "schema_version") || refused == nil || !slices.Equal(refused.Paths, []string{"widget/public.txt"}) {
		t.Fatalf("want the MCP render failure and the refusal, got %v", err)
	}
	if n := strings.Count(err.Error(), "REFUSED (not gitignored): widget/public.txt"); n != 1 {
		t.Fatalf("refused path reported %d times: %v", n, err)
	}
}

func TestAddRepositoriesStartsOnRequestedBase(t *testing.T) {
	c := newWorkspaceFixture(t)
	t.Setenv("TABA_CONFIG_ROOT", c.ConfigRoot)
	addRefusedSecret(t, c)
	base, err := c.NewCollection(NewOptions{Slug: "existing"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := OpenCollection(base.Collection)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := target.AddRepositories(AddRepoOptions{Repos: []string{"widget"}, Base: "origin/beta", BaseReason: "develops on beta"}); err != nil {
		t.Fatalf("secrets ignored on the base were refused: %v", err)
	}
	worktree := filepath.Join(base.Collection, "widget")
	if head, beta := fixtureGit(t, "-C", worktree, "rev-parse", "HEAD"), fixtureGit(t, "-C", worktree, "rev-parse", "origin/beta"); head != beta {
		t.Fatalf("worktree not at the base: %s != %s", head, beta)
	}
	if info, err := os.Lstat(filepath.Join(worktree, "public.txt")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("secret ignored on the base not linked: %v", err)
	}
	recorded, err := target.RepositoryBase("widget")
	if err != nil || recorded.Source != "collection" || recorded.EffectiveRef != "origin/beta" || recorded.Reason != "develops on beta" {
		t.Fatalf("base not recorded: %+v %v", recorded, err)
	}
}

func TestAddRepositoriesHonorsBaseSetBeforehand(t *testing.T) {
	c := newWorkspaceFixture(t)
	t.Setenv("TABA_CONFIG_ROOT", c.ConfigRoot)
	addRefusedSecret(t, c)
	base, err := c.NewCollection(NewOptions{Slug: "existing"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := OpenCollection(base.Collection)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := target.SetRepositoryBase("widget", "origin/beta", "develops on beta"); err != nil {
		t.Fatal(err)
	}
	if _, err := target.AddRepositories(AddRepoOptions{Repos: []string{"widget"}}); err != nil {
		t.Fatalf("existing collection base was not used: %v", err)
	}
}

func TestAddRepositoriesRestoresBasesWhenCheckoutRollsBack(t *testing.T) {
	c := newWorkspaceFixture(t)
	base, err := c.NewCollection(NewOptions{Slug: "existing"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := OpenCollection(base.Collection)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := target.AddRepositories(AddRepoOptions{Repos: []string{"widget"}, Base: "origin/missing"}); err == nil {
		t.Fatal("checkout of a missing base succeeded")
	}
	if recorded, err := target.RepositoryBase("widget"); err != nil || recorded.Source == "collection" {
		t.Fatalf("base of a rolled-back add was kept: %+v %v", recorded, err)
	}
}

func TestNewCollectionFinishesAndReportsRefusedSecrets(t *testing.T) {
	c := newWorkspaceFixture(t)
	t.Setenv("TABA_CONFIG_ROOT", c.ConfigRoot)
	addRefusedSecret(t, c)
	result, err := c.NewCollection(NewOptions{Slug: "demo", Repos: []string{"widget"}})
	var refusal *SecretRefusalError
	if !errors.As(err, &refusal) || !slices.Equal(refusal.Paths, []string{"widget/public.txt"}) {
		t.Fatalf("want a refusal naming widget/public.txt, got %v", err)
	}
	for _, path := range []string{"HANDOFF.md", "widget/init-ran", "widget/secrets.txt"} {
		if _, err := os.Lstat(filepath.Join(result.Collection, path)); err != nil {
			t.Errorf("setup stopped at the refusal; missing %s: %v", path, err)
		}
	}
}

func TestSetupDriftReportsIncompleteInit(t *testing.T) {
	c := newWorkspaceFixture(t)
	t.Setenv("TABA_CONFIG_ROOT", c.ConfigRoot)
	result, err := c.NewCollection(NewOptions{Slug: "demo", Repos: []string{"widget"}})
	if err != nil {
		t.Fatal(err)
	}
	target, err := OpenCollection(result.Collection)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(result.Collection, setupStateFile)); !os.IsNotExist(err) {
		t.Fatalf("completed setup left a record: %v", err)
	}
	if err := target.markInitPending([]string{"widget"}); err != nil {
		t.Fatal(err)
	}
	if drift := target.SetupDrift(); !slices.Contains(drift.Findings, "init hook not completed: widget (pending)") {
		t.Fatalf("pending init not reported: %+v", drift)
	}
	fixtureFile(t, filepath.Join(result.Collection, "widget", ".harness", "init.sh"), "#!/bin/sh\nexit 3\n", 0755)
	if err := target.RerunRepoInit("widget"); err == nil {
		t.Fatal("failed init hook reported success")
	}
	if drift := target.SetupDrift(); !slices.Contains(drift.Findings, "init hook not completed: widget (failed)") {
		t.Fatalf("failed init not reported: %+v", drift)
	}
	fixtureFile(t, filepath.Join(result.Collection, "widget", ".harness", "init.sh"), "#!/bin/sh\nexit 0\n", 0755)
	if err := target.RerunRepoInit("widget"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(result.Collection, setupStateFile)); !os.IsNotExist(err) {
		t.Fatalf("successful init left its record: %v", err)
	}
}

func TestDeferSecretRefusalCollectsOnlyRefusals(t *testing.T) {
	var refused *SecretRefusalError
	if err := deferSecretRefusal(&SecretRefusalError{Paths: []string{"a/x"}}, &refused); err != nil {
		t.Fatal(err)
	}
	if err := deferSecretRefusal(fmt.Errorf("wrapped: %w", &SecretRefusalError{Paths: []string{"b/y"}}), &refused); err != nil {
		t.Fatal(err)
	}
	other := errors.New("unsafe parent")
	if err := deferSecretRefusal(other, &refused); err != other {
		t.Fatalf("other error swallowed: %v", err)
	}
	if err := refusalError(refused); err == nil || !slices.Equal(refused.Paths, []string{"a/x", "b/y"}) {
		t.Fatalf("refusals not collected: %v", err)
	}
	if refusalError(nil) != nil {
		t.Fatal("no refusal is an error")
	}
}

func TestAddRepositoriesRepoBaseWithAndWithoutReason(t *testing.T) {
	for _, reason := range []string{"", "develops on beta"} {
		t.Run("reason="+reason, func(t *testing.T) {
			c := newWorkspaceFixture(t)
			t.Setenv("TABA_CONFIG_ROOT", c.ConfigRoot)
			addRefusedSecret(t, c)
			base, err := c.NewCollection(NewOptions{Slug: "existing"})
			if err != nil {
				t.Fatal(err)
			}
			target, err := OpenCollection(base.Collection)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := target.AddRepositories(AddRepoOptions{Repos: []string{"widget"}, Base: "origin/missing", RepoBases: map[string]string{"widget": "origin/beta"}, BaseReason: reason}); err != nil {
				t.Fatalf("--repo-base rejected: %v", err)
			}
			recorded, err := target.RepositoryBase("widget")
			want := reason
			if want == "" {
				want = "selected with add-repo --base"
			}
			if err != nil || recorded.EffectiveRef != "origin/beta" || recorded.Reason != want {
				t.Fatalf("per-repository base not recorded: %+v %v", recorded, err)
			}
		})
	}
}

func TestDeferSecretRefusalKeepsErrorsJoinedWithARefusal(t *testing.T) {
	install := errors.New("mise install failed")
	refused, rest := SplitSecretRefusal(errors.Join(install, &SecretRefusalError{Paths: []string{"a/x"}}))
	if rest != install || refused == nil || !slices.Equal(refused.Paths, []string{"a/x"}) {
		t.Fatalf("joined error lost or refusal not split: %v %+v", rest, refused)
	}
	wrapped := fmt.Errorf("adopt: %w", errors.Join(install, &SecretRefusalError{Paths: []string{"b/y"}}))
	if refused, rest := SplitSecretRefusal(wrapped); rest != wrapped || refused != nil {
		t.Fatalf("wrapped join must stay whole: %v %+v", rest, refused)
	}
}

func TestNewCollectionKeepsRefusalWhenALaterStepFails(t *testing.T) {
	c := newWorkspaceFixture(t)
	t.Setenv("TABA_CONFIG_ROOT", c.ConfigRoot)
	addRefusedSecret(t, c)
	source := filepath.Join(c.Workspace, "source-agent-harness")
	fixtureFile(t, filepath.Join(source, ".mcp-servers.yml"), "schema_version: 99\n", 0644)
	fixtureGit(t, "-C", source, "add", "-A")
	fixtureGit(t, "-C", source, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "invalid MCP registry")
	fixtureGit(t, "--git-dir="+filepath.Join(c.Workspace, ".bare", "agent-harness.git"), "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*")
	_, err := c.NewCollection(NewOptions{Slug: "demo", Repos: []string{"widget"}})
	refused, rest := SplitSecretRefusal(err)
	if rest == nil || !strings.Contains(err.Error(), "schema_version") || refused == nil || !slices.Equal(refused.Paths, []string{"widget/public.txt"}) {
		t.Fatalf("want the MCP render failure and the refusal, got %v", err)
	}
	if n := strings.Count(err.Error(), "REFUSED (not gitignored): widget/public.txt"); n != 1 {
		t.Fatalf("refused path reported %d times: %v", n, err)
	}
}

func TestPromoteStyleWrapReportsEachRefusalOnce(t *testing.T) {
	var refused *SecretRefusalError
	first := &SecretRefusalError{Paths: []string{"a/x"}}
	if err := deferSecretRefusal(first, &refused); err != nil {
		t.Fatal(err)
	}
	later := errors.Join(errors.New("render failed"), &SecretRefusalError{Paths: []string{"b/y"}})
	err := deferSecretRefusal(later, &refused)
	if err == nil {
		t.Fatal("render failure dropped")
	}
	got := JoinSecretRefusal(fmt.Errorf("wrapped: %w", err), refused).Error()
	for _, path := range []string{"a/x", "b/y"} {
		if n := strings.Count(got, "REFUSED (not gitignored): "+path); n != 1 {
			t.Fatalf("%s reported %d times:\n%s", path, n, got)
		}
	}
}
