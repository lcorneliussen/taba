package taba

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/gitref"
)

// adoptStaging is the folder an adoption works in at the checkout's top
// level. Its journal records what the adoption moves and the Git state it
// must preserve; it stays until that state is verified, so a rerun after an
// interruption completes the same adoption instead of starting another.
const adoptStaging = ".taba-adopting"

const adoptJournalFile = "journal.json"

// adoptCheckpoint runs after each step of an adoption up to its
// verification. Tests stop an
// adoption there to check that a rerun completes it.
var adoptCheckpoint = func(step string) error { return nil }

// AdoptPlan is what adopting a checkout in place moves, keeps and records.
type AdoptPlan struct {
	Repo   string `json:"repo"`
	Remote string `json:"remote"`
	// DefaultRef is the development base the project registry records.
	DefaultRef string `json:"default_ref"`
	// Branch is the checked-out branch, which stays checked out; empty for a
	// detached HEAD, which stays detached.
	Branch string `json:"branch,omitempty"`
	Head   string `json:"head"`
	// Changes counts uncommitted paths: staged, unstaged and untracked.
	Changes  int    `json:"changes"`
	Owner    string `json:"owner"`
	Worktree string `json:"worktree"`
	// Config lists ignored files that look like local configuration or
	// secrets. Only Selected ones move to scoped configuration; contents are
	// never read.
	Config []AdoptFile `json:"config"`
	// Ignored lists the other ignored paths; they stay in the worktree.
	Ignored []AdoptFile `json:"ignored"`
	// IgnoredMore counts ignored paths left out of Ignored for length.
	IgnoredMore int `json:"ignored_more,omitempty"`
	// Attach is the project repository attached once adoption is done.
	Attach string `json:"attach,omitempty"`
}

// AdoptFile is an ignored path of the checkout.
type AdoptFile struct {
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	Mode     string `json:"mode,omitempty"`
	Selected bool   `json:"selected,omitempty"`
}

// adoptJournal is the staging record of one adoption.
type adoptJournal struct {
	Version    int      `json:"version"`
	Repo       string   `json:"repo"`
	Remote     string   `json:"remote"`
	DefaultRef string   `json:"default_ref"`
	Collection string   `json:"collection"`
	Entries    []string `json:"entries"`
	Config     []string `json:"config"`
	Head       string   `json:"head"`
	Status     string   `json:"status"`
	Refs       string   `json:"refs"`
	Stash      string   `json:"stash"`
	Attach     string   `json:"attach,omitempty"`
	// Verified is set once the adopted worktree showed the recorded state.
	Verified bool `json:"verified,omitempty"`
	// Staged is set once every entry is in the staging folder. Until then a
	// rerun stages what is left; after it, nothing at the top level is the
	// checkout's any more, even a path it tracked such as main/app.
	Staged bool `json:"staged,omitempty"`
}

