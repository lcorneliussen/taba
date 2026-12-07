package taba

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Runtimes that can hold a collection's panes. A collection records the one
// it was opened in, so every later command finds it there, wherever that
// command runs.
var collectionRuntimes = []string{"herdr", "rex"}

// ValidCollectionRuntime reports whether kind can hold a collection.
func ValidCollectionRuntime(kind string) bool {
	for _, known := range collectionRuntimes {
		if kind == known {
			return true
		}
	}
	return false
}

// CollectionRuntimeNames lists the runtimes a collection can be opened in.
func CollectionRuntimeNames() string {
	return strings.Join(collectionRuntimes, ", ")
}

func collectionRuntimeFile(collection string) string {
	return filepath.Join(collection, ".wtc", "agent-runtime") // taba:allow-wtc: the collection state directory until 0.3; .wtc/runtime belongs to taba svc
}

// CollectionRuntime is the runtime recorded for the collection at dir, or ""
// when none is recorded. An unreadable or unknown record is an error, so a
// command never guesses another runtime for a collection that has one.
func CollectionRuntime(collection string) (string, error) {
	if collection == "" {
		return "", nil
	}
	data, err := os.ReadFile(collectionRuntimeFile(collection))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	kind := strings.TrimSpace(string(data))
	if !ValidCollectionRuntime(kind) {
		return "", fmt.Errorf("%s records runtime %q; expected %s", collectionRuntimeFile(collection), kind, CollectionRuntimeNames())
	}
	return kind, nil
}

// RecordCollectionRuntime records the runtime that now holds the collection.
func RecordCollectionRuntime(collection, kind string) error {
	if !ValidCollectionRuntime(kind) {
		return fmt.Errorf("runtime %q: expected %s", kind, CollectionRuntimeNames())
	}
	path := collectionRuntimeFile(collection)
	if current, err := CollectionRuntime(collection); err == nil && current == kind {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(kind+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
