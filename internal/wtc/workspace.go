package wtc

import (
	"os"
	"path/filepath"
	"sort"
)

// WorkspaceCollections returns the direct child folders with a harness
// directory: candidates, not confirmed collections. Each caller opens or
// discovers the target independently, which confirms it is a collection, so an
// invalid one does not prevent the rest of a workspace sweep. Folders a retire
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
