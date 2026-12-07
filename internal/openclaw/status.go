package openclaw

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"taba.sh/taba/internal/forgecli"
	"taba.sh/taba/internal/gitref"
	"taba.sh/taba/internal/next"
)

// CollectionSchema names the JSON that describes a collection's checkouts. A
// gateway plugin renders it; the fields are what a person looks for before
// publishing or catching up.
const CollectionSchema = "wtc.collection/v1"

// Collection is the status of a set of checkouts that belong to one task.
type Collection struct {
	Schema string           `json:"schema"`
	Repos  []CheckoutStatus `json:"repos"`
}

// CheckoutStatus is one checkout, seen through plain git.
type CheckoutStatus struct {
	Path string `json:"path"`
	Repo string `json:"repo,omitempty"`
	// Owner is the repository's owner on its forge: a GitHub user or
	// organization, a Bitbucket workspace.
	Owner  string `json:"owner,omitempty"`
	Forge  Forge  `json:"forge,omitempty"`
	Branch string `json:"branch,omitempty"`
	// Base is the ref Ahead and Behind are counted against.
	Base       string `json:"base,omitempty"`
	Ahead      int    `json:"ahead"`
	Behind     int    `json:"behind"`
	Dirty      int    `json:"dirty"`
	Untracked  int    `json:"untracked"`
	Conflicted int    `json:"conflicted"`
	InProgress string `json:"inProgress,omitempty"`
	// Published says that the gateway has published this branch before.
	Published bool `json:"published"`
	// Unpublished counts the commits since then; with Dirty it is what the
	// next publication would send.
	Unpublished int          `json:"unpublished"`
	PullRequest *PullRequest `json:"pullRequest"`
	// PullRequests keeps completed rounds in the collection's PR list.
	PullRequests []PullRequest `json:"pullRequests,omitempty"`
	// Proposal is the title and description proposed for the branch's pull
	// request, which the person's push opens it with.
	Proposal *Proposal `json:"proposal,omitempty"`
	// Next is the repository's next step, read from all of the above; nil
	// when nothing waits on anyone.
	Next                     *next.Step          `json:"next,omitempty"`
	Choices                  *next.Choices       `json:"choices,omitempty"`
	Error                    string              `json:"error,omitempty"`
	CatchUpRecovery          string              `json:"catchUpRecovery,omitempty"`
	CatchUpRecoveryError     string              `json:"catchUpRecoveryError,omitempty"`
	CatchUpRecoveryCompleted *RecoveryCompletion `json:"catchUpRecoveryCompleted,omitempty"`
	// BitbucketWrites is "pending" while a tool's Bitbucket pull request
	// writes wait in this checkout for the person to confirm them (#471).
	BitbucketWrites string `json:"bitbucketWrites,omitempty"`
	// PullRequestRefusal says why the branch's pull request could not be
	// read this time (#471); PullRequest is then unknown, not absent.
	PullRequestRefusal *ReadRefusal `json:"pullRequestRefusal,omitempty"`
	// PullRequestRead says which read context made this checkout's
	// Bitbucket pull request read and when it completed, for every outcome:
	// a pull request, a refusal, or none found (#471). News uses it to drop a
	// result older than one already seen.
	PullRequestRead *ReadFreshness `json:"pullRequestRead,omitempty"`
}

// ReadFreshness is the non-secret read identity and completion time (RFC
// 3339, UTC) of one completed read.
type ReadFreshness struct {
	ReadIdentity string `json:"readIdentity"`
	ObservedAt   string `json:"observedAt"`
}

// BitbucketPullRequest reads a Bitbucket checkout's pull request; the taba
// command sets it to its Bitbucket reader (#471). A nil pull request with a
// nil refusal means the branch has none; a refusal says why it could not be
// read, which is never shown as "no pull request".
var BitbucketPullRequest func(dir, owner, repo, branch string) (*PullRequest, *ReadRefusal, *ReadFreshness)

