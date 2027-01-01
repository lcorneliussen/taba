package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/taba"
)

func openProject783(t *testing.T, layout string) (root, rexState string) {
	t.Helper()
	places := initEnv(t)
	root = filepath.Join(places, layout)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(places, "src", "alpha")
	writeFile(t, filepath.Join(source, "README.md"), "alpha\n")
	git(t, source, "init", "-q")
	git(t, source, "add", "README.md")
	git(t, source, "commit", "-qm", "synthetic")
	do := func(dir string, args ...string) {
		t.Helper()
		if out, stderr, err := initCLI(t, dir, args...); err != nil {
			t.Fatalf("%v: %v\n%s%s", args, err, out, stderr)
		}
	}
	standalone := func(name string) {
		t.Helper()
		do(root, "new", "--standalone", name, "file://"+source, "--no-open")
	}
	switch layout {
	case "fresh":
		do(root, "init", "--local", "--yes")
		do(root, "new", "one", "--no-open")
		do(root, "new", "two", "--no-open")
	case "promoted":
		standalone("one")
		standalone("two")
		do(root, "init", "--promote", "--yes")
	case "joined":
		do(root, "init", "--local", "--yes")
		do(root, "new", "one", "--no-open")
		standalone("two")
		do(filepath.Join(root, "two"), "init", "--join", "--yes")
	}
	standalone("other")
	calls := rexTestSetup(t, t.TempDir())
	return root, filepath.Join(filepath.Dir(calls), "rex-state.json")
}

func openItems783(t *testing.T, out string) []openItem {
	t.Helper()
	var result struct {
		OK   bool       `json:"ok"`
		Data []openItem `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil || !result.OK {
		t.Fatalf("%v\n%s", err, out)
	}
	return result.Data
}

func TestOpenNamesAMemberAtAProjectRoot783(t *testing.T) {
	for _, layout := range []string{"fresh", "promoted", "joined"} {
		t.Run(layout, func(t *testing.T) {
			root, state := openProject783(t, layout)
			before := treeOf(t, root)
			unchanged := func(what string) {
				t.Helper()
				if after := treeOf(t, root); !slices.Equal(before, after) {
					t.Fatalf("%s changed the project", what)
				}
				if _, err := os.Stat(state); !os.IsNotExist(err) {
					t.Fatalf("%s changed the runtime: %v", what, err)
				}
			}

			for _, args := range [][]string{{"open"}, {"open", "--all"}} {
				_, _, err := initCLI(t, root, args...)
				if err == nil || !strings.Contains(err.Error(), "members: one, two") || !strings.Contains(err.Error(), "`"+branding.Name()+" open one --dry-run`") || strings.Contains(err.Error(), "--all") {
					t.Fatalf("%v at the root: %v", args, err)
				}
			}
			if _, _, err := initCLI(t, root, "open", "two", "--runtime", "unknown", "--dry-run"); err == nil || !strings.Contains(err.Error(), `--runtime "unknown": expected herdr, rex`) {
				t.Fatalf("an unknown runtime: %v", err)
			}
			for _, dir := range []string{root, filepath.Join(root, "one")} {
				for _, bad := range []string{"other", "absent"} {
					for _, names := range [][]string{{bad}, {bad, "one", "two"}, {"one", bad, "two"}, {"one", "two", bad}} {
						args := append(append([]string{"open"}, names...), "--runtime", "rex", "--no-agent", "--no-status", "--no-browse")
						if out, _, err := initCLI(t, dir, args...); err == nil || !strings.Contains(err.Error(), bad) || out != "" {
							t.Errorf("%v in %s: %v\n%s", names, filepath.Base(dir), err, out)
						}
					}
				}
			}
			unchanged("a refused open")

			fromRoot, _, err := initCLI(t, root, "open", "two", "--runtime", "rex", "--dry-run", "--json")
			if err != nil {
				t.Fatal(err)
			}
			inside, _, err := initCLI(t, filepath.Join(root, "two"), "open", "--runtime", "rex", "--dry-run", "--json")
			if err != nil {
				t.Fatal(err)
			}
			if fromRoot != inside {
				t.Fatalf("the preview differs:\n%s\n%s", fromRoot, inside)
			}
			if items := openItems783(t, fromRoot); len(items) != 1 || items[0].Collection != "two" || items[0].Error != "" || !slices.Equal(items[0].Actions, []string{"would create workspace (wide)"}) {
				t.Fatalf("preview: %+v", items)
			}
			unchanged("a preview")

			out, _, err := initCLI(t, root, "open", "two", "--runtime", "rex", "--no-agent", "--no-status", "--no-browse", "--json")
			if err != nil {
				t.Fatal(err)
			}
			if items := openItems783(t, out); len(items) != 1 || items[0].Collection != "two" {
				t.Fatalf("opened: %+v", items)
			}
			var windows []string
			for _, s := range rexTestRead(t).Sessions {
				for _, w := range s.Windows {
					windows = append(windows, w.Label)
				}
			}
			if !slices.Equal(windows, []string{"two"}) {
				t.Fatalf("Rex windows: %v", windows)
			}
			for name, want := range map[string]string{"one": "", "two": "rex", "other": ""} {
				if kind, err := taba.CollectionRuntime(filepath.Join(root, name)); err != nil || kind != want {
					t.Fatalf("%s records %q, want %q: %v", name, kind, want, err)
				}
			}
			if _, stderr, err := initCLI(t, root, "open", "two", "--runtime", "herdr"); err == nil || !strings.Contains(stderr, "close that workspace first") {
				t.Fatalf("a move while open in Rex: %v\n%s", err, stderr)
			}
		})
	}
}

func TestCatchUpReportsARefusedList783(t *testing.T) {
	root, _ := openProject783(t, "fresh")
	one := filepath.Join(root, "one")
	before := treeOf(t, root)
	out, _, err := initCLI(t, one, "catch-up", "one", "other", "absent", "--json")
	if err == nil || !strings.Contains(err.Error(), "init --join` inside an ad-hoc collection makes it a member") {
		t.Fatalf("a list with a non-member: %v", err)
	}
	var report taba.CatchUpReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var rows []string
	for _, row := range report.Outcomes {
		rows = append(rows, row.Collection+" "+row.Outcome)
	}
	if report.ExitStatus != 1 || !slices.Equal(rows, []string{"other failed", "absent failed"}) {
		t.Fatalf("report: %+v", report)
	}
	if after := treeOf(t, root); !slices.Equal(before, after) {
		t.Fatal("a refused catch-up changed the project")
	}
}

