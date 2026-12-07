package taba

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// progressLog records progress steps and hook runs in one file, so its order
// is the order in which they happened.
func progressLog(t *testing.T, path string) (record func(string), read func() []string) {
	t.Helper()
	record = func(line string) {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(line + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	read = func() []string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	return record, read
}

// progressHook writes a harness hook that logs its run and writes to the
// terminal, as a real hook would.
func progressHook(t *testing.T, harness, event, events string) {
	t.Helper()
	fixtureFile(t, filepath.Join(harness, "hooks", "wtc", event+".sh"), "#!/bin/sh\necho hook:"+event+" >> '"+events+"'\necho 'hook output on the terminal' >&2\n", 0755) // taba:allow-wtc: harness hooks live in hooks/wtc
}

// requireHiddenBefore fails unless the line was hidden right before the hook
// ran.
func requireHiddenBefore(t *testing.T, lines []string, hook string) {
	t.Helper()
	at := slices.Index(lines, hook)
	if at < 1 || lines[at-1] != "step:" {
		t.Fatalf("the line was not hidden right before %s wrote: %q", hook, lines)
	}
}

// requireInOrder fails unless want appear in lines in this order.
func requireInOrder(t *testing.T, lines []string, want ...string) {
	t.Helper()
	last := -1
	for _, line := range want {
		at := slices.Index(lines, line)
		if at <= last {
			t.Fatalf("want %q in order, got %q", want, lines)
		}
		last = at
	}
}

func TestNewCollectionProgressNamesStepsAndHidesTheLineBeforeHooks(t *testing.T) {
	c := newWorkspaceFixture(t)
	events := filepath.Join(c.Workspace, "events")
	progressHook(t, c.Harness, "new.pre", events)
	record, read := progressLog(t, events)
	plain, err := c.NewCollection(NewOptions{Slug: "plain", Repos: []string{"widget"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(events); err != nil {
		t.Fatal(err)
	}
	reported, err := c.NewCollection(NewOptions{Slug: "reported", Repos: []string{"widget"},
		Progress: func(step string) { record("step:" + step) }})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plain.Repositories, reported.Repositories) || reported.IntendedBranch != "reported" {
		t.Fatalf("progress changed the result:\n%+v\n%+v", plain, reported)
	}
	if c.progress != nil {
		t.Fatal("NewCollection left its progress on the caller's context")
	}
	lines := read()
	requireHiddenBefore(t, lines, "hook:new.pre")
	requireInOrder(t, lines, "hook:new.pre", "step:fetching repositories", "step:checking out harness",
		"step:checking out widget", "step:writing the collection environment", "step:linking secrets",
		"step:rendering skills", "step:running init in widget")
	// runRepoCommand hides the line before each init hook, whether or not
	// the hook writes.
	init := slices.Index(lines, "step:running init in widget")
	if init < 0 || init+1 >= len(lines) || lines[init+1] != "step:" {
		t.Fatalf("the line was not hidden before the init hook: %q", lines)
	}
}

func TestAddRepositoriesProgressNamesStepsAndHidesTheLineBeforeHooks(t *testing.T) {
	c := newWorkspaceFixture(t)
	base, err := c.NewCollection(NewOptions{Slug: "existing"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := OpenCollection(base.Collection)
	if err != nil {
		t.Fatal(err)
	}
	events := filepath.Join(c.Workspace, "events")
	progressHook(t, target.Harness, "add-repo.pre", events)
	progressHook(t, target.Harness, "add-repo.post", events)
	record, read := progressLog(t, events)
	result, err := target.AddRepositories(AddRepoOptions{Repos: []string{"widget"},
		Progress: func(step string) { record("step:" + step) }})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.Added, []string{"widget"}) {
		t.Fatalf("unexpected result: %+v", result)
	}
	if target.progress != nil {
		t.Fatal("AddRepositories left its progress on the caller's context")
	}
	lines := read()
	requireHiddenBefore(t, lines, "hook:add-repo.pre")
	requireHiddenBefore(t, lines, "hook:add-repo.post")
	requireInOrder(t, lines, "hook:add-repo.pre", "step:checking out widget", "step:writing the collection environment",
		"step:linking secrets", "step:rendering skills", "step:running init in widget", "hook:add-repo.post")
}

func TestReportProgressWithoutACallbackIsANoOp(t *testing.T) {
	c := newWorkspaceFixture(t)
	// A nil callback is the default for every caller that does not ask.
	var nilContext *Context
	nilContext.reportProgress("ignored")
	c.reportProgress("ignored")
	if c.withProgress(nil) != c {
		t.Fatal("withProgress(nil) copied the context")
	}
}

func TestAdHocNewProgressReachesTheNewCollection(t *testing.T) {
	root := adHocFixture(t)
	source := adHocSource(t, root, "widget", "develop")
	c := initAdHoc(t, filepath.Join(root, "task"))
	addAdHoc(t, c, AdHocRepoOptions{Spec: "file://" + source, Target: "develop"})
	var steps []string
	if _, err := c.NewCollection(NewOptions{Slug: "next", Repos: []string{"widget"},
		Progress: func(step string) { steps = append(steps, "step:"+step) }}); err != nil {
		t.Fatal(err)
	}
	// The checkout and setup run in the new collection's own context: they
	// report only if the creation handed its progress on.
	requireInOrder(t, steps, "step:creating next", "step:registering widget", "step:checking out widget",
		"step:writing the collection environment", "step:rendering skills")
}

func TestProgressComesBackAfterTheOriginNotice(t *testing.T) {
	// A forge rename: the owner's origin follows the registry, with a notice.
	c := newWorkspaceFixture(t)
	forge := filepath.Join(c.Workspace, "forge")
	for _, name := range []string{"widget", "gadget"} {
		fixtureGit(t, "clone", "-q", "--bare", filepath.Join(c.Workspace, "source-widget"), filepath.Join(forge, name))
	}
	owner := filepath.Join(c.Workspace, ".bare", "widget.git")
	fixtureGit(t, "--git-dir="+owner, "remote", "set-url", "origin", "file://"+filepath.Join(forge, "widget"))
	renameWidget(t, c.Collection, "file://"+filepath.Join(forge, "gadget"))
	configRoot := c.ConfigRoot
	c, err := OpenCollection(c.Collection)
	if err != nil {
		t.Fatal(err)
	}
	c.ConfigRoot = configRoot
	var steps []string
	if _, err := c.NewCollection(NewOptions{Slug: "fresh", Repos: []string{"gadget"},
		Progress: func(step string) { steps = append(steps, "step:"+step) }}); err != nil {
		t.Fatal(err)
	}
	if got := fixtureGit(t, "--git-dir="+owner, "remote", "get-url", "origin"); got != "file://"+filepath.Join(forge, "gadget") {
		t.Fatalf("checkout left origin at %s", got)
	}
	// The notice hides the line; the fetch that follows names itself again.
	at := slices.Index(steps, "step:fetching gadget")
	if at < 1 || steps[at-1] != "step:" || slices.Index(steps, "step:checking out gadget") > at {
		t.Fatalf("the line did not come back right after the origin notice: %q", steps)
	}
}
