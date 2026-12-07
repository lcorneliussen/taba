package taba

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/gitref"
)

// InitPlace is what project init found where it runs. It refines the
// location kind project show reports: an uninitialized directory is an empty
// folder, a Git checkout or an unrelated folder.
type InitPlace string

const (
	InitEmptyFolder       InitPlace = "empty-folder"
	InitGitCheckout       InitPlace = "git-checkout"
	InitAdHocCollection   InitPlace = "ad-hoc-collection"
	InitProjectRoot       InitPlace = "project-root"
	InitMemberCollection  InitPlace = "member-collection"
	InitUnrelatedFolder   InitPlace = "unrelated-folder"
	InitConflictLocation  InitPlace = "conflict"
	InitIncompleteProject InitPlace = "incomplete"
)

// InitChoice is one way to initialize, each with its own flag.
type InitChoice string

const (
	InitLocal   InitChoice = "local"
	InitRemote  InitChoice = "remote"
	InitAdopt   InitChoice = "adopt"
	InitPromote InitChoice = "promote"
)

// DefaultInitCollection names the first collection of a project set up from
// its project repository.
const DefaultInitCollection = "main"

// InitOption is a choice offered where init runs.
type InitOption struct {
	Choice  InitChoice `json:"choice"`
	Flag    string     `json:"flag"`
	Label   string     `json:"label"`
	Default bool       `json:"default,omitempty"`
	// Planned is set when this version shows the plan but does not carry it
	// out yet; Issue names where it lands.
	Planned bool   `json:"planned,omitempty"`
	Issue   string `json:"issue,omitempty"`
}

// InitStep is one action of a plan. Done marks what is already in place: a
// clone or checkout a rerun reuses, or a generated file it refreshes.
type InitStep struct {
	Action string `json:"action"`
	Path   string `json:"path,omitempty"`
	Detail string `json:"detail"`
	Done   bool   `json:"done,omitempty"`
}

// InitPlan is what init found, what it offers there and, once a choice is
// made, exactly what that choice creates, moves or clones.
type InitPlan struct {
	Directory  string        `json:"directory"`
	Location   LocationKind  `json:"location"`
	Place      InitPlace     `json:"place"`
	Collection string        `json:"collection,omitempty"`
	Project    *LocalProject `json:"project,omitempty"`
	Options    []InitOption  `json:"options"`
	// Kept lists version-manager files that do not stop an empty folder from
	// counting as empty; they stay as they are.
	Kept []string `json:"kept,omitempty"`
	// KeptVersion is the CLI release a kept file selects, reused instead of
	// pinning another.
	KeptVersion string `json:"kept_version,omitempty"`
	// Blocking names what stops setup here; Reason explains it.
	Blocking []string   `json:"blocking,omitempty"`
	Reason   string     `json:"reason,omitempty"`
	Choice   InitChoice `json:"choice,omitempty"`
	Remote   string     `json:"remote,omitempty"`
	Ref      string     `json:"ref,omitempty"`
	Steps    []InitStep `json:"steps,omitempty"`
	Next     []string   `json:"next,omitempty"`
	DryRun   bool       `json:"dry_run"`
	Applied  bool       `json:"applied"`
	// Target is the folder a remote setup creates its first collection in.
	Target string `json:"target,omitempty"`
	// Resumed marks a remote setup that completes an earlier, interrupted one.
	Resumed bool `json:"resumed,omitempty"`
	name    string
}

// InitOptions selects what init plans and does.
type InitOptions struct {
	Dir        string
	Choice     InitChoice
	Remote     string
	Collection string
	Ref        string
	DryRun     bool
}

// Refused reports a location where init can do nothing, and says why.
func (p InitPlan) Refused() bool {
	return p.Reason != "" && len(p.Options) == 0 && p.Place != InitProjectRoot && p.Place != InitMemberCollection
}

// Initialized reports a project root or member collection: nothing to do.
func (p InitPlan) Initialized() bool {
	return p.Place == InitProjectRoot || p.Place == InitMemberCollection
}

