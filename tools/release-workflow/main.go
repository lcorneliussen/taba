package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"taba.sh/taba/internal/gitref"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "release-workflow:", err)
		os.Exit(1)
	}
}

type inputs struct {
	kind, version, repo, gitDir, mainRef, tags, runs, pulls, jsonOut string
	cutoff, candidate, branch, body                                  string
	sha, releases, stage, lifecycle, lifecycleVersion, lifecycleSHA  string
	comments, threads, ci, mergeRuns, mergeJobs                      string
	head, checks, statuses, claim, lease, ownerID                    string
	live                                                             bool
}

func run(args []string, stdout io.Writer) error {
	if len(args) > 0 && args[0] == "issues" {
		return runIssues(args[1:], stdout, time.Now())
	}
	if len(args) == 0 || (args[0] != "prepare" && args[0] != "merge" && args[0] != "publish") {
		return errors.New("usage: release-workflow prepare|merge|publish|issues [flags]")
	}
	var in inputs
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.StringVar(&in.kind, "kind", "", "rc or stable")
	fs.StringVar(&in.version, "version", "", "release version without the v prefix")
	fs.StringVar(&in.repo, "repo", "", "owner/name of the trusted repository")
	fs.StringVar(&in.gitDir, "git", ".", "checkout of the trusted repository with main and the release tags fetched")
	fs.StringVar(&in.mainRef, "main", gitref.RemoteBranch("origin", "main").String(), "ref of the trusted main branch")
	fs.StringVar(&in.tags, "tags", "", "file of '<tag> <commit sha>' lines for every v* tag")
	fs.StringVar(&in.runs, "runs", "", "CI workflow runs JSON from the GitHub API for the commit")
	fs.StringVar(&in.pulls, "pulls", "", "gh pr list JSON for the release branch")
	fs.StringVar(&in.jsonOut, "json", "", "write the plan as JSON here")
	if args[0] != "prepare" {
		fs.StringVar(&in.comments, "comments", "", "REST issue comments JSON of the release notes pull request")
		fs.StringVar(&in.threads, "threads", "", "GraphQL review threads JSON of the release notes pull request")
	}
	switch args[0] {
	case "merge":
		fs.StringVar(&in.head, "head", "", "full SHA of the reviewed head commit of the release notes pull request")
		fs.StringVar(&in.checks, "checks", "", "check runs JSON of the head commit")
		fs.StringVar(&in.statuses, "statuses", "", "combined commit status JSON of the head commit")
		fs.StringVar(&in.claim, "claim", "", "work claim status JSON of the pull request")
		fs.StringVar(&in.lease, "lease", "", "lease ID of the repository owner's edit reservation on the pull request")
		fs.StringVar(&in.ownerID, "owner-id", "", "account ID of the repository owner")
		fs.BoolVar(&in.live, "live", false, "plan for a run that merges; requires -lease")
	case "prepare":
		fs.StringVar(&in.cutoff, "cutoff", "", "full SHA of the cutoff commit on main")
		fs.StringVar(&in.candidate, "candidate", "", "commit holding the assembled release notes on top of the cutoff")
		fs.StringVar(&in.branch, "branch", "", "commit of the existing release branch, if there is one")
		fs.StringVar(&in.body, "body", "", "write the release pull request body here")
	default:
		fs.StringVar(&in.sha, "sha", "", "full SHA of the merged release notes commit on main")
		fs.StringVar(&in.releases, "releases", "", "file of '<tag> draft|published' lines for every GitHub release")
		fs.StringVar(&in.mergeRuns, "merge-runs", "", "JSON array of the release merge run attempts named by the merge commit")
		fs.StringVar(&in.mergeJobs, "merge-jobs", "", "jobs JSON of every attempt of that release merge run")
		fs.StringVar(&in.ci, "ci", "", "result of the CI workflow this run called for the commit")
		fs.StringVar(&in.stage, "stage", "", "facts before the lifecycle check, gate after it")
		fs.StringVar(&in.lifecycle, "lifecycle", "", "lifecycle check result")
		fs.StringVar(&in.lifecycleVersion, "lifecycle-version", "", "version the lifecycle check built")
		fs.StringVar(&in.lifecycleSHA, "lifecycle-sha", "", "commit the lifecycle check built")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments %q", fs.Args())
	}
	var plan Plan
	var err error
	switch args[0] {
	case "prepare":
		plan, err = Prepare(in)
	case "merge":
		plan, err = Merge(in)
	default:
		plan, err = Publish(in)
	}
	if err != nil {
		return err
	}
	if in.jsonOut != "" {
		data, err := json.MarshalIndent(plan, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(in.jsonOut, append(data, '\n'), 0o644); err != nil {
			return err
		}
	}
	if in.body != "" {
		if err := os.WriteFile(in.body, []byte(PullBody(plan)), 0o644); err != nil {
			return err
		}
	}
	_, err = io.WriteString(stdout, plan.Markdown())
	return err
}

type Plan struct {
	Command   string   `json:"command"`
	Kind      string   `json:"kind"`
	Version   string   `json:"version"`
	Tag       string   `json:"tag"`
	Branch    string   `json:"branch"`
	Notes     string   `json:"notes"`
	Cutoff    string   `json:"cutoff,omitempty"`
	Commit    string   `json:"commit,omitempty"`
	Tree      string   `json:"notes_tree,omitempty"`
	Evidence  string   `json:"ci_evidence"`
	Pull      string   `json:"pull_request,omitempty"`
	Number    int      `json:"number,omitempty"`
	Review    string   `json:"review,omitempty"`
	Checks    string   `json:"checks,omitempty"`
	Updated   string   `json:"pull_request_updated,omitempty"`
	Claim     *Claim   `json:"claim,omitempty"`
	Merger    string   `json:"merger,omitempty"`
	CI        string   `json:"ci,omitempty"`
	Action    string   `json:"action"`
	Release   string   `json:"release,omitempty"`
	Lifecycle string   `json:"lifecycle,omitempty"`
	Steps     []string `json:"steps"`
}

func readFile(flag, path string) ([]byte, error) {
	if path == "" {
		return nil, fmt.Errorf("-%s is required", flag)
	}
	return os.ReadFile(path)
}

func readEvidence(in inputs, sha string) (string, error) {
	data, err := readFile("runs", in.runs)
	if err != nil {
		return "", err
	}
	return CIEvidence(data, sha, in.repo)
}

func readPulls(in inputs, r Release) ([]Pull, error) {
	if in.pulls == "" {
		return nil, errors.New("-pulls is required")
	}
	data, err := os.ReadFile(in.pulls)
	if err != nil {
		return nil, err
	}
	return ReadPulls(data, r)
}

func onMain(g Git, sha, mainRef string) error {
	if !fullSHA.MatchString(sha) {
		return fmt.Errorf("commit %q is not a full lowercase SHA", sha)
	}
	ok, err := g.IsAncestor(sha, mainRef)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s is not on main (%s)", sha, mainRef)
	}
	return nil
}

