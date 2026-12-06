package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"taba.sh/taba/internal/taba"
)

func hosted435FrameSnapshots(terminal bool) (taba.StatusSnapshot, taba.StatusSnapshot) {
	url := "https://github.com/example/widget/pull/7"
	head := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	now := time.Now()
	checks, merge, review := "FAILURE", "CONFLICTING", "changes-requested"
	old := taba.StatusPRRow{Repo: "widget", Slug: "example/widget", Number: "7", URL: &url, State: "DRAFT", Draft: true, HeadCommit: head, Title: "Retained title", Checks: &checks, Merge: &merge, Review: &review, Freshness: "live", ObservedAt: now.Format(time.RFC3339Nano)}
	repo := taba.StatusRepo{Collection: "fixture", Repo: "widget", Dir: "widget", Worktree: "checkout/widget", Slug: "example/widget", Forge: "github.com", BranchKind: "branch", Branch: "feature", BranchDisplay: "feature", Tree: "clean", PR: &taba.StatusPRFacts{Number: "7", URL: url, Head: head, Checks: "FAILURE", Merge: merge, Review: review, Draft: true, Freshness: "live", ObservedAt: old.ObservedAt}}
	current := taba.StatusSnapshot{Collection: "fixture", Repos: []taba.StatusRepo{repo}, PRs: []taba.StatusPRRow{old}}
	incomingRepo := repo
	incomingFacts := *repo.PR
	incomingFacts.Checks = "SUCCESS"
	incomingFacts.Merge = "CLEAN"
	incomingFacts.Review = "approved"
	incomingFacts.Draft = false
	incomingFacts.ObservedAt = now.Add(-time.Hour).Format(time.RFC3339Nano)
	incomingRepo.PR = &incomingFacts
	incoming := taba.StatusSnapshot{Collection: "fixture", Repos: []taba.StatusRepo{incomingRepo}, PRs: []taba.StatusPRRow{{Repo: "widget", Slug: "example/widget", Number: "7", URL: &url, State: "OPEN", HeadCommit: head, Title: "Old completion", Freshness: "live", ObservedAt: incomingFacts.ObservedAt}}}
	if terminal {
		merged := "MERGED"
		current.PRs[0].State = "MERGED"
		current.PRs[0].Draft = false
		current.PRs[0].Merge = &merged
		current.PRs[0].Freshness = "recorded"
		current.Repos[0].PR = nil
		incoming.PRs[0].Freshness = "deferred"
		incoming.PRs[0].ObservationReason = "shared-budget"
	}
	return incoming, current
}

func TestStatusHosted435NativeSectionsKeepSameFactsAndTerminal(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	for _, terminal := range []bool{false, true} {
		for _, width := range []int{34, 100} {
			t.Run(fmt.Sprintf("terminal%v/width%d", terminal, width), func(t *testing.T) {
				incoming, current := hosted435FrameSnapshots(terminal)
				snapshot := taba.StatusPreferNewerObservations(incoming, current)
				model := statusTUIModel{width: width, height: 28, focused: true, snapshot: snapshot, lastRefresh: time.Now()}
				frame := model.View().Content
				plain := ansi.Strip(frame)
				parts := strings.Split(plain, "\n")
				split := -1
				for i, line := range parts {
					if strings.TrimSpace(line) == "PRs" {
						split = i
						break
					}
				}
				if split < 0 {
					t.Fatal("missing PR section")
				}
				repos := strings.Join(parts[:split], "\n")
				prs := strings.Join(parts[split+1:], "\n")
				if dir := os.Getenv("WTC_HOSTED435_FRAME_DIR"); dir != "" {
					raw, _ := json.Marshal(map[string]any{"columns": width, "terminal": terminal, "content": frame})
					if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("terminal%v-%d.json", terminal, width)), raw, 0600); err != nil {
						t.Fatal(err)
					}
				}
				if !strings.Contains(repos, "widget") || !strings.Contains(prs, "Retai") {
					t.Fatalf("missing native sections: %s", plain)
				}
				if terminal {
					if strings.Contains(repos, "#7") || !strings.Contains(strings.ToLower(prs), "merged") || strings.Contains(prs, "d:") {
						t.Fatalf("terminal authority/association lost: %s", plain)
					}
				} else {
					if !strings.Contains(repos, "✗") || !strings.Contains(prs, "confl") {
						t.Fatalf("repo and PR signals disagree: %s", plain)
					}
				}
				for _, line := range strings.Split(frame, "\n") {
					if ansi.StringWidth(line) > width {
						t.Fatal("native frame would wrap")
					}
				}
			})
		}
	}
}

