package taba

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"taba.sh/taba/internal/gitref"
)

// localProjectRegistryHeader starts the registry of a local project. Like an
// ad-hoc collection's, it is tracked nowhere: add-repo appends to it.
const localProjectRegistryHeader = `# Repo registry of this local project — tracked nowhere.
# ` + "`taba add-repo <clone-url|path-to-checkout>`" + ` in one of its collections appends
# to it; every collection of the project can then use the repository.
schema_version: 1
repos:
`

const localProjectDescriptor = "schema_version = 1\nmode = \"local\"\n"

// LocalProject reports a member collection of a local project: one with a
// project registry under the project root and no project repository.
func (c *Context) LocalProject() bool {
	return c.Project != nil && c.Project.Mode == "local"
}

// writeCollectionDescriptor makes collection a member of the project at root.
func writeCollectionDescriptor(collection, root string) error {
	rel, err := filepath.Rel(root, collection)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("collection %s is not inside project %s", collection, root)
	}
	up := strings.Repeat("../", strings.Count(filepath.ToSlash(rel), "/")+1)
	dir := filepath.Join(collection, filepath.Dir(CollectionDescriptorFile))
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	content := fmt.Sprintf("schema_version = 1\nproject = %q\n", strings.TrimSuffix(up, "/"))
	return writeNewFile(filepath.Join(collection, CollectionDescriptorFile), content)
}

// writeNewFile creates path with content and refuses to replace a file.
func writeNewFile(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// NewCollectionInLocalProject creates a collection from a local project's
// root. The project's own registry and configuration create it; no other
// collection is consulted, so the first collection works like any later one.
func NewCollectionInLocalProject(root string, opt NewOptions) (NewResult, *Context, error) {
	result := NewResult{}
	p, err := OpenProject(root)
	if err != nil {
		return result, nil, err
	}
	if p.Mode != "local" {
		return result, nil, fmt.Errorf("%s is a %s project, not a local one", p.Root, p.Mode)
	}
	if err := validateNewBaseInputs(opt); err != nil {
		return result, nil, err
	}
	name, err := plannedCollectionName(opt)
	if err != nil {
		return result, nil, err
	}
	target := filepath.Join(p.Root, name)
	if _, err := os.Lstat(target); err == nil {
		return result, nil, fmt.Errorf("collection already exists: %s", target)
	} else if !os.IsNotExist(err) {
		return result, nil, err
	}
	if err := os.Mkdir(target, 0755); err != nil {
		return result, nil, err
	}
	// cleanup removes only what this call made, and only while the folder
	// holds nothing but the membership descriptor.
	cleanup := func() {
		if onlyDescriptor(target) {
			_ = os.RemoveAll(target)
		}
	}
	if err := writeCollectionDescriptor(target, p.Root); err != nil {
		cleanup()
		return result, nil, err
	}
	creating, err := openCollection(target, true)
	if err != nil {
		cleanup()
		return result, nil, err
	}
	creating.harnessProvisioned = true
	result, err = creating.NewCollection(opt)
	if err != nil {
		cleanup()
	}
	return result, creating, err
}

// onlyDescriptor reports whether a collection folder holds nothing but its
// membership descriptor.
func onlyDescriptor(collection string) bool {
	entries, err := os.ReadDir(collection)
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Dir(CollectionDescriptorFile) {
		return false
	}
	inner, err := os.ReadDir(filepath.Join(collection, filepath.Dir(CollectionDescriptorFile)))
	return err == nil && len(inner) == 1 && inner[0].Name() == filepath.Base(CollectionDescriptorFile)
}

// registerProjectRepo resolves a spec to a repository of this collection's
// local project, recording a new one in the project registry. Its owner is
// the project's .bare/<name>.git, so every collection of the project shares
// it; a checkout given by path seeds that owner and stays where it is.
func (c *Context) registerProjectRepo(opt AdHocRepoOptions) (Repo, error) {
	if opt.Name == "" {
		if repo, err := c.Repository(opt.Spec); err == nil {
			if opt.Target != "" && repo.DefaultRef != gitref.RemoteBranch("origin", opt.Target).Short() {
				return Repo{}, fmt.Errorf("%s is already registered with development tip %s", repo.Name, repo.DefaultRef)
			}
			return repo, nil
		}
		if validRepoName.MatchString(opt.Spec) {
			if _, err := os.Stat(opt.Spec); err != nil {
				return Repo{}, fmt.Errorf("unknown repository %q: this project does not list it; pass a clone URL or a path to a checkout the first time", opt.Spec)
			}
		}
	}
	repo, err := describeRemoteSpec(opt.Spec, opt.Name)
	if err != nil {
		return Repo{}, err
	}
	checkout := repo.Owner
	repo.Owner = ""
	if repo.Name == "harness" {
		return Repo{}, fmt.Errorf("the name harness is reserved; choose another with --name")
	}
	if existing, err := c.Repository(repo.Name); err == nil {
		if existing.Remote != repo.Remote {
			return Repo{}, fmt.Errorf("the name %s already stands for %s in this project; choose another with --name", existing.Name, existing.Remote)
		}
		if opt.Target != "" && existing.DefaultRef != gitref.RemoteBranch("origin", opt.Target).Short() {
			return Repo{}, fmt.Errorf("%s is already registered with development tip %s", existing.Name, existing.DefaultRef)
		}
		return existing, nil
	}
	target := opt.Target
	if target == "" {
		suggested, err := remoteDefaultBranch(repo.Remote)
		if err != nil {
			return Repo{}, err
		}
		target = suggested
		if opt.Ask != nil {
			if target, err = opt.Ask(repo.Name, suggested); err != nil {
				return Repo{}, err
			}
			if target == "" {
				target = suggested
			}
		}
	}
	if _, err := gitOutput("check-ref-format", "--branch", target); err != nil {
		return Repo{}, fmt.Errorf("invalid target branch %q", target)
	}
	heads, err := gitOutput("ls-remote", "--heads", repo.Remote, gitref.LocalBranch(target).String())
	if err != nil {
		return Repo{}, err
	}
	if heads == "" {
		return Repo{}, fmt.Errorf("%s has no branch %s", repo.Remote, target)
	}
	repo.DefaultRef = gitref.RemoteBranch("origin", target).Short()
	if checkout != "" {
		if err := c.seedProjectOwner(repo, checkout); err != nil {
			return Repo{}, err
		}
	}
	if err := appendRegistryEntry(c.registryPath(), repo); err != nil {
		return Repo{}, err
	}
	if err := c.load(); err != nil {
		return Repo{}, err
	}
	return c.Repository(repo.Name)
}

// seedProjectOwner makes the project's owner of repo from an existing local
// checkout's objects, then points its origin at the checkout's origin. The
// checkout itself is not moved or changed.
func (c *Context) seedProjectOwner(repo Repo, checkout string) error {
	// The registry does not list repo yet: this is where bareFor will find it.
	bare := filepath.Join(c.Workspace, ".bare", repo.Name+".git")
	if _, err := os.Lstat(bare); err == nil {
		return nil // ensureBare reuses and fetches an existing owner.
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(bare), 0755); err != nil {
		return err
	}
	if _, err := gitOutput("clone", "--bare", "--quiet", checkout, bare); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"remote", "set-url", "origin", repo.Remote},
		{"config", "remote.origin.fetch", gitref.RemoteBranch("origin", "*").FetchSpec()},
	} {
		if _, err := gitOutput(append([]string{"--git-dir=" + bare}, args...)...); err != nil {
			_ = os.RemoveAll(bare)
			return err
		}
	}
	return nil
}