// Offers reports whether choice is offered where init runs.
func (p InitPlan) Offers(choice InitChoice) bool {
	return slices.ContainsFunc(p.Options, func(o InitOption) bool { return o.Choice == choice })
}

var versionManagerFiles = []string{"mise.toml", ".mise.toml", ".tool-versions"}

// DetectInit reports where dir sits and which choices fit there. It only
// reads: it fetches nothing and writes nothing.
func DetectInit(dir string) (InitPlan, error) {
	plan := InitPlan{Options: []InitOption{}}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return plan, err
	}
	plan.Directory = abs
	if canonical, err := canonicalPath(abs); err == nil {
		plan.Directory = canonical
	}
	info, statErr := os.Lstat(plan.Directory)
	if statErr == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
		plan.Location, plan.Place = LocationUninitialized, InitUnrelatedFolder
		plan.Blocking = []string{plan.Directory}
		plan.Reason = "it is not a folder"
		plan.Next = unrelatedNext()
		return plan, nil
	} else if statErr != nil && !os.IsNotExist(statErr) {
		return plan, statErr
	}
	inspection, err := InspectProject(plan.Directory, false)
	plan.Location, plan.Collection, plan.Project = inspection.Location, inspection.Collection, inspection.Project
	if err != nil {
		plan.Place = InitConflictLocation
		if inspection.Location == LocationIncomplete {
			plan.Place = InitIncompleteProject
		}
		plan.Reason = err.Error()
		plan.Next = []string{branding.Text("{{command}} project show — what is contradictory or missing here; fix it by hand, init does not repair it")}
		return plan, nil
	}
	switch inspection.Location {
	case LocationProject:
		plan.Place = InitProjectRoot
		plan.Reason = "this is a project root: nothing to initialize"
		plan.Next = initializedNext("")
		return plan, nil
	case LocationCollection:
		plan.Place = InitMemberCollection
		plan.Reason = "this is a collection of a project: nothing to initialize"
		plan.Next = initializedNext(plan.Collection)
		return plan, nil
	case LocationAdHoc:
		plan.Place = InitAdHocCollection
		plan.Options = append(plan.Options, InitOption{Choice: InitPromote, Flag: "--promote", Label: "Promote this ad-hoc collection to a project, keeping its checkouts", Default: true, Planned: true, Issue: "#152"})
		return plan, nil
	}
	// A folder that does not exist yet is checked where it would be made: a
	// new folder inside a checkout is still inside that checkout.
	probe := plan.Directory
	for {
		if _, err := os.Stat(probe); err == nil || filepath.Dir(probe) == probe {
			break
		}
		probe = filepath.Dir(probe)
	}
	if top, err := gitOutput("-C", probe, "rev-parse", "--path-format=absolute", "--show-toplevel"); err == nil && top != "" {
		if !sameCanonicalPath(top, plan.Directory) {
			plan.Place = InitUnrelatedFolder
			plan.Blocking = []string{top}
			plan.Reason = fmt.Sprintf("this folder is inside the Git checkout %s; run init at its top level to adopt it, or choose a folder outside it", top)
			plan.Next = unrelatedNext()
			return plan, nil
		}
		plan.Place = InitGitCheckout
		plan.Options = append(plan.Options, InitOption{Choice: InitAdopt, Flag: "--adopt", Label: "Adopt this checkout in place into a project, keeping local work", Default: true, Planned: true, Issue: "#569"})
		return plan, nil
	}
	plan.Kept, plan.Blocking, err = folderContents(plan.Directory)
	if err != nil {
		return plan, err
	}
	plan.KeptVersion = keptCLIVersion(plan.Directory, plan.Kept)
	if len(plan.Blocking) > 0 {
		plan.Place = InitUnrelatedFolder
		plan.Reason = "the folder is not empty, and nothing in it is moved or guessed at"
		plan.Next = unrelatedNext()
		return plan, nil
	}
	plan.Place = InitEmptyFolder
	plan.Options = append(plan.Options,
		InitOption{Choice: InitLocal, Flag: "--local", Label: "Ad-hoc project: a local project in this folder, no project repository, remote or publishing needed", Default: true},
		InitOption{Choice: InitRemote, Flag: "--remote <url>", Label: "Set up from an existing project repository"})
	return plan, nil
}

