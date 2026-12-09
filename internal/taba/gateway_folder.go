package taba

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"golang.org/x/sys/unix"
)

// LinkedRepo is a repository of a collection whose worktree someone else
// owns: under OpenClaw, a worktree the gateway manages.
type LinkedRepo struct {
	Name       string
	Remote     string
	DefaultRef string
	Path       string
}

const gatewayRuntimeConfig = `# Written by wtc for a collection whose worktrees an OpenClaw gateway owns.
# Services run on this gateway host with wtc svc.
[runtime]
backend = "dekit"
`

// LinkGatewayCollection keeps dir an ad-hoc collection whose repositories are
// symlinks to worktrees owned elsewhere, so that one folder holds the whole
// collection and wtc svc can run its services. It creates the folder on first
// use, adds repositories it has not seen and repoints moved links. It never
// removes a repository, and it never touches anything that is not a link.
func LinkGatewayCollection(dir string, repos []LinkedRepo) (*Context, error) {
	present, err := collectionMarker(dir)
	if err != nil {
		return nil, err
	}
	if !present {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return nil, err
		}
		if _, err := InitAdHoc(dir); err != nil {
			return nil, err
		}
	}
	c, err := OpenCollection(dir)
	if err != nil {
		return nil, err
	}
	if !c.AdHoc {
		return nil, fmt.Errorf("gateway collection must use collection-local configuration")
	}
	config, err := configInput(c.Harness)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(config); os.IsNotExist(err) {
		if err := os.WriteFile(config, []byte(gatewayRuntimeConfig), 0o644); err != nil {
			return nil, err
		}
	}
	known := map[string]bool{}
	for _, r := range c.Registry.Repos {
		known[r.Name] = true
	}
	for _, r := range repos {
		if !known[r.Name] {
			if err := appendRegistryEntry(c.registryPath(), Repo{Name: r.Name, Remote: r.Remote, DefaultRef: r.DefaultRef}); err != nil {
				return nil, err
			}
			known[r.Name] = true
		}
		link := filepath.Join(dir, r.Name)
		if target, err := os.Readlink(link); err == nil {
			if target == r.Path {
				continue
			}
			if err := os.Remove(link); err != nil {
				return nil, err
			}
		} else if _, err := os.Lstat(link); err == nil {
			return nil, fmt.Errorf("%s exists and is not a link to a worktree; leaving it alone", link)
		}
		if err := os.Symlink(r.Path, link); err != nil {
			return nil, err
		}
	}
	return OpenCollection(dir)
}

// GatewayHarness is the harness recorded for the gateway collection at dir
// and its remote: "none" (with no remote) when the person chose to work
// without one, or "" when nothing is recorded or the folder does not exist
// yet.
func GatewayHarness(dir string) (name, remote string, err error) {
	c, err := OpenCollection(dir)
	if err != nil {
		if present, markerErr := collectionMarker(dir); markerErr != nil {
			return "", "", markerErr
		} else if !present {
			return "", "", nil
		}
		return "", "", err
	}
	return c.Config.OpenClaw.Harness, c.Config.OpenClaw.HarnessRemote, nil
}

// RecordGatewayHarness records name as the harness of the gateway collection
// at dir, creating the folder when needed; "none" records that it works
// without one. A collection has one harness or none: a different one already
// recorded is an error.
func RecordGatewayHarness(dir, name, remote string) error {
	return RecordGatewayHarnessAt(dir, name, remote, "")
}

func RecordGatewayHarnessAt(dir, name, remote, ref string) error {
	c, err := LinkGatewayCollection(dir, nil)
	if err != nil {
		return err
	}
	config, err := configInput(c.Harness)
	if err != nil {
		return err
	}
	config, err = filepath.EvalSymlinks(config)
	if err != nil {
		return err
	}
	lock, err := os.OpenFile(config+".gateway-harness.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	data, err := os.ReadFile(config)
	if err != nil {
		return err
	}
	var existing Config
	meta, err := toml.Decode(string(data), &existing)
	if err != nil {
		return err
	}
	current := existing.OpenClaw.Harness
	if current != "" && current != name {
		return fmt.Errorf("collection %s already uses harness %s", filepath.Base(dir), current)
	}
	if current != "" && existing.OpenClaw.HarnessRemote != remote {
		identity := prForgeIdentity(existing.OpenClaw.HarnessRemote)
		if identity == "" || identity != prForgeIdentity(remote) {
			return nil
		}
	}
	switch {
	case current == "" && name != "":
		data = fmt.Appendf(data, "\n[openclaw]\nharness = %q\nharness_remote = %q\n", name, remote)
		if ref != "" {
			data = fmt.Appendf(data, "harness_ref = %q\n", ref)
		}
	case ref == "" || existing.OpenClaw.HarnessRef != "" || meta.IsDefined("openclaw", "harness_ref"):
		return nil
	default:
		if data = insertGatewayHarnessRef(data, ref); data == nil {
			return nil
		}
	}
	var updated Config
	if _, err := toml.Decode(string(data), &updated); err != nil {
		return err
	}
	info, err := os.Stat(config)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(config), ".gateway-harness-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := f.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), config); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(config))
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

const gatewayHarnessKey = `(?:openclaw|"openclaw"|'openclaw')`

var (
	gatewayHarnessTable  = regexp.MustCompile(`(?im)^[ \t]*\[[ \t]*` + gatewayHarnessKey + `[ \t]*\][ \t]*(?:#[^\r\n]*)?(?:\r?\n|$)`)
	gatewayHarnessInline = regexp.MustCompile(`(?im)^[ \t]*` + gatewayHarnessKey + `[ \t]*=[ \t]*\{`)
)

func insertGatewayHarnessRef(data []byte, ref string) []byte {
	assignment := fmt.Sprintf("harness_ref = %q", ref)
	tryInsert := func(offset int, insert string) []byte {
		candidate := append(append(append([]byte(nil), data[:offset]...), insert...), data[offset:]...)
		var decoded Config
		if _, err := toml.Decode(string(candidate), &decoded); err == nil && decoded.OpenClaw.HarnessRef == ref {
			return candidate
		}
		return nil
	}
	for _, match := range gatewayHarnessTable.FindAllIndex(data, -1) {
		end := match[1]
		newline := "\n"
		if strings.HasSuffix(string(data[match[0]:end]), "\r\n") {
			newline = "\r\n"
		}
		insert := assignment + newline
		if data[end-1] != '\n' {
			insert = newline + insert
		}
		if updated := tryInsert(end, insert); updated != nil {
			return updated
		}
	}
	for _, match := range gatewayHarnessInline.FindAllIndex(data, -1) {
		if updated := tryInsert(match[1], " "+assignment+","); updated != nil {
			return updated
		}
	}
	offset := 0
	if strings.HasPrefix(string(data), "\ufeff") {
		offset = len("\ufeff")
	}
	return tryInsert(offset, "openclaw."+assignment+"\n")
}
