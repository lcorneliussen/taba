package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"taba.sh/taba/internal/testenv"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("LIFECYCLE_FAKE"); mode != "" {
		os.Exit(fakeTaba(mode, os.Args[1:]))
	}
	testenv.Main(m)
}

func fakeBinary(t *testing.T, mode string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "taba")
	script := fmt.Sprintf("#!/bin/sh\nLIFECYCLE_FAKE=%s exec '%s' \"$@\"\n", mode, self)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func fakeTaba(mode string, args []string) int {
	cwd, _ := os.Getwd()
	say := func(format string, a ...any) { fmt.Printf(format+"\n", a...) }
	fail := func(format string, a ...any) int { fmt.Fprintf(os.Stderr, "taba: "+format+"\n", a...); return 1 }
	git := func(a ...string) error {
		out, err := exec.Command("git", a...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("git %v: %v: %s", a, err, out)
		}
		return nil
	}
	isRoot := func(dir string) bool { _, err := os.Stat(filepath.Join(dir, ".bare")); return err == nil }
	repoName := func(url string) string { return strings.TrimSuffix(filepath.Base(url), ".git") }
	checkout := func(root, collection, url, as string) error {
		owner := filepath.Join(root, ".bare", repoName(url)+".git")
		if _, err := os.Stat(owner); err != nil {
			if err := git("clone", "--quiet", "--bare", url, owner); err != nil {
				return err
			}
		}
		return git("--git-dir="+owner, "worktree", "add", "--quiet", "--detach", filepath.Join(collection, as))
	}
	members := func(root string) []string {
		entries, _ := os.ReadDir(root)
		var out []string
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				out = append(out, filepath.Join(root, e.Name()))
			}
		}
		return out
	}
	has := func(dir, name string) bool { _, err := os.Stat(filepath.Join(dir, name)); return err == nil }
	describe := func(collection string) {
		_ = os.MkdirAll(filepath.Join(collection, ".taba"), 0o755)
		_ = os.WriteFile(filepath.Join(collection, ".taba", "collection.toml"), []byte("schema_version = 1\nproject = \"..\"\n"), 0o644)
	}
	rootSelection := func() int {
		var names []string
		for _, m := range members(cwd) {
			if has(m, ".taba/collection.toml") {
				names = append(names, filepath.Base(m))
			}
		}
		switch mode {
		case "leak":
			names = append(names, "stray")
		case "narrow":
			names = names[:len(names)-1]
		}
		var rows []string
		for _, n := range names {
			if args[0] == "status" {
				rows = append(rows, fmt.Sprintf(`{"collection":%q,"name":"alpha"}`, n))
			} else {
				rows = append(rows, fmt.Sprintf(`{"kind":"repo","collection":%q,"repo":"alpha","outcome":"planned"}`, n))
			}
		}
		key := "outcomes"
		if args[0] == "status" {
			key = "repos"
		}
		say(`{%q:[%s]}`, key, strings.Join(rows, ","))
		return 0
	}
	preview := func(root bool) int {
		names := []string{filepath.Base(cwd)}
		if root {
			names = args[1:2]
			switch mode {
			case "leak":
				names = append(names, "stray")
			case "narrow":
				names = []string{filepath.Base(members(cwd)[0])}
			}
		}
		if err := exec.Command("rex", "--autostart=false", "ls", "--json").Run(); err != nil {
			return fail("%v", err)
		}
		switch mode {
		case "starts":
			_ = exec.Command("rex", "--autostart=false", "new", "synthetic").Run()
		case "records":
			_ = os.MkdirAll(filepath.Join(cwd, names[0], ".taba"), 0o755)
			_ = os.WriteFile(filepath.Join(cwd, names[0], ".taba", "agent-runtime"), []byte("rex\n"), 0o644)
		}
		var rows []string
		for _, n := range names {
			rows = append(rows, fmt.Sprintf(`{"collection":%q,"actions":["would create workspace (wide)"]}`, n))
		}
		say(`{"ok":true,"data":[%s]}`, strings.Join(rows, ","))
		return 0
	}
	fixed := !slices.Contains([]string{"rc7", "rc8", "hang", "noversion"}, mode)
	cmd := strings.Join(args, " ")
	switch {
	case cmd == "--version":
		if mode == "noversion" {
			return fail("synthetic version failure")
		}
		say("taba version 9.9.9-%s", mode)
	case cmd == "init --local --yes":
		_ = os.MkdirAll(filepath.Join(cwd, ".taba", "config"), 0o755)
		_ = os.MkdirAll(filepath.Join(cwd, ".bare"), 0o755)
		say("done: synthetic local project")
	case len(args) >= 3 && args[0] == "new" && args[1] == "--standalone":
		_ = os.MkdirAll(filepath.Join(cwd, ".bare"), 0o755)
		if err := checkout(cwd, filepath.Join(cwd, args[2]), args[3], repoName(args[3])); err != nil {
			return fail("%v", err)
		}
		root := filepath.Join(cwd, args[2], ".config")
		_ = os.WriteFile(filepath.Join(cwd, args[2], ".env.collection"), []byte("TABA_CONFIG_ROOT='"+root+"'\n"), 0o644)
	case cmd == "init --promote --dry-run":
	case len(args) == 3 && args[0] == "new":
		_ = os.MkdirAll(filepath.Join(cwd, args[1]), 0o755)
	case args[0] == "add-repo":
		for _, url := range args[1:] {
			if err := checkout(filepath.Dir(cwd), cwd, url, repoName(url)); err != nil {
				return fail("%v", err)
			}
		}
	case cmd == "init --promote --yes":
		root := cwd
		if !isRoot(root) {
			root = filepath.Dir(cwd)
		}
		if mode == "stale" && os.Getenv("TABA_CONFIG_ROOT") == filepath.Join(root, "solo-b", ".config") {
			return fail("TABA_CONFIG_ROOT in inherited environment conflicts with receiving secrets policy")
		}
		_ = os.MkdirAll(filepath.Join(root, ".taba", "config"), 0o755)
		for _, m := range members(root) {
			describe(m)
		}
	case cmd == "init --join --yes":
		if mode == "rc7" {
			return fail("unknown flag: --join")
		}
		for _, m := range members(cwd) {
			describe(m)
		}
	case cmd == "registry refresh":
		_ = os.WriteFile(filepath.Join(filepath.Dir(cwd), ".taba", "config", ".harness-repos"), []byte("# synthetic\n"), 0o644)
	case len(args) == 4 && args[0] == "init" && args[1] == "--remote":
		if !fixed && has(cwd, ".taba/config/.harness-repos") {
			return fail("this local project has its own configuration (.taba/config/.harness-repos), which would stop applying once the project repository's takes over; move it into the project repository first")
		}
		for _, m := range members(cwd) {
			if err := checkout(cwd, m, args[2], "harness"); err != nil {
				return fail("%v", err)
			}
			if mode != "rc8" && has(m, repoName(args[2])) {
				if err := git("--git-dir="+filepath.Join(cwd, ".bare", repoName(args[2])+".git"), "worktree", "remove", filepath.Join(m, repoName(args[2]))); err != nil {
					return fail("%v", err)
				}
			}
		}
		say("done: synthetic attach")
	case args[0] == "open":
		if isRoot(cwd) && (mode == "rc7" || mode == "rc8") {
			return fail("not inside a worktree collection (harness/.harness-repos.yml not found); select an explicit collection for this command")
		}
		return preview(isRoot(cwd))
	case args[0] == "status" || args[0] == "catch-up" || args[0] == "doctor" || args[0] == "svc":
		root := isRoot(cwd)
		switch {
		case mode == "hang" && args[0] == "status" && !has(os.Getenv("HOME"), "hung"):
			child := exec.Command("sleep", "3600")
			if err := child.Start(); err != nil {
				return fail("%v", err)
			}
			_ = os.WriteFile(filepath.Join(os.Getenv("HOME"), "hung"), []byte(strconv.Itoa(child.Process.Pid)), 0o644)
			_ = child.Wait()
		case root && (mode == "rc7" || mode == "rc8"):
			return fail("not inside a worktree collection (harness/.harness-repos.yml not found); select an explicit collection for this command")
		case root && args[0] != "doctor":
			return rootSelection()
		case mode == "rc7" && args[0] == "status":
			return fail("cannot read status worktree inventory")
		case mode == "rc7" && args[0] == "catch-up":
			say("| %s |  |  | failed | cannot infer target harness repository |", filepath.Base(cwd))
			return fail("catch-up needs attention; see report")
		case has(cwd, "harness") && has(cwd, "hub"):
			say(`    @declarations configuration unknown · ambiguous enlisted repository "harness"; verify registry remotes and use distinct repository directories`)
		case mode == "warn" && args[0] == "status":
			say("warning: a synthetic collector was slow")
		case args[0] == "doctor":
			say("registry        ok       synthetic")
		}
	default:
		return fail("the stand-in does not know %q", cmd)
	}
	return 0
}