func TestStatusHosted435NativeConfirmedMergeAgeStaysInDetail(t *testing.T) {
	for _, freshness := range []string{"stale", "deferred", "unavailable"} {
		for _, width := range []int{34, 100} {
			t.Run(fmt.Sprintf("%s/%d", freshness, width), func(t *testing.T) {
				incoming, current := hosted435FrameSnapshots(true)
				current.PRs[0].Freshness = freshness
				current.PRs[0].ObservedAt = time.Now().Add(-time.Hour).Format(time.RFC3339Nano)
				incoming.PRs[0].Freshness = "unavailable"
				incoming.PRs[0].ObservationReason = "refresh-failed"
				snapshot := taba.StatusPreferNewerObservations(incoming, current)
				model := statusTUIModel{width: width, height: 28, focused: true, snapshot: snapshot, lastRefresh: time.Now()}
				frame := model.View().Content
				plain := ansi.Strip(frame)
				lines := strings.Split(plain, "\n")
				split := -1
				for i, line := range lines {
					if strings.TrimSpace(line) == "PRs" {
						split = i
						break
					}
				}
				if split < 0 || !strings.Contains(strings.Join(lines[:split], "\n"), "widget") || strings.Contains(strings.Join(lines[:split], "\n"), "#7") {
					t.Fatalf("merged repo association is not empty: %s", plain)
				}
				if dir := os.Getenv("WTC_HOSTED435_FRAME_DIR"); dir != "" {
					raw, _ := json.Marshal(map[string]any{"columns": width, "case": "merged-" + freshness, "content": frame, "detail": taba.StatusPRObservationDetail(snapshot.PRs[0])})
					if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("merged-%s-%d.json", freshness, width)), raw, 0600); err != nil {
						t.Fatal(err)
					}
				}
				if !strings.Contains(strings.ToLower(plain), "merged") || strings.Contains(plain, "d:1h") || strings.Contains(plain, "u:1h") || strings.Contains(plain, "s:1h") {
					t.Fatalf("merge hidden by mark: %s", plain)
				}
				detail := taba.StatusPRObservationDetail(snapshot.PRs[0])
				if !strings.Contains(detail, "last merged") || !strings.Contains(detail, "recheck reason refresh-failed") || !strings.Contains(detail, current.PRs[0].ObservedAt) {
					t.Fatal(detail)
				}
				for _, line := range strings.Split(frame, "\n") {
					if ansi.StringWidth(line) > width {
						t.Fatal("frame wraps")
					}
				}
			})
		}
	}
}

func TestStatusHosted435NativeNewHeadRemainsUnassociated(t *testing.T) {
	for _, width := range []int{34, 100} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			incoming, current := hosted435FrameSnapshots(false)
			incoming.Repos[0].PR.Head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			snapshot := taba.StatusPreferNewerObservations(incoming, current)
			model := statusTUIModel{width: width, height: 28, focused: true, snapshot: snapshot, lastRefresh: time.Now()}
			frame := model.View().Content
			lines := strings.Split(ansi.Strip(frame), "\n")
			split := -1
			for i, line := range lines {
				if strings.TrimSpace(line) == "PRs" {
					split = i
					break
				}
			}
			if split < 0 {
				t.Fatal("missing PR section")
			}
			repos, prs := strings.Join(lines[:split], "\n"), strings.Join(lines[split+1:], "\n")
			if strings.Contains(repos, "#7") || !strings.Contains(repos, "widget") || !strings.Contains(prs, "Retai") || !strings.Contains(prs, "confl") || snapshot.Repos[0].PR != nil || !snapshot.Repos[0].PRUnconfirmed {
				t.Fatalf("cross-head facts escaped into native repo section: %s", ansi.Strip(frame))
			}
			if dir := os.Getenv("WTC_HOSTED435_FRAME_DIR"); dir != "" {
				raw, _ := json.Marshal(map[string]any{"columns": width, "case": "new-head", "content": frame})
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("new-head-%d.json", width)), raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			for _, line := range strings.Split(frame, "\n") {
				if ansi.StringWidth(line) > width {
					t.Fatal("frame wraps")
				}
			}
		})
	}
}

