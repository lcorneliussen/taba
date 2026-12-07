package taba

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectionRuntimeRecord(t *testing.T) {
	dir := t.TempDir()
	if kind, err := CollectionRuntime(dir); kind != "" || err != nil {
		t.Fatalf("no record: got %q %v", kind, err)
	}
	if err := RecordCollectionRuntime(dir, "rex"); err != nil {
		t.Fatal(err)
	}
	if kind, err := CollectionRuntime(dir); kind != "rex" || err != nil {
		t.Fatalf("recorded rex: got %q %v", kind, err)
	}
	if err := RecordCollectionRuntime(dir, "tmux"); err == nil {
		t.Fatal("an unknown runtime was recorded")
	}
	if err := os.WriteFile(filepath.Join(dir, ".wtc", "runtime"), []byte("screen\n"), 0o644); err != nil { // taba:allow-wtc: the collection state directory until 0.3
		t.Fatal(err)
	}
	if _, err := CollectionRuntime(dir); err == nil || !strings.Contains(err.Error(), "expected herdr, rex") {
		t.Fatalf("an unknown record is not an error: %v", err)
	}
}