func runFake(t *testing.T, mode string, extra ...string) (*Report, int, string, string) {
	t.Helper()
	if testing.Short() {
		t.Skip("drives a stand-in binary through every scenario with real git")
	}
	t.Parallel()
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "report.json")
	var stdout, stderr strings.Builder
	args := append([]string{"-binary", fakeBinary(t, mode), "-work", filepath.Join(dir, "work"), "-json", jsonPath}, extra...)
	code := run(args, &stdout, &stderr)
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("no report (exit %d): %v\n%s", code, err, stderr.String())
	}
	rep := decodeReport(t, data)
	return rep, code, string(data), filepath.Join(dir, "work")
}

func stepStatus(rep *Report, id string) string {
	i := slices.IndexFunc(rep.Steps, func(s Result) bool { return s.ID == id })
	if i < 0 {
		return "absent"
	}
	return rep.Steps[i].Status
}

func findingsFor(rep *Report, step string) []Finding {
	var out []Finding
	for _, f := range rep.Findings {
		if f.Step == step {
			out = append(out, f)
		}
	}
	return out
}

func TestFakeHealthyBuildPasses(t *testing.T) {
	rep, code, _, _ := runFake(t, "healthy")
	if code != exitPass || rep.Result != "pass" || len(rep.Findings) != 0 {
		t.Fatalf("exit %d, result %s, findings %+v", code, rep.Result, rep.Findings)
	}
	if rep.Counts.Passed != len(scenarioIDs(t)) || rep.Counts.Skipped != 0 {
		t.Fatalf("counts %+v", rep.Counts)
	}
	if rep.Binary.Version != "9.9.9-healthy" || len(rep.Binary.SHA256) != 64 {
		t.Fatalf("binary %+v", rep.Binary)
	}
}

