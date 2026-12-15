package taba

import (
	"errors"
	"path/filepath"
)

func preferTabaPath(current, legacy string, compat bool) (use, ignored string) {
	legacyExists := conventionPathExists(legacy)
	if conventionPathExists(current) || !legacyExists || !compat {
		if legacyExists {
			return current, legacy
		}
		return current, ""
	}
	return legacy, ""
}

func (c *Context) HarnessHooksDir() (use, ignored string) {
	return preferTabaPath(filepath.Join(c.Harness, "hooks", "taba"), filepath.Join(c.Harness, "hooks", "wtc"), c.WTCCompat())
}

func (c *Context) BrowseOverlay() (use, ignored string) {
	dir := filepath.Join(c.Harness, "overlays", "browse")
	return preferTabaPath(filepath.Join(dir, "taba-browse.lua"), filepath.Join(dir, "wtc-browse.lua"), c.WTCCompat())
}

const (
	taskMetadataKey       = "x-taba"
	legacyTaskMetadataKey = "x-wtc"
)

var errLegacyTaskMetadataOff = errors.New("x-wtc is an old name and the old names are off here; rename it to x-taba")

func normalizeTaskMetadata(task map[string]any, compat bool) error {
	old, legacy := task[legacyTaskMetadataKey]
	if !legacy {
		return nil
	}
	delete(task, legacyTaskMetadataKey)
	if _, current := task[taskMetadataKey]; current {
		return nil
	}
	if !compat {
		return errLegacyTaskMetadataOff
	}
	task[taskMetadataKey] = old
	return nil
}

func ignoredBeside(current, name string) string {
	if conventionPathExists(current) {
		return "ignored because " + name + " exists"
	}
	return ""
}