func Prepare(in inputs) (Plan, error) {
	r, err := ParseRelease(in.kind, in.version)
	if err != nil {
		return Plan{}, err
	}
	if in.kind == "" {
		return Plan{}, errors.New("-kind is required")
	}
	p := Plan{Command: "prepare", Kind: r.Kind, Version: r.Version, Tag: r.Tag, Branch: r.Branch, Notes: r.Notes, Cutoff: in.cutoff}
	g := Git{Dir: in.gitDir}
	if err := onMain(g, in.cutoff, in.mainRef); err != nil {
		return p, err
	}
	tags, err := ReadTags(in.tags)
	if err != nil {
		return p, err
	}
	if t, ok := FindTag(tags, r.Tag); ok {
		return p, fmt.Errorf("%s is already tagged at %s; there is nothing to prepare", r.Tag, t.Commit)
	}
	if err := CheckSequence(r, tags); err != nil {
		return p, err
	}
	if p.Evidence, err = readEvidence(in, in.cutoff); err != nil {
		return p, err
	}
	if p.Evidence == "" {
		return p, fmt.Errorf("no CI push run on main for the cutoff %s; a merge by the workflow token starts none. Choose a later commit on main whose push run passed", in.cutoff)
	}
	if p.Tree, err = checkCandidate(g, r, in.cutoff, in.candidate); err != nil {
		return p, err
	}
	pulls, err := readPulls(in, r)
	if err != nil {
		return p, err
	}
	_, showErr := g.Show(in.mainRef, r.Notes)
	notesOnMain := showErr == nil
	for _, pr := range pulls {
		switch {
		case pr.State == "MERGED" && notesOnMain:
			p.Action, p.Pull = "merged", pr.URL
		case pr.State == "OPEN" && p.Action != "merged":
			p.Action, p.Pull = "exists", pr.URL
		}
	}
	if notesOnMain && p.Action != "merged" {
		return p, fmt.Errorf("%s is already on %s without a merged pull request from %s; revert it on main first", r.Notes, in.mainRef, r.Branch)
	}
	if p.Action == "" {
		switch {
		case in.branch == "":
			p.Action = "create"
		default:
			if err := sameCandidate(g, in.cutoff, p.Tree, in.branch); err != nil {
				return p, fmt.Errorf("branch %s exists at %s and differs from the prepared notes: %w; open its pull request by hand to keep it, or delete the branch and prepare again", r.Branch, in.branch, err)
			}
			p.Action = "open-pr"
		}
	}
	p.Steps = prepareSteps(p)
	return p, nil
}

