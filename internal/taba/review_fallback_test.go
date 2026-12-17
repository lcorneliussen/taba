package taba

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const fallbackStubClient = `#!/bin/sh
name=$(basename "$0")
if [ "$1" = --help ]; then cat "$FALLBACK_DIR/help" >&2; exit 0; fi
case "$(cat)" in
  *"You are the lead reviewer"*) phase=lead ;;
  *) phase=code ;;
esac
echo "$phase $name" >> "$FALLBACK_DIR/launched"
mode=$(cat "$FALLBACK_DIR/$phase.$name" 2>/dev/null || echo ok)
report() {
  printf '{"concern":"code","status":"%s","notes":"%s","findings":[]}\n' "$1" "$name" > findings/code.json
}
lead() {
  printf '**Local review: %s**\n\nby %s\n' "$1" "$name" > summary.md
  printf '%s\n' "$1" > verdict
}
case "$phase.$mode" in
  code.ok) report ok ;;
  code.incomplete) report error ;;
  code.exit) report ok; echo RAW-SENTINEL; exit 3 ;;
  code.denied) printf 'RAW-SENTINEL\n{"status":"SUCCESS","response":"","denied_actions":[{"action":"command","display_name":"RAW-SENTINEL"}]}\n' ;;
  code.failed) printf '{"status":"ERROR","response":"","error":"RAW-SENTINEL"}\n' ;;
  code.quota) echo 'quota exhausted RAW-SENTINEL'; exit 1 ;;
  code.tokens) echo 'no tokens left RAW-SENTINEL'; exit 1 ;;
  code.missing) echo RAW-SENTINEL ;;
  code.empty) : > findings/code.json ;;
  code.invalid) echo 'RAW-SENTINEL {' > findings/code.json ;;
  code.status) report RAW-SENTINEL ;;
  code.severity) printf '{"concern":"code","status":"issues","findings":[{"severity":"RAW-SENTINEL","title":"x"}]}\n' > findings/code.json ;;
  code.link) report ok; mv findings/code.json "$FALLBACK_DIR/linked"; ln -s "$FALLBACK_DIR/linked" findings/code.json ;;
  code.fifo) mkfifo findings/code.json ;;
  code.directory) mkdir -p findings/code.json/child ;;
  code.swap) rm -rf findings; ln -s "$FALLBACK_DIR/outside" findings ;;
  code.blocker) printf '{"concern":"code","status":"issues","findings":[{"severity":"blocker","title":"Breaks execution"}]}\n' > findings/code.json ;;
  code.straggler)
    ( while [ ! -e "$FALLBACK_DIR/go" ]; do sleep 0.05; done; report ok; touch "$FALLBACK_DIR/late" ) </dev/null >/dev/null 2>&1 & ;;
  code.release)
    touch "$FALLBACK_DIR/go"
    n=0; while [ ! -e "$FALLBACK_DIR/late" ] && [ $n -lt 20 ]; do sleep 0.05; n=$((n+1)); done ;;
  code.wait) touch "$FALLBACK_DIR/ready"; sleep 300 ;;
  lead.ok) lead pass ;;
  lead.refute)
    printf '{"concern":"code","status":"issues","findings":[{"severity":"nit","title":"Breaks execution","prior":"addressed"}]}\n' > findings/code.json
    lead pass; exit 1 ;;
  lead.link)
    printf '{"concern":"extra","status":"issues","findings":[{"severity":"blocker","title":"Added"}]}\n' > "$FALLBACK_DIR/extra"
    ln -s "$FALLBACK_DIR/extra" findings/extra.json; lead pass ;;
  lead.fifo) mkfifo findings/extra.json; lead pass ;;
  lead.directory) mkdir -p findings/extra.json/child; lead pass ;;
  lead.summary) mkfifo summary.md; printf 'pass\n' > verdict ;;
  lead.missing) echo RAW-SENTINEL ;;
  lead.verdict) lead RAW-SENTINEL ;;
esac
`

