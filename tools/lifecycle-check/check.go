package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Step is one command of a scenario, or a probe of what the commands left
// on disk.
type Step struct {
	ID       string   // <scenario>/<name>, unique in a run
	Dir      string   // working directory, relative to the sandbox workspace
	Args     []string // arguments to taba; empty for a probe
	Needs    []string // steps that must pass first; otherwise this one is skipped
	Doctor   bool     // read doctor's check rows
	Known    []Signature
	Probe    func(s *Sandbox) []Finding
	Severity string // a probe's severity when not error
}

func (s Step) Scenario() string { return s.ID[:strings.Index(s.ID, "/")] }

// Signature is output that marks a known failure, whatever the exit code.
type Signature struct {
	Pattern *regexp.Regexp
	Issues  []int
	What    string
}

func sig(pattern, what string, issues ...int) Signature {
	return Signature{Pattern: regexp.MustCompile(pattern), Issues: issues, What: what}
}

// knownFailures are checked in the output of every step. Each names the
// issue that describes it.
var knownFailures = []Signature{
	sig(`cannot read status worktree inventory`, "status cannot read the collection's worktrees", 754),
	sig(`cannot infer target harness repository`, "catch-up cannot infer a harness repository for a local project", 754),
	sig(`has its own configuration \([^)]*\.harness-repos\)`, "attach refuses the generated bare-owner map as local configuration", 762),
	sig(`ambiguous enlisted repository`, "a service's repository is ambiguous: the project repository is checked out twice", 763),
	sig(`harness pins no CLI release`, "a member reports version drift although the project root pins the CLI", 755),
	sig(`(?m)^panic: `, "the binary panicked"),
}

var (
	failedRow   = regexp.MustCompile(`(?m)^\|.*\|\s*failed\s*\|\s*(.*?)\s*\|\s*$`)
	warningLine = regexp.MustCompile(`(?mi)^\s*(?:taba: )?warning: (.*)$`)
	doctorRow   = regexp.MustCompile(`(?m)^(\S+)\s+(problem|drift|error|failed|fail)\b\s*(.*)$`)
)

// Finding is one failed check, in the shape of the forge-triage findings.
type Finding struct {
	Check    string `json:"check"`
	Severity string `json:"severity"`
	Scenario string `json:"scenario"`
	Step     string `json:"step"`
	Issues   []int  `json:"issues,omitempty"`
	Message  string `json:"message"`
	Evidence string `json:"evidence,omitempty"`
}

// Result is what one step did.
type Result struct {
	ID       string `json:"id"`
	Scenario string `json:"scenario"`
	Command  string `json:"command"`
	Dir      string `json:"dir"`
	Status   string `json:"status"` // pass, fail, timeout or skipped
	ExitCode *int   `json:"exit_code,omitempty"`
	Duration int64  `json:"duration_ms"`
	Reason   string `json:"reason,omitempty"`
	Output   string `json:"output,omitempty"`
}

// Evaluate turns one command's exit code and output into findings. Known
// failures are reported whatever the exit code; the generic checks (an
// unexpected exit, failed catch-up rows, doctor problems, warnings) only when
// no known failure explains the step.
func Evaluate(step Step, exit int, output string) []Finding {
	f := func(check, severity, message, evidence string, issues ...int) Finding {
		return Finding{Check: check, Severity: severity, Scenario: step.Scenario(), Step: step.ID,
			Issues: issues, Message: message, Evidence: evidence}
	}
	var out []Finding
	for _, k := range slices.Concat(step.Known, knownFailures) {
		if m := k.Pattern.FindString(output); m != "" {
			out = append(out, f("known-failure", "error", fmt.Sprintf("%s (exit %d)", k.What, exit), lineOf(output, m), k.Issues...))
		}
	}
	if len(out) > 0 {
		return out
	}
	if exit != 0 {
		out = append(out, f("exit-code", "error", fmt.Sprintf("exit %d, expected 0", exit), lastLine(output)))
	}
	for _, m := range failedRow.FindAllStringSubmatch(output, -1) {
		out = append(out, f("catch-up-row", "error", "a catch-up row failed", m[0]))
	}
	if step.Doctor {
		for _, m := range doctorRow.FindAllStringSubmatch(output, -1) {
			out = append(out, f("doctor-row", "error", fmt.Sprintf("doctor reports %s: %s", m[1], m[2]), m[0]))
		}
	}
	for _, m := range warningLine.FindAllStringSubmatch(output, -1) {
		out = append(out, f("warning", "warning", "the command printed a warning", strings.TrimSpace(m[0])))
	}
	return out
}

