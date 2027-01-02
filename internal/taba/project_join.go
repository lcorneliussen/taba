package taba

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/envcompat"
	"taba.sh/taba/internal/gitref"
)

const joinStaging = ".taba-joining"

var joinCheckpoint = func(step string) error { return nil }

type JoinPlan struct {
	Root       string     `json:"root"`
	Collection string     `json:"collection"`
	Name       string     `json:"name"`
	Config     string     `json:"config"`
	Secrets    string     `json:"secrets,omitempty"`
	OwnSecrets bool       `json:"own_secrets,omitempty"`
	Repos      []JoinRepo `json:"repos"`
	Settings   []Setting  `json:"settings,omitempty"`
	Resumed    bool       `json:"resumed,omitempty"`
	Pending    bool       `json:"pending,omitempty"`
	secretsWas string
}

type Setting struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type JoinRepo struct {
	Name     string `json:"name"`
	Remote   string `json:"remote"`
	From     string `json:"from,omitempty"`
	Owner    string `json:"owner"`
	Added    bool   `json:"added,omitempty"`
	Mirror   bool   `json:"mirror,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Record   string `json:"record,omitempty"`
	Linked   bool   `json:"linked,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Head     string `json:"head,omitempty"`
	Changes  int    `json:"changes,omitempty"`
	Note     string `json:"note,omitempty"`
}

type joinJournal struct {
	Version    int               `json:"version"`
	Root       string            `json:"root"`
	Config     string            `json:"config"`
	Secrets    string            `json:"secrets,omitempty"`
	OwnSecrets bool              `json:"own_secrets,omitempty"`
	Repos      []joinJournalRepo `json:"repos"`
	Registered bool              `json:"registered,omitempty"`
	Linked     bool              `json:"linked,omitempty"`
	Verified   bool              `json:"verified,omitempty"`
}

type joinJournalRepo struct {
	Name      string            `json:"name"`
	Remote    string            `json:"remote"`
	From      string            `json:"from,omitempty"`
	Worktree  string            `json:"worktree,omitempty"`
	Record    string            `json:"record,omitempty"`
	NewRecord string            `json:"new_record,omitempty"`
	Linked    bool              `json:"linked,omitempty"`
	Head      string            `json:"head,omitempty"`
	Status    string            `json:"status,omitempty"`
	Refs      map[string]string `json:"refs,omitempty"`
	Stash     []string          `json:"stash,omitempty"`
	Merged    bool              `json:"merged,omitempty"`
}

func validConfigFolder(rel string) bool {
	return rel == AdHocConfigDir || rel == ".taba/config"
}