type fallbackFixture struct {
	reviewSentinelFixture
	dir    string
	bundle ReviewBundle
}

func newFallbackFixture(t *testing.T, modes map[string]string) fallbackFixture {
	t.Helper()
	f := fallbackFixture{reviewSentinelFixture: newReviewSentinelFixture(t), dir: t.TempDir()}
	t.Setenv("TABA_REVIEW_AGENT_CMD", "")
	t.Setenv("FALLBACK_DIR", f.dir)
	t.Setenv("HARNESS_REVIEW_STANDARD", "claude:sonnet")
	t.Setenv("HARNESS_REVIEW_LEAD", "codex:lead")
	resetReviewAgyCapability(t)
	bin := t.TempDir()
	for _, name := range []string{"agy", "claude", "codex", "grok"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(fallbackStubClient), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(f.dir, "help"), []byte(reviewAgyFullHelp), 0644); err != nil {
		t.Fatal(err)
	}
	f.set(t, modes)
	f.bundle = privateAgyBundle(t, f.reviewSentinelFixture, "---\nid: code\napplies: '*.go'\nprefer: agy\n---\nReview code.\n")
	return f
}

func (f fallbackFixture) set(t *testing.T, modes map[string]string) {
	t.Helper()
	for name, mode := range modes {
		if err := os.WriteFile(filepath.Join(f.dir, name), []byte(mode), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func (f fallbackFixture) launched(t *testing.T) string {
	t.Helper()
	path := filepath.Join(f.dir, "launched")
	text := strings.ReplaceAll(strings.TrimSpace(readReviewFile(t, path)), "\n", ", ")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	return text
}

func (f fallbackFixture) file(t *testing.T, name string) string {
	t.Helper()
	return readReviewFile(t, filepath.Join(f.bundle.Dir, name))
}

func TestReviewPreferredAgentIsReplacedWhenUnusable(t *testing.T) {
	for mode, reason := range map[string]string{
		"exit":      "exit status 3",
		"denied":    "no findings file written; the client denied a tool action",
		"failed":    "agy reported a failed result",
		"quota":     "exit status 1; its output mentions a usage limit",
		"tokens":    "exit status 1",
		"missing":   "no findings file written",
		"empty":     "the findings file is empty",
		"invalid":   "the findings file is not valid JSON",
		"status":    "the findings file has an unknown status",
		"severity":  "a finding has an unknown severity",
		"link":      "code.json is not a regular file",
		"fifo":      "code.json is not a regular file",
		"directory": "code.json is not a regular file",
	} {
		t.Run(mode, func(t *testing.T) {
			f := newFallbackFixture(t, map[string]string{"code.agy": mode})
			got, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{})
			if err != nil || got.Verdict != "pass" {
				t.Fatalf("fallback did not complete the review: %+v %v", got, err)
			}
			if launched := f.launched(t); launched != "code agy, code claude, lead codex" {
				t.Fatalf("launched %s", launched)
			}
			if findings := f.file(t, "findings/code.json"); !strings.Contains(findings, `"notes":"claude"`) {
				t.Fatalf("findings are not the fallback's: %s", findings)
			}
			log := f.file(t, "run.log")
			for _, want := range []string{
				"note code: starts with preferred agy; falls back to claude:sonnet if agy gives no usable result\n",
				"note code: moved from agy to claude:sonnet: " + reason + " (its output is in .logs/code.out in the bundle)\n",
				"done code with claude:sonnet\n",
				"done lead with codex:lead\n",
			} {
				if !strings.Contains(log, want) {
					t.Errorf("run.log lacks %q: %s", want, log)
				}
			}
			for _, name := range []string{"run.log", "summary.md", "findings/code.json"} {
				if strings.Contains(f.file(t, name), "RAW-SENTINEL") {
					t.Errorf("%s repeats raw reviewer output", name)
				}
			}
			if strings.Contains(log, "retry") {
				t.Errorf("a completed review suggests a retry: %s", log)
			}
		})
	}
}

func TestReviewTimedOutAgentIsReplaced(t *testing.T) {
	f := newFallbackFixture(t, map[string]string{"code.agy": "wait"})
	review487DeadlineFromReady(t, filepath.Join(f.dir, "ready"))
	got, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{Timeout: time.Second})
	if err != nil || got.Verdict != "pass" {
		t.Fatalf("timed-out agent was not replaced: %+v %v", got, err)
	}
	if launched := f.launched(t); launched != "code agy, code claude, lead codex" {
		t.Fatalf("launched %s", launched)
	}
	if log := f.file(t, "run.log"); !strings.Contains(log, "moved from agy to claude:sonnet: review agent timed out after 1s") {
		t.Fatalf("run.log: %s", log)
	}
}

func TestReviewExhaustedChainNamesAttemptsAndWorkingRetry(t *testing.T) {
	f := newFallbackFixture(t, map[string]string{"code.agy": "denied", "code.claude": "exit"})
	got, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{})
	if err != nil || got.Verdict != "error" {
		t.Fatalf("exhausted chain opened the gate: %+v %v", got, err)
	}
	f.launched(t)
	attempts := "no usable result from agy (no findings file written; the client denied a tool action), claude:sonnet (exit status 3)"
	log := f.file(t, "run.log")
	if !strings.Contains(log, "ERROR code: "+attempts+"\n") || !strings.Contains(f.file(t, "findings/code.json"), attempts) {
		t.Fatalf("attempts not named: %s", log)
	}
	if strings.Contains(log, "RAW-SENTINEL") || strings.Contains(f.file(t, "findings/code.json"), "RAW-SENTINEL") {
		t.Fatalf("raw reviewer output in diagnostics: %s", log)
	}
	if raw := f.file(t, ".logs/code.out"); strings.Count(raw, "RAW-SENTINEL") < 2 || !strings.Contains(raw, "denied_actions") {
		t.Fatalf("local evidence of an attempt was lost: %s", raw)
	}
	_, command, found := strings.Cut(log, "\nretry: ")
	command, _, _ = strings.Cut(command, "\n")
	if want := " review run " + shellQuote(f.bundle.Dir) + " --collection " + shellQuote(f.c.Collection) + " --only " + shellQuote("code") + " --standard " + shellQuote("claude:sonnet"); !found || !strings.HasSuffix(command, want) {
		t.Fatalf("retry command %q", command)
	}
	f.set(t, map[string]string{"code.claude": "ok"})
	got, err = f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{Only: []string{"code"}, Standard: "claude:sonnet"})
	if err != nil || got.Verdict != "pass" {
		t.Fatalf("retry: %+v %v", got, err)
	}
	if launched := f.launched(t); launched != "code claude, lead codex" {
		t.Fatalf("retry launched %s", launched)
	}
}

