package taba

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/envcompat"
)

// Repo is one registry entry. Aliases are earlier names of a renamed
// repository: existing folders, bare owners, enlistments and service files
// under an alias keep working.
type Repo struct {
	Name          string         `yaml:"name" json:"name"`
	Remote        string         `yaml:"remote" json:"remote"`
	DefaultRef    string         `yaml:"default_ref" json:"default_ref"`
	PortOffset    *int           `yaml:"port_offset" json:"port_offset,omitempty"`
	Role          string         `yaml:"role" json:"role,omitempty"`
	IssuesPrefix  string         `yaml:"issues_prefix" json:"issues_prefix,omitempty"`
	ProductionRef string         `yaml:"production_ref" json:"production_ref,omitempty"`
	ReleaseRef    string         `yaml:"release_ref" json:"release_ref,omitempty"`
	ProdPaths     []string       `yaml:"prod_paths" json:"prod_paths,omitempty"`
	IDE           string         `yaml:"ide" json:"ide,omitempty"`
	MergeStrategy string         `yaml:"merge_strategy" json:"merge_strategy,omitempty"`
	Owner         string         `yaml:"owner" json:"owner,omitempty"` // ad-hoc only: an existing checkout's Git dir
	Aliases       []string       `yaml:"aliases" json:"aliases,omitempty"`
	Extra         map[string]any `yaml:",inline" json:"extra,omitempty"`
}

// Answers reports whether name is this repository's name or one of its aliases.
func (r Repo) Answers(name string) bool {
	if r.Name == name {
		return true
	}
	for _, alias := range r.Aliases {
		if alias == name {
			return true
		}
	}
	return false
}

// Names lists the repository's name first, then its aliases.
func (r Repo) Names() []string {
	return append([]string{r.Name}, r.Aliases...)
}

type Registry struct {
	SchemaVersion int               `yaml:"schema_version" json:"schema_version"`
	Repos         []Repo            `yaml:"repos" json:"repos"`
	Repositories  []Repo            `yaml:"repositories" json:"-"`
	Selected      []Repo            `yaml:"selected" json:"-"`
	NonDefault    map[string][]Repo `yaml:"non_default" json:"-"`
}
type Config struct {
	Dev struct {
		AutoSource string `toml:"auto_source"`
	} `toml:"dev"`
	Harness struct {
		Name string `toml:"name"`
	} `toml:"harness"`
	Herdr struct {
		Session string `toml:"session"`
	} `toml:"herdr"`
	Compatibility struct {
		Requires string `toml:"requires"`
	} `toml:"compatibility"`
	Mise struct {
		Tools    map[string]string `toml:"tools"`
		Settings any               `toml:"settings"`
	} `toml:"mise"`
	AgentEnv struct {
		PrependPaths []string `toml:"prepend_paths"`
	} `toml:"agent_env"`
	Secrets SecretPolicy `toml:"secrets"`
	Runtime struct {
		Backend string `toml:"backend"`
		Binary  string `toml:"binary"`
		// Declarations and HealthPath: see runtime_paths.go.
		Declarations []string `toml:"declarations"`
		HealthPath   string   `toml:"health_path"`
	} `toml:"runtime"`
	Requirements struct {
		// Ignore lists `<repo>:<path>` examples, path.Match patterns allowed,
		// that default requirements discovery skips. See
		// docs/configuration-requirements.md.
		Ignore []string `toml:"ignore"`
	} `toml:"requirements"`
	Compat struct {
		// Legacy keeps the old names working: old variables, skill shims and
		// the other conventions in conventions.go. Unset means on during
		// 0.2.x; see WTCCompat.
		Legacy *bool `toml:"wtc"` // taba:allow-wtc: compat switch, goes in 0.3
	} `toml:"compat"`
	Status struct {
		// ReturnMerged lets a status refresh return a clean worktree whose
		// PR it sees merged to the development tip. Unset means on.
		ReturnMerged *bool `toml:"return_merged"`
	} `toml:"status"`
	// OpenClaw is set in a gateway's collection folder only.
	OpenClaw struct {
		// Harness names the gateway-configured harness of the collection,
		// HarnessRemote its repository.
		Harness       string `toml:"harness"`
		HarnessRemote string `toml:"harness_remote"`
		HarnessRef    string `toml:"harness_ref"`
	} `toml:"openclaw"`
}
type Context struct {
	readCtx                  context.Context
	statusIdentityCache      *statusGitMemo
	runtimeDeclarationsCache *runtimeDeclarationCache
	Collection               string          `json:"collection"`
	Harness                  string          `json:"harness"`
	Workspace                string          `json:"workspace"`
	Registry                 Registry        `json:"registry"`
	Config                   Config          `json:"-"`
	ConfigRoot               string          `json:"config_root"`
	Project                  *ProjectContext `json:"project,omitempty"`
	creatingReceiver         bool
	// harnessProvisioned marks a root creation whose collection folder, and
	// in a harness project its harness checkout, already exist; see
	// NewCollectionAtRoot and NewCollectionInLocalProject.
	harnessProvisioned bool
	// ownerFetches is set only while NewCollection runs; see prefetchOwners.
	ownerFetches *ownerFetches
	// progress is set only while NewCollection or AddRepositories runs for a
	// caller that asked for it; see reportProgress.
	progress func(step string)
	// AdHoc marks a collection without a harness repository. Its Harness is the
	// collection-local config directory and its registry is tracked nowhere.
	AdHoc bool `json:"ad_hoc,omitempty"`
	// Standalone marks status's context for one ordinary Git checkout outside
	// every collection; see OpenStandaloneContext.
	Standalone bool `json:"standalone,omitempty"`
	// StatusProgress receives human-readable collector steps. It is nil for
	// callers that only need the snapshot.
	StatusProgress  func(string) `json:"-"`
	previewPortBase *int
	// statusSweep marks a collection read by another collection's status
	// sweep, which reads its services itself with its own trusted binary.
	statusSweep bool
	// selectedAtRoot is the project root a selection was made from: this
	// member then only carries the run and is not the caller's own
	// collection. See DiscoverSelection.
	selectedAtRoot string
}

