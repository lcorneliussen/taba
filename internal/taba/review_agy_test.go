package taba

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func resetReviewAgyCapability(t *testing.T) {
	t.Helper()
	reset := func() {
		reviewAgyHelp = struct {
			once sync.Once
			err  error
		}{}
	}
	reset()
	t.Cleanup(reset)
}

var reviewAgyFullHelp = strings.Join(append([]string{"--print", "--model", "--effort"}, reviewAgyLaunchFlags...), " ")

// fakeReviewAgy installs an agy client that prints the given help on stderr,
// as agy does. Any other call appends its working directory, arguments and
// stdin to the returned record. In mode "ok" it writes passing findings for
// the code concern in its working directory and prints an agy JSON result; in
// mode "error" it prints a failed result and still exits 0, as agy does. Any
// other mode is printed as the result.
func fakeReviewAgy(t *testing.T, help, mode string) (record string) {
	t.Helper()
	bin := t.TempDir()
	record = filepath.Join(t.TempDir(), "agy.record")
	script := "#!/bin/sh\nif [ \"$1\" = --help ]; then printf '%s\\n' '" + help + "' >&2; exit 0; fi\n" +
		"{ pwd -P; printf '%s\\n' \"$@\"; echo STDIN; cat; echo; echo END; } >> '" + record + "'\n"
	switch mode {
	case "ok":
		script += "printf '{\"concern\":\"code\",\"status\":\"ok\",\"notes\":\"agy\",\"findings\":[]}\\n' > findings/code.json\n" +
			"printf 'jetski: notice\\n{\"conversation_id\":\"c\",\"status\":\"SUCCESS\",\"response\":\"done\",\"num_turns\":2,\"usage\":{\"input_tokens\":120,\"output_tokens\":30,\"thinking_tokens\":5,\"cache_read_tokens\":40}}\\n'\n"
	case "error":
		script += "printf '{\"conversation_id\":\"\",\"status\":\"ERROR\",\"response\":\"\",\"error\":\"synthetic agy failure\"}\\n'\n"
	default:
		script += "printf '%s\\n' '" + mode + "'\n"
	}
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return record
}

// reviewPathWithout returns PATH without directories that hold the named
// executable.
func reviewPathWithout(t *testing.T, name string) string {
	t.Helper()
	var keep []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			continue
		}
		keep = append(keep, dir)
	}
	return strings.Join(keep, string(os.PathListSeparator))
}

func privateAgyBundle(t *testing.T, f reviewSentinelFixture, concern string) ReviewBundle {
	t.Helper()
	path := filepath.Join(f.collection, "harness", "review", "concerns", "code.md")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(concern), 0644); err != nil {
		t.Fatal(err)
	}
	bundle, err := f.c.BuildReviewBundle(ReviewBundleOptions{Repo: "app", Base: "main", Private: true, NoCatchUp: true})
	if err != nil || bundle.Manifest.Public {
		t.Fatalf("private bundle: %+v %v", bundle.Manifest, err)
	}
	return bundle
}

func readReviewFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestDefaultWordingConcernIsBundledForEveryChange(t *testing.T) {
	body, err := ReadDefault("review/concerns/wording.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, changed := range []string{"README.md\n", "cmd/app/main.go\n", "release-notes/unreleased/1-fix.md\n"} {
		if !reviewConcernApplies(text, changed) {
			t.Fatalf("wording concern skipped a change to %s", changed)
		}
	}
	// What it reads and what it must produce for each finding.
	for _, want := range []string{"id: wording\n", "prefer: agy\n", "`pr.md`", "release-note", "error and warning messages", "help", "jargon", "rewrite in `suggestion`", "**major**", "Do not use **blocker**", "accurate technical detail"} {
		if !strings.Contains(text, want) {
			t.Errorf("wording concern does not cover %q", want)
		}
	}

	// A target without its own concerns gets the CLI defaults, wording included.
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-b", "main"}, {"config", "user.name", "Fixture"}, {"config", "user.email", "fixture@example.invalid"}, {"commit", "--allow-empty", "-m", "base"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	base, err := reviewGit(repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "concerns"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Context{}).copyPublicReviewConcerns(dir, repo, strings.TrimSpace(string(base)), "docs/guide.md\n"); err != nil {
		t.Fatal(err)
	}
	if got := readReviewFile(t, filepath.Join(dir, "concerns", "wording.md")); got != text {
		t.Fatalf("bundled wording concern differs from the default:\n%s", got)
	}
}

