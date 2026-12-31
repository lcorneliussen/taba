package taba

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const headlessFileToolsClient = `#!/bin/sh
if [ "$1" = --help ]; then cat "$FALLBACK_DIR/help" >&2; exit 0; fi
prompt=$(tr '\n\140' '  ' | tr -s ' ')
has() { case "$prompt" in *"$1"*) ;; *) echo "missing instruction: $1"; deny ;; esac; }
deny() {
  printf '{"status":"SUCCESS","response":"","denied_actions":[{"action":"command","display_name":"Shell"}]}\n'
  exit 0
}
path() { printf '%s' "$prompt" | sed -n "s|.*$1\([^ ]*\) .*|\1|p"; }
has 'Nobody can answer a permission prompt in this process.'
has 'no shell, git or network command'
has 'do not retry or work around a denied call'
case "$prompt" in *"You are the lead reviewer"*)
  echo lead >> "$FALLBACK_DIR/launched"
  printf '**Local review: pass**\n' > summary.md
  printf 'pass\n' > verdict
  exit 0 ;;
esac
echo concern >> "$FALLBACK_DIR/launched"
bundle=$(path ' 3[.] In ')
findings=$(path 'no code fence) to ')
for file in "$(path ' 1[.] ')" "$(path ' 2[.] ')" "$bundle/pr.md" "$bundle/changed-files.txt" "$bundle/diff.patch" "$bundle/log.txt"; do
  [ -r "$file" ] || { echo "unreadable: $file"; exit 4; }
done
grep -q feature.go "$bundle/diff.patch" || exit 4
if [ "$(cat "$FALLBACK_DIR/mode")" = unread ]; then
  has 'You could not read evidence this concern needs, for example because a call was denied → status: "error"'
  status=error notes='Not read: feature.go in the repository.'
else
  has 'A build or test you did not run is not unread evidence'
  status=issues notes='Read the diff and feature.go. Did not run the tests.'
fi
printf '{"concern":"code","status":"%s","notes":"%s","findings":[{"severity":"minor","file":"feature.go","line":1,"title":"Synthetic finding","detail":"Synthetic evidence"}]}\n' "$status" "$notes" > "$findings"
`

func TestHeadlessReviewerNeedsNoCommandPermission(t *testing.T) {
	for mode, want := range map[string]struct{ verdict, status, notes string }{
		"read":   {"pass", `"status":"issues"`, "Did not run the tests."},
		"unread": {"error", `"status":"error"`, "Not read: feature.go in the repository."},
	} {
		t.Run(mode, func(t *testing.T) {
			f := newFallbackFixture(t, map[string]string{"mode": mode})
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(headlessFileToolsClient), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			got, err := f.c.RunReviewBundle(f.bundle.Dir, ReviewRunOptions{Lead: "agy:"})
			if err != nil || got.Verdict != want.verdict {
				t.Fatalf("review by a client without commands: %+v %v\n%s", got, err, f.file(t, "run.log"))
			}
			if launched := f.launched(t); launched != "concern, lead" {
				t.Fatalf("launched %s", launched)
			}
			findings := f.file(t, "findings/code.json")
			for _, part := range []string{want.status, want.notes, "Synthetic finding"} {
				if !strings.Contains(findings, part) {
					t.Fatalf("findings lack %q: %s", part, findings)
				}
			}
			if log := f.file(t, "run.log"); strings.Contains(log, "moved from") || !strings.Contains(log, "done code with agy") {
				t.Fatalf("a fallback replaced the reviewer: %s", log)
			}
		})
	}
}

func TestConcernPromptOutputExampleIsAccepted(t *testing.T) {
	template, err := ReadDefault("review/prompts/concern.md")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	prompt := filepath.Join(dir, "prompt.md")
	values := map[string]string{}
	for _, key := range []string{"BUNDLE", "REPO_DIR", "CONCERN_FILE", "FINDINGS_FILE", "MANIFEST"} {
		values[key] = filepath.Join(dir, strings.ToLower(key))
	}
	values["CONCERN_ID"] = "code"
	if err := renderReviewPrompt(prompt, string(template), values); err != nil {
		t.Fatal(err)
	}
	rendered := readReviewFile(t, prompt)
	if strings.Contains(rendered, "{{") {
		t.Fatalf("prompt keeps a placeholder:\n%s", rendered)
	}
	example := regexp.MustCompile(`(?ms)^\{\n.*?^\}$`).FindString(rendered)
	if example == "" {
		t.Fatal("prompt shows no output example")
	}
	for _, status := range []string{"ok", "issues", "skipped", "error"} {
		for _, severity := range []string{"blocker", "major", "minor", "nit"} {
			body := strings.NewReplacer("ok | issues | skipped | error", status, "blocker | major | minor | nit", severity).Replace(example)
			if body == example {
				t.Fatalf("output example names other values:\n%s", example)
			}
			path := filepath.Join(dir, "code.json")
			if err := os.WriteFile(path, []byte(body), 0644); err != nil {
				t.Fatal(err)
			}
			if err := validateReviewFindings(path, "code"); err != nil {
				t.Fatalf("%s/%s: %v", status, severity, err)
			}
		}
	}
}
