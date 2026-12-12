package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

const reportSchema = "taba-lifecycle-check/v1"

// Report is the machine-readable result of one run.
type Report struct {
	Schema     string     `json:"schema"`
	Result     string     `json:"result"` // pass, fail or incomplete
	ExitCode   int        `json:"exit_code"`
	Binary     BinaryInfo `json:"binary"`
	DurationMS int64      `json:"duration_ms"`
	Tools      []string   `json:"path_tools"`
	Counts     Counts     `json:"counts"`
	Steps      []Result   `json:"steps"`
	Findings   []Finding  `json:"findings"`
	Incomplete bool       `json:"-"`
}

// BinaryInfo identifies the build that ran, never where it came from.
type BinaryInfo struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

type Counts struct {
	Steps    int `json:"steps"`
	Passed   int `json:"passed"`
	Failed   int `json:"failed"`
	Skipped  int `json:"skipped"`
	Errors   int `json:"errors"`
	Warnings int `json:"warnings"`
}

func (r *Report) finish() {
	if r.Findings == nil {
		r.Findings = []Finding{}
	}
	r.Counts = Counts{Steps: len(r.Steps)}
	for _, s := range r.Steps {
		switch s.Status {
		case "pass":
			r.Counts.Passed++
		case "skipped":
			r.Counts.Skipped++
		default:
			r.Counts.Failed++
		}
	}
	for _, f := range r.Findings {
		if f.Severity == "error" {
			r.Counts.Errors++
		} else {
			r.Counts.Warnings++
		}
	}
	switch {
	case r.Incomplete:
		r.Result, r.ExitCode = "incomplete", exitIncomplete
	case r.Counts.Errors > 0 || r.Counts.Failed > 0 || r.Counts.Skipped > 0:
		r.Result, r.ExitCode = "fail", exitFindings
	default:
		r.Result, r.ExitCode = "pass", exitPass
	}
}

func (r *Report) JSON() ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(r)
	return b.Bytes(), err
}

// Markdown is the run summary for a person or a CI job summary.
func (r *Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Lifecycle check: %s (taba %s)\n\n", r.Result, r.Binary.Version)
	fmt.Fprintf(&b, "%d steps: %d passed, %d failed, %d skipped · %d errors, %d warnings · %.1fs\n\n",
		r.Counts.Steps, r.Counts.Passed, r.Counts.Failed, r.Counts.Skipped, r.Counts.Errors, r.Counts.Warnings, float64(r.DurationMS)/1000)
	b.WriteString("| Step | Command | Result | Exit |\n| --- | --- | --- | --- |\n")
	for _, s := range r.Steps {
		exit := ""
		if s.ExitCode != nil {
			exit = fmt.Sprint(*s.ExitCode)
		}
		result := s.Status
		if s.Reason != "" {
			result += " (" + s.Reason + ")"
		}
		fmt.Fprintf(&b, "| %s | `%s` | %s | %s |\n", s.ID, s.Command, result, exit)
	}
	if len(r.Findings) > 0 {
		b.WriteString("\n| Severity | Step | Check | Issues | Finding |\n| --- | --- | --- | --- | --- |\n")
		for _, f := range r.Findings {
			issues := make([]string, len(f.Issues))
			for i, n := range f.Issues {
				issues[i] = fmt.Sprintf("#%d", n)
			}
			msg := f.Message
			if f.Evidence != "" {
				msg += ": `" + strings.ReplaceAll(f.Evidence, "|", `\|`) + "`"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", f.Severity, f.Step, f.Check, strings.Join(issues, " "), msg)
		}
	}
	b.WriteString("\n")
	return b.String()
}
