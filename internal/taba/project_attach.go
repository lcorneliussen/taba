package taba

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/gitref"
)

// localProjectFiles are the files a local project root holds that attaching
// a project repository replaces. Anything else under .taba/config is the
// user's configuration, which would stop applying, so attaching refuses it.
var localProjectFiles = []string{"repos.yml", ".taba-version"}

// attachAdoption names the repository and collection an adoption is about
// to create, for an attach planned together with it.
type attachAdoption struct{ repo, collection string }

// localProjectMembers lists the member collections of the local project at
// root, and those an interrupted attach already gave the project repository's
// checkout.
func localProjectMembers(root, owner string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var members []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if descriptorPresent(dir, CollectionDescriptorFile) {
			location, err := DiscoverLocation(dir)
			if err == nil && location.Project != nil && sameCanonicalPath(location.Project.Root, root) {
				members = append(members, dir)
			}
			continue
		}
		if registeredWorktree(owner, filepath.Join(dir, "harness")) {
			members = append(members, dir)
		}
	}
	return members, nil
}

// localProjectRepos reads the local project registry and refuses
// configuration that attaching would leave behind.
func localProjectRepos(root string) ([]Repo, error) {
	config := filepath.Join(root, ".taba", "config")
	entries, err := os.ReadDir(config)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var extra []string
	var conflict error
	for _, e := range entries {
		switch name := e.Name(); {
		case slices.Contains(localProjectFiles, name):
		case name == registryMapFile:
			if !generatedRegistryMap(filepath.Join(config, name), root) {
				conflict = fmt.Errorf("%s is not the bare-owner map %s registry refresh writes here (a regular file naming only owners in .bare), so it may point repositories at other owners, which would stop applying once the project repository's registry takes over; check it, remove it, and retry", filepath.Join(".taba", "config", name), branding.Name())
			}
		default:
			extra = append(extra, filepath.Join(".taba", "config", name))
		}
	}
	if len(extra) > 0 {
		conflict = errors.Join(fmt.Errorf("this local project has its own configuration (%s), which would stop applying once the project repository's takes over; move it into the project repository first", strings.Join(extra, ", ")), conflict)
	}
	data, err := os.ReadFile(filepath.Join(config, "repos.yml"))
	if os.IsNotExist(err) {
		return nil, conflict
	}
	if err != nil {
		return nil, errors.Join(conflict, err)
	}
	registry, err := ParseRegistry(data)
	return registry.Repos, errors.Join(conflict, err)
}

// generatedRegistryMap reports whether path holds the bare-owner map as
// RefreshRegistry writes it for the project at root: a regular file under its
// header that maps each name only to that name's owner in root/.bare. Any
// other map may be meant as configuration, since its paths override owners.
func generatedRegistryMap(path, root string) bool {
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	body, ok := strings.CutPrefix(string(data), registryMapHeader)
	if !ok {
		return false
	}
	bare := filepath.Join(root, ".bare")
	for line := range strings.Lines(body) {
		name, owner, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		if !ok || !validRepoName.MatchString(name) || filepath.Base(owner) != name+".git" || !sameCanonicalPath(filepath.Dir(owner), bare) {
			return false
		}
	}
	return true
}

// attachSibling is a collection's existing checkout of the project
// repository under the repository's own name. Attaching makes it harness/,
// so the collection keeps one checkout with its branch, commit and ignored
// files; where harness/ already is one, it is removed instead.
type attachSibling struct {
	path, harness, branch, commit string
	remove                        bool
}

func (s attachSibling) step() InitStep {
	at := "on branch " + s.branch
	if s.branch == "" {
		at = "detached at " + shortCommit(s.commit)
	}
	if s.remove {
		kept := "its commit stays in the owner and on the remote"
		if s.branch != "" {
			kept = "branch " + s.branch + " stays in the owner and on the remote"
		}
		return InitStep{Action: "remove", Path: s.path, Detail: "a second checkout of the project repository beside " + s.harness + ", clean and " + at + " with nothing unpublished; " + kept}
	}
	return InitStep{Action: "move", Path: s.harness, Detail: "the project repository's checkout " + s.path + " becomes it, " + at + " with nothing unpublished, so the collection keeps one checkout"}
}

