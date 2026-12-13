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
	InitAdHocFolder       InitPlace = "ad-hoc-collections"
)

// InitChoice is one way to initialize, each with its own flag.
type InitChoice string

const (
	InitLocal   InitChoice = "local"
	InitRemote  InitChoice = "remote"
	InitAdopt   InitChoice = "adopt"
	InitPromote InitChoice = "promote"
	InitJoin    InitChoice = "join"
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
	// RootPin is the CLI release the project root's own files select for a
	// promotion, join or attach, with the update the plan makes when it is
	// too old to run the project.
	RootPin *RootPin `json:"root_pin,omitempty"`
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
	// Target is the collection folder that a remote setup or an adoption
	// creates.
	Target string `json:"target,omitempty"`
	// Resumed marks a setup that completes an earlier, interrupted one.
	Resumed bool `json:"resumed,omitempty"`
	// Adopt details adopting a checkout: what moves, what stays, and the
	// ignored files that may move to scoped configuration.
	Adopt       *AdoptPlan   `json:"adopt,omitempty"`
	Promote     *PromotePlan `json:"promote,omitempty"`
	Joins       []*JoinPlan  `json:"joins,omitempty"`
	name        string
	promoteRoot string
}

// InitOptions selects what init plans and does.
type InitOptions struct {
	Dir        string
	Choice     InitChoice
	Remote     string
	Collection string
	Ref        string
	// Config selects ignored files of a checkout to adopt into scoped
	// configuration.
	Config []string
	DryRun bool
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
	// An interrupted adoption is recognized before the project inspection:
	// part way it may look like a project root or like an unrelated folder.
	if resumableAdopt(&plan) {
		return plan, nil
	}
	if resumablePromote(&plan) || resumableJoin(&plan) {
		return plan, nil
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
		if plan.Project != nil && plan.Project.Mode == "local" {
			plan.Next = append(plan.Next, branding.Text("{{command}} init --remote <url> — attach an existing project repository, keeping this project's owners and checkouts"))
			if joinable := joinableCollections(plan.Directory); len(joinable) > 0 {
				plan.Reason = fmt.Sprintf("this is a project root, and ad-hoc collections beside its members can join it: %s", strings.Join(joinable, ", "))
				plan.Options = append(plan.Options, InitOption{Choice: InitJoin, Flag: "--join", Label: "Join these ad-hoc collections to the project, keeping their checkouts and local work", Default: true})
			}
		}
		return plan, nil
	case LocationCollection:
		plan.Place = InitMemberCollection
		plan.Reason = "this is a collection of a project: nothing to initialize"
		plan.Next = initializedNext(plan.Collection)
		return plan, nil
	case LocationAdHoc:
		plan.Place = InitAdHocCollection
		if root, ok := localProjectRoot(filepath.Dir(plan.Collection)); ok {
			plan.Reason = "this ad-hoc collection sits in the local project at " + root
			plan.Options = append(plan.Options, InitOption{Choice: InitJoin, Flag: "--join", Label: "Join the project as a member collection, keeping its checkouts, branches and uncommitted work", Default: true})
			return plan, nil
		}
		plan.Options = append(plan.Options, InitOption{Choice: InitPromote, Flag: "--promote", Label: "Promote this ad-hoc collection to a local project, keeping its checkouts, branches and uncommitted work", Default: true})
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
		if blocking := adoptBlockers(plan.Directory); len(blocking) > 0 {
			plan.Blocking = blocking
			plan.Reason = "this checkout cannot be adopted in place: " + strings.Join(blocking, "; ") + ". Nothing was changed"
			plan.Next = []string{branding.Text("{{command}} new --standalone <folder> " + plan.Directory + " — work on it in an ad-hoc collection instead, leaving the checkout where it is")}
			return plan, nil
		}
		plan.Options = append(plan.Options, InitOption{Choice: InitAdopt, Flag: "--adopt", Label: "Adopt this checkout in place into a local project, keeping local work; attach a project repository now with --remote <url> or later", Default: true})
		return plan, nil
	}
	plan.Kept, plan.Blocking, err = folderContents(plan.Directory)
	if err != nil {
		return plan, err
	}
	plan.KeptVersion = keptCLIVersion(plan.Directory, plan.Kept)
	if collections := AdHocCollectionsIn(plan.Directory); len(collections) > 0 {
		plan.Place, plan.Blocking = InitAdHocFolder, nil
		plan.Reason = "this folder holds ad-hoc collections: " + strings.Join(collections, ", ")
		plan.Options = append(plan.Options, InitOption{Choice: InitPromote, Flag: "--promote", Label: "Promote them together into a local project in this folder, each staying where it is with its checkouts and local work", Default: true})
		return plan, nil
	}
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

// keptCLIVersion is the CLI release the kept version-manager files select,
// from the first in mise's order that names the CLI.
func keptCLIVersion(dir string, kept []string) string {
	kept = slices.Clone(kept)
	slices.SortStableFunc(kept, func(a, b string) int {
		return slices.Index(rootPinFiles, a) - slices.Index(rootPinFiles, b)
	})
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
		} else if plan.Place == InitProjectRoot && plan.Project != nil && plan.Project.Mode == "local" {
			if opt.Collection != "" || opt.Ref != "" {
				return plan, errors.New("attaching a project repository keeps the existing collections: --collection and --ref do not apply")
			}
			plan.Choice = InitRemote
			plan.Reason = "attaching a project repository to this local project"
			return plan, planAttach(&plan, opt.Remote, nil)
		}
	}
	if len(opt.Config) > 0 && opt.Choice != InitAdopt {
		return plan, errors.New("--config applies to --adopt")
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
		err = planPromote(&plan, opt)
	case InitJoin:
		err = planJoin(&plan, opt)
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
	case InitAdHocFolder:
		return "a folder of ad-hoc collections"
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
		var refused *SecretRefusalError
		if err := deferSecretRefusal(c.prepareCollection(paths), &refused); err != nil {
			return c, JoinSecretRefusal(err, refused)
		}
		return c, errors.Join(c.InstallMise(), refusalError(refused))
	}
	opt := NewOptions{Slug: filepath.Base(plan.Target)}
	if plan.Ref != "" {
		opt.RepoBases = map[string]string{"harness": plan.Ref}
		opt.BaseReason = "selected with init --ref"
	}
	var refused *SecretRefusalError
	_, _, newErr := NewCollectionAtRoot(root, opt)
	if err := deferSecretRefusal(newErr, &refused); err != nil {
		return nil, JoinSecretRefusal(err, refused)
	}
	c, err := OpenCollection(plan.Target)
	if err != nil {
		return nil, err
	}
	return c, errors.Join(c.InstallMise(), refusalError(refused))
}

