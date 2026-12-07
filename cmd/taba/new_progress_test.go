package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

// captureStderr runs fn with os.Stderr redirected and returns what it wrote.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = saved }()
	done := make(chan string)
	go func() {
		data, _ := io.ReadAll(r)
		done <- string(data)
	}()
	fn()
	_ = w.Close()
	os.Stderr = saved
	return <-done
}

func TestNewProgressReachesTheCreationAndDrawsNothingForAgents(t *testing.T) {
	t.Setenv("TABA_OUTPUT", "plain")
	var got []string
	stderr := captureStderr(t, func() {
		opt := taba.NewOptions{Slug: "example"}
		result, err := withNewProgress(&opt, false, func() (taba.NewResult, error) {
			if opt.Progress == nil {
				t.Fatal("creation got no progress callback")
			}
			opt.Progress("checking out example")
			opt.Progress("")
			got = append(got, "ran")
			return taba.NewResult{Collection: "example"}, nil
		})
		if err != nil || result.Collection != "example" {
			t.Fatalf("withNewProgress changed the result: %+v %v", result, err)
		}
	})
	if len(got) != 1 {
		t.Fatalf("creation ran %d times", len(got))
	}
	if stderr != "" {
		t.Fatalf("a plain run drew progress: %q", stderr)
	}
}

func TestNewStandaloneDrawsNothingForJSON(t *testing.T) {
	t.Setenv("TABA_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join(t.TempDir(), "standalone")
	var err error
	stderr := captureStderr(t, func() {
		devnull, openErr := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if openErr != nil {
			t.Fatal(openErr)
		}
		defer devnull.Close()
		stdout := os.Stdout
		os.Stdout = devnull
		defer func() { os.Stdout = stdout }()
		err = runNewStandalone(dir, nil, "", true)
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(stderr, "\x1b\r") {
		t.Fatalf("--json drew progress: %q", stderr)
	}
}