var validRepoName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
var errNotInCollection = errors.New("not inside a worktree collection (harness/.harness-repos.yml not found)")

// Read only the dev convention before requiring a populated registry. Older
// one-shot dev collections can legitimately have no registered repositories.
func devAutoSource(collection string) (string, error) {
	harness := filepath.Join(collection, "harness")
	config, err := collectionDirectoryInput(collection, "config")
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(config); err == nil {
		harness = config
	} else if !os.IsNotExist(err) {
		return "", err
	}
	file, err := configInput(harness)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(file); os.IsNotExist(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	var cfg Config
	if _, err := toml.DecodeFile(file, &cfg); err != nil {
		return "", err
	}
	return cfg.Dev.AutoSource, nil
}

func Discover(start string) (*Context, error) { return DiscoverContext(context.Background(), start) }

func DiscoverContext(ctx context.Context, start string) (*Context, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	location, err := DiscoverLocationContext(ctx, start)
	if err != nil {
		return nil, err
	}
	if location.Collection == "" {
		if location.Kind == LocationUninitialized {
			return nil, fmt.Errorf(branding.Text("%w; `{{command}} init` sets a project up here, `{{command}} new --standalone [directory]` makes one ad-hoc collection"), errNotInCollection)
		}
		return nil, fmt.Errorf("%w; select an explicit collection for this command", errNotInCollection)
	}
	abs, err := filepath.Abs(start)
	if err != nil {
		return nil, err
	}
	for candidate := abs; ; candidate = filepath.Dir(candidate) {
		if sameCanonicalPath(candidate, location.Collection) {
			return OpenCollectionContext(ctx, candidate)
		}
		if candidate == filepath.Dir(candidate) {
			break
		}
	}
	return OpenCollectionContext(ctx, location.Collection)
}

func OpenCollection(dir string) (*Context, error) { return openCollection(dir, false) }

func OpenCollectionContext(ctx context.Context, dir string) (*Context, error) {
	return openCollectionContext(ctx, dir, false)
}

func openCollection(dir string, creating bool) (*Context, error) {
	return openCollectionContext(context.Background(), dir, creating)
}

func openCollectionContext(ctx context.Context, dir string, creating bool) (*Context, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if RetiredFolder(abs) {
		return nil, retiredFolderError(abs)
	}
	location, err := DiscoverLocationContext(ctx, abs)
	if err != nil {
		return nil, err
	}
	if location.Collection == "" || !sameCanonicalPath(location.Collection, abs) {
		return nil, fmt.Errorf("not a collection")
	}
	c := &Context{readCtx: ctx, Collection: abs, Workspace: filepath.Dir(abs), Project: location.Project, creatingReceiver: creating}
	if location.Project != nil {
		if location.Project.Mode == "legacy" {
			c.Harness = filepath.Join(abs, "harness")
		} else {
			c.Workspace, c.Harness = location.Project.Root, location.Project.ConfigDir
		}
	} else {
		c.AdHoc = true
		c.Harness, err = collectionDirectoryInput(abs, "config")
		if err != nil {
			return nil, err
		}
	}
	if err := c.load(); err != nil {
		return nil, err
	}
	return c, ctx.Err()
}

// registryPath is the tracked registry of a harness or the local registry of
// an ad-hoc collection.
func (c *Context) registryPath() string {
	if c.Project != nil && c.Project.Mode != "legacy" && c.Project.RegistryPath != "" {
		return c.Project.RegistryPath
	}
	if c.AdHoc {
		return filepath.Join(c.Harness, adHocRegistryFile)
	}
	return filepath.Join(c.Harness, ".harness-repos.yml")
}

// ParseRegistry reads a .harness-repos.yml, in any of its layouts, into one
// list of repositories. It does not validate the entries.
func ParseRegistry(b []byte) (Registry, error) {
	var r Registry
	if err := yaml.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("registry: %w", err)
	}
	if len(r.Repos) == 0 {
		r.Repos = r.Repositories
	}
	if len(r.Repos) == 0 {
		r.Repos = append(r.Repos, r.Selected...)
		categories := make([]string, 0, len(r.NonDefault))
		for name := range r.NonDefault {
			categories = append(categories, name)
		}
		sort.Strings(categories)
		for _, name := range categories {
			r.Repos = append(r.Repos, r.NonDefault[name]...)
		}
	}
	return r, nil
}

