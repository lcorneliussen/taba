package wtc

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"taba.sh/taba/internal/gitref"
)

// prForgeHead is what a forge reports about one PR for enlistment: the head
// branch is authoritative, the URL and title fill omitted fields. State is
// OPEN, DRAFT or the forge's terminal state; automatic enlistment requires a
// live one.
type prForgeHead struct {
	Branch, URL, Title, State string
}

// enlistForgeLookup reads one PR's head from its forge. Tests replace it.
var enlistForgeLookup = enlistForgeLookupContext

func enlistForgeLookupContext(ctx context.Context, forge, slug, number string) (prForgeHead, error) {
	switch forge {
	case "github.com":
		raw, err := statusJSONContext(ctx, "gh", "pr", "view", number, "--repo", slug, "--json", "number,headRefName,url,title,state,isDraft")
		if err != nil {
			return prForgeHead{}, err
		}
		return enlistParseGitHub(raw, number)
	case "bitbucket.org":
		raw, err := bitbucketReadPR(ctx, slug, number)
		if err != nil {
			return prForgeHead{}, err
		}
		return enlistParseBitbucket(raw, number)
	}
	return prForgeHead{}, fmt.Errorf("unsupported forge")
}

func enlistParseGitHub(raw []byte, number string) (prForgeHead, error) {
	var p struct {
		Number      int    `json:"number"`
		HeadRefName string `json:"headRefName"`
		URL         string `json:"url"`
		Title       string `json:"title"`
		State       string `json:"state"`
		IsDraft     bool   `json:"isDraft"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return prForgeHead{}, err
	}
	if fmt.Sprint(p.Number) != number {
		return prForgeHead{}, fmt.Errorf("forge returned a different PR number")
	}
	return prForgeHead{Branch: p.HeadRefName, URL: p.URL, Title: p.Title, State: enlistForgeState(p.State, p.IsDraft)}, nil
}

func enlistParseBitbucket(raw []byte, number string) (prForgeHead, error) {
	var p struct {
		ID     int    `json:"id"`
		Title  string `json:"title"`
		State  string `json:"state"`
		Draft  bool   `json:"draft"`
		Source struct {
			Branch struct {
				Name string `json:"name"`
			} `json:"branch"`
		} `json:"source"`
		Links struct {
			HTML struct {
				Href string `json:"href"`
			} `json:"html"`
		} `json:"links"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return prForgeHead{}, err
	}
	if fmt.Sprint(p.ID) != number {
		return prForgeHead{}, fmt.Errorf("forge returned a different PR number")
	}
	return prForgeHead{Branch: p.Source.Branch.Name, URL: p.Links.HTML.Href, Title: p.Title, State: enlistForgeState(p.State, p.Draft)}, nil
}

// enlistForgeState names an open draft DRAFT and keeps any other state as the
// forge reported it, upper-cased; an absent state stays empty.
func enlistForgeState(state string, draft bool) string {
	state = strings.ToUpper(strings.TrimSpace(state))
	if state == "OPEN" && draft {
		return "DRAFT"
	}
	return state
}

// EnlistPRVerified enlists a PR after reading its head branch from the forge.
// An explicit branch that is neither the PR's head nor a local branch tracking
// it is refused. An omitted branch is the checked-out branch when that is or
// tracks the head, otherwise the forge's head; an omitted URL or title comes
// from the forge. When the forge cannot be read the PR is enlisted as EnlistPR
// would, and the returned warning says the entry is unverified.
func (c *Context) EnlistPRVerified(r PRRecord) (PRRecord, string, error) {
	r.Repo, r.Number = cleanPRField(r.Repo), cleanPRField(r.Number)
	r.Branch, r.URL, r.Title = cleanPRField(r.Branch), cleanPRField(r.URL), cleanPRField(r.Title)
	if err := ValidatePRIdentity(r.Repo, r.Number); err != nil {
		return r, "", err
	}
	repos := c.prRepositories(r.Repo)
	repo, err := repos.resolve(r.Repo)
	if err != nil {
		return r, "", err
	}
	dir := ""
	if repo != nil {
		dir = repo.dir()
	}
	unverified := func(reason string) (PRRecord, string, error) {
		enlisted, err := c.EnlistPR(r)
		return enlisted, fmt.Sprintf("%s#%s is enlisted unverified: %s", r.Repo, r.Number, reason), err
	}
	reference := r
	if reference.URL == "" {
		reference.URL = c.enlistedURL(repos, repo, r.Repo, r.Number)
	}
	slug, forge, err := c.statusReadOnlyPRForge(repos, reference)
	if err != nil || slug == "" || forge == "" {
		return unverified("its forge repository is not known")
	}
	head, err := enlistForgeLookup(c.resourceContext(), forge, slug, r.Number)
	head.Branch, head.URL, head.Title = cleanPRField(head.Branch), cleanPRField(head.URL), cleanPRField(head.Title)
	if err != nil || head.Branch == "" {
		return unverified("could not read the PR from " + forge)
	}
	local := c.enlistCheckedOutBranch(dir)
	switch {
	case r.Branch == "":
		// The checked-out branch stands when it is the head or tracks it
		// (a review collection's local alias); otherwise the forge's head.
		if local != "" && c.enlistBranchIsHead(dir, local, head.Branch) {
			r.Branch = local
		} else {
			r.Branch = head.Branch
		}
	case !c.enlistBranchIsHead(dir, r.Branch, head.Branch):
		return r, "", fmt.Errorf("%s#%s has head branch %q, not %q; rerun without --branch or with --branch %s", r.Repo, r.Number, head.Branch, r.Branch, head.Branch)
	}
	if r.URL == "" {
		r.URL = head.URL
	}
	if r.Title == "" {
		r.Title = head.Title
	}
	enlisted, err := c.EnlistPR(r)
	return enlisted, "", err
}

// enlistedURL is the URL already recorded for this PR, so a re-enlisted
// reference without a registry remote can still be verified.
func (c *Context) enlistedURL(repos prRepositories, repo *prRepository, name, number string) string {
	records, err := c.ListPRs()
	if err != nil {
		return ""
	}
	for _, record := range records {
		if record.Number != number || record.URL == "" {
			continue
		}
		if record.Repo == name {
			return record.URL
		}
		if other, err := repos.resolve(record.Repo); repo != nil && err == nil && other == repo {
			return record.URL
		}
	}
	return ""
}

func (c *Context) enlistCheckedOutBranch(dir string) string {
	if dir == "" {
		return ""
	}
	branch, err := gitOutputContext(c.resourceContext(), "-C", filepath.Join(c.Collection, dir), "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(branch)
}

// enlistBranchIsHead reports whether branch names the PR head: the head itself,
// or a local branch whose upstream is that head on some remote.
func (c *Context) enlistBranchIsHead(dir, branch, head string) bool {
	if branch == head {
		return true
	}
	if dir == "" {
		return false
	}
	upstream, err := gitOutputContext(c.resourceContext(), "-C", filepath.Join(c.Collection, dir), "for-each-ref", "--format=%(upstream)", gitref.LocalBranch(branch).String())
	if err != nil {
		return false
	}
	ref, err := gitref.Parse(strings.TrimSpace(upstream))
	// Branch is "" for a tag; a local upstream is not the forge's head.
	return err == nil && !ref.IsLocalBranch() && ref.Branch() == head
}
