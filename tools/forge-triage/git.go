package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

type Git struct{ Dir string }

func (g Git) run(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", g.Dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func (g Git) Tags() ([]Tag, error) {
	out, err := g.run("tag", "--list", "--format=%(refname:short)%09%(objectname)%09%(*objectname)%09%(creatordate:iso-strict)")
	if err != nil {
		return nil, err
	}
	var tags []Tag
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			return nil, fmt.Errorf("git tag: unexpected line %q", line)
		}
		commit := f[1]
		if f[2] != "" {
			commit = f[2]
		}
		date, err := time.Parse(time.RFC3339, f[3])
		if err != nil {
			return nil, fmt.Errorf("git tag %s: %w", f[0], err)
		}
		tags = append(tags, Tag{Name: f[0], Commit: commit, Date: date.UTC()})
	}
	return tags, nil
}

func (g Git) FirstReleases(releases []Release) (map[string]Release, error) {
	first := map[string]Release{}
	var earlier []string
	for _, r := range releases {
		args := append([]string{"rev-list", r.Name}, prefixed("^", earlier)...)
		out, err := g.run(args...)
		if err != nil {
			return nil, err
		}
		for _, sha := range strings.Fields(out) {
			if _, ok := first[sha]; !ok {
				first[sha] = r
			}
		}
		earlier = append(earlier, r.Name)
	}
	return first, nil
}

func (g Git) HasCommit(sha string) bool {
	_, err := g.run("cat-file", "-e", sha+"^{commit}")
	return err == nil
}

func prefixed(p string, xs []string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = p + x
	}
	return out
}

func (g Git) Reachable(rev string) (map[string]bool, error) {
	out, err := g.run("rev-list", rev)
	if err != nil {
		return nil, err
	}
	reach := map[string]bool{}
	for _, sha := range strings.Fields(out) {
		reach[sha] = true
	}
	return reach, nil
}
