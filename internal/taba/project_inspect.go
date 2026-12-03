package taba

import (
	"fmt"
	"os"
	"path/filepath"
)

// ProjectInspectionScope says how far a local inspection looked. Local
// discovery only knows the project that encloses a directory: there is no
// machine-wide record of projects, and nothing is scanned to invent one.
const ProjectInspectionScope = "enclosing"

// LocalProject is a project found by read-only local discovery.
type LocalProject struct {
	Name      string `json:"name"`
	Root      string `json:"root"`
	Mode      string `json:"mode"`
	ConfigDir string `json:"config_dir,omitempty"`
	// Registry is the file whose repositories show reports, or
	// <owner>@<commit>:<file> when it is read from a harness snapshot. In a
	// legacy member collection it is that collection's own worktree copy.
	Registry string         `json:"registry,omitempty"`
	Source   *ProjectSource `json:"source,omitempty"`
	// Harness names the harness owner of a legacy project root.
	Harness string `json:"harness,omitempty"`
}

// ProjectRepository is one repository a project's registry lists.
type ProjectRepository struct {
	Name       string   `json:"name"`
	Aliases    []string `json:"aliases,omitempty"`
	Remote     string   `json:"remote"`
	DefaultRef string   `json:"default_ref,omitempty"`
	Role       string   `json:"role,omitempty"`
}

// ProjectInspection describes a directory's place in the local project model:
// a project root, a member collection of a project, a standalone ad-hoc
// collection, or an uninitialized directory. For conflicting or incomplete
// metadata InspectProject returns an error with Location set and no Project.
type ProjectInspection struct {
	Source     string       `json:"source"`
	Scope      string       `json:"scope"`
	Directory  string       `json:"directory"`
	Location   LocationKind `json:"location"`
	Collection string       `json:"collection,omitempty"`
	// Project is the enclosing project; nil for an ad-hoc collection, an
	// uninitialized directory, or a conflicting or incomplete location.
	Project *LocalProject `json:"project,omitempty"`
	// Repos is what the governing registry lists: a project root's own (for a
	// legacy root, read from its harness owner's snapshot), the project's for a
	// member collection with a descriptor, and the collection's own for an
	// ad-hoc collection or a member collection in the legacy layout, which
	// reads its project repository worktree.
	Repos []ProjectRepository `json:"repos"`
	// RegistryError explains why Repos could not be read.
	RegistryError string `json:"registry_error,omitempty"`
	// SharedOwners is set for an uninitialized directory under a folder
	// holding .bare/ shared owners: possibly a project root whose harness is
	// not recorded yet.
	SharedOwners string `json:"shared_owners,omitempty"`
}

// InspectProject reports the location of dir and, with repos, what its
// registry lists. It is read-only: it fetches nothing, writes no descriptor
// and never adopts a checkout.
func InspectProject(dir string, repos bool) (ProjectInspection, error) {
	result := ProjectInspection{Source: "local", Scope: ProjectInspectionScope, Directory: dir, Repos: []ProjectRepository{}}
	if canonical, err := canonicalPath(dir); err == nil {
		result.Directory = canonical
	}
	location, err := DiscoverLocation(dir)
	result.Location = location.Kind
	if err != nil {
		return result, err
	}
	result.Collection = location.Collection
	switch {
	case location.Project != nil:
		p := location.Project
		result.Project = &LocalProject{Name: filepath.Base(p.Root), Root: p.Root, Mode: p.Mode, ConfigDir: p.ConfigDir, Registry: p.RegistryPath}
		if p.Source != (ProjectSource{}) {
			source := p.Source
			result.Project.Source = &source
			if p.Source.Owner != "" {
				result.Project.Registry = p.Source.Owner + "@" + p.Source.Ref + ":.harness-repos.yml"
			}
		}
	case location.Kind == LocationUninitialized:
		// A legacy project root has no descriptor: its generated root
		// selection names the harness owner new collections start from.
		root, ok := FindProjectRoot(dir)
		if !ok {
			result.SharedOwners = sharedOwnersRoot(result.Directory)
			return result, nil
		}
		result.Location = LocationProject
		result.Project = &LocalProject{Name: filepath.Base(root), Root: root, Mode: "legacy"}
		if recorded, _, err := readRootSelection(root); err == nil && recorded != nil {
			result.Project.Harness = recorded.Harness
		}
	}
	if !repos || result.Location == LocationUninitialized {
		return result, nil
	}
	list, err := inspectRepositories(location, result.Project)
	if err != nil {
		result.RegistryError = err.Error()
		return result, nil
	}
	for _, r := range list {
		result.Repos = append(result.Repos, ProjectRepository{Name: r.Name, Aliases: r.Aliases, Remote: r.Remote, DefaultRef: r.DefaultRef, Role: r.Role})
	}
	return result, nil
}

// inspectRepositories reads the registry that governs location. An ad-hoc or
// legacy collection has its own and is opened as every command opens it. A
// project root and a member collection with a descriptor read the project's
// registry or harness snapshot the same way, so both report a local project
// without repos.yml as listing nothing. A legacy root records the snapshot it
// read in project.Registry.
func inspectRepositories(location Location, project *LocalProject) ([]Repo, error) {
	if location.Collection != "" && (location.Project == nil || location.Project.Mode == "legacy") {
		c, err := OpenCollection(location.Collection)
		if err != nil {
			return nil, err
		}
		return c.Registry.Repos, nil
	}
	if project == nil {
		return nil, nil
	}
	if project.Mode == "legacy" {
		if project.Harness == "" {
			return nil, fmt.Errorf("the project root records no harness owner")
		}
		source, err := resolveRootSource(project.Root, project.Harness)
		if err != nil {
			return nil, err
		}
		owner := filepath.Join(project.Root, source.Owner)
		p := &ProjectContext{Source: ProjectSource{Owner: owner, Ref: source.Commit}}
		project.Registry = owner + "@" + source.Commit + ":.harness-repos.yml"
		return snapshotRepositories(p)
	}
	p := location.Project
	if p.Source.Owner != "" {
		return snapshotRepositories(p)
	}
	resolved, err := canonicalPath(p.RegistryPath)
	if err != nil || !withinPath(p.Root, resolved) {
		return nil, fmt.Errorf("project registry escapes the project")
	}
	info, err := os.Stat(p.RegistryPath)
	if os.IsNotExist(err) && p.Mode == "local" {
		// A local project lists no repositories until one is added.
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read the project registry: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("project registry must be a regular file")
	}
	data, err := os.ReadFile(p.RegistryPath)
	if err != nil {
		return nil, fmt.Errorf("cannot read the project registry: %w", err)
	}
	registry, err := ParseRegistry(data)
	return registry.Repos, err
}

func snapshotRepositories(p *ProjectContext) ([]Repo, error) {
	data, _, err := p.snapshotFile(".harness-repos.yml", ".harness-repos.yml")
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("the harness snapshot has no .harness-repos.yml")
	}
	registry, err := ParseRegistry(data)
	return registry.Repos, err
}

// sharedOwnersRoot is the nearest folder holding a .bare directory, the same
// boundary FindProjectRoot stops at.
func sharedOwnersRoot(dir string) string {
	for {
		if info, err := os.Lstat(filepath.Join(dir, ".bare")); err == nil && info.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}