func TestStatusHosted435NativeConfirmedBranchWarningSurvivesAge(t *testing.T) {
	for _, width := range []int{34, 100} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			_, current := hosted435FrameSnapshots(true)
			current.PRs[0].OnBranch = true
			current.PRs[0].Landing = &taba.StatusLanding{State: "unknown", Reason: "inspect retained branch"}
			current.PRs[0].Freshness = "deferred"
			current.PRs[0].DisplayTitle = "MERGED — landing unknown; inspect branch"
			lines := statusTUIPRLines(current, width, false, false)
			text := strings.ToLower(strings.Join(lines, "\n"))
			if !strings.Contains(text, "merged?") || strings.Contains(text, "d:") {
				t.Fatal(text)
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > width {
					t.Fatal("branch-warning row wraps")
				}
			}
		})
	}
}

func TestStatusHosted435NativeLegacyKnownMergeMatchesRetention(t *testing.T) {
	for _, freshness := range []string{"recorded", "live", "cached"} {
		for _, width := range []int{34, 100} {
			t.Run(fmt.Sprintf("%s/%d", freshness, width), func(t *testing.T) {
				incoming, current := hosted435FrameSnapshots(true)
				current.PRs[0].Merge = nil
				current.PRs[0].MergedOn = nil
				current.PRs[0].Freshness = freshness
				snapshot := taba.StatusPreferNewerObservations(incoming, current)
				if snapshot.PRs[0].State != "MERGED" || snapshot.PRs[0].Freshness != freshness || snapshot.PRs[0].ObservedAt != current.PRs[0].ObservedAt {
					t.Fatal("existing retention authority changed")
				}
				model := statusTUIModel{width: width, height: 28, focused: true, snapshot: snapshot, lastRefresh: time.Now()}
				frame := model.View().Content
				plain := ansi.Strip(frame)
				if !strings.Contains(strings.ToLower(plain), "merged") || !strings.Contains(taba.StatusPRObservationDetail(snapshot.PRs[0]), "recheck reason shared-budget") {
					t.Fatalf("render disagrees with existing terminal retention: %s", plain)
				}
				if dir := os.Getenv("WTC_HOSTED435_FRAME_DIR"); dir != "" {
					raw, _ := json.Marshal(map[string]any{"columns": width, "case": "legacy-" + freshness, "content": frame})
					if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("legacy-%s-%d.json", freshness, width)), raw, 0600); err != nil {
						t.Fatal(err)
					}
				}
				for _, line := range strings.Split(frame, "\n") {
					if ansi.StringWidth(line) > width {
						t.Fatal("frame wraps")
					}
				}
			})
		}
	}
}

func TestStatusHosted435UnconfirmedLegacyMergeGainsNoAuthority(t *testing.T) {
	for _, freshness := range []string{"stale", "deferred", "unavailable"} {
		t.Run(freshness, func(t *testing.T) {
			incoming, current := hosted435FrameSnapshots(false)
			incoming.PRs[0].State = "MERGED"
			incoming.PRs[0].Freshness = freshness
			incoming.PRs[0].Merge = nil
			incoming.PRs[0].MergedOn = nil
			if statusTUIMergedPR(incoming.PRs[0]) {
				t.Fatal("uncertain state-only payload gained merge authority")
			}
			snapshot := taba.StatusPreferNewerObservations(incoming, current)
			if snapshot.PRs[0].State == "MERGED" || statusTUIMergedPR(snapshot.PRs[0]) {
				t.Fatal("unconfirmed incoming state defeated a later observation")
			}
		})
	}
}

