package wtc

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/prompts"
)

type HostedReviewReport struct {
	Provider string `json:"provider"`
	State    string `json:"state"`
	Head     string `json:"head,omitempty"`
	URL      string `json:"url,omitempty"`
	Body     string `json:"body,omitempty"`
}

type HostedReviewFinding struct {
	Provider string `json:"provider"`
	Thread   string `json:"thread"`
	File     string `json:"file"`
	Line     *int   `json:"line"`
	Outdated bool   `json:"outdated"`
	Head     string `json:"head"`
	URL      string `json:"url"`
	Body     string `json:"body"`
}

type ReviewActivity struct {
	Head     string                `json:"head"`
	Reports  []HostedReviewReport  `json:"reports"`
	Findings []HostedReviewFinding `json:"findings"`
	Waiting  []string              `json:"waiting"`
}

func hostedReviewProvider(login string) string {
	switch strings.ToLower(login) {
	case "copilot-pull-request-reviewer", "copilot-pull-request-reviewer[bot]", "github-copilot[bot]":
		return "Copilot"
	case "cursor", "cursor[bot]", "bugbot", "bugbot[bot]":
		return "Cursor"
	}
	return ""
}

func hostedReviewCheck(name string) string {
	name = strings.ToLower(name)
	if strings.Contains(name, "copilot") {
		return "Copilot"
	}
	if strings.Contains(name, "bugbot") || strings.Contains(name, "cursor") {
		return "Cursor"
	}
	return ""
}

type hostedActivityCheck struct{ Name, Status, Conclusion, State string }

type hostedActivityPR struct {
	Head     string `json:"headRefOid"`
	Requests []struct {
		Login string `json:"login"`
	} `json:"reviewRequests"`
	Checks []hostedActivityCheck `json:"statusCheckRollup"`
}

var hostedReviewFailure = regexp.MustCompile(`(?i)unable to review|failed to review|review failed|review limit|usage limit|rate limit|quota.{0,50}(exhausted|exceeded)|budget.{0,50}(exhausted|exceeded)|insufficient.{0,30}credits`)

const hostedThreadsQuery = `query($owner:String!,$repo:String!,$number:Int!,$endCursor:String){repository(owner:$owner,name:$repo){pullRequest(number:$number){headRefOid reviewThreads(first:100,after:$endCursor){pageInfo{hasNextPage endCursor} nodes{id isResolved isOutdated path line comments(first:1){nodes{body url author{login} originalCommit{oid}}}}}}}}`

// Hosted evidence never substitutes for the independent local gate. All open
// bot threads are kept, including outdated ones and ones predating our summary.
func (c *Context) GetReviewActivity(repo, number string) (ReviewActivity, error) {
	worktree, slug, forge, err := c.ReviewRepo(repo)
	if err != nil {
		return ReviewActivity{}, err
	}
	if number == "" {
		number, err = c.EnlistedReviewPR(repo)
	}
	if err != nil {
		return ReviewActivity{}, err
	}
	if !prNumber.MatchString(number) {
		return ReviewActivity{}, fmt.Errorf("review activity needs a PR number")
	}
	if forge != "github" {
		return ReviewActivity{}, fmt.Errorf("hosted review activity currently supports GitHub")
	}
	meta, err := reviewForgeCommand(worktree, "gh", []string{"pr", "view", number, "--repo", slug, "--json", "headRefOid,reviewRequests,statusCheckRollup"}, nil)
	if err != nil {
		return ReviewActivity{}, err
	}
	var pr hostedActivityPR
	if err := json.Unmarshal(meta, &pr); err != nil {
		return ReviewActivity{}, err
	}
	if !validCheckHead(pr.Head) {
		return ReviewActivity{}, fmt.Errorf("hosted activity has no full PR head")
	}
	// Rollups can omit hosted checks. Fetch the observed commit, never a moving
	// branch name; the final thread pages verify that the PR still has this head.
	checks, err := reviewForgeCommand(worktree, "gh", []string{"api", fmt.Sprintf("repos/%s/commits/%s/check-runs?per_page=100", slug, pr.Head), "--paginate", "--slurp"}, nil)
	if err != nil {
		return ReviewActivity{}, fmt.Errorf("hosted review check-runs unavailable: %w", err)
	}
	reviews, err := reviewForgeCommand(worktree, "gh", []string{"api", fmt.Sprintf("repos/%s/pulls/%s/reviews?per_page=100", slug, number), "--paginate", "--slurp"}, nil)
	if err != nil {
		return ReviewActivity{}, err
	}
	owner, name, _ := strings.Cut(slug, "/")
	threads, err := reviewForgeCommand(worktree, "gh", []string{"api", "graphql", "-f", "query=" + hostedThreadsQuery, "-f", "owner=" + owner, "-f", "repo=" + name, "-F", "number=" + number, "--paginate", "--slurp"}, nil)
	if err != nil {
		return ReviewActivity{}, err
	}
	return parseReviewActivity(meta, reviews, threads, checks)
}

