package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	exitPass       = 0
	exitFindings   = 1
	exitUsage      = 2
	exitIncomplete = 3
)

const usage = `Usage: lifecycle-check -binary <taba> | -source <checkout> [flags]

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
	binary := fs.String("binary", "", "taba binary to check")
	source := fs.String("source", "", "check a build of this taba checkout instead, as an edge version of its commit unless -version is given")
	buildOnly := fs.String("build", "", "with -source: only build the binary to this path and print its version")
	version := fs.String("version", "", "with -source: the version to build, e.g. the release being cut (default: an edge version of the commit)")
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
	if (*binary == "") == (*source == "") || (*buildOnly != "" || *version != "") && *source == "" || fs.NArg() > 0 || *budget <= 0 || *stepTimeout <= 0 {
		fs.Usage()
		return exitUsage
	}
	if *source != "" {
		built, err := build(*source, *version, *buildOnly)
		if err != nil {
			fmt.Fprintln(stderr, "lifecycle-check:", err)
			return exitUsage
		}
		if *buildOnly != "" {
			fmt.Fprintln(stdout, built.version)
			return exitPass
		}
		defer os.RemoveAll(built.dir)
		*binary = built.path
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

type built struct{ path, dir, version string }

func build(source, version, output string) (built, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	var err error
	if version == "" {
		if version, err = sourceVersion(ctx, source); err != nil {
			return built{}, err
		}
	}
	b := built{path: output, version: version}
	if output == "" {
		if b.dir, err = os.MkdirTemp("", "lifecycle-check-build-"); err != nil {
			return built{}, err
		}
		b.path = filepath.Join(b.dir, "taba")
	}
	if err := buildSource(ctx, source, version, b.path); err != nil {
		if b.dir != "" {
			os.RemoveAll(b.dir)
		}
		return built{}, err
	}
	return b, nil
}