func shortCommit(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

// attachSiblings finds the project repository's checkouts named after it in
// the collections, and checks each before anything is written. One moves to
// harness/, or is removed where harness/ already is a checkout, only when
// nothing in it could be lost; the error names every other one, in every
// collection.
func attachSiblings(owner, name string, collections []string) ([]attachSibling, error) {
	var found []attachSibling
	var blocking []error
	for _, collection := range collections {
		path := filepath.Join(collection, name)
		harness := filepath.Join(collection, "harness")
		block := func(format string, args ...any) {
			blocking = append(blocking, fmt.Errorf("%s cannot become %s: %s", path, harness, fmt.Sprintf(format, args...)))
		}
		info, err := os.Lstat(path)
		if err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
			continue
		}
		if !info.IsDir() {
			block("it is a link to a checkout; remove the link or move it aside, then retry")
			continue
		}
		if !registeredWorktree(owner, path) {
			block("it is a checkout, but not a worktree of the project repository's owner %s; move it aside, then retry", owner)
			continue
		}
		record, err := worktreeRecord(path)
		if err != nil {
			block("%v", err)
			continue
		}
		for _, op := range adoptOperations {
			if _, err := os.Lstat(filepath.Join(record, op.path)); err == nil {
				block("%s is in progress in it; finish or abort it, then retry", op.what)
			}
		}
		for _, lock := range []string{"index.lock", "HEAD.lock", "locked"} {
			if _, err := os.Lstat(filepath.Join(record, lock)); err == nil {
				block("it is locked (%s); wait for the Git command to finish, or unlock it, then retry", filepath.Join(record, lock))
			}
		}
		// Not gitOutput: it trims the leading space of a status line.
		status, err := exec.Command("git", "-C", path, "status", "--porcelain=v1", "--untracked-files=all").Output()
		if err != nil {
			block("git status: %v", err)
			continue
		}
		var changed []string
		for line := range strings.Lines(string(status)) {
			line = strings.TrimSuffix(line, "\n")
			changed = append(changed, line[min(3, len(line)):])
		}
		if len(changed) > 0 {
			block("it has uncommitted changes (%s); commit and push them, or move them aside, then retry", someOf(changed))
		}
		commit, err := gitOutput("-C", path, "rev-parse", "--verify", "--quiet", "HEAD")
		if err != nil {
			block("it has no commit checked out")
			continue
		}
		branch, _ := gitOutput("-C", path, "symbolic-ref", "--quiet", "--short", "HEAD")
		unpublished, err := gitOutput("-C", path, "rev-list", "--count", "HEAD", "--not", "--remotes")
		switch {
		case err != nil:
			block("%v", err)
		case unpublished != "0" && branch != "":
			block("branch %s has %s commits that no remote has; push them, then retry", branch, unpublished)
		case unpublished != "0":
			block("it is detached at %s, with %s commits that no remote has; put them on a branch and push it, then retry", shortCommit(commit), unpublished)
		}
		s := attachSibling{path: path, harness: harness, branch: branch, commit: commit, remove: registeredWorktree(owner, harness)}
		if s.remove {
			if ignored, err := gitOutput("-C", path, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory"); err != nil {
				block("%v", err)
			} else if ignored != "" {
				blocking = append(blocking, fmt.Errorf("%s is a second checkout of the project repository beside %s, and removing it would delete its ignored files (%s); move them aside, then retry", path, harness, someOf(strings.Split(ignored, "\n"))))
			}
		}
		found = append(found, s)
	}
	if len(blocking) > 0 {
		return nil, errors.Join(blocking...)
	}
	return found, nil
}

// someOf lists the first few paths and counts the rest.
func someOf(paths []string) string {
	const shown = 5
	if len(paths) <= shown {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:shown], ", "), len(paths)-shown)
}

func checkAttachRepository(repo Repo, remote, owner string) error {
	if !sameRemote(repo.Remote, remote) {
		return fmt.Errorf("the local registry lists %s with remote %s, not %s; check .taba/config/repos.yml and the requested remote before attaching", repo.Name, repo.Remote, remote)
	}
	if repo.Owner != "" && !sameCanonicalPath(repo.Owner, owner) {
		return fmt.Errorf("the local registry lists %s with owner %s, not %s; resolve the owner in .taba/config/repos.yml before attaching", repo.Name, repo.Owner, owner)
	}
	return nil
}