func readJoinJournal(collection string) (*joinJournal, error) {
	data, err := os.ReadFile(filepath.Join(collection, joinStaging, promoteJournalFile))
	if err != nil {
		return nil, err
	}
	var j joinJournal
	invalid := fmt.Errorf("%s holds no join journal this version can read; move it aside to start over", filepath.Join(collection, joinStaging))
	if err := json.Unmarshal(data, &j); err != nil || j.Version != 1 || !filepath.IsAbs(j.Root) || !sameCanonicalPath(filepath.Dir(collection), j.Root) || !validConfigFolder(j.Config) {
		return nil, invalid
	}
	for _, r := range j.Repos {
		if !validRepoName.MatchString(r.Name) || strings.ContainsAny(r.Worktree+r.Record+r.NewRecord, `/\`) || r.Record != "" && (r.Worktree == "" || r.From == "") {
			return nil, invalid
		}
	}
	return &j, nil
}

func writeJoinJournal(collection string, j *joinJournal) error {
	data, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(collection, joinStaging, promoteJournalFile), string(data)+"\n")
}

func journalRoot(dir, staging string) string {
	for candidate := dir; ; candidate = filepath.Dir(candidate) {
		if _, err := os.Lstat(filepath.Join(candidate, staging, promoteJournalFile)); err == nil {
			return candidate
		}
		if filepath.Dir(candidate) == candidate {
			return ""
		}
	}
}

func resumableJoin(plan *InitPlan) bool {
	collection := journalRoot(plan.Directory, joinStaging)
	if collection == "" {
		return false
	}
	j, err := readJoinJournal(collection)
	if err != nil {
		return false
	}
	plan.Location, plan.Place, plan.Resumed = LocationAdHoc, InitAdHocCollection, true
	plan.Project, plan.Blocking, plan.Next = nil, nil, nil
	plan.Collection = collection
	plan.Reason = "completing an earlier join of " + filepath.Base(collection) + " to the project at " + j.Root
	plan.Options = []InitOption{{Choice: InitJoin, Flag: "--join", Label: "Complete joining this collection to the project", Default: true}}
	return true
}

func localProjectRoot(dir string) (string, bool) {
	location, err := DiscoverLocation(dir)
	if err != nil || location.Kind != LocationProject || location.Project == nil || location.Project.Mode != "local" || !sameCanonicalPath(location.Project.Root, dir) {
		return "", false
	}
	return location.Project.Root, true
}

func AdHocCollectionsIn(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var found []string
	for _, entry := range entries {
		if entry.IsDir() && isStandaloneAdHoc(filepath.Join(dir, entry.Name())) {
			found = append(found, entry.Name())
		}
	}
	return found
}

func joinableCollections(root string) []string {
	var found []string
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		path := filepath.Join(root, entry.Name())
		if !entry.IsDir() {
			continue
		}
		if _, err := readJoinJournal(path); err == nil || isStandaloneAdHoc(path) {
			found = append(found, entry.Name())
		}
	}
	return found
}

type ownerRef struct{ sha, owner string }

type plannedOwner struct {
	refs     map[string]ownerRef
	sources  []string
	branches map[string]string
	hooks    map[string]string
	records  map[string]bool
}

type joinTarget struct {
	root, config, secrets string
	settings              map[string]any
	settingFrom           map[string]string
	settingFiles          map[string]string
	repos                 map[string]Repo
	owners                map[string]*plannedOwner
	stray                 map[string]bool
	files                 map[string]string
}

func (t *joinTarget) readSettings(label string) error {
	settings, err := collectionSettings(t.config)
	if err != nil {
		return err
	}
	t.settings, t.settingFrom, t.settingFiles = settings, map[string]string{}, map[string]string{label: mustConfigInput(t.config)}
	for _, leaf := range settingLeaves(settings) {
		t.settingFrom[settingKey(leaf.path)] = label
	}
	return nil
}

func settingSource(from map[string]string, key string) string {
	if source, ok := from[key]; ok {
		return source
	}
	for _, leaf := range slices.Sorted(maps.Keys(from)) {
		if strings.HasPrefix(leaf, key+".") {
			return from[leaf]
		}
	}
	return ""
}

func (t *joinTarget) addSettings(member, config string) (merged []Setting, blocking []string, err error) {
	own, err := collectionSettings(config)
	if err != nil {
		return nil, nil, err
	}
	t.settingFiles[member] = mustConfigInput(config)
	for _, leaf := range settingLeaves(own) {
		key, value := settingKey(leaf.path), settingValue(leaf.value)
		at, have, added := insertSetting(t.settings, leaf.path, leaf.value)
		switch {
		case added:
			t.settingFrom[key] = member
			merged = append(merged, Setting{Key: key, Value: value})
		case at != nil:
			other := settingSource(t.settingFrom, settingKey(at))
			blocking = append(blocking, fmt.Sprintf("%s: its setting %s = %s conflicts with %s = %s from %s; make them the same in %s and %s, or remove it from one of them", member, key, value, settingKey(at), describeSetting(have), other, t.settingFiles[member], t.settingFiles[other]))
		}
	}
	return merged, blocking, nil
}

func ownerRefs(owner string) (map[string]string, error) {
	out, err := gitOutput("--git-dir="+owner, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads", "refs/tags")
	if err != nil {
		return nil, fmt.Errorf("read the refs of %s: %w", owner, err)
	}
	refs := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if sha, name, ok := strings.Cut(line, " "); ok {
			refs[name] = sha
		}
	}
	return refs, nil
}

type stashEntry struct{ sha, message string }

func stashEntries(owner string) ([]stashEntry, error) {
	if _, err := gitOutput("--git-dir="+owner, "rev-parse", "--verify", "--quiet", "refs/stash"); err != nil {
		return nil, nil
	}
	out, err := gitOutput("--git-dir="+owner, "log", "-g", "--format=%H%x00%gs", "refs/stash")
	if err != nil {
		return nil, fmt.Errorf("read the stashes of %s: %w", owner, err)
	}
	var entries []stashEntry
	for _, line := range strings.Split(out, "\n") {
		if sha, message, ok := strings.Cut(line, "\x00"); ok {
			entries = append(entries, stashEntry{sha, message})
		}
	}
	return entries, nil
}

func ownerHooks(owner string) map[string]string {
	hooks := map[string]string{}
	entries, _ := os.ReadDir(filepath.Join(owner, "hooks"))
	for _, e := range entries {
		if e.Type().IsRegular() && !strings.HasSuffix(e.Name(), ".sample") {
			hooks[e.Name()] = filepath.Join(owner, "hooks", e.Name())
		}
	}
	return hooks
}

func readPlannedOwner(owner string, worktrees bool) (*plannedOwner, error) {
	refs, err := ownerRefs(owner)
	if err != nil {
		return nil, err
	}
	o := &plannedOwner{refs: map[string]ownerRef{}, sources: []string{owner}, branches: map[string]string{}, hooks: ownerHooks(owner), records: map[string]bool{}}
	for name, sha := range refs {
		o.refs[name] = ownerRef{sha, owner}
	}
	if !worktrees {
		return o, nil
	}
	records, _ := os.ReadDir(filepath.Join(owner, "worktrees"))
	for _, e := range records {
		o.records[e.Name()] = true
		head, err := os.ReadFile(filepath.Join(owner, "worktrees", e.Name(), "HEAD"))
		if err != nil {
			continue
		}
		if ref, ok := strings.CutPrefix(strings.TrimSpace(string(head)), "ref: "); ok {
			if gitdir, err := os.ReadFile(filepath.Join(owner, "worktrees", e.Name(), "gitdir")); err == nil {
				o.branches[ref] = filepath.Dir(strings.TrimSpace(string(gitdir)))
			}
		}
	}
	return o, nil
}

func isAncestorIn(owner, ancestor, descendant string) bool {
	_, err := gitOutput("--git-dir="+owner, "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil
}

func landRef(name string, have, want ownerRef) (update, conflict bool) {
	switch {
	case have.sha == "":
		return true, false
	case have.sha == want.sha:
		return false, false
	case !isBranchRef(name):
		return false, true
	case isAncestorIn(want.owner, have.sha, want.sha):
		return true, false
	case isAncestorIn(have.owner, want.sha, have.sha):
		return false, false
	}
	return false, true
}

func isBranchRef(name string) bool {
	ref, err := gitref.Parse(name)
	return err == nil && ref.IsLocalBranch()
}

func refLabel(name string) string {
	ref, err := gitref.Parse(name)
	switch {
	case err != nil:
		return name
	case ref.IsLocalBranch():
		return "branch " + ref.Branch()
	}
	return "tag " + ref.Short()
}

func abbrev(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func freeRecordName(taken func(string) bool, id string) string {
	name := id
	for n := 1; taken(name); n++ {
		name = fmt.Sprintf("%s%d", id, n)
	}
	return name
}

func sameCanonicalIn(paths []string, path string) bool {
	return slices.ContainsFunc(paths, func(p string) bool { return sameCanonicalPath(p, path) })
}

func (t *joinTarget) land(member string, r *JoinRepo) []string {
	var blocking []string
	block := func(format string, args ...any) {
		blocking = append(blocking, fmt.Sprintf("%s: %s: ", member, r.Name)+fmt.Sprintf(format, args...))
	}
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	o := t.owners[r.Name]
	if o == nil {
		var err error
		if exists(r.Owner) && !t.stray[r.Name] {
			o, err = readPlannedOwner(r.Owner, true)
		} else {
			o, err = readPlannedOwner(r.From, false)
			r.Mirror = true
		}
		if err != nil {
			block("%v", err)
			return blocking
		}
		t.owners[r.Name] = o
	}
	fromRefs, err := ownerRefs(r.From)
	if err != nil {
		block("%v", err)
		return blocking
	}
	if !sameCanonicalIn(o.sources, r.From) {
		for _, name := range slices.Sorted(maps.Keys(fromRefs)) {
			want, have := ownerRef{fromRefs[name], r.From}, o.refs[name]
			update, conflict := landRef(name, have, want)
			switch {
			case conflict:
				block("%s is %s in %s and %s in the project's owner, and neither contains the other; rename or remove one of them first", refLabel(name), abbrev(want.sha), r.From, abbrev(have.sha))
			case update && have.sha != "" && o.branches[name] != "" && !sameCanonicalPath(o.branches[name], r.Worktree):
				block("%s is further along in %s than in the project's owner, but it is checked out in %s, which would change under it; switch that worktree to another branch first", refLabel(name), r.From, o.branches[name])
			case update:
				o.refs[name] = want
			}
		}
		for _, hook := range slices.Sorted(maps.Keys(ownerHooks(r.From))) {
			path := filepath.Join(r.From, "hooks", hook)
			if have, ok := o.hooks[hook]; ok && !sameSecret(have, path) {
				block("its owner's %s hook differs from the project owner's %s; make them the same first", hook, have)
			} else if !ok {
				o.hooks[hook] = path
			}
		}
		o.sources = append(o.sources, r.From)
	}
	if r.Record == "" {
		return blocking
	}
	if head, err := gitref.Parse(r.Head); err == nil && head.IsLocalBranch() {
		switch {
		case o.branches[r.Head] != "" && !sameCanonicalPath(o.branches[r.Head], r.Worktree):
			block("branch %s is checked out both in %s and in %s; switch one of them to another branch first", r.Branch, r.Worktree, o.branches[r.Head])
		case o.refs[r.Head].sha != "" && o.refs[r.Head].sha != fromRefs[r.Head]:
			block("branch %s is further along in the project's owner than in %s, which has it checked out; it would change under the worktree", r.Branch, r.Worktree)
		default:
			o.branches[r.Head] = r.Worktree
		}
	}
	if !r.Linked {
		o.records[freeRecordName(func(id string) bool { return o.records[id] }, r.Record)] = true
	}
	return blocking
}

func collectionSettings(config string) (map[string]any, error) {
	path, err := configInput(config)
	if err != nil {
		return nil, err
	}
	doc := map[string]any{}
	if _, err := toml.DecodeFile(path, &doc); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	delete(doc, "secrets")
	return doc, nil
}

type settingLeaf struct {
	path  []string
	value any
}

func settingLeaves(doc map[string]any) []settingLeaf {
	var leaves []settingLeaf
	var walk func(path []string, value any)
	walk = func(path []string, value any) {
		if table, ok := value.(map[string]any); ok {
			for _, key := range slices.Sorted(maps.Keys(table)) {
				walk(append(slices.Clip(path), key), table[key])
			}
			return
		}
		leaves = append(leaves, settingLeaf{path, value})
	}
	walk(nil, doc)
	return leaves
}

var bareSettingKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func settingKey(path []string) string {
	parts := make([]string, len(path))
	for i, part := range path {
		parts[i] = part
		if !bareSettingKey.MatchString(part) {
			parts[i] = strconv.Quote(part)
		}
	}
	return strings.Join(parts, ".")
}

func settingValue(value any) string {
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(map[string]any{"v": value}); err == nil {
		if encoded, ok := strings.CutPrefix(strings.TrimSpace(b.String()), "v = "); ok && !strings.Contains(encoded, "\n") {
			return encoded
		}
	}
	return fmt.Sprintf("%#v", value)
}

func describeSetting(value any) string {
	if _, ok := value.(map[string]any); ok {
		return "a table"
	}
	return settingValue(value)
}

func insertSetting(doc map[string]any, path []string, value any) (at []string, have any, added bool) {
	node := doc
	for i, key := range path[:len(path)-1] {
		next, ok := node[key]
		if !ok {
			child := map[string]any{}
			node[key] = child
			node = child
			continue
		}
		table, ok := next.(map[string]any)
		if !ok {
			return path[:i+1], next, false
		}
		node = table
	}
	last := path[len(path)-1]
	switch existing, ok := node[last]; {
	case !ok:
		node[last] = value
		return nil, nil, true
	case describeSetting(existing) == describeSetting(value):
		return nil, nil, false
	default:
		return path, existing, false
	}
}

func joinAllSettings(root string, joins []*JoinPlan) (carried bool, err error) {
	project, err := OpenProject(root)
	if err != nil {
		return false, err
	}
	var members []string
	for _, jp := range joins {
		config, err := collectionDirectoryInput(jp.Collection, "config")
		if err == nil && fileExists(filepath.Join(config, adHocRegistryFile)) {
			members = append(members, config)
		}
	}
	return mergeSettings(project.ConfigDir, members)
}

func refreshMembers(root string, joins []*JoinPlan) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var failed []string
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		if !entry.IsDir() || slices.ContainsFunc(joins, func(jp *JoinPlan) bool { return sameCanonicalPath(jp.Collection, dir) }) {
			continue
		}
		location, err := DiscoverLocation(dir)
		if err != nil || location.Kind != LocationCollection || location.Project == nil || !sameCanonicalPath(location.Project.Root, root) || !sameCanonicalPath(location.Collection, dir) {
			continue
		}
		c, err := OpenCollection(dir)
		if err == nil && c.renderedStale() {
			err = c.refreshEnv()
		}
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s (%v)", entry.Name(), err))
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%s, already a member, could not render the project's settings again; run %s catch-up there", strings.Join(failed, ", "), branding.Name())
	}
	return nil
}

func (c *Context) renderedStale() bool {
	env, err := c.RenderEnv()
	if err != nil {
		return true
	}
	mise, err := c.RenderMise()
	if err != nil {
		return true
	}
	oldEnv, _ := os.ReadFile(filepath.Join(c.Collection, ".env.collection"))
	oldMise, _ := os.ReadFile(filepath.Join(c.Collection, "mise.toml"))
	return !bytes.Equal(oldEnv, env) || !bytes.Equal(oldMise, mise)
}

func joinSettings(project, member string) error {
	_, err := mergeSettings(project, []string{member})
	return err
}

func mergeSettings(project string, members []string) (carried bool, err error) {
	path, err := configInput(project)
	if err != nil {
		return false, err
	}
	doc := map[string]any{}
	if _, err := toml.DecodeFile(path, &doc); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	from := map[string]string{}
	for _, leaf := range settingLeaves(doc) {
		from[settingKey(leaf.path)] = path
	}
	changed := false
	for _, member := range members {
		own, err := collectionSettings(member)
		if err != nil {
			return false, err
		}
		for _, leaf := range settingLeaves(own) {
			carried = true
			key := settingKey(leaf.path)
			at, have, added := insertSetting(doc, leaf.path, leaf.value)
			if at != nil {
				holder := settingSource(from, settingKey(at))
				if holder == "" {
					holder = path
				}
				return false, fmt.Errorf("the setting %s is %s in %s, while %s sets %s = %s; nothing was written to %s. Make them the same in both files, or remove it from one of them, and run init again", settingKey(at), describeSetting(have), holder, mustConfigInput(member), key, settingValue(leaf.value), path)
			}
			if added {
				from[key] = mustConfigInput(member)
				changed = true
			}
		}
	}
	if !changed {
		return carried, nil
	}
	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(doc); err != nil {
		return false, err
	}
	return carried, writeFileAtomic(path, b.String())
}

func configFiles(own string) []string {
	var files []string
	_ = filepath.WalkDir(own, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(own, path)
		if err != nil {
			return err
		}
		switch {
		case rel == adHocRegistryFile, rel == filepath.Base(mustConfigInput(own)), rel == ".DS_Store", backupFile(entry.Name()):
		default:
			files = append(files, rel)
		}
		return nil
	})
	return files
}

func configFilesDiffer(own, project string) []string {
	var differ []string
	for _, rel := range configFiles(own) {
		if !sameSecret(filepath.Join(own, rel), filepath.Join(project, rel)) {
			differ = append(differ, rel)
		}
	}
	return differ
}

func mustConfigInput(dir string) string {
	path, _ := configInput(dir)
	return path
}

func secretFiles(root string) (files map[string]string, odd []string, err error) {
	files = map[string]string{}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == root {
			return nil
		}
		if err != nil || entry.IsDir() || entry.Name() == ".DS_Store" {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() || entry.Type()&fs.ModeSymlink != 0 {
			files[rel] = path
		} else {
			odd = append(odd, path)
		}
		return nil
	})
	return files, odd, err
}

func sameSecret(a, b string) bool {
	ai, err := os.Lstat(a)
	if err != nil {
		return false
	}
	bi, err := os.Lstat(b)
	if err != nil || ai.Mode().Type() != bi.Mode().Type() {
		return false
	}
	if ai.Mode()&fs.ModeSymlink != 0 {
		x, e := os.Readlink(a)
		y, f := os.Readlink(b)
		return e == nil && f == nil && x == y
	}
	x, e := os.ReadFile(a)
	y, f := os.ReadFile(b)
	return e == nil && f == nil && bytes.Equal(x, y)
}

func (t *joinTarget) addSecrets(member, root string) []string {
	files, odd, err := secretFiles(root)
	if err != nil {
		return []string{fmt.Sprintf("%s: cannot read its secrets root %s: %v", member, root, err)}
	}
	var blocking []string
	for _, path := range odd {
		blocking = append(blocking, fmt.Sprintf("%s: %s in its secrets root is neither a file nor a symlink; move it out first", member, path))
	}
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		path := files[rel]
		if have, ok := t.files[rel]; ok && !sameSecret(have, path) {
			blocking = append(blocking, fmt.Sprintf("%s: its secret %s differs from %s at the same path in the project's secrets root; keep one of them first", member, path, have))
		} else if !ok {
			t.files[rel] = path
		}
	}
	return blocking
}

func openAdHoc(dir string) (*Context, error) {
	c, err := openCollection(dir, true)
	if err != nil {
		return nil, err
	}
	if !c.AdHoc {
		return nil, fmt.Errorf("%s is not an ad-hoc collection", dir)
	}
	return c, nil
}

func inspectJoin(collection string, t *joinTarget) (*JoinPlan, []string, error) {
	c, err := openAdHoc(collection)
	if err != nil {
		return nil, nil, err
	}
	name := filepath.Base(c.Collection)
	jp := &JoinPlan{Root: t.root, Collection: c.Collection, Name: name, Repos: []JoinRepo{}}
	var blocking []string
	block := func(format string, args ...any) {
		blocking = append(blocking, name+": "+fmt.Sprintf(format, args...))
	}
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	rel, err := filepath.Rel(c.Collection, c.Harness)
	if err != nil || !validConfigFolder(filepath.ToSlash(rel)) {
		return nil, nil, fmt.Errorf("unexpected configuration folder %s", c.Harness)
	}
	jp.Config = filepath.ToSlash(rel)
	for _, staging := range []string{adoptStaging, promoteStaging, joinStaging} {
		if exists(filepath.Join(c.Collection, staging)) {
			block("%s exists in the collection; move it aside first", staging)
		}
	}
	merged, conflicts, err := t.addSettings(name, c.Harness)
	if err != nil {
		return nil, nil, err
	}
	jp.Settings = merged
	blocking = append(blocking, conflicts...)
	for _, rel := range configFilesDiffer(c.Harness, t.config) {
		block("%s in its configuration is not in the project's %s; move it there or remove it first", rel, t.config)
	}
	backups, err := backupFiles(c.Harness)
	if err != nil {
		return nil, nil, err
	}
	for _, rel := range backups {
		block("%s in its configuration is a backup or editor file, and joining removes %s; move it out of there first", rel, c.Harness)
	}
	scope, err := ReceivingContext{Collection: c.Collection}.resolveEnvironment(false, false)
	if err != nil {
		return nil, nil, err
	}
	jp.secretsWas = scope.Root
	if !sameCanonicalPath(scope.Root, t.secrets) {
		if exists(scope.Root) {
			jp.Secrets, jp.OwnSecrets = scope.Root, withinPath(c.Collection, scope.Root)
		}
		blocking = append(blocking, t.addSecrets(name, scope.Root)...)
	}
	if data, err := os.ReadFile(filepath.Join(c.Collection, ".env.collection.local")); err == nil {
		for variable := range envcompat.Assignments(data) {
			if slices.Contains(rootAliases, variable) {
				block(".env.collection.local sets %s, which would point at its old secrets root; remove it first", variable)
			}
		}
	}
	for _, r := range c.Registry.Repos {
		repo := JoinRepo{Name: r.Name, Remote: r.Remote, Owner: filepath.Join(t.root, ".bare", r.Name+".git")}
		if known, ok := t.repos[r.Name]; ok && known.Remote != r.Remote {
			block("it registers %s as %s, the project as %s; give one of them another name first", r.Name, r.Remote, known.Remote)
			continue
		} else if !ok {
			repo.Added = true
			t.repos[r.Name] = r
		}
		if from, err := c.bareFor(r.Name); err == nil {
			if info, err := os.Stat(from); err == nil && info.IsDir() {
				repo.From = from
			}
		}
		dir := c.WorktreeDir(r.Name)
		if exists(filepath.Join(dir, ".git")) {
			if filepath.Dir(dir) != c.Collection {
				block("%s: its worktree %s is not a folder of the collection", r.Name, dir)
				continue
			}
			record, err := worktreeRecord(dir)
			if err != nil {
				block("%s: %v", r.Name, err)
				continue
			}
			owner, err := recordOwner(record)
			if err != nil {
				block("%s: %v", r.Name, err)
				continue
			}
			if repo.From == "" || !sameCanonicalPath(owner, repo.From) {
				repo.From, repo.Note = owner, ownerNote(c, r.Name, owner)
			}
			repo.Linked = sameCanonicalPath(owner, repo.Owner)
			repo.Record, repo.Worktree = filepath.Base(record), dir
			if repo.Head, err = adoptHead(dir); err != nil {
				block("%s: cannot read HEAD: %v", r.Name, err)
				continue
			}
			if head, err := gitref.Parse(repo.Head); err == nil && head.IsLocalBranch() {
				repo.Branch = head.Branch()
			}
			if repo.Changes, err = countChanges(dir); err != nil {
				block("%s: %v", r.Name, err)
				continue
			}
			if exists(filepath.Join(dir, ".gitmodules")) {
				block("%s: it has submodules (.gitmodules), which joining does not support yet", r.Name)
			}
		}
		if repo.From != "" {
			blocking = append(blocking, promoteRepoBlockers(name+": "+r.Name, repo.From, recordPath(PromoteRepo{From: repo.From, Record: repo.Record}))...)
			if !sameCanonicalPath(repo.From, repo.Owner) && exists(filepath.Join(repo.From, "objects", "info", "alternates")) {
				block("%s: its owner %s borrows objects from another repository (objects/info/alternates), which joining does not support yet", r.Name, repo.From)
			}
			blocking = append(blocking, t.land(name, &repo)...)
		}
		jp.Repos = append(jp.Repos, repo)
	}
	return jp, blocking, nil
}

func projectJoinTarget(root string) (*joinTarget, error) {
	p, err := OpenProject(root)
	if err != nil {
		return nil, err
	}
	if p.Mode != "local" {
		return nil, fmt.Errorf("the project at %s has a project repository; joining needs a local project", p.Root)
	}
	t := &joinTarget{root: p.Root, config: p.ConfigDir, repos: map[string]Repo{}, owners: map[string]*plannedOwner{}}
	if err := t.readSettings("the project"); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p.RegistryPath)
	if err != nil {
		return nil, err
	}
	registry, err := ParseRegistry(data)
	if err != nil {
		return nil, err
	}
	for _, r := range registry.Repos {
		t.repos[r.Name] = r
		owner := filepath.Join(p.Root, ".bare", r.Name+".git")
		if info, err := os.Stat(owner); err == nil && info.IsDir() {
			if t.owners[r.Name], err = readPlannedOwner(owner, true); err != nil {
				return nil, err
			}
		}
	}
	scope, err := ReceivingContext{Project: p}.resolveEnvironment(false, false)
	if err != nil {
		return nil, err
	}
	t.secrets = scope.Root
	t.files, _, err = secretFiles(t.secrets)
	return t, err
}

func planJoin(plan *InitPlan, opt InitOptions) error {
	if opt.Collection != "" {
		return errors.New("--collection does not apply to --join: every collection joins under its own name")
	}
	root := filepath.Dir(plan.Collection)
	members := []string{plan.Collection}
	if plan.Place == InitProjectRoot {
		root, members = plan.Directory, nil
		for _, name := range joinableCollections(plan.Directory) {
			members = append(members, filepath.Join(plan.Directory, name))
		}
	}
	t, err := projectJoinTarget(root)
	if err != nil {
		return err
	}
	var blocking []string
	pin, err := checkRootPin(t.root)
	if err != nil {
		blocking = append(blocking, err.Error())
	}
	plan.RootPin = pin
	plan.Joins = nil
	for _, member := range members {
		if j, err := readJoinJournal(member); err == nil {
			plan.Joins = append(plan.Joins, &JoinPlan{Root: j.Root, Collection: member, Name: filepath.Base(member), Config: j.Config, Resumed: true, Repos: []JoinRepo{}})
			continue
		}
		jp, b, err := inspectJoin(member, t)
		if err != nil {
			blocking = append(blocking, fmt.Sprintf("%s: %v", filepath.Base(member), err))
			continue
		}
		blocking = append(blocking, b...)
		plan.Joins = append(plan.Joins, jp)
	}
	plan.Directory, plan.Target = t.root, ""
	if len(blocking) > 0 {
		plan.Blocking = blocking
		return fmt.Errorf("cannot join the project: %s. Nothing was changed", strings.Join(blocking, "; "))
	}
	plan.Steps = append(rootPinSteps(plan), joinSteps(plan.Joins, map[string]bool{})...)
	plan.Next = []string{
		branding.Text("{{command}} project show — this project and its repositories"),
		branding.Text("{{command}} new <name> [repo ...] — another collection of the project"),
	}
	return nil
}

func joinSteps(joins []*JoinPlan, taken map[string]bool) []InitStep {
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	var steps []InitStep
	for _, jp := range joins {
		if jp.Resumed {
			steps = append(steps, InitStep{Action: "join", Path: jp.Collection, Detail: "completes the earlier join from its journal in " + joinStaging + "; a rerun repeats only what is left"})
			continue
		}
		if jp.Pending {
			steps = append(steps, InitStep{Action: "join", Path: jp.Collection, Detail: "an ad-hoc collection here joins once the promotion is complete; what it needs is checked then, and anything in the way is named before it changes"})
			continue
		}
		steps = append(steps, InitStep{Action: "join", Path: jp.Collection, Detail: "an ad-hoc collection here becomes a member collection of the project; it stays where it is"})
		for _, s := range jp.Settings {
			steps = append(steps, InitStep{Action: "merge", Path: filepath.Join(jp.Root, ".taba", "config"), Detail: fmt.Sprintf("%s = %s (from %s), which no other collection sets differently, joins the project's settings", s.Key, s.Value, jp.Name)})
		}
		for _, r := range jp.Repos {
			if r.Note != "" {
				steps = append(steps, InitStep{Action: "note", Path: r.Worktree, Detail: r.Note})
			}
			if r.Added {
				steps = append(steps, InitStep{Action: "register", Path: r.Owner, Detail: fmt.Sprintf("%s (%s) joins the project's registry", r.Name, r.Remote)})
			}
			switch {
			case r.From == "" || sameCanonicalPath(r.From, r.Owner):
			case taken[ownerSourceKey(r.Owner, r.From)]:
			case r.Mirror:
				steps = append(steps, InitStep{Action: "clone", Path: r.Owner, Detail: fmt.Sprintf("a local mirror of %s: every branch, tag, stash and reflog, its Git configuration and hooks, without fetching; %s stays as it is", r.From, r.From)})
			default:
				steps = append(steps, InitStep{Action: "merge", Path: r.Owner, Detail: fmt.Sprintf("the branches, tags, stashes and objects of %s that the project's owner lacks, without fetching; a branch only moves forward, and %s stays as it is", r.From, r.From)})
			}
			if r.From != "" {
				taken[ownerSourceKey(r.Owner, r.From)] = true
			}
			if r.Worktree == "" || r.Linked || sameCanonicalPath(r.From, r.Owner) {
				continue
			}
			on := "its detached HEAD, which stays detached"
			if r.Branch != "" {
				on = "branch " + r.Branch + ", which stays checked out"
			}
			steps = append(steps, InitStep{Action: "relink", Path: r.Worktree, Detail: fmt.Sprintf("the worktree is re-pointed at %s, still on %s; nothing is re-cloned or reset, and its %d uncommitted paths stay as they are", r.Owner, on, r.Changes)})
		}
		if jp.Secrets != "" {
			detail := fmt.Sprintf("the secrets in %s are copied into the project's secrets root, identical ones skipped; links in its worktrees follow, and %s stays as it is", jp.Secrets, jp.Secrets)
			if jp.OwnSecrets {
				detail = fmt.Sprintf("the collection's secrets in %s join the project's secrets root, identical ones skipped; links in its worktrees follow, then %s is removed", jp.Secrets, jp.Secrets)
			}
			steps = append(steps, InitStep{Action: "merge", Path: filepath.Join(jp.Root, ".config"), Detail: detail})
		}
		steps = append(steps,
			InitStep{Action: "check", Path: jp.Collection, Detail: "each worktree's HEAD and git status match what they were before, and every branch, tag and stash of its old owners is in the project's; until they do, " + joinStaging + " keeps the journal a rerun completes from"},
			InitStep{Action: "write", Path: filepath.Join(jp.Collection, CollectionDescriptorFile), Detail: "makes " + jp.Name + " a member collection of the project", Done: exists(filepath.Join(jp.Collection, CollectionDescriptorFile))},
			InitStep{Action: "remove", Path: filepath.Join(jp.Collection, filepath.FromSlash(jp.Config)), Detail: "its own registry and settings; the project's replace them"},
			InitStep{Action: "run", Path: jp.Collection, Detail: "collection setup: environment, secrets links, skills, MCP configuration and the repositories' init hooks; a rerun repeats it"},
		)
	}
	return steps
}

func startJoin(plan *JoinPlan) (*joinJournal, error) {
	t, err := projectJoinTarget(plan.Root)
	if err != nil {
		return nil, err
	}
	fresh, blocking, err := inspectJoin(plan.Collection, t)
	if err != nil {
		return nil, err
	}
	if len(blocking) > 0 {
		return nil, fmt.Errorf("%s cannot join the project: %s; nothing was changed in it", plan.Name, strings.Join(blocking, "; "))
	}
	planned := !plan.Resumed && !plan.Pending
	if planned && len(fresh.Repos) != len(plan.Repos) {
		return nil, fmt.Errorf("%s changed since the plan was made; nothing was changed in it, rerun to plan again", plan.Name)
	}
	j := &joinJournal{Version: 1, Root: plan.Root, Config: fresh.Config, Secrets: fresh.Secrets, OwnSecrets: fresh.OwnSecrets, Repos: []joinJournalRepo{}}
	for i, r := range fresh.Repos {
		if planned && (r.Name != plan.Repos[i].Name || r.Head != plan.Repos[i].Head || r.From != plan.Repos[i].From) {
			return nil, fmt.Errorf("%s: %s changed since the plan was made; nothing was changed in it, rerun to plan again", plan.Name, r.Name)
		}
		jr := joinJournalRepo{Name: r.Name, Remote: r.Remote, From: r.From, Record: r.Record, Linked: r.Linked, Head: r.Head}
		if r.Record != "" {
			jr.Worktree = filepath.Base(r.Worktree)
			if jr.Status, _, _, err = adoptFingerprint(r.Worktree, true); err != nil {
				return nil, err
			}
		}
		if r.From != "" {
			if jr.Refs, err = ownerRefs(r.From); err != nil {
				return nil, err
			}
			stash, err := stashEntries(r.From)
			if err != nil {
				return nil, err
			}
			for _, s := range stash {
				jr.Stash = append(jr.Stash, s.sha)
			}
		}
		j.Repos = append(j.Repos, jr)
	}
	staging := filepath.Join(plan.Collection, joinStaging)
	if err := os.Mkdir(staging, 0o700); err != nil {
		return nil, err
	}
	if err := writeJoinJournal(plan.Collection, j); err != nil {
		_ = os.RemoveAll(staging)
		return nil, err
	}
	return j, nil
}

func applyJoins(joins []*JoinPlan, promoting bool) error {
	var stale error
	if len(joins) > 0 {
		carried, err := joinAllSettings(joins[0].Root, joins)
		if err != nil {
			return err
		}
		if carried {
			stale = refreshMembers(joins[0].Root, joins)
		}
	}
	var refused *SecretRefusalError
	for i, jp := range joins {
		if err := deferSecretRefusal(applyJoin(jp), &refused); err != nil {
			if len(jp.Settings) > 0 {
				keys := make([]string, 0, len(jp.Settings))
				for _, s := range jp.Settings {
					keys = append(keys, s.Key)
				}
				err = fmt.Errorf("%w; its settings %s are already merged into the project's, as the plan listed, and stay there", err, strings.Join(keys, ", "))
			}
			if i > 0 {
				err = fmt.Errorf("%w; %s joined the project before it", err, joinedNames(joins[:i]))
				if !promoting {
					err = fmt.Errorf("%w, and %s init --join at %s continues with the rest", err, branding.Name(), jp.Root)
				}
			}
			return JoinSecretRefusal(errors.Join(err, stale), refused)
		}
	}
	if stale != nil {
		return JoinSecretRefusal(stale, refused)
	}
	return refusalError(refused)
}

func joinedNames(joins []*JoinPlan) string {
	names := make([]string, 0, len(joins))
	for _, jp := range joins {
		names = append(names, jp.Name)
	}
	return strings.Join(names, ", ")
}

func applyJoin(plan *JoinPlan) error {
	collection := plan.Collection
	j, err := readJoinJournal(collection)
	if errors.Is(err, fs.ErrNotExist) {
		if j, err = startJoin(plan); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	root, staging := j.Root, filepath.Join(collection, joinStaging)
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	owner := func(r joinJournalRepo) string { return filepath.Join(root, ".bare", r.Name+".git") }
	if !j.Registered {
		if err := joinRegistry(root, filepath.Join(collection, filepath.FromSlash(j.Config), adHocRegistryFile)); err != nil {
			return err
		}
		project, err := OpenProject(root)
		if err != nil {
			return err
		}
		if err := joinSettings(project.ConfigDir, filepath.Join(collection, filepath.FromSlash(j.Config))); err != nil {
			return err
		}
		j.Registered = true
		if err := writeJoinJournal(collection, j); err != nil {
			return err
		}
	}
	if err := joinCheckpoint("registry"); err != nil {
		return err
	}
	for i := range j.Repos {
		r := &j.Repos[i]
		if r.From == "" || r.Merged {
			continue
		}
		switch to := owner(*r); {
		case sameCanonicalPath(r.From, to):
			err = projectOwnerFetch(to, r.Remote)
		case exists(to):
			if err = mergeOwner(r.From, to); err == nil {
				err = projectOwnerFetch(to, r.Remote)
			}
		default:
			err = mirrorOwner(r.From, to, r.Remote)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", r.Name, err)
		}
		r.Merged = true
		if err := writeJoinJournal(collection, j); err != nil {
			return err
		}
		if err := joinCheckpoint("owner"); err != nil {
			return err
		}
	}
	if !j.Linked {
		for i := range j.Repos {
			r := &j.Repos[i]
			to := owner(*r)
			if r.Record == "" || r.Linked || sameCanonicalPath(r.From, to) {
				continue
			}
			if r.NewRecord == "" {
				r.NewRecord = freeRecordName(func(id string) bool { return exists(filepath.Join(to, "worktrees", id)) }, r.Record)
				if err := writeJoinJournal(collection, j); err != nil {
					return err
				}
			}
			worktree := filepath.Join(collection, r.Worktree)
			if err := relinkWorktree(r.From, to, r.Record, r.NewRecord, worktree, worktree); err != nil {
				return fmt.Errorf("%s: %w", r.Name, err)
			}
			if err := joinCheckpoint("relink"); err != nil {
				return err
			}
		}
		j.Linked = true
		if err := writeJoinJournal(collection, j); err != nil {
			return err
		}
	}
	if err := joinCheckpoint("linked"); err != nil {
		return err
	}
	newSecrets, err := projectSecretsRoot(root)
	if err != nil {
		return err
	}
	worktrees := map[string]string{}
	for _, r := range j.Repos {
		if r.Worktree != "" {
			worktrees[r.Name] = filepath.Join(collection, r.Worktree)
		}
	}
	if j.Secrets != "" && !sameCanonicalPath(j.Secrets, newSecrets) {
		if exists(j.Secrets) {
			if err := mergeSecretRoot(j.Secrets, newSecrets); err != nil {
				return err
			}
		}
		if err := followSecretLinks(worktrees, j.Secrets, newSecrets); err != nil {
			return err
		}
	}
	if err := joinCheckpoint("secrets"); err != nil {
		return err
	}
	if !j.Verified {
		for _, r := range j.Repos {
			if err := verifyJoined(collection, owner(r), r); err != nil {
				return fmt.Errorf("%s: %w; %s keeps the journal: inspect %s, then rerun to verify again", r.Name, err, staging, collection)
			}
		}
		j.Verified = true
		if err := writeJoinJournal(collection, j); err != nil {
			return err
		}
	}
	if err := joinCheckpoint("verified"); err != nil {
		return err
	}
	if !exists(filepath.Join(collection, CollectionDescriptorFile)) {
		if err := writeCollectionDescriptor(collection, root); err != nil {
			return err
		}
	}
	if err := joinCheckpoint("member"); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(collection, ".env.collection")); err != nil && !os.IsNotExist(err) {
		return err
	}
	if j.OwnSecrets && exists(j.Secrets) && !sameCanonicalPath(j.Secrets, newSecrets) {
		if err := removeMergedSecrets(j.Secrets, newSecrets); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(filepath.Join(collection, filepath.FromSlash(j.Config))); err != nil {
		return err
	}
	if err := joinCheckpoint("cleaned"); err != nil {
		return err
	}
	restore := withoutStaleRoots(j.Secrets)
	defer restore()
	c, err := OpenCollection(collection)
	if err != nil {
		return err
	}
	paths := slices.Sorted(maps.Values(worktrees))
	var refused *SecretRefusalError
	if err := deferSecretRefusal(c.prepareCollection(paths), &refused); err != nil {
		return JoinSecretRefusal(err, refused)
	}
	if err := os.Remove(filepath.Join(staging, promoteJournalFile)); err != nil {
		return JoinSecretRefusal(err, refused)
	}
	if err := os.Remove(staging); err != nil {
		return JoinSecretRefusal(fmt.Errorf("%s is not empty after the join; check what is left in it: %w", staging, err), refused)
	}
	return refusalError(refused)
}

func projectSecretsRoot(root string) (string, error) {
	p, err := OpenProject(root)
	if err != nil {
		return "", err
	}
	scope, err := ReceivingContext{Project: p}.resolveEnvironment(false, false)
	return scope.Root, err
}

func joinRegistry(root, from string) error {
	project := filepath.Join(root, ".taba", "config", adHocRegistryFile)
	data, err := os.ReadFile(project)
	if err != nil {
		return err
	}
	have, err := ParseRegistry(data)
	if err != nil {
		return err
	}
	if data, err = os.ReadFile(from); err != nil {
		return err
	}
	joining, err := ParseRegistry(data)
	if err != nil {
		return err
	}
	for _, r := range joining.Repos {
		if i := slices.IndexFunc(have.Repos, func(h Repo) bool { return h.Name == r.Name }); i >= 0 {
			if have.Repos[i].Remote != r.Remote {
				return fmt.Errorf("the project registers %s as %s, not %s; nothing was overwritten", r.Name, have.Repos[i].Remote, r.Remote)
			}
			continue
		}
		r.Owner = ""
		delete(r.Extra, "owner")
		if err := appendRegistryEntry(project, r); err != nil {
			return err
		}
	}
	return nil
}

func copyObjects(from, to string) error {
	source := filepath.Join(from, "objects")
	place := func(path, rel string) error {
		dest := filepath.Join(to, "objects", rel)
		if _, err := os.Lstat(dest); err == nil {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := os.Link(path, dest); err == nil {
			return nil
		}
		return copyFile(path, dest)
	}
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			if err == nil && entry.Name() == "info" {
				return filepath.SkipDir
			}
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		dir, name := filepath.Split(rel)
		switch dir = filepath.Clean(dir); {
		case len(dir) == 2 && !strings.ContainsRune(dir, filepath.Separator):
			return place(path, rel)
		case dir == "pack" && strings.HasSuffix(name, ".idx"):
			pack := strings.TrimSuffix(name, ".idx") + ".pack"
			if err := place(filepath.Join(source, "pack", pack), filepath.Join("pack", pack)); err != nil {
				return err
			}
			return place(path, rel)
		}
		return nil
	})
}

func mergeOwner(from, to string) error {
	if err := copyObjects(from, to); err != nil {
		return err
	}
	want, err := ownerRefs(from)
	if err != nil {
		return err
	}
	have, err := ownerRefs(to)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		update, conflict := landRef(name, ownerRef{have[name], to}, ownerRef{want[name], to})
		if conflict {
			return fmt.Errorf("%s is %s in %s and %s in %s; nothing was overwritten", refLabel(name), abbrev(want[name]), from, abbrev(have[name]), to)
		}
		if !update {
			continue
		}
		if _, err := gitOutput("--git-dir="+to, "update-ref", "-m", "join: from "+from, name, want[name], have[name]); err != nil {
			return err
		}
		if log := filepath.Join(to, "logs", filepath.FromSlash(name)); have[name] == "" {
			if _, err := os.Lstat(log); os.IsNotExist(err) {
				if err := copyFile(filepath.Join(from, "logs", filepath.FromSlash(name)), log); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
		}
	}
	stashes, err := stashEntries(from)
	if err != nil {
		return err
	}
	present, err := stashEntries(to)
	if err != nil {
		return err
	}
	for _, s := range slices.Backward(stashes) {
		if slices.ContainsFunc(present, func(p stashEntry) bool { return p.sha == s.sha }) {
			continue
		}
		if _, err := gitOutput("--git-dir="+to, "update-ref", "--create-reflog", "-m", s.message, "refs/stash", s.sha); err != nil {
			return err
		}
	}
	if err := mergeOwnerConfig(from, to); err != nil {
		return err
	}
	for hook, path := range ownerHooks(from) {
		if dest := filepath.Join(to, "hooks", hook); !fileExists(dest) {
			if err := copyFile(path, dest); err != nil {
				return err
			}
		}
	}
	return nil
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func mergeOwnerConfig(from, to string) error {
	keys, values, err := ownerConfig(from)
	if err != nil {
		return err
	}
	_, have, err := ownerConfig(to)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if _, ok := have[key]; ok {
			continue
		}
		for _, value := range values[key] {
			if _, err := gitOutput("--git-dir="+to, "config", "--local", "--add", key, value); err != nil {
				return err
			}
		}
	}
	return nil
}

func mergeSecretRoot(old, root string) error {
	files, odd, err := secretFiles(old)
	if err != nil {
		return err
	}
	if len(odd) > 0 {
		return fmt.Errorf("%s is neither a file nor a symlink; nothing past it was merged", odd[0])
	}
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		path, dest := files[rel], filepath.Join(root, rel)
		if _, err := os.Lstat(dest); err == nil {
			if !sameSecret(path, dest) {
				return fmt.Errorf("the secret %s differs from %s; nothing was overwritten", path, dest)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return err
		}
		if link, err := os.Readlink(path); err == nil {
			if err := os.Symlink(link, dest); err != nil {
				return err
			}
			continue
		}
		if err := copyFile(path, dest); err != nil {
			return err
		}
	}
	return nil
}

func removeMergedSecrets(old, root string) error {
	files, odd, err := secretFiles(old)
	if err != nil {
		return err
	}
	if len(odd) > 0 {
		return fmt.Errorf("%s is neither a file nor a symlink; %s stays", odd[0], old)
	}
	for rel, path := range files {
		if !sameSecret(path, filepath.Join(root, rel)) {
			return fmt.Errorf("%s is not the same as %s; %s stays", path, filepath.Join(root, rel), old)
		}
	}
	return os.RemoveAll(old)
}

func verifyJoined(collection, owner string, r joinJournalRepo) error {
	if r.From != "" {
		have, err := ownerRefs(owner)
		if err != nil {
			return err
		}
		now, _ := ownerRefs(r.From)
		for _, name := range slices.Sorted(maps.Keys(r.Refs)) {
			sha, got := r.Refs[name], have[name]
			if got == sha || got != "" && (got == now[name] || isAncestorIn(owner, sha, got)) || now[name] == "" && fileExists(r.From) {
				continue
			}
			return fmt.Errorf("%s is %s in the project's owner, not %s or later", refLabel(name), abbrev(got), abbrev(sha))
		}
		present, err := stashEntries(owner)
		if err != nil {
			return err
		}
		current, _ := stashEntries(r.From)
		for _, sha := range r.Stash {
			has := func(list []stashEntry) bool {
				return slices.ContainsFunc(list, func(s stashEntry) bool { return s.sha == sha })
			}
			if !has(present) && (has(current) || !fileExists(r.From)) {
				return fmt.Errorf("stash %s is missing from the project's owner", abbrev(sha))
			}
		}
	}
	if r.Record == "" {
		return nil
	}
	worktree := filepath.Join(collection, r.Worktree)
	top, err := gitOutput("-C", worktree, "rev-parse", "--path-format=absolute", "--show-toplevel")
	if err != nil || !sameCanonicalPath(top, worktree) {
		return fmt.Errorf("%s is not a working Git worktree after the join", worktree)
	}
	if head, err := adoptHead(worktree); err != nil || head != r.Head {
		return fmt.Errorf("HEAD is %q after the join, not %q", head, r.Head)
	}
	if status, _, _, err := adoptFingerprint(worktree, true); err != nil || status != r.Status {
		return errors.Join(errors.New("git status differs from before the join"), err)
	}
	return nil
}

type AdHocNeighbourhood struct {
	Project  string         `json:"project,omitempty"`
	Secrets  string         `json:"secrets"`
	Shared   string         `json:"shared,omitempty"`
	Siblings []AdHocSibling `json:"siblings,omitempty"`
}

type AdHocSibling struct {
	Name    string   `json:"name"`
	Repos   []string `json:"repos,omitempty"`
	Secrets string   `json:"secrets"`
}

func (c *Context) AdHocNeighbourhood() (AdHocNeighbourhood, error) {
	var n AdHocNeighbourhood
	if !c.AdHoc || c.Standalone {
		return n, nil
	}
	parent := filepath.Dir(c.Collection)
	n.Project, _ = localProjectRoot(parent)
	own, err := readAdHocFacts(c.Collection)
	if err != nil {
		return n, err
	}
	n.Secrets = own.secrets
	roots := map[string]int{own.secrets: 1}
	for _, name := range AdHocCollectionsIn(parent) {
		dir := filepath.Join(parent, name)
		if sameCanonicalPath(dir, c.Collection) {
			continue
		}
		facts, err := readAdHocFacts(dir)
		if err != nil {
			continue
		}
		sibling := AdHocSibling{Name: name, Secrets: facts.secrets}
		for _, repo := range slices.Sorted(maps.Keys(own.remotes)) {
			if remote, ok := facts.remotes[repo]; ok && remote == own.remotes[repo] {
				sibling.Repos = append(sibling.Repos, repo)
			}
		}
		n.Siblings = append(n.Siblings, sibling)
		roots[facts.secrets]++
	}
	most, tied := 1, false
	for root, count := range roots {
		switch {
		case count > most:
			n.Shared, most, tied = root, count, false
		case count == most && count > 1:
			tied = true
		}
	}
	if tied {
		n.Shared = ""
	}
	return n, nil
}