// folderContents sorts a folder's entries into version-manager files that
// keep it empty for setup and anything else, which blocks it.
func folderContents(dir string) (kept, blocking []string, err error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case name == ".DS_Store": // Finder's, as InitAdHoc already allows

		case slices.Contains(versionManagerFiles, name) && entry.Type().IsRegular():
			kept = append(kept, name)
		default:
			blocking = append(blocking, name)
		}
	}
	return kept, blocking, nil
}

// keptCLIVersion is the CLI release a kept version-manager file selects.
func keptCLIVersion(dir string, kept []string) string {
	for _, name := range kept {
		path := filepath.Join(dir, name)
		if name == ".tool-versions" {
			f, err := os.Open(path)
			if err != nil {
				continue
			}
			scanner := bufio.NewScanner(f)
			for scanner.Scan() {
				fields := strings.Fields(scanner.Text())
				if len(fields) >= 2 && cliToolName(fields[0]) {
					f.Close()
					return fields[1]
				}
			}
			f.Close()
			continue
		}
		var doc struct {
			Tools map[string]any `toml:"tools"`
		}
		if _, err := toml.DecodeFile(path, &doc); err != nil {
			continue
		}
		for tool, value := range doc.Tools {
			if !cliToolName(tool) {
				continue
			}
			switch v := value.(type) {
			case string:
				return v
			case []any:
				if len(v) > 0 {
					if s, ok := v[0].(string); ok {
						return s
					}
				}
			case map[string]any:
				if s, ok := v["version"].(string); ok {
					return s
				}
			}
			return "latest"
		}
	}
	return ""
}

func cliToolName(tool string) bool {
	tool = strings.ToLower(tool)
	return tool == cliMiseTool || tool == legacyCLIMiseTool || tool == "taba" || strings.HasSuffix(tool, "/taba")
}

// unrelatedNext names the alternatives where init refuses a folder.
func unrelatedNext() []string {
	return []string{
		branding.Text("{{command}} init <new-folder> — set a project up in an empty or new folder instead"),
		branding.Text("{{command}} new --standalone <new-folder> — one standalone ad-hoc collection instead of a project"),
	}
}

func initializedNext(collection string) []string {
	if collection != "" {
		return []string{
			branding.Text("{{command}} project show — this project and its repositories"),
			branding.Text("{{command}} add-repo <repo|clone-url|path> — add a repository to this collection"),
			branding.Text("{{command}} new <name> [repo ...] — start another collection"),
		}
	}
	return []string{
		branding.Text("{{command}} project show — this project and its repositories"),
		branding.Text("{{command}} new <name> [repo ...] — create a collection here"),
	}
}

// PlanInit detects where init runs and, with a choice, plans it. A choice
// that does not fit there is an error naming the ones that do.
func PlanInit(opt InitOptions) (InitPlan, error) {
	plan, err := DetectInit(opt.Dir)
	if err != nil {
		return plan, err
	}
	plan.DryRun = opt.DryRun
	if opt.Choice == "" {
		return plan, nil
	}
	if opt.Choice == InitRemote && opt.Remote == "" {
		return plan, errors.New("--remote needs the project repository's clone URL")
	}
	// A local path is recorded as origin absolutely, so a rerun from another
	// directory still recognizes its own clone.
	if info, err := os.Stat(opt.Remote); opt.Remote != "" && err == nil && info.IsDir() {
		if abs, err := filepath.Abs(opt.Remote); err == nil {
			opt.Remote = abs
		}
	}
	// A rerun of an interrupted remote setup finds its own leftovers: the
	// project repository's owner and, once written, the root selection.
	if opt.Choice == InitRemote && !plan.Offers(InitRemote) {
		if resumed, ok := resumableRemote(plan, opt.Remote); ok {
			plan = resumed
		}
	}
	if !plan.Offers(opt.Choice) {
		return plan, &InitChoiceError{Plan: plan, Choice: opt.Choice}
	}
	plan.Choice = opt.Choice
	switch opt.Choice {
	case InitLocal:
		err = planLocal(&plan)
	case InitRemote:
		err = planRemote(&plan, opt)
	case InitAdopt:
		err = planAdopt(&plan, opt)
	case InitPromote:
		err = planPromote(&plan)
	}
	return plan, err
}