// planAttach plans attaching an existing project repository to a local
// project: its owner joins .bare, every collection gets its checkout, and
// the project repository's registry takes over from the local one. An
// attach after the project exists reads its repositories and collections;
// one planned together with an adoption is given them through adopted, since
// they do not exist yet.
func planAttach(plan *InitPlan, remote string, adopted *attachAdoption) error {
	name, err := remoteName(remote)
	if err != nil {
		return err
	}
	root := plan.Directory
	owner := filepath.Join(root, ".bare", name+".git")
	// During an adoption the root and its collection still hold the
	// checkout's own files, which move away first: there is nothing of the
	// project's to check at their places yet.
	adopting := adopted != nil
	var repos, collections []string
	var conflicts error
	if adopting {
		repos, collections = []string{adopted.repo}, []string{adopted.collection}
		if adopted.repo == name {
			return fmt.Errorf("the project repository would be named %s, like the repository being adopted; attach a project repository with another name", name)
		}
	} else {
		listed, err := localProjectRepos(root)
		conflicts = errors.Join(conflicts, err)
		for _, repo := range listed {
			repos = append(repos, repo.Name)
			if repo.Name == name {
				conflicts = errors.Join(conflicts, checkAttachRepository(repo, remote, owner))
			}
		}
		if collections, err = localProjectMembers(root, owner); err != nil {
			return err
		}
	}
	if !adopting {
		if _, state, err := readRootSelection(root); err != nil {
			conflicts = errors.Join(conflicts, err)
		} else if state == RootSelectionConflict {
			conflicts = errors.Join(conflicts, fmt.Errorf("%s at the project root is not generated by %s; move it aside to attach a project repository", RootSelectionFile, branding.Name()))
		}
		if overrides := rootSelectionOverrides(root); len(overrides) != 0 {
			conflicts = errors.Join(conflicts, fmt.Errorf("the project root pins %s in %s, which overrides %s; remove the CLI pin there before attaching", branding.Name(), strings.Join(overrides, ", "), RootSelectionFile))
		}
		for _, collection := range collections {
			harness := filepath.Join(collection, "harness")
			if _, err := os.Lstat(harness); err == nil && !registeredWorktree(owner, harness) {
				conflicts = errors.Join(conflicts, fmt.Errorf("%s exists and is not a checkout of the project repository; move it aside to attach one", harness))
			}
		}
	}
	var siblings []attachSibling
	if !adopting {
		var err error
		siblings, err = attachSiblings(owner, name, collections)
		conflicts = errors.Join(conflicts, err)
	}
	if conflicts != nil {
		return conflicts
	}
	plan.Remote = remote
	_, ownerErr := os.Lstat(owner)
	listed := "no repositories yet"
	if len(repos) > 0 {
		listed = strings.Join(repos, ", ")
	}
	plan.Steps = append(plan.Steps,
		InitStep{Action: "clone", Path: owner, Detail: "bare clone of the project repository " + remote + ", fetching every branch to origin/*", Done: ownerErr == nil},
		InitStep{Action: "check", Path: owner, Detail: "it is a project repository, and its registry lists " + listed + " with the same remote, so the existing owners and checkouts are reused; otherwise the local project stays as it is, and a clone this run made is removed (an existing owner keeps what it fetched)"},
	)
	for _, collection := range collections {
		harness := filepath.Join(collection, "harness")
		i := slices.IndexFunc(siblings, func(s attachSibling) bool { return s.harness == harness })
		if i >= 0 && !siblings[i].remove {
			plan.Steps = append(plan.Steps, siblings[i].step())
			continue
		}
		plan.Steps = append(plan.Steps, InitStep{Action: "checkout", Path: harness, Detail: "the project repository, detached at the default ref its registry declares", Done: !adopting && registeredWorktree(owner, harness)})
		if i >= 0 {
			plan.Steps = append(plan.Steps, siblings[i].step())
		}
	}
	plan.Steps = append(plan.Steps, InitStep{Action: "write", Path: filepath.Join(root, RootSelectionFile), Detail: branding.Text("selects the {{command}} release the project repository pins at the project root")})
	for _, collection := range collections {
		plan.Steps = append(plan.Steps, InitStep{Action: "remove", Path: filepath.Join(collection, CollectionDescriptorFile), Detail: "its project repository checkout now makes it a collection of the project"})
	}
	removed := "the local registry, pin and descriptor; the project repository's registry and pin take over"
	mapped := !adopting && fileExists(filepath.Join(root, ".taba", "config", registryMapFile))
	if mapped {
		removed = "the local registry, pin, descriptor and generated bare-owner map; the project repository's registry and pin take over"
	}
	plan.Steps = append(plan.Steps, InitStep{Action: "remove", Path: filepath.Join(root, ".taba"), Detail: removed})
	for _, collection := range collections {
		plan.Steps = append(plan.Steps, InitStep{Action: "run", Path: collection, Detail: "collection setup with the project repository's configuration; checkouts, branches and uncommitted work stay"})
	}
	plan.Next = []string{
		branding.Text("{{command}} project show — the project and the repositories its project repository lists"),
		branding.Text("{{command}} new <name> [repo ...] — from the project root, start another collection"),
	}
	if mapped {
		plan.Next = append(plan.Next, branding.Text("{{command}} registry refresh — in a collection, writes the bare-owner map again for commands that read it"))
	}
	return nil
}

