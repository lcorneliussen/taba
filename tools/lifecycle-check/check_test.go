package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func decodeReport(t *testing.T, data []byte) *Report {
	t.Helper()
	var rep Report
	if err := json.Unmarshal(data, &rep); err != nil {
		t.Fatalf("report is not JSON: %v\n%s", err, data)
	}
	if rep.Schema != reportSchema {
		t.Fatalf("schema %q", rep.Schema)
	}
	return &rep
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "outputs", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestEvaluate(t *testing.T) {
	rootDoctor := sig(`not inside a worktree collection`, "doctor at the project root", 755)
	rootSelection := sig(`select an explicit collection for this command`, "status or catch-up at the project root", 783)
	type want struct {
		check, severity string
		issues          []int
	}
	for _, tc := range []struct {
		name, fixture string
		step          Step
		exit          int
		want          []want
	}{
		{"status of a local member (#754)", "status-inventory.txt", Step{ID: "s/status"}, 1, []want{{"known-failure", "error", []int{754}}}},
		{"catch-up row explained by #754", "catch-up-harness.txt", Step{ID: "s/catch-up"}, 1, []want{{"known-failure", "error", []int{754}}}},
		{"other failed catch-up row", "catch-up-other-failure.txt", Step{ID: "s/catch-up"}, 0, []want{{"catch-up-row", "error", nil}}},
		{"generated map refused (#762)", "attach-generated-map.txt", Step{ID: "s/attach"}, 1, []want{{"known-failure", "error", []int{762}}}},
		{"duplicate checkout at exit 0 (#763)", "svc-duplicate-checkout.txt", Step{ID: "s/svc"}, 0, []want{{"known-failure", "error", []int{763}}}},
		{"root doctor (#755)", "root-not-collection.txt", Step{ID: "s/doctor", Doctor: true, Known: []Signature{rootDoctor}}, 1, []want{{"known-failure", "error", []int{755}}}},
		{"root status, no known issue", "root-not-collection.txt", Step{ID: "s/status"}, 1, []want{{"exit-code", "error", nil}}},
		{"root status before #783", "root-not-collection.txt", Step{ID: "s/status", Known: []Signature{rootSelection}}, 1, []want{{"known-failure", "error", []int{783}}}},
		{"root status without a selector", "root-no-selection.txt", Step{ID: "s/status", Known: []Signature{rootSelection}}, 1, []want{{"exit-code", "error", nil}}},
		{"clean doctor", "doctor-clean.txt", Step{ID: "s/doctor", Doctor: true}, 0, nil},
		{"doctor problems at exit 0", "doctor-problems.txt", Step{ID: "s/doctor", Doctor: true}, 0, []want{{"doctor-row", "error", nil}, {"doctor-row", "error", nil}}},
		{"doctor rows only for doctor", "doctor-problems.txt", Step{ID: "s/status"}, 0, nil},
		{"member pin drift (#755)", "doctor-pin-drift.txt", Step{ID: "s/doctor", Doctor: true}, 0, []want{{"known-failure", "error", []int{755}}}},
		{"warning only", "status-warning.txt", Step{ID: "s/status"}, 0, []want{{"warning", "warning", nil}}},
		{"panic", "panic.txt", Step{ID: "s/status"}, 2, []want{{"known-failure", "error", nil}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Evaluate(tc.step, tc.exit, fixture(t, tc.fixture))
			if len(got) != len(tc.want) {
				t.Fatalf("got %+v", got)
			}
			for i, w := range tc.want {
				g := got[i]
				if g.Check != w.check || g.Severity != w.severity || !slices.Equal(g.Issues, w.issues) || g.Step != tc.step.ID || g.Scenario != "s" || g.Evidence == "" {
					t.Errorf("finding %d: got %+v, want %+v", i, g, w)
				}
			}
		})
	}
}

func TestSelectedCollections(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		want         []string
		fails        bool
	}{
		{"status rows", `{"repos":[{"collection":"b","name":"x"},{"collection":"a"},{"collection":"b","name":"y"}]}`, []string{"a", "b"}, false},
		{"catch-up rows", `{"outcomes":[{"kind":"fetch","collection":"a","outcome":"planned"},{"kind":"repo","collection":"a","outcome":"planned"}]}`, []string{"a"}, false},
		{"no rows", `{"repos":[]}`, nil, false},
		{"failed row", `{"outcomes":[{"collection":"a","outcome":"failed","reason":"r"}]}`, nil, true},
		{"neither", `{"collection":"a"}`, nil, true},
		{"not JSON", "taba: error", nil, true},
	} {
		got, err := selectedCollections(tc.output)
		if (err != nil) != tc.fails || !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, %v", tc.name, got, err)
		}
	}
}

