package taba

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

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

func (c *Context) runRepoInit(worktree string) error {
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
	return err
}

func (c *Context) RerunRepoInit(selector string) error {
	worktree := c.Harness
	if harnessRepo, _ := c.HarnessRepoName(); selector != "harness" && selector != harnessRepo {
		repo, err := c.Repository(selector)
		if err != nil {
			return err
		}
		worktree = c.WorktreeDir(repo.Name)
	}
	if info, err := os.Stat(worktree); err != nil || !info.IsDir() {
		return fmt.Errorf("no worktree for %s in this collection", selector)
	}
	if err := c.runRepoInit(worktree); err != nil {
		return fmt.Errorf("init hook for %s failed: %w", filepath.Base(worktree), err)
	}
	return nil
}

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
