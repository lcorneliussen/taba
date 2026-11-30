package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// prEnlistCLI runs `pr` subcommands and returns stdout and stderr.
func prEnlistCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var asJSON bool
	root := &cobra.Command{Use: "taba", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().BoolVar(&asJSON, "json", false, "")
	addPRCommands(root, &asJSON)
	root.SetArgs(args)
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	capture := func(target **os.File) (func() string, error) {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		previous := *target
		*target = w
		return func() string {
			*target = previous
			w.Close()
			out, _ := io.ReadAll(r)
			r.Close()
			return string(out)
		}, nil
	}
	stdout, err := capture(&os.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := capture(&os.Stderr)
	if err != nil {
		stdout()
		t.Fatal(err)
	}
	runErr := root.Execute()
	errOut := stderr()
	return stdout(), errOut, runErr
}

func prEnlistCollection(t *testing.T, remote string) string {
	t.Helper()
	collection := t.TempDir()
	if err := os.MkdirAll(filepath.Join(collection, "harness"), 0700); err != nil {
		t.Fatal(err)
	}
	body := "repos:\n  - name: widget\n    remote: " + remote + "\n    default_ref: origin/main\n"
	if err := os.WriteFile(filepath.Join(collection, "harness", ".harness-repos.yml"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return collection
}

func TestPREnlistWarnsWhenUnverified(t *testing.T) {
	collection := prEnlistCollection(t, "https://example.invalid/widget.git")
	out, errOut, err := prEnlistCLI(t, "pr", "enlist", "widget", "7", "--branch", "topic", "--collection", collection, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		OK   bool `json:"ok"`
		Data struct {
			Branch string `json:"branch"`
		} `json:"data"`
		Meta struct {
			Verified bool     `json:"verified"`
			Warnings []string `json:"warnings"`
		} `json:"meta"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("json output %q: %v", out, err)
	}
	if !result.OK || result.Meta.Verified || len(result.Meta.Warnings) != 1 || !strings.Contains(result.Meta.Warnings[0], "unverified") || result.Data.Branch != "topic" {
		t.Fatalf("unverified enlistment = %+v", result)
	}
	if !strings.HasPrefix(errOut, "warning: widget#7 is enlisted unverified") {
		t.Fatalf("stderr = %q", errOut)
	}
}

func TestPREnlistVerifiesAgainstGitHub(t *testing.T) {
	collection := prEnlistCollection(t, "https://github.com/example/widget.git")
	bin := t.TempDir()
	script := "#!/bin/sh\nprintf '{\"number\":7,\"headRefName\":\"feature/real\",\"url\":\"https://github.com/example/widget/pull/7\",\"title\":\"Synthetic title\"}\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, _, err := prEnlistCLI(t, "pr", "enlist", "widget", "7", "--branch", "main", "--collection", collection)
	if err == nil || !strings.Contains(err.Error(), `head branch "feature/real", not "main"`) {
		t.Fatalf("base branch accepted: %v", err)
	}
	out, errOut, err := prEnlistCLI(t, "pr", "enlist", "widget", "7", "--collection", collection, "--json")
	if err != nil || errOut != "" {
		t.Fatalf("verified enlist: %v, stderr %q", err, errOut)
	}
	var result struct {
		Data struct {
			Branch, Title string
		} `json:"data"`
		Meta map[string]any `json:"meta"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("json output %q: %v", out, err)
	}
	if result.Data.Branch != "feature/real" || result.Data.Title != "Synthetic title" || result.Meta["verified"] != true || result.Meta["warnings"] != nil {
		t.Fatalf("verified enlistment = %+v", result)
	}
}
