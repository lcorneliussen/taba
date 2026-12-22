package taba

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"taba.sh/taba/internal/branding"
)

// A project root is no collection, so a command that selects collections
// (status, catch-up) needs a selection there: member names or --all. It then
// runs from one selected member's context, marked as started at the root, so
// nothing treats that member as the caller's own collection.

// SelectionRequest is what a collection-selecting command was asked for.
// Command is its name for messages, Example a selector-free tail of a working
// invocation, such as "--dry-run" for catch-up.
type SelectionRequest struct {
	Command string
	Names   []string
	All     bool
	Example string
}

// DiscoverSelection returns the context a collection-selecting command runs
// from. Inside a collection it is DiscoverContext's. At a project root, or
// in one of its folders that is not a member, every name must be a member of
// the project and --all selects every member; without either it stops, with
// a working example, before anything is read or written: a bare root
// invocation never widens into a sweep of every member.
func DiscoverSelection(ctx context.Context, start string, req SelectionRequest) (*Context, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	location, err := DiscoverLocationContext(ctx, start)
	if err != nil || location.Kind != LocationProject || location.Collection != "" || location.Project == nil {
		return DiscoverContext(ctx, start)
	}
	root := location.Project.Root
	members, err := ProjectMemberCollections(root)
	if err != nil {
		return nil, err
	}
	if !req.All && len(req.Names) == 0 {
		return nil, projectSelectionRequired(req, members)
	}
	candidates := members
	if !req.All {
		candidates = nil
		for _, name := range req.Names {
			dir, err := projectMemberByName(ctx, root, name, members)
			if err != nil {
				return nil, err
			}
			candidates = append(candidates, dir)
		}
	} else if len(members) == 0 {
		return nil, fmt.Errorf(branding.Text("%s --all at the project root %s: the project has no member collections yet; `{{command}} new <name>` creates one"), req.Command, root)
	}
	// Any selected member can carry the run: each one reads the same project.
	// A named run starts from the first name, as it would inside it.
	var firstErr error
	for _, dir := range candidates {
		c, err := OpenCollectionContext(ctx, dir)
		if err == nil {
			c.selectedAtRoot = root
			return c, nil
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("member collection %s cannot be opened: %w", filepath.Base(dir), err)
		}
		if !req.All {
			break
		}
	}
	return nil, firstErr
}

// SelectedAtProjectRoot is the project root a selection was made from, or
// empty for a context discovered inside its collection.
func (c *Context) SelectedAtProjectRoot() string { return c.selectedAtRoot }

func projectSelectionRequired(req SelectionRequest, members []string) error {
	name := "<member>"
	if len(members) > 0 {
		name = filepath.Base(members[0])
	}
	tail := ""
	if req.Example != "" {
		tail = " " + req.Example
	}
	listed := "none yet"
	if len(members) > 0 {
		names := make([]string, len(members))
		for i, m := range members {
			names[i] = filepath.Base(m)
		}
		listed = strings.Join(names, ", ")
	}
	return fmt.Errorf(branding.Text("%s at a project root needs a member collection or --all (members: %s); run `{{command}} %s %s%s` for one member or `{{command}} %s --all%s` for every member"),
		req.Command, listed, req.Command, name, tail, req.Command, tail)
}

// projectMemberByName returns the member folder name selects, refusing a
// name that is not a member of the project at root before anything is opened.
func projectMemberByName(ctx context.Context, root, name string, members []string) (string, error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || !collectionNamePattern.MatchString(name) {
		return "", fmt.Errorf("expected a collection name, got %q", name)
	}
	dir := filepath.Join(root, name)
	for _, m := range members {
		if filepath.Base(m) == name {
			return m, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return "", fmt.Errorf("no member collection %s in the project at %s", name, root)
	}
	return "", fmt.Errorf("%s: %w of the project at %s", name, errNotProjectMember, root)
}

// ProjectMemberCollections lists the member collections of the project at
// root that discovery confirms: folders whose collection descriptor places
// them in this project. Retired folders and dot-folders are not members.
func ProjectMemberCollections(root string) ([]string, error) {
	dirs, err := projectSweepCollections(root)
	if err != nil {
		return nil, err
	}
	var members []string
	for _, dir := range dirs {
		if _, err := DiscoverLocation(dir); err == nil {
			members = append(members, dir)
		}
	}
	return members, nil
}

// memberProject is the project whose members this context's selections are
// restricted to: a local or harness project's, never a legacy workspace's.
func (c *Context) memberProject() *ProjectContext {
	if c.Project == nil || c.Project.Mode == "legacy" || c.Standalone || c.AdHoc {
		return nil
	}
	return c.Project
}

// OpenSelectedCollection opens the collection name selects in this context's
// workspace. In a project only the project's members qualify: a collection
// beside them that belongs elsewhere, such as a standalone one, is refused
// before it is opened. A legacy workspace keeps opening its siblings.
func (c *Context) OpenSelectedCollection(ctx context.Context, name string) (*Context, error) {
	dir := filepath.Join(c.Workspace, name)
	if p := c.memberProject(); p != nil {
		if location, err := DiscoverLocationContext(ctx, dir); err == nil && location.Collection != "" &&
			(!sameCanonicalPath(location.Collection, dir) || location.Project == nil || !sameCanonicalPath(location.Project.Root, p.Root)) {
			return nil, fmt.Errorf("%s: %w of the project at %s", name, errNotProjectMember, p.Root)
		}
	}
	return OpenCollectionContext(ctx, dir)
}

// errNotProjectMember refuses a named selection of a folder beside a
// project's members that belongs elsewhere, such as a standalone collection.
var errNotProjectMember = errors.New("not a member collection")
