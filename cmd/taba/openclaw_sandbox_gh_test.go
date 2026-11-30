package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"taba.sh/taba/internal/openclaw"
)

// fakeGhToken is what the fake gh prints where a real one prints a token.
// It is a placeholder, not a credential.
const fakeGhToken = "fake-gh-token-placeholder-542"

// fakeGh puts a gh on the PATH that prints fakeGhToken to stdout and to
// stderr, runs extra, and exits with code. Before it prints, it notes in the
// returned file where its stdout and its stderr go: "null" for the null
// device, "pipe" for a pipe, which is how a child's output reaches a parent
// that reads it, and "other" for anything else, a regular file among them.
func fakeGh(t *testing.T, code int, extra string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake gh is a shell script")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "streams")
	script := "#!/bin/sh\n" +
		"out=other; [ -p /dev/stdout ] && out=pipe; [ /dev/stdout -ef /dev/null ] && out=null\n" +
		"err=other; [ -p /dev/stderr ] && err=pipe; [ /dev/stderr -ef /dev/null ] && err=null\n" +
		"printf 'stdout:%s stderr:%s\\n' \"$out\" \"$err\" > '" + log + "'\n" +
		"printf '%s\\n' '" + fakeGhToken + "'\n" +
		"printf 'token: %s\\n' '" + fakeGhToken + "' >&2\n" +
		extra + "\n" +
		"exit " + strconv.Itoa(code) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func sandboxSessionGateway(t *testing.T) *openclaw.HTTPGateway {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"repo":"api","branch":"openclaw/12-x","base":"main","repos":["api"]}`))
	}))
	t.Cleanup(srv.Close)
	return openclaw.GatewayFromEnv(func(string) string { return srv.URL })
}

// noToken fails when the token shows up in what doctor reports, as text or
// as --json.
func noToken(t *testing.T, checks []doctorCheck) {
	t.Helper()
	body, err := json.Marshal(checks)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), fakeGhToken) {
		t.Fatalf("the token reached doctor's report: %s", body)
	}
}

func TestSandboxDoctorProbesGhWithoutReadingTheToken(t *testing.T) {
	log := fakeGh(t, 0, "")
	gw := sandboxSessionGateway(t)

	checks := sandboxChecks(gw, func(string) string { return "" }, realOpenClawEnv())
	if checks[1].OK || !strings.Contains(checks[1].Detail, "a gh login") {
		t.Fatalf("a signed-in gh is a credential that may push: %+v", checks[1])
	}
	noToken(t, checks)
	streams, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("gh auth token was not run: %v", err)
	}
	if got := strings.TrimSpace(string(streams)); got != "stdout:null stderr:null" {
		t.Fatalf("gh's output did not go to the null device (%s): doctor can read the token", got)
	}
}

func TestSandboxDoctorFindsNoGhLoginWhenGhFailsOrHangs(t *testing.T) {
	for _, tc := range []struct {
		name    string
		code    int
		extra   string
		timeout time.Duration
	}{
		{"signed out", 1, "", 30 * time.Second},
		{"hung", 0, "sleep 30", 3 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeGh(t, tc.code, tc.extra)
			env := realOpenClawEnv()
			env.probe = exitStatus(tc.timeout)
			start := time.Now()
			checks := sandboxChecks(sandboxSessionGateway(t), func(string) string { return "" }, env)
			if elapsed := time.Since(start); elapsed > tc.timeout+10*time.Second {
				t.Fatalf("doctor waited %s on gh", elapsed)
			}
			if strings.Contains(checks[1].Detail, "gh login") {
				t.Fatalf("a gh that fails or hangs is not a login: %+v", checks[1])
			}
			noToken(t, checks)
		})
	}
}

func TestExitStatusKeepsOutputOut(t *testing.T) {
	cases := []struct {
		name    string
		code    int
		extra   string
		timeout time.Duration
		want    string // "" for success, else a part of the error
	}{
		{"success", 0, "", 30 * time.Second, ""},
		{"failure", 4, "", 30 * time.Second, "gh exited with status 4"},
		{"timeout", 0, "sleep 30", 3 * time.Second, "gh did not finish within 3s"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			log := fakeGh(t, tc.code, tc.extra)
			start := time.Now()
			err := exitStatus(tc.timeout)("gh", "auth", "token")
			if elapsed := time.Since(start); elapsed > tc.timeout+10*time.Second {
				t.Fatalf("waited %s for gh", elapsed)
			}
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("a gh that exits 0: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("want an error with %q, got %v", tc.want, err)
			}
			if err != nil {
				if strings.Contains(err.Error(), fakeGhToken) {
					t.Fatalf("the error carries gh's output: %v", err)
				}
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					t.Fatalf("the error wraps the child's exit, which can carry its stderr: %#v", err)
				}
			}
			streams, readErr := os.ReadFile(log)
			if readErr != nil {
				t.Fatalf("gh was not run: %v", readErr)
			}
			if got := strings.TrimSpace(string(streams)); got != "stdout:null stderr:null" {
				t.Fatalf("gh's output did not go to the null device (%s)", got)
			}
		})
	}
}

func TestExitStatusReportsAMissingCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := exitStatus(time.Second)("gh", "auth", "token"); err == nil {
		t.Fatal("a gh that is not on the PATH succeeded")
	}
}