// ReadRefusal is a pull request read that failed, with its classified cause
// (no-credential, unsupported-credential, unauthorized, forbidden,
// not-visible, client-unavailable, rate-limited, timeout, network, tls,
// provider-error, incomplete, other) and a fixed message for people.
type ReadRefusal struct {
	Cause   string `json:"cause"`
	Status  int    `json:"status,omitempty"`
	Message string `json:"message"`
	// Access is true when a person must change access or credentials;
	// the other causes are retried and not announced.
	Access bool `json:"access"`
	// ReadIdentity is a non-secret digest of the read context that was
	// refused; ObservedAt is when the read completed (RFC 3339, UTC).
	ReadIdentity string `json:"readIdentity,omitempty"`
	ObservedAt   string `json:"observedAt,omitempty"`
}

// PullRequest is the pull request of a checkout's branch.
type PullRequest struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	State  string `json:"state"`
	Draft  bool   `json:"draft"`
	Title  string `json:"title,omitempty"`
	// Checks is the CI of its head: success, failure, pending or none.
	Checks  string `json:"checks"`
	Passed  int    `json:"passed"`
	Failed  int    `json:"failed"`
	Running int    `json:"running"`
	// Mergeable is whether it merges into its base: mergeable, conflicting,
	// or unknown while GitHub is still working it out.
	Mergeable string `json:"mergeable,omitempty"`
	// Review is the review decision: approved, changes_requested,
	// review_required, or empty when the repository requires none.
	Review string `json:"review,omitempty"`
	// MergedIn says, of a merged pull request whose merge commit is known,
	// whether the checkout has that commit. Absent otherwise.
	MergedIn *bool `json:"mergedIn,omitempty"`
	// Head is the commit the pull request ended at.
	Head        string `json:"head,omitempty"`
	Branch      string `json:"branch,omitempty"`
	MergeCommit string `json:"mergeCommit,omitempty"`
	// For a Bitbucket read: the non-secret read identity and when the read
	// completed, as on ReadRefusal.
	ReadIdentity string `json:"readIdentity,omitempty"`
	ObservedAt   string `json:"observedAt,omitempty"`
}

// ManagedCollections finds the gateway's collections: the managed worktrees
// under stateDir, grouped by worktree name, which is the collection's name.
// Each repository's worktree is in a directory of its own project.
func ManagedCollections(stateDir string) (map[string][]string, error) {
	dirs, err := filepath.Glob(filepath.Join(stateDir, "worktrees", "*", "*"))
	if err != nil {
		return nil, err
	}
	collections := map[string][]string{}
	for _, dir := range dirs {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			continue
		}
		name := filepath.Base(dir)
		if ValidWorktreeName(name) {
			collections[name] = append(collections[name], dir)
		}
	}
	return collections, nil
}

// GatewayProject returns the clone's stable native project ID, or "" when
// no clone matches the requested current origin or operator-verified alias.
// The ID is its directory basename, which need not be the forge's repo name.
// Only clones under stateDir/projects/<hash> or stateDir/repos are searched.
func GatewayProject(stateDir string, origin Origin) string {
	if dir := GatewayProjectDir(stateDir, origin); dir != "" {
		return filepath.Base(dir)
	}
	return ""
}

// GatewayProjectDirByName is the directory of the gateway's clone of the
// native project ID first, then by an unambiguous current or verified alias
// repository short name, or "" when neither resolves.
func GatewayProjectDirByName(stateDir, name string) string {
	if !validProjectName(name) {
		return ""
	}
	dirs, _ := filepath.Glob(filepath.Join(stateDir, "projects", "*", name))
	dirs = append(dirs, filepath.Join(stateDir, "repos", name))
	for _, dir := range dirs {
		if gitOK(dir, "rev-parse", "--git-dir") {
			return dir
		}
	}
	return projectNamed(stateDir, name)
}

