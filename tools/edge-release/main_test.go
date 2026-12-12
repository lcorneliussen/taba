package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Masterminds/semver/v3"
	"gopkg.in/yaml.v3"
)

const sha = "5f525fa5abcdef0123456789abcdef0123456789"

var commitTime = time.Date(2026, 11, 27, 15, 12, 0, 0, time.UTC)

func tags(names ...string) []string { return names }

func TestVersionFollowsTheLatestPublishedReleaseInHistory(t *testing.T) {
	rcs := tags("v0.2.11", "v0.2.12-rc.1", "v0.2.12-rc.2", "v0.2.12-rc.9", "v0.2.12-rc.10")
	for name, tc := range map[string]struct {
		ancestors, published []string
		want                 string
	}{
		"first edge before any rc":      {tags("v0.2.10", "v0.2.11"), tags("v0.2.10", "v0.2.11"), "0.2.12-0.edge.20261127151200.g5f525fa5abcd"},
		"rc numbers compare as numbers": {rcs, rcs, "0.2.12-rc.10.edge.20261127151200.g5f525fa5abcd"},
		"tagged rc not yet published":   {tags("v0.2.12-rc.7", "v0.2.12-rc.8"), tags("v0.2.12-rc.7"), "0.2.12-rc.7.edge.20261127151200.g5f525fa5abcd"},
		"earlier commit":                {tags("v0.2.11", "v0.2.12-rc.7"), tags("v0.2.11", "v0.2.12-rc.7", "v0.2.12-rc.8"), "0.2.12-rc.7.edge.20261127151200.g5f525fa5abcd"},
		"after a release":               {tags("v0.2.12-rc.8", "v0.2.12"), tags("v0.2.12-rc.8", "v0.2.12"), "0.2.13-0.edge.20261127151200.g5f525fa5abcd"},
		"non-numeric prerelease":        {tags("v0.3.0-beta"), tags("v0.3.0-beta"), "0.3.0-beta.0.edge.20261127151200.g5f525fa5abcd"},
		"other tags are no release": {
			tags("v0.2.11", "0.2.12", "v0.2", "v0.2.13+build", "V0.2.13", "v0.2.13-rc.1.edge.20261127151200.g5f525fa5abcd", "0.2.12-edge.20261127151200.g5f525fa5abcd", "release-0.3.0"),
			tags("v0.2.11", "0.2.12", "v0.2", "v0.2.13+build", "V0.2.13", "v0.2.13-rc.1.edge.20261127151200.g5f525fa5abcd", "0.2.12-edge.20261127151200.g5f525fa5abcd", "release-0.3.0"),
			"0.2.12-0.edge.20261127151200.g5f525fa5abcd",
		},
	} {
		got, err := Version(tc.ancestors, tc.published, sha, commitTime.In(time.FixedZone("x", 3600)))
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", name, got, err, tc.want)
		}
	}
}

func TestVersionPlacesEdgeBetweenReleaseCandidates(t *testing.T) {
	published := tags("v0.2.11", "v0.2.12-rc.6", "v0.2.12-rc.7")
	edge, err := Version(published, published, sha, commitTime)
	if err != nil {
		t.Fatal(err)
	}
	later, _ := Version(published, published, "0"+sha[1:], commitTime.Add(time.Second))
	v := semver.MustParse(edge)
	for _, below := range []string{"0.2.11", "0.2.12-rc.7", "0.2.12-rc.7.dev.3"} {
		if !v.GreaterThan(semver.MustParse(below)) {
			t.Errorf("%s must sort above %s", edge, below)
		}
	}
	for _, above := range []string{later, "0.2.12-rc.8", "0.2.12"} {
		if !v.LessThan(semver.MustParse(above)) {
			t.Errorf("%s must sort below %s", edge, above)
		}
	}
	for requires, want := range map[string]bool{">=0.2.12-rc.6,<0.3": true, ">=0.2.12-rc.7": true, ">=0.2.12-rc.8": false, ">=0.2.12": false} {
		c, _ := semver.NewConstraint(requires)
		c.IncludePrerelease = true
		if got := c.Check(v); got != want {
			t.Errorf("%q admits %s: %t, want %t", requires, edge, got, want)
		}
	}
	first, _ := Version(tags("v0.2.11"), tags("v0.2.11"), sha, commitTime)
	if f := semver.MustParse(first); !f.GreaterThan(semver.MustParse("0.2.11")) || !f.LessThan(semver.MustParse("0.2.12-rc.1")) ||
		!f.LessThan(semver.MustParse("0.2.12-alpha.1")) {
		t.Errorf("%s must lie between 0.2.11 and every prerelease of 0.2.12", first)
	}
	// The stable/RC workflow publishes v* tags; `upgrade --version` looks up v<version>.
	for _, name := range []string{edge, first} {
		if matched, _ := path.Match("v*", name); matched || !edgeVersion.MatchString(name) {
			t.Errorf("edge tag %s must not look like a release tag", name)
		}
	}
}

