package taba

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/envcompat"
)

type reviewConcernOutcome struct {
	log, tier string
	exhausted bool
}

type reviewChainSteps struct {
	audit, check, reset func() error
	moved               func(from, to, reason string)
}

type reviewChainResult struct {
	agent, model, name string
	output, log        []byte
	stats              reviewRunStats
	exhausted          bool
}

func runReviewChain(ctx context.Context, dirs reviewRunDirs, prompt, specs string, timeout time.Duration, statsPath string, steps reviewChainSteps) (reviewChainResult, error) {
	var result reviewChainResult
	chain := reviewChainEntries(specs)
	if len(chain) == 0 {
		return result, fmt.Errorf("no review agent specified")
	}
	var failures []string
	for i, spec := range chain {
		if i > 0 {
			if err := steps.reset(); err != nil {
				return result, err
			}
		}
		agent, model, _ := strings.Cut(spec, ":")
		result.agent, result.model, result.name = agent, model, strings.TrimSuffix(spec, ":")
		_ = os.Remove(statsPath)
		output, elapsed, cmd, err := launchReviewAgent(ctx, dirs, prompt, agent, model, timeout, statsPath)
		result.output = output
		if len(chain) > 1 {
			result.log = fmt.Appendf(result.log, "=== attempt %d: %s ===\n", i+1, result.name)
		}
		result.log = append(result.log, output...)
		attempt := collectReviewStats(statsPath, agent, model, elapsed, "", output)
		addReviewUsage(&result.stats, attempt, i > 0)
		result.stats.Agent, result.stats.Model = agent, attempt.Model
		if auditErr := steps.audit(); auditErr != nil {
			return result, auditErr
		}
		err = reviewAttemptError(agent, output, err)
		if err == nil {
			err = steps.check()
		}
		if err == nil {
			return result, nil
		}
		stopReviewGroup(cmd)
		if auditErr := steps.audit(); auditErr != nil {
			return result, auditErr
		}
		// A run its caller stopped starts no fallback reviewer.
		if ctx.Err() != nil {
			return result, err
		}
		if reviewActionDenied(output) {
			err = fmt.Errorf("%w; the client denied a tool action", err)
		}
		failures = append(failures, result.name+" ("+err.Error()+")")
		if i+1 < len(chain) {
			steps.moved(result.name, strings.TrimSuffix(chain[i+1], ":"), err.Error())
		}
	}
	result.exhausted = true
	return result, fmt.Errorf("no usable result from %s", strings.Join(failures, ", "))
}

func reviewAttemptError(agent string, output []byte, err error) error {
	limited := reviewAgentLimited(output, err)
	if agent == "agy" && envcompat.Getenv("TABA_REVIEW_AGENT_CMD") == "" {
		if agyLimited, found := reviewAgyLimited(output); found {
			limited = agyLimited
		}
	}
	switch {
	case !limited:
		return err
	case err == nil:
		return fmt.Errorf("%s reported a review usage limit", agent)
	}
	return fmt.Errorf("%w; its output mentions a usage limit", err)
}

func reviewActionDenied(output []byte) bool {
	for _, object := range reviewJSONObjects(output) {
		for _, key := range []string{"denied_actions", "permission_denials"} {
			if denied, ok := object[key].([]any); ok && len(denied) > 0 {
				return true
			}
		}
	}
	return false
}

func reviewStartError(err error) error {
	var notFound *exec.Error
	if errors.As(err, &notFound) {
		return fmt.Errorf("could not start: %w", notFound.Err)
	}
	var path *fs.PathError
	if errors.As(err, &path) {
		return fmt.Errorf("could not start: %w", path.Err)
	}
	return err
}

func reviewChainEntries(specs string) []string {
	return strings.Fields(strings.ReplaceAll(specs, ",", " "))
}

func (opt ReviewRunOptions) tierChain(tier string) string {
	switch tier {
	case "strong":
		return opt.Strong
	case "fast":
		return opt.Fast
	case "lead":
		return opt.Lead
	}
	return opt.Standard
}

func noteReviewMove(subject, from, to, reason string) string {
	id := strings.TrimPrefix(subject, "concern ")
	note := fmt.Sprintf("moved from %s to %s: %s (its output is in .logs/%s.out in the bundle)", from, to, reason, id)
	fmt.Fprintf(os.Stderr, branding.Text("{{command}}: review %s %s\n"), subject, note)
	return "note " + id + ": " + note + "\n"
}

func reviewRetryFlags(opt ReviewRunOptions, ids []string, tiers map[string]bool) string {
	command := " --only " + shellQuote(strings.Join(ids, ","))
	for _, tier := range []string{"strong", "standard", "fast", "lead"} {
		if tiers[tier] || opt.explicit[tier] {
			command += " --" + tier + " " + shellQuote(strings.Join(reviewChainEntries(opt.tierChain(tier)), ","))
		}
	}
	if opt.explicit["timeout"] {
		command += fmt.Sprintf(" --timeout %d", int(opt.Timeout.Seconds()))
	}
	return command
}

