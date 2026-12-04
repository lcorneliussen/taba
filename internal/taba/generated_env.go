package taba

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"taba.sh/taba/internal/envcompat"
)

// GeneratedEnvironment names the settings of this collection's generated
// .env.collection that the process still carries with their generated value:
// the collection's own environment, as mise or direnv load it. A command that
// goes on to act on another collection drops them first, so a receiver never
// reads them as foreign assignments (#644). A value that differs came from
// somewhere else and is not named; it stays subject to the receiver's policy.
// A control root is named only when it is the one this collection's policy
// selected.
func (c *Context) GeneratedEnvironment() ([]string, error) {
	if c.Collection == "" {
		return nil, nil
	}
	path := filepath.Join(c.Collection, ".env.collection")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot inspect collection environment")
	}
	// Opening this collection already refused a non-regular file (the
	// receiving-environment check); this keeps a later swap from being read.
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("collection environment must be a regular file, not a symlink or special file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read collection environment")
	}
	var names []string
	for name, value := range envcompat.Assignments(data) {
		if current, ok := os.LookupEnv(name); !ok || current != value {
			continue
		}
		if slices.Contains(rootAliases, name) && (c.ConfigRoot == "" || !sameCanonicalPath(value, c.ConfigRoot)) {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}