// Reject missing or partial REST evidence rather than mistaking it for no work.
func parseHostedActivityChecks(raw []byte, head string) ([]hostedActivityCheck, error) {
	var pages []struct {
		Total *int `json:"total_count"`
		Runs  []struct {
			Name, Status, Conclusion string
			Head                     string `json:"head_sha"`
		} `json:"check_runs"`
	}
	if err := json.Unmarshal(raw, &pages); err != nil {
		return nil, fmt.Errorf("hosted review check-runs: %w", err)
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("hosted review check-runs unavailable")
	}
	checks := []hostedActivityCheck{}
	total := -1
	for _, page := range pages {
		if page.Total == nil || *page.Total < 0 || page.Runs == nil {
			return nil, fmt.Errorf("hosted review check-runs unavailable")
		}
		if total != -1 && *page.Total != total {
			return nil, fmt.Errorf("hosted review check-runs changed while reading; retry")
		}
		total = *page.Total
		for _, run := range page.Runs {
			if run.Head != head {
				return nil, fmt.Errorf("hosted review check-run does not match PR head")
			}
			if run.Name == "" || run.Status == "" {
				return nil, fmt.Errorf("hosted review check-run is incomplete")
			}
			checks = append(checks, hostedActivityCheck{Name: run.Name, Status: run.Status, Conclusion: run.Conclusion})
		}
	}
	if len(checks) != total {
		return nil, fmt.Errorf("hosted review check-runs were truncated or changed; retry")
	}
	return checks, nil
}

