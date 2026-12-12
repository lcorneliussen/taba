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

const (
	exitPass       = 0
	exitFindings   = 1
	exitUsage      = 2
	exitIncomplete = 3
)

const usage = `Usage: lifecycle-check -binary <taba> [flags]

Runs the binary through the local-project lifecycle (init --local, new,
add-repo, promote, join, attach, then status, catch-up, doctor and svc) in a
throwaway home with synthetic file:// remotes, and prints a JSON report.

Exit codes: 0 pass, 1 a check failed, 2 usage error or the binary cannot run,
3 the time budget ran out.

Flags:
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lifecycle-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, usage)
		fs.PrintDefaults()
	}
	binary := fs.String("binary", "", "taba binary to check (required)")
	work := fs.String("work", "", "empty or missing directory for the run (default: a new temporary directory, removed afterwards)")
	jsonOut := fs.String("json", "", "write the JSON report here instead of standard output")
	summary := fs.String("summary", "", "also write a Markdown summary here, e.g. $GITHUB_STEP_SUMMARY (appended)")
	budget := fs.Duration("timeout", 5*time.Minute, "time budget for the steps, after the synthetic remotes are set up")
	stepTimeout := fs.Duration("step-timeout", 90*time.Second, "time limit for one command")
	keep := fs.Bool("keep", false, "keep the default temporary directory, with a log per step")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return exitPass
	} else if err != nil {
		return exitUsage
	}
	if *binary == "" || fs.NArg() > 0 || *budget <= 0 || *stepTimeout <= 0 {
		fs.Usage()
		return exitUsage
	}
	temporary := *work == ""
	if temporary {
		dir, err := os.MkdirTemp("", "lifecycle-check-")
		if err != nil {
			fmt.Fprintln(stderr, "lifecycle-check:", err)
			return exitUsage
		}
		*work = dir
		if !*keep {
			defer os.RemoveAll(dir)
		}
	}
	setup, cancelSetup := context.WithTimeout(context.Background(), time.Minute)
	defer cancelSetup()
	sb, err := newSandbox(setup, *binary, *work)
	if err != nil {
		fmt.Fprintln(stderr, "lifecycle-check:", err)
		return exitUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), *budget)
	defer cancel()
	rep := Execute(ctx, sb, scenarios(sb), *stepTimeout, stderr)
	if err := writeReport(rep, *jsonOut, *summary, stdout); err != nil {
		fmt.Fprintln(stderr, "lifecycle-check:", err)
		return exitUsage
	}
	if !temporary || *keep {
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
