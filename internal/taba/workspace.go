package taba

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// WorkspaceCollections returns the direct child folders with a harness
// directory: candidates, not confirmed collections. Callers that act on a
// folder open or discover it first, independently, so an invalid one does not
// prevent the rest of a workspace sweep. Folders a retire
// left behind are not collections, whatever they still hold.
func WorkspaceCollections(workspace string) ([]string, error) {
	entries, err := os.ReadDir(workspace)
	if err != nil {
		return nil, err
	}
	var collections []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(workspace, entry.Name())
		info, err := os.Lstat(filepath.Join(dir, "harness"))
		if err == nil && info.IsDir() && !RetiredFolder(dir) {
			collections = append(collections, dir)
		}
	}
	sort.Strings(collections)
	return collections, nil
}

// WorkspaceSweepCollections narrows WorkspaceCollections to the folders a
// workspace sweep started from this collection acts on. It leaves out
// dot-folders (.bare, the default .config control root), the configured
// control root wherever it sits in the workspace, and folders that have a
// harness directory but no collection marker, such as a tools-only folder. A
// folder that claims to be a collection stays a candidate even when it cannot
// be opened, so the sweep still reports it.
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
	var collections []string
	for _, dir := range dirs {
		if strings.HasPrefix(filepath.Base(dir), ".") || root != "" && sameCanonicalPath(dir, root) || !claimsCollection(dir) {
			continue
		}
		collections = append(collections, dir)
	}
	return collections, nil
}

// selectionSweepCollections is what status --all and catch-up --all select.
// In a local or harness project that is the project's members: folders whose
// collection descriptor places them in it, harness directory or not. A folder
// beside them that discovery places elsewhere, such as a standalone
// collection, is left out; one whose descriptor cannot be read stays a
// candidate, so the sweep reports it. Elsewhere it is
// WorkspaceSweepCollections.
func (c *Context) selectionSweepCollections() ([]string, error) {
	if p := c.memberProject(); p != nil {
		return projectSweepCollections(p.Root)
	}
	return c.WorkspaceSweepCollections()
}

func projectSweepCollections(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var collections []string
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || RetiredFolder(dir) || !descriptorPresent(dir, CollectionDescriptorFile) {
			continue
		}
		location, err := DiscoverLocation(dir)
		if err == nil && (location.Project == nil || !sameCanonicalPath(location.Collection, dir) || !sameCanonicalPath(location.Project.Root, root)) {
			continue
		}
		collections = append(collections, dir)
	}
	sort.Strings(collections)
	return collections, nil
}

// claimsCollection reports whether a folder with a harness directory says it
// is a collection: a collection descriptor or config directory at its root,
// or a registry or any .git entry (a worktree link, even a broken one) in its
// harness directory. A
// marker that cannot be read still claims, so the sweep surfaces the broken
// collection instead of hiding it.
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
