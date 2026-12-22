package taba

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type PromoteSummary struct {
	Settings     string          `json:"settings"`
	SettingsWhy  string          `json:"settings_why,omitempty"`
	Secrets      string          `json:"secrets"`
	SecretsFiles int             `json:"secrets_files"`
	Members      []PromoteMember `json:"members"`
	Owners       []PromoteOwner  `json:"owners"`
}

type PromoteMember struct {
	Name          string           `json:"name"`
	Settings      []Setting        `json:"settings,omitempty"`
	Secrets       string           `json:"secrets,omitempty"`
	SecretsChange string           `json:"secrets_change,omitempty"`
	Gains         int              `json:"gains,omitempty"`
	GitHub        bool             `json:"github,omitempty"`
	Leftover      string           `json:"leftover,omitempty"`
	Relinked      int              `json:"relinked"`
	Uncommitted   []PromoteChanges `json:"uncommitted,omitempty"`
}

type PromoteChanges struct {
	Worktree string `json:"worktree"`
	Paths    int    `json:"paths"`
}

type PromoteOwner struct {
	Name   string   `json:"name"`
	Owner  string   `json:"owner"`
	Copied string   `json:"copied,omitempty"`
	Here   bool     `json:"here,omitempty"`
	Merged []string `json:"merged,omitempty"`
}

const (
	SecretsMove   = "moves"
	SecretsMerge  = "merges"
	SecretsCopied = "copied"
)

func ownerSourceKey(owner, from string) string {
	return canonicalOrClean(owner) + "\x00" + canonicalOrClean(from)
}

func canonicalOrClean(path string) string {
	if c, err := canonicalPath(path); err == nil {
		return c
	}
	return filepath.Clean(path)
}

func summarizePromotion(p *PromotePlan) *PromoteSummary {
	sourceSecrets, projectSecrets := p.sourceSecrets, p.projectSecrets
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	s := &PromoteSummary{Settings: filepath.Base(p.Source), SettingsWhy: p.configWhy, Secrets: projectSecrets, Members: []PromoteMember{}, Owners: []PromoteOwner{}}
	files := map[string]bool{}
	gather := func(root string) map[string]bool {
		own := map[string]bool{}
		found, _, _ := secretFiles(root)
		for rel := range found {
			own[rel] = true
		}
		return own
	}
	for rel := range gather(projectSecrets) {
		files[rel] = true
	}
	owned := map[string]map[string]bool{}

	source := PromoteMember{Name: p.Name}
	if !sameCanonicalPath(sourceSecrets, projectSecrets) && exists(sourceSecrets) {
		source.Secrets = sourceSecrets
		switch {
		case p.Layout == PromoteMoveDown:
		case p.Secrets && p.SharedSecrets:
			source.SecretsChange = SecretsMerge
		case p.Secrets:
			source.SecretsChange = SecretsMove
		}
	}
	members := []*PromoteMember{&source}
	for _, r := range p.Repos {
		if r.Worktree == "" || r.From == "" || sameCanonicalPath(r.From, r.Owner) {
			continue
		}
		source.Relinked++
		if r.Changes > 0 {
			source.Uncommitted = append(source.Uncommitted, PromoteChanges{Worktree: r.Worktree, Paths: r.Changes})
		}
	}
	roots := map[*PromoteMember]string{&source: sourceSecrets}
	collections := map[*PromoteMember]string{&source: p.Collection}
	for _, jp := range p.joins {
		m := &PromoteMember{Name: jp.Name, Settings: jp.Settings, Secrets: jp.Secrets}
		if jp.Secrets != "" {
			m.SecretsChange = SecretsCopied
			if jp.OwnSecrets {
				m.SecretsChange = SecretsMerge
			}
		}
		for _, r := range jp.Repos {
			if r.Worktree == "" || r.Linked || r.From == "" || sameCanonicalPath(r.From, r.Owner) {
				continue
			}
			m.Relinked++
			if r.Changes > 0 {
				m.Uncommitted = append(m.Uncommitted, PromoteChanges{Worktree: r.Worktree, Paths: r.Changes})
			}
		}
		roots[m], collections[m] = jp.secretsWas, jp.Collection
		members = append(members, m)
	}
	for _, m := range members {
		if root := roots[m]; root != "" {
			owned[m.Name] = gather(root)
			if m.SecretsChange != "" {
				for rel := range owned[m.Name] {
					files[rel] = true
				}
			}
		}
	}
	s.SecretsFiles = len(files)
	hasGitHub := func(set map[string]bool) bool {
		for rel := range set {
			if strings.HasPrefix(rel, "gh"+string(filepath.Separator)) {
				return true
			}
		}
		return false
	}
	for _, m := range members {
		own, changes := owned[m.Name]
		if changes {
			for rel := range files {
				if !own[rel] {
					m.Gains++
				}
			}
			m.GitHub = hasGitHub(files) && !hasGitHub(own)
		}
		leftover := filepath.Join(collections[m], ".config")
		if exists(leftover) && !sameCanonicalPath(leftover, roots[m]) && !sameCanonicalPath(leftover, projectSecrets) {
			m.Leftover = leftover
		}
		s.Members = append(s.Members, *m)
	}
	s.Owners = summarizeOwners(p)
	return s
}

func summarizeOwners(p *PromotePlan) []PromoteOwner {
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	var order []string
	owners := map[string]*PromoteOwner{}
	seen := map[string]bool{}
	at := func(name, owner string) *PromoteOwner {
		o := owners[name]
		if o == nil {
			o = &PromoteOwner{Name: name, Owner: owner}
			owners[name] = o
			order = append(order, name)
		}
		return o
	}
	take := func(o *PromoteOwner, from string, copied bool) {
		key := ownerSourceKey(o.Owner, from)
		if seen[key] {
			return
		}
		seen[key] = true
		if copied && o.Copied == "" && !o.Here {
			o.Copied = from
			return
		}
		o.Merged = append(o.Merged, from)
	}
	for _, r := range p.Repos {
		o := at(r.Name, r.Owner)
		switch {
		case r.Along:
			o.Here = true
			if r.From != "" && !sameCanonicalPath(r.From, r.Owner) {
				take(o, r.From, false)
			}
		case r.From == "":
		case sameCanonicalPath(r.From, r.Owner):
			o.Here = true
		default:
			take(o, r.From, true)
		}
	}
	for _, jp := range p.joins {
		for _, r := range jp.Repos {
			o := at(r.Name, r.Owner)
			switch {
			case r.From == "":
				o.Here = o.Here || o.Copied == "" && exists(r.Owner)
			case sameCanonicalPath(r.From, r.Owner):
				o.Here = true
			default:
				o.Here = o.Here || !r.Mirror && o.Copied == "" && exists(r.Owner)
				take(o, r.From, r.Mirror)
			}
		}
	}
	out := make([]PromoteOwner, 0, len(order))
	for _, name := range slices.Sorted(slices.Values(order)) {
		out = append(out, *owners[name])
	}
	return out
}