// GatewayProjectDir is the directory of the gateway's clone that
// GatewayProject names, matching the current origin or an operator-verified
// alias independently of the directory name. Ambiguous fallback matches return "".
func GatewayProjectDir(stateDir string, origin Origin) string {
	if !validProjectOrigin(origin) {
		return ""
	}
	dirs := gatewayProjectDirs(stateDir)
	for _, aliases := range []bool{false, true} {
		var found string
		for _, dir := range dirs {
			matches := sameOrigin(GatewayProjectOrigin(dir), origin)
			if aliases {
				matches = projectMatchesOrigin(dir, origin)
			}
			if matches {
				if found != "" && found != dir {
					return ""
				}
				found = dir
			}
		}
		if found != "" {
			return found
		}
	}
	return ""
}

// CheckoutsStatus describes the checkouts at paths. With pullRequests it also asks
// GitHub, through gh and whatever login gh has, for each GitHub checkout's
// pull request; a checkout it cannot ask about just has none.
func CheckoutsStatus(paths []string, pullRequests bool) Collection {
	return ProfiledCheckoutsStatus(paths, pullRequests, nil)
}

// ProfiledCheckoutsStatus is CheckoutsStatus recording into profile: the
// reading as git time, and each pull request read as a forge call in the
// forge phase. A nil profile records nothing.
func ProfiledCheckoutsStatus(paths []string, pullRequests bool, profile *StatusProfile) Collection {
	defer profile.Phase(ProfileGit)()
	c := Collection{Schema: CollectionSchema, Repos: []CheckoutStatus{}}
	for _, p := range paths {
		c.Repos = append(c.Repos, checkoutStatus(p, pullRequests, profile))
	}
	return c
}

