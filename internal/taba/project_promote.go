package taba

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/envcompat"
	"taba.sh/taba/internal/gitref"
)

// promoteStaging is the folder a promotion works in at the new project root.
// Its journal records the layout, the owners and worktrees it re-points and
// the Git state each worktree must keep; it stays until that state is
// verified and the collection is set up, so a rerun after an interruption
// completes the same promotion instead of starting another.
const promoteStaging = ".taba-promoting"

const promoteJournalFile = "journal.json"

// promoteCheckpoint runs after each step of a promotion. Tests stop a
// promotion there to check that a rerun completes it.
var promoteCheckpoint = func(step string) error { return nil }

// PromoteLayout is where the project root goes.
type PromoteLayout string

const (
	// PromoteParent makes the collection's parent folder the project root;
	// the collection stays where it is as a member collection.
	PromoteParent PromoteLayout = "parent"
	// PromoteMoveDown makes the collection's own folder the project root and
	// moves the collection one level down into it.
	PromoteMoveDown PromoteLayout = "move-down"
)

// PromotePlan is what promoting an ad-hoc collection moves, clones and keeps.
type PromotePlan struct {
	Layout PromoteLayout `json:"layout"`
	// Root is the project root; Source the collection as it is now and
	// Collection where it is once promoted.
	Root       string `json:"root"`
	Source     string `json:"source"`
	Collection string `json:"collection"`
	Name       string `json:"name"`
	// Config is the collection's own configuration folder (registry,
	// settings, hooks), which becomes the project's.
	Config string        `json:"config"`
	Repos  []PromoteRepo `json:"repos"`
	// Siblings are other ad-hoc collections in the parent folder; they stay
	// standalone and keep their owners.
	Siblings []string `json:"siblings,omitempty"`
	// Kept are version-manager files at the root, left as they are.
	Kept        []string `json:"kept,omitempty"`
	KeptVersion string   `json:"kept_version,omitempty"`
	// Secrets is set when the collection has its own secrets root.
	Secrets bool `json:"secrets,omitempty"`
}

// PromoteRepo is one repository of the promoted collection.
type PromoteRepo struct {
	Name       string `json:"name"`
	Remote     string `json:"remote"`
	DefaultRef string `json:"default_ref"`
	// From is the owner the collection uses now: the per-user cache or a
	// checkout of the user's. Empty when there is none yet.
	From string `json:"from,omitempty"`
	// Owner is the project's owner, a mirror of From.
	Owner string `json:"owner"`
	// Worktree is the collection's checkout of the repository once promoted;
	// empty when the collection has none.
	Worktree string `json:"worktree,omitempty"`
	Record   string `json:"record,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Head     string `json:"head,omitempty"`
	Changes  int    `json:"changes,omitempty"`
	// Others counts the other worktrees From keeps: other ad-hoc
	// collections, or the checkout's own working tree.
	Others int `json:"others,omitempty"`
}

// promoteJournal is the staging record of one promotion.
type promoteJournal struct {
	Version int    `json:"version"`
	Layout  string `json:"layout"`
	Source  string `json:"source"`
	Name    string `json:"name"`
	Config  string `json:"config"`
	// OldSecrets is the collection's secrets root before the promotion.
	OldSecrets string               `json:"old_secrets"`
	Entries    []string             `json:"entries,omitempty"`
	Repos      []promoteJournalRepo `json:"repos"`
	// Linked is set once every worktree hangs off its project owner;
	// Staged once every entry of a collection that moves down is in the
	// staging folder; Verified once every worktree showed its recorded state.
	Linked   bool `json:"linked,omitempty"`
	Staged   bool `json:"staged,omitempty"`
	Verified bool `json:"verified,omitempty"`
}

type promoteJournalRepo struct {
	Name     string `json:"name"`
	Remote   string `json:"remote"`
	From     string `json:"from,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Record   string `json:"record,omitempty"`
	Head     string `json:"head,omitempty"`
	Status   string `json:"status,omitempty"`
	Refs     string `json:"refs,omitempty"`
	Stash    string `json:"stash,omitempty"`
	// Cloned is set once the project owner is complete: cloned, configured
	// and given the reflogs.
	Cloned bool `json:"cloned,omitempty"`
}

func (j *promoteJournal) collection(root string) string {
	return filepath.Join(root, j.Name)
}