func TestReviewExplicitTierChainOverridesPreference(t *testing.T) {
	f := newFallbackFixture(t, map[string]string{"code.grok": "missing"})
	got, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{Standard: "grok:,claude:haiku", Only: []string{"code"}})
	if err != nil || got.Verdict != "pass" {
		t.Fatalf("explicit chain: %+v %v", got, err)
	}
	if launched := f.launched(t); launched != "code grok, code claude, lead codex" {
		t.Fatalf("explicit chain launched %s", launched)
	}
	if log := f.file(t, "run.log"); !strings.Contains(log, "note code: prefers agy, but --standard was given; using grok:,claude:haiku\n") {
		t.Fatalf("override not explained: %s", log)
	}
	if _, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{Strong: "claude:", Fast: "claude:", Lead: "claude:"}); err != nil {
		t.Fatal(err)
	}
	if launched := f.launched(t); launched != "code agy, lead claude" {
		t.Fatalf("another tier's chain replaced the preference: %s", launched)
	}
}

func TestReviewValidIncompleteReportIsNotReplaced(t *testing.T) {
	f := newFallbackFixture(t, map[string]string{"code.agy": "incomplete"})
	got, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{})
	if err != nil || got.Verdict != "error" {
		t.Fatalf("incomplete coverage opened the gate: %+v %v", got, err)
	}
	if launched := f.launched(t); launched != "code agy, lead codex" {
		t.Fatalf("a valid report was replaced: %s", launched)
	}
	if findings := f.file(t, "findings/code.json"); !strings.Contains(findings, `"notes":"agy"`) {
		t.Fatalf("report not kept: %s", findings)
	}
}