func ApplyInit(plan InitPlan) (InitPlan, error) {
	if plan.DryRun {
		return plan, nil
	}
	var refused *SecretRefusalError
	switch plan.Choice {
	case InitLocal:
		if err := deferSecretRefusal(applyLocal(plan), &refused); err != nil {
			return plan, JoinSecretRefusal(err, refused)
		}
	case InitRemote:
		if plan.Place == InitProjectRoot && plan.Project != nil && plan.Project.Mode == "local" {
			if err := deferSecretRefusal(applyAttach(plan.Directory, plan.Remote, nil), &refused); err != nil {
				return plan, JoinSecretRefusal(err, refused)
			}
			break
		}
		_, remoteErr := applyRemote(plan)
		if err := deferSecretRefusal(remoteErr, &refused); err != nil {
			return plan, JoinSecretRefusal(err, refused)
		}
	case InitAdopt:
		if err := deferSecretRefusal(applyAdopt(plan), &refused); err != nil {
			return plan, JoinSecretRefusal(err, refused)
		}
	case InitPromote:
		if err := deferSecretRefusal(applyPromote(plan), &refused); err != nil {
			return plan, JoinSecretRefusal(err, refused)
		}
		stale := []string{filepath.Join(plan.Promote.Source, ".config")}
		for _, jp := range plan.Joins {
			stale = append(stale, jp.Secrets)
		}
		restore := withoutStaleRoots(stale...)
		err := deferSecretRefusal(applyJoins(plan.Joins), &refused)
		restore()
		if err != nil {
			return plan, JoinSecretRefusal(fmt.Errorf("the project at %s is set up with %s, but not every ad-hoc collection beside it joined: %w", plan.Promote.Root, plan.Promote.Name, err), refused)
		}
	case InitJoin:
		if err := updateRootPin(plan.Directory, plan.RootPin); err != nil {
			return plan, err
		}
		if err := deferSecretRefusal(applyJoins(plan.Joins), &refused); err != nil {
			return plan, JoinSecretRefusal(err, refused)
		}
	default:
		return plan, errors.New("no choice to apply")
	}
	plan.Applied = true
	return plan, refusalError(refused)
}
