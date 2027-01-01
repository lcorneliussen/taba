package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

const issueWriteWindow = 9 * time.Minute

var planDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

type issueInputs struct {
	version, repo, plan, claim, digest, lease, ownerID, jsonOut string
	live, planned                                               bool
}

type triagePlan struct {
	Tag     string `json:"tag"`
	Kind    string `json:"kind"`
	Repo    string `json:"repo"`
	Digest  string `json:"digest"`
	Actions []struct {
		Issue int    `json:"issue"`
		Op    string `json:"op"`
	} `json:"actions"`
	Blocked []json.RawMessage `json:"blocked"`
	Views   int               `json:"views_issue"`
}

func (p triagePlan) writesViews() bool {
	for _, a := range p.Actions {
		if a.Op == "set-body" {
			return true
		}
	}
	return false
}

type IssuePlan struct {
	Version string `json:"version"`
	Tag     string `json:"tag"`
	Digest  string `json:"digest"`
	Changes int    `json:"changes"`
	Left    int    `json:"left_alone"`
	Views   int    `json:"views_issue,omitempty"`
	Claim   *Claim `json:"claim,omitempty"`
	Action  string `json:"action"`
	Planned bool   `json:"planned_tag"`

	Steps []string `json:"steps"`
}

func runIssues(args []string, stdout io.Writer, now time.Time) error {
	var in issueInputs
	fs := flag.NewFlagSet("issues", flag.ContinueOnError)
	fs.StringVar(&in.version, "version", "", "release version without the v prefix")
	fs.StringVar(&in.repo, "repo", "", "owner/name of the trusted repository")
	fs.StringVar(&in.plan, "plan", "", "JSON dry run of forge-triage release-update for the version's tag")
	fs.StringVar(&in.claim, "claim", "", "work claim status JSON of the planning-views issue")
	fs.StringVar(&in.digest, "digest", "", "digest of the dry run that was reviewed")
	fs.StringVar(&in.lease, "lease", "", "lease ID of the repository owner's edit reservation on the planning-views issue")
	fs.StringVar(&in.ownerID, "owner-id", "", "account ID of the repository owner")
	fs.StringVar(&in.jsonOut, "json", "", "write the decision as JSON here")
	fs.BoolVar(&in.live, "live", false, "plan for a run that writes; requires -digest")
	fs.BoolVar(&in.planned, "planned", false, "the plan assumes a release that is not published yet")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments %q", fs.Args())
	}
	p, err := PlanIssues(in, now)
	if err != nil {
		return err
	}
	if in.jsonOut != "" {
		data, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(in.jsonOut, append(data, '\n'), 0o644); err != nil {
			return err
		}
	}
	_, err = io.WriteString(stdout, p.Markdown())
	return err
}

