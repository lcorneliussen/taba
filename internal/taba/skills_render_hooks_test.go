package taba

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The pre-hook records where it ran; the post-hook refuses to run unless the
// pre-hook already did, and records which hook file Cursor was linked to, so
// a marker line proves the order, the cwd and the rendered result at once.
const (
	skillsRenderPreHook  = "#!/bin/sh\nprintf '%s|%s\\n' \"$(pwd -P)\" \"$WTC_COLLECTION\" >> .skills-render-pre\n"
	skillsRenderPostHook = "#!/bin/sh\n[ -f .skills-render-pre ] || exit 41\nprintf '%s|%s|%s\\n' \"$(pwd -P)\" \"$WTC_COLLECTION\" \"$(readlink .cursor/hooks.json)\" >> .skills-render-post\n"
)

// installSkillsRenderFixture commits skills.render hooks and both agent hook
// files to the fixture harness, so every collection created from it has them.
func installSkillsRenderFixture(t *testing.T, c *Context, extra map[string]string) {
	t.Helper()
	harness := filepath.Join(c.Workspace, "source-agent-harness")
	files := map[string]string{
		"hooks/wtc/skills.render.pre.sh":  skillsRenderPreHook,
		"hooks/wtc/skills.render.post.sh": skillsRenderPostHook,
		"hooks/agent-env.json":            "{\"hooks\":{}}\n",
		"hooks/cursor-hooks.json":         "{\"version\":1,\"hooks\":{}}\n",
	}
	for path, body := range extra {
		files[path] = body
	}
	for path, body := range files {
		mode := os.FileMode(0644)
		if strings.HasSuffix(path, ".sh") {
			mode = 0755
		}
		fixtureFile(t, filepath.Join(harness, path), body, mode)
	}
	fixtureGit(t, "-C", harness, "add", "-A")
	fixtureGit(t, "-C", harness, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "skills render hook fixture")
	fixtureGit(t, "--git-dir="+filepath.Join(c.Workspace, ".bare", "agent-harness.git"), "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*")
}

// assertSkillsRenderHooksRanOnce checks one pre and one post line, each run
// with the rendered collection as its working directory.
func assertSkillsRenderHooksRanOnce(t *testing.T, collection, cursorTarget string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(collection)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(collection)
	for marker, want := range map[string]string{
		".skills-render-pre":  dir + "|" + name + "\n",
		".skills-render-post": dir + "|" + name + "|" + cursorTarget + "\n",
	} {
		got, err := os.ReadFile(filepath.Join(collection, marker))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, want %q (%v)", marker, got, want, err)
		}
	}
}

