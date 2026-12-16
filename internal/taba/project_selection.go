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

type SelectionRequest struct {
	Command string
	Names   []string
	All     bool
	Example string
}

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

func (c *Context) memberProject() *ProjectContext {
	if c.Project == nil || c.Project.Mode == "legacy" || c.Standalone || c.AdHoc {
		return nil
	}
	return c.Project
}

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

var errNotProjectMember = errors.New("not a member collection")
