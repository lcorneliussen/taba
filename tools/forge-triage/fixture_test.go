package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taba.sh/taba/internal/testenv"
)

func TestMain(m *testing.M) { testenv.Main(m) }

var update = flag.Bool("update", false, "rewrite the golden files in testdata/golden")

var fixtureHistory = []struct {
	commit string
	day    int
	tags   []string
}{
	{"c0", 1, nil},
	{"c1", 2, nil},
	{"c2", 3, []string{"v0.1.0"}},
	{"c3", 5, nil},
	{"c4", 6, []string{"v0.2.0-rc.1", "0.2.0-edge.20260106000000.gabcdefabcdef", "not-a-release"}},
	{"c5", 8, []string{"v0.2.0-rc.2"}},
	{"c6", 10, []string{"v0.2.0"}},
	{"c7", 12, []string{"v0.3.0-rc.1"}},
	{"c8", 16, nil},
}

func fixtureRepo(t *testing.T) (string, map[string]string) {
	t.Helper()
	return fixtureRepoWith(t, nil)
}

func fixtureRepoWith(t *testing.T, extra map[string][]string) (string, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	git := func(day int, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		date := time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(1, "init", "-q", "-b", "main")
	commits := map[string]string{}
	for _, h := range fixtureHistory {
		git(h.day, "commit", "-q", "--allow-empty", "-m", h.commit)
		commits["@"+h.commit] = git(h.day, "rev-parse", "HEAD")
		for _, tag := range append(append([]string(nil), h.tags...), extra[h.commit]...) {
			git(h.day, "tag", tag)
		}
	}
	return dir, commits
}

func fixtureSnapshot(t *testing.T, name, repo string, commits map[string]string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	for i := range s.Pulls {
		if sha, ok := commits[s.Pulls[i].MergeCommit]; ok {
			s.Pulls[i].MergeCommit = sha
		}
	}
	tags, err := Git{Dir: repo}.Tags()
	if err != nil {
		t.Fatal(err)
	}
	s.Tags = tags
	path := filepath.Join(t.TempDir(), name)
	out, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func runFixture(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := runEnv(args, &out, env{api: refuseNetwork{t}, now: fixedNow}); err != nil {
		t.Fatalf("%s: %v", strings.Join(args, " "), err)
	}
	return out.String()
}

func fixedNow() time.Time { return time.Date(2026, 1, 25, 0, 0, 0, 0, time.UTC) }

type refuseNetwork struct{ t *testing.T }

func (r refuseNetwork) Query(string, map[string]any, any) error {
	r.t.Fatal("unexpected forge read")
	return nil
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./tools/forge-triage -update to create it)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the golden file (go test ./tools/forge-triage -update rewrites it):\n--- got\n%s", name, got)
	}
}