func PlanIssues(in issueInputs, now time.Time) (IssuePlan, error) {
	r, err := ParseRelease("", in.version)
	if err != nil {
		return IssuePlan{}, err
	}
	data, err := readFile("plan", in.plan)
	if err != nil {
		return IssuePlan{}, err
	}
	var t triagePlan
	if err := json.Unmarshal(data, &t); err != nil {
		return IssuePlan{}, fmt.Errorf("read the issue plan: %w", err)
	}
	switch {
	case t.Tag != r.Tag || t.Kind != r.Kind:
		return IssuePlan{}, fmt.Errorf("the issue plan is for %q (%s), not %s (%s)", t.Tag, t.Kind, r.Tag, r.Kind)
	case in.repo == "" || t.Repo != in.repo:
		return IssuePlan{}, fmt.Errorf("the issue plan is for the repository %q, not %q", t.Repo, in.repo)
	case !planDigest.MatchString(t.Digest):
		return IssuePlan{}, fmt.Errorf("the issue plan has no digest: %q", t.Digest)
	case in.digest != "" && !planDigest.MatchString(in.digest):
		return IssuePlan{}, errors.New("-digest is not the digest of a plan; copy all 64 characters from the dry run you reviewed")
	case in.live && in.planned:
		return IssuePlan{}, fmt.Errorf("%s is not published; issues change only after the release", r.Tag)
	case in.live && in.digest == "":
		return IssuePlan{}, errors.New("a live update needs the digest of the dry run you reviewed")
	case in.digest != "" && in.digest != t.Digest:
		return IssuePlan{}, fmt.Errorf("the plan is now %s, not the reviewed %s: issues, milestones, tags or history changed since that dry run. Nothing was written; review a new dry run and use its digest", t.Digest, in.digest)
	}
	p := IssuePlan{Version: r.Version, Tag: r.Tag, Digest: t.Digest, Changes: len(t.Actions), Left: len(t.Blocked), Views: t.Views, Planned: in.planned}
	if in.lease != "" || in.live && t.writesViews() {
		if t.Views == 0 {
			return p, errors.New("a lease was given, but the plan has no planning-views issue it could be for")
		}
		claim, err := readFile("claim", in.claim)
		if err != nil {
			return p, err
		}
		if p.Claim, err = CheckClaim(claim, issueItem, t.Views, in.lease, in.ownerID, in.live); err != nil {
			return p, err
		}
		if in.live {
			if err := lasts(*p.Claim, now.Add(issueWriteWindow)); err != nil {
				return p, err
			}
		}
	}
	switch {
	case p.Changes == 0:
		p.Action = "none"
	case in.live:
		p.Action = "apply"
	default:
		p.Action = "review"
	}
	p.Steps = issueSteps(p, t.writesViews())
	return p, nil
}

func lasts(c Claim, until time.Time) error {
	expires, err := time.Parse(time.RFC3339, c.Expires)
	if err != nil {
		return fmt.Errorf("read the expiry of lease %s: %w", c.Lease, err)
	}
	if expires.Before(until) {
		return fmt.Errorf("edit lease %s ends at %s, too soon to finish the writes; renew it with `%s %s renew --lease %s --apply` and start the release update again", c.Lease, c.Expires, claimCommand, c.Item, c.Lease)
	}
	return nil
}

func issueSteps(p IssuePlan, views bool) []string {
	if p.Action == "none" {
		return []string{"nothing to change; the entries the plan leaves alone are listed below"}
	}
	if p.Action == "apply" {
		return []string{"apply exactly this plan; the writing job plans once more and stops if the digest differs"}
	}
	if p.Planned {
		return []string{
			"correct a wrong change below on the forge (its labels, milestone or linked pull requests) before the release",
			p.Tag + " is not published, so nothing can be applied yet. Publish plans again after the release; review that plan",
		}
	}
	steps := []string{"review every change below. Correct a wrong one on the forge (its labels, milestone or linked pull requests) and plan again"}
	apply := "start the Release update workflow with version " + p.Version + ", the digest above and dry run off"
	if views {
		steps = append(steps, fmt.Sprintf("check that nobody else is writing to issue #%d, then reserve it: `%s %d edit --checked-owner --apply`", p.Views, claimCommand, p.Views))
		apply += ", and give the lease ID that command prints"
	}
	return append(steps, apply)
}

func (p IssuePlan) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Release %s: issue and milestone plan\n\n| | |\n| --- | --- |\n", p.Version)
	fmt.Fprintf(&b, "| Tag | `%s` |\n| Digest | `%s` |\n| Changes | %d |\n| Left alone | %d |\n", p.Tag, p.Digest, p.Changes, p.Left)
	if p.Claim != nil {
		fmt.Fprintf(&b, "| Reservation | edit lease %s on #%d until %s |\n", p.Claim.Lease, p.Views, p.Claim.Expires)
	}
	fmt.Fprintf(&b, "| Action | %s |\n\nSteps:\n\n", p.Action)
	for _, s := range p.Steps {
		fmt.Fprintf(&b, "1. %s\n", s)
	}
	b.WriteString("\n")
	return b.String()
}