func TestVersionRejectsInvalidInput(t *testing.T) {
	published := tags("v0.2.11")
	for name, tc := range map[string]struct {
		ancestors, published []string
		sha                  string
		when                 time.Time
		want                 string
	}{
		"short SHA":             {published, published, sha[:12], commitTime, "full lowercase SHA"},
		"uppercase SHA":         {published, published, strings.ToUpper(sha), commitTime, "full lowercase SHA"},
		"missing commit time":   {published, published, sha, time.Unix(0, 0), "commit time"},
		"no release in history": {nil, published, sha, commitTime, "no published release"},
		"nothing published":     {published, nil, sha, commitTime, "no published release"},
		"only edge tags":        {tags("0.2.12-edge.20261127151200.g5f525fa5abcd"), tags("0.2.12-edge.20261127151200.g5f525fa5abcd"), sha, commitTime, "no published release"},
	} {
		if _, err := Version(tc.ancestors, tc.published, tc.sha, tc.when); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
	dir := t.TempDir()
	list := filepath.Join(dir, "tags")
	if err := os.WriteFile(list, []byte("v0.2.11\n\n  v0.2.12-rc.1 \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := run([]string{"version", "-sha", sha, "-time", fmt.Sprint(commitTime.Unix()), "-ancestors", list, "-published", list}, &out); err != nil ||
		out.String() != "0.2.12-rc.1.edge.20261127151200.g5f525fa5abcd\n" {
		t.Errorf("version command: %q, %v", out.String(), err)
	}
	for _, args := range [][]string{
		{"version", "-sha", sha, "-time", "1", "-published", list},
		{"version", "-sha", sha, "-time", "1", "-ancestors", list},
		{"version", "-sha", sha, "-time", "1", "-ancestors", filepath.Join(dir, "missing"), "-published", list},
	} {
		if err := run(args, &out); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}

func runJSON(t *testing.T, runs ...map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"total_count": len(runs), "workflow_runs": runs})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func ciRun(id int, change func(map[string]any)) map[string]any {
	r := map[string]any{
		"id": id, "head_sha": sha, "head_branch": "main", "event": "push",
		"path": ".github/workflows/ci.yml", "status": "completed", "conclusion": "success",
		"html_url":        fmt.Sprintf("https://github.com/o/taba/actions/runs/%d", id),
		"repository":      map[string]any{"full_name": "o/taba"},
		"head_repository": map[string]any{"full_name": "o/taba"},
	}
	if change != nil {
		change(r)
	}
	return r
}

func TestEvidenceRequiresSuccessfulCIForTheExactMainCommit(t *testing.T) {
	url, err := Evidence(runJSON(t, ciRun(7, nil), ciRun(9, nil)), sha, "o/taba")
	if err != nil || url != "https://github.com/o/taba/actions/runs/9" {
		t.Fatalf("got %q, %v", url, err)
	}
	for name, tc := range map[string]struct {
		runs []map[string]any
		want string
	}{
		"missing":           {nil, "no .github/workflows/ci.yml push run"},
		"other commit":      {[]map[string]any{ciRun(1, func(r map[string]any) { r["head_sha"] = "0" + sha[1:] })}, "no "},
		"pull request":      {[]map[string]any{ciRun(1, func(r map[string]any) { r["event"] = "pull_request" })}, "no "},
		"other branch":      {[]map[string]any{ciRun(1, func(r map[string]any) { r["head_branch"] = "topic" })}, "no "},
		"other workflow":    {[]map[string]any{ciRun(1, func(r map[string]any) { r["path"] = ".github/workflows/edge.yml" })}, "no "},
		"fork head":         {[]map[string]any{ciRun(1, func(r map[string]any) { r["head_repository"] = map[string]any{"full_name": "x/taba"} })}, "no "},
		"other repository":  {[]map[string]any{ciRun(1, func(r map[string]any) { r["repository"] = map[string]any{"full_name": "x/taba"} })}, "no "},
		"running":           {[]map[string]any{ciRun(1, func(r map[string]any) { r["status"] = "in_progress"; r["conclusion"] = nil })}, "in_progress"},
		"failed":            {[]map[string]any{ciRun(1, func(r map[string]any) { r["conclusion"] = "failure" })}, "concluded failure"},
		"failed rerun":      {[]map[string]any{ciRun(1, nil), ciRun(2, func(r map[string]any) { r["conclusion"] = "cancelled" })}, "concluded cancelled"},
		"failed older run":  {[]map[string]any{ciRun(2, nil), ciRun(1, func(r map[string]any) { r["conclusion"] = "failure" })}, "concluded failure"},
		"skipped is no run": {[]map[string]any{ciRun(1, func(r map[string]any) { r["conclusion"] = "skipped" })}, "concluded skipped"},
	} {
		if _, err := Evidence(runJSON(t, tc.runs...), sha, "o/taba"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
	if _, err := Evidence(runJSON(t, ciRun(1, nil)), sha[:7], "o/taba"); err == nil {
		t.Error("short SHA accepted")
	}
	if _, err := Evidence([]byte("{"), sha, "o/taba"); err == nil {
		t.Error("malformed runs accepted")
	}
}

type entry struct {
	name string
	mode int64
	data string
}

func script(version string) string {
	return "#!/bin/sh\necho \"taba version " + version + "\"\n"
}

func goodEntries(version string) []entry {
	return []entry{{"LICENSE", 0o644, "MIT"}, {"taba", 0o755, script(version)}, {"wtc", 0o755, script(version)}}
}

func writeArchive(t *testing.T, path string, entries []entry) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// dist builds a synthetic, unpublished GoReleaser output. change may replace
// one platform's archive entries before checksums are written.
func dist(t *testing.T, version string, change func(platform string, entries []entry) []entry) string {
	t.Helper()
	dir := t.TempDir()
	var sums strings.Builder
	for _, p := range platforms {
		entries := goodEntries(version)
		if change != nil {
			entries = change(p, entries)
		}
		if entries == nil {
			continue
		}
		name := fmt.Sprintf("taba_%s_%s.tar.gz", version, p)
		writeArchive(t, filepath.Join(dir, name), entries)
		data, _ := os.ReadFile(filepath.Join(dir, name))
		sum := sha256.Sum256(data)
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(sum[:]), name)
	}
	if err := os.WriteFile(filepath.Join(dir, "checksums.txt"), []byte(sums.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

const version = "0.2.12-rc.7.edge.20261127151200.g5f525fa5abcd"

func host() string { return runtime.GOOS + "_" + runtime.GOARCH }

func TestVerifyAcceptsAnUnpublishedEdgePackage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("synthetic executables are shell scripts")
	}
	dir := dist(t, version, nil)
	m, err := Verify(dir, version, sha, "https://example.invalid/run/1", host())
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Artifacts) != len(platforms) || m.Tag != version || m.SourceSHA != sha || m.Channel != "edge" ||
		!reflect.DeepEqual(m.Executables, []string{"taba", "wtc"}) {
		t.Fatalf("unexpected manifest %+v", m)
	}
	manifest, body := filepath.Join(dir, "edge.json"), filepath.Join(dir, "notes.md")
	if err := writeOutputs(m, manifest, body); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(body)
	for _, want := range []string{sha, "Not a release", "docs/edge-builds.md", m.Artifacts[0].SHA256} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("notes lack %q:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), "brew install") || strings.Contains(string(data), "brew tap") {
		t.Fatal("notes must not offer Homebrew")
	}
	var round Manifest
	raw, _ := os.ReadFile(manifest)
	if err := json.Unmarshal(raw, &round); err != nil || !reflect.DeepEqual(round, m) {
		t.Fatalf("manifest round trip: %v", err)
	}
}

func TestVerifyRejectsBrokenPackages(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("synthetic executables are shell scripts")
	}
	only := func(platform string, f func([]entry) []entry) func(string, []entry) []entry {
		return func(p string, e []entry) []entry {
			if p == platform {
				return f(e)
			}
			return e
		}
	}
	other := "linux_arm64"
	if host() == other {
		other = "darwin_amd64"
	}
	cases := map[string]struct {
		change func(string, []entry) []entry
		want   string
	}{
		"missing platform": {only(other, func([]entry) []entry { return nil }), "missing " + other},
		"missing wtc":      {only(other, func(e []entry) []entry { return e[:2] }), "missing executable wtc"},
		"not executable":   {only(other, func(e []entry) []entry { e[2].mode = 0o644; return e }), "wtc must be one executable"},
		"extra executable": {only(other, func(e []entry) []entry { return append(e, entry{"helper", 0o755, "x"}) }), "unexpected entry helper"},
		"wrong version":    {only(host(), func(e []entry) []entry { e[1].data = script("0.2.11"); return e }), "not " + version},
	}
	for name, tc := range cases {
		if _, err := Verify(dist(t, version, tc.change), version, sha, "", host()); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}

	dir := dist(t, version, nil)
	tampered := filepath.Join(dir, fmt.Sprintf("taba_%s_%s.tar.gz", version, other))
	writeArchive(t, tampered, append(goodEntries(version), entry{"README.md", 0o644, "changed"}))
	if _, err := Verify(dir, version, sha, "", host()); err == nil || !strings.Contains(err.Error(), "does not match checksums.txt") {
		t.Errorf("tampered archive: %v", err)
	}

	dir = dist(t, version, nil)
	writeArchive(t, filepath.Join(dir, "taba_0.2.11_linux_amd64.tar.gz"), goodEntries("0.2.11"))
	if _, err := Verify(dir, version, sha, "", host()); err == nil || !strings.Contains(err.Error(), "unexpected archive") {
		t.Errorf("stray archive: %v", err)
	}

	dir = dist(t, version, nil)
	if _, err := Verify(dir, version, "0"+sha[1:], "", host()); err == nil || !strings.Contains(err.Error(), "does not name source commit") {
		t.Errorf("mismatched source commit: %v", err)
	}
	if _, err := Verify(dir, "0.2.12", sha, "", host()); err == nil || !strings.Contains(err.Error(), "not an edge version") {
		t.Errorf("release version: %v", err)
	}
	for _, name := range []string{"v" + version, "0.2.12-edge.20261127151200.g5f525fa5abcd", "0.2.12-rc.07.edge.20261127151200.g5f525fa5abcd"} {
		if _, err := Verify(dir, name, sha, "", host()); err == nil || !strings.Contains(err.Error(), "not an edge version") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func readYAML(t *testing.T, name string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return doc
}

// The edge package is the stable package under another version, without a
// tap formula or a GoReleaser publication.
func TestEdgeConfigMatchesStableBuildsWithoutPublishing(t *testing.T) {
	stable, edge := readYAML(t, ".goreleaser.yaml"), readYAML(t, ".goreleaser.edge.yaml")
	for _, key := range []string{"version", "project_name", "before", "builds", "archives", "checksum"} {
		if !reflect.DeepEqual(stable[key], edge[key]) {
			t.Errorf("%s differs between .goreleaser.yaml and .goreleaser.edge.yaml", key)
		}
	}
	for _, key := range []string{"brews", "homebrew_casks", "nfpms", "dockers", "announce", "blobs", "publishers"} {
		if _, ok := edge[key]; ok {
			t.Errorf("edge config must not have %s", key)
		}
	}
	if release, _ := edge["release"].(map[string]any); release["disable"] != true {
		t.Error("edge config must disable GoReleaser's release")
	}
	if snapshot, _ := edge["snapshot"].(map[string]any); snapshot["version_template"] != "{{ .Env.TABA_EDGE_VERSION }}" {
		t.Error("edge snapshot version must come from tools/edge-release version")
	}
	var built []string
	for _, b := range stable["builds"].([]any) {
		build := b.(map[string]any)
		for _, goos := range build["goos"].([]any) {
			for _, goarch := range build["goarch"].([]any) {
				built = append(built, fmt.Sprint(goos)+"_"+fmt.Sprint(goarch))
			}
		}
		if !strings.Contains(strings.Join(executables, " "), fmt.Sprint(build["binary"])) {
			t.Errorf("build %v is not a verified executable", build["binary"])
		}
	}
	for _, p := range platforms {
		if !strings.Contains(strings.Join(built, " "), p) {
			t.Errorf("platform %s is not built by the stable config", p)
		}
	}
}

func TestEdgeWorkflowPublishesOnlyBehindItsGates(t *testing.T) {
	wf := readYAML(t, ".github/workflows/edge.yml")
	on := wf["on"].(map[string]any)
	if _, ok := on["push"]; ok {
		t.Error("edge must not run on push")
	}
	if perms := wf["permissions"].(map[string]any); perms["contents"] != "read" || len(perms) != 1 {
		t.Errorf("default permissions must be read-only: %v", perms)
	}
	jobs := wf["jobs"].(map[string]any)
	for name, j := range jobs {
		job := j.(map[string]any)
		if perms, _ := job["permissions"].(map[string]any); perms["contents"] == "write" && name != "publish" {
			t.Errorf("job %s must not write contents", name)
		}
	}
	publish := jobs["publish"].(map[string]any)
	// The whole condition, so a weakened operator or a dropped gate fails.
	// pull_request is not among the events: a pull request never publishes.
	const gate = "(github.event_name == 'workflow_dispatch' || github.event_name == 'workflow_run') && " +
		"github.ref == 'refs/heads/main' && vars.TABA_EDGE_PUBLISH == 'true' && " +
		"needs.evidence.result == 'success' && needs.package.result == 'success'"
	if cond := condition(publish); cond != gate {
		t.Errorf("publish condition = %q, want %q", cond, gate)
	}
	if needs := fmt.Sprint(publish["needs"]); needs != "[evidence package]" {
		t.Errorf("publish needs = %s", needs)
	}
	// Every action is pinned to a commit: the package job's output is attested and published.
	pinned := regexp.MustCompile(`^[\w.-]+/[\w.-]+@[0-9a-f]{40}$`)
	for name, j := range jobs {
		for _, s := range j.(map[string]any)["steps"].([]any) {
			if uses, ok := s.(map[string]any)["uses"].(string); ok && !pinned.MatchString(uses) {
				t.Errorf("job %s uses unpinned action %s", name, uses)
			}
		}
	}
	if publish["environment"] != "edge" {
		t.Error("publish must run in the protected edge environment")
	}
	var run strings.Builder
	for _, s := range publish["steps"].([]any) {
		fmt.Fprint(&run, s.(map[string]any)["run"])
	}
	for _, want := range []string{"--prerelease", "--latest=false", "git/ref/tags/$VERSION", "sha256sum --check"} {
		if !strings.Contains(run.String(), want) {
			t.Errorf("publish steps lack %q", want)
		}
	}
	for _, forbidden := range []string{"release-notes", "homebrew", "HOMEBREW", "git push", "--clobber", "upload"} {
		if strings.Contains(run.String(), forbidden) {
			t.Errorf("publish steps must not use %q", forbidden)
		}
	}

	stable := readYAML(t, ".github/workflows/release.yml")["on"].(map[string]any)
	tags := stable["push"].(map[string]any)["tags"].([]any)
	if len(tags) != 1 || tags[0] != "v*" {
		t.Fatalf("stable release trigger changed (%v); recheck edge tag isolation", tags)
	}
}

func condition(job map[string]any) string {
	return strings.Join(strings.Fields(fmt.Sprint(job["if"])), " ")
}

func step(t *testing.T, job map[string]any, name string) map[string]any {
	t.Helper()
	for _, s := range job["steps"].([]any) {
		if st := s.(map[string]any); st["name"] == name || st["id"] == name || st["uses"] == name {
			return st
		}
	}
	t.Fatalf("no step %q", name)
	return nil
}

// Every successful CI push run on main of this repository starts an edge
// build of exactly its commit; nothing else that CI completes does.
func TestEdgeWorkflowStartsFromGreenMainCI(t *testing.T) {
	wf := readYAML(t, ".github/workflows/edge.yml")
	ci := readYAML(t, ciWorkflow)
	trigger, _ := wf["on"].(map[string]any)["workflow_run"].(map[string]any)
	want := map[string]any{"workflows": []any{ci["name"]}, "types": []any{"completed"}, "branches": []any{"main"}}
	if !reflect.DeepEqual(trigger, want) {
		t.Errorf("workflow_run trigger = %v, want %v", trigger, want)
	}
	if push := ci["on"].(map[string]any)["push"].(map[string]any); !reflect.DeepEqual(push["branches"], []any{"main"}) {
		t.Errorf("CI must run on pushes to main: %v", push)
	}
	if dispatch := wf["on"].(map[string]any)["workflow_dispatch"].(map[string]any); dispatch["inputs"].(map[string]any)["sha"].(map[string]any)["required"] != true {
		t.Error("a manual run must name its commit")
	}

	jobs := wf["jobs"].(map[string]any)
	evidence := jobs["evidence"].(map[string]any)
	const gate = "github.event_name == 'workflow_dispatch' || (github.event_name == 'workflow_run' && " +
		"github.event.workflow_run.event == 'push' && github.event.workflow_run.conclusion == 'success' && " +
		"github.event.workflow_run.head_branch == 'main' && " +
		"github.event.workflow_run.head_repository.id == github.repository_id)"
	if cond := condition(evidence); cond != gate {
		t.Errorf("evidence condition = %q, want %q", cond, gate)
	}
	// The commit is the one CI ran for, or the one a maintainer named, and it
	// still passes the main, ancestry and evidence checks.
	check := step(t, evidence, "check")
	if sha := check["env"].(map[string]any)["SHA"]; sha != "${{ github.event.workflow_run.head_sha || inputs.sha }}" {
		t.Errorf("evidence SHA = %v", sha)
	}
	for _, want := range []string{"git merge-base --is-ancestor \"$SHA\" HEAD", "edge-release evidence", "event=push&branch=main"} {
		if !strings.Contains(fmt.Sprint(check["run"]), want) {
			t.Errorf("evidence check lacks %q", want)
		}
	}
	if !strings.Contains(fmt.Sprint(step(t, evidence, "Require the trusted main workflow")["run"]), "refs/heads/main") {
		t.Error("evidence must require the main workflow")
	}

	// A pull request packages without evidence; an automatic run packages
	// only a commit that is not yet published.
	const pkg = "!cancelled() && ((needs.evidence.result == 'success' && needs.evidence.outputs.published == '') || " +
		"(github.event_name == 'pull_request' && needs.evidence.result == 'skipped'))"
	if cond := condition(jobs["package"].(map[string]any)); cond != pkg {
		t.Errorf("package condition = %q, want %q", cond, pkg)
	}
	published := step(t, evidence, "published")
	if published["if"] != "github.event_name == 'workflow_run'" {
		t.Errorf("only an automatic run skips an already published commit: %v", published["if"])
	}
	if sha := published["env"].(map[string]any)["SHA"]; sha != "${{ steps.check.outputs.sha }}" {
		t.Errorf("the skip must look for the checked commit's tag, not %v", sha)
	}
	if out := evidence["outputs"].(map[string]any)["published"]; out != "${{ steps.published.outputs.tag }}" {
		t.Errorf("evidence must hand the published tag to package: %v", out)
	}
	checkout := step(t, evidence, "actions/checkout@11d5960a326750d5838078e36cf38b85af677262")
	if with := checkout["with"].(map[string]any); with["fetch-depth"] != 0 || with["fetch-tags"] != true {
		t.Errorf("evidence must fetch main's history and tags: %v", with)
	}
}

// Commits on main never cancel each other: rapid merges each get their own
// edge build.
func TestEdgeWorkflowNeverCancelsAnotherCommit(t *testing.T) {
	wf := readYAML(t, ".github/workflows/edge.yml")
	want := map[string]any{
		"group":              "edge-${{ github.event.workflow_run.head_sha || inputs.sha || github.ref }}",
		"cancel-in-progress": false,
	}
	if got := wf["concurrency"]; !reflect.DeepEqual(got, want) {
		t.Errorf("workflow concurrency = %v, want %v", got, want)
	}
	publish := wf["jobs"].(map[string]any)["publish"].(map[string]any)
	// Publications are serialized, and every waiting one is kept.
	want = map[string]any{"group": "edge-publish", "cancel-in-progress": false, "queue": "max"}
	if got := publish["concurrency"]; !reflect.DeepEqual(got, want) {
		t.Errorf("publish concurrency = %v, want %v", got, want)
	}
}

type gitRepo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) gitRepo {
	t.Helper()
	r := gitRepo{t, t.TempDir()}
	r.git("init", "-q")
	return r
}

func (r gitRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	cmd.Dir = r.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r gitRepo) commit(message string) string {
	r.t.Helper()
	r.git("commit", "-q", "--allow-empty", "-m", message)
	return r.git("rev-parse", "HEAD")
}

func runStep(t *testing.T, script, dir string, env ...string) (string, error) {
	t.Helper()
	tmp := t.TempDir()
	output := filepath.Join(tmp, "output")
	cmd := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GITHUB_OUTPUT="+output, "RUNNER_TEMP="+tmp, "GITHUB_REPOSITORY=o/taba")
	for k, v := range readYAML(t, ".github/workflows/edge.yml")["env"].(map[string]any) {
		cmd.Env = append(cmd.Env, k+"="+fmt.Sprint(v))
	}
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), err
	}
	data, err := os.ReadFile(output)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}

func fakeBin(t *testing.T, scripts map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return "PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH")
}

func workflowJob(t *testing.T, name string) map[string]any {
	t.Helper()
	return readYAML(t, ".github/workflows/edge.yml")["jobs"].(map[string]any)[name].(map[string]any)
}

func TestEdgeWorkflowSkipFindsTheCommitsEdgeTag(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the step is a bash script")
	}
	script := fmt.Sprint(step(t, workflowJob(t, "evidence"), "published")["run"])
	repo := newRepo(t)
	source := repo.commit("source")
	other := repo.commit("other")
	skip := func() string {
		t.Helper()
		got, err := runStep(t, script, repo.dir, "SHA="+source)
		if err != nil {
			t.Fatalf("skip step: %v\n%s", err, got)
		}
		return got
	}

	if got := skip(); got != "" {
		t.Fatalf("no edge tag yet, step wrote %q", got)
	}
	own := "0.2.12-rc.7.edge.20261127151200.g" + source[:12]
	for _, tag := range []string{"0.2.12-rc.7.edge.20261127151200.g" + other[:12], "v0.2.12", "v" + own, own + "-x", own + "0", "0.2.12-rc.1", "x0.2.12-edge.20261127151200.g" + source[:12]} {
		repo.git("tag", tag, other)
	}
	if got := skip(); got != "" {
		t.Fatalf("only other commits' and non-edge tags exist, step wrote %q", got)
	}
	for _, tag := range []string{"0.2.12-edge.20261127151200.g" + source[:12], own, "0.2.13-0.edge.20261127151200.g" + source[:12]} {
		repo.git("tag", tag, source)
		if got := skip(); got != "tag="+tag+"\n" {
			t.Fatalf("published commit: step wrote %q, want tag=%s", got, tag)
		}
		repo.git("tag", "-d", tag)
	}
}

