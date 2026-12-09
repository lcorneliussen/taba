package openclaw

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"taba.sh/taba/internal/gitref"
	"taba.sh/taba/internal/prompts"
	promptdefaults "taba.sh/taba/internal/taba/defaults/prompts"
)

func Prompts(stateDir, collection string, h *Harness) prompts.Context {
	ctx := prompts.Context{Defaults: promptdefaults.FS, Audience: prompts.Private}
	if collection != "" && h != nil {
		if dir := harnessCheckout(stateDir, collection, h); dir != "" {
			ctx.Harness = dir
			return ctx
		}
	}
	if h == nil {
		ctx.Unavailable = "no harness checkout in this collection and no gateway harness given"
		return ctx
	}
	dir := GatewayProjectDir(stateDir, ParseOrigin(h.Remote))
	if dir == "" {
		ctx.Unavailable = "harness " + h.Name + " is not on the gateway"
		return ctx
	}
	ref := gitref.RemoteBranch("origin", "HEAD").String()
	if h.Ref != "" {
		ref = gitref.RemoteBranch("origin", gitref.OriginBranch(h.Ref)).String()
	}
	commit, err := git(dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		ctx.Unavailable = "harness " + h.Name + " has no commit at " + ref
		return ctx
	}
	tree, err := git(dir, "ls-tree", "-r", "-z", "--name-only", commit, "--", "prompts")
	if err != nil {
		ctx.Unavailable = "harness " + h.Name + " has no readable prompt tree at " + ref
		return ctx
	}
	files := make(map[string]bool)
	for _, name := range strings.Split(strings.TrimSuffix(tree, "\x00"), "\x00") {
		if name != "" {
			files[name] = true
		}
	}
	ctx.Project = gitRefFS{dir: dir, commit: commit, files: files}
	ctx.ProjectLabel = dir + "@" + ref + ":"
	return ctx
}

func harnessCheckout(stateDir, collection string, h *Harness) string {
	all, err := ManagedCollections(stateDir)
	if err != nil {
		return ""
	}
	for _, name := range []string{collection, TaskOf(collection)} {
		for _, dir := range all[name] {
			if _, err := os.Stat(filepath.Join(dir, ".harness-repos.yml")); err != nil {
				continue
			}
			if CheckoutOf(dir, h.Remote) {
				return dir
			}
		}
	}
	return ""
}

type gitRefFS struct {
	dir, commit string
	files       map[string]bool
}

func (g gitRefFS) ReadFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrInvalid}
	}
	if !g.files[name] {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	cmd, err := gitCommand(context.Background(), g.dir, "show", g.commit+":"+name)
	if err != nil {
		return nil, err
	}
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
	return cmd.Output()
}

func (g gitRefFS) Stat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	if !g.files[name] {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	return &refFile{name: filepath.Base(name)}, nil
}

func (g gitRefFS) Open(name string) (fs.File, error) {
	data, err := g.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return &refFile{name: filepath.Base(name), Reader: bytes.NewReader(data), size: int64(len(data))}, nil
}

type refFile struct {
	*bytes.Reader
	name string
	size int64
}

func (f *refFile) Stat() (fs.FileInfo, error) { return f, nil }
func (f *refFile) Close() error               { return nil }
func (f *refFile) Name() string               { return f.name }
func (f *refFile) Size() int64                { return f.size }
func (f *refFile) Mode() fs.FileMode          { return 0o444 }
func (f *refFile) ModTime() time.Time         { return time.Time{} }
func (f *refFile) IsDir() bool                { return false }
func (f *refFile) Sys() any                   { return nil }
