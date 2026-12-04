package taba

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"taba.sh/taba/internal/branding"
)

// A collection may carry its own build of wtc, made from the CLI checkout
// beside the harness. Startup hands over when policy selects a fresh followed
// generation or a same/newer one-shot artifact, except for dev/review control
// commands and review-only collections. Only one-shot artifacts fall back to
// the pinned release once that has moved past the build.

// cliModules are the CLI's module paths: taba.sh/taba, and the path before
// the rename for checkouts of older branches.
var cliModules = []string{"taba.sh/taba", "github.com/lcorneliussen/wtc-cli"}

func cliModule(gomod string) bool {
	module := goModule(gomod)
	for _, m := range cliModules {
		if module == m {
			return true
		}
	}
	return false
}

// cliPackage is the main package to build: cmd/taba, or cmd/wtc before the
// rename.
func cliPackage(source string) string {
	if info, err := os.Stat(filepath.Join(source, "cmd", "taba")); err == nil && info.IsDir() {
		return "./cmd/taba"
	}
	return "./cmd/wtc"
}

// DevBuildDelegatedEnv is set on the dev build's environment when another wtc
// handed over to it. It carries the version that stepped aside and guards
// inactive one-shot fallback against another hop. Active following instead
// checks freshness and guards its hop with the generation and executable path.
const DevBuildDelegatedEnv = "WTC_DEV_DELEGATED_FROM"

// DevBuildDisableEnv turns the handover off for one invocation. The legacy
// spelling remains a fallback, and off in either spelling is always respected.
const DevBuildDisableEnv = "TABA_DEV_BUILD"
const LegacyDevBuildDisableEnv = "WTC_DEV_BUILD"

// DevBuildDisabled preserves bypasses from older callers even when a newer
// parent supplies the canonical variable. Neither spelling enables follow mode.
func DevBuildDisabled() bool {
	return devBuildSetting() == "off"
}

func devBuildSetting() string {
	canonical, legacy := os.Getenv(DevBuildDisableEnv), os.Getenv(LegacyDevBuildDisableEnv)
	if canonical == "off" || legacy == "off" {
		return "off"
	}
	if canonical != "" {
		return canonical
	}
	return legacy
}

// DevBuildEnvWarning describes conflicting nonempty settings without echoing
// untrusted environment values into terminal output.
func DevBuildEnvWarning() string {
	canonical, legacy := os.Getenv(DevBuildDisableEnv), os.Getenv(LegacyDevBuildDisableEnv)
	if canonical != "" && legacy != "" && canonical != legacy {
		return "TABA_DEV_BUILD and WTC_DEV_BUILD disagree; off in either variable disables dev handover"
	}
	return ""
}

// DevBuildBypassEnv disables candidate delegation in both current and older
// children. Append it after inherited settings so the child cannot undo it.
func DevBuildBypassEnv() []string {
	return []string{DevBuildDisableEnv + "=off", LegacyDevBuildDisableEnv + "=off"}
}

// DevBuildHandoverEnv carries the resolved switch through an exec. The caller
// already reported any conflict; matching spellings prevent a duplicate warning
// in the replacement process, including a legacy bootstrap followed by a rebuild.
func DevBuildHandoverEnv(env []string) []string {
	resolved := make([]string, 0, len(env)+2)
	for _, entry := range env {
		if !strings.HasPrefix(entry, DevBuildDisableEnv+"=") && !strings.HasPrefix(entry, LegacyDevBuildDisableEnv+"=") {
			resolved = append(resolved, entry)
		}
	}
	value := devBuildSetting()
	return append(resolved, DevBuildDisableEnv+"="+value, LegacyDevBuildDisableEnv+"="+value)
}

type DevBuild struct {
	Collection     string `json:"collection"`
	Binary         string `json:"binary"`
	Version        string `json:"version"`
	Source         string `json:"source,omitempty"`
	Generation     string `json:"generation,omitempty"`
	FollowProtocol int    `json:"follow_protocol,omitempty"`
}

func devBuildDir(collection string) string {
	return filepath.Join(collection, ".wtc", "dev")
}

