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

const Unreleased = "unreleased"

type NoteRef struct {
	Issue   int    `json:"issue"`
	File    string `json:"file"`
	Release string `json:"release"`
	Version string `json:"version"`
}

var fragmentName = regexp.MustCompile(`^(\d+)-.+\.md$`)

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
		if e.IsDir() || !fragmentName.MatchString(e.Name()) {
			continue
		}
		data, err := fs.ReadFile(root, "unreleased/"+e.Name())
		if err != nil {
			return nil, err
		}
		for _, n := range fragmentIssues(e.Name(), string(data), link) {
			refs = append(refs, NoteRef{Issue: n, File: "unreleased/" + e.Name(), Release: Unreleased, Version: Unreleased})
		}
	}
	sort.SliceStable(refs, func(i, j int) bool {
		if refs[i].Issue != refs[j].Issue {
			return refs[i].Issue < refs[j].Issue
		}
		return refs[i].File < refs[j].File
	})
	return refs, nil
}

func fragmentIssues(name, doc string, link *regexp.Regexp) []int {
	linked := map[string]bool{}
	for _, m := range link.FindAllStringSubmatch(doc, -1) {
		linked[m[1]] = true
	}
	var issues []int
	for i, part := range strings.Split(strings.TrimSuffix(name, ".md"), "-") {
		n, err := strconv.Atoi(part)
		if err != nil || (i > 0 && !linked[part]) {
			break
		}
		issues = append(issues, n)
	}
	return issues
}

var listItem = regexp.MustCompile(`^\s*(?:[-*+]|\d+\.)\s`)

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