func parseReviewActivity(meta, reviews, threads, checkRuns []byte) (ReviewActivity, error) {
	var pr hostedActivityPR
	if err := json.Unmarshal(meta, &pr); err != nil {
		return ReviewActivity{}, err
	}
	if !validCheckHead(pr.Head) {
		return ReviewActivity{}, fmt.Errorf("hosted activity has no full PR head")
	}
	checks, err := parseHostedActivityChecks(checkRuns, pr.Head)
	if err != nil {
		return ReviewActivity{}, err
	}
	pr.Checks = append(pr.Checks, checks...)
	activity := ReviewActivity{Head: pr.Head, Reports: []HostedReviewReport{}, Findings: []HostedReviewFinding{}, Waiting: []string{}}
	latest := map[string]HostedReviewReport{}
	var reviewPages [][]struct {
		User        struct{ Login string } `json:"user"`
		State, Body string
		Head        string `json:"commit_id"`
		URL         string `json:"html_url"`
	}
	if err := json.Unmarshal(reviews, &reviewPages); err != nil {
		return activity, err
	}
	for _, page := range reviewPages {
		for _, review := range page {
			provider := hostedReviewProvider(review.User.Login)
			if provider == "" {
				continue
			}
			state := "reported"
			if review.Head != pr.Head {
				state = "stale"
			} else if review.State == "PENDING" {
				state = "waiting"
			} else if review.State == "DISMISSED" || hostedReviewFailure.MatchString(review.Body) {
				state = "unavailable"
			}
			latest[provider] = HostedReviewReport{Provider: provider, State: state, Head: review.Head, URL: review.URL, Body: review.Body}
		}
	}
	waiting := map[string]bool{}
	for _, request := range pr.Requests {
		if provider := hostedReviewProvider(request.Login); provider != "" {
			waiting[provider] = true
		}
	}
	for provider, report := range latest {
		if report.State == "waiting" {
			waiting[provider] = true
		}
		if report.State == "unavailable" {
			delete(waiting, provider)
		}
	}
	activeChecks := map[string]bool{}
	for _, check := range pr.Checks {
		check.Status = strings.ToUpper(check.Status)
		check.Conclusion = strings.ToUpper(check.Conclusion)
		check.State = strings.ToUpper(check.State)
		provider := hostedReviewCheck(check.Name)
		if provider == "" {
			continue
		}
		if check.Status != "COMPLETED" && check.Status != "" || check.State == "PENDING" || check.State == "EXPECTED" {
			activeChecks[provider] = true
		}
		if check.Conclusion == "FAILURE" || check.Conclusion == "TIMED_OUT" || check.Conclusion == "CANCELLED" || check.Conclusion == "ACTION_REQUIRED" || check.Conclusion == "STARTUP_FAILURE" || check.Conclusion == "STALE" || check.State == "ERROR" || check.State == "FAILURE" {
			latest[provider] = HostedReviewReport{Provider: provider, State: "unavailable", Head: pr.Head, Body: "Hosted review check did not complete successfully: " + check.Name}
		}
	}
	for provider, report := range latest {
		if report.State == "unavailable" {
			delete(waiting, provider)
		}
	}
	for provider := range activeChecks {
		waiting[provider] = true
	}
	for _, provider := range []string{"Copilot", "Cursor"} {
		report, ok := latest[provider]
		if !ok {
			report = HostedReviewReport{Provider: provider, State: "absent"}
		}
		if waiting[provider] {
			report.State = "waiting"
			activity.Waiting = append(activity.Waiting, provider)
		}
		activity.Reports = append(activity.Reports, report)
	}
	var threadPages []struct {
		Errors []json.RawMessage `json:"errors"`
		Data   struct {
			Repository struct {
				PR *struct {
					Head    string `json:"headRefOid"`
					Threads struct {
						PageInfo struct{ HasNextPage bool } `json:"pageInfo"`
						Nodes    []struct {
							ID, Path string
							Line     *int
							Resolved bool `json:"isResolved"`
							Outdated bool `json:"isOutdated"`
							Comments struct {
								Nodes []struct {
									Body, URL      string
									Author         struct{ Login string }
									OriginalCommit struct{ OID string }
								}
							}
						}
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			}
		}
	}
	if err := json.Unmarshal(threads, &threadPages); err != nil {
		return activity, err
	}
	if len(threadPages) == 0 {
		return activity, fmt.Errorf("hosted review threads unavailable")
	}
	for i, page := range threadPages {
		p := page.Data.Repository.PR
		if len(page.Errors) > 0 || p == nil {
			return activity, fmt.Errorf("hosted review thread query failed")
		}
		if p.Head != pr.Head {
			return activity, fmt.Errorf("PR head changed while reading hosted reviews; retry")
		}
		if i == len(threadPages)-1 && p.Threads.PageInfo.HasNextPage {
			return activity, fmt.Errorf("hosted review threads were truncated")
		}
		for _, thread := range p.Threads.Nodes {
			if thread.Resolved || len(thread.Comments.Nodes) == 0 {
				continue
			}
			comment := thread.Comments.Nodes[0]
			provider := hostedReviewProvider(comment.Author.Login)
			if provider == "" {
				continue
			}
			activity.Findings = append(activity.Findings, HostedReviewFinding{Provider: provider, Thread: thread.ID, File: thread.Path, Line: thread.Line, Outdated: thread.Outdated, Head: comment.OriginalCommit.OID, URL: comment.URL, Body: comment.Body})
		}
	}
	return activity, nil
}

func saveHostedReviewActivity(ctx prompts.Context, bundle string, activity ReviewActivity) error {
	if err := os.MkdirAll(filepath.Join(bundle, "prior"), 0755); err != nil {
		return err
	}
	var out strings.Builder
	header, err := prompts.Render(ctx, "review.prior-hosted", map[string]string{"head": activity.Head})
	if err != nil {
		return err
	}
	out.WriteString(header.String() + "\n")
	for _, report := range activity.Reports {
		text, err := prompts.Render(ctx, "review.prior-hosted-report", map[string]string{"provider": report.Provider, "state": report.State, "url": report.URL, "body": report.Body})
		if err != nil {
			return err
		}
		out.WriteString("\n" + text.String() + "\n")
	}
	for _, finding := range activity.Findings {
		text, err := prompts.Render(ctx, "review.prior-hosted-finding", map[string]string{"provider": finding.Provider, "file": finding.File, "url": finding.URL, "head": finding.Head, "outdated": strconv.FormatBool(finding.Outdated), "body": finding.Body})
		if err != nil {
			return err
		}
		out.WriteString("\n" + text.String() + "\n")
	}
	return os.WriteFile(filepath.Join(bundle, "prior", "hosted-reviews.md"), []byte(out.String()), 0644)
}

// Preflight runs before a progress comment or any agent launch. A deferred run
// is a scheduling decision, not a failed review.
func (c *Context) PrepareHostedReviewBundle(bundle string) error {
	data, err := os.ReadFile(filepath.Join(bundle, "manifest.json"))
	if err != nil {
		return err
	}
	var manifest ReviewManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	if len(manifest.HeadSHA) < 12 || manifest.Round < 1 || manifest.RepoDir == "" {
		return fmt.Errorf("incomplete review manifest")
	}
	worktree, slug, forge, err := c.ReviewRepo(manifest.Repo)
	if err != nil {
		return err
	}
	if manifest.RepoDir != worktree || manifest.Slug != slug || manifest.Forge != forge {
		return fmt.Errorf("bundle repository does not match this collection")
	}
	if manifest.PR == "" || manifest.Forge != "github" {
		return nil
	}
	if manifest.Local {
		fmt.Fprintf(os.Stderr, branding.Text("{{command}}: local bundle of %s: hosted review activity is not checked before the push\n"), manifest.HeadSHA[:7])
		return nil
	}
	activity, err := c.GetReviewActivity(manifest.Repo, manifest.PR)
	if err != nil {
		return fmt.Errorf("inspect hosted reviews: %w", err)
	}
	if activity.Head != manifest.HeadSHA {
		return fmt.Errorf("stale bundle: hosted activity is on another PR head")
	}
	if err := saveHostedReviewActivity(c.reviewPrompts(manifest), bundle, activity); err != nil {
		return err
	}
	if len(activity.Waiting) > 0 {
		return fmt.Errorf(branding.Text("hosted review is waiting for %s; inspect {{command}} review activity, let it finish, then re-run local review"), strings.Join(activity.Waiting, ", "))
	}
	if len(activity.Findings) > 0 {
		return fmt.Errorf("%d open hosted review threads; address or answer and resolve them before starting local review", len(activity.Findings))
	}
	return nil
}
