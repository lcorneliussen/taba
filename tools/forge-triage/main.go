package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const defaultRepo = "lcorneliussen/taba"

const notesDir = "internal/taba/release-notes"

func main() {
	err := run(os.Args[1:], os.Stdout, time.Now)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "forge-triage:", err)
		os.Exit(1)
	}
}

type env struct {
	api     GraphQL
	now     func() time.Time
	repo    string
	writer  ForgeWriter
	updater UpdateWriter
	pulls   PullWriter
	fresh   func(repo, gitDir string) (*Snapshot, string, error)
}

func run(args []string, stdout io.Writer, now func() time.Time) error {
	return runEnv(args, stdout, env{api: ghGraphQL{}, now: now})
}

const usage = "usage: forge-triage snapshot|release-map|delta|report|lint|pr-sync|release-update|aftermath [flags]; -h after a command lists its flags"

func runEnv(args []string, stdout io.Writer, e env) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	gitDir := fs.String("git", ".", "the repository checkout whose tags and history to read")
	notes := fs.String("notes", "", "release-notes directory (default <git>/"+notesDir+")")
	snapshot := fs.String("snapshot", "", "snapshot file to read")
	switch cmd {
	case "snapshot":
		repo := fs.String("repo", defaultRepo, "forge repository, owner/name")
		out := fs.String("o", "", "write the snapshot here instead of stdout")
		if err := fs.Parse(args); err != nil {
			return err
		}
		s, err := TakeSnapshot(e.api, Git{Dir: *gitDir}, *repo, e.now())
		if err != nil {
			return err
		}
		return writeJSON(stdout, *out, s)
	case "release-map":
		asJSON := fs.Bool("json", false, "write JSON instead of a Markdown table")
		if err := fs.Parse(args); err != nil {
			return err
		}
		_, m, err := load(*snapshot, *gitDir, *notes)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(stdout, "", m)
		}
		WriteReleaseMapText(stdout, m)
		return nil
	case "delta":
		since := fs.String("since", "", "the last triage: an RFC 3339 time or an earlier snapshot file")
		asJSON := fs.Bool("json", false, "write JSON instead of Markdown")
		if err := fs.Parse(args); err != nil {
			return err
		}
		s, err := readSnapshot(*snapshot)
		if err != nil {
			return err
		}
		cutoff, before, err := parseSince(*since)
		if err != nil {
			return err
		}
		d := ComputeDelta(s, cutoff, before)
		if *asJSON {
			return writeJSON(stdout, "", d)
		}
		WriteDelta(stdout, d)
		return nil
	case "lint":
		config := fs.String("config", filepath.Join("tools", "forge-triage", "lint.json"), "exclusions file")
		release := fs.String("release", "", "gate one release tag (vX.Y.Z or vX.Y.Z-rc.N)")
		offline := fs.Bool("offline", false, "check only the release-note files in the checkout, without the forge (-snapshot optional)")
		staged := fs.Bool("staged", false, "with -offline: check only the release-note files staged for commit (their working-tree content), in the default notes directory")
		asJSON := fs.Bool("json", false, "write JSON instead of Markdown")
		mainRef := fs.String("main", defaultMain, "the ref whose history counts as merged on main")
		repo := fs.String("repo", defaultRepo, "with -offline and no -snapshot: the repository whose issue links count")
		if err := fs.Parse(args); err != nil {
			return err
		}
		path, required := *config, false
		fs.Visit(func(f *flag.Flag) { required = required || f.Name == "config" })
		if !filepath.IsAbs(path) {
			path = filepath.Join(*gitDir, path)
		}
		cfg, err := ReadLintConfig(path, required)
		if err != nil {
			return err
		}
		r, err := lint(*snapshot, *gitDir, *notes, *release, *repo, *mainRef, *offline, *staged, cfg)
		if err != nil || r == nil {
			return err
		}
		if *asJSON {
			if err := writeJSON(stdout, "", r); err != nil {
				return err
			}
		} else {
			WriteLint(stdout, r)
		}
		if n := r.Errors(); n > 0 {
			return fmt.Errorf("%d error(s)", n)
		}
		return nil
	case "aftermath":
		repo := fs.String("repo", defaultRepo, "forge repository, owner/name, when no -snapshot is given")
		apply := fs.Bool("apply", false, "write to the forge: post a delivery comment on each released issue, remove its release labels, close it if still open, and close the milestone (needs release authorization)")
		asJSON := fs.Bool("json", false, "write JSON instead of Markdown")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: forge-triage aftermath [-snapshot FILE] [-apply] X.Y.Z")
		}
		e.repo = *repo
		return aftermath(stdout, e, *snapshot, *gitDir, *notes, fs.Arg(0), *apply, *asJSON)
	case "release-update":
		repo := fs.String("repo", defaultRepo, "forge repository, owner/name, when no -snapshot is given")
		apply := fs.Bool("apply", false, "write the plan to the forge (needs release authorization): labels, milestones, delivery comments, the milestone description and the planning views")
		expect := fs.String("expect", "", "refuse unless the plan's digest equals this one (the reviewed dry run's)")
		evidence := fs.String("evidence", "", "reviewed JSON file of manual issue links and equivalent commits")
		views := fs.Int("views", 722, "the planning-views issue whose body is regenerated (default only for "+defaultRepo+"); 0 skips it")
		asJSON := fs.Bool("json", false, "write JSON instead of Markdown")
		var leases leaseFlag
		fs.Var(&leases, "lease", "a work-claim lease ID the caller holds; repeat for several")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: forge-triage release-update [-snapshot FILE] [-apply [-expect DIGEST]] vX.Y.Z[-rc.N]")
		}
		e.repo = *repo
		viewsSet := false
		fs.Visit(func(f *flag.Flag) { viewsSet = viewsSet || f.Name == "views" })
		return releaseUpdate(stdout, e, updateArgs{
			snapshot: *snapshot, gitDir: *gitDir, notes: *notes, tag: fs.Arg(0), apply: *apply, expect: *expect,
			evidence: *evidence, views: *views, viewsSet: viewsSet, leases: leases, asJSON: *asJSON,
		})
	case "pr-sync":
		repo := fs.String("repo", defaultRepo, "forge repository, owner/name, when no -snapshot is given")
		scope := fs.String("scope", "all", "which pull requests: all (open and merged), open, merged, a release tag (the ones its version first contains), or numbers N[,N...]")
		mainRef := fs.String("main", defaultMain, "the ref whose history counts as merged on main")
		apply := fs.Bool("apply", false, "write the plan to the forge (needs the repository owner's authorization): milestones and labels of pull requests; requires -expect")
		expect := fs.String("expect", "", "refuse unless the plan's digest equals this one (the reviewed dry run's)")
		asJSON := fs.Bool("json", false, "write JSON instead of Markdown")
		var leases leaseFlag
		fs.Var(&leases, "lease", "a work-claim lease ID the caller holds; repeat for several")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("usage: forge-triage pr-sync [-snapshot FILE] [-scope SCOPE] [-apply -expect DIGEST]")
		}
		e.repo = *repo
		return pullSync(stdout, e, pullArgs{
			snapshot: *snapshot, gitDir: *gitDir, scope: *scope, main: *mainRef,
			expect: *expect, apply: *apply, asJSON: *asJSON, leases: leases,
		})
	case "report":
		milestone := fs.String("milestone", "", "only this milestone")
		if err := fs.Parse(args); err != nil {
			return err
		}
		s, m, err := load(*snapshot, *gitDir, *notes)
		if err != nil {
			return err
		}
		if *milestone != "" {
			s = s.OnlyMilestone(*milestone)
		}
		WriteReport(stdout, s, m)
		return nil
	}
	return errors.New(usage)
}