// A target without concerns of its own reviews with the CLI defaults,
// wording among them; --only selects it alone. Under a custom launcher its agy
// preference is not used, and the run log says why.
func TestWordingConcernRunsAloneWithOnly(t *testing.T) {
	f := newReviewSentinelFixtureConcern(t, "")
	bundle := f.bundle(t)
	if _, err := os.Stat(filepath.Join(bundle.Dir, "concerns", "wording.md")); err != nil {
		t.Fatalf("public bundle lacks the wording concern: %v", err)
	}
	opt := reviewSentinelOptions
	opt.Only = []string{"wording"}
	if _, err := f.c.RunReviewBundle(bundle.Dir, opt); err != nil {
		t.Fatal(err)
	}
	// Only the wording reviewer and the lead were started; the concerns not
	// run are recorded as missing coverage, as for any --only run.
	prompts, _ := filepath.Glob(filepath.Join(bundle.Dir, ".prompts", "*.md"))
	if len(prompts) != 2 || filepath.Base(prompts[0]) != "lead.md" || filepath.Base(prompts[1]) != "wording.md" {
		t.Fatalf("--only wording started %v", prompts)
	}
	if got := readReviewFile(t, filepath.Join(bundle.Dir, "findings", "wording.json")); !strings.Contains(got, `"status":"ok"`) {
		t.Fatalf("wording findings: %s", got)
	}
	log := readReviewFile(t, filepath.Join(bundle.Dir, "run.log"))
	if !strings.Contains(log, "note wording: prefers agy, but a custom launcher (TABA_REVIEW_AGENT_CMD) runs every reviewer; using test:\ndone wording with test\n") {
		t.Fatalf("run.log: %s", log)
	}
}

// Every agy option the public context would need exists, yet agy still loads
// instructions and skills it cannot be told to skip: public review refuses an
// explicit agy spec before any reviewer starts, and never launches agy.
func TestPublicReviewRefusesAgy(t *testing.T) {
	f := newReviewSentinelFixture(t)
	t.Setenv("TABA_REVIEW_AGENT_CMD", "")
	resetReviewClaudeCapability(t)
	resetReviewAgyCapability(t)
	fakeReviewClaude(t, strings.Join(reviewClaudeContextFlags, " "))
	record := fakeReviewAgy(t, reviewAgyFullHelp, "ok")
	bundle := f.bundle(t)
	for _, tier := range []string{"strong", "standard", "fast", "lead"} {
		opt := reviewSentinelOptions
		opt.Strong, opt.Standard, opt.Fast, opt.Lead = "claude:opus", "claude:sonnet", "claude:haiku", "claude:opus"
		switch tier {
		case "strong":
			opt.Strong = "agy:"
		case "standard":
			opt.Standard = "agy:gemini-test claude:sonnet"
		case "fast":
			opt.Fast = "agy"
		case "lead":
			opt.Lead = "claude:opus,agy:gemini-test"
		}
		_, err := f.c.RunReviewBundle(bundle.Dir, opt)
		if err == nil || !strings.Contains(err.Error(), "taba cannot establish one for agy") || !strings.Contains(err.Error(), "GEMINI.md") || !strings.Contains(err.Error(), "claude:<model>") {
			t.Fatalf("%s tier agy was not refused with guidance: %v", tier, err)
		}
	}
	if _, err := os.Stat(record); err == nil {
		t.Fatalf("public review launched agy: %s", readReviewFile(t, record))
	}
	if _, err := os.Stat(filepath.Join(bundle.Dir, "findings", "code.json")); err == nil {
		t.Fatal("a refused run still launched reviewers")
	}
}