func TestEvidenceIsTheMatchingLine(t *testing.T) {
	got := Evaluate(Step{ID: "s/svc"}, 0, fixture(t, "svc-duplicate-checkout.txt"))
	if len(got) != 1 || !strings.HasPrefix(got[0].Evidence, "@declarations") || strings.Contains(got[0].Evidence, "\n") {
		t.Fatalf("%+v", got)
	}
}

func TestTail(t *testing.T) {
	long := strings.Repeat("line\n", 50)
	if got := tail(long, 3, 1000); got != "…\nline\nline\nline" {
		t.Fatalf("lines: %q", got)
	}
	if got := tail(strings.Repeat("x", 20), 3, 5); got != "…xxxxx" {
		t.Fatalf("bytes: %q", got)
	}
}

func TestReportResult(t *testing.T) {
	zero := 0
	for _, tc := range []struct {
		name   string
		rep    Report
		result string
		exit   int
	}{
		{"pass", Report{Steps: []Result{{Status: "pass", ExitCode: &zero}}}, "pass", exitPass},
		{"warning passes", Report{Steps: []Result{{Status: "pass"}}, Findings: []Finding{{Severity: "warning"}}}, "pass", exitPass},
		{"error fails", Report{Steps: []Result{{Status: "fail"}}, Findings: []Finding{{Severity: "error"}}}, "fail", exitFindings},
		{"a skipped step is no pass", Report{Steps: []Result{{Status: "skipped"}}}, "fail", exitFindings},
		{"budget", Report{Steps: []Result{{Status: "skipped"}}, Incomplete: true}, "incomplete", exitIncomplete},
	} {
		tc.rep.finish()
		if tc.rep.Result != tc.result || tc.rep.ExitCode != tc.exit || tc.rep.Findings == nil {
			t.Errorf("%s: %s/%d", tc.name, tc.rep.Result, tc.rep.ExitCode)
		}
	}
}

func TestMarkdownEscapesTableCells(t *testing.T) {
	rep := Report{Binary: BinaryInfo{Version: "9.9.9"}, Steps: []Result{{ID: "s/a", Command: "taba status", Status: "fail"}},
		Findings: []Finding{{Check: "catch-up-row", Severity: "error", Step: "s/a", Issues: []int{754}, Message: "row", Evidence: "| a | failed |"}}}
	rep.finish()
	md := rep.Markdown()
	if !strings.Contains(md, `\| a \| failed \|`) || !strings.Contains(md, "#754") || !strings.Contains(md, "## Lifecycle check: fail (taba 9.9.9)") {
		t.Fatalf("%s", md)
	}
}

func TestSandboxEnvironment(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_TOKEN", "synthetic-secret")
	t.Setenv("TABA_TEST_LEAK", "synthetic")
	sb, err := newSandbox(t.Context(), fakeBinary(t, "healthy"), filepath.Join(t.TempDir(), "work"))
	if err != nil {
		t.Fatal(err)
	}
	env := strings.Join(sb.Env(), "\n")
	for _, leak := range []string{"synthetic-secret", "TABA_TEST_LEAK", "GH_TOKEN", bin} {
		if strings.Contains(env, leak) {
			t.Errorf("environment carries %s", leak)
		}
	}
	for _, want := range []string{"PATH=" + sb.Bin, "HOME=" + sb.Home, "GIT_ALLOW_PROTOCOL=file", "TABA_DEV_BUILD=off"} {
		if !slices.Contains(sb.Env(), want) {
			t.Errorf("environment lacks %s", want)
		}
	}
	if _, err := os.Lstat(filepath.Join(sb.Bin, "gh")); err == nil || slices.Contains(sb.Tools, "gh") {
		t.Error("gh is on the sandbox PATH")
	}
	if !slices.Contains(sb.Tools, "git") || sb.Version != "9.9.9-healthy" {
		t.Errorf("tools %v, version %s", sb.Tools, sb.Version)
	}
	cmd := sb.command(t.Context(), sb.Work, "git", "ls-remote", "https://example.invalid/synthetic.git")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "transport 'https' not allowed") {
		t.Errorf("git reached a network transport: %v\n%s", err, out)
	}
}

func TestHubRegistryListsEveryRemote(t *testing.T) {
	sb, err := newSandbox(t.Context(), fakeBinary(t, "healthy"), filepath.Join(t.TempDir(), "work"))
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string][]string{
		".harness-repos.yml": {"name: hub", "remote: " + sb.Remote("alpha"), "remote: " + sb.Remote("beta"), "default_ref: origin/main"},
		".taba-version":      {"9.9.9-healthy"},
	} {
		out, err := sb.command(t.Context(), sb.Work, "git", "--git-dir="+filepath.Join(sb.Remotes, "hub.git"), "show", "main:"+file).Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !strings.Contains(string(out), w) {
				t.Errorf("%s lacks %q:\n%s", file, w, out)
			}
		}
	}
}