func TestFakeRC7Failures(t *testing.T) {
	rep, code, _, _ := runFake(t, "rc7")
	if code != exitFindings || rep.Result != "fail" {
		t.Fatalf("exit %d, result %s", code, rep.Result)
	}
	for step, issue := range map[string]int{
		"fresh/member-status":     754,
		"fresh/member-catch-up":   754,
		"promote/root-doctor":     755,
		"attach-map/attach":       762,
		"promote/promoted-status": 754,
	} {
		f := findingsFor(rep, step)
		if len(f) != 1 || f[0].Check != "known-failure" || !slices.Equal(f[0].Issues, []int{issue}) || stepStatus(rep, step) != "fail" {
			t.Errorf("%s: want one known failure of #%d, got %+v", step, issue, f)
		}
	}
	for _, step := range []string{"attach-map/one-status", "attach-map/one-svc", "promote/joined-status"} {
		if got := stepStatus(rep, step); got != "skipped" {
			t.Errorf("%s is %s, want skipped", step, got)
		}
	}
	if f := findingsFor(rep, "promote/join"); len(f) != 1 || f[0].Check != "exit-code" || len(f[0].Issues) != 0 {
		t.Errorf("an unknown failure is reported without an issue: %+v", f)
	}
}

func TestFakeRC8Failures(t *testing.T) {
	rep, code, raw, _ := runFake(t, "rc8")
	if code != exitFindings {
		t.Fatalf("exit %d", code)
	}
	if strings.Contains(raw, os.TempDir()) || strings.Contains(raw, "/private/") || !strings.Contains(raw, "file://<work>/remotes/hub.git") {
		t.Fatalf("report leaks a path or lost the placeholder:\n%s", raw)
	}
	f := findingsFor(rep, "attach-checkout/one-checkout")
	if len(f) != 1 || f[0].Check != "structure" || !slices.Equal(f[0].Issues, []int{763}) || f[0].Evidence != "harness/, hub/" {
		t.Errorf("structure: %+v", f)
	}
	for _, step := range []string{"attach-checkout/two-status", "attach-checkout/two-svc"} {
		i := slices.IndexFunc(rep.Steps, func(s Result) bool { return s.ID == step })
		if f := findingsFor(rep, step); len(f) != 1 || !slices.Equal(f[0].Issues, []int{763}) || rep.Steps[i].Status != "fail" || *rep.Steps[i].ExitCode != 0 {
			t.Errorf("%s: want #763 at exit 0, got %+v", step, f)
		}
	}
	for _, step := range []string{"attach-checkout/one-status", "attach-checkout/one-svc", "fresh/member-status"} {
		if got := stepStatus(rep, step); got != "pass" {
			t.Errorf("%s is %s, want pass", step, got)
		}
	}
}