// A concern that prefers agy falls back in public review to its tier client,
// says so, and agy is never started.
func TestPublicReviewPreferenceFallsBackFromAgy(t *testing.T) {
	f := newReviewSentinelFixtureConcern(t, "---\nid: code\napplies: '*.go'\nprefer: agy\n---\nReview code.\n")
	t.Setenv("TABA_REVIEW_AGENT_CMD", "")
	resetReviewClaudeCapability(t)
	resetReviewAgyCapability(t)
	claude := fakeReviewClaude(t, strings.Join(reviewClaudeContextFlags, " "))
	agy := fakeReviewAgy(t, reviewAgyFullHelp, "ok")
	bundle := f.bundle(t)
	opt := reviewSentinelOptions
	opt.Strong, opt.Standard, opt.Fast, opt.Lead = "claude:opus", "claude:sonnet", "claude:haiku", "claude:opus"
	if _, err := f.c.RunReviewBundle(bundle.Dir, opt); err == nil {
		t.Fatal("a failing client produced a passing run")
	}
	if _, err := os.Stat(agy); err == nil {
		t.Fatalf("public review launched agy: %s", readReviewFile(t, agy))
	}
	if _, err := os.Stat(claude); err != nil {
		t.Fatal("the tier client did not run in place of agy")
	}
	log := readReviewFile(t, filepath.Join(bundle.Dir, "run.log"))
	if !strings.Contains(log, "note code: prefers agy, which public review cannot run in an isolated context; using claude:sonnet") {
		t.Fatalf("run.log does not explain the fallback: %s", log)
	}
	var stats reviewRunStats
	if err := json.Unmarshal([]byte(readReviewFile(t, filepath.Join(bundle.Dir, "stats", "code.json"))), &stats); err != nil || stats.Agent != "claude" {
		t.Fatalf("code concern stats: %+v %v", stats, err)
	}
}

