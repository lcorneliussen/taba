package wtc

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/gitref"
)

// StatusStandalone is the status of one ordinary Git checkout outside any
// collection: what status can still say without a registry. It reads local
// refs only (no fetch) and writes no snapshot or cache entry of its own.
type StatusStandalone struct {
	Schema        int    `json:"schema"`
	NotCollection bool   `json:"not_collection"`
	GeneratedAt   string `json:"generated_at"`
	CLIVersion    string `json:"cli_version,omitempty"`
	Root          string `json:"root"`
	// Repo has the collection row's local and PR facts. Collection is empty.
	Repo StatusRepo `json:"repo"`
	// PRLookup says how Repo.PR was decided: found, none, skipped (local
	// preview), detached, unsupported (no GitHub or Bitbucket origin) or
	// unavailable (the forge read failed).
	PRLookup string `json:"pr_lookup"`
	Hint     string `json:"hint"`
}

// StatusOutsideCollection reports whether discovery from start would end
// uninitialized: no project, collection, retired or legacy collection marker
// at start or above it. It only looks for markers, so it is cheap enough to
// run before the live view starts; anything it cannot read is left to full
// discovery, which reports it.
func StatusOutsideCollection(start string) bool {
	dir, err := canonicalPath(start)
	if err != nil {
		return false
	}
	for {
		if RetiredFolder(dir) || descriptorPresent(dir, ProjectDescriptorFile) || descriptorPresent(dir, CollectionDescriptorFile) {
			return false
		}
		if present, err := legacyCollectionMarker(dir); err != nil || present {
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return true
		}
		dir = parent
	}
}

// StatusStandaloneContext reads the Git checkout that contains start. ok is
// false when start is not inside a work tree. withForge adds the open PR of the
// checked-out branch; a failed forge read leaves the local facts in place.
func StatusStandaloneContext(ctx context.Context, start string, withForge bool) (status StatusStandalone, ok bool, err error) {
	root, err := statusGitContext(ctx, start, "rev-parse", "--show-toplevel")
	if err != nil || root == "" || !filepath.IsAbs(root) {
		if ctx.Err() != nil {
			return status, false, ctx.Err()
		}
		return status, false, nil
	}
	status = StatusStandalone{Schema: 1, NotCollection: true, Root: root,
		GeneratedAt: time.Now().UTC().Format("2006-01-02T15:04:05Z"), CLIVersion: RunningCLIVersion(),
		Hint: branding.Text("not a worktree collection; run `{{command}} init` to make this folder an ad-hoc collection")}
	name := filepath.Base(root)
	tip := statusStandaloneTip(ctx, root)
	row, err := statusLocalRepoContext(ctx, catchUpTarget{path: root, repo: name, ref: tip})
	if err != nil {
		return status, true, err
	}
	if row.BranchKind == "detached" {
		// The collection row names the development tip a detached sibling rests
		// on; an ordinary checkout can be detached anywhere.
		row.Branch, row.BranchDisplay = "", "detached"
		if head, err := statusGitContext(ctx, root, "rev-parse", "--short", "HEAD"); err == nil && head != "" {
			row.BranchDisplay = "detached at " + head
		}
	}
	status.Repo = row
	switch {
	case !withForge:
		status.PRLookup = "skipped"
	case row.BranchKind != "branch":
		status.PRLookup = "detached"
	case row.Forge != "github.com" && row.Forge != "bitbucket.org":
		status.PRLookup = "unsupported"
	default:
		status.PRLookup = statusStandalonePR(ctx, &status.Repo)
	}
	return status, true, ctx.Err()
}

// statusStandaloneTip is the comparison ref of a detached or untracked
// checkout: origin's default branch, else origin/main or origin/master. A ref
// that does not resolve leaves the counts unknown rather than failing.
func statusStandaloneTip(ctx context.Context, root string) gitref.Ref {
	if head, err := statusGitContext(ctx, root, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD"); err == nil {
		if ref, err := gitref.Parse(head); err == nil && strings.HasPrefix(ref.String(), gitref.RemotePrefix("origin")) {
			return ref
		}
	}
	for _, branch := range []string{"main", "master"} {
		if ref := gitref.RemoteBranch("origin", branch); !statusRefMissing(ctx, root, ref) {
			return ref
		}
	}
	return gitref.RemoteBranch("origin", "main")
}

