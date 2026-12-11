package main

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Unreleased is the version of work that is merged but in no published tag.
const Unreleased = "unreleased"

// NoteRef is one release-note file or unreleased fragment naming an issue.
type NoteRef struct {
	Issue   int    `json:"issue"`
	File    string `json:"file"`    // relative to the release-notes directory
	Release string `json:"release"` // 0.2.12-rc.3, 0.2.12, or "unreleased"
	Version string `json:"version"` // 0.2.12, or "unreleased"
}

var fragmentName = regexp.MustCompile(`^(\d+)-.+\.md$`)

// ReadNotes reads the issues each release-note file and unreleased fragment
// names, for repo (owner/name).
//
// A numbered note names an issue when a list entry links it: entries are
// what a release delivers, while prose paragraphs (an introduction, upgrade
// notes) also mention issues that remain open. A fragment names the issue
// in its file name, <issue>-<slug>.md.
func ReadNotes(root fs.FS, repo string) ([]NoteRef, error) {
	link := regexp.MustCompile(`https://github\.com/` + regexp.QuoteMeta(repo) + `/issues/(\d+)`)
	entries, err := fs.ReadDir(root, ".")
	if err != nil {
		return nil, err
	}
	var refs []NoteRef
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		rel, ok := ParseNoteVersion(strings.TrimSuffix(e.Name(), ".md"))
		if !ok {
			return nil, fmt.Errorf("%s: not a release version", e.Name())
		}
		data, err := fs.ReadFile(root, e.Name())
		if err != nil {
			return nil, err
		}
		for _, n := range listEntryIssues(string(data), link) {
			refs = append(refs, NoteRef{Issue: n, File: e.Name(), Release: rel.Name, Version: rel.Version})
		}
	}
	fragments, err := fs.ReadDir(root, "unreleased")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range fragments {
		m := fragmentName.FindStringSubmatch(e.Name())
		if e.IsDir() || m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		refs = append(refs, NoteRef{Issue: n, File: "unreleased/" + e.Name(), Release: Unreleased, Version: Unreleased})
	}
	sort.SliceStable(refs, func(i, j int) bool {
		if refs[i].Issue != refs[j].Issue {
			return refs[i].Issue < refs[j].Issue
		}
		return refs[i].File < refs[j].File
	})
	return refs, nil
}

var listItem = regexp.MustCompile(`^\s*(?:[-*+]|\d+\.)\s`)

// listEntryIssues returns the issues linked from list entries, in order and
// without repeats. An entry runs from its marker to a blank line, a heading
// or an unindented line that is not itself an entry.
func listEntryIssues(doc string, link *regexp.Regexp) []int {
	seen := map[int]bool{}
	var out []int
	inEntry := false
	for _, line := range strings.Split(doc, "\n") {
		switch {
		case strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#"):
			inEntry = false
		case listItem.MatchString(line):
			inEntry = true
		case !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t"):
			inEntry = false
		}
		if !inEntry {
			continue
		}
		for _, m := range link.FindAllStringSubmatch(line, -1) {
			n, _ := strconv.Atoi(m[1])
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}