func lint(snapshot, gitDir, notes, release, repo, mainRef string, offline, staged bool, cfg *LintConfig) (*LintResult, error) {
	if notes == "" {
		notes = filepath.Join(gitDir, notesDir)
	}
	if offline {
		var only []string
		if staged {
			files, err := stagedNotes(gitDir)
			if err != nil {
				return nil, err
			}
			if len(files) == 0 {
				return nil, nil
			}
			only = files
		}
		var s *Snapshot
		if snapshot != "" {
			var err error
			if s, err = ReadSnapshot(snapshot); err != nil {
				return nil, err
			}
		}
		if s != nil {
			repo = s.Repo
		}
		return LintOffline(os.DirFS(notes), repo, only, s, cfg)
	}
	s, m, err := load(snapshot, gitDir, notes)
	if err != nil {
		return nil, err
	}
	if release == "" {
		pulls, err := PlanPullSync(s, m, Git{Dir: gitDir}, PullOptions{Scope: "all", Main: mainRef})
		if err != nil {
			return nil, err
		}
		return Lint(s, m, pulls, cfg), nil
	}
	refs, err := ReadNotes(os.DirFS(notes), s.Repo)
	if err != nil {
		return nil, err
	}
	return LintRelease(s, m, refs, release, cfg)
}