func checkCandidate(g Git, r Release, cutoff, candidate string) (string, error) {
	if candidate == "" {
		return "", errors.New("-candidate is required")
	}
	parents, err := g.Parents(candidate)
	if err != nil {
		return "", err
	}
	if len(parents) != 1 || parents[0] != cutoff {
		return "", fmt.Errorf("the notes commit %s must have the cutoff %s as its only parent", candidate, cutoff)
	}
	changes, err := g.Changes(cutoff, candidate)
	if err != nil {
		return "", err
	}
	if err := CheckNotesChanges(r, changes); err != nil {
		return "", err
	}
	text, err := g.Show(candidate, r.Notes)
	if err != nil {
		return "", err
	}
	if err := CheckNotesHeading(r, text); err != nil {
		return "", err
	}
	return g.Tree(candidate)
}

func sameCandidate(g Git, cutoff, tree, branch string) error {
	if !fullSHA.MatchString(branch) {
		return fmt.Errorf("commit %q is not a full lowercase SHA", branch)
	}
	parents, err := g.Parents(branch)
	if err != nil {
		return err
	}
	if len(parents) != 1 || parents[0] != cutoff {
		return fmt.Errorf("its parent is not the cutoff %s", cutoff)
	}
	got, err := g.Tree(branch)
	if err != nil {
		return err
	}
	if got != tree {
		return fmt.Errorf("its tree %s is not %s", got, tree)
	}
	return nil
}

func prepareSteps(p Plan) []string {
	switch p.Action {
	case "create":
		return []string{"push " + p.Branch + " with the notes commit on top of the cutoff", "open the release notes pull request into main"}
	case "open-pr":
		return []string{p.Branch + " already holds these notes; open the release notes pull request into main"}
	case "exists":
		return []string{"the release notes pull request is open: " + p.Pull + "; review it, mark it ready, reserve an edit on it, then run the release merge workflow for its reviewed commit"}
	default:
		return []string{"the release notes pull request is merged: " + p.Pull + "; run the publish workflow for its merge commit"}
	}
}