func readAdoptJournal(root string) (*adoptJournal, error) {
	data, err := os.ReadFile(filepath.Join(root, adoptStaging, adoptJournalFile))
	if err != nil {
		return nil, err
	}
	var j adoptJournal
	if err := json.Unmarshal(data, &j); err != nil || j.Version != 1 || !validRepoName.MatchString(j.Repo) || !collectionNamePattern.MatchString(j.Collection) {
		return nil, fmt.Errorf("%s holds no adoption journal this version can read; move it aside to start over", filepath.Join(root, adoptStaging))
	}
	for _, entry := range j.Entries {
		if entry == "" || entry == "." || entry == ".." || strings.ContainsAny(entry, `/\`) {
			return nil, fmt.Errorf("adoption journal names an invalid entry %q", entry)
		}
	}
	for _, rel := range j.Config {
		if _, err := validSecretPath(rel); err != nil {
			return nil, fmt.Errorf("adoption journal names an invalid configuration path %q", rel)
		}
	}
	return &j, nil
}

func writeAdoptJournal(root string, j *adoptJournal) error {
	data, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(root, adoptStaging, adoptJournalFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// adoptOrigin is the origin remote of a checkout and the owner name derived
// from it.
func adoptOrigin(root string) (remote, name string, err error) {
	remote, err = gitOutput("-C", root, "config", "--get", "remote.origin.url")
	if err != nil || remote == "" {
		return "", "", errors.New("it has no origin remote; the project registry records each repository by where it comes from, so add one first (git remote add origin <url>)")
	}
	name, err = remoteName(remote)
	if err != nil {
		return remote, "", err
	}
	if name == "harness" {
		return remote, "", errors.New("its origin is named harness, a name reserved for project repositories")
	}
	return remote, name, nil
}

var adoptOperations = []struct{ path, what string }{
	{"MERGE_HEAD", "a merge"},
	{"CHERRY_PICK_HEAD", "a cherry-pick"},
	{"REVERT_HEAD", "a revert"},
	{"BISECT_LOG", "a bisect"},
	{"rebase-merge", "a rebase"},
	{"rebase-apply", "a rebase or am"},
	{"sequencer", "a cherry-pick or revert sequence"},
}

var adoptLocks = []string{"index.lock", "HEAD.lock", "config.lock", "packed-refs.lock", "shallow.lock"}

// adoptBlockers lists why a checkout cannot be adopted in place, checked
// before anything is moved: each layout below is one adoption cannot carry
// over safely. Each refusal gives its reason, and what to do instead where
// there is something to do.
func adoptBlockers(root string) []string {
	var blocking []string
	block := func(format string, args ...any) { blocking = append(blocking, fmt.Sprintf(format, args...)) }
	gitDir := filepath.Join(root, ".git")
	info, err := os.Lstat(gitDir)
	switch {
	case err != nil:
		return []string{"it has no .git folder at its top level"}
	case !info.IsDir():
		return []string{".git is a file: this checkout is a linked worktree, a submodule or uses a separate Git directory, and is already tied to another owner; adopt the checkout that owns it instead"}
	}
	if _, err := os.Lstat(filepath.Join(root, adoptStaging)); err == nil {
		block("%s exists without an adoption journal this version can read; move it aside first", adoptStaging)
	}
	if info, err := os.Lstat(filepath.Join(root, ".bare")); err == nil && info.IsDir() {
		block("it has a .bare folder of shared owners, so it may already be part of a project; adopt a checkout outside it")
	}
	if shared := sharedOwnersRoot(filepath.Dir(root)); shared != "" {
		block("it is inside %s, which holds shared owners (.bare): it may already belong to a project; adopt a checkout outside it", shared)
	}
	if top, err := gitOutput("-C", filepath.Dir(root), "rev-parse", "--path-format=absolute", "--show-toplevel"); err == nil && top != "" {
		block("it is nested inside the Git checkout %s; moving it would change that checkout too", top)
	}
	if bare, _ := gitOutput("-C", root, "config", "--bool", "core.bare"); bare == "true" {
		block("its .git is configured as a bare repository (core.bare)")
	}
	if wt, err := gitOutput("-C", root, "config", "--get", "core.worktree"); err == nil && wt != "" {
		block("its .git sets core.worktree, a layout adoption does not support")
	}
	if entries, err := os.ReadDir(filepath.Join(gitDir, "worktrees")); err == nil && len(entries) > 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		block("it has linked worktrees (%s) that would point at a moved owner; remove them with git worktree remove, or git worktree prune if they are gone, first", strings.Join(names, ", "))
	}
	for _, op := range adoptOperations {
		if _, err := os.Lstat(filepath.Join(gitDir, op.path)); err == nil {
			block("%s is in progress (.git/%s); finish or abort it first", op.what, op.path)
		}
	}
	for _, lock := range adoptLocks {
		if _, err := os.Lstat(filepath.Join(gitDir, lock)); err == nil {
			block("a Git process holds .git/%s; wait for it to finish, or remove the lock if no Git command is running", lock)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, ".gitmodules")); err == nil {
		block("it has submodules (.gitmodules), which adoption does not support yet")
	} else if _, err := os.Lstat(filepath.Join(gitDir, "modules")); err == nil {
		block("it has submodule repositories (.git/modules), which adoption does not support yet")
	}
	if _, err := os.Lstat(filepath.Join(gitDir, "lfs")); err == nil {
		block("it uses Git LFS (.git/lfs), which adoption does not support yet")
	} else if lfs, err := gitOutput("-C", root, "ls-files", ":(attr:filter=lfs)"); err == nil && lfs != "" {
		block("it tracks Git LFS files, which adoption does not support yet")
	}
	for key, what := range map[string]string{"core.sparseCheckout": "a sparse checkout", "extensions.worktreeConfig": "per-worktree configuration", "core.splitIndex": "a split index"} {
		if v, _ := gitOutput("-C", root, "config", "--bool", key); v == "true" {
			block("it uses %s (%s), which adoption does not support yet", what, key)
		}
	}
	if shared, _ := filepath.Glob(filepath.Join(gitDir, "sharedindex.*")); len(shared) > 0 {
		block("it uses a split index (.git/sharedindex.*), which adoption does not support yet")
	}
	if refs, err := gitOutput("-C", root, "for-each-ref", "--format=%(refname)", "refs/worktree", "refs/bisect", "refs/rewritten"); err == nil && refs != "" {
		block("it has per-worktree refs (%s), which adoption does not support yet", strings.ReplaceAll(refs, "\n", ", "))
	}
	if _, _, err := adoptOrigin(root); err != nil {
		block("%s", err.Error())
	}
	if staged, err := exec.Command("git", "-C", root, "ls-files", "-s", "-z").Output(); err == nil {
		for _, entry := range bytes.Split(staged, []byte{0}) {
			header, path, ok := strings.Cut(string(entry), "\t")
			if !ok {
				continue
			}
			switch strings.Fields(header)[0] {
			case "160000":
				block("it records a nested repository (gitlink) at %s, which adoption does not support yet", path)
			case "120000":
				if escapes := absoluteLinkInto(root, path); escapes != "" {
					block("%s", escapes)
				}
			}
		}
	}
	return blocking
}

// absoluteLinkInto reports a symlink whose absolute target lies inside root:
// once the working files move, it would point at their old place.
func absoluteLinkInto(root, rel string) string {
	target, err := os.Readlink(filepath.Join(root, rel))
	if err != nil || !filepath.IsAbs(target) || !withinPath(root, target) {
		return ""
	}
	return fmt.Sprintf("the symlink %s points into the checkout by absolute path and would dangle after the move; make it relative first", rel)
}

// adoptProcesses lists other processes working inside root below its top
// level, which a move would pull the files out from under. That includes
// the shell that started this command, when it works in a subfolder: it is
// asked to move to the top level, which itself stays where it is. It sees
// only processes whose working directory this user can read (/proc on
// Linux, lsof on macOS); elsewhere, or when lsof lists nothing, it reports
// nothing.
func adoptProcesses(root string) []string {
	self := os.Getpid()
	var found []string
	consider := func(pid int, cwd string) {
		if pid == self || cwd == "" || sameCanonicalPath(cwd, root) {
			return
		}
		if resolved, err := filepath.EvalSymlinks(cwd); err == nil {
			cwd = resolved
		}
		if withinPath(root, cwd) {
			rel, _ := filepath.Rel(root, cwd)
			found = append(found, fmt.Sprintf("process %d works in %s", pid, rel))
		}
	}
	switch runtime.GOOS {
	case "linux":
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return nil
		}
		for _, e := range entries {
			pid, err := strconv.Atoi(e.Name())
			if err != nil {
				continue
			}
			if cwd, err := os.Readlink(filepath.Join("/proc", e.Name(), "cwd")); err == nil {
				consider(pid, cwd)
			}
		}
	case "darwin":
		lsof, err := exec.LookPath("lsof")
		if err != nil {
			lsof = "/usr/sbin/lsof"
		}
		out, err := exec.Command(lsof, "-n", "-w", "-a", "-d", "cwd", "-F", "pn").Output()
		if err != nil && len(out) == 0 {
			return nil
		}
		pid := 0
		for _, line := range strings.Split(string(out), "\n") {
			switch {
			case strings.HasPrefix(line, "p"):
				pid, _ = strconv.Atoi(line[1:])
			case strings.HasPrefix(line, "n"):
				consider(pid, line[1:])
			}
		}
	}
	slices.Sort(found)
	return found
}

// configCandidatePattern matches names of ignored files that usually hold
// local configuration or secrets. A match is only offered: nothing moves
// unless it is selected.
var configCandidatePattern = regexp.MustCompile(`^(\.env|\.env\..+|\.envrc|\.dev\.vars|\.npmrc|\.pypirc|\.netrc|local\.properties|master\.key|credentials.*\.json|secrets?\..+|.+\.(pem|key|p12|pfx)|.+\.local\.(json|ya?ml|toml|env|properties))$`)

var configTemplatePattern = regexp.MustCompile(`\.(example|sample|template|dist)$`)

func configCandidate(rel string) bool {
	name := filepath.Base(rel)
	return configCandidatePattern.MatchString(name) && !configTemplatePattern.MatchString(name)
}

const adoptIgnoredListed = 50

// adoptIgnored lists a checkout's ignored paths without reading any file:
// configuration candidates and everything else, which stays in place. A
// directory that is ignored as a whole is one entry.
func adoptIgnored(root string) (config, other []AdoptFile, more int, err error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory").Output()
	if err != nil {
		return nil, nil, 0, fmt.Errorf("list ignored files: %w", err)
	}
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" {
			continue
		}
		file := AdoptFile{Path: strings.TrimSuffix(rel, "/")}
		info, err := os.Lstat(filepath.Join(root, file.Path))
		switch {
		case err != nil:
			continue
		case info.Mode()&os.ModeSymlink != 0:
			file.Kind = "symlink"
		case info.IsDir():
			file.Kind = "directory"
		case info.Mode().IsRegular():
			file.Kind = "file"
			file.Mode = fmt.Sprintf("%04o", info.Mode().Perm())
		default:
			file.Kind = "other"
		}
		if file.Kind == "file" && configCandidate(file.Path) {
			file.Kind = "config"
			config = append(config, file)
			continue
		}
		if len(other) == adoptIgnoredListed {
			more++
			continue
		}
		other = append(other, file)
	}
	return config, other, more, nil
}

// validAdoptConfig checks a selected path: an ignored, untracked regular
// file of the checkout whose parents are real folders.
func validAdoptConfig(root, rel string) (string, AdoptFile, error) {
	clean, err := validSecretPath(rel)
	if err != nil {
		return "", AdoptFile{}, fmt.Errorf("--config %s: %w", rel, err)
	}
	path := filepath.Join(root, filepath.FromSlash(clean))
	if strings.HasPrefix(clean, ".git/") || clean == ".git" {
		return "", AdoptFile{}, fmt.Errorf("--config %s: that is Git's own folder", rel)
	}
	if err := safeSecretParent(root, filepath.Dir(path)); err != nil {
		return "", AdoptFile{}, fmt.Errorf("--config %s: %w", rel, err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", AdoptFile{}, fmt.Errorf("--config %s: %w", rel, err)
	}
	if !info.Mode().IsRegular() {
		return "", AdoptFile{}, fmt.Errorf("--config %s: only regular files move to scoped configuration; a symlink or folder stays in the worktree", rel)
	}
	if _, err := gitOutput("-C", root, "ls-files", "--error-unmatch", "--", clean); err == nil {
		return "", AdoptFile{}, fmt.Errorf("--config %s: Git tracks it; only ignored files move", rel)
	}
	ignored, err := gitIgnored(root, clean)
	if err != nil {
		return "", AdoptFile{}, err
	}
	if !ignored {
		return "", AdoptFile{}, fmt.Errorf("--config %s: it is not ignored; a link to scoped configuration must be ignored so it is never committed", rel)
	}
	return clean, AdoptFile{Path: clean, Kind: "config", Mode: fmt.Sprintf("%04o", info.Mode().Perm()), Selected: true}, nil
}

// adoptDefaultRef is the development base of an adopted repository: --ref,
// else what origin/HEAD names, else origin/main or origin/master.
func adoptDefaultRef(root, ref string) (string, error) {
	if ref != "" {
		base, err := normalizeRepoBase(ref)
		if err != nil {
			return "", fmt.Errorf("--ref: %w", err)
		}
		return base, nil
	}
	if head, err := gitOutput("-C", root, "symbolic-ref", "--quiet", gitref.RemoteBranch("origin", "HEAD").String()); err == nil {
		if branch, ok := strings.CutPrefix(head, gitref.RemotePrefix("origin")); ok && branch != "" {
			return gitref.RemoteBranch("origin", branch).Short(), nil
		}
	}
	for _, branch := range []string{"main", "master"} {
		if _, err := gitOutput("-C", root, "rev-parse", "--verify", "--quiet", gitref.RemoteBranch("origin", branch).String()); err == nil {
			return gitref.RemoteBranch("origin", branch).Short(), nil
		}
	}
	return "", errors.New("cannot tell the development branch from origin/HEAD, origin/main or origin/master; pass --ref origin/<branch>")
}

// adoptHead is HEAD as a symbolic ref, or the commit of a detached HEAD.
func adoptHead(dir string) (string, error) {
	if ref, err := gitOutput("-C", dir, "symbolic-ref", "--quiet", "HEAD"); err == nil {
		return ref, nil
	}
	return gitOutput("-C", dir, "rev-parse", "--verify", "HEAD")
}

func adoptFingerprint(dir string, localRefs bool) (status, refs, stash string, err error) {
	sum := func(args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
		}
		if localRefs && args[0] == "for-each-ref" {
			var kept []string
			for _, line := range strings.SplitAfter(string(out), "\n") {
				_, name, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
				if ref, err := gitref.Parse(name); err != nil || !ref.IsRemoteBranch() {
					kept = append(kept, line)
				}
			}
			out = []byte(strings.Join(kept, ""))
		}
		h := sha256.Sum256(out)
		return hex.EncodeToString(h[:]), nil
	}
	if status, err = sum("status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=none"); err != nil {
		return
	}
	if refs, err = sum("for-each-ref", "--format=%(objectname) %(refname)"); err != nil {
		return
	}
	stash, err = sum("stash", "list", "--format=%H")
	return
}

// resumableAdopt recognizes the staging folder an interrupted adoption left.
func resumableAdopt(plan *InitPlan) bool {
	j, err := readAdoptJournal(plan.Directory)
	if err != nil {
		return false
	}
	plan.Location, plan.Place, plan.Resumed = LocationUninitialized, InitGitCheckout, true
	plan.Project, plan.Collection, plan.Blocking, plan.Next = nil, "", nil, nil
	plan.Reason = "completing an earlier adoption of " + j.Repo + " into collection " + j.Collection
	plan.Options = []InitOption{{Choice: InitAdopt, Flag: "--adopt", Label: "Complete the adoption of this checkout", Default: true}}
	return true
}

func planAdopt(plan *InitPlan, opt InitOptions) error {
	root := plan.Directory
	a := &AdoptPlan{Config: []AdoptFile{}, Ignored: []AdoptFile{}}
	plan.Adopt = a
	collection := opt.Collection
	if plan.Resumed {
		j, err := readAdoptJournal(root)
		if err != nil {
			return err
		}
		if opt.Collection != "" && opt.Collection != j.Collection {
			return fmt.Errorf("the earlier adoption moves into collection %s; rerun without --collection or with --collection %s", j.Collection, j.Collection)
		}
		collection, a.Repo, a.Remote, a.DefaultRef, a.Head = j.Collection, j.Repo, j.Remote, j.DefaultRef, j.Head
		if opt.Remote == "" {
			opt.Remote = j.Attach
		}
		for _, rel := range j.Config {
			a.Config = append(a.Config, AdoptFile{Path: rel, Kind: "config", Selected: true})
		}
	} else {
		if collection == "" {
			collection = DefaultInitCollection
		}
		if !collectionNamePattern.MatchString(collection) {
			return fmt.Errorf("invalid collection name %q", collection)
		}
		if busy := adoptProcesses(root); len(busy) > 0 {
			plan.Blocking = busy
			return fmt.Errorf("other processes work inside the checkout and would lose their place when its files move (%s); stop them or move them to %s, then rerun", strings.Join(busy, "; "), root)
		}
		var err error
		if a.Remote, a.Repo, err = adoptOrigin(root); err != nil {
			return err
		}
		if a.DefaultRef, err = adoptDefaultRef(root, opt.Ref); err != nil {
			return err
		}
		if a.Head, err = adoptHead(root); err != nil {
			return fmt.Errorf("read HEAD: %w", err)
		}
		changes, err := exec.Command("git", "-C", root, "status", "--porcelain=v1", "-z", "--untracked-files=all").Output()
		if err != nil {
			return fmt.Errorf("git status: %w", err)
		}
		// Each -z record is "XY path"; a rename or copy is followed by its
		// source path as a record of its own.
		records := bytes.Split(changes, []byte{0})
		for i := 0; i < len(records); i++ {
			if len(records[i]) < 4 {
				continue
			}
			a.Changes++
			if x, y := records[i][0], records[i][1]; x == 'R' || x == 'C' || y == 'R' || y == 'C' {
				i++
			}
		}
		candidates, other, more, err := adoptIgnored(root)
		if err != nil {
			return err
		}
		a.Ignored, a.IgnoredMore = other, more
		selected := map[string]AdoptFile{}
		for _, rel := range opt.Config {
			clean, file, err := validAdoptConfig(root, rel)
			if err != nil {
				return err
			}
			selected[clean] = file
		}
		for _, c := range candidates {
			if s, ok := selected[c.Path]; ok {
				c = s
				delete(selected, c.Path)
			}
			a.Config = append(a.Config, c)
		}
		for _, rel := range slices.Sorted(maps.Keys(selected)) {
			a.Config = append(a.Config, selected[rel])
		}
	}
	if head, err := gitref.Parse(a.Head); err == nil && head.IsLocalBranch() {
		a.Branch = head.Branch()
	}
	plan.Target = filepath.Join(root, collection)
	a.Owner = filepath.Join(root, ".bare", a.Repo+".git")
	a.Worktree = filepath.Join(plan.Target, a.Repo)
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	on := "its detached HEAD, which stays detached"
	if a.Branch != "" {
		on = "branch " + a.Branch + ", which stays checked out"
	}
	worktreeDetail := fmt.Sprintf("the working files become a worktree of that owner, still on %s; nothing is re-cloned or reset", on)
	if !plan.Resumed {
		worktreeDetail += fmt.Sprintf(", and the %d uncommitted paths (staged, unstaged and untracked) stay as they are", a.Changes)
	}
	plan.Steps = []InitStep{
		{Action: "move", Path: a.Owner, Detail: "the checkout's .git becomes the project's shared owner, renamed rather than cloned: history, refs, local branches, remotes, tags, stashes, hooks and Git configuration stay", Done: exists(a.Owner)},
		{Action: "move", Path: a.Worktree, Detail: worktreeDetail, Done: exists(filepath.Join(a.Worktree, ".git"))},
	}
	configRoot := filepath.Join(root, ".config", a.Repo)
	for _, c := range a.Config {
		if c.Selected {
			mode := ""
			if c.Mode != "" {
				mode = ", permissions " + c.Mode + " kept"
			}
			plan.Steps = append(plan.Steps, InitStep{Action: "move", Path: filepath.Join(configRoot, filepath.FromSlash(c.Path)),
				Detail: fmt.Sprintf("selected configuration from %s, linked back there%s; its contents are not read or shown", c.Path, mode), Done: exists(filepath.Join(configRoot, filepath.FromSlash(c.Path)))})
		}
	}
	for _, c := range a.Config {
		if !c.Selected {
			plan.Steps = append(plan.Steps, InitStep{Action: "keep", Path: filepath.Join(a.Worktree, filepath.FromSlash(c.Path)), Detail: "ignored, looks like configuration; stays in the worktree unless selected with --config " + c.Path})
		}
	}
	if n := len(a.Ignored) + a.IgnoredMore; n > 0 {
		names := make([]string, 0, 5)
		for _, f := range a.Ignored {
			if len(names) == 5 {
				names = append(names, "…")
				break
			}
			name := f.Path
			if f.Kind == "directory" {
				name += "/"
			}
			names = append(names, name)
		}
		plan.Steps = append(plan.Steps, InitStep{Action: "keep", Path: a.Worktree, Detail: fmt.Sprintf("%d other ignored paths (build output, dependencies, caches, symlinks and anything unknown) stay in the worktree: %s", n, strings.Join(names, ", "))})
	}
	registry := filepath.Join(root, ".taba", "config", "repos.yml")
	plan.Steps = append(plan.Steps, InitStep{Action: "write", Path: registry, Detail: fmt.Sprintf("the project registry, listing %s from its origin with development base %s", a.Repo, a.DefaultRef), Done: exists(registry)})
	if cliVersionPattern.MatchString(CLIVersion) {
		pin := filepath.Join(root, ".taba", "config", ".taba-version")
		plan.Steps = append(plan.Steps, InitStep{Action: "write", Path: pin, Detail: fmt.Sprintf("pins %s %s for the project's collections", branding.Name(), CLIVersion), Done: exists(pin)})
	}
	plan.Steps = append(plan.Steps,
		InitStep{Action: "write", Path: filepath.Join(root, ProjectDescriptorFile), Detail: "marks the folder as a local project root", Done: exists(filepath.Join(root, ProjectDescriptorFile))},
		InitStep{Action: "write", Path: filepath.Join(plan.Target, CollectionDescriptorFile), Detail: "makes " + collection + " the project's first collection", Done: exists(filepath.Join(plan.Target, CollectionDescriptorFile))},
		InitStep{Action: "check", Path: a.Worktree, Detail: "HEAD, git status, every ref and the stashes match what they were before; until they do, " + adoptStaging + " keeps the journal a rerun completes from"},
		InitStep{Action: "run", Path: plan.Target, Detail: "collection setup: environment, secrets links, skills, MCP configuration and the repository's init hook; a rerun repeats it"},
	)
	next := []string{
		"cd " + a.Worktree + " — the same checkout, branch and uncommitted work",
		branding.Text("{{command}} new <name> " + a.Repo + " — from the project root, another collection on the same owner"),
	}
	if opt.Remote == "" {
		next = append(next, branding.Text("{{command}} init --remote <url> — from the project root, attach an existing project repository later"))
	}
	next = append(next, branding.Text("{{command}} project show — this project and its repositories"))
	if opt.Remote != "" {
		a.Attach = opt.Remote
		if err := planAttach(plan, opt.Remote, &attachAdoption{repo: a.Repo, collection: plan.Target}); err != nil {
			return err
		}
	}
	plan.Next = next
	return nil
}

// applyAdopt carries out an adoption, or completes an interrupted one from
// its journal. Every step checks what is already in place, so a rerun moves
// nothing twice and never overwrites a destination.
func applyAdopt(plan InitPlan) error {
	root, a := plan.Directory, plan.Adopt
	staging := filepath.Join(root, adoptStaging)
	j, err := readAdoptJournal(root)
	if errors.Is(err, fs.ErrNotExist) {
		if j, err = startAdoption(plan); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	owner := filepath.Join(root, ".bare", j.Repo+".git")
	stagedOwner := filepath.Join(staging, "owner.git")
	stagedTree := filepath.Join(staging, "tree")
	collection := filepath.Join(root, j.Collection)
	worktree := filepath.Join(collection, j.Repo)
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	move := func(from, to string) error {
		if exists(to) {
			return fmt.Errorf("%s already exists; nothing was overwritten. Move it aside and rerun to complete the adoption", to)
		}
		return os.Rename(from, to)
	}

	// 1. Stage: the owner and every top-level entry move into the staging
	// folder, so nothing in the checkout can collide with the new layout.
	if exists(filepath.Join(root, ".git")) && !exists(stagedOwner) && !exists(owner) {
		if err := move(filepath.Join(root, ".git"), stagedOwner); err != nil {
			return err
		}
	}
	if !j.Staged {
		if err := os.MkdirAll(stagedTree, 0o755); err != nil {
			return err
		}
		for _, entry := range j.Entries {
			if from := filepath.Join(root, entry); exists(from) && !exists(filepath.Join(stagedTree, entry)) {
				if err := move(from, filepath.Join(stagedTree, entry)); err != nil {
					return err
				}
				if err := adoptCheckpoint("staging"); err != nil {
					return err
				}
			}
		}
		j.Staged = true
		if err := writeAdoptJournal(root, j); err != nil {
			return err
		}
	}
	if err := adoptCheckpoint("staged"); err != nil {
		return err
	}
	// 2. Place: the owner under .bare, the working files as the collection's
	// worktree.
	if exists(stagedOwner) {
		if err := os.MkdirAll(filepath.Join(root, ".bare"), 0o755); err != nil {
			return err
		}
		if err := move(stagedOwner, owner); err != nil {
			return err
		}
	}
	if err := adoptCheckpoint("owner"); err != nil {
		return err
	}
	if !exists(owner) {
		return fmt.Errorf("the adopted owner %s is missing; the journal in %s records what moved", owner, staging)
	}
	if exists(stagedTree) {
		if err := os.MkdirAll(collection, 0o755); err != nil {
			return err
		}
		if err := move(stagedTree, worktree); err != nil {
			return err
		}
	}
	if err := adoptCheckpoint("worktree"); err != nil {
		return err
	}
	// 3. Link: the owner becomes bare and records the worktree, whose .git
	// file points back at it.
	if err := linkAdoptedWorktree(owner, j.Repo, worktree); err != nil {
		return err
	}
	if err := adoptCheckpoint("linked"); err != nil {
		return err
	}
	// 4. Selected configuration moves to the project's scoped configuration
	// and is linked back.
	for _, rel := range j.Config {
		if err := moveAdoptConfig(root, j.Repo, worktree, rel); err != nil {
			return err
		}
	}
	if err := adoptCheckpoint("config"); err != nil {
		return err
	}
	// 5. Project metadata; the descriptor last but one, the collection's last.
	config := filepath.Join(root, ".taba", "config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		return err
	}
	registry := filepath.Join(config, "repos.yml")
	if !exists(registry) {
		tmp := registry + ".tmp"
		if err := os.WriteFile(tmp, []byte(localProjectRegistryHeader), 0o644); err != nil {
			return err
		}
		if err := appendRegistryEntry(tmp, Repo{Name: j.Repo, Remote: j.Remote, DefaultRef: j.DefaultRef}); err != nil {
			return err
		}
		if err := os.Rename(tmp, registry); err != nil {
			return err
		}
	}
	if pin := filepath.Join(config, ".taba-version"); cliVersionPattern.MatchString(CLIVersion) && !exists(pin) {
		if err := writeNewFile(pin, CLIVersion+"\n"); err != nil {
			return err
		}
	}
	if !exists(filepath.Join(root, ProjectDescriptorFile)) {
		if err := writeNewFile(filepath.Join(root, ProjectDescriptorFile), localProjectDescriptor); err != nil {
			return err
		}
	}
	if !exists(filepath.Join(collection, CollectionDescriptorFile)) {
		if err := writeCollectionDescriptor(collection, root); err != nil {
			return err
		}
	}
	if err := adoptCheckpoint("metadata"); err != nil {
		return err
	}
	// 6. Verify before anything runs in the worktree.
	if !j.Verified {
		if err := verifyAdoption(worktree, j, false); err != nil {
			return fmt.Errorf("%w; %s keeps the journal: inspect %s, then rerun to verify again", err, staging, worktree)
		}
		j.Verified = true
		if err := writeAdoptJournal(root, j); err != nil {
			return err
		}
	}
	if err := adoptCheckpoint("verified"); err != nil {
		return err
	}
	// 7. Collection setup, then the journal goes.
	c, err := OpenCollection(collection)
	if err != nil {
		return err
	}
	var refused *SecretRefusalError
	if err := deferSecretRefusal(c.prepareCollection([]string{worktree}), &refused); err != nil {
		return JoinSecretRefusal(err, refused)
	}
	if err := os.Remove(filepath.Join(staging, adoptJournalFile)); err != nil {
		return JoinSecretRefusal(err, refused)
	}
	if err := os.Remove(staging); err != nil {
		return JoinSecretRefusal(fmt.Errorf("%s is not empty after the adoption; check what is left in it: %w", staging, err), refused)
	}
	if a != nil && a.Attach != "" {
		if err := deferSecretRefusal(applyAttach(root, a.Attach, []string{collection}), &refused); err != nil {
			var setup attachSetupError
			if errors.As(err, &setup) {
				return errors.Join(fmt.Errorf("%s is adopted into %s, but %w", j.Repo, worktree, err), refusalError(refused))
			}
			return errors.Join(fmt.Errorf("%s is adopted into %s, but %w. %s", j.Repo, worktree, err, branding.Text("To retry, run {{command}} init --remote "+a.Attach+" at the project root")), refusalError(refused))
		}
	}
	return refusalError(refused)
}

// startAdoption records the checkout's state in a new journal, after
// checking again for blockers and other processes and that HEAD is where the
// plan found it. The status, refs and stashes it records are the baseline the
// moved worktree is verified against.
func startAdoption(plan InitPlan) (*adoptJournal, error) {
	root, a := plan.Directory, plan.Adopt
	if blocking := adoptBlockers(root); len(blocking) > 0 {
		return nil, fmt.Errorf("the checkout cannot be adopted: %s; nothing was changed", strings.Join(blocking, "; "))
	}
	if busy := adoptProcesses(root); len(busy) > 0 {
		return nil, fmt.Errorf("other processes work inside the checkout (%s); stop them and rerun; nothing was changed", strings.Join(busy, "; "))
	}
	head, err := adoptHead(root)
	if err != nil || head != a.Head {
		return nil, errors.New("HEAD moved since the plan was made; nothing was changed, rerun to plan again")
	}
	j := &adoptJournal{Version: 1, Repo: a.Repo, Remote: a.Remote, DefaultRef: a.DefaultRef, Collection: filepath.Base(plan.Target), Head: head, Attach: a.Attach, Config: []string{}}
	for _, c := range a.Config {
		if c.Selected {
			j.Config = append(j.Config, c.Path)
		}
	}
	if j.Status, j.Refs, j.Stash, err = adoptFingerprint(root, false); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Name() != ".git" {
			j.Entries = append(j.Entries, e.Name())
		}
	}
	if err := os.Mkdir(filepath.Join(root, adoptStaging), 0o700); err != nil {
		return nil, err
	}
	if err := writeAdoptJournal(root, j); err != nil {
		_ = os.RemoveAll(filepath.Join(root, adoptStaging))
		return nil, err
	}
	return j, nil
}

// linkAdoptedWorktree turns the moved .git into a bare owner with one linked
// worktree, named after the repository: HEAD is copied into its record, and
// the rest of the per-worktree state (index, HEAD's reflog and pseudo-refs)
// moves there.
func linkAdoptedWorktree(owner, id, worktree string) error {
	record := filepath.Join(owner, "worktrees", id)
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	if !exists(filepath.Join(record, "HEAD")) {
		if err := os.MkdirAll(filepath.Join(record, "logs"), 0o755); err != nil {
			return err
		}
		head, err := os.ReadFile(filepath.Join(owner, "HEAD"))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(record, "commondir"), []byte("../..\n"), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(record, "gitdir"), []byte(filepath.Join(worktree, ".git")+"\n"), 0o644); err != nil {
			return err
		}
		tmp := filepath.Join(record, "HEAD.tmp")
		if err := os.WriteFile(tmp, head, 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, filepath.Join(record, "HEAD")); err != nil {
			return err
		}
	}
	for _, name := range []string{"index", filepath.Join("logs", "HEAD"), "ORIG_HEAD", "FETCH_HEAD", "AUTO_MERGE", "COMMIT_EDITMSG"} {
		from, to := filepath.Join(owner, name), filepath.Join(record, name)
		if exists(from) && !exists(to) {
			if err := os.Rename(from, to); err != nil {
				return err
			}
		}
	}
	if _, err := gitOutput("--git-dir="+owner, "config", "core.bare", "true"); err != nil {
		return err
	}
	link := "gitdir: " + record + "\n"
	if data, err := os.ReadFile(filepath.Join(worktree, ".git")); err == nil && string(data) == link {
		return nil
	}
	tmp := filepath.Join(worktree, ".git.tmp")
	if err := os.WriteFile(tmp, []byte(link), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(worktree, ".git"))
}

// moveAdoptConfig moves one selected file to the project's scoped
// configuration and links it back, keeping its permissions and contents.
func moveAdoptConfig(root, repo, worktree, rel string) error {
	source := filepath.Join(root, ".config", repo, filepath.FromSlash(rel))
	dest := filepath.Join(worktree, filepath.FromSlash(rel))
	if err := safeSecretParent(worktree, filepath.Dir(dest)); err != nil {
		return err
	}
	info, err := os.Lstat(dest)
	_, sourceErr := os.Lstat(source)
	switch {
	case err == nil && info.Mode()&os.ModeSymlink != 0:
		if target, _ := os.Readlink(dest); target == source && sourceErr == nil {
			return nil
		}
		return fmt.Errorf("%s is a symlink, not the selected file; nothing was overwritten", dest)
	case err == nil && info.Mode().IsRegular():
		if sourceErr == nil {
			return fmt.Errorf("both %s and %s exist; nothing was overwritten. Keep one and rerun", dest, source)
		}
		if err := os.MkdirAll(filepath.Dir(source), 0o700); err != nil {
			return err
		}
		if err := os.Chmod(filepath.Join(root, ".config"), 0o700); err != nil {
			return err
		}
		if err := os.Rename(dest, source); err != nil {
			return err
		}
	case err == nil:
		return fmt.Errorf("%s is neither a file nor a symlink; nothing was moved", dest)
	case !os.IsNotExist(err):
		return err
	case sourceErr != nil:
		return fmt.Errorf("the selected configuration %s is missing from both %s and %s", rel, dest, source)
	}
	return os.Symlink(source, dest)
}

// verifyAdoption checks the worktree against the journal: its own top
// level, the same HEAD and the same status, refs and stashes.
func verifyAdoption(worktree string, j *adoptJournal, localRefs bool) error {
	top, err := gitOutput("-C", worktree, "rev-parse", "--path-format=absolute", "--show-toplevel")
	if err != nil || !sameCanonicalPath(top, worktree) {
		return fmt.Errorf("%s is not a working Git worktree after the move", worktree)
	}
	head, err := adoptHead(worktree)
	if err != nil || head != j.Head {
		return fmt.Errorf("HEAD is %q after the move, not %q", head, j.Head)
	}
	status, refs, stash, err := adoptFingerprint(worktree, localRefs)
	if err != nil {
		return err
	}
	var differ []string
	if status != j.Status {
		differ = append(differ, "git status")
	}
	if refs != j.Refs {
		differ = append(differ, "refs")
	}
	if stash != j.Stash {
		differ = append(differ, "stashes")
	}
	if len(differ) > 0 {
		return fmt.Errorf("%s differ from before the move", strings.Join(differ, ", "))
	}
	return nil
}