func TestReviewFallbackNeverReusesEarlierFindings(t *testing.T) {
	for _, tc := range []struct{ name, preferred, fallback string }{
		{"left by a failed reviewer", "exit", "missing"},
		{"written late by its child", "straggler", "release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFallbackFixture(t, map[string]string{"code.agy": tc.preferred, "code.claude": tc.fallback})
			got, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{})
			if err != nil || got.Verdict != "error" {
				t.Fatalf("earlier findings were accepted: %+v %v", got, err)
			}
			if launched := f.launched(t); launched != "code agy, code claude, lead codex" {
				t.Fatalf("launched %s", launched)
			}
			if findings := f.file(t, "findings/code.json"); !strings.Contains(findings, "claude:sonnet (no findings file written)") {
				t.Fatalf("findings: %s", findings)
			}
		})
	}
}

func TestReviewCancelledPreferredAgentStartsNoFallback(t *testing.T) {
	f := newFallbackFixture(t, map[string]string{"code.agy": "wait"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := f.c.RunReviewBundleContext(ctx, f.bundle.Dir, ReviewRunOptions{})
		done <- err
	}()
	review487WaitFor(t, "preferred agent started", 20*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(f.dir, "ready"))
		return err == nil
	})
	cancel()
	if err := <-done; !errors.Is(err, errReviewInterrupted) {
		t.Fatalf("cancelled run: %v", err)
	}
	if launched := f.launched(t); launched != "code agy" {
		t.Fatalf("cancelled run launched %s", launched)
	}
}

func TestReviewFailedLeadCannotWeakenFindings(t *testing.T) {
	f := newFallbackFixture(t, map[string]string{"code.agy": "blocker", "lead.codex": "refute"})
	got, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{Lead: "codex:,claude:"})
	if err != nil || got.Verdict != "changes-requested" || got.Blockers != 1 {
		t.Fatalf("a failed lead's edit survived: %+v %v", got, err)
	}
	if launched := f.launched(t); launched != "code agy, lead codex, lead claude" {
		t.Fatalf("launched %s", launched)
	}
	if summary := f.file(t, "summary.md"); !strings.Contains(summary, "by claude") || !strings.Contains(summary, "lead=claude:") {
		t.Fatalf("summary is not the fallback lead's: %s", summary)
	}
	if log := f.file(t, "run.log"); !strings.Contains(log, "note lead: moved from codex to claude: exit status 1 (its output is in .logs/lead.out in the bundle)\ndone lead with claude\n") {
		t.Fatalf("run.log: %s", log)
	}
}

func TestReviewLeadCannotLeaveSpecialFiles(t *testing.T) {
	for mode, reason := range map[string]string{
		"link":      "lead left a findings file that is not a regular file",
		"fifo":      "lead left a findings file that is not a regular file",
		"directory": "lead left a findings file that is not a regular file",
		"summary":   "summary.md is not a regular file",
	} {
		t.Run(mode, func(t *testing.T) {
			f := newFallbackFixture(t, map[string]string{"lead.codex": mode})
			got, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{Lead: "codex:,claude:"})
			if err != nil || got.Verdict != "pass" || got.Blockers != 0 {
				t.Fatalf("a failed lead's special file was read: %+v %v", got, err)
			}
			if launched := f.launched(t); launched != "code agy, lead codex, lead claude" {
				t.Fatalf("launched %s", launched)
			}
			if _, err := os.Lstat(filepath.Join(f.bundle.Dir, "findings", "extra.json")); !os.IsNotExist(err) {
				t.Errorf("the special file is still there: %v", err)
			}
			if log := f.file(t, "run.log"); !strings.Contains(log, "note lead: moved from codex to claude: "+reason+" (") {
				t.Errorf("run.log: %s", log)
			}
		})
	}
}