func checkoutStatus(path string, pullRequests bool, profile *StatusProfile) CheckoutStatus {
	s := CheckoutStatus{Path: path}
	top, err := git(path, "rev-parse", "--show-toplevel")
	if err != nil {
		s.Error = "not a git checkout"
		if untrusted := (*UntrustedConfigError)(nil); errors.As(err, &untrusted) {
			s.Error = err.Error()
		}
		return s
	}
	s.Branch, _ = git(top, "branch", "--show-current")
	s.InProgress = (&Checkout{Dir: top}).inProgress()
	if rounds, err := readCompletedRounds(top); err != nil {
		s.Error = err.Error()
		return s
	} else {
		s.PullRequests = rounds.PRs
	}
	origin := Origin{Forge: ForgeUnknown}
	if url, err := git(top, "remote", "get-url", "origin"); err == nil {
		origin = ParseOrigin(url)
	}
	s.Forge, s.Owner, s.Repo = origin.Forge, origin.Owner, origin.Repo

	changes, err := (&Checkout{Dir: top}).pending()
	if err != nil {
		s.Error = err.Error()
		return s
	}
	for _, ch := range changes {
		s.Dirty++
		switch {
		case ch.status == "??":
			s.Untracked++
		case strings.Contains(ch.status, "U") || ch.status == "AA" || ch.status == "DD":
			s.Conflicted++
		}
	}

	var candidates []gitref.Ref
	if b := checkedOutBase(top); b != "" {
		candidates = append(candidates, gitref.RemoteBranch("origin", b))
	} else if head, err := git(top, "symbolic-ref", gitref.RemoteBranch("origin", "HEAD").String()); err == nil {
		if ref, err := gitref.Parse(head); err == nil {
			candidates = append(candidates, ref)
		}
	}
	for _, b := range []string{"main", "master", "develop"} {
		candidates = append(candidates, gitref.RemoteBranch("origin", b))
	}
	var base gitref.Ref
	for _, candidate := range candidates {
		if gitOK(top, "rev-parse", "--verify", "--quiet", candidate.String()+"^{commit}") {
			base = candidate
			break
		}
	}
	s.Base = base.Short()
	if !base.IsZero() {
		if counts, err := git(top, "rev-list", "--left-right", "--count", base.String()+"...HEAD"); err == nil {
			if f := strings.Fields(counts); len(f) == 2 {
				s.Behind, _ = strconv.Atoi(f[0])
				s.Ahead, _ = strconv.Atoi(f[1])
			}
		}
	}
	s.Unpublished = s.Ahead
	if name, managed := strings.CutPrefix(s.Branch, BranchPrefix); managed {
		if published := (&Checkout{Dir: top, Worktree: name}).publishedHead(); published != "" {
			s.Published = true
			// Commits that came from the base, such as the pull request's
			// merge after a fast-forward catch-up, are not new work.
			args := []string{"rev-list", "--count", "HEAD", "^" + published}
			if !base.IsZero() {
				args = append(args, "^"+base.String())
			}
			if n, err := git(top, args...); err == nil {
				s.Unpublished, _ = strconv.Atoi(n)
			}
		}
	}
	s.Proposal = ReadProposal(top, s.Branch)
	if pullRequests && origin.Forge == ForgeGitHub && s.Branch != "" {
		s.PullRequest = gitHubPullRequest(top, origin, s.Branch, profile)
	}
	if pullRequests && origin.Forge == ForgeBitbucket && s.Branch != "" && BitbucketPullRequest != nil {
		// taba's Bitbucket reader picks its client itself; the profile
		// cannot see which, so it counts the read as other.
		endPhase := profile.Phase(ProfileForge)
		done := profile.ForgeCall(ProfileCallPR, ProfileClientOther)
		s.PullRequest, s.PullRequestRefusal, s.PullRequestRead = BitbucketPullRequest(top, origin.Owner, origin.Repo, s.Branch)
		done(s.PullRequestRefusal != nil)
		endPhase()
	}
	if origin.Forge == ForgeBitbucket {
		if gitDir, err := git(top, "rev-parse", "--absolute-git-dir"); err == nil {
			if info, err := os.Lstat(filepath.Join(gitDir, "bitbucket-pr-writes.json")); err == nil && info.Mode().IsRegular() {
				s.BitbucketWrites = "pending"
			}
		}
	}
	checkout := &Checkout{Dir: top}
	if ref, exists, err := checkout.recoveryMarker(); err != nil {
		s.CatchUpRecoveryError = err.Error()
	} else if exists {
		s.CatchUpRecovery = ref
	} else {
		// Optional historical evidence must not hide the repository's facts.
		s.CatchUpRecoveryCompleted, _ = checkout.recoveryCompletion()
	}
	choices := next.ChoicesFor(s.facts(top))
	s.Choices = &choices
	s.Next = choices.Primary()
	return s
}

// facts is what the next step is read from: the status, the commits it is
// about, and whether merging the base would conflict.
func (s CheckoutStatus) facts(top string) next.Facts {
	base, _ := gitref.Parse(s.Base)
	f := next.Facts{Repo: s.Repo, Host: next.HostOpenClaw, Branch: s.Branch, Base: base.Branch(),
		Ahead: s.Ahead, Behind: s.Behind, Dirty: s.Dirty, Conflicted: s.Conflicted,
		InProgress: s.InProgress}
	if s.CatchUpRecoveryError != "" {
		f.InProgress = "local changes recovery marker needs inspection: " + s.CatchUpRecoveryError
	} else if s.CatchUpRecovery != "" {
		f.InProgress = "local changes recovery from " + s.CatchUpRecovery
	}
	if f.Repo == "" {
		f.Repo = filepath.Base(top)
	}
	f.Head, _ = git(top, "rev-parse", "HEAD")
	if !base.IsZero() {
		f.BaseHead, _ = git(top, "rev-parse", base.String())
	}
	// What ↑ would send: the commits since the gateway's last publication,
	// or before its first one everything ahead of the base. A detached
	// checkout has no branch to push.
	if s.Branch != "" {
		f.ToPush = s.Unpublished
	}
	if s.Behind > 0 && !base.IsZero() && f.InProgress == "" {
		var ok bool
		f.MergeConflicts, ok = next.PredictMerge(top, base.String())
		f.MergeUnknown = !ok
	}
	// Work after a merged pull request: commits neither in it nor in the
	// base, leaving out merges (a catch-up's merge of the base is no work).
	// Unknown without the pull request's head, so then none is claimed.
	if pr := s.PullRequest; pr != nil && pr.State == "merged" && pr.Head != "" && !base.IsZero() {
		if n, err := git(top, "rev-list", "--count", "--no-merges", "HEAD", "^"+pr.Head, "^"+base.String()); err == nil {
			f.AfterMerge, _ = strconv.Atoi(n)
		}
		if f.AfterMerge == 0 {
			f.NeedsBranch, _ = (&Checkout{Dir: top}).hasFollowUpWork(pr, base)
		}
	}
	if pr := s.PullRequest; pr != nil {
		f.PR = &next.PR{Number: pr.Number, Head: pr.Head, State: pr.State, Draft: pr.Draft, Checks: pr.Checks, Mergeable: pr.Mergeable, Review: pr.Review, MergedIn: pr.MergedIn}
	}
	return f
}