// Private review launches agy headless with the prompt on stdin, its working
// directory in the run's stage, the worktree added for reading and denied for
// writing, and records agy's usage.
func TestPrivateReviewAgyLaunch(t *testing.T) {
	f := newReviewSentinelFixture(t)
	t.Setenv("TABA_REVIEW_AGENT_CMD", "")
	t.Setenv("HARNESS_REVIEW_AGY_EFFORT", "high")
	resetReviewAgyCapability(t)
	record := fakeReviewAgy(t, reviewAgyFullHelp, "ok")
	bundle := privateAgyBundle(t, f, "---\nid: code\napplies: '*.go'\n---\nReview code.\n")
	opt := reviewSentinelOptions
	opt.Standard, opt.Only = "agy:gemini-test", []string{"code"}
	// The run itself fails: its lead uses the test: agent, which taba does
	// not support. This test checks only how the concern launched agy.
	_, _ = f.c.RunReviewBundle(bundle.Dir, opt)
	data := readReviewFile(t, record)
	head, stdin, _ := strings.Cut(data, "\nSTDIN\n")
	lines := strings.Split(head, "\n")
	cwd, argv := lines[0], lines[1:]
	if !strings.HasSuffix(cwd, filepath.Base(bundle.Dir)) || !strings.Contains(cwd, reviewStagePrefix) {
		t.Fatalf("agy did not run in the run's stage: %s", cwd)
	}
	worktree := bundle.Manifest.RepoDir
	joined := strings.Join(argv, " ")
	for _, want := range []string{"--output-format json", "--model gemini-test", "--effort high", "--mode accept-edits", "--sandbox", "--disable-slash-commands", "--add-dir " + worktree} {
		if !strings.Contains(joined, want) {
			t.Errorf("agy launched without %s: %s", want, joined)
		}
	}
	for _, arg := range argv {
		if arg == "-p" || strings.HasPrefix(arg, "--print") || strings.HasPrefix(arg, "--prompt") || arg == "--dangerously-skip-permissions" {
			t.Fatalf("agy received %s: %s", arg, joined)
		}
	}
	var settings struct {
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	for i, arg := range argv {
		if arg == "--settings" && i+1 < len(argv) {
			if err := json.Unmarshal([]byte(argv[i+1]), &settings); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !containsString(settings.Permissions.Deny, "write_file("+worktree+")") {
		t.Fatalf("agy may edit the worktree: %+v", settings)
	}
	if !strings.Contains(stdin, "`code`") || !strings.Contains(stdin, filepath.Join("findings", "code.json")) {
		t.Fatalf("agy did not receive the concern prompt on stdin: %s", stdin)
	}
	var stats reviewRunStats
	if err := json.Unmarshal([]byte(readReviewFile(t, filepath.Join(bundle.Dir, "stats", "code.json"))), &stats); err != nil {
		t.Fatal(err)
	}
	if stats.Agent != "agy" || stats.Model != "gemini-test" || stats.Status != "ok" || stats.InputTokens == nil || *stats.InputTokens != 120 || stats.OutputTokens == nil || *stats.OutputTokens != 35 || stats.Turns == nil || *stats.Turns != 2 {
		t.Fatalf("agy stats: %+v", stats)
	}
	if got := readReviewFile(t, filepath.Join(bundle.Dir, "findings", "code.json")); !strings.Contains(got, `"notes":"agy"`) {
		t.Fatalf("agy findings did not return: %s", got)
	}
}

// agy can report a failed turn and still exit 0; the concern fails.
func TestPrivateReviewAgyReportedErrorFailsConcern(t *testing.T) {
	f := newReviewSentinelFixture(t)
	t.Setenv("TABA_REVIEW_AGENT_CMD", "")
	resetReviewAgyCapability(t)
	fakeReviewAgy(t, reviewAgyFullHelp, "error")
	bundle := privateAgyBundle(t, f, "---\nid: code\napplies: '*.go'\n---\nReview code.\n")
	opt := reviewSentinelOptions
	opt.Standard, opt.Only = "agy:", []string{"code"}
	_, _ = f.c.RunReviewBundle(bundle.Dir, opt)
	if log := readReviewFile(t, filepath.Join(bundle.Dir, "run.log")); !strings.Contains(log, "ERROR code: no usable result from agy (agy reported a failed result)") || strings.Contains(log, "synthetic agy failure") {
		t.Fatalf("agy failure was not reported: %s", log)
	}
}

// An agy without the options the launch depends on is refused, naming them.
func TestPrivateReviewRefusesAgyWithoutLaunchOptions(t *testing.T) {
	f := newReviewSentinelFixture(t)
	t.Setenv("TABA_REVIEW_AGENT_CMD", "")
	resetReviewAgyCapability(t)
	record := fakeReviewAgy(t, "--print --output-format --model --add-dir", "ok")
	bundle := privateAgyBundle(t, f, "---\nid: code\napplies: '*.go'\n---\nReview code.\n")
	opt := reviewSentinelOptions
	opt.Standard, opt.Only = "agy:", []string{"code"}
	_, _ = f.c.RunReviewBundle(bundle.Dir, opt)
	log := readReviewFile(t, filepath.Join(bundle.Dir, "run.log"))
	if !strings.Contains(log, "ERROR code: no usable result from agy (the agy client lacks options --mode, --sandbox, --disable-slash-commands, --settings") || !strings.Contains(log, "update agy") {
		t.Fatalf("incapable agy was not refused: %s", log)
	}
	if _, err := os.Stat(record); err == nil {
		t.Fatal("incapable agy was launched")
	}
}

// A private concern that prefers agy runs with agy first when it is
// installed, and with its tier chain, explained, when it is not. A comment
// after the preference is not part of it.
func TestPrivateReviewPreferenceUsesAgyWhenAvailable(t *testing.T) {
	const concern = "---\nid: code\napplies: '*.go'\nprefer: agy:gemini-pref   # or agy:\n---\nReview code.\n"
	t.Run("installed", func(t *testing.T) {
		f := newReviewSentinelFixture(t)
		t.Setenv("TABA_REVIEW_AGENT_CMD", "")
		resetReviewAgyCapability(t)
		record := fakeReviewAgy(t, reviewAgyFullHelp, "ok")
		bundle := privateAgyBundle(t, f, concern)
		t.Setenv("HARNESS_REVIEW_STANDARD", "test:")
		opt := reviewSentinelOptions
		opt.Standard = ""
		opt.Only = []string{"code"}
		_, _ = f.c.RunReviewBundle(bundle.Dir, opt)
		if args := readReviewFile(t, record); !strings.Contains(args, "\n--model\ngemini-pref\n") {
			t.Fatalf("preferred agy model not used: %s", args)
		}
		log := readReviewFile(t, filepath.Join(bundle.Dir, "run.log"))
		if !strings.Contains(log, "note code: starts with preferred agy; falls back to test: if agy gives no usable result\ndone code with agy:gemini-pref\n") {
			t.Fatalf("run.log: %s", log)
		}
	})
	t.Run("missing", func(t *testing.T) {
		f := newReviewSentinelFixture(t)
		t.Setenv("TABA_REVIEW_AGENT_CMD", "")
		resetReviewAgyCapability(t)
		t.Setenv("PATH", reviewPathWithout(t, "agy"))
		bundle := privateAgyBundle(t, f, concern)
		t.Setenv("HARNESS_REVIEW_STANDARD", "test:")
		opt := reviewSentinelOptions
		opt.Standard = ""
		opt.Only = []string{"code"}
		_, _ = f.c.RunReviewBundle(bundle.Dir, opt)
		log := readReviewFile(t, filepath.Join(bundle.Dir, "run.log"))
		// The tier chain ran: the test agent is unsupported, which is the
		// error a configured test: tier gives.
		if !strings.Contains(log, "note code: prefers agy, which is not installed here; using test:\nERROR code: no usable result from test (unsupported review agent \"test\")") {
			t.Fatalf("run.log does not show the fallback: %s", log)
		}
	})
}

func TestReviewConcernSpec(t *testing.T) {
	t.Setenv("TABA_REVIEW_AGENT_CMD", "")
	resetReviewAgyCapability(t)
	resetReviewClaudeCapability(t)
	fakeReviewAgy(t, reviewAgyFullHelp, "ok")
	for _, tc := range []struct {
		name, prefer   string
		public         bool
		spec, noteWant string
	}{
		{"none", "", false, "claude:sonnet", ""},
		{"bare agent", "agy", false, "agy: claude:sonnet", "starts with preferred agy"},
		{"model", "agy:gemini-test", false, "agy:gemini-test claude:sonnet", "starts with preferred agy"},
		{"public", "agy", true, "claude:sonnet", "public review cannot run in an isolated context"},
		{"chain", "agy:a, claude:b", false, "claude:sonnet", "names more than one agent"},
		{"unknown", "gemini", false, "claude:sonnet", `preferred agent "gemini" is not supported`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, note := reviewConcernSpec(tc.prefer, "claude:sonnet", tc.public, false, "standard")
			if spec != tc.spec || !strings.Contains(note, tc.noteWant) || tc.noteWant == "" && note != "" {
				t.Fatalf("reviewConcernSpec(%q, public=%t) = %q, %q", tc.prefer, tc.public, spec, note)
			}
		})
	}
	t.Run("already in tier", func(t *testing.T) {
		spec, note := reviewConcernSpec("agy", "agy,claude:sonnet,agy:other", false, false, "standard")
		if spec != "agy: claude:sonnet agy:other" || !strings.Contains(note, "falls back to claude:sonnet, agy:other") {
			t.Fatalf("repeated preference: %q %q", spec, note)
		}
		if spec, note := reviewConcernSpec("agy", "agy:", false, false, "standard"); spec != "agy:" || !strings.Contains(note, "names no other agent") {
			t.Fatalf("preference alone: %q %q", spec, note)
		}
	})
	t.Run("explicit chain", func(t *testing.T) {
		spec, note := reviewConcernSpec("agy", "claude:sonnet", false, true, "standard")
		if spec != "claude:sonnet" || note != "prefers agy, but --standard was given; using claude:sonnet" {
			t.Fatalf("explicit chain: %q %q", spec, note)
		}
	})
	t.Run("custom launcher", func(t *testing.T) {
		t.Setenv("TABA_REVIEW_AGENT_CMD", "/bin/false")
		spec, note := reviewConcernSpec("agy", "claude:sonnet", false, false, "standard")
		if spec != "claude:sonnet" || !strings.Contains(note, "custom launcher (TABA_REVIEW_AGENT_CMD) runs every reviewer") {
			t.Fatalf("custom launcher: %q %q", spec, note)
		}
	})
	t.Run("incapable", func(t *testing.T) {
		resetReviewAgyCapability(t)
		fakeReviewAgy(t, "--print", "ok")
		spec, note := reviewConcernSpec("agy", "claude:sonnet", false, false, "standard")
		if spec != "claude:sonnet" || !strings.Contains(note, "lacks options") {
			t.Fatalf("incapable agy: %q %q", spec, note)
		}
	})
}

func TestReviewAgyFailure(t *testing.T) {
	for _, tc := range []struct {
		output, want string
	}{
		{`{"status":"SUCCESS","response":"ok"}`, ""},
		{"jetski: notice\n{\"status\":\"ERROR\",\"error\":\"quota exhausted\"}\n", "agy reported a failed result"},
		{`{"status":"CANCELLED"}`, "agy reported a failed result"},
		{"not json", ""},
	} {
		err := reviewAgyFailure([]byte(tc.output))
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || err.Error() != tc.want) {
			t.Fatalf("reviewAgyFailure(%q) = %v", tc.output, err)
		}
	}
}

func TestReviewAgyUsageLimitIsReadOnlyFromItsError(t *testing.T) {
	t.Setenv("TABA_REVIEW_AGENT_CMD", "")
	for _, tc := range []struct {
		name, result, agent, err string
	}{
		{"limit", `{"status":"ERROR","response":"","error":"quota exhausted"}`, "test", `no usable result from agy (agy reported a failed result; its output mentions a usage limit), test (unsupported review agent "test")`},
		{"other failure", `{"status":"ERROR","response":"The rate limit check is missing","error":"bad request"}`, "test", `no usable result from agy (agy reported a failed result), test (unsupported review agent "test")`},
		{"success", `{"status":"SUCCESS","response":"The quota and rate limit checks are missing","error":""}`, "agy", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetReviewAgyCapability(t)
			fakeReviewAgy(t, reviewAgyFullHelp, tc.result)
			bundle, repo := t.TempDir(), t.TempDir()
			prompt := filepath.Join(bundle, "code.md")
			if err := os.WriteFile(prompt, []byte("Review code."), 0644); err != nil {
				t.Fatal(err)
			}
			result, err := runReviewChain(context.Background(), reviewRunDirs{bundle: bundle, runner: bundle, repo: repo}, prompt, "agy: test:", time.Minute, filepath.Join(bundle, "stats.json"), reviewTestSteps(nil))
			agent := result.agent
			if agent != tc.agent || tc.err == "" && err != nil || tc.err != "" && (err == nil || err.Error() != tc.err) {
				t.Fatalf("chain ran %q with %v; want %q with %q", agent, err, tc.agent, tc.err)
			}
		})
	}
}