func Publish(in inputs) (Plan, error) {
	r, err := ParseRelease("", in.version)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Command: "publish", Kind: r.Kind, Version: r.Version, Tag: r.Tag, Branch: r.Branch, Notes: r.Notes, Commit: in.sha}
	if in.stage != "facts" && in.stage != "gate" {
		return p, fmt.Errorf("-stage must be facts or gate, not %q", in.stage)
	}
	g := Git{Dir: in.gitDir}
	if err := onMain(g, in.sha, in.mainRef); err != nil {
		return p, err
	}
	pulls, err := readPulls(in, r)
	if err != nil {
		return p, err
	}
	pr, err := MergedNotesPull(pulls, r, in.sha)
	if err != nil {
		return p, err
	}
	p.Pull = pr.URL
	if p.Review, err = readReviewEvidence(in, pr); err != nil {
		return p, err
	}
	if p.Merger, err = readMerger(in, g, pr, r); err != nil {
		return p, err
	}
	parents, err := g.Parents(in.sha)
	if err != nil {
		return p, err
	}
	switch {
	case len(parents) == 1:
		return p, fmt.Errorf("pull request #%d was squashed or rebased into %s; publish needs a merge commit of the reviewed commit. Revert the notes on main, prepare the release again and merge with a merge commit", pr.Number, in.sha)
	case len(parents) != 2 || parents[1] != pr.HeadRefOID:
		return p, fmt.Errorf("%s does not merge the reviewed commit %s of pull request #%d", in.sha, pr.HeadRefOID, pr.Number)
	}
	p.Cutoff = parents[0]
	if err := checkLinearNotes(g, parents[0], parents[1]); err != nil {
		return p, fmt.Errorf("pull request #%d: %w; the tag would hold changes the notes do not describe. Revert the notes on main and prepare the release again", pr.Number, err)
	}
	changes, err := g.Changes(parents[0], in.sha)
	if err != nil {
		return p, err
	}
	if err := CheckNotesChanges(r, changes); err != nil {
		return p, err
	}
	text, err := g.Show(in.sha, r.Notes)
	if err != nil {
		return p, err
	}
	if err := CheckNotesHeading(r, text); err != nil {
		return p, err
	}
	if p.Evidence, err = readEvidence(in, in.sha); err != nil {
		return p, err
	}
	if p.Evidence == "" {
		p.Evidence = "no CI push run of " + in.sha
	}
	tags, err := ReadTags(in.tags)
	if err != nil {
		return p, err
	}
	if p.Action, err = TagAction(r, tags, in.sha); err != nil {
		return p, err
	}
	if p.Release, err = releaseState(in.releases, r, p.Action); err != nil {
		return p, err
	}
	p.Lifecycle, p.CI = "pending", "pending"
	if in.stage == "gate" {
		if in.ci != "success" {
			return p, fmt.Errorf("CI at %s concluded %q, not success; a release needs the full CI suite at its commit", in.sha, in.ci)
		}
		p.CI = "pass"
		if err := CheckLifecycle(r, in.sha, in.lifecycle, in.lifecycleVersion, in.lifecycleSHA); err != nil {
			return p, err
		}
		p.Lifecycle = "pass"
	}
	p.Steps = publishSteps(p)
	return p, nil
}

func checkLinearNotes(g Git, base, head string) error {
	ok, err := g.IsAncestor(base, head)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("main moved past the start of the notes branch while it was open; the branch does not contain %s", base)
	}
	commits, err := g.output("rev-list", "--parents", base+".."+head)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(strings.TrimSpace(commits), "\n") {
		if fields := strings.Fields(line); len(fields) != 2 {
			return fmt.Errorf("the notes branch contains the merge commit %s; a notes branch is a line of commits without merges", fields[0])
		}
	}
	return nil
}

func readMerger(in inputs, g Git, pr Pull, r Release) (string, error) {
	message, err := g.output("log", "-1", "--format=%B", "--end-of-options", in.sha)
	if err != nil {
		return "", err
	}
	if pr.MergedBy.actionsBot() {
		attempts, err := readFile("merge-runs", in.mergeRuns)
		if err != nil {
			return "", err
		}
		jobs, err := readFile("merge-jobs", in.mergeJobs)
		if err != nil {
			return "", err
		}
		return CheckMerger(pr, r, in.repo, message, attempts, jobs)
	}
	return CheckMerger(pr, r, in.repo, message, nil, nil)
}