// InitChoiceError is a choice that does not fit where init runs.
type InitChoiceError struct {
	Plan   InitPlan
	Choice InitChoice
}

func (e *InitChoiceError) Error() string {
	flag := "--" + string(e.Choice)
	if len(e.Plan.Options) == 0 {
		return fmt.Sprintf("%s does not apply here: %s", flag, e.Plan.Reason)
	}
	flags := make([]string, 0, len(e.Plan.Options))
	for _, o := range e.Plan.Options {
		flags = append(flags, o.Flag)
	}
	return fmt.Sprintf("%s does not apply to %s; here: %s", flag, PlacePhrase(e.Plan.Place), strings.Join(flags, ", "))
}

// PlacePhrase names a place for people.
func PlacePhrase(place InitPlace) string {
	switch place {
	case InitEmptyFolder:
		return "an empty folder"
	case InitGitCheckout:
		return "a Git checkout"
	case InitAdHocCollection:
		return "an ad-hoc collection"
	case InitProjectRoot:
		return "a project root"
	case InitMemberCollection:
		return "a member collection"
	case InitUnrelatedFolder:
		return "a folder that is not empty"
	case InitConflictLocation:
		return "conflicting project metadata"
	case InitIncompleteProject:
		return "incomplete project metadata"
	}
	return string(place)
}

func planLocal(plan *InitPlan) error {
	root := plan.Directory
	add := func(action, path, detail string) {
		_, err := os.Lstat(path)
		plan.Steps = append(plan.Steps, InitStep{Action: action, Path: path, Detail: detail, Done: err == nil})
	}
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		add("create", root, "the project folder")
	}
	add("create", filepath.Join(root, ".bare"), "where the project's repository owners go; add-repo clones into it")
	add("write", filepath.Join(root, ".taba", "config", "repos.yml"), "the project registry, empty until add-repo")
	if plan.KeptVersion == "" && cliVersionPattern.MatchString(CLIVersion) {
		add("write", filepath.Join(root, ".taba", "config", ".taba-version"), fmt.Sprintf("pins %s %s for the project's collections", branding.Name(), CLIVersion))
	}
	for _, name := range plan.Kept {
		detail := "left as it is"
		if plan.KeptVersion != "" {
			detail = fmt.Sprintf("left as it is; it selects %s %s, which the project's collections reuse instead of a second pin", branding.Name(), plan.KeptVersion)
		}
		plan.Steps = append(plan.Steps, InitStep{Action: "keep", Path: filepath.Join(root, name), Detail: detail})
	}
	add("write", filepath.Join(root, ProjectDescriptorFile), "marks the folder as a local project root")
	plan.Next = []string{
		branding.Text("{{command}} new <name> — create a collection from the project root"),
		branding.Text("{{command}} add-repo <clone-url|path> — inside a collection: add a repository to it and to the project"),
		branding.Text("{{command}} project show — this project and its repositories"),
	}
	return nil
}

// applyLocal writes a local project. The descriptor comes last: until it
// exists the folder is not a project. A rerun after a failure part way finds
// the leftover .bare and .taba and refuses, naming them; it does not resume.
func applyLocal(plan InitPlan) error {
	root := plan.Directory
	if err := os.MkdirAll(filepath.Join(root, ".bare"), 0755); err != nil {
		return err
	}
	config := filepath.Join(root, ".taba", "config")
	if err := os.MkdirAll(config, 0755); err != nil {
		return err
	}
	registry := filepath.Join(config, "repos.yml")
	if _, err := os.Lstat(registry); os.IsNotExist(err) {
		if err := writeNewFile(registry, localProjectRegistryHeader); err != nil {
			return err
		}
	}
	if plan.KeptVersion == "" && cliVersionPattern.MatchString(CLIVersion) {
		pin := filepath.Join(config, ".taba-version")
		if _, err := os.Lstat(pin); os.IsNotExist(err) {
			if err := writeNewFile(pin, CLIVersion+"\n"); err != nil {
				return err
			}
		}
	}
	return writeNewFile(filepath.Join(root, ProjectDescriptorFile), localProjectDescriptor)
}

