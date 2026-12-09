package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/spf13/cobra"
	"taba.sh/taba/internal/openclaw"
	"taba.sh/taba/internal/prompts"
	"taba.sh/taba/internal/taba"
)

func TestSandboxChecks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wtc/session" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"repo":"api","branch":"openclaw/12-x","base":"main","repos":["api","web"]}`))
	}))
	defer srv.Close()
	gw := openclaw.GatewayFromEnv(func(string) string { return srv.URL })
	noProbe := func(string, ...string) error { return errors.New("no") }
	nothing := openClawEnv{run: func(name string, args ...string) (string, error) { return "", errors.New("no") }, probe: noProbe}

	checks := sandboxChecks(gw, func(string) string { return "" }, nothing)
	if len(checks) != 3 || !checks[0].OK || !strings.Contains(checks[0].Detail, "2 repos: api, web") || !checks[1].OK {
		t.Fatalf("a clean sandbox: %+v", checks)
	}
	if checks[2].Name != "projects" || checks[2].OK || checks[2].Required || !strings.Contains(checks[2].Detail, "discovery unavailable") {
		t.Fatalf("old gateway without project discovery: %+v", checks[2])
	}

	env := map[string]string{"GH_TOKEN": "x"}
	helper := openClawEnv{run: func(name string, args ...string) (string, error) {
		if name == "git" {
			return "store\n", nil
		}
		return "", errors.New("no")
	}, probe: noProbe}
	checks = sandboxChecks(gw, func(k string) string { return env[k] }, helper)
	if checks[1].OK || !strings.Contains(checks[1].Detail, "GH_TOKEN") || !strings.Contains(checks[1].Detail, "credential.helper") {
		t.Fatalf("a sandbox with credentials: %+v", checks[1])
	}

	srv.Close()
	if checks := sandboxChecks(gw, func(string) string { return "" }, nothing); checks[0].OK {
		t.Fatalf("an unreachable service: %+v", checks[0])
	}
}

func TestSandboxCatchUpTakesOnlyContinue(t *testing.T) {
	t.Setenv(openclaw.GatewayGitEnv, "http://127.0.0.1:1")
	for _, args := range [][]string{{"--from", "a"}, {"--dest", "develop"}, {"--all"}, {"other-collection"}} {
		var asJSON bool
		root := &cobra.Command{Use: "wtc", SilenceUsage: true, SilenceErrors: true}
		addCatchUpCommand(root, &asJSON)
		root.SetArgs(append([]string{"catch-up"}, args...))
		root.SetOut(io.Discard)
		if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "takes only --continue") {
			t.Errorf("catch-up %v in a sandbox: %v", args, err)
		}
	}
}

func TestSandboxChecksFindAGhLogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"repo":"api","branch":"openclaw/12-x","base":"main","repos":["api"]}`))
	}))
	defer srv.Close()
	gw := openclaw.GatewayFromEnv(func(string) string { return srv.URL })
	gh := openClawEnv{
		run: func(name string, args ...string) (string, error) { return "", errors.New("no") },
		probe: func(name string, args ...string) error {
			if name == "gh" && strings.Join(args, " ") == "auth token" {
				return nil
			}
			return errors.New("no")
		},
	}
	if checks := sandboxChecks(gw, func(string) string { return "" }, gh); checks[1].OK || !strings.Contains(checks[1].Detail, "gh login") {
		t.Fatalf("a gh login in the sandbox: %+v", checks[1])
	}
}

func TestSandboxCatchUpReportsResultWhenGuidanceFails(t *testing.T) {
	ctx := prompts.Context{
		Defaults: taba.PromptDefaults(),
		Project: fstest.MapFS{
			"prompts/openclaw/sandbox-conflicts.md": {Data: []byte("{{unknown}}")},
			"prompts/openclaw/sandbox-unstashed.md": {Data: []byte("{{unknown}}")},
		},
	}
	for _, result := range []openclaw.SandboxCatchUp{
		{Branch: "openclaw/sample", Base: "main", Conflicts: []string{"merge.txt"}},
		{Branch: "openclaw/sample", Base: "main", Merged: true, Unstashed: []string{"local.txt"},
			Delivered: &openclaw.Delivery{Branch: "openclaw/sample", Head: "abcdef", Commits: 1, Merges: 1}},
	} {
		output, err := recoveryOutput(t, func() error { return emitSandboxCatchUp(ctx, result, true) })
		if err != nil {
			t.Fatal(err)
		}
		var response struct {
			OK      bool
			Data    openclaw.SandboxCatchUp
			Summary string
		}
		if err := json.Unmarshal(output, &response); err != nil || !response.OK ||
			!reflect.DeepEqual(response.Data, result) || !strings.Contains(response.Summary, "prompt guidance unavailable") {
			t.Fatalf("catch-up result: %s (%v)", output, err)
		}
		if result.Merged && (!strings.Contains(response.Summary, "into openclaw/sample") || !strings.Contains(response.Summary, "local.txt")) {
			t.Fatalf("summary hid a completed merge or its restored edits: %s", response.Summary)
		}
	}
}
