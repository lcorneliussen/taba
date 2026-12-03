package taba

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/envcompat"
)

// The agy client reviews private bundles only. Measured with agy 1.5.22 in
// print mode, with --disable-slash-commands, --sandbox and --settings given:
// it still loaded AGENTS.md and GEMINI.md from its working directory and from
// every --add-dir directory, the workspace's skills, the skills installed in
// the user's configuration and its full tool set, including commands and web
// search, and it saved the conversation under the user's home directory. A
// fresh HOME loses the login. No option excludes that context, so taba cannot
// establish the public execution context for agy and reviewPublicClient
// refuses it.

// Options the private launch depends on. The capability check refuses an agy
// whose help does not offer every one of them.
var reviewAgyLaunchFlags = []string{"--output-format", "--mode", "--sandbox", "--disable-slash-commands", "--add-dir", "--settings"}

var reviewAgyHelp struct {
	once sync.Once
	err  error
}

func reviewAgyCapability() error {
	reviewAgyHelp.once.Do(func() {
		// agy prints its help on stderr.
		out, err := exec.Command("agy", "--help").CombinedOutput()
		if err != nil {
			reviewAgyHelp.err = fmt.Errorf("cannot check the agy client: %v", err)
			return
		}
		// Whole option names only: --mode must not match inside --model.
		offered := map[string]bool{}
		for _, word := range strings.FieldsFunc(string(out), func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(",=[]", r) }) {
			offered[word] = true
		}
		var missing []string
		for _, flag := range reviewAgyLaunchFlags {
			if !offered[flag] {
				missing = append(missing, flag)
			}
		}
		if len(missing) > 0 {
			reviewAgyHelp.err = fmt.Errorf("the agy client lacks options %s that review needs; update agy", strings.Join(missing, ", "))
		}
	})
	return reviewAgyHelp.err
}

// reviewAgyArgs starts agy headless, reading its prompt from stdin, with
// slash commands off, the terminal sandbox on, edits auto-approved in its
// working directory (the bundle stage) and edits of the reviewed worktree
// denied. agy itself denies requests that headless mode cannot ask about,
// such as commands or writes elsewhere, unless the user's agy settings allow
// them.
func reviewAgyArgs(model, repoDir string) []string {
	deny := []string{"write_file(" + repoDir + ")"}
	if real, err := filepath.EvalSymlinks(repoDir); err == nil && real != repoDir {
		deny = append(deny, "write_file("+real+")")
	}
	settings, _ := json.Marshal(map[string]any{"permissions": map[string]any{"deny": deny}})
	args := []string{"--output-format", "json"}
	if model != "" {
		args = append(args, "--model", model)
	}
	if effort := reviewEnv("HARNESS_REVIEW_AGY_EFFORT", ""); effort != "" {
		args = append(args, "--effort", effort)
	}
	return append(args, "--mode", "accept-edits", "--sandbox", "--disable-slash-commands", "--add-dir", repoDir, "--settings", string(settings))
}

// reviewAgyFailure reports a run that agy itself marked as failed: its JSON
// result carries a status other than SUCCESS, and the process may still exit
// with status 0.
func reviewAgyFailure(output []byte) error {
	for _, object := range reviewJSONObjects(output) {
		status, ok := object["status"].(string)
		if !ok || status == "SUCCESS" {
			continue
		}
		reason, _ := object["error"].(string)
		if reason == "" {
			reason = "status " + status
		}
		return fmt.Errorf("agy reported an error: %s", reason)
	}
	return nil
}

// reviewConcernSpec returns the agent chain a concern runs with. A concern's
// `prefer:` names one agent (optionally agent:model) to use when it can run
// here; it then runs first, and the tier chain follows it as the usage-limit
// fallback. Otherwise the tier chain runs as configured. The note says which
// happened and why; it is empty when the concern has no preference.
func reviewConcernSpec(prefer, tierSpec string, public bool) (spec, note string) {
	if prefer == "" {
		return tierSpec, ""
	}
	fallback := func(reason string) (string, string) {
		return tierSpec, reason + "; using " + tierSpec
	}
	entries := strings.Fields(strings.ReplaceAll(prefer, ",", " "))
	if len(entries) != 1 {
		return fallback(fmt.Sprintf("preference %q names more than one agent", prefer))
	}
	agent, model, _ := strings.Cut(entries[0], ":")
	switch agent {
	case "claude", "codex", "grok", "agy":
	default:
		return fallback(fmt.Sprintf("preferred agent %q is not supported", agent))
	}
	if envcompat.Getenv("TABA_REVIEW_AGENT_CMD") != "" {
		return fallback("prefers " + agent + ", but a custom launcher (TABA_REVIEW_AGENT_CMD) runs every reviewer")
	}
	if public {
		if err := reviewPublicClient(agent); err != nil {
			return fallback("prefers " + agent + ", which public review cannot run in an isolated context")
		}
	}
	if _, err := exec.LookPath(agent); err != nil {
		return fallback("prefers " + agent + ", which is not installed here")
	}
	if agent == "agy" {
		if err := reviewAgyCapability(); err != nil {
			return fallback("prefers agy, but " + err.Error())
		}
	}
	return agent + ":" + model + " " + tierSpec, "uses preferred " + agent + ", falling back to " + tierSpec + " on usage limits"
}

// noteReviewConcernSpec reports a concern's agent choice on stderr and as a
// run.log line.
func noteReviewConcernSpec(id, note string) string {
	if note == "" {
		return ""
	}
	fmt.Fprintf(os.Stderr, branding.Text("{{command}}: review concern %s %s\n"), id, note)
	return "note " + id + ": " + note + "\n"
}