// remoteName is the owner name of a project repository: its remote's last
// path segment.
func remoteName(remote string) (string, error) {
	key, err := remoteKey(remote)
	if err != nil {
		return "", err
	}
	name := key[len(key)-1]
	if err := validRootHarness(name); err != nil {
		return "", fmt.Errorf("cannot name the project repository of %s: %w", remote, err)
	}
	return name, nil
}

// resumableRemote recognizes what an interrupted setup from remote left: the
// project repository's owner in .bare, a root selection naming it and
// collections, and nothing unrelated.
func resumableRemote(plan InitPlan, remote string) (InitPlan, bool) {
	name, err := remoteName(remote)
	if err != nil {
		return plan, false
	}
	owner := filepath.Join(plan.Directory, ".bare", name+".git")
	origin, err := gitOutput("--git-dir="+owner, "config", "--get", "remote.origin.url")
	if err != nil || origin != remote {
		return plan, false
	}
	switch plan.Place {
	case InitUnrelatedFolder:
		for _, entry := range plan.Blocking {
			if entry != ".bare" {
				return plan, false
			}
		}
	case InitProjectRoot:
		if plan.Project == nil || plan.Project.Mode != "legacy" || plan.Project.Harness != name {
			return plan, false
		}
	default:
		return plan, false
	}
	plan.Blocking, plan.Next, plan.Resumed = nil, nil, true
	plan.Reason = "completing an earlier setup from " + remote
	plan.Options = []InitOption{{Choice: InitRemote, Flag: "--remote <url>", Label: "Complete the setup from this project repository", Default: true}}
	return plan, true
}

func planRemote(plan *InitPlan, opt InitOptions) error {
	name, err := remoteName(opt.Remote)
	if err != nil {
		return err
	}
	collection := opt.Collection
	if collection == "" {
		collection = DefaultInitCollection
	}
	if !collectionNamePattern.MatchString(collection) || collection == ".bare" {
		return fmt.Errorf("invalid collection name %q", collection)
	}
	if opt.Ref != "" {
		if _, err := normalizeRepoBase(opt.Ref); err != nil {
			return fmt.Errorf("--ref: %w", err)
		}
	}
	root := plan.Directory
	plan.name, plan.Remote, plan.Ref = name, opt.Remote, opt.Ref
	plan.Target = filepath.Join(root, collection)
	owner := filepath.Join(root, ".bare", name+".git")
	_, ownerErr := os.Lstat(owner)
	_, selectionErr := os.Lstat(filepath.Join(root, RootSelectionFile))
	_, harnessErr := os.Lstat(filepath.Join(plan.Target, "harness"))
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		plan.Steps = append(plan.Steps, InitStep{Action: "create", Path: root, Detail: "the project folder"})
	}
	ref := opt.Ref
	if ref == "" {
		ref = "the default ref its registry declares"
	}
	plan.Steps = append(plan.Steps,
		InitStep{Action: "clone", Path: owner, Detail: "bare clone of " + opt.Remote + ", fetching every branch to origin/*", Done: ownerErr == nil},
		InitStep{Action: "fetch", Path: owner, Detail: "fetch origin"},
		InitStep{Action: "check", Path: owner, Detail: "it is a project repository: its .harness-repos.yml declares it and it pins a CLI release"},
		InitStep{Action: "write", Path: filepath.Join(root, RootSelectionFile), Detail: branding.Text("selects the {{command}} release the project repository pins at the project root"), Done: selectionErr == nil},
		InitStep{Action: "checkout", Path: filepath.Join(plan.Target, "harness"), Detail: "the project repository, detached at " + ref, Done: harnessErr == nil},
		InitStep{Action: "run", Path: plan.Target, Detail: "collection setup: environment, secrets links, skills with the scope seed, MCP configuration, repository init hooks, mise trust and install; a rerun repeats it, since every step of it is idempotent"},
	)
	for _, name := range plan.Kept {
		detail := "left as it is"
		if plan.KeptVersion != "" {
			detail = fmt.Sprintf("selects %s %s and is left as it is; the project repository's pin applies in collections", branding.Name(), plan.KeptVersion)
		}
		plan.Steps = append(plan.Steps, InitStep{Action: "keep", Path: filepath.Join(root, name), Detail: detail})
	}
	plan.Next = []string{
		"cd " + plan.Target,
		branding.Text("{{command}} doctor — check the new collection"),
		branding.Text("{{command}} open — open it in herdr or Rex"),
		branding.Text("{{command}} new <name> [repo ...] — from the project root, start another collection"),
	}
	return nil
}