func reportReviewRetry(collection, bundle string, public bool, runLog []byte, flags string) {
	run := branding.Text("retry: {{command}} review run ")
	note := "retry note: reruns only the named concerns and the lead; name other agents in the chain if these stay unavailable, and repeat --hosted-first=false if this run used it. Raw reviewer output is in the bundle's .logs directory; do not publish it.\n"
	command := run + shellQuote(bundle) + " --collection " + shellQuote(collection) + flags + "\n"
	fmt.Fprint(os.Stderr, command+note)
	if public {
		command = run + "BUNDLE" + flags + "\n"
		note = "retry note: BUNDLE is this log's directory; public reviewers can read this file, so it names no local path.\n" + note
	}
	path := filepath.Join(bundle, "run.log")
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, runLog) {
		_ = os.WriteFile(path, append(current, command+note...), 0644)
	}
}

func readReviewLeadResult(bundle string) (summary []byte, verdict string, err error) {
	if err := refuseIrregularReviewFiles(filepath.Join(bundle, "summary.md"), filepath.Join(bundle, "verdict")); err != nil {
		return nil, "", err
	}
	if _, special, err := reviewFindingFiles(bundle); err != nil {
		return nil, "", err
	} else if len(special) > 0 {
		return nil, "", fmt.Errorf("lead left a findings file that is not a regular file")
	}
	summary, _, err = readReviewResultFile(filepath.Join(bundle, "summary.md"))
	if err != nil || len(bytes.TrimSpace(summary)) == 0 {
		return nil, "", fmt.Errorf("lead wrote no summary.md")
	}
	data, _, err := readReviewResultFile(filepath.Join(bundle, "verdict"))
	if err != nil {
		return nil, "", fmt.Errorf("lead wrote no verdict")
	}
	verdict = strings.TrimSpace(string(data))
	switch verdict {
	case "pass", "pass-with-notes", "changes-requested", "error":
	default:
		return nil, "", fmt.Errorf("the lead's verdict file must contain pass, pass-with-notes, changes-requested or error")
	}
	if _, _, err := countReviewFindings(filepath.Join(bundle, "findings")); err != nil {
		return nil, "", fmt.Errorf("lead left unreadable findings")
	}
	return summary, verdict, nil
}

func readReviewResultFile(path string) ([]byte, fs.FileMode, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	data, err := io.ReadAll(file)
	return data, info.Mode(), err
}

type reviewSavedFile struct {
	data []byte
	mode fs.FileMode
}

func checkReviewFindingsDir(bundle string) error {
	if info, err := os.Lstat(filepath.Join(bundle, "findings")); err != nil || !info.IsDir() {
		return fmt.Errorf("the bundle's findings directory is missing or was replaced")
	}
	return nil
}

func reviewFindingFiles(bundle string) (regular, special []string, err error) {
	if err := checkReviewFindingsDir(bundle); err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir(filepath.Join(bundle, "findings"))
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range entries {
		name := filepath.Join("findings", entry.Name())
		switch {
		case filepath.Ext(name) != ".json":
		case entry.Type().IsRegular():
			regular = append(regular, name)
		default:
			special = append(special, name)
		}
	}
	return regular, special, nil
}

func removeSpecialReviewFindings(bundle string) error {
	_, special, err := reviewFindingFiles(bundle)
	if err != nil {
		return err
	}
	return removeReviewFiles(bundle, special...)
}

func readReviewFindingFiles(bundle string) (map[string]reviewSavedFile, error) {
	names, _, err := reviewFindingFiles(bundle)
	if err != nil {
		return nil, err
	}
	saved := map[string]reviewSavedFile{}
	for _, name := range names {
		data, mode, err := readReviewResultFile(filepath.Join(bundle, name))
		if err != nil {
			return nil, fmt.Errorf("could not read %s before the lead review", filepath.Base(name))
		}
		saved[name] = reviewSavedFile{data, mode.Perm()}
	}
	return saved, nil
}

func restoreReviewFindingFiles(bundle string, saved map[string]reviewSavedFile) error {
	regular, special, err := reviewFindingFiles(bundle)
	if err != nil {
		return err
	}
	if err := removeReviewFiles(bundle, append(regular, special...)...); err != nil {
		return err
	}
	root, err := os.OpenRoot(bundle)
	if err != nil {
		return fmt.Errorf("could not open the bundle")
	}
	defer func() { _ = root.Close() }()
	for name, file := range saved {
		err := root.WriteFile(name, file.data, file.mode)
		if err == nil {
			err = root.Chmod(name, file.mode)
		}
		if err != nil {
			return fmt.Errorf("could not restore %s after a failed lead", filepath.Base(name))
		}
	}
	return nil
}

func removeReviewFiles(bundle string, names ...string) error {
	root, err := os.OpenRoot(bundle)
	if err != nil {
		return fmt.Errorf("could not open the bundle")
	}
	defer func() { _ = root.Close() }()
	for _, name := range names {
		if err := root.RemoveAll(name); err != nil {
			return fmt.Errorf("could not remove the earlier %s", filepath.Base(name))
		}
	}
	return nil
}

func refuseIrregularReviewFiles(paths ...string) error {
	for _, path := range paths {
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", filepath.Base(path))
		}
	}
	return nil
}