func validDevBuildVersion(version string) bool {
	_, err := semver.NewVersion(version)
	return err == nil
}

// FindCollectionRoot walks up from start to the collection root, recognized
// by the same boundaries as Discover: a harness registry or the selected
// ad-hoc config directory, even when incomplete. It does not load the collection;
// invalid namespace paths stop the walk.
func FindCollectionRoot(start string) string {
	dir, err := filepath.Abs(start)
	if err != nil {
		return ""
	}
	for {
		if present, err := collectionMarker(dir); err != nil {
			return ""
		} else if present {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// ReadDevBuild returns the collection's dev build, or nil when it has none or
// the build is not safe to run: it must be an executable regular file owned
// by this user and writable by nobody else.
func ReadDevBuild(collection string) *DevBuild {
	if collection == "" {
		return nil
	}
	dir, err := collectionDirectoryInput(collection, "dev")
	if err != nil || safeGeneratedParent(collection, dir) != nil {
		return nil
	}
	if build, present, err := readDevPublishedBuild(collection, dir); present || err != nil {
		return build
	}
	binary := filepath.Join(dir, "wtc")
	info, err := os.Lstat(binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 || info.Mode()&0022 != 0 || !ownedByCurrentUser(info) {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "version"))
	if err != nil {
		return nil
	}
	lines := strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)
	build := &DevBuild{Collection: collection, Binary: binary, Version: strings.TrimSpace(lines[0])}
	if len(lines) == 2 {
		build.Source = strings.TrimSpace(lines[1])
	}
	if _, err := semver.NewVersion(build.Version); err != nil {
		return nil
	}
	return build
}

// DevBuildTakesOver says whether a wtc of version running should hand over to
// the dev build. A running binary without a release version ("dev", a plain
// go build) never hands over; it is already somebody's build.
func DevBuildTakesOver(running string, build *DevBuild) bool {
	if build == nil {
		return false
	}
	have, err := semver.NewVersion(running)
	if err != nil {
		return false
	}
	want, err := semver.NewVersion(build.Version)
	if err != nil {
		return false
	}
	return !want.LessThan(have)
}

var describePattern = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?-(\d+)-g([0-9a-f]+)(-dirty)?$`)

// DevVersion turns `git describe --tags --long --dirty` into a semantic
// version that sorts where the build belongs: exactly at a tag it equals that
// release; past a tag, or with local changes, it sorts above that release and
// below the next patch release. Past a prerelease tag (v0.2.12-rc.1) it sorts
// above that prerelease and below the next one and the release.
func DevVersion(describe string) (string, error) {
	m := describePattern.FindStringSubmatch(strings.TrimSpace(describe))
	if m == nil {
		return "", fmt.Errorf("cannot derive a version from %q; the checkout needs a release tag", describe)
	}
	major, minor, patch, pre, ahead := m[1], m[2], m[3], m[4], m[5]
	meta := "dev.g" + m[6]
	if m[7] != "" {
		meta += ".dirty"
	}
	exact := ahead == "0" && m[7] == ""
	switch {
	case exact && pre != "":
		return fmt.Sprintf("%s.%s.%s-%s+%s", major, minor, patch, pre, meta), nil
	case exact:
		return fmt.Sprintf("%s.%s.%s+%s", major, minor, patch, meta), nil
	case pre != "":
		// rc.1 → rc.1.dev.N, which sorts below rc.2. After a non-numeric last
		// identifier (beta), a numeric 0 keeps it below beta.2 as well.
		ids := strings.Split(pre, ".")
		if _, err := strconv.Atoi(ids[len(ids)-1]); err != nil {
			pre += ".0"
		}
		return fmt.Sprintf("%s.%s.%s-%s.dev.%s+%s", major, minor, patch, pre, ahead, meta), nil
	}
	next, _ := strconv.Atoi(patch)
	return fmt.Sprintf("%s.%s.%d-dev.%s+%s", major, minor, next+1, ahead, meta), nil
}

// DevBuildSource finds the CLI checkout (either module path) among the
// collection's siblings.
func DevBuildSource(collection string) (string, error) {
	entries, err := os.ReadDir(collection)
	if err != nil {
		return "", err
	}
	found := []string{}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "harness" {
			continue
		}
		dir := filepath.Join(collection, entry.Name())
		if cliModule(filepath.Join(dir, "go.mod")) {
			found = append(found, dir)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf(branding.Text("no wtc-cli checkout in %s; add it with {{command}} add-repo or pass --source"), collection)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("several wtc-cli checkouts in %s; pass --source", collection)
}

func goModule(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if fields := strings.Fields(s.Text()); len(fields) == 2 && fields[0] == "module" {
			return fields[1]
		}
	}
	return ""
}

// InstallDevBuild stages an immutable one-shot artifact in the selected dev
// namespace and atomically selects it through current.json. The legacy binary
// and version files are a best-effort bridge, updated after selection commits.
func InstallDevBuild(collection, source string) (*DevBuild, error) {
	if !cliModule(filepath.Join(source, "go.mod")) {
		return nil, fmt.Errorf("%s is not a wtc-cli checkout", source)
	}
	root, err := devCollectionRoot(collection, nil)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	unlock, err := lockDevFile(ctx, filepath.Join(collection, ".wtc-dev-build.lock"))
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := devCollectionRoot(collection, root); err != nil {
		return nil, err
	}
	dir, err := collectionDirectoryInput(collection, "dev")
	if err != nil {
		return nil, err
	}
	if err := safeGeneratedParent(collection, dir); err != nil {
		return nil, err
	}
	store := filepath.Join(filepath.Dir(dir), "dev-generations")
	if err := safeGeneratedParent(collection, store); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(store, 0700); err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(store, ".oneshot-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)
	build, err := installDevBuild(context.Background(), staging, source, os.Stderr)
	if err != nil {
		return nil, err
	}
	identity, err := devArtifactHash(build.Binary)
	if err != nil {
		return nil, err
	}
	// One-shot and follow artifacts share the publication point. Policy still
	// decides whether this artifact may run; installing never undoes OFF/ON.
	publishCtx, publishCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer publishCancel()
	publishUnlock, err := lockDevFile(publishCtx, filepath.Join(collection, ".wtc-dev-mode.lock"))
	if err != nil {
		return nil, err
	}
	defer publishUnlock()
	if _, err := devCollectionRoot(collection, root); err != nil {
		return nil, err
	}
	selectedDir, err := collectionDirectoryInput(collection, "dev")
	if err != nil {
		return nil, err
	}
	if selectedDir != dir {
		return nil, fmt.Errorf("dev namespace changed during build; nothing published")
	}
	artifact := filepath.Join(store, "oneshot-"+identity)
	if err := retainDevArtifact(collection, artifact, filepath.Dir(build.Binary)); err != nil {
		return nil, err
	}
	build.Collection, build.Binary = collection, filepath.Join(artifact, "wtc")
	commitBridge, cleanupBridge, err := prepareDevLegacyBridge(collection, dir, build)
	if err != nil {
		return nil, err
	}
	defer cleanupBridge()
	if err := publishDevBuild(collection, dir, build); err != nil {
		return nil, err
	}
	// The authoritative commit succeeded. An older bootstrap reader ignores
	// current.json and locks; a bridge failure cannot roll back its successor.
	if err := commitBridge(); err != nil {
		fmt.Fprintf(os.Stderr, "installed immutable dev artifact; legacy bootstrap bridge update failed: %v (run the reported binary directly or retry dev install)\n", err)
	}
	return build, nil
}

func prepareDevLegacyBridge(collection, dir string, build *DevBuild) (func() error, func(), error) {
	if err := safeGeneratedParent(collection, dir); err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, nil, err
	}
	for _, name := range []string{"wtc", "version"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil && !os.IsNotExist(err) {
			return nil, nil, err
		}
		if err == nil && (!info.Mode().IsRegular() || !ownedByCurrentUser(info) || info.Mode()&0022 != 0) {
			return nil, nil, fmt.Errorf("unsafe legacy dev bridge slot: %s", name)
		}
	}
	var temporary []string
	cleanup := func() {
		for _, path := range temporary {
			_ = os.Remove(path)
		}
	}
	stage := func(reader io.Reader, mode os.FileMode) (string, error) {
		f, err := os.CreateTemp(dir, ".bridge-")
		if err != nil {
			return "", err
		}
		temporary = append(temporary, f.Name())
		_, copyErr := io.Copy(f, reader)
		modeErr := f.Chmod(mode)
		closeErr := f.Close()
		for _, err := range []error{copyErr, modeErr, closeErr} {
			if err != nil {
				return "", err
			}
		}
		return f.Name(), nil
	}
	binary, err := os.Open(build.Binary)
	if err != nil {
		return nil, nil, err
	}
	// Copy rather than hard-link: an old installer may mutate its classic slot.
	bridge, err := stage(binary, 0755)
	binary.Close()
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	version, err := stage(strings.NewReader(build.Version+"\n"+build.Source+"\n"), 0644)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	commit := func() error {
		if err := os.Rename(bridge, filepath.Join(dir, "wtc")); err != nil {
			return err
		}
		return os.Rename(version, filepath.Join(dir, "version"))
	}
	return commit, cleanup, nil
}

// The one-shot entrypoint validates its historical module contract above.
// Both follow modes probe the structured lifecycle capability in EnsureDevFollow
// before publication; AUTO also validates its convention through discovery.
func installDevBuild(ctx context.Context, collection, source string, output io.Writer) (*DevBuild, error) {
	version, err := devBuildVersion(source)
	if err != nil {
		return nil, err
	}
	dir := devBuildDir(collection)
	if err := safeGeneratedParent(collection, dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	metadata := &DevBuild{Collection: collection, Binary: filepath.Join(dir, "wtc"), Version: version, Source: source}
	command, tmp := devCompilerCommand(source, dir, version, output)
	return completeDevBuild(ctx, command, tmp, metadata)
}

func devBuildVersion(source string) (string, error) {
	describe, err := gitOutput("-C", source, "describe", "--tags", "--long", "--dirty", "--match", "v[0-9]*")
	if err != nil {
		return "", fmt.Errorf("describe %s: %w", source, err)
	}
	return DevVersion(describe)
}

func devCompilerCommand(source, dir, version string, output io.Writer) (*exec.Cmd, string) {
	tmp := filepath.Join(dir, ".wtc.tmp")
	build := devGoCommand(context.Background(), "build", "-ldflags", "-X main.version="+version, "-o", tmp, cliPackage(source))
	build.Dir = source
	build.Stdout, build.Stderr = output, output
	return build, tmp
}

func completeDevBuild(ctx context.Context, build *exec.Cmd, tmp string, metadata *DevBuild) (*DevBuild, error) {
	if err := runDevCompiler(ctx, build); err != nil {
		os.Remove(tmp)
		return nil, fmt.Errorf("go build: %w", err)
	}
	if err := os.Chmod(tmp, 0755); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, metadata.Binary); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(metadata.Binary), "version"), []byte(metadata.Version+"\n"+metadata.Source+"\n"), 0644); err != nil {
		return nil, err
	}
	return metadata, nil
}

func UninstallDevBuild(collection string) (bool, error) {
	// Removing only the selected build could reactivate the alternate one.
	// Validate both slots before deleting either; never follow a linked parent.
	dirs := []string{devBuildDir(collection), filepath.Join(collection, ".taba", "dev")}
	for _, dir := range dirs {
		if err := safeGeneratedParent(collection, dir); err != nil {
			return false, err
		}
	}
	// OFF lives outside artifacts. An old-policy follow build cannot activate
	// after OFF; generations stay for running actions. A concurrent one-shot
	// install may still create an inert artifact, but cannot undo the policy.
	if err := SetDevMode(collection, "off", ""); err != nil {
		return false, err
	}
	removed := false
	for _, dir := range dirs {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return removed, err
		}
		if err := os.RemoveAll(dir); err != nil {
			return removed, err
		}
		removed = true
	}
	return removed, nil
}
