package taba

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"taba.sh/taba/internal/forgecli"
	"taba.sh/taba/internal/gitref"
	"taba.sh/taba/internal/prompts"
)

type NewOptions struct {
	RepoBases  map[string]string
	BaseReason string
	Slug       string
	Repos      []string
	Issue      string
	Tracker    string
	PR         string
	Branch     string
	// Review makes a PR collection review-only: pushing from the PR worktree
	// is disabled and the author's review steps refuse to run.
	Review    bool
	Bootstrap string `json:"-"`
	// Progress, when set, receives a short name for each slow step as it
	// starts, for a terminal's progress line. An empty name means a hook or
	// a warning may write to the terminal now: hide the line until the next
	// named step. It never changes the result.
	Progress func(step string) `json:"-"`
}

type NewResult struct {
	Collection     string   `json:"collection"`
	IntendedBranch string   `json:"intended_branch"`
	LocalBranch    string   `json:"local_branch,omitempty"`
	PushRemote     string   `json:"push_remote,omitempty"`
	Repositories   []string `json:"repositories"`
	Source         string   `json:"source"`
	Review         bool     `json:"review,omitempty"`
	Delivered      string   `json:"delivered,omitempty"`
}

var collectionNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
var githubSlugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)

func (c *Context) NewCollection(opt NewOptions) (NewResult, error) {
	result := NewResult{}
	if err := validateNewBaseInputs(opt); err != nil {
		return result, err
	}
	if _, err := c.ValidateControlRoot(); err != nil {
		return result, err
	}
	c = c.withProgress(opt.Progress)
	if c.AdHoc {
		if opt.Review {
			return result, fmt.Errorf("review mode needs a harness collection")
		}
		return c.newAdHoc(opt)
	}
	// Record the owners this creation fetches on a private copy, so the
	// caller's context and any later command keep fetching normally.
	scoped := *c
	scoped.ownerFetches = &ownerFetches{}
	c = &scoped
	if (opt.Issue != "" && opt.Tracker != "") || (opt.PR != "" && (opt.Issue != "" || opt.Tracker != "")) {
		return result, fmt.Errorf("choose one source: issue, tracker, or PR")
	}
	if opt.Review && opt.PR == "" {
		return result, fmt.Errorf("review mode needs a PR: --pr <repo>#<number>")
	}
	if opt.PR != "" && opt.Branch != "" {
		return result, fmt.Errorf("--branch cannot override a PR head branch")
	}
	harnessRepo, err := c.HarnessRepoName()
	if err != nil {
		return result, err
	}
	primary, primaryBranch, prID, prHead, prRemote, prTitle, prWebURL := "", opt.Branch, "", "", "", "", ""
	if opt.PR != "" {
		parts := strings.Split(opt.PR, "#")
		if len(parts) != 2 || !prNumber.MatchString(parts[1]) {
			return result, fmt.Errorf("--pr expects <repo>#<number>")
		}
		repo, err := c.Repository(parts[0])
		if err != nil {
			return result, err
		}
		if c.harnessProvisioned && repo.Name == harnessRepo {
			return result, fmt.Errorf("a harness PR collection is created from a collection, not from the project root")
		}
		url := prURL(repo.Remote, parts[1])
		if !strings.HasPrefix(url, "https://github.com/") {
			return result, fmt.Errorf("PR collection requires a GitHub repository remote")
		}
		slug := strings.TrimSuffix(strings.TrimPrefix(url, "https://github.com/"), "/pull/"+parts[1])
		c.reportProgress("reading pull request " + opt.PR)
		output, err := forgecli.Command("gh", "pr", "view", parts[1], "--repo", slug, "--json", "headRefName,headRefOid,headRepository,isCrossRepository,title").Output()
		if err != nil {
			return result, fmt.Errorf("resolve PR head: %w", err)
		}
		var details struct {
			HeadRefName    string `json:"headRefName"`
			HeadRefOID     string `json:"headRefOid"`
			HeadRepository struct {
				NameWithOwner string `json:"nameWithOwner"`
			} `json:"headRepository"`
			IsCrossRepository bool   `json:"isCrossRepository"`
			Title             string `json:"title"`
		}
		if err := json.Unmarshal(output, &details); err != nil || details.HeadRefName == "" || details.HeadRefOID == "" {
			return result, fmt.Errorf("could not read PR head for %s", opt.PR)
		}
		result.Collection = parts[0] + "-pr" + parts[1]
		result.IntendedBranch = details.HeadRefName
		result.Source = fmt.Sprintf("Review wtc for %s#%s.", slug, parts[1])
		if opt.Review {
			result.Source = fmt.Sprintf("Review-only wtc for %s#%s: review someone else's PR without writing to it.", slug, parts[1])
		}
		primary, primaryBranch, prID, prHead = repo.Name, details.HeadRefName, parts[1], details.HeadRefOID
		prTitle, prWebURL = details.Title, url
		if details.IsCrossRepository {
			if !githubSlugPattern.MatchString(details.HeadRepository.NameWithOwner) {
				return result, fmt.Errorf("PR head repository is unavailable")
			}
			prRemote = "https://github.com/" + details.HeadRepository.NameWithOwner + ".git"
		}
	} else if opt.Issue != "" {
		if !collectionNamePattern.MatchString(opt.Issue) || !collectionNamePattern.MatchString(opt.Slug) {
			return result, fmt.Errorf("invalid issue ID or collection slug")
		}
		prefix := strings.SplitN(opt.Issue, "-", 2)[0] + "-"
		for _, repo := range c.Registry.Repos {
			if repo.IssuesPrefix == prefix {
				primary = repo.Name
				break
			}
		}
		if primary == "" {
			return result, fmt.Errorf("no repository owns issue prefix %q", prefix)
		}
		result.Collection = opt.Issue + "-" + opt.Slug
		result.IntendedBranch = result.Collection
		result.Source = fmt.Sprintf("Issue wtc for `%s` (repo: %s).", opt.Issue, primary)
	} else if opt.Tracker != "" {
		if !collectionNamePattern.MatchString(opt.Tracker) || !collectionNamePattern.MatchString(opt.Slug) {
			return result, fmt.Errorf("invalid tracker key or collection slug")
		}
		result.Collection = strings.ToLower(opt.Tracker) + "-" + opt.Slug
		result.IntendedBranch = result.Collection
		result.Source = fmt.Sprintf("Tracker wtc for %s — create the linking issue (frontmatter `tracker: %s`) when consuming this note.", opt.Tracker, opt.Tracker)
	} else {
		if !collectionNamePattern.MatchString(opt.Slug) {
			return result, fmt.Errorf("invalid collection slug %q", opt.Slug)
		}
		result.Collection = opt.Slug
		result.IntendedBranch = opt.Slug
	}
	if opt.Branch != "" {
		if _, err := gitOutput("check-ref-format", "--branch", opt.Branch); err != nil {
			return result, fmt.Errorf("invalid explicit branch: %w", err)
		}
		result.IntendedBranch = opt.Branch
	}
	if !collectionNamePattern.MatchString(result.Collection) {
		return result, fmt.Errorf("invalid collection name %q", result.Collection)
	}
	result.Repositories = []string{}
	if harnessRepo != "" {
		result.Repositories = append(result.Repositories, harnessRepo)
	}
	if primary != "" && primary != harnessRepo {
		result.Repositories = append(result.Repositories, primary)
	}
	for _, name := range opt.Repos {
		if name == "harness" || (harnessRepo != "" && name == harnessRepo) {
			continue
		}
		repo, err := c.Repository(name)
		if err != nil {
			return result, err
		}
		name = repo.Name // new collections use the current name
		found := false
		for _, existing := range result.Repositories {
			found = found || existing == name
		}
		if !found {
			result.Repositories = append(result.Repositories, name)
		}
	}
	result.Collection = filepath.Join(c.Workspace, result.Collection)
	if c.harnessProvisioned {
		if !sameCanonicalPath(result.Collection, c.Collection) {
			return result, fmt.Errorf("collection name changed during root creation")
		}
	} else if _, err := os.Lstat(result.Collection); err == nil {
		return result, fmt.Errorf("collection already exists: %s", result.Collection)
	} else if !os.IsNotExist(err) {
		return result, err
	}
	if opt.Review {
		// Refused here, before any folder or checkout exists.
		repo, err := c.Repository(primary)
		if err != nil {
			return result, err
		}
		c.reportProgress("fetching " + repo.Name)
		bare, err := c.ensureBare(repo)
		if err != nil {
			return result, err
		}
		if err := refuseReviewPushURL(bare); err != nil {
			return result, err
		}
	}
	if err := c.validateNewBases(opt, result.Repositories); err != nil {
		return result, err
	}
	values := map[string]string{"collection": result.Collection, "source": result.Source, "branch": result.IntendedBranch}
	c.reportProgress("running the new.pre hook")
	if err := c.RunHook("new.pre", values); err != nil {
		return result, err
	}
	if !c.harnessProvisioned {
		if err := os.Mkdir(result.Collection, 0755); err != nil {
			return result, err
		}
		if c.LocalProject() {
			// A sibling of a local project's member belongs to the same
			// project: its descriptor is what makes it a member.
			if err := writeCollectionDescriptor(result.Collection, c.Project.Root); err != nil {
				return result, err
			}
		}
	}
	if err := c.writeNewBases(opt, result.Collection); err != nil {
		return result, err
	}
	// Keep the chosen creation registry throughout bootstrap: a freshly checked
	// out harness may predate a rename already visible in the invoking registry.
	// The receiver's local base file remains the only override input.
	creating := *c
	creating.Collection = result.Collection
	// Fetch the independent existing owners concurrently. The checkouts below
	// stay in order and skip any owner this creation already fetched from its
	// current origin.
	c.reportProgress("fetching repositories")
	c.prefetchOwners(result.Repositories)
	// Preserve the shell command's ordering: harness first, then the primary
	// issue/PR repository, then explicit siblings.
	for _, name := range result.Repositories {
		directory, branch := name, opt.Branch
		if name == harnessRepo {
			if c.harnessProvisioned {
				continue // Checked out at the project source before creation.
			}
			directory = "harness"
		}
		if name == primary {
			branch = primaryBranch
		}
		c.reportProgress("checking out " + directory)
		if name == primary && prID != "" {
			var checkout PRWorktreeCheckout
			checkout, err = c.AddPRWorktree(name, directory, result.Collection, branch, prID, prHead, prRemote)
			if err == nil {
				result.LocalBranch, result.PushRemote = checkout.LocalBranch, checkout.PushRemote
			}
			if err == nil && opt.Review {
				// The marker comes first: should the lock fail, the partial
				// collection is still review-only, and catch-up leaves it alone.
				if err = writeReviewMode(result.Collection, ReviewMode{Repo: primary, Dir: directory, Branch: checkout.LocalBranch, PR: prID, URL: prWebURL, Heads: []string{prHead}}); err == nil {
					err = lockReviewPush(result.Collection, filepath.Join(result.Collection, directory))
				}
				result.Review = err == nil
			}
		} else {
			err = creating.AddWorktree(name, directory, result.Collection, branch)
		}
		if err != nil {
			return result, fmt.Errorf("add %s: %w (partial collection at %s)", name, err, result.Collection)
		}
	}
	target, err := OpenCollection(result.Collection)
	if err != nil {
		return result, err
	}
	target.progress = c.progress
	// New explicit intent must also be meaningful to the completed receiver.
	for selector, ref := range opt.RepoBases {
		name := selector
		if name == "harness" {
			name = harnessRepo
		}
		repo, _ := baseRepository(c.Registry, name) // validated before creation
		base, err := target.RepositoryBase(repo.Name)
		if err != nil {
			return result, fmt.Errorf("receiving registry cannot resolve requested base: %w (partial collection at %s)", err, result.Collection)
		}
		expected, _ := normalizeRepoBase(ref)
		if base.Source != "collection" || base.EffectiveRef != expected {
			return result, fmt.Errorf("receiving registry does not apply requested base for %q (partial collection at %s)", repo.Name, result.Collection)
		}
	}

	paths := make([]string, 0, len(result.Repositories))
	for _, name := range result.Repositories {
		if name == harnessRepo {
			paths = append(paths, filepath.Join(result.Collection, "harness"))
		} else {
			paths = append(paths, filepath.Join(result.Collection, name))
		}
	}
	var refused *SecretRefusalError
	if err := deferSecretRefusal(target.prepareCollection(paths), &refused); err != nil {
		return result, JoinSecretRefusal(err, refused)
	}
	ctx := target.Prompts()
	var branchNote prompts.Text
	switch {
	case opt.Review:
		branchNote, err = prompts.Render(ctx, "launch.branch-review", map[string]string{"primary_dir": primaryDir(primary, harnessRepo)})
	case opt.PR != "":
		push := "git -C " + shellQuote(primaryDir(primary, harnessRepo)) + " push " + shellQuote(result.PushRemote) + " " + shellQuote("HEAD:"+gitref.LocalBranch(result.IntendedBranch).String())
		branchNote, err = prompts.Render(ctx, "launch.branch-pr", map[string]string{"push_command": push})
	case opt.Branch != "":
		branchNote, err = prompts.Render(ctx, "launch.branch-explicit", nil)
	default:
		branchNote, err = prompts.Render(ctx, "launch.branch-detached", map[string]string{"branch": result.IntendedBranch})
	}
	if err != nil {
		return result, errors.Join(fmt.Errorf("%w (partial collection at %s without HANDOFF.md)", err, result.Collection), refusalError(refused))
	}
	handoff, err := prompts.Render(ctx, "launch.handoff", map[string]string{"collection": filepath.Base(result.Collection), "goal": defaultSource(result.Source), "branch_note": branchNote.String()})
	if err != nil {
		return result, errors.Join(fmt.Errorf("%w (partial collection at %s without HANDOFF.md)", err, result.Collection), refusalError(refused))
	}
	if err := writeLaunchNote(result.Collection, handoff); err != nil {
		return result, errors.Join(err, refusalError(refused))
	}
	if prID != "" {
		target.reportProgress("recording pull request " + opt.PR)
		if _, err := target.EnlistPR(PRRecord{Repo: primary, Number: prID, Branch: result.LocalBranch, URL: prWebURL, Title: prTitle}); err != nil {
			return result, errors.Join(err, refusalError(refused))
		}
	}
	c.reportProgress("running the new.post hook")
	if err := c.RunHook("new.post", values); err != nil {
		return result, errors.Join(err, refusalError(refused))
	}
	return result, refusalError(refused)
}

