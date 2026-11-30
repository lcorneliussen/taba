package wtc

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// WorkspaceCollections returns the direct child folders that claim to be a
// collection: candidates, not confirmed collections. Callers that act on a
// folder open or discover it first, independently, so an invalid one does not
// prevent the rest of a workspace sweep, and a claimed but broken one is still
// reported. Dot-folders (.bare, the default .config control root) are never
// collections, nor is a folder whose harness directory carries no collection
// marker, such as a tools-only folder. Folders a retire left behind are not
// collections, whatever they still hold.
func WorkspaceCollections(workspace string) ([]string, error) {
	entries, err := os.ReadDir(workspace)
	if err != nil {
		return nil, err
	}
	var collections []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dir := filepath.Join(workspace, entry.Name())
		info, err := os.Lstat(filepath.Join(dir, "harness"))
		if err == nil && info.IsDir() && !RetiredFolder(dir) && claimsCollection(dir) {
			collections = append(collections, dir)
		}
	}
	sort.Strings(collections)
	return collections, nil
}

// claimsCollection reports whether a folder with a harness directory says it
// is a collection: a collection descriptor, a config directory or harness
// registry, or a harness that is a Git worktree. A marker that cannot be read
// still claims, so the sweep surfaces the broken collection instead of
// hiding it.
func claimsCollection(dir string) bool {
	if descriptorPresent(dir, CollectionDescriptorFile) {
		return true
	}
	if present, err := legacyCollectionMarker(dir); present || err != nil {
		return true
	}
	_, err := os.Lstat(filepath.Join(dir, "harness", ".git"))
	return !os.IsNotExist(err)
}

// WorkspaceSweepCollections is WorkspaceCollections for a sweep started from
// this collection: it also leaves out the configured control root, which may
// sit inside the workspace under any name and hold a harness folder of its own.
func (c *Context) WorkspaceSweepCollections() ([]string, error) {
	dirs, err := WorkspaceCollections(c.Workspace)
	if err != nil {
		return nil, err
	}
	root := c.ConfigRoot
	if root == "" {
		if scope, err := c.ValidateControlRoot(); err == nil {
			root = scope.Root
		}
	}
	if root == "" {
		return dirs, nil
	}
	collections := dirs[:0]
	for _, dir := range dirs {
		if !sameCanonicalPath(dir, root) {
			collections = append(collections, dir)
		}
	}
	return collections, nil
}

// RetiredFolders returns direct child folders that carry a retire marker.
func RetiredFolders(workspace string) ([]string, error) {
	entries, err := os.ReadDir(workspace)
	if err != nil {
		return nil, err
	}
	var folders []string
	for _, entry := range entries {
		dir := filepath.Join(workspace, entry.Name())
		if entry.IsDir() && RetiredFolder(dir) {
			folders = append(folders, dir)
		}
	}
	sort.Strings(folders)
	return folders, nil
}
