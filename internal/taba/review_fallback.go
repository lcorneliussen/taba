package taba

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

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

func readReviewLeadResult(bundle string, before map[string]reviewSavedFile) (summary []byte, verdict string, err error) {
	if err := refuseIrregularReviewFiles(filepath.Join(bundle, "summary.md"), filepath.Join(bundle, "verdict")); err != nil {
		return nil, "", err
	}
	if err := refuseAddedSpecialFindings(bundle, before); err != nil {
		return nil, "", err
	}
	summary, err = os.ReadFile(filepath.Join(bundle, "summary.md"))
	if err != nil || len(bytes.TrimSpace(summary)) == 0 {
		return nil, "", fmt.Errorf("lead wrote no summary.md")
	}
	data, err := os.ReadFile(filepath.Join(bundle, "verdict"))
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

type reviewSavedFile struct {
	data []byte
	mode fs.FileMode
	link string
}

func (f reviewSavedFile) isSpecial(path string, info fs.FileInfo) bool {
	if f.mode.IsRegular() || f.mode.Type() != info.Mode().Type() {
		return false
	}
	if f.mode&fs.ModeSymlink == 0 {
		return true
	}
	link, err := os.Readlink(path)
	return err == nil && link == f.link
}

func reviewFindingPaths(bundle string) ([]string, error) {
	dir := filepath.Join(bundle, "findings")
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("the bundle's findings directory is missing or was replaced")
	}
	return filepath.Glob(filepath.Join(dir, "*.json"))
}

func refuseAddedSpecialFindings(bundle string, before map[string]reviewSavedFile) error {
	paths, err := reviewFindingPaths(bundle)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() && !before[path].isSpecial(path, info) {
			return fmt.Errorf("lead left a findings file that is not a regular file")
		}
	}
	return nil
}

func readReviewFindingFiles(bundle string) (map[string]reviewSavedFile, error) {
	saved := map[string]reviewSavedFile{}
	paths, err := reviewFindingPaths(bundle)
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		file := reviewSavedFile{mode: info.Mode()}
		switch {
		case info.Mode().IsRegular():
			file.data, err = os.ReadFile(path)
		case info.Mode()&fs.ModeSymlink != 0:
			file.link, err = os.Readlink(path)
		}
		if err != nil {
			return nil, err
		}
		saved[path] = file
	}
	return saved, nil
}

func restoreReviewFindingFiles(bundle string, saved map[string]reviewSavedFile) error {
	paths, err := reviewFindingPaths(bundle)
	if err != nil {
		return err
	}
	var failed error
	for _, path := range paths {
		if info, err := os.Lstat(path); err == nil && saved[path].isSpecial(path, info) {
			continue
		}
		failed = errors.Join(failed, removeReviewFiles(path))
	}
	for path, file := range saved {
		info, err := os.Lstat(path)
		if err == nil && file.isSpecial(path, info) {
			continue
		}
		if file.mode.IsRegular() && (err != nil || info.Mode().IsRegular()) {
			if err = os.WriteFile(path, file.data, file.mode.Perm()); err == nil {
				err = os.Chmod(path, file.mode.Perm())
			}
			if err == nil {
				continue
			}
		}
		failed = errors.Join(failed, fmt.Errorf("could not restore %s after a failed lead", filepath.Base(path)))
	}
	return failed
}

func removeReviewFiles(paths ...string) error {
	for _, path := range paths {
		if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("could not remove the earlier %s", filepath.Base(path))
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