// gitHubPullRequest is the newest pull request from branch, or nil: without
// gh, without a login, or when there is none.
func gitHubPullRequest(dir string, origin Origin, branch string, profile *StatusProfile) *PullRequest {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := forgecli.CommandContext(ctx, "gh", "pr", "list", "--repo", origin.Owner+"/"+origin.Repo, "--head", branch,
		"--state", "all", "--limit", "1", "--json", "number,url,state,isDraft,title,statusCheckRollup,mergeable,reviewDecision,mergeCommit,headRefOid")
	cmd.Dir = dir
	endPhase := profile.Phase(ProfileForge)
	done := profile.ForgeCall(ProfileCallPR, ProfileClientGH)
	out, err := cmd.Output()
	done(err != nil)
	endPhase()
	if err != nil {
		return nil
	}
	var found []struct {
		Number  int    `json:"number"`
		URL     string `json:"url"`
		State   string `json:"state"`
		IsDraft bool   `json:"isDraft"`
		Title   string `json:"title"`
		Merge   string `json:"mergeable"`
		Review  string `json:"reviewDecision"`
		Head    string `json:"headRefOid"`
		Commit  *struct {
			OID string `json:"oid"`
		} `json:"mergeCommit"`
		Rollup []struct {
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			State      string `json:"state"`
		} `json:"statusCheckRollup"`
	}
	if json.Unmarshal(out, &found) != nil || len(found) == 0 {
		return nil
	}
	f := found[0]
	pr := &PullRequest{Number: f.Number, URL: f.URL, State: strings.ToLower(f.State), Draft: f.IsDraft, Title: f.Title, Checks: "none", Branch: branch,
		Mergeable: strings.ToLower(f.Merge), Review: strings.ToLower(f.Review), Head: f.Head}
	if pr.State == "merged" && f.Commit != nil && f.Commit.OID != "" {
		pr.MergeCommit = f.Commit.OID
		in := gitOK(dir, "merge-base", "--is-ancestor", f.Commit.OID, "HEAD")
		pr.MergedIn = &in
	}
	// Check runs report status and conclusion, commit statuses a state.
	for _, c := range f.Rollup {
		switch result := strings.ToUpper(c.Conclusion + c.State); {
		case c.Status != "" && c.Status != "COMPLETED", result == "PENDING", result == "EXPECTED":
			pr.Running++
		case result == "SUCCESS", result == "NEUTRAL", result == "SKIPPED":
			pr.Passed++
		default:
			pr.Failed++
		}
	}
	switch {
	case pr.Failed > 0:
		pr.Checks = "failure"
	case pr.Running > 0:
		pr.Checks = "pending"
	case pr.Passed > 0:
		pr.Checks = "success"
	}
	return pr
}