// statusStandalonePR finds the open PR of the row's branch with the same
// reads collection status uses for a branch PR, and records its facts on row.
func statusStandalonePR(ctx context.Context, row *StatusRepo) string {
	number, err := statusDiscoverBranchContext(ctx, row.Forge, row.Slug, row.Branch)
	if err != nil {
		return "unavailable"
	}
	if number == "" {
		return "none"
	}
	detail := statusEnrichRecordContext(ctx, StatusRefreshForeground, PRRecord{Repo: row.Repo, Number: number, Branch: row.Branch}, row.Slug, row.Forge)
	if detail.State != "OPEN" && detail.State != "DRAFT" {
		if statusObservationUnavailable(detail.Freshness) {
			return "unavailable"
		}
		return "none"
	}
	mergeHead, mergeBase := statusMergeProvenance(detail)
	row.PR = &StatusPRFacts{Number: detail.Number, Head: detail.HeadCommit, Checks: detail.Checks,
		URL: prURLForStatus(row.Forge, row.Slug, number), Merge: detail.Merge, Review: detail.Review, Draft: detail.State == "DRAFT",
		Freshness: detail.Freshness, ObservedAt: detail.ObservedAt, StateSource: detail.StateSource,
		MergeConflicts: detail.MergeConflicts, MergeSource: detail.MergeSource, MergeHead: mergeHead, MergeBase: mergeBase}
	return "found"
}

// Lines are the plain report, one fact per line: the terminal form.
func (s StatusStandalone) Lines() []string {
	r := s.Repo
	lines := []string{runtimeTextSafe(filepath.Base(s.Root)) + " · " + branding.Product + " status (single repository)"}
	lines = append(lines, "  branch    "+s.branchLabel(false))
	lines = append(lines, "  tree      "+s.treeLabel())
	if pr := s.prLabel(); pr != "" {
		line := "  PR        " + pr
		if r.PR != nil && r.PR.URL != "" {
			line += "  " + r.PR.URL
		}
		lines = append(lines, line)
	}
	return append(lines, "", s.Hint)
}

// Text is the terminal report.
func (s StatusStandalone) Text() string { return strings.Join(s.Lines(), "\n") + "\n" }

// Markdown is the agent report.
func (s StatusStandalone) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s (single repository)\n\nGenerated: %s\nCLI: %s %s\n\n_%s_\n\n", runtimeTextSafe(filepath.Base(s.Root)), s.GeneratedAt, branding.Product, StatusVersionLabel(s.CLIVersion), s.Hint)
	fmt.Fprintf(&b, "- **branch** %s\n- **tree** %s\n", s.branchLabel(true), s.treeLabel())
	if pr := s.prLabel(); pr != "" {
		if s.Repo.PR != nil && s.Repo.PR.URL != "" {
			url := s.Repo.PR.URL
			pr = statusMarkdownLink(&url, "#"+s.Repo.PR.Number) + strings.TrimPrefix(pr, "#"+s.Repo.PR.Number)
		}
		fmt.Fprintf(&b, "- **PR** %s\n", pr)
	}
	return b.String()
}

func (s StatusStandalone) branchLabel(markdown bool) string {
	r := s.Repo
	branch := runtimeTextSafe(r.BranchDisplay)
	if markdown {
		branch = "`" + branch + "`"
	}
	parts := []string{branch}
	switch r.UpstreamState {
	case "tracking":
		parts = append(parts, "→ "+runtimeTextSafe(r.AheadRef))
	case "gone":
		parts = append(parts, "upstream gone")
	default:
		if r.BranchKind == "branch" {
			parts = append(parts, "no upstream")
		}
	}
	// A tracking branch counts against the upstream named above; otherwise
	// the counts are against the development tip.
	against := ""
	if r.UpstreamState != "tracking" {
		against = " vs " + runtimeTextSafe(r.ComparisonRef)
	}
	switch {
	case r.AheadUnknown || r.BehindUnknown:
		parts = append(parts, "ahead/behind unknown ("+runtimeTextSafe(r.ComparisonRef)+" does not resolve)")
	case r.Ahead == 0 && r.Behind == 0:
		parts = append(parts, "up to date"+against)
	default:
		parts = append(parts, fmt.Sprintf("↑%d ↓%d%s", r.Ahead, r.Behind, against))
	}
	return strings.Join(parts, "  ")
}

func (s StatusStandalone) treeLabel() string {
	r := s.Repo
	label := "clean"
	if r.Changed != 0 {
		label = fmt.Sprintf("±%d changed or untracked", r.Changed)
	}
	if r.Conflict {
		label += "; ✗ unresolved conflicts"
	} else if r.Operation != "" {
		label += "; ⚠ in-progress " + r.Operation
	}
	return label
}

func (s StatusStandalone) prLabel() string {
	switch s.PRLookup {
	case "found":
		return statusPRFactsLabel(s.Repo.PR)
	case "none":
		return "none open for this branch"
	case "unavailable":
		return "unknown (forge unavailable)"
	case "unsupported":
		return "unknown (origin is not on a supported forge)"
	}
	return ""
}
