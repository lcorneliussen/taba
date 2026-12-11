// Command forge-triage gives triage the same view of the forge every time
// (#709, #710). Run it from the repository root:
//
//	go run ./tools/forge-triage snapshot    [-repo owner/name] [-o snapshot.json]
//	go run ./tools/forge-triage release-map -snapshot snapshot.json [-json]
//	go run ./tools/forge-triage delta       -snapshot snapshot.json -since <RFC3339|earlier-snapshot.json> [-json]
//	go run ./tools/forge-triage report      -snapshot snapshot.json [-milestone X.Y.Z]
//
// Only snapshot reads the forge, through gh. The other commands read a
// snapshot file, the release notes and the checkout's tags; none of them
// writes to the forge.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const defaultRepo = "lcorneliussen/taba"

const notesDir = "internal/taba/release-notes"

func main() {
	if err := run(os.Args[1:], os.Stdout, time.Now); err != nil {
		fmt.Fprintln(os.Stderr, "forge-triage:", err)
		os.Exit(1)
	}
}

// env is what the commands read besides their flags; tests replace it.
type env struct {
	api GraphQL
	now func() time.Time
}

func run(args []string, stdout io.Writer, now func() time.Time) error {
	return runEnv(args, stdout, env{api: ghGraphQL{}, now: now})
}

const usage = "usage: forge-triage snapshot|release-map|delta|report [flags]; -h after a command lists its flags"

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

func readSnapshot(path string) (*Snapshot, error) {
	if path == "" {
		return nil, errors.New("-snapshot is required; write one with `forge-triage snapshot -o FILE`")
	}
	return ReadSnapshot(path)
}

// load reads the snapshot and builds its release map.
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

// parseSince reads a cutoff: a time, or a snapshot whose observation time
// is the cutoff and whose contents are the baseline.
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

// OnlyMilestone returns a copy of the snapshot with only the issues of one
// milestone, for a focused report.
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
