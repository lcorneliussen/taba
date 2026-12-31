package taba

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"taba.sh/taba/internal/branding"
)

type SelectionRequest struct {
	Command   string
	Names     []string
	All       bool
	NamesOnly bool
	Example   string
}

type projectMember struct {
	name, dir string
	err       error
}

type selectionRefusal struct {
	name, reason string
	err          error
}

type selectionError struct {
	refusals []selectionRefusal
	members  string
	listed   int
	hint     string
}

var errNotProjectMember = errors.New("not a member collection")

var plainSelectionName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func (e *selectionError) Error() string {
	refused := make([]string, len(e.refusals))
	for i, r := range e.refusals {
		refused[i] = r.err.Error()
	}
	text := strings.Join(refused, "; ") + " (members: " + e.members + ")"
	if e.listed > 1 {
		text += "; none of the named collections was selected"
	}
	return text + e.hint
}

func (e *selectionError) Unwrap() []error {
	errs := make([]error, len(e.refusals))
	for i, r := range e.refusals {
		errs[i] = r.err
	}
	return errs
}

func DiscoverSelection(ctx context.Context, start string, req SelectionRequest) (*Context, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	location, err := DiscoverLocationContext(ctx, start)
	if err != nil || location.Kind != LocationProject || location.Collection != "" || location.Project == nil {
		return DiscoverContext(ctx, start)
	}
	members, err := projectMembers(ctx, location.Project.Root)
	if err != nil {
		return nil, err
	}
	sweep := req.All && !req.NamesOnly
	if !sweep && len(req.Names) == 0 {
		return nil, projectSelectionRequired(req, members)
	}
	candidates := members
	if !sweep {
		if candidates, err = selectProjectMembers(location.Project, req.Names, members); err != nil {
			return nil, err
		}
	} else if len(members) == 0 {
		return nil, fmt.Errorf(branding.Text("%s --all at the project root %s: the project has no member collections yet; `{{command}} new <name>` creates one"), req.Command, location.Project.Root)
	}
	var firstErr error
	for _, m := range candidates {
		c, err := OpenCollectionContext(ctx, m.dir)
		if err == nil {
			c.selectedAtRoot = location.Project.Root
			return c, nil
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("member collection %s cannot be opened: %w", m.name, err)
		}
	}
	return nil, firstErr
}

func (c *Context) CheckSelection(ctx context.Context, names []string) error {
	p := c.memberProject()
	if p == nil || len(names) == 0 {
		return nil
	}
	members, err := projectMembers(ctx, p.Root)
	if err != nil {
		return err
	}
	_, err = selectProjectMembers(p, names, members)
	return err
}

func (c *Context) OpenSelectedCollection(ctx context.Context, name string) (*Context, error) {
	if err := c.CheckSelection(ctx, []string{name}); err != nil {
		return nil, err
	}
	return OpenCollectionContext(ctx, filepath.Join(c.Workspace, name))
}

func (c *Context) memberProject() *ProjectContext {
	if c.Project == nil || c.Project.Mode == "legacy" || c.Standalone || c.AdHoc {
		return nil
	}
	return c.Project
}

func (c *Context) selectionSweepCollections() ([]string, error) {
	p := c.memberProject()
	if p == nil {
		return c.WorkspaceSweepCollections()
	}
	members, err := projectMembers(c.resourceContext(), p.Root)
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, m := range members {
		dirs = append(dirs, m.dir)
	}
	return dirs, nil
}

func projectMembers(ctx context.Context, root string) ([]projectMember, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var members []projectMember
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || RetiredFolder(dir) || !descriptorPresent(dir, CollectionDescriptorFile) {
			continue
		}
		location, err := DiscoverLocationContext(ctx, dir)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && (location.Project == nil || !sameCanonicalPath(location.Collection, dir) || !sameCanonicalPath(location.Project.Root, root)) {
			continue
		}
		members = append(members, projectMember{name: entry.Name(), dir: dir, err: err})
	}
	return members, nil
}

func selectProjectMembers(p *ProjectContext, names []string, members []projectMember) ([]projectMember, error) {
	known := map[string]projectMember{}
	for _, m := range members {
		known[m.name] = m
	}
	refused := &selectionError{members: memberNames(members), listed: len(names)}
	refuse := func(name, reason string, err error) {
		refused.refusals = append(refused.refusals, selectionRefusal{name: name, reason: reason, err: err})
	}
	var selected []projectMember
	for _, name := range names {
		if m, ok := known[name]; ok && m.err == nil {
			selected = append(selected, m)
			continue
		} else if ok {
			refuse(name, catchUpOpenFailurePrefix+collectionOpenFailure(m.err), fmt.Errorf("member collection %s cannot be read: %w", name, m.err))
			continue
		}
		dir := filepath.Join(p.Root, name)
		if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
			refuse(name, unreadableName, fmt.Errorf("expected a collection name, got %q", name))
		} else if _, err := os.Lstat(dir); os.IsNotExist(err) {
			refuse(name, catchUpOpenFailurePrefix+unreadableNotCollection, fmt.Errorf("no member collection %s in the project at %s", name, p.Root))
		} else if RetiredFolder(dir) {
			refuse(name, catchUpOpenFailurePrefix+unreadableRetired, retiredFolderError(dir))
		} else {
			refuse(name, unreadableNotMember, fmt.Errorf("%s: %w of the project at %s", name, errNotProjectMember, p.Root))
			if p.Mode == "local" && isStandaloneAdHoc(dir) {
				refused.hint = branding.Text("; `{{command}} init --join` at the project root makes an ad-hoc collection a member")
			}
		}
	}
	if len(refused.refusals) != 0 {
		return nil, refused
	}
	return selected, nil
}

func (r *CatchUpReport) refuseSelection(refused *selectionError) {
	for _, refusal := range refused.refusals {
		r.add("collection", refusal.name, "", "failed", refusal.reason, "", "", "")
	}
}

func memberNames(members []projectMember) string {
	if len(members) == 0 {
		return "none yet"
	}
	names := make([]string, len(members))
	for i, m := range members {
		names[i] = m.name
	}
	return strings.Join(names, ", ")
}

func projectSelectionRequired(req SelectionRequest, members []projectMember) error {
	name := "<member>"
	for _, m := range members {
		if m.err == nil {
			name = m.name
			if !plainSelectionName.MatchString(name) {
				name = shellQuote(name)
			}
			break
		}
	}
	tail := ""
	if req.Example != "" {
		tail = " " + req.Example
	}
	one := fmt.Sprintf(branding.Text("`{{command}} %s %s%s`"), req.Command, name, tail)
	if req.NamesOnly {
		return fmt.Errorf("%s at a project root needs the name of a member collection (members: %s); run %s for one member", req.Command, memberNames(members), one)
	}
	return fmt.Errorf(branding.Text("%s at a project root needs a member collection or --all (members: %s); run %s for one member or `{{command}} %s --all%s` for every member"),
		req.Command, memberNames(members), one, req.Command, tail)
}
