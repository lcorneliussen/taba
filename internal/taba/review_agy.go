package taba

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/envcompat"
)

// The agy client reviews private bundles only. Measured with agy 1.5.22
// running one non-interactive turn (print mode), with --disable-slash-commands,
// --sandbox and --settings given:
// it still loaded AGENTS.md and GEMINI.md from its working directory and from
// every --add-dir directory, the workspace's skills, the skills installed in
// the user's configuration and its full tool set, including commands and web
// search, and it saved the conversation under the user's home directory. A
// fresh HOME loses the login. No option excludes that context, so taba cannot
// establish the public execution context for agy and reviewPublicClient
// refuses it.

// Options every private launch depends on. The capability check refuses an
// agy whose help does not offer every one of them. --model and --effort are
// passed only when configured and are not checked.
var reviewAgyLaunchFlags = []string{"--output-format", "--mode", "--sandbox", "--disable-slash-commands", "--add-dir", "--settings"}

// reviewAgyHelpTimeout bounds the capability check; tests shorten it.
var reviewAgyHelpTimeout = 30 * time.Second

var reviewAgyHelp struct {
	once sync.Once
	err  error
}

func reviewAgyCapability() error {
	reviewAgyHelp.once.Do(func() {
		// agy prints its help on stderr. A client that hangs must not stall
		// the review.
		ctx, cancel := context.WithTimeout(context.Background(), reviewAgyHelpTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, "agy", "--help")
		// A child that keeps the output pipe open must not hold the check
		// past its time limit, or a second past agy's exit.
		cmd.WaitDelay = time.Second
		out, err := cmd.CombinedOutput()
		// ErrWaitDelay means agy itself exited successfully and only that
		// child held the pipe: the help agy printed is what it offers.
		if errors.Is(err, exec.ErrWaitDelay) {
			err = nil
		}
		if err != nil && ctx.Err() != nil {
			reviewAgyHelp.err = fmt.Errorf("cannot check the agy client: agy --help did not finish within %s", reviewAgyHelpTimeout)
			return
		}
		if err != nil {
			reviewAgyHelp.err = fmt.Errorf("cannot check the agy client: %w", reviewStartError(err))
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

// reviewAgyArgs starts agy for one non-interactive turn. It passes no
// --print: with stdin not a terminal, agy reads the prompt from stdin and
// prints one JSON result. Slash commands are off, the
// terminal sandbox is on, edits are auto-approved in its working directory
// (the bundle stage) and edits of the reviewed worktree are denied. agy itself
// denies requests it cannot ask about without a terminal, such as commands or
// writes elsewhere, unless the user's agy settings allow them. The deny rule
// and those denials were checked separately from the isolation measurements
// above, in a scratch directory with agy 1.5.22.
func reviewAgyArgs(model, repoDir string) []string {
	var deny []string
	for _, dir := range reviewAgyPaths(repoDir) {
		deny = append(deny, "write_file("+dir+")")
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

// reviewAgyResult finds agy's JSON result in its output: the run's status
// and the error text agy gave with it.
func reviewAgyResult(output []byte) (status, reason string, found bool) {
	for _, object := range reviewJSONObjects(output) {
		if status, ok := object["status"].(string); ok {
			reason, _ := object["error"].(string)
			return status, reason, true
		}
	}
	return "", "", false
}

// reviewAgyFailure reports a run that agy itself marked as failed: its JSON
// result carries a status other than SUCCESS. agy 1.5.23 exits with status 1
// then and repeats the error on stderr; the process may also exit with 0.
func reviewAgyFailure(output []byte) error {
	if status, _, found := reviewAgyResult(output); found && status != "SUCCESS" {
		return fmt.Errorf("agy reported a failed result")
	}
	return nil
}

// reviewAgyLimited says whether agy's JSON result reports a usage limit. Only
// a failed result's error text counts: the response is the reviewer's own
// text and may mention quotas or rate limits in the code under review. found
// is false when the output holds no agy result.
func reviewAgyLimited(output []byte) (limited, found bool) {
	status, reason, found := reviewAgyResult(output)
	return found && status != "SUCCESS" && reviewLimitMessage.MatchString(reason), found
}

// reviewAgyStage refuses a run whose working copy of the bundle lies inside
// the reviewed worktree. The rule that stops agy from writing to the worktree
// would also stop it from writing its findings there.
func reviewAgyStage(stage, repoDir string) error {
	for _, dir := range reviewAgyPaths(repoDir) {
		for _, path := range reviewAgyPaths(stage) {
			if rel, err := filepath.Rel(dir, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("agy cannot run this review: the bundle is inside the reviewed worktree, and the rule that keeps agy from writing to the worktree would also stop it from writing its findings; build the bundle outside the worktree (taba review bundle puts it in the collection's review directory)")
			}
		}
	}
	return nil
}

// reviewAgyPaths returns a path as given and, when different, its real path.
func reviewAgyPaths(path string) []string {
	paths := []string{filepath.Clean(path)}
	if real, err := filepath.EvalSymlinks(path); err == nil && real != paths[0] {
		paths = append(paths, real)
	}
	return paths
}

func reviewConcernSpec(prefer, tierSpec string, public, explicit bool, tier string) (spec, note string) {
	if prefer == "" {
		return tierSpec, ""
	}
	fallback := func(reason string) (string, string) {
		return tierSpec, reason + "; using " + tierSpec
	}
	entries := reviewChainEntries(prefer)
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
	if explicit {
		return fallback("prefers " + agent + ", but --" + tier + " was given")
	}
	if _, err := exec.LookPath(agent); err != nil {
		return fallback("prefers " + agent + ", which is not installed here")
	}
	if agent == "agy" {
		if err := reviewAgyCapability(); err != nil {
			return fallback("prefers agy, but " + err.Error())
		}
	}
	chain := []string{agent + ":" + model}
	for _, entry := range reviewChainEntries(tierSpec) {
		if strings.TrimSuffix(entry, ":") != strings.TrimSuffix(chain[0], ":") {
			chain = append(chain, entry)
		}
	}
	if len(chain) == 1 {
		return chain[0], "uses preferred " + agent + "; its tier names no other agent"
	}
	return strings.Join(chain, " "), "starts with preferred " + agent + "; falls back to " + strings.Join(chain[1:], ", ") + " if " + agent + " gives no usable result"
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