func TestStatusHosted435NativeCanonicalMergedBranchWarning(t *testing.T) {
	for _, kind := range []string{"same-branch", "new-head", "changed-branch", "changed-dir", "changed-worktree", "changed-repo", "changed-forge", "changed-slug", "ambiguous-alias", "never-associated"} {
		for _, width := range []int{34, 100} {
			t.Run(fmt.Sprintf("%s/%d", kind, width), func(t *testing.T) {
				incoming, current := hosted435FrameSnapshots(true)
				current.PRs[0].OnBranch = true
				current.PRs[0].Landing = &taba.StatusLanding{State: "landed", Reason: "prior landing"}
				current.PRs[0].DisplayTitle = "MERGED — fully landed; still on feature Retained title"
				current.Repos[0].PR = nil
				current.Repos[0].Landing = current.PRs[0].Landing
				incoming.PRs[0].State = "UNKNOWN"
				incoming.PRs[0].Freshness = "deferred"
				incoming.PRs[0].ObservationReason = "shared-budget"
				incoming.Repos[0].PR = nil
				switch kind {
				case "new-head":
					incoming.PRs[0].HeadCommit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
				case "changed-branch":
					incoming.Repos[0].Branch = "another"
					incoming.Repos[0].BranchDisplay = "another"
				case "changed-dir":
					incoming.Repos[0].Dir = "alias"
				case "changed-worktree":
					incoming.Repos[0].Worktree = "checkout/alias"
				case "changed-repo":
					incoming.Repos[0].Repo = "another"
				case "changed-forge":
					incoming.Repos[0].Forge = "bitbucket.org"
				case "changed-slug":
					incoming.Repos[0].Slug = "example/another"
				case "never-associated":
					current.PRs[0].OnBranch = false
					current.PRs[0].Landing = nil
					current.PRs[0].DisplayTitle = current.PRs[0].Title
				case "ambiguous-alias":
					alias := current.Repos[0]
					alias.Dir = "alias"
					alias.Worktree = "checkout/alias"
					current.Repos = append(current.Repos, alias)
				}
				snapshot := taba.StatusPreferNewerObservations(incoming, current)
				model := statusTUIModel{width: width, height: 30, focused: true, snapshot: snapshot, lastRefresh: time.Now()}
				frame := model.View().Content
				plain := ansi.Strip(frame)
				lines := strings.Split(plain, "\n")
				split := -1
				for i, line := range lines {
					if strings.TrimSpace(line) == "PRs" {
						split = i
						break
					}
				}
				if split < 0 {
					t.Fatal("missing PR section")
				}
				repos, prs := strings.Join(lines[:split], "\n"), strings.Join(lines[split+1:], "\n")
				wantWarning := kind == "same-branch" || kind == "new-head"
				if !strings.Contains(repos, incoming.Repos[0].Dir) || strings.Contains(repos, "#7") || !strings.Contains(strings.ToLower(prs), "merged") {
					t.Fatalf("repo/PR native sections disagree: %s", plain)
				}
				if wantWarning {
					if !snapshot.PRs[0].OnBranch || !strings.Contains(prs, "merged?") || snapshot.PRs[0].Landing == nil || snapshot.PRs[0].Landing.State != "unknown" || strings.Contains(prs, "fully landed") {
						t.Fatalf("historical branch warning erased or falsely landed: %s", plain)
					}
				} else if snapshot.PRs[0].OnBranch || strings.Contains(prs, "merged?") || strings.Contains(prs, "landing unknown") {
					t.Fatalf("warning transferred to different local association: %s", plain)
				}
				if dir := os.Getenv("WTC_HOSTED435_FRAME_DIR"); dir != "" {
					raw, _ := json.Marshal(map[string]any{"columns": width, "case": "historical-" + kind, "content": frame})
					if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("historical-%s-%d.json", kind, width)), raw, 0600); err != nil {
						t.Fatal(err)
					}
				}
				for _, line := range strings.Split(frame, "\n") {
					if ansi.StringWidth(line) > width {
						t.Fatal("frame wraps")
					}
				}
			})
		}
	}
}