// applyRemote sets a project up from its project repository. A rerun reuses
// an existing clone and first collection and repeats everything else: the
// fetch configuration and fetch, the root selection, the collection setup and
// mise install, all of which are idempotent.
func applyRemote(plan InitPlan) (*Context, error) {
	root := plan.Directory
	_, rootErr := os.Lstat(root)
	_, bareErr := os.Lstat(filepath.Join(root, ".bare"))
	if err := os.MkdirAll(filepath.Join(root, ".bare"), 0755); err != nil {
		return nil, err
	}
	owner := filepath.Join(root, ".bare", plan.name+".git")
	created := false
	if _, err := os.Lstat(owner); os.IsNotExist(err) {
		if _, err := gitOutput("clone", "--bare", "--quiet", plan.Remote, owner); err != nil {
			return nil, err
		}
		created = true
	} else if err != nil {
		return nil, err
	}
	if _, err := gitOutput("--git-dir="+owner, "config", "remote.origin.fetch", gitref.RemoteBranch("origin", "*").FetchSpec()); err != nil {
		return nil, err
	}
	if _, err := gitOutput("--git-dir="+owner, "fetch", "--prune", "--quiet", "origin"); err != nil {
		return nil, err
	}
	if _, err := resolveRootSource(root, plan.name); err != nil {
		if created {
			// Not a project repository: remove what this run made, the
			// clone, .bare and the project folder, but nothing older.
			_ = os.RemoveAll(owner)
			if os.IsNotExist(bareErr) {
				_ = os.Remove(filepath.Join(root, ".bare"))
			}
			if os.IsNotExist(rootErr) {
				_ = os.Remove(root)
			}
		}
		return nil, fmt.Errorf("%s is not a project repository: %w. A project repository carries .harness-repos.yml listing itself and pins a CLI release; %s harness init scaffolds one, and %s init --local starts without one", plan.Remote, err, branding.Name(), branding.Name())
	}
	if _, err := SyncRootSelection(RootSyncOptions{Root: root, Harness: plan.name, Create: true}); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(plan.Target); err == nil {
		// An earlier run created the collection and may have stopped before
		// its setup or mise install finished: repeat both.
		harness := filepath.Join(plan.Target, "harness")
		if _, err := os.Lstat(harness); err != nil {
			return nil, fmt.Errorf("%s exists without the project repository checkout; move it aside and rerun", plan.Target)
		}
		c, err := OpenCollection(plan.Target)
		if err != nil {
			return nil, fmt.Errorf("%s exists but is not a collection of this project: %w", plan.Target, err)
		}
		paths := []string{harness}
		for _, repo := range c.Registry.Repos {
			if dir := c.WorktreeDir(repo.Name); dir != harness {
				if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
					paths = append(paths, dir)
				}
			}
		}
		if err := c.prepareCollection(paths); err != nil {
			return c, err
		}
		return c, c.InstallMise()
	}
	opt := NewOptions{Slug: filepath.Base(plan.Target)}
	if plan.Ref != "" {
		opt.RepoBases = map[string]string{"harness": plan.Ref}
		opt.BaseReason = "selected with init --ref"
	}
	if _, _, err := NewCollectionAtRoot(root, opt); err != nil {
		return nil, err
	}
	c, err := OpenCollection(plan.Target)
	if err != nil {
		return nil, err
	}
	if err := c.InstallMise(); err != nil {
		return c, err
	}
	return c, nil
}

