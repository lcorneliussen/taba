package wtc

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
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
