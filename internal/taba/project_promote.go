package taba

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/envcompat"
	"taba.sh/taba/internal/gitref"
)

const promoteStaging = ".taba-promoting"

const promoteJournalFile = "journal.json"

var promoteCheckpoint = func(step string) error { return nil }

type PromoteLayout string

const (
	PromoteParent   PromoteLayout = "parent"
	PromoteMoveDown PromoteLayout = "move-down"
)

type PromotePlan struct {
	Layout         PromoteLayout   `json:"layout"`
	Root           string          `json:"root"`
	Source         string          `json:"source"`
	Collection     string          `json:"collection"`
	Name           string          `json:"name"`
	Config         string          `json:"config"`
	Repos          []PromoteRepo   `json:"repos"`
	Siblings       []string        `json:"siblings,omitempty"`
	Kept           []string        `json:"kept,omitempty"`
	KeptVersion    string          `json:"kept_version,omitempty"`
	Secrets        bool            `json:"secrets,omitempty"`
	SharedSecrets  bool            `json:"shared_secrets,omitempty"`
	Along          []PromoteEntry  `json:"along,omitempty"`
	InTheWay       []PromoteEntry  `json:"in_the_way,omitempty"`
	GroupBlocking  []string        `json:"group_blocking,omitempty"`
	ConfigReason   string          `json:"config_reason,omitempty"`
	Summary        *PromoteSummary `json:"summary,omitempty"`
	joins          []*JoinPlan
	stray          map[string]bool
	configWhy      string
	sourceSecrets  string
	projectSecrets string
	roots          []string
}

type PromoteEntry struct {
	Entry  string `json:"entry"`
	Detail string `json:"detail"`
}