// agy refuses a bundle copy inside the reviewed worktree, as given or through
// a link, because the worktree's deny rule would cover it too.
func TestReviewAgyStage(t *testing.T) {
	root := t.TempDir()
	repo, outside := filepath.Join(root, "repo"), filepath.Join(root, "reviews", "bundle")
	inside := filepath.Join(repo, ".reviews", "bundle")
	link := filepath.Join(root, "link")
	for _, dir := range []string{outside, inside} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	if err := reviewAgyStage(outside, repo); err != nil {
		t.Fatalf("bundle outside the worktree refused: %v", err)
	}
	if err := reviewAgyStage(filepath.Join(root, "repo-sibling"), repo); err != nil {
		t.Fatalf("a sibling sharing the worktree's prefix was refused: %v", err)
	}
	for _, tc := range [][2]string{{inside, repo}, {repo, repo}, {inside, link}, {filepath.Join(link, ".reviews", "bundle"), repo}} {
		if err := reviewAgyStage(tc[0], tc[1]); err == nil || !strings.Contains(err.Error(), "build the bundle outside the worktree") {
			t.Fatalf("reviewAgyStage(%s, %s) = %v", tc[0], tc[1], err)
		}
	}
}

// fakeCapturedReviewAgy installs an agy client that replays output captured
// from agy 1.5.23 in testdata/agy: its help on stderr, and for any other call
// the named stdout and stderr files and exit status.
func fakeCapturedReviewAgy(t *testing.T, stdout, stderr string, exit int) (record string) {
	t.Helper()
	data, err := filepath.Abs(filepath.Join("testdata", "agy"))
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	record = filepath.Join(t.TempDir(), "agy.record")
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = --help ]; then cat '%s/help.txt' >&2; exit 0; fi\ntouch '%s'\n", data, record)
	if stdout != "" {
		script += fmt.Sprintf("cat '%s/%s'\n", data, stdout)
	}
	if stderr != "" {
		script += fmt.Sprintf("cat '%s/%s' >&2\n", data, stderr)
	}
	script += fmt.Sprintf("exit %d\n", exit)
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return record
}

