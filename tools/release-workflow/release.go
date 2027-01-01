package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/Masterminds/semver/v3"
)

const (
	kindRC     = "rc"
	kindStable = "stable"
	notesDir   = "internal/taba/release-notes"
)

var (
	fullSHA     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	rcPart      = regexp.MustCompile(`^rc\.([1-9][0-9]*)$`)
	releaseName = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.[1-9][0-9]*)?$`)
)

type Release struct {
	Kind    string
	Version string
	Tag     string
	Branch  string
	Notes   string
	semver  *semver.Version
	rc      int
}

func ParseRelease(kind, version string) (Release, error) {
	v, err := semver.StrictNewVersion(version)
	if err != nil || v.Metadata() != "" || v.Original() != v.String() {
		return Release{}, fmt.Errorf("version %q is not MAJOR.MINOR.PATCH or MAJOR.MINOR.PATCH-rc.N", version)
	}
	r := Release{Version: v.String(), Tag: "v" + v.String(), Branch: "release/" + v.String(),
		Notes: notesDir + "/" + v.String() + ".md", semver: v}
	switch pre := v.Prerelease(); {
	case pre == "":
		r.Kind = kindStable
	case rcPart.MatchString(pre):
		r.Kind = kindRC
		r.rc, _ = strconv.Atoi(rcPart.FindStringSubmatch(pre)[1])
	default:
		return Release{}, fmt.Errorf("version %q: the only prerelease form is rc.N", version)
	}
	if kind != "" && kind != r.Kind {
		return Release{}, fmt.Errorf("version %s is a %s release, not %s", r.Version, r.Kind, kind)
	}
	return r, nil
}

func (r Release) Core() string {
	return fmt.Sprintf("%d.%d.%d", r.semver.Major(), r.semver.Minor(), r.semver.Patch())
}

type Tag struct {
	Name   string
	Commit string
}

func ReadTags(path string) ([]Tag, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var tags []Tag
	scanner := bufio.NewScanner(f)
	for line := 1; scanner.Scan(); line++ {
		text := strings.TrimSpace(scanner.Text())
		if text == "" {
			continue
		}
		fields := strings.Fields(text)
		if len(fields) != 2 || !fullSHA.MatchString(fields[1]) {
			return nil, fmt.Errorf("%s:%d: expected '<tag> <commit sha>'", path, line)
		}
		tags = append(tags, Tag{Name: fields[0], Commit: fields[1]})
	}
	return tags, scanner.Err()
}

func FindTag(tags []Tag, name string) (Tag, bool) {
	for _, t := range tags {
		if t.Name == name {
			return t, true
		}
	}
	return Tag{}, false
}

func CheckSequence(r Release, tags []Tag) error {
	next := 1
	for _, t := range tags {
		if t.Name == r.Tag || !releaseName.MatchString(t.Name) {
			continue
		}
		other, err := ParseRelease("", strings.TrimPrefix(t.Name, "v"))
		if err != nil {
			continue
		}
		if !r.semver.GreaterThan(other.semver) {
			return fmt.Errorf("%s is not newer than the existing release %s", r.Tag, t.Name)
		}
		if r.Kind == kindRC && other.Kind == kindRC && other.Core() == r.Core() && other.rc >= next {
			next = other.rc + 1
		}
	}
	if r.Kind == kindRC && r.rc != next {
		return fmt.Errorf("the next release candidate of %s is rc.%d, not rc.%d", r.Core(), next, r.rc)
	}
	return nil
}

func TagAction(r Release, tags []Tag, sha string) (string, error) {
	t, ok := FindTag(tags, r.Tag)
	switch {
	case !ok:
		if err := CheckSequence(r, tags); err != nil {
			return "", err
		}
		return "create", nil
	case t.Commit == sha:
		return "exists", nil
	default:
		return "", fmt.Errorf("tag %s already points at %s, not %s; tags are never moved", r.Tag, t.Commit, sha)
	}
}

func ReadLines(path string) ([]string, error) {
	if path == "" {
		return nil, errors.New("missing file argument")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return lines, nil
}