func (c *Context) load() error {
	return c.rangeExclusion(c.loadFiles())
}

func (c *Context) loadFiles() error {
	receiver, err := c.receivingContext()
	if err != nil {
		return err
	}
	scope, err := receiver.resolve(!c.creatingReceiver)
	if err != nil {
		return err
	}
	c.ConfigRoot = scope.Root
	var b []byte
	if c.Project != nil && c.Project.Source.Owner != "" {
		b, _, err = c.Project.snapshotFile(".harness-repos.yml", ".harness-repos.yml")
		if err != nil {
			return err
		}
		if b == nil {
			return fmt.Errorf("project snapshot registry is missing")
		}
	} else {
		registry := c.registryPath()
		resolved, err := canonicalPath(registry)
		if err != nil || !withinPath(scope.OwnerRoot, resolved) {
			return fmt.Errorf("registry escapes receiving owner")
		}
		if info, err := os.Stat(registry); err != nil {
			return err
		} else if !info.Mode().IsRegular() {
			return fmt.Errorf("registry must be a regular file")
		}
		b, err = os.ReadFile(registry)
		if err != nil {
			return err
		}
	}
	if c.Registry, err = ParseRegistry(b); err != nil {
		return err
	}
	if !c.AdHoc {
		// Only a local registry may point at an owner; elsewhere the key stays
		// opaque metadata, as before ad-hoc collections existed.
		for i, r := range c.Registry.Repos {
			if r.Owner != "" {
				if r.Extra == nil {
					c.Registry.Repos[i].Extra = map[string]any{}
				}
				c.Registry.Repos[i].Extra["owner"], c.Registry.Repos[i].Owner = r.Owner, ""
			}
		}
	}
	if len(c.Registry.Repos) == 0 && !c.AdHoc && (c.Project == nil || c.Project.Mode != "local") {
		return errors.New("registry contains no repositories")
	}
	seen := map[string]bool{}
	portKeys := map[string]bool{}
	for _, r := range c.Registry.Repos {
		if !validRepoName.MatchString(r.Name) || seen[r.Name] {
			return fmt.Errorf("invalid or repeated repository name %q", r.Name)
		}
		seen[r.Name] = true
		for _, alias := range r.Aliases {
			if !validRepoName.MatchString(alias) || alias == "harness" || seen[alias] {
				return fmt.Errorf("invalid or repeated alias %q of %s", alias, r.Name)
			}
			seen[alias] = true
		}
		if r.PortOffset != nil {
			if *r.PortOffset < 0 || *r.PortOffset >= 100 {
				return fmt.Errorf("port_offset outside collection block for %s", r.Name)
			}
			for _, name := range r.Names() {
				key := portKey(name)
				if portKeys[key] {
					return fmt.Errorf("duplicate port variable %s", key)
				}
				portKeys[key] = true
			}
		}
		// Preserve harness-specific metadata for commands that understand it.
		// Unrecognized fields do not make basic env/doctor operations unusable.
	}
	if c.Project != nil && c.Project.Source.Owner != "" {
		data, _, err := c.Project.configBytes()
		if err != nil {
			return err
		}
		if _, err := toml.Decode(string(data), &c.Config); err != nil {
			return fmt.Errorf("invalid project snapshot config")
		}
	} else {
		cfg, err := configInput(c.Harness)
		if err != nil {
			return fmt.Errorf("config: %w", err)
		}
		if info, err := os.Stat(cfg); err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("config must be a regular file")
			}
			if _, err := toml.DecodeFile(cfg, &c.Config); err != nil {
				return fmt.Errorf("config: %w", err)
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("config: %w", err)
		}
	}
	envcompat.SettleLegacy(c.WTCCompat())
	return nil
}

// reportProgress names the slow step c is starting, for a terminal's progress
// line, if a caller listens. An empty step means something is about to write
// to the terminal (a hook, a warning): hide the line until the next named
// step. It never changes what the operation does.
func (c *Context) reportProgress(step string) {
	if c != nil && c.progress != nil {
		c.progress(step)
	}
}

// withProgress returns c, or a copy of it that reports progress to report.
// The caller's context is left as it was.
func (c *Context) withProgress(report func(string)) *Context {
	if report == nil || c == nil {
		return c
	}
	scoped := *c
	scoped.progress = report
	return &scoped
}