// applyAttach attaches the project repository at remote. Until its registry
// is verified to list every repository of the local project with the same
// remote, the local project is left as it is: only the bare owner is
// cloned, or an existing one gets the origin fetch refspec and a fetch, and
// a clone this run made is removed again on refusal. Then, in order: the project repository is
// checked out in each collection, the root selection is written, the
// collections' descriptors are removed, then the project's local registry,
// pin and descriptor, and last every collection is set up and mise installs
// the pinned release. Until the project descriptor goes, a rerun of
// init --remote finds the same local project and repeats what is missing.
// After it, the root is a project of the project repository, and a rerun
// there completes the setup of its first collection (--collection names
// another).
func applyAttach(root, remote string, collections []string) error {
	name, err := remoteName(remote)
	if err != nil {
		return err
	}
	owner := filepath.Join(root, ".bare", name+".git")
	local, err := localProjectRepos(root)
	if err != nil {
		return err
	}
	for _, repo := range local {
		if repo.Name == name {
			if err := checkAttachRepository(repo, remote, owner); err != nil {
				return err
			}
		}
	}
	adopting := collections != nil
	if !adopting {
		if collections, err = localProjectMembers(root, owner); err != nil {
			return err
		}
		if _, err := attachSiblings(owner, name, collections); err != nil {
			return err
		}
	}
	created := false
	if _, err := os.Lstat(owner); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(owner), 0o755); err != nil {
			return err
		}
		if _, err := gitOutput("clone", "--bare", "--quiet", remote, owner); err != nil {
			return err
		}
		created = true
	} else if err != nil {
		return err
	}
	refuse := func(err error) error {
		if created {
			_ = os.RemoveAll(owner)
		}
		return fmt.Errorf("the project repository was not attached: %w; the project stays local", err)
	}
	if origin, _ := gitOutput("--git-dir="+owner, "config", "--get", "remote.origin.url"); !sameRemote(origin, remote) {
		return refuse(fmt.Errorf("%s already exists and clones %s, not %s", owner, origin, remote))
	}
	if _, err := gitOutput("--git-dir="+owner, "config", "remote.origin.fetch", gitref.RemoteBranch("origin", "*").FetchSpec()); err != nil {
		return refuse(err)
	}
	if _, err := gitOutput("--git-dir="+owner, "fetch", "--prune", "--quiet", "origin"); err != nil {
		return refuse(err)
	}
	source, err := resolveRootSource(root, name)
	if err != nil {
		return refuse(fmt.Errorf("%s is not a project repository: %w", remote, err))
	}
	listed, err := snapshotRepositories(&ProjectContext{Source: ProjectSource{Owner: owner, Ref: source.Commit}})
	if err != nil {
		return refuse(err)
	}
	for _, repo := range local {
		i := slices.IndexFunc(listed, func(r Repo) bool { return r.Answers(repo.Name) })
		if i < 0 {
			return refuse(fmt.Errorf("its registry does not list %s; add it there (remote %s) and rerun, or stay local", repo.Name, repo.Remote))
		}
		if !sameRemote(listed[i].Remote, repo.Remote) {
			return refuse(fmt.Errorf("its registry lists %s with remote %s, but this project's %s comes from %s", repo.Name, listed[i].Remote, repo.Name, repo.Remote))
		}
	}
	// The fetch may have pruned what published a checkout's commits: check
	// the checkouts named after the project repository again before any moves.
	var siblings []attachSibling
	if !adopting {
		if siblings, err = attachSiblings(owner, name, collections); err != nil {
			return refuse(err)
		}
	}
	for _, s := range siblings {
		if s.remove {
			if _, err := gitOutput("--git-dir="+owner, "worktree", "remove", s.path); err != nil {
				return err
			}
		}
	}
	for _, collection := range collections {
		harness := filepath.Join(collection, "harness")
		if registeredWorktree(owner, harness) {
			continue
		}
		if _, err := os.Lstat(harness); err == nil {
			return fmt.Errorf("%s exists and is not a checkout of the project repository; move it aside and rerun", harness)
		}
		if i := slices.IndexFunc(siblings, func(s attachSibling) bool { return s.harness == harness }); i >= 0 {
			if _, err := gitOutput("--git-dir="+owner, "worktree", "move", siblings[i].path, harness); err != nil {
				return err
			}
		} else if _, err := gitOutput("--git-dir="+owner, "worktree", "add", "--quiet", "--detach", harness, source.Commit); err != nil {
			return err
		}
		trustWorktreeMise(harness)
	}
	if _, err := SyncRootSelection(RootSyncOptions{Root: root, Harness: name, Create: true}); err != nil {
		return err
	}
	for _, collection := range collections {
		if err := removeIfPresent(filepath.Join(collection, CollectionDescriptorFile)); err != nil {
			return err
		}
		_ = os.Remove(filepath.Join(collection, filepath.Dir(CollectionDescriptorFile)))
	}
	for _, file := range append(slices.Clone(localProjectFiles), registryMapFile) {
		if err := removeIfPresent(filepath.Join(root, ".taba", "config", file)); err != nil {
			return err
		}
	}
	_ = os.Remove(filepath.Join(root, ".taba", "config"))
	if err := removeIfPresent(filepath.Join(root, ProjectDescriptorFile)); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(root, ".taba"))
	refused, err := SplitSecretRefusal(setupAttached(collections))
	if err != nil {
		// The root is now a project of the project repository, whose rerun
		// completes one named collection (main unless --collection says).
		retry := make([]string, 0, len(collections))
		for _, collection := range collections {
			retry = append(retry, branding.Text("{{command}} init --remote "+remote+" --collection "+filepath.Base(collection)))
		}
		return errors.Join(attachSetupError{fmt.Errorf("the project repository is attached, but setting its collections up failed: %w. Complete it from %s with: %s", err, root, strings.Join(retry, "; "))}, refusalError(refused))
	}
	return refusalError(refused)
}