func TestReviewRestoreReplacesWhatTheLeadLeft(t *testing.T) {
	bundle, outside := t.TempDir(), filepath.Join(t.TempDir(), "outside.json")
	findings := filepath.Join(bundle, "findings")
	want := map[string]string{"findings/a.json": "a", "findings/b.json": "b", "findings/c.json": "c"}
	saved := map[string]reviewSavedFile{}
	for name, data := range want {
		saved[name] = reviewSavedFile{data: []byte(data), mode: 0600}
	}
	if err := errors.Join(
		os.MkdirAll(filepath.Join(findings, "a.json", "child"), 0755),
		os.WriteFile(outside, []byte("outside"), 0644),
		os.Symlink(outside, filepath.Join(findings, "b.json")),
		os.Symlink(outside, filepath.Join(findings, "added.json")),
	); err != nil {
		t.Fatal(err)
	}
	if err := restoreReviewFindingFiles(bundle, saved); err != nil {
		t.Fatal(err)
	}
	for name, data := range want {
		info, err := os.Lstat(filepath.Join(bundle, name))
		if err != nil || info.Mode() != 0600 || readReviewFile(t, filepath.Join(bundle, name)) != data {
			t.Errorf("%s was not restored: %v %v", name, info, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(findings, "added.json")); !os.IsNotExist(err) {
		t.Errorf("an added link is still there: %v", err)
	}
	if got := readReviewFile(t, outside); got != "outside" {
		t.Errorf("a file outside the bundle changed: %s", got)
	}
}

func TestReviewResultReadsRefuseSpecialFiles(t *testing.T) {
	report := []byte(`{"concern":"code","status":"ok","findings":[]}`)
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, report, 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		create func(string) error
		valid  bool
	}{
		{"regular", func(path string) error { return os.WriteFile(path, report, 0644) }, true},
		{"link", func(path string) error { return os.Symlink(outside, path) }, false},
		{"directory", func(path string) error { return os.Mkdir(path, 0755) }, false},
		{"fifo", func(path string) error { return unix.Mkfifo(path, 0644) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "code.json")
			if err := tc.create(path); err != nil {
				t.Fatal(err)
			}
			_, _, countErr := countReviewFindings(dir)
			for _, err := range []error{validateReviewFindings(path, "code"), countErr} {
				if (err == nil) != tc.valid {
					t.Errorf("read: %v", err)
				}
			}
		})
	}
}

func TestReviewCleanupStaysInsideTheBundle(t *testing.T) {
	bundle, outside := t.TempDir(), t.TempDir()
	kept := filepath.Join(outside, "kept.json", "child")
	if err := errors.Join(os.MkdirAll(kept, 0755), os.Symlink(outside, filepath.Join(bundle, "findings"))); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{
		restoreReviewFindingFiles(bundle, nil),
		removeReviewFiles(bundle, "findings/kept.json"),
	} {
		if err == nil || strings.Contains(err.Error(), bundle) || strings.Contains(err.Error(), outside) {
			t.Errorf("a replaced findings directory was accepted: %v", err)
		}
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("a file outside the bundle was removed: %v", err)
	}
}

