package taba

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"taba.sh/taba/internal/envcompat"
)

// ProjectOwners compares a local project's registry with the owners in its
// .bare folder.
type ProjectOwners struct {
	Present []string `json:"present"`
	// Missing owners are cloned the first time a collection uses them.
	Missing []string `json:"missing"`
	// Broken entries are in .bare under a registry name but are not bare Git
	// repositories.
	Broken []string `json:"broken"`
	// Unlisted owners are in .bare without a registry entry.
	Unlisted []string `json:"unlisted"`
}

func isBareOwner(path string) bool {
	bare, err := projectSnapshotGit(path, "rev-parse", "--is-bare-repository")
	return err == nil && bare == "true"
}

// LocalProjectMembers lists the member collections of the local project at
// root.
func LocalProjectMembers(root string) ([]string, error) {
	return localProjectMembers(root, "")
}

// Repositories reads what the project's registry lists. A local project lists
// none until a repository is added.
func (p *ProjectContext) Repositories() ([]Repo, error) {
	return inspectRepositories(Location{Kind: LocationProject, Project: p}, &LocalProject{Root: p.Root, Mode: p.Mode})
}

// Owners reports which of repos have their owner in the project's .bare.
func (p *ProjectContext) Owners(repos []Repo) ProjectOwners {
	owners := ProjectOwners{Present: []string{}, Missing: []string{}, Broken: []string{}, Unlisted: []string{}}
	bare := filepath.Join(p.Root, ".bare")
	listed := map[string]bool{}
	for _, r := range repos {
		found := ""
		for _, name := range r.Names() {
			listed[name+".git"] = true
			if _, err := os.Lstat(filepath.Join(bare, name+".git")); err == nil && found == "" {
				found = filepath.Join(bare, name+".git")
			}
		}
		switch {
		case found == "":
			owners.Missing = append(owners.Missing, r.Name)
		case isBareOwner(found):
			owners.Present = append(owners.Present, r.Name)
		default:
			owners.Broken = append(owners.Broken, r.Name)
		}
	}
	entries, _ := os.ReadDir(bare)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".git") && !listed[e.Name()] {
			owners.Unlisted = append(owners.Unlisted, strings.TrimSuffix(e.Name(), ".git"))
		}
	}
	slices.Sort(owners.Unlisted)
	return owners
}

// SecretsRoot resolves the secrets root the project's collections share,
// from the project's own policy alone.
func (p *ProjectContext) SecretsRoot() (ResolvedScope, error) {
	return ReceivingContext{Project: p}.resolveEnvironment(false, false)
}

// Requires is the [compatibility] range in the project's configuration.
func (p *ProjectContext) Requires() string {
	config, _, err := p.configBytes()
	if err != nil {
		return ""
	}
	return compatibilityRequires(string(config))
}

// WTCCompat reports whether the project keeps the old names working: the
// environment decides first, then the project's configuration, as in its
// collections.
func (p *ProjectContext) WTCCompat() bool {
	if on, ok := envcompat.ParseSwitch(os.Getenv(envcompat.SwitchName)); ok {
		return on
	}
	var cfg Config
	if config, _, err := p.configBytes(); err == nil {
		if _, err := toml.Decode(string(config), &cfg); err == nil && cfg.Compat.Legacy != nil {
			return *cfg.Compat.Legacy
		}
	}
	return wtcCompatDefault
}

// VersionSelection explains which CLI release a local project pins for its
// collections: its pin file, or the root's own mise configuration that the
// collections inherit.
func (p *ProjectContext) VersionSelection() VersionSelection {
	in := versionSelectionInputs{harness: p.ConfigDir, projectRoot: p.Root, requires: p.Requires(), running: CLIVersion}
	return observeVersionSelection(in)
}
