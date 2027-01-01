package main

import (
	"errors"
	"fmt"
	"html"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"taba.sh/taba/internal/gitref"
)

const toolingAllowlist = "tools/ci/internal-tooling-paths.txt"

type ToolingCheck struct {
	Allowlist string `json:"allowlist"`
	BaseRef   string `json:"base_ref"`
	Base      string `json:"merge_base"`
	Head      string `json:"head"`
	Changed   int    `json:"changed_paths"`
	Mentions  []int  `json:"mentions,omitempty"`
}

type ToolingPaths interface {
	ToolingPaths(policy, base, head string) (*ToolingCheck, []string, error)
}

var (
	mentionText  = regexp.MustCompile(`(?i)([\w.-]+/[\w.-]+)?#(\d+)\b|\bGH-(\d+)\b|github\.com/([\w.-]+/[\w.-]+)/(?:issues|pull)/(\d+)\b`)
	titleNumber  = regexp.MustCompile(`^\s*(\d+):`)
	allowlistBad = regexp.MustCompile(`[*?\[\]\\]`)
)

func Mentions(title, body, repo string) []int {
	text := title + "\n" + body
	text += "\n" + html.UnescapeString(text)
	var out []int
	add := func(digits string) {
		if n, err := strconv.Atoi(digits); err == nil && n > 0 && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	for _, m := range mentionText.FindAllStringSubmatch(text, -1) {
		switch {
		case m[2] != "" && (m[1] == "" || strings.EqualFold(m[1], repo)):
			add(m[2])
		case m[3] != "":
			add(m[3])
		case m[5] != "" && strings.EqualFold(m[4], repo):
			add(m[5])
		}
	}
	if m := titleNumber.FindStringSubmatch(title); m != nil {
		add(m[1])
	}
	sort.Ints(out)
	return out
}

func parseAllowlist(data string) (func(string) bool, error) {
	data = strings.ReplaceAll(strings.ReplaceAll(data, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
	exact, prefixes := map[string]bool{}, []string{}
	for _, line := range lines {
		path, dir := strings.CutSuffix(line, "/**")
		bad := path == "" || path != strings.TrimSpace(path) || allowlistBad.MatchString(path)
		for _, part := range strings.Split(path, "/") {
			bad = bad || part == "" || part == "." || part == ".."
		}
		if bad {
			return nil, errors.New(toolingAllowlist + " has an invalid line")
		}
		if dir {
			prefixes = append(prefixes, path+"/")
		} else {
			exact[path] = true
		}
	}
	return func(p string) bool {
		if p == toolingAllowlist {
			return false
		}
		return exact[p] || slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(p, prefix) })
	}, nil
}

func (g Git) strict(args ...string) (string, error) {
	return g.run(append([]string{"--no-replace-objects"}, args...)...)
}

func (g Git) commit(name, rev string) (string, error) {
	out, err := g.strict("rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("the %s commit is not in the checkout", name)
	}
	return strings.TrimSpace(out), nil
}

func (g Git) ToolingPaths(policy, base, head string) (*ToolingCheck, []string, error) {
	at, err := g.commit("policy", policy)
	if err != nil {
		return nil, nil, err
	}
	blob, err := g.strict("rev-parse", "--verify", "--quiet", "--end-of-options", at+":"+toolingAllowlist)
	if err != nil {
		return nil, nil, fmt.Errorf("%s has no %s", policy, toolingAllowlist)
	}
	c := &ToolingCheck{Allowlist: strings.TrimSpace(blob)}
	data, err := g.strict("cat-file", "blob", c.Allowlist)
	if err != nil {
		return nil, nil, fmt.Errorf("%s cannot be read", toolingAllowlist)
	}
	allowed, err := parseAllowlist(data)
	if err != nil {
		return nil, nil, err
	}
	if base, err = g.commit("base", base); err != nil {
		return nil, nil, err
	}
	if c.Head, err = g.commit("head", head); err != nil {
		return nil, nil, err
	}
	if out, err := g.strict("rev-parse", "--is-shallow-repository"); err != nil || strings.TrimSpace(out) != "false" {
		return nil, nil, errors.New("the checkout's history is shallow")
	}
	out, err := g.strict("merge-base", "--all", base, c.Head)
	bases := strings.Fields(out)
	switch {
	case err != nil || len(bases) == 0:
		return nil, nil, errors.New("its base and head share no history")
	case len(bases) > 1:
		return nil, nil, errors.New("its base and head have several merge bases")
	}
	c.Base = bases[0]
	out, err = g.strict("diff-tree", "-r", "-z", "--no-renames", "--ignore-submodules=none", "--name-only", c.Base, c.Head)
	if err != nil {
		return nil, nil, errors.New("git could not compare its base and head")
	}
	var outside []string
	for _, p := range strings.Split(out, "\x00") {
		if p == "" {
			continue
		}
		c.Changed++
		if !allowed(p) {
			outside = append(outside, p)
		}
	}
	sort.Strings(outside)
	return c, outside, nil
}

func shownPath(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		if c := p[i]; c >= 0x20 && c < 0x7f && !strings.ContainsRune("\\#`|", rune(c)) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "\\x%02x", c)
		}
	}
	return "`" + b.String() + "`"
}

func shownPaths(paths []string) string {
	const most = 5
	var parts []string
	for _, p := range paths[:min(len(paths), most)] {
		parts = append(parts, shownPath(p))
	}
	if len(paths) > most {
		parts = append(parts, fmt.Sprintf("and %d more", len(paths)-most))
	}
	return strings.Join(parts, ", ")
}

func (y *pullPlanner) toolingCheck(p *Pull) (*ToolingCheck, string, string) {
	const refetch = "take a new snapshot in a checkout with the full history and the PR's head commit, and rerun"
	const decide = "split the PR, or give it a milestone through its issues (planning); pr-sync proposes no internal-tooling label that the tooling path check (rule 14) rejects"
	if p.Head == "" {
		return nil, "the snapshot does not record its head commit, so its changed paths cannot be checked against the tooling allowlist", "take a new snapshot"
	}
	paths, ok := y.git.(ToolingPaths)
	if !ok {
		return nil, "no checkout was given to compare its changed paths with the tooling allowlist", refetch
	}
	base := gitref.RemoteBranch("origin", p.BaseRef).String()
	if p.State == pullMerged {
		base = p.MergeCommit + "^1"
	}
	c, outside, err := paths.ToolingPaths(y.mainRef, base, p.Head)
	if err != nil {
		return nil, "its changed paths cannot be checked against the tooling allowlist: " + err.Error(), refetch
	}
	if len(outside) > 0 {
		return nil, fmt.Sprintf("%d of its %d changed path(s) are outside the tooling allowlist of %s: %s", len(outside), c.Changed, y.mainRef, shownPaths(outside)), decide
	}
	for _, n := range p.Mentions {
		if n == p.Number || slices.ContainsFunc(y.s.Pulls, func(o Pull) bool { return o.Number == n }) {
			continue
		}
		switch i := y.s.Issue(n); {
		case i == nil:
			return nil, fmt.Sprintf("its title or body mentions #%d, which the snapshot does not hold", n), refetch
		case !i.HasLabel(labelInternalTooling):
			return nil, fmt.Sprintf("its title or body also mentions #%d, which is not internal-tooling", n), decide
		}
	}
	c.BaseRef, c.Mentions = p.BaseRef, p.Mentions
	return c, "", ""
}
