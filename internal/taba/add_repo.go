package taba

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type AddRepoOptions struct {
	Collection string
	Repos      []string
	Branch     string
	// Base, when set, becomes the receiving collection's base for every
	// added repository before it is checked out, so its worktree, the secret
	// ignore check and its init hook all see the branch the collection works
	// on. RepoBases sets it per repository and wins over Base.
	Base       string
	RepoBases  map[string]string
	BaseReason string
	// Progress, when set, receives a short name for each slow step as it
	// starts, for a terminal's progress line. An empty name means a hook or
	// a warning may write to the terminal now: hide the line until the next
	// named step. It never changes the result.
	Progress func(step string)
}

type AddRepoResult struct {
	Collection string   `json:"collection"`
	Added      []string `json:"added"`
	Skipped    []string `json:"skipped,omitempty"`
}

// AddRepositories extends an existing collection using its own registry and
// lifecycle configuration. Repository init runs after the collection env,
// secrets, skills, and MCP configuration are available.
func (c *Context) AddRepositories(opt AddRepoOptions) (AddRepoResult, error) {
	result := AddRepoResult{Added: []string{}}
	if len(opt.Repos) == 0 {
		return result, fmt.Errorf("at least one repository is required")
	}
	if opt.Branch != "" {
		if _, err := gitOutput("check-ref-format", "--branch", opt.Branch); err != nil {
			return result, fmt.Errorf("invalid explicit branch: %w", err)
		}
	}
	if opt.Base != "" || len(opt.RepoBases) > 0 {
		if opt.Base != "" {
			if _, err := normalizeRepoBase(opt.Base); err != nil {
				return result, err
			}
		}
		if err := validateNewBaseInputs(NewOptions{RepoBases: opt.RepoBases}); err != nil {
			return result, err
		}
		if opt.BaseReason == "" {
			opt.BaseReason = "selected with add-repo --base"
		}
		if err := validateBaseReason(opt.BaseReason); err != nil {
			return result, err
		}
	} else if opt.BaseReason != "" {
		return result, fmt.Errorf("--base-reason needs --base")
	}
	path := c.Collection
	if opt.Collection != "" {
		if err := c.RequireWorkspace("add-repo --collection"); err != nil {
			return result, err
		}
		if !collectionNamePattern.MatchString(opt.Collection) {
			return result, fmt.Errorf("invalid collection name %q", opt.Collection)
		}
		path = filepath.Join(c.Workspace, opt.Collection)
	}
	target, err := openCollection(path, c.creatingReceiver && sameCanonicalPath(path, c.Collection))
	if err != nil {
		return result, err
	}
	target.progress = opt.Progress
	result.Collection = target.Collection
	if _, err := os.Stat(filepath.Join(target.Collection, ".env.collection")); os.IsNotExist(err) {
		if _, err := target.ValidateControlRoot(); err != nil {
			return result, err
		}
	} else if err != nil {
		return result, err
	}
	if len(opt.Repos) > 1 && opt.Collection == "" {
		if _, err := target.Repository(opt.Repos[0]); err != nil {
			if info, statErr := os.Stat(filepath.Join(c.Workspace, opt.Repos[0], "harness")); statErr == nil && info.IsDir() {
				return result, fmt.Errorf("%q is a collection, not a repository; use --collection %s", opt.Repos[0], opt.Repos[0])
			}
		}
	}
	harnessRepo, err := target.HarnessRepoName()
	if err != nil {
		return result, err
	}
	seen := map[string]bool{}
	for _, name := range opt.Repos {
		if name == "harness" || name == harnessRepo {
			result.Skipped = append(result.Skipped, name)
			continue
		}
		repo, err := target.Repository(name)
		if err != nil {
			return result, err
		}
		if seen[repo.Name] {
			return result, fmt.Errorf("repository %q was requested more than once", repo.Name)
		}
		seen[repo.Name] = true
		// A sibling checked out under an earlier name is the same repository.
		for _, candidate := range repo.Names() {
			if _, err := os.Lstat(filepath.Join(target.Collection, candidate)); err == nil {
				return result, fmt.Errorf("worktree path already exists: %s", filepath.Join(target.Collection, candidate))
			} else if !os.IsNotExist(err) {
				return result, err
			}
		}
	}
	// New checkouts use the current name, even when requested by an alias.
	opt.Repos = append([]string(nil), opt.Repos...)
	for i, name := range opt.Repos {
		if repo, err := target.Repository(name); err == nil && name != "harness" && name != harnessRepo {
			opt.Repos[i] = repo.Name
		}
	}
	toAdd := make([]string, 0, len(seen))
	for _, name := range opt.Repos {
		if name != "harness" && name != harnessRepo {
			toAdd = append(toAdd, name)
		}
	}
	bases, err := target.addRepoBases(opt, toAdd)
	if err != nil {
		return result, err
	}
	values := map[string]string{"repositories": strings.Join(toAdd, ","), "branch": opt.Branch}
	target.reportProgress("running the add-repo.pre hook")
	if err := target.RunHook("add-repo.pre", values); err != nil {
		return result, err
	}
	restoreBases, err := target.applyAddRepoBases(bases, opt.BaseReason)
	if err != nil {
		return result, err
	}
	for _, name := range opt.Repos {
		if name == "harness" || name == harnessRepo {
			continue
		}
		target.reportProgress("checking out " + name)
		if err := target.AddWorktree(name, name, target.Collection, opt.Branch); err != nil {
			if rollbackErr := target.removeAddedWorktrees(result.Added); rollbackErr != nil {
				return result, fmt.Errorf("add %s: %w; rollback failed: %v", name, err, rollbackErr)
			}
			result.Added = []string{}
			if restoreErr := restoreBases(); restoreErr != nil {
				return result, fmt.Errorf("add %s: %w (earlier worktrees rolled back; restoring repository bases failed: %v)", name, err, restoreErr)
			}
			return result, fmt.Errorf("add %s: %w (earlier worktrees rolled back)", name, err)
		}
		result.Added = append(result.Added, name)
	}
	// Until each init hook has completed, doctor reports the repository as
	// set up only in part, also when this command stops before init.
	if err := target.markInitPending(result.Added); err != nil {
		return result, err
	}
	// A repository may have been added to the registry after this collection
	// was created. Refresh the environment before its init hook needs its port.
	target.reportProgress("writing the collection environment")
	if err := target.RunHook("env.pre", nil); err != nil {
		return result, err
	}
	target.reportProgress("writing the collection environment")
	env, err := target.RenderEnv()
	if err != nil {
		return result, err
	}
	oldEnv, err := os.ReadFile(filepath.Join(target.Collection, ".env.collection"))
	if err != nil && !os.IsNotExist(err) {
		return result, err
	}
	if !bytes.Equal(oldEnv, env) {
		if err := target.WriteEnv(env); err != nil {
			return result, err
		}
	}
	if err := target.EnsureEnvSupport(); err != nil {
		return result, err
	}
	if err := target.TrustMise(); err != nil {
		return result, err
	}
	if err := target.RunHook("env.post", nil); err != nil {
		return result, err
	}
	target.reportProgress("linking secrets")
	if err := target.RunHook("secrets.link.pre", nil); err != nil {
		return result, err
	}
	target.reportProgress("linking secrets")
	// A refused target leaves the rest of the setup to run; it is reported
	// once everything else is done.
	var refused *SecretRefusalError
	for _, name := range result.Added {
		if _, err := target.LinkSecrets(SecretLinkOptions{Repo: name}); deferSecretRefusal(err, &refused) != nil {
			return result, err
		}
	}
	if err := target.RunHook("secrets.link.post", nil); err != nil {
		return result, err
	}
	target.reportProgress("rendering skills")
	if _, err := target.RenderSkillsWithHooks(SkillRenderOptions{}); err != nil {
		return result, err
	}
	if _, err := os.Stat(filepath.Join(target.Harness, ".mcp-servers.yml")); err == nil {
		target.reportProgress("rendering MCP configuration")
		outputs, err := target.RenderMCP()
		if err != nil {
			return result, err
		}
		if _, err := target.WriteMCP(outputs, false); err != nil {
			return result, err
		}
	} else if !os.IsNotExist(err) {
		return result, err
	}
	for _, name := range result.Added {
		target.reportProgress("running init in " + name)
		target.runRepoInit(filepath.Join(target.Collection, name))
	}
	target.reportProgress("resolving the agent toolchain")
	_, _ = target.AgentToolchainPath(true)
	target.reportProgress("running the add-repo.post hook")
	if err := target.RunHook("add-repo.post", values); err != nil {
		return result, err
	}
	return result, refusalError(refused)
}

