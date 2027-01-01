package main

import (
	"regexp"
	"sort"
	"strconv"

	"github.com/Masterminds/semver/v3"
)

var (
	releaseTag  = regexp.MustCompile(`^v(\d+\.\d+\.\d+)(?:-rc\.(\d+))?$`)
	noteVersion = regexp.MustCompile(`^(\d+\.\d+\.\d+)(?:-rc\.(\d+))?$`)
)

type Release struct {
	Name    string
	Version string
	RC      int
}

func (r Release) Stable() bool { return r.RC == 0 }

func ParseReleaseTag(tag string) (Release, bool) {
	return parseRelease(releaseTag, tag)
}

func ParseNoteVersion(name string) (Release, bool) {
	return parseRelease(noteVersion, name)
}

func parseRelease(re *regexp.Regexp, name string) (Release, bool) {
	m := re.FindStringSubmatch(name)
	if m == nil {
		return Release{}, false
	}
	r := Release{Name: name, Version: m[1]}
	if m[2] != "" {
		n, err := strconv.Atoi(m[2])
		if err != nil || n == 0 {
			return Release{}, false
		}
		r.RC = n
	}
	return r, true
}

func (r Release) Less(o Release) bool {
	if r.Version != o.Version {
		return VersionLess(r.Version, o.Version)
	}
	if r.Stable() != o.Stable() {
		return !r.Stable()
	}
	return r.RC < o.RC
}

func VersionLess(a, b string) bool {
	va, errA := semver.StrictNewVersion(a)
	vb, errB := semver.StrictNewVersion(b)
	switch {
	case errA != nil && errB != nil:
		return a < b
	case errA != nil:
		return false
	case errB != nil:
		return true
	}
	return va.LessThan(vb)
}

func SortReleases(rs []Release) {
	sort.Slice(rs, func(i, j int) bool { return rs[i].Less(rs[j]) })
}

func ReleaseTags(tags []Tag) []Release {
	var rs []Release
	for _, t := range tags {
		if r, ok := ParseReleaseTag(t.Name); ok {
			rs = append(rs, r)
		}
	}
	SortReleases(rs)
	return rs
}