func readPromoteJournal(root string) (*promoteJournal, error) {
	data, err := os.ReadFile(filepath.Join(root, promoteStaging, promoteJournalFile))
	if err != nil {
		return nil, err
	}
	var j promoteJournal
	invalid := fmt.Errorf("%s holds no promotion journal this version can read; move it aside to start over", filepath.Join(root, promoteStaging))
	if err := json.Unmarshal(data, &j); err != nil || j.Version != 1 || !collectionNamePattern.MatchString(j.Name) || !filepath.IsAbs(j.Source) {
		return nil, invalid
	}
	if j.Layout != string(PromoteParent) && j.Layout != string(PromoteMoveDown) {
		return nil, invalid
	}
	if j.Layout == string(PromoteParent) && !sameCanonicalPath(filepath.Dir(j.Source), root) || j.Layout == string(PromoteMoveDown) && !sameCanonicalPath(j.Source, root) {
		return nil, invalid
	}
	if j.Config != ".wtc/config" && j.Config != ".taba/config" { // taba:allow-wtc: existing ad-hoc collections keep their legacy config folder
		return nil, fmt.Errorf("promotion journal names an invalid configuration folder %q", j.Config)
	}
	for _, entry := range j.Entries {
		if entry == "" || entry == "." || entry == ".." || strings.ContainsAny(entry, `/\`) {
			return nil, fmt.Errorf("promotion journal names an invalid entry %q", entry)
		}
	}
	for _, r := range j.Repos {
		if !validRepoName.MatchString(r.Name) || r.Record != "" && (r.Worktree == "" || strings.ContainsAny(r.Record+r.Worktree, `/\`) || r.From == "") {
			return nil, fmt.Errorf("promotion journal names an invalid repository %q", r.Name)
		}
	}
	return &j, nil
}

func writePromoteJournal(root string, j *promoteJournal) error {
	data, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(root, promoteStaging, promoteJournalFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// promoteJournalRoot finds an interrupted promotion's root: dir or the
// nearest folder above it holding a promotion journal.
func promoteJournalRoot(dir string) string {
	for candidate := dir; ; candidate = filepath.Dir(candidate) {
		if _, err := os.Lstat(filepath.Join(candidate, promoteStaging, promoteJournalFile)); err == nil {
			return candidate
		}
		if filepath.Dir(candidate) == candidate {
			return ""
		}
	}
}

// resumablePromote recognizes the staging folder an interrupted promotion
// left at dir or above it.
func resumablePromote(plan *InitPlan) bool {
	root := promoteJournalRoot(plan.Directory)
	if root == "" {
		return false
	}
	j, err := readPromoteJournal(root)
	if err != nil {
		return false
	}
	plan.Location, plan.Place, plan.Resumed = LocationAdHoc, InitAdHocCollection, true
	plan.Project, plan.Blocking, plan.Next = nil, nil, nil
	plan.Collection = j.collection(root)
	plan.Reason = "completing an earlier promotion of " + j.Source + " into the project at " + root
	plan.Options = []InitOption{{Choice: InitPromote, Flag: "--promote", Label: "Complete the promotion of this ad-hoc collection", Default: true}}
	plan.promoteRoot = root
	return true
}

// promoteParentFits reports whether parent can become the project root in
// place: it holds only the collection, other ad-hoc collections, and
// version-manager files or Finder's .DS_Store.
func promoteParentFits(parent, collection string) (fits bool, siblings, kept, other []string, err error) {
	if location, err := DiscoverLocation(parent); err != nil || location.Kind != LocationUninitialized {
		return false, nil, nil, []string{parent + " (inside a project or collection)"}, nil
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return false, nil, nil, nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(parent, name)
		switch {
		case sameCanonicalPath(path, collection):
		case name == ".DS_Store":
		case slices.Contains(versionManagerFiles, name) && entry.Type().IsRegular():
			kept = append(kept, name)
		case entry.IsDir() && isStandaloneAdHoc(path):
			siblings = append(siblings, name)
		default:
			other = append(other, name)
		}
	}
	return len(other) == 0, siblings, kept, other, nil
}

func isStandaloneAdHoc(dir string) bool {
	location, err := DiscoverLocation(dir)
	return err == nil && location.Kind == LocationAdHoc && sameCanonicalPath(location.Collection, dir)
}

// worktreeRecord reads the record a linked worktree's .git file names.
func worktreeRecord(worktree string) (string, error) {
	gitFile := filepath.Join(worktree, ".git")
	info, err := os.Lstat(gitFile)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a linked worktree: its .git is not a file", worktree)
	}
	data, err := os.ReadFile(gitFile)
	if err != nil {
		return "", err
	}
	record, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok || record == "" {
		return "", fmt.Errorf("%s does not name its Git directory", gitFile)
	}
	if !filepath.IsAbs(record) {
		record = filepath.Join(worktree, record)
	}
	return filepath.Clean(record), nil
}

// promoteRepoBlockers lists why a repository's worktree, or its owner,
// cannot be carried over: each is a layout the mirror and re-pointing do not
// preserve.
func promoteRepoBlockers(name, from, record string) []string {
	var blocking []string
	block := func(format string, args ...any) {
		blocking = append(blocking, name+": "+fmt.Sprintf(format, args...))
	}
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	if exists(filepath.Join(from, "shallow")) {
		block("its owner %s is a shallow clone, which promotion does not support yet", from)
	}
	if exists(filepath.Join(from, "lfs")) {
		block("its owner %s uses Git LFS, which promotion does not support yet", from)
	}
	if exists(filepath.Join(from, "modules")) {
		block("its owner %s has submodule repositories, which promotion does not support yet", from)
	}
	for key, what := range map[string]string{"extensions.worktreeConfig": "per-worktree configuration", "core.sparseCheckout": "a sparse checkout"} {
		if v, _ := gitOutput("--git-dir="+from, "config", "--bool", key); v == "true" {
			block("its owner uses %s (%s), which promotion does not support yet", what, key)
		}
	}
	if v, _ := gitOutput("--git-dir="+from, "config", "--get", "extensions.partialClone"); v != "" {
		block("its owner is a partial clone (extensions.partialClone), which promotion does not support yet")
	}
	for _, lock := range []string{"packed-refs.lock", "config.lock", "shallow.lock"} {
		if exists(filepath.Join(from, lock)) {
			block("a Git process holds %s; wait for it to finish, or remove the lock if no Git command is running", filepath.Join(from, lock))
		}
	}
	if record == "" {
		return blocking
	}
	for _, op := range adoptOperations {
		if exists(filepath.Join(record, op.path)) {
			block("%s is in progress in its worktree; finish or abort it first", op.what)
		}
	}
	for _, lock := range []string{"index.lock", "HEAD.lock"} {
		if exists(filepath.Join(record, lock)) {
			block("a Git process holds %s; wait for it to finish, or remove the lock if no Git command is running", filepath.Join(record, lock))
		}
	}
	return blocking
}

// inspectPromotion works out how the ad-hoc collection at source becomes a
// project: the layout, each repository's owner and worktree, and what stands
// in the way. name names the collection when it moves down.
func inspectPromotion(source, name string) (*PromotePlan, []string, error) {
	c, err := OpenCollection(source)
	if err != nil {
		return nil, nil, err
	}
	if !c.AdHoc {
		return nil, nil, fmt.Errorf("%s is not an ad-hoc collection", source)
	}
	p := &PromotePlan{Source: c.Collection, Repos: []PromoteRepo{}}
	var blocking []string
	parent := filepath.Dir(c.Collection)
	fits, siblings, kept, _, err := promoteParentFits(parent, c.Collection)
	if err != nil {
		return nil, nil, err
	}
	if fits {
		p.Layout, p.Root, p.Name, p.Collection = PromoteParent, parent, filepath.Base(c.Collection), c.Collection
		p.Siblings, p.Kept = siblings, kept
		p.KeptVersion = keptCLIVersion(parent, kept)
		if name != "" && name != p.Name {
			return nil, nil, fmt.Errorf("the collection keeps its folder %s when its parent becomes the project root; --collection applies only when it moves one level down", p.Name)
		}
	} else {
		if name == "" {
			name = DefaultInitCollection
		}
		if !collectionNamePattern.MatchString(name) {
			return nil, nil, fmt.Errorf("invalid collection name %q", name)
		}
		p.Layout, p.Root, p.Name = PromoteMoveDown, c.Collection, name
		p.Collection = filepath.Join(p.Root, name)
		if location, err := DiscoverLocation(parent); err != nil || location.Kind != LocationUninitialized {
			blocking = append(blocking, fmt.Sprintf("its parent folder %s is inside a project or collection; a project inside it is not supported", parent))
		}
		if busy := adoptProcesses(c.Collection); len(busy) > 0 {
			blocking = append(blocking, fmt.Sprintf("other processes work inside the collection and would lose their place when it moves down (%s); stop them or move them to %s", strings.Join(busy, "; "), c.Collection))
		}
	}
	config, err := collectionDirectoryInput(c.Collection, "config")
	if err != nil {
		return nil, nil, err
	}
	rel, err := filepath.Rel(c.Collection, config)
	if err != nil || rel != ".wtc/config" && rel != ".taba/config" { // taba:allow-wtc: existing ad-hoc collections keep their legacy config folder
		return nil, nil, fmt.Errorf("unexpected configuration folder %s", config)
	}
	p.Config = filepath.ToSlash(rel)
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	// A parent that fits holds nothing else; a collection that moves down
	// takes every entry with it but the staging folder.
	if exists(filepath.Join(p.Root, promoteStaging)) {
		blocking = append(blocking, fmt.Sprintf("%s exists without a promotion journal this version can read; move it aside first", filepath.Join(p.Root, promoteStaging)))
	}
	if exists(filepath.Join(c.Collection, adoptStaging)) {
		blocking = append(blocking, fmt.Sprintf("%s exists in the collection; move it aside first", adoptStaging))
	}
	// The secrets root: the collection's own .config becomes the project's.
	// A [secrets].root elsewhere must resolve to the same folder from the
	// project's configuration, and .env.collection.local must not pin the
	// old one.
	scope, err := ReceivingContext{Collection: c.Collection}.resolveEnvironment(false, false)
	if err != nil {
		return nil, nil, err
	}
	newSecrets := filepath.Join(p.Root, ".config")
	if c.Config.Secrets.Root != "" {
		newSecrets = c.Config.Secrets.Root
		if !filepath.IsAbs(newSecrets) {
			newSecrets = filepath.Join(p.Root, ".taba", "config", newSecrets)
		}
	}
	if !sameCanonicalPath(scope.Root, newSecrets) && !(c.Config.Secrets.Root == "" && sameCanonicalPath(scope.Root, filepath.Join(c.Collection, ".config"))) {
		blocking = append(blocking, fmt.Sprintf("its [secrets].root resolves to %s, which would change from the project's configuration; set it as an absolute path first", scope.Root))
	} else if c.Config.Secrets.Root != "" && withinPath(c.Collection, scope.Root) && !(p.Layout == PromoteMoveDown && sameCanonicalPath(scope.Root, filepath.Join(c.Collection, ".config"))) {
		// The folder it names would move with the collection, while the
		// setting kept naming the old place.
		blocking = append(blocking, fmt.Sprintf("its [secrets].root names %s inside the collection, which moves with the promotion; remove the setting to use the default .config, or point it outside the collection first", scope.Root))
	}
	if c.Config.Secrets.Root == "" && p.Layout == PromoteParent {
		if exists(newSecrets) {
			blocking = append(blocking, fmt.Sprintf("%s already exists; the collection's secrets would move there", newSecrets))
		}
		if data, err := os.ReadFile(filepath.Join(c.Collection, ".env.collection.local")); err == nil {
			for name := range envcompat.Assignments(data) {
				if slices.Contains(rootAliases, name) {
					blocking = append(blocking, fmt.Sprintf(".env.collection.local sets %s, which would point at the old secrets root; remove it first", name))
				}
			}
		}
	}
	p.Secrets = exists(scope.Root) && withinPath(c.Collection, scope.Root)
	for _, r := range c.Registry.Repos {
		repo := PromoteRepo{Name: r.Name, Remote: r.Remote, DefaultRef: r.DefaultRef, Owner: filepath.Join(p.Root, ".bare", r.Name+".git")}
		if from, err := c.bareFor(r.Name); err == nil {
			if info, err := os.Stat(from); err == nil && info.IsDir() {
				repo.From = from
			}
		}
		dir := c.WorktreeDir(r.Name)
		if exists(filepath.Join(dir, ".git")) {
			if !withinPath(c.Collection, dir) || filepath.Dir(dir) != c.Collection {
				blocking = append(blocking, fmt.Sprintf("%s: its worktree %s is not a folder of the collection", r.Name, dir))
				continue
			}
			record, err := worktreeRecord(dir)
			if err != nil {
				blocking = append(blocking, r.Name+": "+err.Error())
				continue
			}
			if repo.From == "" || !sameCanonicalPath(filepath.Dir(record), filepath.Join(repo.From, "worktrees")) {
				blocking = append(blocking, fmt.Sprintf("%s: its worktree hangs off %s, not the owner the collection records (%s)", r.Name, filepath.Dir(filepath.Dir(record)), repo.From))
				continue
			}
			repo.Record = filepath.Base(record)
			repo.Worktree = filepath.Join(p.Collection, filepath.Base(dir))
			if repo.Head, err = adoptHead(dir); err != nil {
				blocking = append(blocking, fmt.Sprintf("%s: cannot read HEAD: %v", r.Name, err))
				continue
			}
			if head, err := gitref.Parse(repo.Head); err == nil && head.IsLocalBranch() {
				repo.Branch = head.Branch()
			}
			repo.Changes, err = countChanges(dir)
			if err != nil {
				blocking = append(blocking, fmt.Sprintf("%s: %v", r.Name, err))
				continue
			}
			if exists(filepath.Join(dir, ".gitmodules")) {
				blocking = append(blocking, fmt.Sprintf("%s: it has submodules (.gitmodules), which promotion does not support yet", r.Name))
			}
		}
		if repo.From != "" && repo.Record == "" && len(promoteRepoBlockers(r.Name, repo.From, "")) > 0 {
			// Not checked out here: the project clones it from its remote
			// on first use rather than mirroring an owner it cannot carry.
			repo.From = ""
		}
		if repo.From != "" {
			blocking = append(blocking, promoteRepoBlockers(r.Name, repo.From, recordPath(repo))...)
			if records, err := os.ReadDir(filepath.Join(repo.From, "worktrees")); err == nil {
				for _, e := range records {
					if e.Name() != repo.Record {
						repo.Others++
					}
				}
			}
			if bare, _ := gitOutput("--git-dir="+repo.From, "rev-parse", "--is-bare-repository"); bare != "true" {
				repo.Others++ // a checkout's own working tree
			}
		}
		p.Repos = append(p.Repos, repo)
	}
	return p, blocking, nil
}

func recordPath(r PromoteRepo) string {
	if r.Record == "" {
		return ""
	}
	return filepath.Join(r.From, "worktrees", r.Record)
}

// countChanges counts uncommitted paths: staged, unstaged and untracked.
func countChanges(dir string) (int, error) {
	out, err := exec.Command("git", "-C", dir, "status", "--porcelain=v1", "-z", "--untracked-files=all").Output()
	if err != nil {
		return 0, fmt.Errorf("git status: %w", err)
	}
	n := 0
	records := strings.Split(string(out), "\x00")
	for i := 0; i < len(records); i++ {
		if len(records[i]) < 4 {
			continue
		}
		n++
		if x, y := records[i][0], records[i][1]; x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
	}
	return n, nil
}

func planPromote(plan *InitPlan, opt InitOptions) error {
	if plan.Resumed {
		return planResumedPromote(plan, opt)
	}
	p, blocking, err := inspectPromotion(plan.Collection, opt.Collection)
	if err != nil {
		return err
	}
	plan.Promote = p
	if len(blocking) > 0 {
		plan.Blocking = blocking
		return fmt.Errorf("this collection cannot be promoted: %s. Nothing was changed", strings.Join(blocking, "; "))
	}
	plan.Directory, plan.Target = p.Root, p.Collection
	promoteSteps(plan, p)
	return nil
}

// planResumedPromote describes what is left of an interrupted promotion.
func planResumedPromote(plan *InitPlan, opt InitOptions) error {
	root := plan.promoteRoot
	j, err := readPromoteJournal(root)
	if err != nil {
		return err
	}
	if opt.Collection != "" && opt.Collection != j.Name {
		return fmt.Errorf("the earlier promotion names the collection %s; rerun without --collection or with --collection %s", j.Name, j.Name)
	}
	p := &PromotePlan{Layout: PromoteLayout(j.Layout), Root: root, Source: j.Source, Name: j.Name, Collection: j.collection(root), Config: j.Config, Repos: []PromoteRepo{}}
	for _, r := range j.Repos {
		repo := PromoteRepo{Name: r.Name, Remote: r.Remote, From: r.From, Owner: filepath.Join(root, ".bare", r.Name+".git"), Record: r.Record, Head: r.Head}
		if r.Worktree != "" {
			repo.Worktree = filepath.Join(p.Collection, r.Worktree)
		}
		if head, err := gitref.Parse(r.Head); err == nil && head.IsLocalBranch() {
			repo.Branch = head.Branch()
		}
		p.Repos = append(p.Repos, repo)
	}
	plan.Promote, plan.Directory, plan.Target = p, root, p.Collection
	promoteSteps(plan, p)
	return nil
}

func promoteSteps(plan *InitPlan, p *PromotePlan) {
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	var steps []InitStep
	switch p.Layout {
	case PromoteParent:
		steps = append(steps, InitStep{Action: "keep", Path: p.Collection, Detail: "the collection stays where it is; its parent folder becomes the project root"})
		for _, s := range p.Siblings {
			steps = append(steps, InitStep{Action: "keep", Path: filepath.Join(p.Root, s), Detail: "another ad-hoc collection: it stays standalone, with its own registry, owners and secrets"})
		}
		for _, k := range p.Kept {
			detail := "left as it is"
			if p.KeptVersion != "" {
				detail = fmt.Sprintf("left as it is; it selects %s %s, which the project's collections reuse instead of a second pin", branding.Name(), p.KeptVersion)
			}
			steps = append(steps, InitStep{Action: "keep", Path: filepath.Join(p.Root, k), Detail: detail})
		}
	case PromoteMoveDown:
		steps = append(steps, InitStep{Action: "move", Path: p.Collection, Detail: fmt.Sprintf("everything in the collection moves one level down into %s/, by renaming, not copying; %s becomes the project root", p.Name, p.Root), Done: exists(filepath.Join(p.Collection, p.Config)) || exists(filepath.Join(p.Collection, CollectionDescriptorFile))})
	}
	for _, r := range p.Repos {
		if r.From == "" {
			steps = append(steps, InitStep{Action: "later", Path: r.Owner, Detail: "no owner yet: the project clones it from " + r.Remote + " the first time a collection uses it"})
			continue
		}
		keep := "it stays as it is"
		if r.Others > 0 {
			keep = fmt.Sprintf("it stays as it is for its %d other worktrees", r.Others)
		}
		steps = append(steps, InitStep{Action: "clone", Path: r.Owner, Detail: fmt.Sprintf("a local mirror of %s: every branch, tag, stash and reflog, its branch upstreams and other Git configuration and its hooks, without fetching; %s", r.From, keep), Done: exists(r.Owner)})
		if r.Worktree == "" {
			continue
		}
		on := "its detached HEAD, which stays detached"
		if r.Branch != "" {
			on = "branch " + r.Branch + ", which stays checked out"
		}
		detail := fmt.Sprintf("the worktree is re-pointed at %s, still on %s; nothing is re-cloned or reset", r.Owner, on)
		if !plan.Resumed {
			detail += fmt.Sprintf(", and its %d uncommitted paths (staged, unstaged and untracked) stay as they are", r.Changes)
		}
		steps = append(steps, InitStep{Action: "relink", Path: r.Worktree, Detail: detail})
	}
	config := filepath.Join(p.Root, ".taba", "config")
	steps = append(steps, InitStep{Action: "move", Path: config, Detail: fmt.Sprintf("the collection's registry, settings and hooks from %s become the project's; nothing is re-asked", p.Config), Done: exists(filepath.Join(config, "repos.yml"))})
	if p.Layout == PromoteParent && p.Secrets {
		steps = append(steps, InitStep{Action: "move", Path: filepath.Join(p.Root, ".config"), Detail: "the collection's secrets root becomes the project's; links in its worktrees follow", Done: exists(filepath.Join(p.Root, ".config"))})
	} else if p.Secrets {
		steps = append(steps, InitStep{Action: "keep", Path: filepath.Join(p.Root, ".config"), Detail: "the collection's secrets root stays where it is as the project's"})
	}
	if p.KeptVersion == "" && cliVersionPattern.MatchString(CLIVersion) {
		pin := filepath.Join(config, ".taba-version")
		steps = append(steps, InitStep{Action: "write", Path: pin, Detail: fmt.Sprintf("pins %s %s for the project's collections", branding.Name(), CLIVersion), Done: exists(pin)})
	}
	steps = append(steps,
		InitStep{Action: "write", Path: filepath.Join(p.Root, ProjectDescriptorFile), Detail: "marks the folder as a local project root", Done: exists(filepath.Join(p.Root, ProjectDescriptorFile))},
		InitStep{Action: "write", Path: filepath.Join(p.Collection, CollectionDescriptorFile), Detail: "makes " + p.Name + " a member collection of the project", Done: exists(filepath.Join(p.Collection, CollectionDescriptorFile))},
		InitStep{Action: "check", Path: p.Collection, Detail: "each worktree's HEAD, git status, refs and stashes match what they were before; until they do, " + promoteStaging + " keeps the journal a rerun completes from"},
		InitStep{Action: "run", Path: p.Collection, Detail: "collection setup: environment, secrets links, skills, MCP configuration and the repositories' init hooks; a rerun repeats it"},
	)
	plan.Steps = steps
	next := []string{}
	if p.Layout == PromoteMoveDown {
		next = append(next, "cd "+p.Collection+" — the same collection, one level down",
			branding.Text("{{command}} open — from there, reopen it in herdr or Rex at its new place"))
	}
	next = append(next,
		branding.Text("{{command}} new <name> [repo ...] — another collection of the project, from the root or this collection"),
		branding.Text("{{command}} project show — this project and its repositories"),
		branding.Text("{{command}} init --remote <url> — from the project root, attach an existing project repository later"),
	)
	plan.Next = next
}

// applyPromote carries out a promotion, or completes an interrupted one from
// its journal. Every step checks what is already in place, so a rerun clones
// nothing twice, moves nothing twice and never overwrites a destination.
func applyPromote(plan InitPlan) error {
	p := plan.Promote
	if p == nil {
		return errors.New("no promotion planned")
	}
	root := p.Root
	j, err := readPromoteJournal(root)
	if errors.Is(err, fs.ErrNotExist) {
		if j, err = startPromotion(plan); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	staging := filepath.Join(root, promoteStaging)
	collection := j.collection(root)
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	move := func(from, to string) error {
		if exists(to) {
			return fmt.Errorf("%s already exists; nothing was overwritten. Move it aside and rerun to complete the promotion", to)
		}
		return os.Rename(from, to)
	}
	// Where a worktree is until the collection has moved down.
	current := func(r promoteJournalRepo) string {
		if j.Layout == string(PromoteMoveDown) && !j.Staged {
			return filepath.Join(j.Source, r.Worktree)
		}
		return filepath.Join(collection, r.Worktree)
	}

	// 1. Owners: a local mirror of each owner in the project's .bare.
	for i := range j.Repos {
		r := &j.Repos[i]
		if r.From == "" || r.Cloned {
			continue
		}
		owner := filepath.Join(root, ".bare", r.Name+".git")
		if err := mirrorOwner(r.From, owner, r.Remote); err != nil {
			return fmt.Errorf("%s: %w", r.Name, err)
		}
		r.Cloned = true
		if err := writePromoteJournal(root, j); err != nil {
			return err
		}
		if err := promoteCheckpoint("owner"); err != nil {
			return err
		}
	}
	if err := promoteCheckpoint("owners"); err != nil {
		return err
	}
	// 2. Re-point: each worktree's record moves to the project owner, naming
	// the worktree where it will be once promoted, and the worktree's .git
	// names the new record. The old owner keeps everything else.
	if !j.Linked {
		for _, r := range j.Repos {
			if r.Record == "" {
				continue
			}
			owner := filepath.Join(root, ".bare", r.Name+".git")
			if err := relinkWorktree(r.From, owner, r.Record, current(r), filepath.Join(collection, r.Worktree)); err != nil {
				return fmt.Errorf("%s: %w", r.Name, err)
			}
			if err := promoteCheckpoint("relink"); err != nil {
				return err
			}
		}
		j.Linked = true
		if err := writePromoteJournal(root, j); err != nil {
			return err
		}
	}
	if err := promoteCheckpoint("linked"); err != nil {
		return err
	}
	// 3. Move down: every entry but the secrets root and the staging folder
	// goes into the staging folder, which then becomes the collection.
	if j.Layout == string(PromoteMoveDown) {
		tree := filepath.Join(staging, "tree")
		if !j.Staged {
			if err := os.MkdirAll(tree, 0o755); err != nil {
				return err
			}
			for _, entry := range j.Entries {
				if from := filepath.Join(root, entry); exists(from) && !exists(filepath.Join(tree, entry)) {
					if err := move(from, filepath.Join(tree, entry)); err != nil {
						return err
					}
					if err := promoteCheckpoint("staging"); err != nil {
						return err
					}
				}
			}
			j.Staged = true
			if err := writePromoteJournal(root, j); err != nil {
				return err
			}
		}
		if err := promoteCheckpoint("staged"); err != nil {
			return err
		}
		if exists(tree) {
			if err := move(tree, collection); err != nil {
				return err
			}
		}
		if err := promoteCheckpoint("moved"); err != nil {
			return err
		}
	}
	// 4. Configuration: the collection's own becomes the project's, with the
	// registry rewritten for owners in .bare.
	config := filepath.Join(root, ".taba", "config")
	if from := filepath.Join(collection, filepath.FromSlash(j.Config)); exists(from) {
		if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
			return err
		}
		if err := move(from, config); err != nil {
			return err
		}
	}
	if err := rewritePromotedRegistry(config); err != nil {
		return err
	}
	if err := promoteCheckpoint("config"); err != nil {
		return err
	}
	// 5. Secrets: the collection's secrets root becomes the project's, and
	// links in the worktrees that pointed into it follow.
	newSecrets := filepath.Join(root, ".config")
	if j.Layout == string(PromoteParent) && j.OldSecrets != "" && !sameCanonicalPath(j.OldSecrets, newSecrets) {
		if exists(j.OldSecrets) {
			if err := move(j.OldSecrets, newSecrets); err != nil {
				return err
			}
		}
		if err := followSecretLinks(j, collection, j.OldSecrets, newSecrets); err != nil {
			return err
		}
	}
	if err := promoteCheckpoint("secrets"); err != nil {
		return err
	}
	// 6. Project metadata; the project's descriptor, then the collection's.
	if pin := filepath.Join(config, ".taba-version"); cliVersionPattern.MatchString(CLIVersion) && !exists(pin) && keptCLIVersion(root, presentVersionFiles(root)) == "" {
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
	if err := promoteCheckpoint("metadata"); err != nil {
		return err
	}
	// 7. Verify before anything runs in the worktrees.
	if !j.Verified {
		for _, r := range j.Repos {
			if r.Record == "" {
				continue
			}
			worktree := filepath.Join(collection, r.Worktree)
			if err := verifyAdoption(worktree, &adoptJournal{Head: r.Head, Status: r.Status, Refs: r.Refs, Stash: r.Stash}); err != nil {
				return fmt.Errorf("%s: %w; %s keeps the journal: inspect %s, then rerun to verify again", r.Name, err, staging, worktree)
			}
		}
		j.Verified = true
		if err := writePromoteJournal(root, j); err != nil {
			return err
		}
	}
	if err := promoteCheckpoint("verified"); err != nil {
		return err
	}
	// 8. Collection setup, then the journal goes. The generated environment
	// still names the old secrets root, and so may this process's own
	// environment, loaded from it: both are the collection's own, not a
	// foreign assignment.
	// .env.collection is generated: the setup below writes it again.
	if err := os.Remove(filepath.Join(collection, ".env.collection")); err != nil && !os.IsNotExist(err) {
		return err
	}
	restore := withoutStaleRoot(j.OldSecrets)
	defer restore()
	c, err := OpenCollection(collection)
	if err != nil {
		return err
	}
	var worktrees []string
	for _, r := range j.Repos {
		if r.Record != "" {
			worktrees = append(worktrees, filepath.Join(collection, r.Worktree))
		}
	}
	if err := c.prepareCollection(worktrees); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(staging, promoteJournalFile)); err != nil {
		return err
	}
	if err := os.Remove(staging); err != nil {
		return fmt.Errorf("%s is not empty after the promotion; check what is left in it: %w", staging, err)
	}
	return nil
}

// startPromotion checks the collection again and records its state in a new
// journal. The status, refs and stashes it records are the baseline each
// re-pointed worktree is verified against.
func startPromotion(plan InitPlan) (*promoteJournal, error) {
	p := plan.Promote
	fresh, blocking, err := inspectPromotion(p.Source, p.Name)
	if err != nil {
		return nil, err
	}
	if len(blocking) > 0 {
		return nil, fmt.Errorf("the collection cannot be promoted: %s; nothing was changed", strings.Join(blocking, "; "))
	}
	if fresh.Layout != p.Layout || fresh.Root != p.Root || len(fresh.Repos) != len(p.Repos) {
		return nil, errors.New("the collection or its parent folder changed since the plan was made; nothing was changed, rerun to plan again")
	}
	scope, err := ReceivingContext{Collection: p.Source}.resolveEnvironment(false, false)
	if err != nil {
		return nil, err
	}
	j := &promoteJournal{Version: 1, Layout: string(p.Layout), Source: p.Source, Name: p.Name, Config: p.Config, Repos: []promoteJournalRepo{}}
	if withinPath(p.Source, scope.Root) {
		j.OldSecrets = scope.Root
	}
	for i, r := range fresh.Repos {
		if r.Name != p.Repos[i].Name || r.Head != p.Repos[i].Head || r.From != p.Repos[i].From {
			return nil, fmt.Errorf("%s changed since the plan was made; nothing was changed, rerun to plan again", r.Name)
		}
		jr := promoteJournalRepo{Name: r.Name, Remote: r.Remote, From: r.From, Record: r.Record, Head: r.Head}
		if r.Record != "" {
			jr.Worktree = filepath.Base(r.Worktree)
			if jr.Status, jr.Refs, jr.Stash, err = adoptFingerprint(filepath.Join(p.Source, jr.Worktree)); err != nil {
				return nil, err
			}
		}
		j.Repos = append(j.Repos, jr)
	}
	if p.Layout == PromoteMoveDown {
		entries, err := os.ReadDir(p.Root)
		if err != nil {
			return nil, err
		}
		// .config stays: the collection's secrets root is the project's.
		for _, e := range entries {
			if e.Name() != ".config" {
				j.Entries = append(j.Entries, e.Name())
			}
		}
	}
	if err := os.Mkdir(filepath.Join(p.Root, promoteStaging), 0o700); err != nil {
		return nil, err
	}
	if err := writePromoteJournal(p.Root, j); err != nil {
		_ = os.RemoveAll(filepath.Join(p.Root, promoteStaging))
		return nil, err
	}
	return j, nil
}

// mirrorOwner makes owner a bare mirror of from: every ref, with the objects
// hard-linked or copied as Git's local clone does, then what a clone does
// not carry: the reflogs (a stash list beyond its newest entry lives there),
// the repository's own Git configuration such as branch upstreams, and its
// hooks. Origin and the fetch refspec are set as for any project owner, so
// later fetches behave like theirs; nothing is fetched here. A rerun
// completes a mirror that stopped part way and redoes one that never got its
// name.
func mirrorOwner(from, owner, remote string) error {
	if _, err := os.Lstat(owner); os.IsNotExist(err) {
		tmp := owner + ".promoting"
		_ = os.RemoveAll(tmp)
		if err := os.MkdirAll(filepath.Dir(owner), 0o755); err != nil {
			return err
		}
		if _, err := gitOutput("clone", "--mirror", "--quiet", from, tmp); err != nil {
			_ = os.RemoveAll(tmp)
			return err
		}
		if err := os.Rename(tmp, owner); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	_, _ = gitOutput("--git-dir="+owner, "config", "--unset-all", "remote.origin.mirror")
	for _, args := range [][]string{
		{"remote", "set-url", "origin", remote},
		{"config", "--replace-all", "remote.origin.fetch", gitref.RemoteBranch("origin", "*").FetchSpec()},
	} {
		if _, err := gitOutput(append([]string{"--git-dir=" + owner}, args...)...); err != nil {
			return err
		}
	}
	if err := copyOwnerConfig(from, owner); err != nil {
		return err
	}
	if err := copyOwnerHooks(from, owner); err != nil {
		return err
	}
	logs := filepath.Join(from, "logs", "refs")
	return filepath.WalkDir(logs, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == logs {
			return nil
		}
		if err != nil || entry.IsDir() || !entry.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		return copyFile(path, filepath.Join(owner, rel))
	})
}

// copyOwnerConfig copies from's own Git configuration to owner, except
// what describes the repository's layout or its remote, which owner sets for
// itself: core.*, extensions.* and remote.*.
func copyOwnerConfig(from, owner string) error {
	out, err := exec.Command("git", "--git-dir="+from, "config", "--local", "--list", "-z").Output()
	if err != nil {
		return fmt.Errorf("read the Git configuration of %s: %w", from, err)
	}
	values := map[string][]string{}
	var keys []string
	for _, entry := range strings.Split(string(out), "\x00") {
		// A key listed without a value is a valueless boolean, which Git
		// reads as true; an empty value would read as false.
		key, value, hasValue := strings.Cut(entry, "\n")
		if !hasValue {
			value = "true"
		}
		lower := strings.ToLower(key)
		if key == "" || strings.HasPrefix(lower, "core.") || strings.HasPrefix(lower, "extensions.") || strings.HasPrefix(lower, "remote.") {
			continue
		}
		if _, seen := values[key]; !seen {
			keys = append(keys, key)
		}
		values[key] = append(values[key], value)
	}
	for _, key := range keys {
		_, _ = gitOutput("--git-dir="+owner, "config", "--local", "--unset-all", key)
		for _, value := range values[key] {
			if _, err := gitOutput("--git-dir="+owner, "config", "--local", "--add", key, value); err != nil {
				return err
			}
		}
	}
	return nil
}

// copyOwnerHooks copies from's own hooks, not Git's samples, to owner.
func copyOwnerHooks(from, owner string) error {
	entries, err := os.ReadDir(filepath.Join(from, "hooks"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sample") || !e.Type().IsRegular() {
			continue
		}
		if err := copyFile(filepath.Join(from, "hooks", e.Name()), filepath.Join(owner, "hooks", e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// relinkWorktree moves a worktree's record from the old owner to the new
// one, names the worktree's future place in it and points the worktree's
// .git at it. Each part checks what is in place, so a rerun after an
// interruption finishes it.
func relinkWorktree(from, owner, id, worktree, future string) error {
	oldRecord := filepath.Join(from, "worktrees", id)
	record := filepath.Join(owner, "worktrees", id)
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	if !exists(filepath.Join(record, "HEAD")) {
		if !exists(oldRecord) {
			return fmt.Errorf("its worktree record %s is missing", oldRecord)
		}
		tmp := record + ".promoting"
		_ = os.RemoveAll(tmp)
		if err := copyTree(oldRecord, tmp); err != nil {
			return err
		}
		if err := os.Rename(tmp, record); err != nil {
			return err
		}
	}
	if err := writeFileAtomic(filepath.Join(record, "gitdir"), filepath.Join(future, ".git")+"\n"); err != nil {
		return err
	}
	link := "gitdir: " + record + "\n"
	gitFile := filepath.Join(worktree, ".git")
	if data, err := os.ReadFile(gitFile); err != nil || string(data) != link {
		if err := writeFileAtomic(gitFile, link); err != nil {
			return err
		}
	}
	return os.RemoveAll(oldRecord)
}

// rewritePromotedRegistry turns an ad-hoc registry into the project's: the
// same entries and fields, with owners in .bare rather than recorded ones.
func rewritePromotedRegistry(config string) error {
	path := filepath.Join(config, "repos.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	registry, err := ParseRegistry(data)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(localProjectRegistryHeader), 0o644); err != nil {
		return err
	}
	for _, r := range registry.Repos {
		r.Owner = ""
		if r.Extra != nil {
			delete(r.Extra, "owner")
		}
		if err := appendRegistryEntry(tmp, r); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	return os.Rename(tmp, path)
}

// followSecretLinks points links in the collection's worktrees that pointed
// into the old secrets root at the same file under the new one.
func followSecretLinks(j *promoteJournal, collection, oldRoot, newRoot string) error {
	for _, r := range j.Repos {
		if r.Worktree == "" {
			continue
		}
		source := filepath.Join(newRoot, r.Name)
		worktree := filepath.Join(collection, r.Worktree)
		err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) && path == source {
				return nil
			}
			if err != nil || entry.IsDir() {
				return err
			}
			rel, err := filepath.Rel(source, path)
			if err != nil {
				return err
			}
			dest := filepath.Join(worktree, rel)
			info, err := os.Lstat(dest)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				return nil
			}
			target, err := os.Readlink(dest)
			if err != nil || target != filepath.Join(oldRoot, r.Name, rel) {
				return nil
			}
			if err := safeSecretParent(worktree, filepath.Dir(dest)); err != nil {
				return err
			}
			tmp := dest + ".promoting"
			_ = os.Remove(tmp)
			if err := os.Symlink(path, tmp); err != nil {
				return err
			}
			return os.Rename(tmp, dest)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// presentVersionFiles lists the version-manager files at dir.
func presentVersionFiles(dir string) []string {
	var present []string
	for _, name := range versionManagerFiles {
		if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			present = append(present, name)
		}
	}
	return present
}

// withoutStaleRoot unsets this process's control-root variables while they
// name the collection's old secrets root, and returns what sets them back.
func withoutStaleRoot(old string) (restore func()) {
	saved := map[string]string{}
	if old != "" {
		for _, name := range rootAliases {
			if value, ok := os.LookupEnv(name); ok && value != "" && sameCanonicalPath(value, old) {
				saved[name] = value
				os.Unsetenv(name)
			}
		}
	}
	return func() {
		for name, value := range saved {
			_ = os.Setenv(name, value)
		}
	}
}

func writeFileAtomic(path, content string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// copyTree copies a folder of regular files and folders, keeping modes.
func copyTree(src, dest string) error {
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		case entry.Type().IsRegular():
			return copyFile(path, target)
		case entry.Type()&os.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		return fmt.Errorf("%s is neither a file, a folder nor a symlink", path)
	})
}

// copyFile copies one regular file, keeping its mode, replacing dest.
func copyFile(src, dest string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dest + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}

// PromoteThenNew promotes the ad-hoc collection plan describes, then creates
// opt's collection in the new project. A name that the project already uses
// is refused before anything changes.
func PromoteThenNew(plan InitPlan, opt NewOptions) (InitPlan, NewResult, *Context, error) {
	if plan.Choice != InitPromote || plan.Promote == nil {
		return plan, NewResult{}, nil, errors.New("no promotion planned")
	}
	name, err := plannedCollectionName(opt)
	if err != nil {
		return plan, NewResult{}, nil, err
	}
	if name == plan.Promote.Name {
		return plan, NewResult{}, nil, fmt.Errorf("the promoted collection is named %s already; choose another name for the new one", name)
	}
	// A collection that moves down takes all its folders with it, so only
	// a parent that becomes the root can hold the name already.
	if target := filepath.Join(plan.Promote.Root, name); plan.Promote.Layout == PromoteParent {
		if _, err := os.Lstat(target); err == nil {
			return plan, NewResult{}, nil, fmt.Errorf("%s already exists; choose another name for the new collection. Nothing was changed", target)
		}
	}
	applied, err := ApplyInit(plan)
	if err != nil {
		return applied, NewResult{}, nil, err
	}
	restore := withoutStaleRoot(filepath.Join(plan.Promote.Source, ".config"))
	defer restore()
	result, creating, err := NewCollectionInLocalProject(plan.Promote.Root, opt)
	if err != nil {
		return applied, result, creating, fmt.Errorf("the collection is promoted into the project at %s, but %s was not created: %w", plan.Promote.Root, name, err)
	}
	return applied, result, creating, nil
}
