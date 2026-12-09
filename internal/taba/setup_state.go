package taba

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// setupStateFile records the setup steps of a collection that have not
// completed: a worktree's init hook stays recorded from checkout until it
// succeeds, so a command that stopped part way, or a failed hook, remains
// visible to doctor. Collections made before this record have none, and
// nothing is reported for them.
const setupStateFile = ".taba-setup.json"

const (
	initPending = "pending"
	initFailed  = "failed"
)

type setupState struct {
	Init map[string]string `json:"init,omitempty"`
}

func readSetupState(collection string) (setupState, error) {
	state := setupState{}
	data, err := os.ReadFile(filepath.Join(collection, setupStateFile))
	if os.IsNotExist(err) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, fmt.Errorf("%s: %w", setupStateFile, err)
	}
	return state, nil
}

func (c *Context) updateSetupState(change func(*setupState)) error {
	state, err := readSetupState(c.Collection)
	if err != nil {
		return err
	}
	if state.Init == nil {
		state.Init = map[string]string{}
	}
	change(&state)
	path := filepath.Join(c.Collection, setupStateFile)
	if len(state.Init) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.Collection, setupStateFile+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// markInitPending records that each worktree directory still needs its init
// hook.
func (c *Context) markInitPending(dirs []string) error {
	if len(dirs) == 0 {
		return nil
	}
	return c.updateSetupState(func(state *setupState) {
		for _, dir := range dirs {
			state.Init[dir] = initPending
		}
	})
}

// runRepoInit runs a worktree's init hook and records its outcome. A failed
// hook is reported but keeps the worktree, as before.
func (c *Context) runRepoInit(worktree string) {
	err := c.runRepoLifecycle(worktree, "init")
	dir := filepath.Base(worktree)
	if recordErr := c.updateSetupState(func(state *setupState) {
		if err != nil {
			state.Init[dir] = initFailed
		} else {
			delete(state.Init, dir)
		}
	}); recordErr != nil {
		fmt.Fprintln(os.Stderr, "cannot record init outcome:", recordErr)
	}
}

// incompleteInit lists, sorted, the worktrees whose init hook has not
// completed, with their recorded state, skipping worktrees no longer present.
func (c *Context) incompleteInit() ([]string, error) {
	state, err := readSetupState(c.Collection)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, dir := range slices.Sorted(maps.Keys(state.Init)) {
		if _, err := os.Stat(filepath.Join(c.Collection, dir)); err != nil {
			continue
		}
		out = append(out, dir+" ("+state.Init[dir]+")")
	}
	return out, nil
}