// addRepoBases resolves the requested base of each repository to add.
func (c *Context) addRepoBases(opt AddRepoOptions, toAdd []string) (map[string]string, error) {
	bases := map[string]string{}
	if opt.Base != "" {
		for _, name := range toAdd {
			bases[name] = opt.Base
		}
	}
	for selector, ref := range opt.RepoBases {
		repo, err := baseRepository(c.Registry, selector)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(toAdd, repo.Name) {
			return nil, fmt.Errorf("base repository %q is not being added", selector)
		}
		bases[repo.Name] = ref
	}
	return bases, nil
}

// applyAddRepoBases records each base in the receiving collection, and
// returns how to put back what was there before, for a rolled-back add.
func (c *Context) applyAddRepoBases(bases map[string]string, reason string) (func() error, error) {
	type previous struct{ ref, reason string }
	before := map[string]previous{}
	restore := func() error {
		var errs []error
		for name, old := range before {
			if _, err := c.SetRepositoryBase(name, old.ref, old.reason); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
	names := slices.Sorted(maps.Keys(bases))
	for _, name := range names {
		current, err := c.RepositoryBase(name)
		if err != nil {
			return nil, errors.Join(err, restore())
		}
		old := previous{}
		if current.Source == "collection" {
			old = previous{current.EffectiveRef, current.Reason}
		}
		if _, err := c.SetRepositoryBase(name, bases[name], reason); err != nil {
			return nil, errors.Join(err, restore())
		}
		before[name] = old
	}
	return restore, nil
}

// removeAddedWorktrees only rolls back checkouts made by the current call,
// before any repository init hook has run. Git refuses removal if a worktree
// has acquired uncommitted files, so a failed rollback never silently drops
// data and its path is reported to the caller.
func (c *Context) removeAddedWorktrees(names []string) error {
	for i := len(names) - 1; i >= 0; i-- {
		bare, err := c.bareFor(names[i])
		if err != nil {
			return err
		}
		path := filepath.Join(c.Collection, names[i])
		if _, err := gitOutput("--git-dir="+bare, "worktree", "remove", path); err != nil {
			return fmt.Errorf("remove %s: %w", path, err)
		}
	}
	return nil
}