func Merge(in inputs) (Plan, error) {
	r, err := ParseRelease("", in.version)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Command: "merge", Kind: r.Kind, Version: r.Version, Tag: r.Tag, Branch: r.Branch, Notes: r.Notes, Commit: in.head}
	if !fullSHA.MatchString(in.head) {
		return p, fmt.Errorf("head %q is not a full lowercase SHA", in.head)
	}
	g := Git{Dir: in.gitDir}
	base, err := g.output("rev-parse", "--verify", "--end-of-options", in.mainRef+"^{commit}")
	if err != nil {
		return p, err
	}
	p.Cutoff = strings.TrimSpace(base)
	tags, err := ReadTags(in.tags)
	if err != nil {
		return p, err
	}
	if t, ok := FindTag(tags, r.Tag); ok {
		return p, fmt.Errorf("%s is already tagged at %s; there is nothing to merge", r.Tag, t.Commit)
	}
	if err := CheckSequence(r, tags); err != nil {
		return p, err
	}
	pulls, err := readPulls(in, r)
	if err != nil {
		return p, err
	}
	pr, merged, err := OpenNotesPull(pulls, r, in.head)
	if err != nil {
		return p, err
	}
	p.Pull, p.Number = pr.URL, pr.Number
	if merged {
		p.Action = "merged"
		p.Steps = []string{"pull request #" + strconv.Itoa(pr.Number) + " is merged; run the publish workflow for its merge commit"}
		return p, nil
	}
	if err := checkLinearNotes(g, p.Cutoff, in.head); err != nil {
		return p, fmt.Errorf("pull request #%d: %w; merging it would release changes the notes do not describe. Nothing was merged: close it, delete %s and prepare the release again with a new cutoff", pr.Number, err, r.Branch)
	}
	changes, err := g.Changes(p.Cutoff, in.head)
	if err != nil {
		return p, err
	}
	if err := CheckNotesChanges(r, changes); err != nil {
		return p, err
	}
	text, err := g.Show(in.head, r.Notes)
	if err != nil {
		return p, err
	}
	if err := CheckNotesHeading(r, text); err != nil {
		return p, err
	}
	if p.Review, err = readReviewEvidence(in, pr); err != nil {
		return p, err
	}
	runs, err := readFile("runs", in.runs)
	if err != nil {
		return p, err
	}
	if p.Evidence, err = PullRequestCI(runs, in.head, in.repo, r.Branch); err != nil {
		return p, err
	}
	checks, err := readFile("checks", in.checks)
	if err != nil {
		return p, err
	}
	statuses, err := readFile("statuses", in.statuses)
	if err != nil {
		return p, err
	}
	n, err := CheckCommitChecks(in.head, checks, statuses)
	if err != nil {
		return p, err
	}
	p.Checks = fmt.Sprintf("%d checks on %s completed without failure", n, in.head)
	claim, err := readFile("claim", in.claim)
	if err != nil {
		return p, err
	}
	if p.Claim, err = CheckClaim(claim, pullItem, pr.Number, in.lease, in.ownerID, in.live); err != nil {
		return p, err
	}
	p.Updated = pr.UpdatedAt
	p.Action = "merge"
	p.Steps = []string{
		fmt.Sprintf("merge pull request #%d at %s with a merge commit, only while main is still at %s, the pull request is unchanged since this plan and the edit reservation is active", pr.Number, in.head, p.Cutoff),
		"run the publish workflow for the merge commit; it runs CI and the lifecycle check at that commit before tagging",
	}
	return p, nil
}

func readReviewEvidence(in inputs, pr Pull) (string, error) {
	if in.comments == "" || in.threads == "" {
		return "", errors.New("-comments and -threads are required")
	}
	comments, err := os.ReadFile(in.comments)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(in.threads)
	if err != nil {
		return "", err
	}
	var threads ReviewThreads
	if err := json.Unmarshal(data, &threads); err != nil {
		return "", fmt.Errorf("read %s: %w", in.threads, err)
	}
	return CheckReviewEvidence(pr, comments, threads)
}