func TestReviewAgyCapturedOutput(t *testing.T) {
	t.Setenv("TABA_REVIEW_AGENT_CMD", "")
	resetReviewAgyCapability(t)
	fakeCapturedReviewAgy(t, "success.json", "", 0)
	if err := reviewAgyCapability(); err != nil {
		t.Fatalf("captured agy help refused: %v", err)
	}
	run := func(t *testing.T) (string, []byte, reviewRunStats, error) {
		t.Helper()
		bundle, repo := t.TempDir(), t.TempDir()
		prompt := filepath.Join(bundle, "code.md")
		if err := os.WriteFile(prompt, []byte("Review code."), 0644); err != nil {
			t.Fatal(err)
		}
		result, err := runReviewChain(context.Background(), reviewRunDirs{bundle: bundle, runner: bundle, repo: repo}, prompt, "agy:", time.Minute, filepath.Join(bundle, "stats.json"), reviewTestSteps(nil))
		return result.agent, result.output, result.stats, err
	}
	t.Run("success", func(t *testing.T) {
		agent, output, stats, err := run(t)
		if agent != "agy" || err != nil || reviewAgyFailure(output) != nil {
			t.Fatalf("captured success: %s %v", agent, err)
		}
		if stats.InputTokens == nil || *stats.InputTokens != 11232 || stats.OutputTokens == nil || *stats.OutputTokens != 42 || stats.Turns == nil || *stats.Turns != 1 {
			t.Fatalf("captured usage: %+v", stats)
		}
	})
	t.Run("error", func(t *testing.T) {
		fakeCapturedReviewAgy(t, "error.stdout", "error.stderr", 1)
		agent, _, _, err := run(t)
		if agent != "agy" || err == nil || err.Error() != "no usable result from agy (agy reported a failed result)" {
			t.Fatalf("captured failure: %s %v", agent, err)
		}
	})
}