func TestEdgeWorkflowPublishesOneEdgeBuildPerCommit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the step is a bash script")
	}
	script := fmt.Sprint(step(t, workflowJob(t, "publish"), "Refuse an existing edge tag")["run"])
	version := "0.2.12-rc.8.edge.20261127151200.g" + sha[:12]
	refuse := func(existing ...string) (string, error) {
		t.Helper()
		dir := t.TempDir()
		list := filepath.Join(dir, "tags")
		if err := os.WriteFile(list, []byte(strings.Join(existing, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gh := `case "$*" in
*"git/ref/tags/` + version + `"*) grep -qx '` + version + `' '` + list + `' ;;
'api --paginate repos/o/taba/git/matching-refs/tags/ --jq .[].ref | ltrimstr("refs/tags/")') cat '` + list + `' ;;
*) echo "unexpected gh $*" >&2; exit 2 ;;
esac
`
		return runStep(t, script, dir, fakeBin(t, map[string]string{"gh": gh}), "VERSION="+version, "SHA="+sha)
	}
	for _, existing := range [][]string{
		nil,
		{"v0.2.12-rc.8", "0.2.12-rc.7.edge.20261127151200.g0" + sha[1:12], "v" + version},
	} {
		if out, err := refuse(existing...); err != nil {
			t.Errorf("%v: refused: %v\n%s", existing, err, out)
		}
	}
	for _, existing := range []string{version, "0.2.12-rc.7.edge.20261127151200.g" + sha[:12], "0.2.12-edge.20261127151200.g" + sha[:12]} {
		if out, err := refuse("v0.2.12-rc.8", existing); err == nil || !strings.Contains(out, "never replaced") {
			t.Errorf("%s exists, publication not refused: %v\n%s", existing, err, out)
		}
	}
}

func TestEdgeWorkflowNamesTheBuildAfterItsPublishedRelease(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the step is a bash script")
	}
	if testing.Short() {
		t.Skip("builds tools/edge-release with the Go toolchain")
	}
	tool := filepath.Join(t.TempDir(), "edge-release")
	if out, err := exec.Command("go", "build", "-o", tool, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	pkg := workflowJob(t, "package")
	steps := pkg["steps"].([]any)
	if first := steps[0].(map[string]any); first["id"] != "releases" {
		t.Errorf("the release list must be read before any step runs the commit's code, not after %v", first)
	}
	for _, s := range steps[1:] {
		if env, _ := s.(map[string]any)["env"].(map[string]any); env["GH_TOKEN"] != nil {
			t.Errorf("only the release list may hold the token: %v", s)
		}
	}
	script := fmt.Sprint(step(t, pkg, "releases")["run"]) + "\n" + fmt.Sprint(step(t, pkg, "version")["run"])
	if with := step(t, pkg, "actions/checkout@11d5960a326750d5838078e36cf38b85af677262")["with"].(map[string]any); with["fetch-depth"] != 0 || with["fetch-tags"] != true {
		t.Errorf("package must fetch the commit's history and tags: %v", with)
	}
	repo := newRepo(t)
	stable := repo.commit("0.2.11")
	repo.git("tag", "v0.2.11")
	afterStable := repo.commit("first change")
	rc7 := repo.commit("0.2.12-rc.7")
	repo.git("tag", "v0.2.12-rc.7")
	repo.git("tag", "0.2.12-edge.20261127151200.g"+rc7[:12])
	rc8 := repo.commit("0.2.12-rc.8")
	repo.git("tag", "v0.2.12-rc.8")

	published := filepath.Join(t.TempDir(), "published")
	bin := fakeBin(t, map[string]string{
		"gh": `case "$*" in
'api --paginate repos/o/taba/releases?per_page=100 --jq .[] | select(.draft | not) | .tag_name') cat '` + published + `' ;;
*) echo "unexpected gh $*" >&2; exit 2 ;;
esac
`,
		"go": `[ "$1 $2" = "run ./tools/edge-release" ] || exit 2
shift 2
exec '` + tool + `' "$@"
`,
	})
	name := func(commit string, releases ...string) string {
		t.Helper()
		if err := os.WriteFile(published, []byte(strings.Join(releases, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		repo.git("checkout", "-q", "--detach", commit)
		out, err := runStep(t, script, repo.dir, bin)
		if err != nil {
			t.Fatalf("name step: %v\n%s", err, out)
		}
		version := strings.TrimPrefix(strings.Split(out, "\n")[1], "version=")
		when := time.Unix(mustInt(t, repo.git("show", "-s", "--format=%ct", commit)), 0).UTC().Format("20060102150405")
		return strings.Replace(version, when, "<time>", 1)
	}
	for _, tc := range []struct {
		commit   string
		releases []string
		want     string
	}{
		{stable, []string{"v0.2.11"}, "0.2.12-0.edge.<time>.g" + stable[:12]},
		{afterStable, []string{"v0.2.11", "v0.2.12-rc.7", "v0.2.12-rc.8"}, "0.2.12-0.edge.<time>.g" + afterStable[:12]},
		{rc7, []string{"v0.2.11", "v0.2.12-rc.7", "0.2.12-edge.20261127151200.g" + rc7[:12]}, "0.2.12-rc.7.edge.<time>.g" + rc7[:12]},
		{rc8, []string{"v0.2.11", "v0.2.12-rc.7"}, "0.2.12-rc.7.edge.<time>.g" + rc8[:12]},
		{rc8, []string{"v0.2.11", "v0.2.12-rc.7", "v0.2.12-rc.8"}, "0.2.12-rc.8.edge.<time>.g" + rc8[:12]},
	} {
		if got := name(tc.commit, tc.releases...); got != tc.want {
			t.Errorf("%s with %v: got %s, want %s", tc.commit[:7], tc.releases, got, tc.want)
		}
	}
	if out, err := runStep(t, script, repo.dir, bin); err != nil || !strings.HasPrefix(out, "sha="+rc8+"\n") {
		t.Errorf("step output %q, %v", out, err)
	}
}

func mustInt(t *testing.T, s string) int64 {
	t.Helper()
	var n int64
	if _, err := fmt.Sscan(s, &n); err != nil {
		t.Fatal(err)
	}
	return n
}