func releaseState(path string, r Release, tagAction string) (string, error) {
	lines, err := ReadLines(path)
	if err != nil {
		return "", fmt.Errorf("-releases: %w", err)
	}
	for _, l := range lines {
		fields := strings.Fields(l)
		if len(fields) != 2 || fields[0] != r.Tag {
			continue
		}
		switch {
		case fields[1] == "draft":
			return "", fmt.Errorf("a draft release exists for %s; inspect it before publishing", r.Tag)
		case tagAction == "create":
			return "", fmt.Errorf("a release exists for %s without its tag", r.Tag)
		default:
			return "published", nil
		}
	}
	return "publish", nil
}

func CheckLifecycle(r Release, sha, result, version, built string) error {
	switch {
	case result != "pass":
		return fmt.Errorf("lifecycle check result is %q, not pass; a release needs a complete passing check", result)
	case version != r.Version:
		return fmt.Errorf("lifecycle check built version %q, not %s", version, r.Version)
	case built != sha:
		return fmt.Errorf("lifecycle check built commit %q, not %s", built, sha)
	}
	return nil
}

func publishSteps(p Plan) []string {
	var steps []string
	if p.Lifecycle == "pending" {
		steps = append(steps, "run CI on "+p.Commit+" and the lifecycle check on it built as "+p.Version+"; only passing checks continue")
	}
	if p.Action == "create" {
		steps = append(steps, "create tag "+p.Tag+" at "+p.Commit)
	} else {
		steps = append(steps, "tag "+p.Tag+" already points at "+p.Commit+"; keep it")
	}
	if p.Release == "publish" {
		steps = append(steps, "build and publish "+p.Tag+" with the release workflow")
	} else {
		steps = append(steps, "release "+p.Tag+" is already published; skip publication")
	}
	return append(steps, "plan the issue and milestone update for review; the Release update workflow applies it")
}

func PullBody(p Plan) string {
	return fmt.Sprintf("Release notes for %s, assembled from the unreleased fragments at the cutoff %s.\n\n"+
		"- Cutoff CI: %s\n- Notes: `%s`\n\n"+
		"Review and edit the notes on this branch in plain commits, without merging main into it. After the review, the repository owner "+
		"marks it ready, reserves an edit on it and runs the release merge workflow for the reviewed commit, or merges it by hand with a merge commit while main is still at the cutoff: "+
		"publish refuses a squash or rebase merge, and a merge that brings in changes these notes do not describe. Merging does not tag or publish anything; "+
		"the publish workflow tags the merge commit after its checks pass.\n", p.Version, p.Cutoff, p.Evidence, p.Notes)
}

func (p Plan) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Release %s: %s plan\n\n| | |\n| --- | --- |\n", p.Version, p.Command)
	row := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "| %s | %s |\n", k, v)
		}
	}
	row("Kind", p.Kind)
	row("Tag", "`"+p.Tag+"`")
	row("Cutoff", p.Cutoff)
	row("Commit", p.Commit)
	row("Notes", "`"+p.Notes+"`")
	row("Branch", "`"+p.Branch+"`")
	row("CI evidence", p.Evidence)
	row("Pull request", p.Pull)
	row("Review", p.Review)
	row("Checks", p.Checks)
	if p.Action == "merge" {
		reservation := "none; a live merge needs the lease of an active edit reservation"
		if p.Claim != nil {
			reservation = "edit lease " + p.Claim.Lease + " until " + p.Claim.Expires
		}
		row("Reservation", reservation)
	}
	row("Merged", p.Merger)
	row("CI in this run", p.CI)
	row("Lifecycle check", p.Lifecycle)
	row("Action", p.Action)
	b.WriteString("\nSteps:\n\n")
	for _, s := range p.Steps {
		fmt.Fprintf(&b, "1. %s\n", s)
	}
	return b.String()
}
