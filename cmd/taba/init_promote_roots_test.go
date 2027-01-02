package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestInitPromotesFromTheOtherMembersShell(t *testing.T) {
	workspace, source := newPromoteFixture(t, false)
	leaveCollectionEnv(t, source)
	if _, _, err := initCLI(t, workspace, "new", "--standalone", "other", "api", "--json"); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(workspace, "other")
	loadGeneratedEnv(t, source)
	for _, flag := range []string{"--dry-run", "--yes"} {
		out, _, err := initCLI(t, workspace, "init", "--promote", flag)
		if err != nil || !strings.Contains(out, "unset TABA_CONFIG_ROOT") {
			t.Fatalf("%s: %v\n%s", flag, err, out)
		}
	}
	leaveCollectionEnv(t, source)
	for _, dir := range []string{source, other} {
		if root := memberOf(t, dir); !sameFile(root, workspace) {
			t.Fatalf("%s belongs to %s, not %s", dir, root, workspace)
		}
		if out, _, err := initCLI(t, dir, "status", "--json"); err != nil {
			t.Fatalf("status in a refreshed shell in %s: %v\n%s", dir, err, out)
		}
		rows, _ := doctorJSON(t, dir)
		for _, name := range []string{"registry", "setup"} {
			if row := doctorRow(t, rows, name); row["ok"] != true {
				t.Fatalf("doctor in a refreshed shell in %s: %+v", dir, row)
			}
		}
	}
}

func TestNewPromoteSaysHowToRefreshOpenShells(t *testing.T) {
	_, source := newPromoteFixture(t, false)
	out, _, err := initCLI(t, source, "new", "--promote", "xy", "api", "--no-open")
	if err != nil || !strings.Contains(out, "unset TABA_CONFIG_ROOT") {
		t.Fatalf("%v\n%s", err, out)
	}
}