func TestStatusNamesAProjectMember783(t *testing.T) {
	root, _ := openProject783(t, "promoted")
	for _, dir := range []string{root, filepath.Join(root, "one")} {
		live := func(name string) statusDiscoveredMsg {
			return statusStartupModel{ctx: t.Context(), cwd: dir, args: []string{name}}.Init()().(statusDiscoveredMsg)
		}
		out, stderr, err := initCLI(t, dir, "status", "two", "--local", "--no-fetch", "--json")
		if err != nil {
			t.Fatalf("in %s: %v\n%s", filepath.Base(dir), err, stderr)
		}
		var snapshot taba.StatusSnapshot
		if err := json.Unmarshal([]byte(out), &snapshot); err != nil {
			t.Fatal(err)
		}
		if len(snapshot.Repos) != 1 || snapshot.Repos[0].Collection != "two" {
			t.Fatalf("in %s: %+v", filepath.Base(dir), snapshot.Repos)
		}
		if msg := live("two"); msg.err != nil || filepath.Base(msg.receiver.Collection) != "two" {
			t.Fatalf("live view in %s: %+v", filepath.Base(dir), msg)
		}
		for name, want := range map[string]string{"other": "not a member collection", "absent": "no member collection absent"} {
			if out, _, err := initCLI(t, dir, "status", name, "--local", "--no-fetch", "--json"); err == nil || !strings.Contains(err.Error(), want) || out != "" {
				t.Errorf("%s in %s: %v\n%s", name, filepath.Base(dir), err, out)
			}
			if msg := live(name); msg.err == nil || !strings.Contains(msg.err.Error(), want) {
				t.Errorf("live %s in %s: %v", name, filepath.Base(dir), msg.err)
			}
		}
	}
}