func TestFakeRootSelection(t *testing.T) {
	steps := []string{"promote/root-status", "promote/root-catch-up"}
	t.Run("rc8", func(t *testing.T) {
		rep, _, _, _ := runFake(t, "rc8")
		for _, step := range append(steps, "promote/root-open") {
			if f := findingsFor(rep, step); len(f) != 1 || f[0].Check != "known-failure" || !slices.Equal(f[0].Issues, []int{783}) {
				t.Errorf("%s: want the known #783 failure, got %+v", step, f)
			}
		}
	})
	for mode, want := range map[string]string{"leak": "selected joiner, solo-a, solo-b, stray,", "narrow": "selected joiner, solo-a,"} {
		t.Run(mode, func(t *testing.T) {
			rep, code, _, _ := runFake(t, mode)
			if code != exitFindings {
				t.Errorf("exit %d", code)
			}
			for _, step := range steps {
				f := findingsFor(rep, step)
				if len(f) != 1 || f[0].Check != "selection" || !slices.Equal(f[0].Issues, []int{783}) || !strings.HasPrefix(f[0].Message, want) || stepStatus(rep, step) != "fail" {
					t.Errorf("%s: want a #783 selection finding %q, got %+v", step, want, f)
				}
			}
			if f := findingsFor(rep, "promote/root-open"); len(f) != 1 || f[0].Check != "preview" || !strings.Contains(f[0].Message, "expected only solo-b") || stepStatus(rep, "promote/root-open") != "fail" {
				t.Errorf("promote/root-open: want a preview finding, got %+v", f)
			}
			if len(rep.Findings) != len(steps)+1 {
				t.Errorf("only the root steps should fail: %+v", rep.Findings)
			}
		})
	}
	for mode, want := range map[string]string{"starts": "did more in Rex than list sessions", "records": "recorded a runtime"} {
		t.Run(mode, func(t *testing.T) {
			rep, code, _, _ := runFake(t, mode)
			f := findingsFor(rep, "promote/root-open")
			if code != exitFindings || len(f) != 1 || f[0].Check != "preview" || !slices.Equal(f[0].Issues, []int{783}) || !strings.Contains(f[0].Message, want) {
				t.Errorf("exit %d, want %q, got %+v", code, want, f)
			}
		})
	}
}