func primaryDir(primary, harnessRepo string) string {
	if primary == harnessRepo {
		return "harness"
	}
	return primary
}

func defaultSource(source string) string {
	if source == "" {
		return "(fill in — what this wtc exists for)"
	}
	return source
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

// prepareCollection runs the setup every new collection gets once its
// worktrees exist: environment, secrets links, skills with the scope seed,
// MCP configuration and the init hook of each worktree in paths. Each step is
// idempotent, so a setup that stopped part way can run it again.
func (c *Context) prepareCollection(paths []string) error {
	// Resolve the target permission independently of the creating collection.
	if _, err := c.ValidateControlRoot(); err != nil {
		return err
	}
	if err := c.ValidateEnvSupport(); err != nil {
		return err
	}
	c.reportProgress("writing the collection environment")
	if err := c.RunHook("env.pre", nil); err != nil {
		return err
	}
	c.reportProgress("writing the collection environment")
	env, err := c.RenderEnv()
	if err != nil {
		return err
	}
	if err := c.WriteEnv(env); err != nil {
		return err
	}
	if err := c.EnsureEnvSupport(); err != nil {
		return err
	}
	if err := c.TrustMise(); err != nil {
		return err
	}
	if err := c.RunHook("env.post", nil); err != nil {
		return err
	}
	c.reportProgress("linking secrets")
	if err := c.RunHook("secrets.link.pre", nil); err != nil {
		return err
	}
	dirs := make([]string, 0, len(paths))
	for _, path := range paths {
		dirs = append(dirs, filepath.Base(path))
	}
	if err := c.markInitPending(dirs); err != nil {
		return err
	}
	c.reportProgress("linking secrets")
	var refused *SecretRefusalError
	_, linkErr := c.LinkSecrets(SecretLinkOptions{})
	if err := deferSecretRefusal(linkErr, &refused); err != nil {
		return JoinSecretRefusal(err, refused)
	}
	if err := c.RunHook("secrets.link.post", nil); err != nil {
		return errors.Join(err, refusalError(refused))
	}
	c.reportProgress("rendering skills")
	if _, err := c.RenderSkillsWithHooks(SkillRenderOptions{SeedScope: true}); err != nil {
		return errors.Join(err, refusalError(refused))
	}
	if _, err := os.Stat(filepath.Join(c.Harness, ".mcp-servers.yml")); err == nil {
		c.reportProgress("rendering MCP configuration")
		outputs, err := c.RenderMCP()
		if err != nil {
			return errors.Join(err, refusalError(refused))
		}
		if _, err := c.WriteMCP(outputs, false); err != nil {
			return errors.Join(err, refusalError(refused))
		}
	} else if !os.IsNotExist(err) {
		return errors.Join(err, refusalError(refused))
	}
	sort.Strings(paths)
	for _, path := range paths {
		c.reportProgress("running init in " + filepath.Base(path))
		_ = c.runRepoInit(path)
	}
	c.reportProgress("resolving the agent toolchain")
	_, _ = c.AgentToolchainPath(true) // A bare agent shell can fill this later.
	return refusalError(refused)
}
