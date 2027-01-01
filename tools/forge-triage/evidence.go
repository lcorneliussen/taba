package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
)

type Evidence struct {
	Links       []EvidenceLink       `json:"links"`
	Equivalents []EvidenceEquivalent `json:"equivalents"`
}

type EvidenceLink struct {
	Issue  int    `json:"issue"`
	Pulls  []int  `json:"pulls"`
	Reason string `json:"reason"`
}

type EvidenceEquivalent struct {
	Pull   int    `json:"pull"`
	Commit string `json:"commit"`
	Reason string `json:"reason"`
}

type manualLink struct {
	Issue  int
	Reason string
}

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

func ReadEvidence(path string) (*Evidence, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var ev Evidence
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&ev); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var errs []error
	seen := map[int]bool{}
	for _, l := range ev.Links {
		if l.Issue <= 0 || len(l.Pulls) == 0 || l.Reason == "" {
			errs = append(errs, fmt.Errorf("link for issue %d: needs issue, pulls and reason", l.Issue))
		}
	}
	for _, q := range ev.Equivalents {
		switch {
		case q.Pull <= 0 || q.Reason == "":
			errs = append(errs, fmt.Errorf("equivalent for PR %d: needs pull, commit and reason", q.Pull))
		case !fullSHA.MatchString(q.Commit):
			errs = append(errs, fmt.Errorf("equivalent for PR %d: commit must be a full 40-character SHA", q.Pull))
		case seen[q.Pull]:
			errs = append(errs, fmt.Errorf("equivalent for PR %d: listed twice", q.Pull))
		}
		seen[q.Pull] = true
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &ev, nil
}

func (ev *Evidence) equivalent(pull int) *EvidenceEquivalent {
	if ev == nil {
		return nil
	}
	for i := range ev.Equivalents {
		if ev.Equivalents[i].Pull == pull {
			return &ev.Equivalents[i]
		}
	}
	return nil
}

func (ev *Evidence) links(pull int) []manualLink {
	if ev == nil {
		return nil
	}
	var out []manualLink
	for _, l := range ev.Links {
		for _, p := range l.Pulls {
			if p == pull {
				out = append(out, manualLink{Issue: l.Issue, Reason: l.Reason})
			}
		}
	}
	return out
}

func (ev *Evidence) Check(s *Snapshot, git Containment) error {
	if ev == nil {
		return nil
	}
	merged := map[int]*Pull{}
	for i := range s.Pulls {
		if s.Pulls[i].State == "merged" {
			merged[s.Pulls[i].Number] = &s.Pulls[i]
		}
	}
	var errs []error
	for _, l := range ev.Links {
		if s.Issue(l.Issue) == nil {
			errs = append(errs, fmt.Errorf("evidence links issue #%d, which the snapshot lacks", l.Issue))
		}
		for _, p := range l.Pulls {
			if merged[p] == nil {
				errs = append(errs, fmt.Errorf("evidence links #%d to PR #%d, which is not a merged PR in the snapshot", l.Issue, p))
			}
		}
	}
	for _, q := range ev.Equivalents {
		p := merged[q.Pull]
		switch {
		case p == nil:
			errs = append(errs, fmt.Errorf("evidence names an equivalent for PR #%d, which is not a merged PR in the snapshot", q.Pull))
		case p.MergeCommit != "" && git.HasCommit(p.MergeCommit):
			errs = append(errs, fmt.Errorf("evidence names an equivalent for PR #%d, but its merge commit %s is in the checkout; remove the entry", q.Pull, p.MergeCommit))
		case !git.HasCommit(q.Commit):
			errs = append(errs, fmt.Errorf("evidence names %s as equivalent for PR #%d, but the checkout lacks it", q.Commit, q.Pull))
		}
	}
	return errors.Join(errs...)
}