// attachSetupError is a failure after the project repository took over:
// its message already says how to complete the attach, so a caller adds no
// retry hint of its own.
type attachSetupError struct{ error }

func (e attachSetupError) Unwrap() error { return e.error }

// setupAttached sets every collection up with the attached project
// repository's configuration, before mise installs the pinned release, so a
// failed install leaves no collection half configured.
func setupAttached(collections []string) error {
	var opened []*Context
	var refused *SecretRefusalError
	for _, collection := range collections {
		c, err := OpenCollection(collection)
		if err != nil {
			return fmt.Errorf("%s did not open as a collection of the project: %w", collection, err)
		}
		opened = append(opened, c)
		paths := []string{filepath.Join(collection, "harness")}
		for _, repo := range c.Registry.Repos {
			if dir := c.WorktreeDir(repo.Name); dir != paths[0] {
				if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
					paths = append(paths, dir)
				}
			}
		}
		if err := deferSecretRefusal(c.prepareCollection(paths), &refused); err != nil {
			return JoinSecretRefusal(err, refused)
		}
	}
	var failed []error
	if refused != nil {
		failed = append(failed, refused)
	}
	for _, c := range opened {
		if err := c.InstallMise(); err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", filepath.Base(c.Collection), err))
		}
	}
	return errors.Join(failed...)
}

func removeIfPresent(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// sameRemote compares two spellings of a remote by host and path.
func sameRemote(a, b string) bool {
	if a == b {
		return true
	}
	x, errA := remoteKey(a)
	y, errB := remoteKey(b)
	return errA == nil && errB == nil && slices.Equal(x, y)
}
