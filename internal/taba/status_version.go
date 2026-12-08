package taba

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Masterminds/semver/v3"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/gitref"
)

// RunningCLIVersion observes this process's build version without consulting
// collection pins, installed binaries or cached status producers.
func RunningCLIVersion() string {
	return StatusVersionLabel(CLIVersion)
}

// StatusVersionLabel keeps missing versions honest and build labels terminal-safe.
func StatusVersionLabel(version string) string {
	version = strings.TrimSpace(runtimeTextSafe(version))
	if version == "" {
		return "unknown"
	}
	return version
}

// StatusVersionNotesURL links stable build versions to their release notes.
// Development, prerelease and custom builds have no known published release.
func StatusVersionNotesURL(version string) string {
	v, err := semver.StrictNewVersion(strings.TrimPrefix(version, "v"))
	if err != nil || v.Prerelease() != "" || v.Metadata() != "" {
		return ""
	}
	return "https://github.com/" + cliReleaseRepo + "/releases/tag/v" + v.String()
}

const (
	StatusVersionDevSourceAhead   = "dev_source_ahead"
	StatusVersionDevBuildReplaced = "dev_build_replaced"
	StatusVersionDevBuildIgnored  = "dev_build_ignored"
	StatusVersionHarnessTipPin    = "harness_tip_pin"
	StatusVersionRunningBehindPin = "running_behind_pin"
)

type StatusVersion struct {
	Running        string                `json:"running"`
	DevBuild       string                `json:"dev_build,omitempty"`
	DevSourceAhead int                   `json:"dev_source_ahead,omitempty"`
	CollectionPin  string                `json:"collection_pin,omitempty"`
	HarnessTipRef  string                `json:"harness_tip_ref,omitempty"`
	HarnessTipPin  string                `json:"harness_tip_pin,omitempty"`
	Notices        []StatusVersionNotice `json:"notices,omitempty"`
}

type StatusVersionNotice struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

func (s StatusSnapshot) VersionNotices() []string {
	if s.Version == nil {
		return nil
	}
	texts := make([]string, 0, len(s.Version.Notices))
	for _, notice := range s.Version.Notices {
		texts = append(texts, notice.Text)
	}
	return texts
}

type statusVersionInputs struct {
	running        string
	devBuild       string
	devSourceAhead int
	collectionPin  string
	harnessTipRef  string
	harnessTipPin  string
	devFollowed    bool
}

var devBuildCommitPattern = regexp.MustCompile(`[+.]dev\.g([0-9a-f]{7,40})(?:\.|$)`)

func statusVersionObservation(in statusVersionInputs) *StatusVersion {
	v := &StatusVersion{Running: StatusVersionLabel(in.running), DevBuild: in.devBuild, DevSourceAhead: in.devSourceAhead,
		CollectionPin: in.collectionPin, HarnessTipRef: in.harnessTipRef, HarnessTipPin: in.harnessTipPin}
	notice := func(kind, text string) {
		v.Notices = append(v.Notices, StatusVersionNotice{Kind: kind, Text: runtimeTextSafe(text)})
	}
	running, runningErr := semver.NewVersion(in.running)
	if in.devBuild != "" && runningErr == nil {
		build := &DevBuild{Version: in.devBuild}
		switch {
		case !DevBuildTakesOver(in.running, build):
			notice(StatusVersionDevBuildIgnored, fmt.Sprintf("older dev build %s ignored; %s selected", in.devBuild, in.running))
		case in.devBuild != in.running:
			notice(StatusVersionDevBuildReplaced, fmt.Sprintf("newer build %s installed; restart status", in.devBuild))
		}
	}
	if in.devSourceAhead > 0 {
		notice(StatusVersionDevSourceAhead, fmt.Sprintf(branding.Text("dev build source %d commit(s) ahead; run {{command}} dev install"), in.devSourceAhead))
	}
	pin, pinErr := semver.NewVersion(in.collectionPin)
	if tip, err := semver.NewVersion(in.harnessTipPin); err == nil && pinErr == nil && tip.GreaterThan(pin) {
		notice(StatusVersionHarnessTipPin, fmt.Sprintf(branding.Text("%s pins %s, collection %s; run {{command}} catch-up --harness-only"), in.harnessTipRef, in.harnessTipPin, in.collectionPin))
	}
	if runningErr == nil && pinErr == nil && !in.devFollowed && running.LessThan(pin) && !statusDevBuildOvertakesPin(in.devBuild, pin) {
		notice(StatusVersionRunningBehindPin, fmt.Sprintf("collection selects %s; restart status", in.collectionPin))
	}
	return v
}

func statusDevBuildOvertakesPin(devBuild string, pin *semver.Version) bool {
	build, err := semver.NewVersion(devBuild)
	return err == nil && !build.LessThan(pin)
}

func (c *Context) statusVersion(ctx context.Context, repos []StatusRepo) *StatusVersion {
	in := statusVersionInputs{running: CLIVersion}
	build, followed := c.statusOneShotDevBuild()
	in.devFollowed = followed
	if build != nil {
		in.devBuild = build.Version
		if DevBuildTakesOver(CLIVersion, build) {
			in.devSourceAhead = statusDevSourceAhead(ctx, build)
		}
	}
	if c.Harness == "" {
		return statusVersionObservation(in)
	}
	pinFile, err := pinInput(c.Harness)
	if err != nil {
		return statusVersionObservation(in)
	}
	if pin, err := c.installedPin(); err == nil {
		in.collectionPin = pin
	}
	for _, row := range repos {
		if row.Worktree != c.Harness || row.baseRef.IsZero() {
			continue
		}
		in.harnessTipRef = row.baseRef.Short()
		in.harnessTipPin = statusHarnessTipPin(ctx, c.Harness, row.baseRef, filepath.Base(pinFile))
	}
	return statusVersionObservation(in)
}

func (c *Context) statusOneShotDevBuild() (*DevBuild, bool) {
	if DevBuildDisabled() || c.Collection == "" || c.Standalone {
		return nil, false
	}
	follow, err := DevFollowConfiguration(c.Collection)
	if err != nil || follow.Active {
		return nil, err == nil
	}
	if follow.Mode == "off" || strings.Contains(follow.Reason, "review-only") {
		return nil, false
	}
	build := ReadDevBuild(c.Collection)
	if build == nil || build.Generation != "" {
		return nil, false
	}
	return build, false
}

func statusDevSourceAhead(ctx context.Context, build *DevBuild) int {
	m := devBuildCommitPattern.FindStringSubmatch(build.Version)
	if m == nil || build.Source == "" {
		return 0
	}
	out, err := statusGitContext(ctx, build.Source, "rev-list", "--count", m[1]+"..HEAD")
	if err != nil {
		return 0
	}
	ahead, err := strconv.Atoi(out)
	if err != nil {
		return 0
	}
	return ahead
}

func statusHarnessTipPin(ctx context.Context, harness string, ref gitref.Ref, name string) string {
	names := []string{name, ".taba-version", ".wtc-cli-version"} // taba:allow-wtc: the tip may still use the legacy pin file
	for i, candidate := range names {
		if slices.Contains(names[:i], candidate) {
			continue
		}
		out, err := statusGitContext(ctx, harness, "show", ref.String()+":"+candidate)
		if err != nil {
			continue
		}
		version, err := releaseVersion(strings.TrimSpace(out))
		if err != nil {
			return ""
		}
		return version.String()
	}
	return ""
}