func stagedNotes(gitDir string) ([]string, error) {
	out, err := Git{Dir: gitDir}.run("diff", "--cached", "--name-only", "--diff-filter=ACMR", "--", notesDir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Fields(out) {
		files = append(files, strings.TrimPrefix(f, notesDir+"/"))
	}
	return files, nil
}

func aftermath(stdout io.Writer, e env, snapshot, gitDir, notes, version string, apply, asJSON bool) error {
	if apply && snapshot != "" {
		return errors.New("-apply plans from a fresh snapshot; leave out -snapshot")
	}
	if snapshot == "" {
		dir, err := os.MkdirTemp("", "forge-triage-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		repo := defaultRepo
		if e.repo != "" {
			repo = e.repo
		}
		s, err := TakeSnapshot(e.api, Git{Dir: gitDir}, repo, e.now())
		if err != nil {
			return err
		}
		snapshot = filepath.Join(dir, "snapshot.json")
		if err := writeJSON(nil, snapshot, s); err != nil {
			return err
		}
	}
	s, m, err := load(snapshot, gitDir, notes)
	if err != nil {
		return err
	}
	a, err := PlanAftermath(s, m, version, os.DirFS(gitDir))
	if err != nil {
		return err
	}
	if apply {
		w := e.writer
		if w == nil {
			w = ghWriter{repo: s.Repo}
		}
		n, err := ApplyAftermath(a, w)
		fmt.Fprintf(os.Stderr, "aftermath: %d write(s)\n", n)
		if err != nil {
			return err
		}
	}
	if asJSON {
		return writeJSON(stdout, "", a)
	}
	WriteAftermath(stdout, a, apply)
	return nil
}

type leaseFlag map[string]bool

func (l *leaseFlag) String() string { return "" }

func (l *leaseFlag) Set(v string) error {
	if _, err := strconv.ParseUint(v, 10, 64); err != nil || strings.HasPrefix(v, "0") {
		return fmt.Errorf("lease %q: use the numeric lease ID", v)
	}
	if *l == nil {
		*l = leaseFlag{}
	}
	(*l)[v] = true
	return nil
}

type updateArgs struct {
	snapshot, gitDir, notes, tag, expect, evidence string
	apply, asJSON, viewsSet                        bool
	views                                          int
	leases                                         leaseFlag
}

func freshSnapshot(api GraphQL, now time.Time) func(repo, gitDir string) (*Snapshot, string, error) {
	return func(repo, gitDir string) (*Snapshot, string, error) {
		s, err := TakeSnapshot(api, Git{Dir: gitDir}, repo, now)
		if err != nil {
			return nil, "", err
		}
		remote, err := RemoteTags(api, repo)
		if err != nil {
			return nil, "", err
		}
		dropped, err := VerifyTags(s, remote)
		if err != nil {
			return nil, "", err
		}
		note := "checked against the forge"
		if len(dropped) > 0 {
			note += "; ignored local-only " + strings.Join(dropped, ", ")
		}
		return s, note, nil
	}
}

func releaseUpdate(stdout io.Writer, e env, a updateArgs) error {
	if a.apply && a.snapshot != "" {
		return errors.New("-apply plans from a fresh snapshot; leave out -snapshot")
	}
	if a.views < 0 {
		return errors.New("-views takes an issue number, or 0")
	}
	var s *Snapshot
	tags := "from the snapshot's checkout, not checked against the forge"
	if a.snapshot == "" {
		fresh := e.fresh
		if fresh == nil {
			fresh = freshSnapshot(e.api, e.now())
		}
		repo := defaultRepo
		if e.repo != "" {
			repo = e.repo
		}
		var err error
		if s, tags, err = fresh(repo, a.gitDir); err != nil {
			return err
		}
	} else {
		var err error
		if s, err = ReadSnapshot(a.snapshot); err != nil {
			return err
		}
	}
	if !a.viewsSet && s.Repo != defaultRepo {
		a.views = 0
	}
	if _, ok := ParseReleaseTag(a.tag); !ok {
		return fmt.Errorf("release-update needs a release tag vX.Y.Z or vX.Y.Z-rc.N, not %q", a.tag)
	}
	published := false
	for _, t := range s.Tags {
		published = published || t.Name == a.tag
	}
	if !published {
		return fmt.Errorf("%s is not a published release tag (fetch tags first; a tag the forge lacks does not count)", a.tag)
	}
	notes := a.notes
	if notes == "" {
		notes = filepath.Join(a.gitDir, notesDir)
	}
	refs, err := ReadNotes(os.DirFS(notes), s.Repo)
	if err != nil {
		return fmt.Errorf("release notes %s: %w", notes, err)
	}
	var ev *Evidence
	git := Git{Dir: a.gitDir}
	if a.evidence != "" {
		if ev, err = ReadEvidence(a.evidence); err != nil {
			return err
		}
		if err := ev.Check(s, git); err != nil {
			return err
		}
	}
	m, err := BuildReleaseMapWith(s, refs, git, ev)
	if err != nil {
		return err
	}
	u, err := PlanReleaseUpdate(s, m, git, a.tag, UpdateOptions{Views: a.views, Docs: os.DirFS(a.gitDir), Now: e.now(), Leases: a.leases, Tags: tags})
	if err != nil {
		return err
	}
	u.Mode = dryRun
	if a.expect != "" && a.expect != u.Digest {
		return fmt.Errorf("the plan's digest is %s, not the expected %s: the forge or the checkout changed since the reviewed dry run; review a new dry run", u.Digest, a.expect)
	}
	var applyErr error
	if a.apply {
		w := e.updater
		if w == nil {
			w = ghWriter{repo: s.Repo}
		}
		var n int
		n, applyErr = ApplyReleaseUpdate(u, w, e.now(), a.leases)
		u.Mode = fmt.Sprintf("applied: %d write(s)", n)
		if applyErr != nil {
			u.Mode += "; incomplete, rerun to finish"
		}
		fmt.Fprintf(os.Stderr, "release-update: %d write(s)\n", n)
	}
	if a.asJSON {
		if err := writeJSON(stdout, "", u); err != nil {
			return err
		}
	} else {
		WriteReleaseUpdate(stdout, u)
	}
	return applyErr
}

func readSnapshot(path string) (*Snapshot, error) {
	if path == "" {
		return nil, errors.New("-snapshot is required; write one with `forge-triage snapshot -o FILE`")
	}
	return ReadSnapshot(path)
}

func load(snapshot, gitDir, notes string) (*Snapshot, *ReleaseMap, error) {
	s, err := readSnapshot(snapshot)
	if err != nil {
		return nil, nil, err
	}
	if notes == "" {
		notes = filepath.Join(gitDir, notesDir)
	}
	refs, err := ReadNotes(os.DirFS(notes), s.Repo)
	if err != nil {
		return nil, nil, fmt.Errorf("release notes %s: %w", notes, err)
	}
	m, err := BuildReleaseMap(s, refs, Git{Dir: gitDir})
	if err != nil {
		return nil, nil, err
	}
	return s, m, nil
}

func parseSince(since string) (time.Time, *Snapshot, error) {
	if since == "" {
		return time.Time{}, nil, errors.New("-since is required: the last triage's cutoff time or snapshot file")
	}
	if t, err := time.Parse(time.RFC3339, since); err == nil {
		return t, nil, nil
	}
	before, err := ReadSnapshot(since)
	if err != nil {
		return time.Time{}, nil, fmt.Errorf("-since %q is neither an RFC 3339 time nor a snapshot: %w", since, err)
	}
	return before.ObservedAt, before, nil
}

func writeJSON(stdout io.Writer, path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if path == "" {
		_, err = stdout.Write(data)
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func (s *Snapshot) OnlyMilestone(title string) *Snapshot {
	c := *s
	c.Issues = nil
	for _, i := range s.Issues {
		if i.Milestone == title {
			c.Issues = append(c.Issues, i)
		}
	}
	c.Milestones = nil
	for _, ms := range s.Milestones {
		if ms.Title == title {
			c.Milestones = append(c.Milestones, ms)
		}
	}
	return &c
}