func lineOf(text, match string) string {
	i := strings.Index(text, match)
	start := strings.LastIndexByte(text[:i], '\n') + 1
	end := strings.IndexByte(text[i:], '\n')
	if end < 0 {
		return strings.TrimSpace(text[start:])
	}
	return strings.TrimSpace(text[start : i+end])
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// tail keeps the end of a command's output for the report.
func tail(text string, lines, bytes int) string {
	text = strings.TrimRight(text, "\n")
	parts := strings.Split(text, "\n")
	if len(parts) > lines {
		parts = append([]string{"…"}, parts[len(parts)-lines:]...)
	}
	text = strings.Join(parts, "\n")
	if len(text) > bytes {
		text = "…" + text[len(text)-bytes:]
	}
	return text
}

// Execute runs the steps in order. A step whose needs did not pass is
// skipped; once the context's budget is spent, every remaining step is.
func Execute(ctx context.Context, sb *Sandbox, steps []Step, stepTimeout time.Duration, progress io.Writer) *Report {
	start := time.Now()
	rep := &Report{Schema: reportSchema, Binary: BinaryInfo{Version: sb.Version, SHA256: sb.SHA256}, Tools: sb.Tools}
	status := map[string]string{}
	for i, step := range steps {
		res := Result{ID: step.ID, Scenario: step.Scenario(), Dir: filepath.ToSlash(filepath.Join("<work>", "ws", step.Dir))}
		if len(step.Args) > 0 {
			res.Command = sb.Redact("taba " + strings.Join(step.Args, " "))
		} else {
			res.Command = "(probe)"
		}
		if ctx.Err() != nil {
			res.Status, res.Reason = "skipped", "the time budget ran out"
			rep.Incomplete = true
		} else if missing := slices.IndexFunc(step.Needs, func(id string) bool { return status[id] != "pass" }); missing >= 0 {
			res.Status, res.Reason = "skipped", fmt.Sprintf("needs %s, which did not pass", step.Needs[missing])
		} else {
			fmt.Fprintf(progress, "→ %s: %s\n", step.ID, res.Command)
			began := time.Now()
			var findings []Finding
			if step.Probe != nil {
				findings = step.Probe(sb)
				for i := range findings {
					findings[i].Scenario, findings[i].Step = step.Scenario(), step.ID
					findings[i].Message, findings[i].Evidence = sb.Redact(findings[i].Message), sb.Redact(findings[i].Evidence)
					if findings[i].Severity == "" {
						findings[i].Severity = cmp.Or(step.Severity, "error")
					}
				}
			} else {
				exit, output, timedOut, err := runStep(ctx, sb, step, stepTimeout, i)
				output = sb.Redact(output)
				res.Output = tail(output, 30, 4000)
				switch {
				case err != nil:
					findings = []Finding{{Check: "run", Severity: "error", Scenario: step.Scenario(), Step: step.ID, Message: sb.Redact(err.Error())}}
				case timedOut:
					res.Status = "timeout"
					findings = []Finding{{Check: "timeout", Severity: "error", Scenario: step.Scenario(), Step: step.ID,
						Message: fmt.Sprintf("did not finish within %s", stepTimeout), Evidence: lastLine(output)}}
					if ctx.Err() != nil {
						rep.Incomplete = true
						findings[0].Message = "stopped when the time budget ran out"
					}
				default:
					res.ExitCode = &exit
					findings = Evaluate(step, exit, output)
				}
			}
			res.Duration = time.Since(began).Milliseconds()
			if res.Status == "" {
				res.Status = "pass"
				if slices.ContainsFunc(findings, func(f Finding) bool { return f.Severity == "error" }) {
					res.Status = "fail"
				}
			}
			rep.Findings = append(rep.Findings, findings...)
			fmt.Fprintf(progress, "  %s\n", res.Status)
		}
		status[step.ID] = res.Status
		rep.Steps = append(rep.Steps, res)
	}
	rep.DurationMS = time.Since(start).Milliseconds()
	rep.finish()
	return rep
}

// runStep runs one command in its own process group, so a timeout also ends
// whatever it started, and keeps its whole output as a log.
func runStep(ctx context.Context, sb *Sandbox, step Step, limit time.Duration, n int) (exit int, output string, timedOut bool, err error) {
	sctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	dir := filepath.Join(sb.WS, step.Dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, "", false, err
	}
	cmd := sb.command(sctx, dir, sb.Taba, step.Args...)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	ownProcessGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Run()
	output = buf.String()
	name := fmt.Sprintf("%02d-%s.log", n, strings.ReplaceAll(step.ID, "/", "-"))
	_ = os.WriteFile(filepath.Join(sb.Logs, name), []byte(fmt.Sprintf("$ %s\n(in %s)\n%s", "taba "+strings.Join(step.Args, " "), dir, output)), 0o644)
	if sctx.Err() != nil {
		return -1, output, true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), output, false, nil
	}
	return 0, output, false, err
}