func TestReviewReplacedFindingsDirectoryStopsTheRun(t *testing.T) {
	f := newFallbackFixture(t, map[string]string{"code.agy": "swap"})
	kept := filepath.Join(f.dir, "outside", "code.json", "child")
	if err := os.MkdirAll(kept, 0755); err != nil {
		t.Fatal(err)
	}
	_, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{})
	if err == nil || !strings.Contains(err.Error(), "findings directory is missing or was replaced") {
		t.Errorf("a replaced findings directory was accepted: %v", err)
	}
	if launched := f.launched(t); launched != "code agy" {
		t.Errorf("launched %s", launched)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("a file outside the bundle was removed: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(f.dir, "outside")); err != nil || len(entries) != 1 {
		t.Errorf("files were written outside the bundle: %v %v", entries, err)
	}
}

func TestReviewExhaustedChainDoesNotReadSpecialFindings(t *testing.T) {
	f := newFallbackFixture(t, map[string]string{"code.agy": "fifo", "code.claude": "fifo"})
	got, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{})
	if err != nil || got.Verdict != "error" {
		t.Fatalf("special findings opened the gate: %+v %v", got, err)
	}
	if findings := f.file(t, "findings/code.json"); !strings.Contains(findings, "claude:sonnet (code.json is not a regular file)") {
		t.Fatalf("findings: %s", findings)
	}
}