func planAdopt(plan *InitPlan, opt InitOptions) error {
	root := plan.Directory
	collection := opt.Collection
	if collection == "" {
		collection = DefaultInitCollection
	}
	name := filepath.Base(root)
	if origin, err := gitOutput("-C", root, "remote", "get-url", "origin"); err == nil {
		if derived, err := remoteName(origin); err == nil {
			name = derived
		}
	}
	branch, _ := gitOutput("-C", root, "branch", "--show-current")
	if branch == "" {
		branch = "its detached HEAD"
	}
	changes, _ := gitOutput("-C", root, "status", "--porcelain")
	dirty := 0
	if changes != "" {
		dirty = len(strings.Split(changes, "\n"))
	}
	plan.Target = filepath.Join(root, collection)
	plan.Steps = []InitStep{
		{Action: "move", Path: filepath.Join(root, ".bare", name+".git"), Detail: "the checkout's .git becomes the project's shared owner; history, refs, local branches, stashes, hooks and config stay"},
		{Action: "write", Path: filepath.Join(root, ".taba", "config", "repos.yml"), Detail: "the project registry, listing " + name},
		{Action: "write", Path: filepath.Join(root, ProjectDescriptorFile), Detail: "marks the folder as a local project root"},
		{Action: "move", Path: filepath.Join(plan.Target, name), Detail: fmt.Sprintf("the working files become a worktree of that owner, still on %s; uncommitted changes (%d paths, staged, unstaged or untracked) stay as they are", branch, dirty)},
		{Action: "write", Path: filepath.Join(plan.Target, CollectionDescriptorFile), Detail: "makes " + collection + " the project's first collection"},
	}
	plan.Next = []string{
		"adopting a checkout in place lands with #569; this version shows the plan and changes nothing",
		branding.Text("{{command}} new --standalone <folder> <path-to-this-checkout> — work on it in an ad-hoc collection today, leaving the checkout where it is"),
	}
	return nil
}

func planPromote(plan *InitPlan) error {
	c, err := OpenCollection(plan.Collection)
	if err != nil {
		return err
	}
	root := filepath.Dir(c.Collection)
	plan.Target = root
	names := make([]string, 0, len(c.Registry.Repos))
	for _, r := range c.Registry.Repos {
		names = append(names, r.Name)
	}
	listed := "no repositories yet"
	if len(names) > 0 {
		listed = strings.Join(names, ", ")
	}
	plan.Steps = []InitStep{
		{Action: "write", Path: filepath.Join(root, ProjectDescriptorFile), Detail: "marks the collection's parent folder as a local project root"},
		{Action: "write", Path: filepath.Join(root, ".taba", "config", "repos.yml"), Detail: "the project registry, copied from this collection's: " + listed},
		{Action: "keep", Path: c.Collection, Detail: "its checkouts, branches, dirty work and existing owners stay where they are"},
		{Action: "write", Path: filepath.Join(c.Collection, CollectionDescriptorFile), Detail: "makes it a member collection of that project"},
	}
	plan.Next = []string{
		"promoting an ad-hoc collection lands with #152; this version shows the plan and changes nothing",
	}
	return nil
}

// ApplyInit carries out a plan PlanInit made. Adopting and promoting only
// show their plan in this version and change nothing.
func ApplyInit(plan InitPlan) (InitPlan, error) {
	if plan.DryRun {
		return plan, nil
	}
	switch plan.Choice {
	case InitLocal:
		if err := applyLocal(plan); err != nil {
			return plan, err
		}
	case InitRemote:
		if _, err := applyRemote(plan); err != nil {
			return plan, err
		}
	case InitAdopt:
		return plan, errors.New("adopting a checkout in place is not available in this version (#569); nothing was changed. --dry-run shows the plan")
	case InitPromote:
		return plan, errors.New("promoting an ad-hoc collection is not available in this version (#152); nothing was changed. --dry-run shows the plan")
	default:
		return plan, errors.New("no choice to apply")
	}
	plan.Applied = true
	return plan, nil
}
