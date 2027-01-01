package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"taba.sh/taba/internal/gitref"
)

var pathTools = []string{
	"git", "sh", "bash", "env", "cat", "ls", "mkdir", "rm", "mv", "cp", "ln",
	"sed", "grep", "awk", "tr", "head", "tail", "sort", "uname", "dirname",
	"basename", "readlink", "mktemp", "date", "sleep", "id", "touch", "chmod",
}

type Sandbox struct {
	Work    string
	Home    string
	Bin     string
	Remotes string
	WS      string
	Logs    string
	Taba    string
	Version string
	SHA256  string
	Tools   []string
	aliases []string
}

func newSandbox(ctx context.Context, binary, work string) (*Sandbox, error) {
	src, err := filepath.Abs(binary)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(src); err != nil {
		return nil, fmt.Errorf("binary: %w", err)
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("binary %s is not a regular file", binary)
	}
	if _, err := exec.LookPath("git"); err != nil {
		return nil, errors.New("git is not on PATH")
	}
	if entries, err := os.ReadDir(work); err == nil && len(entries) > 0 {
		return nil, fmt.Errorf("-work %s is not empty", work)
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(work)
	if err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	s := &Sandbox{Work: canonical}
	if abs != canonical {
		s.aliases = append(s.aliases, abs)
	}
	s.Home, s.Bin, s.Remotes = s.path("home"), s.path("bin"), s.path("remotes")
	s.WS, s.Logs, s.Taba = s.path("ws"), s.path("logs"), s.path("bin", "taba")
	for _, dir := range []string{s.Home, s.Bin, s.Remotes, s.WS, s.Logs, s.path("tmp"), s.path("rex")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	if s.SHA256, err = copyExecutable(src, s.Taba); err != nil {
		return nil, err
	}
	for _, tool := range pathTools {
		if p, err := exec.LookPath(tool); err == nil {
			if err := os.Symlink(p, filepath.Join(s.Bin, tool)); err != nil {
				return nil, err
			}
			s.Tools = append(s.Tools, tool)
		}
	}
	if err := os.WriteFile(s.path("rex", "rex"), []byte(syntheticRex), 0o755); err != nil {
		return nil, err
	}
	gitconfig := "[user]\n\tname = Lifecycle Check\n\temail = lifecycle-check@example.invalid\n[init]\n\tdefaultBranch = main\n[advice]\n\tdetachedHead = false\n"
	if err := os.WriteFile(s.path("home", ".gitconfig"), []byte(gitconfig), 0o644); err != nil {
		return nil, err
	}
	vctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := s.command(vctx, s.Work, s.Taba, "--version").CombinedOutput()
	fields := strings.Fields(string(out))
	if err != nil || len(fields) == 0 {
		return nil, fmt.Errorf("%s --version failed: %v: %s", binary, err, strings.TrimSpace(string(out)))
	}
	s.Version = fields[len(fields)-1]
	if err := s.seedRemotes(ctx); err != nil {
		return nil, fmt.Errorf("creating the synthetic remotes: %w", err)
	}
	return s, nil
}

func (s *Sandbox) path(elem ...string) string {
	return filepath.Join(append([]string{s.Work}, elem...)...)
}

const syntheticRex = `#!/bin/sh
printf '%s\n' "$*" >> "$HOME/rex-calls.log"
if [ "$*" = "--autostart=false ls --json" ]; then echo '{"sessions":[]}'; exit; fi
echo "the synthetic Rex only lists sessions" >&2
exit 1
`

func (s *Sandbox) RexEnv() []string {
	return []string{"PATH=" + s.Bin + string(os.PathListSeparator) + s.path("rex")}
}

func (s *Sandbox) RexCalls() ([]string, error) {
	data, err := os.ReadFile(filepath.Join(s.Home, "rex-calls.log"))
	return strings.Split(strings.TrimSpace(string(data)), "\n"), err
}

func (s *Sandbox) Remote(name string) string {
	return "file://" + filepath.Join(s.Remotes, name+".git")
}

func (s *Sandbox) Env() []string {
	return []string{
		"HOME=" + s.Home,
		"PATH=" + s.Bin,
		"TMPDIR=" + s.path("tmp"),
		"XDG_CONFIG_HOME=" + s.path("home", ".config"),
		"XDG_CACHE_HOME=" + s.path("home", ".cache"),
		"XDG_DATA_HOME=" + s.path("home", ".local", "share"),
		"XDG_STATE_HOME=" + s.path("home", ".local", "state"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + s.path("home", ".gitconfig"),
		"GIT_ALLOW_PROTOCOL=file",
		"GIT_TERMINAL_PROMPT=0",
		"GH_CONFIG_DIR=" + s.path("home", ".config", "gh"),
		"TABA_DEV_BUILD=off",
		"WTC_DEV_BUILD=off", // taba:allow-wtc: releases before 0.2 read only this switch
		"LC_ALL=C",
		"TERM=dumb",
		"NO_COLOR=1",
	}
}

func (s *Sandbox) command(ctx context.Context, dir, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = s.Env()
	cmd.Stdin = nil
	return cmd
}

func (s *Sandbox) Redact(text string) string {
	for _, p := range append([]string{s.Work}, s.aliases...) {
		text = strings.ReplaceAll(text, p, "<work>")
	}
	return text
}

func (s *Sandbox) seedRemotes(ctx context.Context) error {
	ref := gitref.RemoteBranch("origin", "main").Short()
	registry := "schema_version: 1\nrepos:\n"
	for _, name := range []string{"hub", "alpha", "beta"} {
		registry += fmt.Sprintf("  - name: %s\n    remote: %s\n    default_ref: %s\n", name, s.Remote(name), ref)
	}
	repos := map[string]map[string]string{
		"alpha": {"README.md": "# alpha\n"},
		"beta":  {"README.md": "# beta\n"},
		"hub":   {".harness-repos.yml": registry, ".taba-version": s.Version + "\n", "taba.toml": ""},
	}
	for name, files := range repos {
		if err := s.seedRemote(ctx, name, files); err != nil {
			return err
		}
	}
	return nil
}

func (s *Sandbox) seedRemote(ctx context.Context, name string, files map[string]string) error {
	seed := s.path("tmp", "seed-"+name)
	if err := os.MkdirAll(seed, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(seed)
	for file, content := range files {
		if err := os.WriteFile(filepath.Join(seed, file), []byte(content), 0o644); err != nil {
			return err
		}
	}
	bare := filepath.Join(s.Remotes, name+".git")
	for _, args := range [][]string{
		{"init", "--quiet", "--bare", bare},
		{"-C", seed, "init", "--quiet"},
		{"-C", seed, "add", "--all"},
		{"-C", seed, "commit", "--quiet", "-m", "Synthetic " + name},
		{"-C", seed, "push", "--quiet", bare, "HEAD:" + gitref.LocalBranch("main").String()},
	} {
		if out, err := s.command(ctx, s.Work, "git", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func copyExecutable(src, dst string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, cerr := io.Copy(io.MultiWriter(out, h), in)
	if err := errors.Join(cerr, out.Close()); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
