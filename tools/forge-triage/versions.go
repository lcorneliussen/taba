package main

import (
	"regexp"
	"sort"
	"strconv"

	"github.com/Masterminds/semver/v3"
)

// Release tags are vX.Y.Z (stable) and vX.Y.Z-rc.N (release candidate). Edge
// tags have no "v" and a -edge prerelease, and are not releases; neither is
// any other tag.
var (
	releaseTag  = regexp.MustCompile(`^v(\d+\.\d+\.\d+)(?:-rc\.(\d+))?$`)
	noteVersion = regexp.MustCompile(`^(\d+\.\d+\.\d+)(?:-rc\.(\d+))?$`)
)

// Release is one published release: a stable version or one of its rcs.
type Release struct {
	Name    string // the tag, or the note file's version
	Version string // X.Y.Z, the milestone it belongs to
	RC      int    // 0 for stable
}

// Stable reports whether the release is a stable release.
func (r Release) Stable() bool { return r.RC == 0 }

// ParseReleaseTag reads a release tag; ok is false for edge and other tags.
func ParseReleaseTag(tag string) (Release, bool) {
	return parseRelease(releaseTag, tag)
}

// ParseNoteVersion reads a release-note file's version (no "v").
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

// Less orders releases: by version, rcs before their stable release.
func (r Release) Less(o Release) bool {
	if r.Version != o.Version {
		return VersionLess(r.Version, o.Version)
	}
	if r.Stable() != o.Stable() {
		return !r.Stable()
	}
	return r.RC < o.RC
}

// VersionLess orders X.Y.Z versions; a version that does not parse sorts last.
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

// SortReleases sorts releases in release order.
func SortReleases(rs []Release) {
	sort.Slice(rs, func(i, j int) bool { return rs[i].Less(rs[j]) })
}

// ReleaseTags returns the snapshot's release tags in release order.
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
