package openclaw

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"time"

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
	ref := "origin/HEAD"
	if h.Ref != "" {
		ref = "refs/remotes/origin/" + h.Ref
	}
	commit, err := git(dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err == nil {
		ctx.Project = gitRefFS{dir: dir, commit: commit}
		ctx.ProjectLabel = dir + "@" + ref + ":"
		return ctx
	}
	ctx.Unavailable = "harness " + h.Name + " has no commit at " + ref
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

type gitRefFS struct{ dir, commit string }

func (g gitRefFS) ReadFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrInvalid}
	}
	cmd, err := gitCommand(context.Background(), g.dir, "show", g.commit+":"+name)
	if err != nil {
		return nil, err
	}
	data, err := cmd.Output()
	if err != nil {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	return data, nil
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