type PromoteRepo struct {
	Name       string `json:"name"`
	Remote     string `json:"remote"`
	DefaultRef string `json:"default_ref"`
	From       string `json:"from,omitempty"`
	Owner      string `json:"owner"`
	Worktree   string `json:"worktree,omitempty"`
	Record     string `json:"record,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Head       string `json:"head,omitempty"`
	Changes    int    `json:"changes,omitempty"`
	Others     int    `json:"others,omitempty"`
	Along      bool   `json:"along,omitempty"`
	Note       string `json:"note,omitempty"`
}

type promoteJournal struct {
	Version    int                  `json:"version"`
	Layout     string               `json:"layout"`
	Source     string               `json:"source"`
	Name       string               `json:"name"`
	Config     string               `json:"config"`
	OldSecrets string               `json:"old_secrets"`
	Roots      []string             `json:"roots,omitempty"`
	Entries    []string             `json:"entries,omitempty"`
	Repos      []promoteJournalRepo `json:"repos"`
	Linked     bool                 `json:"linked,omitempty"`
	Staged     bool                 `json:"staged,omitempty"`
	Verified   bool                 `json:"verified,omitempty"`
}

type promoteJournalRepo struct {
	Name      string            `json:"name"`
	Remote    string            `json:"remote"`
	From      string            `json:"from,omitempty"`
	Worktree  string            `json:"worktree,omitempty"`
	Record    string            `json:"record,omitempty"`
	Head      string            `json:"head,omitempty"`
	Status    string            `json:"status,omitempty"`
	Refs      string            `json:"refs,omitempty"`
	Stash     string            `json:"stash,omitempty"`
	Cloned    bool              `json:"cloned,omitempty"`
	Along     bool              `json:"along,omitempty"`
	NewRecord string            `json:"new_record,omitempty"`
	RefList   map[string]string `json:"ref_list,omitempty"`
	Stashes   []string          `json:"stashes,omitempty"`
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
		if !validRepoName.MatchString(r.Name) || strings.ContainsAny(r.NewRecord, `/\`) || r.Record != "" && (r.Worktree == "" || strings.ContainsAny(r.Record+r.Worktree, `/\`) || r.From == "") {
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

func resumablePromote(plan *InitPlan) bool {
	root := journalRoot(plan.Directory, promoteStaging)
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

func promoteParentFits(parent, collection string) (siblings, kept []string, along, inTheWay []PromoteEntry, err error) {
	if location, err := DiscoverLocation(parent); err != nil || location.Kind != LocationUninitialized {
		return nil, nil, nil, []PromoteEntry{{Entry: parent, Detail: "it is inside a project or collection, and a project inside it is not supported"}}, nil
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var rest []fs.DirEntry
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(parent, name)
		switch {
		case sameCanonicalPath(path, collection), name == ".DS_Store":
		case slices.Contains(versionManagerFiles, name) && entry.Type().IsRegular():
			kept = append(kept, name)
		case entry.IsDir() && isStandaloneAdHoc(path):
			siblings = append(siblings, name)
		default:
			rest = append(rest, entry)
		}
	}
	named, unused := false, true
	owners := map[string][]string{}
	for _, member := range append([]string{filepath.Base(collection)}, siblings...) {
		facts, err := readAdHocFacts(filepath.Join(parent, member))
		if err != nil {
			inTheWay = append(inTheWay, PromoteEntry{Entry: member, Detail: fmt.Sprintf("an ad-hoc collection that cannot be read (%v); repair it or move it out", err)})
			continue
		}
		named = named || sameCanonicalPath(facts.secrets, filepath.Join(parent, ".config"))
		unused = unused && facts.uses(filepath.Join(parent, ".config"))
		for _, name := range slices.Sorted(maps.Keys(facts.owners)) {
			if sameCanonicalIn(facts.owners[name], filepath.Join(parent, ".bare", name+".git")) {
				owners[name+".git"] = append(owners[name+".git"], member)
			}
		}
	}
	for _, entry := range rest {
		name := entry.Name()
		switch {
		case name == ".config" && entry.IsDir() && (named || unused):
		case name == ".config" && entry.IsDir():
			inTheWay = append(inTheWay, PromoteEntry{Entry: name, Detail: "a secrets root none of the collections here uses; move it out, or name it as their [secrets].root"})
		case name == ".bare" && entry.IsDir():
			children, err := os.ReadDir(filepath.Join(parent, name))
			if err != nil {
				return nil, nil, nil, nil, err
			}
			for _, child := range children {
				entry := filepath.Join(name, child.Name())
				switch users := owners[child.Name()]; {
				case child.Name() == ".DS_Store":
				case len(users) > 0:
					along = append(along, PromoteEntry{Entry: entry, Detail: fmt.Sprintf("owner of %s; promoting the collections together takes it along as the project's owner", strings.Join(users, ", "))})
				default:
					inTheWay = append(inTheWay, PromoteEntry{Entry: entry, Detail: "not the owner of a repository of these collections; move it out"})
				}
			}
		case entry.IsDir() && isCollectionFolder(filepath.Join(parent, name)):
			inTheWay = append(inTheWay, PromoteEntry{Entry: name, Detail: "a collection that is not ad-hoc; move it out"})
		default:
			inTheWay = append(inTheWay, PromoteEntry{Entry: name, Detail: "not a collection, move it out"})
		}
	}
	return siblings, kept, along, inTheWay, nil
}

func groupSource(root string, members []string) (source, reason, why string) {
	type weight struct{ files, settings int }
	best, most := members[0], weight{-1, -1}
	weights := map[string]weight{}
	for _, name := range slices.Sorted(slices.Values(members)) {
		config, err := collectionDirectoryInput(filepath.Join(root, name), "config")
		if err != nil {
			continue
		}
		settings, err := collectionSettings(config)
		if err != nil {
			continue
		}
		w := weight{len(configFiles(config)), len(settingLeaves(settings))}
		weights[name] = w
		if w.files > most.files || w.files == most.files && w.settings > most.settings {
			best, most = name, w
		}
	}
	if len(members) < 2 {
		return best, "", ""
	}
	var sameFiles, same []string
	for _, name := range slices.Sorted(maps.Keys(weights)) {
		switch {
		case name == best || weights[name].files != most.files:
		case weights[name] == most:
			same = append(same, name)
			sameFiles = append(sameFiles, name)
		default:
			sameFiles = append(sameFiles, name)
		}
	}
	n := len(members)
	switch {
	case len(same) > 0:
		return best, fmt.Sprintf("it has as many configuration files (%d) and settings (%d) as %s, the most of the %d collections here, and comes first by name", most.files, most.settings, strings.Join(same, ", "), n), "tied for the most settings, first by name"
	case len(sameFiles) == 0:
		return best, fmt.Sprintf("it has the most configuration files, such as hooks, of the %d collections here (%d), and they must include every such file the others have", n, most.files), "the most configuration files"
	case most.files == 0:
		return best, fmt.Sprintf("none of the %d collections here has configuration files such as hooks, and it has the most settings (%d)", n, most.settings), "the most settings"
	}
	return best, fmt.Sprintf("it has as many configuration files as %s (%d), the most of the %d collections here, and more settings (%d); its files must include every such file the others have", strings.Join(sameFiles, ", "), most.files, n, most.settings), "the most configuration files and settings"
}

func isCollectionFolder(dir string) bool {
	location, err := DiscoverLocation(dir)
	return err == nil && location.Collection != "" && sameCanonicalPath(location.Collection, dir)
}

type adHocFacts struct {
	secrets    string
	configured bool
	owners     map[string][]string
	remotes    map[string]string
}

func readAdHocFacts(dir string) (adHocFacts, error) {
	c, err := openAdHoc(dir)
	if err != nil {
		return adHocFacts{}, err
	}
	scope, err := ReceivingContext{Collection: c.Collection}.resolveEnvironment(false, false)
	if err != nil {
		return adHocFacts{}, err
	}
	f := adHocFacts{secrets: scope.Root, configured: c.Config.Secrets.Root != "", owners: map[string][]string{}, remotes: map[string]string{}}
	for _, r := range c.Registry.Repos {
		f.remotes[r.Name] = r.Remote
		if owner, err := c.bareFor(r.Name); err == nil {
			f.owners[r.Name] = append(f.owners[r.Name], owner)
		}
		if record, err := worktreeRecord(c.WorktreeDir(r.Name)); err == nil {
			if owner, err := recordOwner(record); err == nil {
				f.owners[r.Name] = append(f.owners[r.Name], owner)
			}
		}
	}
	return f, nil
}

func recordOwner(record string) (string, error) {
	records := filepath.Dir(record)
	owner := filepath.Dir(records)
	if info, err := os.Stat(owner); filepath.Base(records) != "worktrees" || err != nil || !info.IsDir() {
		return "", fmt.Errorf("its worktree's Git directory %s is not the record of a worktree in a Git owner", record)
	}
	return owner, nil
}

func ownerNote(c *Context, name, owner string) string {
	if repo, err := c.Repository(name); err == nil && repo.Owner == "" {
		return fmt.Sprintf("its checkout uses the owner %s, which its registry entry does not record; that owner is the one carried over", owner)
	}
	recorded, _ := c.bareFor(name)
	return fmt.Sprintf("its checkout uses the owner %s, not %s that its registry entry records; the one the checkout uses is carried over", owner, recorded)
}

func (f adHocFacts) uses(root string) bool {
	return sameCanonicalPath(f.secrets, root) || !f.configured && !fileExists(f.secrets)
}

func isStandaloneAdHoc(dir string) bool {
	location, err := DiscoverLocation(dir)
	return err == nil && location.Kind == LocationAdHoc && sameCanonicalPath(location.Collection, dir)
}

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

func inspectPromotion(source, name string, inPlace bool) (*PromotePlan, []string, error) {
	c, err := openAdHoc(source)
	if err != nil {
		return nil, nil, err
	}
	p := &PromotePlan{Source: c.Collection, Repos: []PromoteRepo{}}
	var blocking []string
	parent := filepath.Dir(c.Collection)
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	scope, err := ReceivingContext{Collection: c.Collection}.resolveEnvironment(false, false)
	if err != nil {
		return nil, nil, err
	}
	parentConfig := filepath.Join(parent, ".config")
	siblings, kept, along, inTheWay, err := promoteParentFits(parent, c.Collection)
	if err != nil {
		return nil, nil, err
	}
	if len(inTheWay) == 0 || inPlace {
		p.Layout, p.Root, p.Name, p.Collection = PromoteParent, parent, filepath.Base(c.Collection), c.Collection
		p.SharedSecrets = exists(parentConfig)
		p.Siblings, p.Kept, p.Along, p.InTheWay = siblings, kept, along, inTheWay
		p.stray = map[string]bool{}
		for _, e := range inTheWay {
			if owner, ok := strings.CutSuffix(e.Entry, ".git"); ok && filepath.Dir(owner) == ".bare" {
				p.stray[filepath.Base(owner)] = true
			}
		}
		p.KeptVersion = keptCLIVersion(parent, kept)
		if name != "" && name != p.Name {
			return nil, nil, fmt.Errorf("the collection keeps its folder %s when its parent becomes the project root; --collection applies only when it moves one level down", p.Name)
		}
	} else {
		p.InTheWay = inTheWay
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
	if p.Layout == PromoteMoveDown && exists(filepath.Join(p.Root, ".bare")) {
		blocking = append(blocking, fmt.Sprintf("%s already exists in the collection; promotion makes the project's owners there", filepath.Join(p.Root, ".bare")))
	}
	if exists(filepath.Join(p.Root, promoteStaging)) {
		blocking = append(blocking, fmt.Sprintf("%s exists without a promotion journal this version can read; move it aside first", filepath.Join(p.Root, promoteStaging)))
	}
	if exists(filepath.Join(c.Collection, adoptStaging)) {
		blocking = append(blocking, fmt.Sprintf("%s exists in the collection; move it aside first", adoptStaging))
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
		blocking = append(blocking, fmt.Sprintf("its [secrets].root names %s inside the collection, which moves with the promotion; remove the setting to use the default .config, or point it outside the collection first", scope.Root))
	}
	if c.Config.Secrets.Root == "" && p.Layout == PromoteParent {
		if exists(newSecrets) && !p.SharedSecrets {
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
	p.sourceSecrets, p.projectSecrets = scope.Root, newSecrets
	for _, r := range c.Registry.Repos {
		repo := PromoteRepo{Name: r.Name, Remote: r.Remote, DefaultRef: r.DefaultRef, Owner: filepath.Join(p.Root, ".bare", r.Name+".git")}
		if from, err := c.bareFor(r.Name); err == nil {
			if info, err := os.Stat(from); err == nil && info.IsDir() {
				repo.From = from
			}
		}
		repo.Along = p.Layout == PromoteParent && exists(repo.Owner) && !p.stray[r.Name]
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
			owner, err := recordOwner(record)
			if err != nil {
				blocking = append(blocking, r.Name+": "+err.Error())
				continue
			}
			if repo.From == "" || !sameCanonicalPath(owner, repo.From) {
				repo.From, repo.Note = owner, ownerNote(c, r.Name, owner)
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
		if repo.From != "" && !sameCanonicalPath(repo.From, repo.Owner) {
			blocking = append(blocking, promoteRepoBlockers(r.Name, repo.From, recordPath(repo))...)
			if records, err := os.ReadDir(filepath.Join(repo.From, "worktrees")); err == nil {
				for _, e := range records {
					if e.Name() != repo.Record {
						repo.Others++
					}
				}
			}
			if bare, _ := gitOutput("--git-dir="+repo.From, "rev-parse", "--is-bare-repository"); bare != "true" {
				repo.Others++
			}
		}
		p.Repos = append(p.Repos, repo)
	}
	if p.Layout == PromoteParent && (len(p.Siblings) > 0 || len(p.Along) > 0) {
		t, conflicts, err := promotedJoinTarget(p, c, scope)
		if err != nil {
			return nil, nil, err
		}
		blocking = append(blocking, conflicts...)
		for _, sibling := range p.Siblings {
			jp, b, err := inspectJoin(filepath.Join(parent, sibling), t)
			if err != nil {
				blocking = append(blocking, fmt.Sprintf("%s: %v", sibling, err))
				continue
			}
			blocking = append(blocking, b...)
			p.joins = append(p.joins, jp)
		}
	}
	return p, blocking, nil
}

func promotedJoinTarget(p *PromotePlan, c *Context, scope ResolvedScope) (*joinTarget, []string, error) {
	t := &joinTarget{root: p.Root, config: c.Harness, repos: map[string]Repo{}, owners: map[string]*plannedOwner{}, stray: p.stray}
	if err := t.readSettings(p.Name); err != nil {
		return nil, nil, err
	}
	for _, r := range c.Registry.Repos {
		t.repos[r.Name] = r
	}
	own := withinPath(c.Collection, scope.Root)
	t.secrets = filepath.Join(p.Root, ".config")
	if !own {
		t.secrets = scope.Root
	}
	var err error
	if t.files, _, err = secretFiles(t.secrets); err != nil {
		return nil, nil, err
	}
	var blocking []string
	if own && !sameCanonicalPath(scope.Root, t.secrets) {
		blocking = append(blocking, t.addSecrets(p.Name, scope.Root)...)
	}
	for _, r := range p.Repos {
		if r.From == "" {
			continue
		}
		repo := JoinRepo{Name: r.Name, Remote: r.Remote, From: r.From, Owner: r.Owner, Worktree: r.Worktree, Record: r.Record, Linked: sameCanonicalPath(r.From, r.Owner), Branch: r.Branch, Head: r.Head}
		blocking = append(blocking, t.land(p.Name, &repo)...)
	}
	return t, blocking, nil
}

func recordPath(r PromoteRepo) string {
	if r.Record == "" {
		return ""
	}
	return filepath.Join(r.From, "worktrees", r.Record)
}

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
	source := plan.Collection
	if plan.Place == InitAdHocFolder {
		if opt.Collection != "" {
			return errors.New("--collection does not apply here: promoting from the folder keeps every collection where it is, under its own name")
		}
		source = filepath.Join(plan.Directory, AdHocCollectionsIn(plan.Directory)[0])
	}
	folder := plan.Place == InitAdHocFolder
	p, blocking, err := inspectGroup(source, opt.Collection, folder)
	if err != nil {
		return err
	}
	if p.Layout == PromoteMoveDown {
		if group, groupBlocking, err := inspectGroup(source, "", true); err == nil && len(group.Siblings) > 0 {
			p.GroupBlocking = groupBlocking
		}
	}
	p.roots = []string{p.projectSecrets, p.sourceSecrets}
	for _, jp := range p.joins {
		p.roots = append(p.roots, jp.secretsWas)
	}
	if err := checkInheritedRoots(p.roots); err != nil {
		blocking = append(blocking, err.Error())
	}
	plan.Promote = p
	if p.Layout == PromoteParent {
		pin, err := checkRootPin(p.Root)
		if err != nil {
			blocking = append(blocking, err.Error())
		}
		plan.RootPin = pin
	}
	if folder && len(p.InTheWay) > 0 {
		for _, e := range p.InTheWay {
			plan.Blocking = append(plan.Blocking, e.Entry+": "+e.Detail)
		}
		plan.Blocking = append(plan.Blocking, blocking...)
		return fmt.Errorf("the collections here cannot be promoted in place: %s. Nothing was changed", strings.Join(plan.Blocking, "; "))
	}
	if len(blocking) > 0 {
		plan.Blocking = blocking
		return fmt.Errorf("this collection cannot be promoted: %s. Nothing was changed", strings.Join(blocking, "; "))
	}
	plan.Directory, plan.Target, plan.Joins = p.Root, p.Collection, p.joins
	p.Summary = summarizePromotion(p)
	promoteSteps(plan, p)
	return nil
}

func inspectGroup(source, name string, inPlace bool) (*PromotePlan, []string, error) {
	p, blocking, err := inspectPromotion(source, name, inPlace)
	if err != nil || p.Layout != PromoteParent {
		return p, blocking, err
	}
	richest, reason, why := groupSource(p.Root, append([]string{p.Name}, p.Siblings...))
	if richest != p.Name {
		if p, blocking, err = inspectPromotion(filepath.Join(p.Root, richest), "", inPlace); err != nil {
			return nil, nil, err
		}
	}
	p.ConfigReason, p.configWhy = reason, why
	return p, blocking, nil
}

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
		repo := PromoteRepo{Name: r.Name, Remote: r.Remote, From: r.From, Owner: filepath.Join(root, ".bare", r.Name+".git"), Record: r.Record, Head: r.Head, Along: r.Along}
		if r.Worktree != "" {
			repo.Worktree = filepath.Join(p.Collection, r.Worktree)
		}
		if head, err := gitref.Parse(r.Head); err == nil && head.IsLocalBranch() {
			repo.Branch = head.Branch()
		}
		p.Repos = append(p.Repos, repo)
	}
	plan.Promote, plan.Directory, plan.Target = p, root, p.Collection
	p.roots = journalRoots(root, j)
	if err := checkInheritedRoots(p.roots); err != nil {
		plan.Blocking = []string{err.Error()}
		return fmt.Errorf("the promotion cannot be completed: %w. Nothing was changed", err)
	}
	if p.Layout == PromoteParent {
		pin, err := checkRootPin(root)
		plan.RootPin = pin
		if err != nil {
			plan.Blocking = []string{err.Error()}
			return fmt.Errorf("the promotion cannot be completed: %w. Nothing was changed", err)
		}
		for _, name := range joinableCollections(root) {
			if collection := filepath.Join(root, name); !sameCanonicalPath(collection, p.Collection) {
				plan.Joins = append(plan.Joins, &JoinPlan{Root: root, Collection: collection, Name: name, Pending: true})
			}
		}
	}
	promoteSteps(plan, p)
	return nil
}

func promoteSteps(plan *InitPlan, p *PromotePlan) {
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	var steps []InitStep
	switch p.Layout {
	case PromoteParent:
		steps = append(steps, InitStep{Action: "keep", Path: p.Collection, Detail: "the collection stays where it is; its parent folder becomes the project root"})
		for _, a := range p.Along {
			steps = append(steps, InitStep{Action: "keep", Path: filepath.Join(p.Root, a.Entry), Detail: a.Detail})
		}
		steps = append(steps, rootPinSteps(plan)...)
		for _, k := range p.Kept {
			if plan.RootPin.Outdated() != "" && k == plan.RootPin.File {
				continue
			}
			detail := "left as it is"
			switch pin := plan.RootPin; {
			case pin != nil && slices.Contains(pin.Shadowed, k):
				detail = fmt.Sprintf("left as it is; it names %s too, but mise prefers %s", branding.Name(), pin.File)
			case p.KeptVersion != "":
				detail = fmt.Sprintf("left as it is; it selects %s %s, which the project's collections reuse instead of a second pin", branding.Name(), p.KeptVersion)
			}
			steps = append(steps, InitStep{Action: "keep", Path: filepath.Join(p.Root, k), Detail: detail})
		}
	case PromoteMoveDown:
		steps = append(steps, InitStep{Action: "move", Path: p.Collection, Detail: fmt.Sprintf("everything in the collection moves one level down into %s/, by renaming, not copying; %s becomes the project root", p.Name, p.Root), Done: exists(filepath.Join(p.Collection, p.Config)) || exists(filepath.Join(p.Collection, CollectionDescriptorFile))})
	}
	taken := map[string]bool{}
	for _, r := range p.Repos {
		if r.Note != "" {
			steps = append(steps, InitStep{Action: "note", Path: r.Worktree, Detail: r.Note})
		}
		if r.From != "" {
			taken[ownerSourceKey(r.Owner, r.From)] = true
		}
		switch {
		case r.From == "" && !r.Along:
			steps = append(steps, InitStep{Action: "later", Path: r.Owner, Detail: "no owner yet: the project clones it from " + r.Remote + " the first time a collection uses it"})
			continue
		case r.From == "" || sameCanonicalPath(r.From, r.Owner):
			continue
		case r.Along:
			steps = append(steps, InitStep{Action: "merge", Path: r.Owner, Detail: fmt.Sprintf("the branches, tags, stashes and objects of %s that the owner taken along lacks, without fetching; a branch only moves forward, and %s stays as it is", r.From, r.From)})
		default:
			keep := "it stays as it is"
			if r.Others > 0 {
				keep = fmt.Sprintf("it stays as it is for its %d other worktrees", r.Others)
			}
			steps = append(steps, InitStep{Action: "clone", Path: r.Owner, Detail: fmt.Sprintf("a local mirror of %s: every branch, tag, stash and reflog, its branch upstreams and other Git configuration and its hooks, without fetching; %s", r.From, keep), Done: exists(r.Owner)})
		}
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
	detail := fmt.Sprintf("the collection's registry, settings and hooks from %s become the project's; nothing is re-asked", p.Config)
	if p.ConfigReason != "" {
		detail = fmt.Sprintf("%s's registry, settings and hooks from %s become the project's, because %s; settings of the others that it lacks are merged in, and nothing is re-asked", p.Name, p.Config, p.ConfigReason)
	}
	steps = append(steps, InitStep{Action: "move", Path: config, Detail: detail, Done: exists(filepath.Join(config, "repos.yml"))})
	steps = append(steps, promoteConfigSteps(p, config)...)
	if p.Layout == PromoteParent && p.Secrets && p.SharedSecrets {
		steps = append(steps, InitStep{Action: "merge", Path: filepath.Join(p.Root, ".config"), Detail: "the collection's secrets join the shared folder, which becomes the project's secrets root; identical ones are skipped, links in its worktrees follow, and its own secrets root is removed"})
	} else if p.Layout == PromoteParent && p.Secrets {
		steps = append(steps, InitStep{Action: "move", Path: filepath.Join(p.Root, ".config"), Detail: "the collection's secrets root becomes the project's; links in its worktrees follow", Done: exists(filepath.Join(p.Root, ".config"))})
	} else if p.Secrets {
		steps = append(steps, InitStep{Action: "keep", Path: filepath.Join(p.Root, ".config"), Detail: "the collection's secrets root stays where it is as the project's"})
	} else if p.SharedSecrets {
		steps = append(steps, InitStep{Action: "keep", Path: filepath.Join(p.Root, ".config"), Detail: "the existing folder becomes the project's secrets root; the collection's links follow it"})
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
	plan.Steps = append(steps, joinSteps(plan.Joins, taken)...)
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
	if hint := p.RefreshHint(); hint != "" {
		next = append(next, hint)
	}
	plan.Next = next
}

func applyPromote(plan InitPlan) error {
	p := plan.Promote
	if p == nil {
		return errors.New("no promotion planned")
	}
	root := p.Root
	pinWrite, err := prepareRootPin(root, plan.RootPin)
	if err != nil {
		return err
	}
	j, err := readPromoteJournal(root)
	if errors.Is(err, fs.ErrNotExist) {
		if j, err = startPromotion(plan); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := pinWrite.write(); err != nil {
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
	current := func(r promoteJournalRepo) string {
		if j.Layout == string(PromoteMoveDown) && !j.Staged {
			return filepath.Join(j.Source, r.Worktree)
		}
		return filepath.Join(collection, r.Worktree)
	}

	for i := range j.Repos {
		r := &j.Repos[i]
		if r.Cloned || r.From == "" && !r.Along {
			continue
		}
		owner := filepath.Join(root, ".bare", r.Name+".git")
		if r.Along {
			if err := adoptOwnerAlong(r.From, owner, r.Remote); err != nil {
				return fmt.Errorf("%s: %w", r.Name, err)
			}
			r.Cloned = true
			if err := writePromoteJournal(root, j); err != nil {
				return err
			}
			if err := promoteCheckpoint("owner"); err != nil {
				return err
			}
			continue
		}
		if r.Record != "" {
			if err := os.RemoveAll(owner); err != nil {
				return err
			}
			if _, r.Refs, r.Stash, err = adoptFingerprint(current(*r), true); err != nil {
				return fmt.Errorf("%s: %w", r.Name, err)
			}
			if err := writePromoteJournal(root, j); err != nil {
				return err
			}
			if err := promoteCheckpoint("baseline"); err != nil {
				return err
			}
		}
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
	if !j.Linked {
		for _, r := range j.Repos {
			owner := filepath.Join(root, ".bare", r.Name+".git")
			if r.Record == "" || sameCanonicalPath(r.From, owner) {
				continue
			}
			if err := relinkWorktree(r.From, owner, r.Record, r.newRecord(), current(r), filepath.Join(collection, r.Worktree)); err != nil {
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
	config := filepath.Join(root, ".taba", "config")
	from := filepath.Join(collection, filepath.FromSlash(j.Config))
	if exists(from) && !(exists(config) && onlyBackups(from)) {
		if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
			return err
		}
		if err := move(from, config); err != nil {
			return err
		}
	}
	if err := leaveBackupsBehind(config, from); err != nil {
		return err
	}
	if err := adoptTabaConfigName(config); err != nil {
		return err
	}
	if err := rewritePromotedRegistry(config); err != nil {
		return err
	}
	if err := promoteCheckpoint("config"); err != nil {
		return err
	}
	newSecrets := filepath.Join(root, ".config")
	if j.Layout == string(PromoteParent) && j.OldSecrets != "" && !sameCanonicalPath(j.OldSecrets, newSecrets) {
		merging := exists(j.OldSecrets) && exists(newSecrets)
		if merging {
			if err := mergeSecretRoot(j.OldSecrets, newSecrets); err != nil {
				return err
			}
		} else if exists(j.OldSecrets) {
			if err := move(j.OldSecrets, newSecrets); err != nil {
				return err
			}
		}
		worktrees := map[string]string{}
		for _, r := range j.Repos {
			if r.Worktree != "" {
				worktrees[r.Name] = filepath.Join(collection, r.Worktree)
			}
		}
		if err := followSecretLinks(worktrees, j.OldSecrets, newSecrets); err != nil {
			return err
		}
		if merging {
			if err := removeMergedSecrets(j.OldSecrets, newSecrets); err != nil {
				return err
			}
		}
	}
	if err := promoteCheckpoint("secrets"); err != nil {
		return err
	}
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
	if !j.Verified {
		for _, r := range j.Repos {
			if r.Record == "" {
				continue
			}
			worktree := filepath.Join(collection, r.Worktree)
			verify := verifyAdoption(worktree, &adoptJournal{Head: r.Head, Status: r.Status, Refs: r.Refs, Stash: r.Stash}, true)
			if r.Along {
				verify = verifyJoined(collection, filepath.Join(root, ".bare", r.Name+".git"), joinJournalRepo{Name: r.Name, From: r.From, Worktree: r.Worktree, Record: r.Record, Head: r.Head, Status: r.Status, Refs: r.RefList, Stash: r.Stashes})
			}
			if err := verify; err != nil {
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
	if _, err := joinAllSettings(root, plan.Joins); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(collection, ".env.collection")); err != nil && !os.IsNotExist(err) {
		return err
	}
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
	var refused *SecretRefusalError
	if err := deferSecretRefusal(c.prepareCollection(worktrees), &refused); err != nil {
		return JoinSecretRefusal(err, refused)
	}
	if err := os.Remove(filepath.Join(staging, promoteJournalFile)); err != nil {
		return JoinSecretRefusal(err, refused)
	}
	if err := os.Remove(staging); err != nil {
		return JoinSecretRefusal(fmt.Errorf("%s is not empty after the promotion; check what is left in it: %w", staging, err), refused)
	}
	return refusalError(refused)
}

func startPromotion(plan InitPlan) (*promoteJournal, error) {
	p := plan.Promote
	fresh, blocking, err := inspectPromotion(p.Source, p.Name, false)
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
	j := &promoteJournal{Version: 1, Layout: string(p.Layout), Source: p.Source, Name: p.Name, Config: p.Config, Roots: p.roots, Repos: []promoteJournalRepo{}}
	if withinPath(p.Source, scope.Root) {
		j.OldSecrets = scope.Root
	}
	for i, r := range fresh.Repos {
		if r.Name != p.Repos[i].Name || r.Head != p.Repos[i].Head || r.From != p.Repos[i].From {
			return nil, fmt.Errorf("%s changed since the plan was made; nothing was changed, rerun to plan again", r.Name)
		}
		jr := promoteJournalRepo{Name: r.Name, Remote: r.Remote, From: r.From, Record: r.Record, Head: r.Head, Along: r.Along}
		if r.Record != "" {
			jr.Worktree = filepath.Base(r.Worktree)
			if jr.Status, jr.Refs, jr.Stash, err = adoptFingerprint(filepath.Join(p.Source, jr.Worktree), true); err != nil {
				return nil, err
			}
		}
		if r.Along && r.From != "" {
			if jr.RefList, err = ownerRefs(r.From); err != nil {
				return nil, err
			}
			stash, err := stashEntries(r.From)
			if err != nil {
				return nil, err
			}
			for _, s := range stash {
				jr.Stashes = append(jr.Stashes, s.sha)
			}
			if r.Record != "" && !sameCanonicalPath(r.From, r.Owner) {
				jr.NewRecord = freeRecordName(func(id string) bool { return fileExists(filepath.Join(r.Owner, "worktrees", id)) }, r.Record)
			}
		}
		j.Repos = append(j.Repos, jr)
	}
	if p.Layout == PromoteMoveDown {
		entries, err := os.ReadDir(p.Root)
		if err != nil {
			return nil, err
		}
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

func (r promoteJournalRepo) newRecord() string {
	if r.NewRecord != "" {
		return r.NewRecord
	}
	return r.Record
}

func adoptOwnerAlong(from, owner, remote string) error {
	if from != "" && !sameCanonicalPath(from, owner) {
		if err := mergeOwner(from, owner); err != nil {
			return err
		}
	}
	if err := projectOwnerFetch(owner, remote); err != nil {
		return err
	}
	_, err := gitOutput("--git-dir="+owner, "remote", "set-url", "origin", remote)
	return err
}

func projectOwnerFetch(owner, remote string) error {
	_, _ = gitOutput("--git-dir="+owner, "config", "--unset-all", "remote.origin.mirror")
	if _, err := gitOutput("--git-dir="+owner, "remote", "get-url", "origin"); err != nil {
		if _, err := gitOutput("--git-dir="+owner, "remote", "add", "origin", remote); err != nil {
			return err
		}
	}
	_, err := gitOutput("--git-dir="+owner, "config", "--replace-all", "remote.origin.fetch", gitref.RemoteBranch("origin", "*").FetchSpec())
	return err
}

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

func copyOwnerConfig(from, owner string) error {
	keys, values, err := ownerConfig(from)
	if err != nil {
		return err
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

func ownerConfig(from string) (keys []string, values map[string][]string, err error) {
	out, err := exec.Command("git", "--git-dir="+from, "config", "--local", "--list", "-z").Output()
	if err != nil {
		return nil, nil, fmt.Errorf("read the Git configuration of %s: %w", from, err)
	}
	values = map[string][]string{}
	for _, entry := range strings.Split(string(out), "\x00") {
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
	return keys, values, nil
}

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

func relinkWorktree(from, owner, id, newID, worktree, future string) error {
	oldRecord := filepath.Join(from, "worktrees", id)
	record := filepath.Join(owner, "worktrees", newID)
	if sameCanonicalPath(oldRecord, record) {
		return nil
	}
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

func followSecretLinks(worktrees map[string]string, oldRoot, newRoot string) error {
	for _, name := range slices.Sorted(maps.Keys(worktrees)) {
		source, worktree := filepath.Join(newRoot, name), worktrees[name]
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
			if err != nil || target != filepath.Join(oldRoot, name, rel) {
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

func presentVersionFiles(dir string) []string {
	var present []string
	for _, name := range versionManagerFiles {
		if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			present = append(present, name)
		}
	}
	return present
}

func withoutStaleRoots(olds ...string) (restore func()) {
	saved := map[string]string{}
	for _, name := range rootAliases {
		if value, ok := os.LookupEnv(name); ok && value != "" && slices.ContainsFunc(olds, func(old string) bool { return old != "" && sameCanonicalPath(value, old) }) {
			saved[name] = value
			os.Unsetenv(name)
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
	if target := filepath.Join(plan.Promote.Root, name); plan.Promote.Layout == PromoteParent {
		if _, err := os.Lstat(target); err == nil {
			return plan, NewResult{}, nil, fmt.Errorf("%s already exists; choose another name for the new collection. Nothing was changed", target)
		}
	}
	var refused *SecretRefusalError
	applied, err := ApplyInit(plan)
	if err := deferSecretRefusal(err, &refused); err != nil {
		return applied, NewResult{}, nil, JoinSecretRefusal(err, refused)
	}
	restore := withoutStaleRoots(plan.Promote.roots...)
	defer restore()
	result, creating, err := NewCollectionInLocalProject(plan.Promote.Root, opt)
	if err := deferSecretRefusal(err, &refused); err != nil {
		return applied, result, creating, JoinSecretRefusal(fmt.Errorf("the collection is promoted into the project at %s, but %s was not created: %w", plan.Promote.Root, name, err), refused)
	}
	return applied, result, creating, refusalError(refused)
}
