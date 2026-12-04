package taba

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A shell that activated a Go installation removed since (a toolchain
// upgrade) still exports its GOROOT; dev builds must not fail on it.
func TestDevGoCommandIgnoresARemovedGOROOT(t *testing.T) {
	t.Setenv("GOROOT", filepath.Join(t.TempDir(), "go", "1.0.0-removed"))
	out, err := devCommandOutput(devGoCommand(context.Background(), "env", "GOROOT"))
	if err != nil {
		t.Fatalf("go with a removed GOROOT: %v", err)
	}
	if root := strings.TrimSpace(string(out)); root == "" || strings.Contains(root, "1.0.0-removed") {
		t.Fatalf("go used GOROOT %q", root)
	}
}

func TestDevCommandOutputNamesTheToolsError(t *testing.T) {
	_, err := devCommandOutput(devGoCommand(context.Background(), "list", "./does-not-exist"))
	if err == nil || !strings.Contains(err.Error(), "does-not-exist") {
		t.Fatalf("error = %v; want go's own diagnostic", err)
	}
}

// The dev build's own go list, go env and go build run under a removed GOROOT.
func TestDevBuildStepsIgnoreARemovedGOROOT(t *testing.T) {
	_, source := devFollowFixture(t)
	t.Setenv("GOROOT", filepath.Join(t.TempDir(), "go", "1.0.0-removed"))
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := devFingerprint(ctx, source); err != nil {
		t.Fatalf("fingerprint with a removed GOROOT: %v", err)
	}
	build, tmp := devCompilerCommand(source, t.TempDir(), "0.0.1", io.Discard)
	if err := build.Run(); err != nil {
		t.Fatalf("go build with a removed GOROOT: %v", err)
	}
	if _, err := os.Stat(tmp); err != nil {
		t.Fatalf("go build wrote nothing: %v", err)
	}
}