func clearSkillsRenderMarkers(t *testing.T, collection string) {
	t.Helper()
	for _, marker := range []string{".skills-render-pre", ".skills-render-post"} {
		if err := os.Remove(filepath.Join(collection, marker)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

func TestNewCollectionRunsSkillsRenderHooksAndLinksCursorHookFile(t *testing.T) {
	c := newWorkspaceFixture(t)
	installSkillsRenderFixture(t, c, nil)
	// Run from somewhere else, so a hook that inherited this process's cwd
	// would write its marker in the wrong place.
	t.Chdir(t.TempDir())
	r, err := c.NewCollection(NewOptions{Slug: "rendered", Repos: []string{"widget"}})
	if err != nil {
		t.Fatal(err)
	}
	assertSkillsRenderHooksRanOnce(t, r.Collection, "../harness/hooks/cursor-hooks.json")
	if got, err := os.Readlink(filepath.Join(r.Collection, ".claude", "settings.json")); err != nil || got != "../harness/hooks/agent-env.json" {
		t.Fatalf("Claude hook file = %q (%v)", got, err)
	}
}

func TestAddRepositoriesRunsSkillsRenderHooksAndLinksCursorHookFile(t *testing.T) {
	c := newWorkspaceFixture(t)
	installSkillsRenderFixture(t, c, nil)
	r, err := c.NewCollection(NewOptions{Slug: "existing"})
	if err != nil {
		t.Fatal(err)
	}
	clearSkillsRenderMarkers(t, r.Collection)
	// A collection rendered before the harness had a Cursor file still links
	// Cursor to the shared one; add-repo must move it.
	cursor := filepath.Join(r.Collection, ".cursor", "hooks.json")
	if err := os.Remove(cursor); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../harness/hooks/agent-env.json", cursor); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if _, err := c.AddRepositories(AddRepoOptions{Collection: "existing", Repos: []string{"widget"}}); err != nil {
		t.Fatal(err)
	}
	assertSkillsRenderHooksRanOnce(t, r.Collection, "../harness/hooks/cursor-hooks.json")
}

func TestCatchUpRunsSkillsRenderHooksOnceAndLinksCursorHookFile(t *testing.T) {
	c := newWorkspaceFixture(t)
	installSkillsRenderFixture(t, c, nil)
	r, err := c.NewCollection(NewOptions{Slug: "caught-up"})
	if err != nil {
		t.Fatal(err)
	}
	clearSkillsRenderMarkers(t, r.Collection)
	if err := os.Remove(filepath.Join(r.Collection, ".cursor", "hooks.json")); err != nil {
		t.Fatal(err)
	}
	target := catchUpTarget{collection: "caught-up", path: filepath.Join(r.Collection, "harness"), repo: "agent-harness", harness: true, managed: true}
	opt := CatchUpOptions{NoEnv: true, NoMCP: true, NoSecrets: true}

	planned := CatchUpReport{Initiator: c.Collection}
	opt.DryRun = true
	c.catchUpHooks(&planned, target, opt, false)
	for _, marker := range []string{".skills-render-pre", ".skills-render-post", ".cursor/hooks.json"} {
		if _, err := os.Lstat(filepath.Join(r.Collection, marker)); !os.IsNotExist(err) {
			t.Fatalf("dry-run catch-up wrote %s: %v", marker, err)
		}
	}

	report := CatchUpReport{Initiator: c.Collection}
	opt.DryRun = false
	t.Chdir(t.TempDir())
	c.catchUpHooks(&report, target, opt, false)
	if len(report.Outcomes) != 1 || report.Outcomes[0].Repo != "skills" || report.Outcomes[0].Outcome != "ok" {
		t.Fatalf("skills render outcome: %+v", report.Outcomes)
	}
	assertSkillsRenderHooksRanOnce(t, r.Collection, "../harness/hooks/cursor-hooks.json")
}

func TestSkillsRenderPreHookVetoStopsNewAndAddRepo(t *testing.T) {
	for _, add := range []bool{false, true} {
		name := "new"
		if add {
			name = "add-repo"
		}
		t.Run(name, func(t *testing.T) {
			c := newWorkspaceFixture(t)
			var collection string
			var err error
			if add {
				installSkillsRenderFixture(t, c, nil)
				r, createErr := c.NewCollection(NewOptions{Slug: "existing"})
				if createErr != nil {
					t.Fatal(createErr)
				}
				collection = r.Collection
				clearSkillsRenderMarkers(t, collection)
				fixtureFile(t, filepath.Join(collection, "harness", "hooks", "wtc", "skills.render.pre.sh"), "#!/bin/sh\nexit 35\n", 0755)
				_, err = c.AddRepositories(AddRepoOptions{Collection: "existing", Repos: []string{"widget"}})
			} else {
				installSkillsRenderFixture(t, c, map[string]string{"hooks/wtc/skills.render.pre.sh": "#!/bin/sh\nexit 35\n"})
				collection = filepath.Join(c.Workspace, "vetoed")
				_, err = c.NewCollection(NewOptions{Slug: "vetoed", Repos: []string{"widget"}})
			}
			if err == nil || !strings.Contains(err.Error(), "skills.render.pre") {
				t.Fatalf("expected skills.render.pre veto, got %v", err)
			}
			for _, path := range []string{".skills-render-post", "widget/init-ran"} {
				if _, err := os.Stat(filepath.Join(collection, path)); !os.IsNotExist(err) {
					t.Fatalf("%s exists after veto: %v", path, err)
				}
			}
			if !add {
				if _, err := os.Lstat(filepath.Join(collection, ".agents")); !os.IsNotExist(err) {
					t.Fatalf("new rendered skills after veto: %v", err)
				}
			}
		})
	}
}

func TestSkillsRenderPostHookFailureDoesNotUndoNewOrAddRepo(t *testing.T) {
	c := newWorkspaceFixture(t)
	// The hook leaves a marker before failing, so a pass proves it ran.
	installSkillsRenderFixture(t, c, map[string]string{"hooks/wtc/skills.render.post.sh": "#!/bin/sh\ntouch .skills-render-post-failed\nexit 36\n"})
	marker := func(command string, r NewResult) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(r.Collection, ".skills-render-post-failed")); err != nil {
			t.Fatalf("%s did not run the post-hook: %v", command, err)
		}
		if err := os.Remove(filepath.Join(r.Collection, ".skills-render-post-failed")); err != nil {
			t.Fatal(err)
		}
	}
	r, err := c.NewCollection(NewOptions{Slug: "warned"})
	if err != nil {
		t.Fatalf("post-hook failure failed new: %v", err)
	}
	marker("new", r)
	if _, err := c.AddRepositories(AddRepoOptions{Collection: "warned", Repos: []string{"widget"}}); err != nil {
		t.Fatalf("post-hook failure failed add-repo: %v", err)
	}
	marker("add-repo", r)
	if _, err := os.Stat(filepath.Join(r.Collection, "widget", "init-ran")); err != nil {
		t.Fatalf("add-repo did not complete: %v", err)
	}
}