func TestReviewExhaustedLeadFailsTheRunSafely(t *testing.T) {
	f := newFallbackFixture(t, map[string]string{"code.agy": "blocker", "lead.codex": "verdict", "lead.claude": "refute"})
	skipped := "---\nid: downstream\nneeds: downstream\n---\nReview downstream.\n"
	if err := os.WriteFile(filepath.Join(f.bundle.Dir, "concerns", "downstream.md"), []byte(skipped), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{Lead: "codex:,claude:", Only: []string{"code", "downstream"}})
	if err == nil || err.Error() != "lead review failed: no usable result from codex (the lead's verdict file must contain pass, pass-with-notes, changes-requested or error), claude (exit status 1)" {
		t.Fatalf("exhausted lead: %v", err)
	}
	for _, name := range []string{"summary.md", "verdict"} {
		if _, err := os.Stat(filepath.Join(f.bundle.Dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s of a failed lead was returned: %v", name, err)
		}
	}
	if findings := f.file(t, "findings/code.json"); !strings.Contains(findings, `"blocker"`) {
		t.Errorf("a failed lead changed the findings: %s", findings)
	}
	if log := f.file(t, "run.log"); !strings.Contains(log, "ERROR lead: no usable result from codex") || !strings.Contains(log, " --only 'code' --lead 'codex:,claude:'\n") {
		t.Errorf("run.log: %s", log)
	}
}

func TestReviewFallbackFileErrorsNameNoLocalPath(t *testing.T) {
	root := t.TempDir()
	blocked := filepath.Join(root, "findings", "code.json")
	if err := os.WriteFile(filepath.Dir(blocked), nil, 0644); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	if err := os.Mkdir(filepath.Join(empty, "findings"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{
		removeReviewFiles(root, "findings/code.json"),
		restoreReviewFindingFiles(empty, map[string]reviewSavedFile{"findings/absent/code.json": {mode: 0644}}),
		reviewStartError(exec.Command(filepath.Join(root, "absent")).Run()),
	} {
		if err == nil || strings.Contains(err.Error(), root) {
			t.Errorf("error is missing or names a local path: %v", err)
		}
	}
}

func TestReviewChainAuditsAgainAfterStoppingAFailedAgent(t *testing.T) {
	f := fallbackFixture{reviewSentinelFixture: newReviewSentinelFixture(t), dir: t.TempDir()}
	f.set(t, map[string]string{"mode": "late"})
	launcher := filepath.Join(f.dir, "launcher.sh")
	if err := os.WriteFile(launcher, []byte(strings.ReplaceAll(fallbackPublicLauncher, "DIR", f.dir)), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TABA_REVIEW_AGENT_CMD", launcher)
	bundle, prompt := t.TempDir(), filepath.Join(t.TempDir(), "lead.md")
	if err := os.WriteFile(prompt, nil, 0644); err != nil {
		t.Fatal(err)
	}
	audits := 0
	steps := reviewTestSteps(nil)
	steps.audit = func() error {
		audits++
		if audits == 1 {
			if err := os.WriteFile(filepath.Join(f.dir, "audited"), nil, 0644); err != nil {
				return err
			}
			review487WaitFor(t, "late write", 10*time.Second, func() bool {
				_, err := os.Stat(filepath.Join(f.dir, "wrote"))
				return err == nil
			})
			return nil
		}
		if _, err := os.Stat(filepath.Join(bundle, "manifest.json")); err == nil {
			return errors.New("late write found")
		}
		return nil
	}
	_, err := runReviewChain(context.Background(), reviewRunDirs{bundle: bundle, runner: bundle, repo: bundle}, prompt, "first:,second:", time.Minute, filepath.Join(bundle, "stats.json"), steps)
	if err == nil || err.Error() != "late write found" {
		t.Fatalf("a write after the first audit was missed: %v", err)
	}
	if launched := f.launched(t); launched != "lead first" {
		t.Fatalf("launched %s", launched)
	}
}

const fallbackPublicLauncher = `#!/bin/sh
id=$(basename "$3" .md)
echo "$id $1" >> "DIR/launched"
case "$id.$1.$(cat "DIR/mode")" in
  code.first.link) printf '{"concern":"code","status":"ok","findings":[]}\n' > "$4/outside.json"; ln -s "$4/outside.json" "$4/findings/code.json" ;;
  code.first.*|code.second.exhausted) ;;
  code.*) printf '{"concern":"code","status":"ok","findings":[]}\n' > "$4/findings/code.json" ;;
  lead.first.tamper) printf '{}' > "$4/manifest.json"; exit 1 ;;
  lead.first.late)
    ( while [ ! -e "DIR/audited" ]; do sleep 0.02; done; printf '{}' > "$4/manifest.json"; touch "DIR/wrote" ) </dev/null >/dev/null 2>&1 &
    exit 1 ;;
  lead.first.*) printf 'partial\n' > "$4/summary.md"; exit 1 ;;
  lead.*) printf '**Local review: pass**\n' > "$4/summary.md"; printf 'pass\n' > "$4/verdict" ;;
esac
`

func TestPublicReviewFallbackKeepsTheAudit(t *testing.T) {
	for _, tc := range []struct{ mode, launched, refused string }{
		{"clean", "code first, code second, lead first, lead second", ""},
		{"link", "code first", "(not a regular file)"},
		{"tamper", "code first, code second, lead first", "bundle/manifest.json"},
		{"exhausted", "code first, code second, lead first, lead second", ""},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := fallbackFixture{reviewSentinelFixture: newReviewSentinelFixture(t), dir: t.TempDir()}
			f.set(t, map[string]string{"mode": tc.mode})
			launcher := filepath.Join(f.dir, "launcher.sh")
			if err := os.WriteFile(launcher, []byte(strings.ReplaceAll(fallbackPublicLauncher, "DIR", f.dir)), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TABA_REVIEW_AGENT_CMD", launcher)
			f.bundle = f.reviewSentinelFixture.bundle(t)
			chain := "first:,second:"
			got, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{Strong: chain, Standard: chain, Fast: chain, Lead: chain, Parallel: 1})
			if launched := f.launched(t); launched != tc.launched {
				t.Fatalf("launched %s", launched)
			}
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("fallback hid a refused write: %+v %v", got, err)
				}
				return
			}
			want := "pass"
			if tc.mode == "exhausted" {
				want = "error"
			}
			if err != nil || got.Verdict != want {
				t.Fatalf("public fallback: %+v %v", got, err)
			}
			log := f.file(t, "run.log")
			if strings.Contains(log, f.collection) {
				t.Fatalf("public run.log names a local path: %s", log)
			}
			if retry := strings.Contains(log, " review run BUNDLE --only 'code' "); retry != (tc.mode == "exhausted") {
				t.Fatalf("retry advice: %s", log)
			}
		})
	}
}