func TestFakePromotionFromTheOtherMembersShell(t *testing.T) {
	rep, code, _, _ := runFake(t, "stale")
	if f := findingsFor(rep, "promote-shell/promote"); code != exitFindings || len(f) != 1 || f[0].Check != "exit-code" || len(rep.Findings) != 1 {
		t.Fatalf("exit %d, findings %+v", code, rep.Findings)
	}
	if got := stepStatus(rep, "promote-shell/solo-b-doctor"); got != "skipped" {
		t.Fatalf("doctor after the failed promotion is %s, want skipped", got)
	}
}

func TestFakeWarningsDoNotFail(t *testing.T) {
	rep, code, _, _ := runFake(t, "warn")
	if code != exitPass || rep.Counts.Warnings == 0 || rep.Counts.Errors != 0 {
		t.Fatalf("exit %d, counts %+v", code, rep.Counts)
	}
	if f := findingsFor(rep, "fresh/member-status"); len(f) != 1 || f[0].Severity != "warning" {
		t.Fatalf("warning: %+v", f)
	}
}

func TestFakeStepTimeout(t *testing.T) {
	began := time.Now()
	rep, code, _, work := runFake(t, "hang", "-step-timeout", "1s")
	if code != exitFindings || time.Since(began) > time.Minute {
		t.Fatalf("exit %d after %s", code, time.Since(began))
	}
	if got := stepStatus(rep, "fresh/member-status"); got != "timeout" {
		t.Fatalf("status step is %s", got)
	}
	if f := findingsFor(rep, "fresh/member-status"); len(f) != 1 || f[0].Check != "timeout" {
		t.Fatalf("findings %+v", f)
	}
	pid, err := os.ReadFile(filepath.Join(work, "home", "hung"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("ps", "-o", "stat=", "-p", string(pid)).Output(); err == nil && !strings.HasPrefix(strings.TrimSpace(string(out)), "Z") {
		t.Fatalf("the hanging command's child %s outlived the step: %s", pid, out)
	}
	if got := stepStatus(rep, "fresh/member-doctor"); got != "pass" {
		t.Fatalf("the run did not go on: doctor is %s", got)
	}
}

func TestFakeBudget(t *testing.T) {
	rep, code, _, _ := runFake(t, "hang", "-timeout", "8s")
	if code != exitIncomplete || rep.Result != "incomplete" {
		t.Fatalf("exit %d, result %s", code, rep.Result)
	}
	last := rep.Steps[len(rep.Steps)-1]
	if last.Status != "skipped" || last.Reason != "the time budget ran out" {
		t.Fatalf("last step %+v", last)
	}
}

func TestUsageErrors(t *testing.T) {
	dir := t.TempDir()
	full := filepath.Join(dir, "full")
	if err := os.MkdirAll(filepath.Join(full, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"no binary":              {},
		"missing binary":         {"-binary", filepath.Join(dir, "absent")},
		"work not empty":         {"-binary", fakeBinary(t, "healthy"), "-work", full},
		"no version":             {"-binary", fakeBinary(t, "noversion")},
		"extra arguments":        {"-binary", fakeBinary(t, "healthy"), "extra"},
		"binary and source":      {"-binary", fakeBinary(t, "healthy"), "-source", dir},
		"build without source":   {"-binary", fakeBinary(t, "healthy"), "-build", filepath.Join(dir, "out")},
		"version without source": {"-binary", fakeBinary(t, "healthy"), "-version", "1.2.3"},
		"source without a tag":   {"-source", dir},
	} {
		var stdout, stderr strings.Builder
		if code := run(args, &stdout, &stderr); code != exitUsage || stdout.Len() != 0 {
			t.Errorf("%s: exit %d, stdout %q", name, code, stdout.String())
		}
	}
}

func scenarioIDs(t *testing.T) []string {
	t.Helper()
	var ids []string
	for _, s := range scenarios(&Sandbox{Remotes: "/remotes"}) {
		ids = append(ids, s.ID)
	}
	return ids
}