// A private review whose bundle lies inside the reviewed worktree does not
// start agy.
func TestReviewAgyRefusesBundleInsideWorktree(t *testing.T) {
	t.Setenv("TABA_REVIEW_AGENT_CMD", "")
	resetReviewAgyCapability(t)
	record := fakeReviewAgy(t, reviewAgyFullHelp, "ok")
	repo := t.TempDir()
	bundle := filepath.Join(repo, ".reviews", "bundle")
	if err := os.MkdirAll(bundle, 0755); err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(bundle, "code.md")
	if err := os.WriteFile(prompt, []byte("Review code."), 0644); err != nil {
		t.Fatal(err)
	}
	result, err := runReviewChain(context.Background(), reviewRunDirs{bundle: bundle, runner: bundle, repo: repo}, prompt, "agy:", time.Minute, filepath.Join(bundle, "stats.json"), reviewTestSteps(nil))
	if result.agent != "agy" || err == nil || strings.Contains(err.Error(), repo) || !strings.Contains(err.Error(), "build the bundle outside the worktree") {
		t.Fatalf("bundle inside the worktree: %s %v", result.agent, err)
	}
	if _, err := os.Stat(record); err == nil {
		t.Fatal("agy ran with the bundle inside the worktree")
	}
}

// A capability check whose agy --help does not finish, even with a child that
// keeps the output pipe open, gives up at its time limit and says so.
func TestReviewAgyCapabilityTimesOut(t *testing.T) {
	resetReviewAgyCapability(t)
	defer func(old time.Duration) { reviewAgyHelpTimeout = old }(reviewAgyHelpTimeout)
	reviewAgyHelpTimeout = 200 * time.Millisecond
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\nsleep 30 &\nsleep 30\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	start := time.Now()
	err := reviewAgyCapability()
	if err == nil || !strings.Contains(err.Error(), "agy --help did not finish within 200ms") {
		t.Fatalf("hung agy --help: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("capability check waited %s for a hung agy", elapsed)
	}
}

// An agy whose --help exits successfully but leaves a child holding the
// output pipe passes the check with the help it printed, without waiting for
// that child.
func TestReviewAgyCapabilityAcceptsHelpWithLingeringChild(t *testing.T) {
	resetReviewAgyCapability(t)
	bin := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' '" + reviewAgyFullHelp + "' >&2\nsleep 30 &\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	start := time.Now()
	if err := reviewAgyCapability(); err != nil {
		t.Fatalf("agy whose --help exited successfully was refused: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("capability check waited %s for agy's child", elapsed)
	}
}
