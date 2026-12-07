package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

// Tests that run the real CLI share one build per version instead of
// linking the package again in every test (#658). Each test still gets its
// own copy at the path it names, since the file name selects the branding.
var testBinaries = struct {
	sync.Mutex
	dir    string
	builds map[string]*testBinaryBuild
}{builds: map[string]*testBinaryBuild{}}

// testPackageDir is the package directory, read before any test changes the
// working directory.
var testPackageDir, _ = os.Getwd()

type testBinaryBuild struct {
	once sync.Once
	path string
	err  error
}

// buildTestBinary places the CLI built from this package at out. An empty
// version builds as plain `go build` does; otherwise main.version is set.
func buildTestBinary(t *testing.T, out, version string) {
	t.Helper()
	if err := copyTestBinary(sharedTestBinary(t, version), out); err != nil {
		t.Fatal(err)
	}
}

// testCLI is the shared plain build, named taba as `go run .` names it. Run
// it in place of `go run .`; do not change or remove the file.
func testCLI(t *testing.T) string {
	t.Helper()
	return sharedTestBinary(t, "")
}

// sharedTestBinary builds the CLI once per version and returns its path.
func sharedTestBinary(t *testing.T, version string) string {
	t.Helper()
	testBinaries.Lock()
	if testBinaries.dir == "" {
		dir, err := os.MkdirTemp("", "taba-test-binaries-")
		if err != nil {
			testBinaries.Unlock()
			t.Fatal(err)
		}
		testBinaries.dir = dir
	}
	build := testBinaries.builds[version]
	if build == nil {
		build = &testBinaryBuild{path: filepath.Join(testBinaries.dir, fmt.Sprintf("build-%d", len(testBinaries.builds)), "taba")}
		testBinaries.builds[version] = build
	}
	testBinaries.Unlock()
	build.once.Do(func() {
		args := []string{"build", "-o", build.path}
		if version != "" {
			args = []string{"build", "-ldflags", "-X main.version=" + version, "-o", build.path}
		}
		cmd := exec.Command("go", append(args, ".")...)
		cmd.Dir = testPackageDir
		if raw, err := cmd.CombinedOutput(); err != nil {
			build.err = fmt.Errorf("go build: %v\n%s", err, raw)
		}
	})
	if build.err != nil {
		t.Fatal(build.err)
	}
	return build.path
}

func copyTestBinary(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0755); err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	dest, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dest, in); err != nil {
		dest.Close()
		return err
	}
	return dest.Close()
}

// removeTestBinaries is a TestMain fixture: it deletes the shared builds.
func removeTestBinaries() (cleanup func() error) {
	return func() error {
		testBinaries.Lock()
		defer testBinaries.Unlock()
		if testBinaries.dir == "" {
			return nil
		}
		return os.RemoveAll(testBinaries.dir)
	}
}
