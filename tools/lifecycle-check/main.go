// Command lifecycle-check drives a taba binary through the local-project
// lifecycle in a throwaway home with synthetic repositories (#766):
//
//	go run ./tools/lifecycle-check -binary ./taba [-json report.json] [-summary summary.md]
//
// It needs git and the binary under test, nothing else: the remotes are bare
// repositories on disk, git may use only file:// remotes, and no forge CLI,
// version manager or credential is reachable. The report lists every step and
// every finding; see README.md for the checks and the exit codes.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
)

// Exit codes. A finding is a failed check; incomplete means the time budget
// ran out before every step ran.
const (
	exitPass       = 0
	exitFindings   = 1
	exitUsage      = 2
	exitIncomplete = 3
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lifecycle-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	binary := fs.String("binary", "", "taba binary to check (required)")
	work := fs.String("work", "", "empty or missing directory for the run (default: a new temporary directory, removed afterwards)")
	jsonOut := fs.String("json", "", "write the JSON report here instead of standard output")
	summary := fs.String("summary", "", "also write a Markdown summary here, e.g. $GITHUB_STEP_SUMMARY (appended)")
	budget := fs.Duration("timeout", 5*time.Minute, "time budget for the whole run")
	stepTimeout := fs.Duration("step-timeout", 90*time.Second, "time limit for one command")
	keep := fs.Bool("keep", false, "keep the default temporary directory, with a log per step")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *binary == "" || fs.NArg() > 0 || *budget <= 0 || *stepTimeout <= 0 {
		fmt.Fprintln(stderr, "usage: lifecycle-check -binary <taba> [-work dir] [-json file] [-summary file] [-timeout d] [-step-timeout d] [-keep]")
		return exitUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), *budget)
	defer cancel()
	sb, err := newSandbox(ctx, *binary, *work)
	if err != nil {
		fmt.Fprintln(stderr, "lifecycle-check:", err)
		return exitUsage
	}
	if *work == "" && !*keep {
		defer os.RemoveAll(sb.Work)
	}
	rep := Execute(ctx, sb, scenarios(sb), *stepTimeout, stderr)
	if err := writeReport(rep, *jsonOut, *summary, stdout); err != nil {
		fmt.Fprintln(stderr, "lifecycle-check:", err)
		return exitUsage
	}
	if *work != "" || *keep {
		fmt.Fprintf(stderr, "logs: %s\n", sb.Logs)
	}
	return rep.ExitCode
}

func writeReport(rep *Report, jsonOut, summary string, stdout io.Writer) error {
	data, err := rep.JSON()
	if err != nil {
		return err
	}
	if jsonOut == "" {
		_, err = stdout.Write(data)
	} else {
		err = os.WriteFile(jsonOut, data, 0o644)
	}
	if err != nil {
		return err
	}
	if summary == "" {
		return nil
	}
	f, err := os.OpenFile(summary, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, werr := io.WriteString(f, rep.Markdown())
	return errors.Join(werr, f.Close())
}