func TestRenderSkillsLinksCursorHookFile(t *testing.T) {
	type state struct{ agentEnv, cursor bool }
	link := func(name string) string { return "../harness/hooks/" + name }
	for _, tc := range []struct {
		name         string
		files        state
		claude       string
		cursor       string
		previousLink string
	}{
		{name: "cursor file", files: state{true, true}, claude: link("agent-env.json"), cursor: link("cursor-hooks.json")},
		{name: "cursor file replaces shared link", files: state{true, true}, claude: link("agent-env.json"), cursor: link("cursor-hooks.json"), previousLink: link("agent-env.json")},
		{name: "fallback to shared file", files: state{true, false}, claude: link("agent-env.json"), cursor: link("agent-env.json")},
		{name: "fallback after cursor file removed", files: state{true, false}, claude: link("agent-env.json"), cursor: link("agent-env.json"), previousLink: link("cursor-hooks.json")},
		{name: "cursor file only", files: state{false, true}, cursor: link("cursor-hooks.json")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fixture(t)
			if tc.files.agentEnv {
				fixtureFile(t, filepath.Join(c.Harness, "hooks", "agent-env.json"), "{}\n", 0644)
			}
			if tc.files.cursor {
				fixtureFile(t, filepath.Join(c.Harness, "hooks", "cursor-hooks.json"), "{}\n", 0644)
			}
			cursor := filepath.Join(c.Collection, ".cursor", "hooks.json")
			if tc.previousLink != "" {
				if err := os.MkdirAll(filepath.Dir(cursor), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(tc.previousLink, cursor); err != nil {
					t.Fatal(err)
				}
			}
			dry, err := c.RenderSkills(SkillRenderOptions{DryRun: true})
			if err != nil {
				t.Fatal(err)
			}
			if tc.previousLink != "" {
				if got, _ := os.Readlink(cursor); got != tc.previousLink {
					t.Fatalf("dry run moved the Cursor link to %q", got)
				}
			} else if _, err := os.Lstat(cursor); !os.IsNotExist(err) {
				t.Fatalf("dry run linked Cursor: %v", err)
			}
			if !strings.Contains(strings.Join(dry.Actions, "\n"), "would link: .cursor/hooks.json -> "+tc.cursor) {
				t.Fatalf("dry run did not plan the Cursor link: %v", dry.Actions)
			}
			if _, err := c.RenderSkills(SkillRenderOptions{}); err != nil {
				t.Fatal(err)
			}
			if got, err := os.Readlink(cursor); err != nil || got != tc.cursor {
				t.Fatalf(".cursor/hooks.json -> %q, want %q (%v)", got, tc.cursor, err)
			}
			got, err := os.Readlink(filepath.Join(c.Collection, ".claude", "settings.json"))
			if tc.claude == "" {
				if !os.IsNotExist(err) {
					t.Fatalf("Claude linked without its hook file: %q (%v)", got, err)
				}
			} else if err != nil || got != tc.claude {
				t.Fatalf(".claude/settings.json -> %q, want %q (%v)", got, tc.claude, err)
			}
			// Retirement removes the links it can identify as generated.
			if err := removeManagedAgentFiles(c.Collection); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(cursor); !os.IsNotExist(err) {
				t.Fatalf("retirement left the generated Cursor link: %v", err)
			}
		})
	}
}

func TestRenderSkillsKeepsLocalCursorHookFile(t *testing.T) {
	c := fixture(t)
	fixtureFile(t, filepath.Join(c.Harness, "hooks", "agent-env.json"), "{}\n", 0644)
	fixtureFile(t, filepath.Join(c.Harness, "hooks", "cursor-hooks.json"), "{}\n", 0644)
	local := filepath.Join(c.Collection, ".cursor", "hooks.json")
	fixtureFile(t, local, "{\"local\":true}\n", 0644)
	r, err := c.RenderSkills(SkillRenderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(r.Actions, "\n"), "skip local override: .cursor/hooks.json") {
		t.Fatalf("local override not reported: %v", r.Actions)
	}
	info, err := os.Lstat(local)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("local Cursor hook file replaced: %v", err)
	}
	if body, _ := os.ReadFile(local); string(body) != "{\"local\":true}\n" {
		t.Fatalf("local Cursor hook file changed: %q", body)
	}
	if err := removeManagedAgentFiles(c.Collection); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(local); err != nil {
		t.Fatalf("retirement removed a local Cursor hook file: %v", err)
	}
}
