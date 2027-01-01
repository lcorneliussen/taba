package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"

	"taba.sh/taba/internal/forgecli"
)

type GraphQL interface {
	Query(query string, vars map[string]any, out any) error
}

type ghGraphQL struct{}

func (ghGraphQL) Query(query string, vars map[string]any, out any) error {
	args := []string{"api", "graphql", "-f", "query=" + query}
	for k, v := range vars {
		switch v := v.(type) {
		case string:
			args = append(args, "-f", k+"="+v)
		default:
			args = append(args, "-F", fmt.Sprintf("%s=%v", k, v))
		}
	}
	body, err := forgecli.Command("gh", args...).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(bytes.TrimSpace(exit.Stderr)) > 0 {
			err = fmt.Errorf("%w: %s", err, bytes.TrimSpace(exit.Stderr))
		}
		return fmt.Errorf("gh api graphql: %w (check `gh auth status` and -repo)", err)
	}
	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("gh api graphql: %w", err)
	}
	if len(envelope.Errors) > 0 {
		return fmt.Errorf("gh api graphql: %s", envelope.Errors[0].Message)
	}
	return json.Unmarshal(envelope.Data, out)
}

type pageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

type gqlComment struct {
	ID        string    `json:"id"`
	Author    *gqlActor `json:"author"`
	Role      string    `json:"authorAssociation"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type gqlActor struct {
	Login string `json:"login"`
}

func login(a *gqlActor) string {
	if a == nil {
		return "ghost"
	}
	return a.Login
}

type gqlComments struct {
	PageInfo pageInfo     `json:"pageInfo"`
	Nodes    []gqlComment `json:"nodes"`
}

type gqlIssue struct {
	Number      int        `json:"number"`
	Title       string     `json:"title"`
	State       string     `json:"state"`
	StateReason string     `json:"stateReason"`
	Author      *gqlActor  `json:"author"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	ClosedAt    *time.Time `json:"closedAt"`
	Body        string     `json:"body"`
	Milestone   *struct {
		Title string `json:"title"`
	} `json:"milestone"`
	Labels struct {
		PageInfo pageInfo `json:"pageInfo"`
		Nodes    []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"labels"`
	Comments      gqlComments `json:"comments"`
	TimelineItems struct {
		PageInfo pageInfo `json:"pageInfo"`
		Nodes    []struct {
			Typename    string    `json:"__typename"`
			CreatedAt   time.Time `json:"createdAt"`
			StateReason string    `json:"stateReason"`
		} `json:"nodes"`
	} `json:"timelineItems"`
}

const issuesQuery = `query($owner:String!,$name:String!,$after:String){repository(owner:$owner,name:$name){issues(first:50,after:$after,orderBy:{field:CREATED_AT,direction:ASC}){pageInfo{hasNextPage endCursor} nodes{
number title state stateReason author{login} createdAt updatedAt closedAt body
milestone{title} labels(first:100){pageInfo{hasNextPage} nodes{name}}
comments(first:100){pageInfo{hasNextPage endCursor} nodes{id author{login} authorAssociation body createdAt updatedAt}}
timelineItems(first:100,itemTypes:[CLOSED_EVENT,REOPENED_EVENT]){pageInfo{hasNextPage} nodes{__typename ... on ClosedEvent{createdAt stateReason} ... on ReopenedEvent{createdAt}}}
}}}}`

const commentsQuery = `query($owner:String!,$name:String!,$number:Int!,$after:String){repository(owner:$owner,name:$name){issue(number:$number){comments(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{id author{login} authorAssociation body createdAt updatedAt}}}}}`

const pullsQuery = `query($owner:String!,$name:String!,$after:String){repository(owner:$owner,name:$name){nameWithOwner pullRequests(first:100,after:$after,orderBy:{field:CREATED_AT,direction:ASC}){pageInfo{hasNextPage endCursor} nodes{
number title state isDraft author{login} createdAt updatedAt mergedAt headRefName headRefOid baseRefName isCrossRepository mergeCommit{oid} body
milestone{title} labels(first:100){pageInfo{hasNextPage} nodes{name}}
closingIssuesReferences(first:100){pageInfo{hasNextPage} nodes{number repository{nameWithOwner}}}
}}}}`

const milestonesQuery = `query($owner:String!,$name:String!,$after:String){repository(owner:$owner,name:$name){milestones(first:100,after:$after,states:[OPEN,CLOSED]){pageInfo{hasNextPage endCursor} nodes{
number title state description dueOn closedAt issues(states:[OPEN]){totalCount}
}}}}`

const labelsQuery = `query($owner:String!,$name:String!,$after:String){repository(owner:$owner,name:$name){labels(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{name description color}}}}`

type closingIssues struct {
	PageInfo pageInfo `json:"pageInfo"`
	Nodes    []struct {
		Number     int `json:"number"`
		Repository struct {
			NameWithOwner string `json:"nameWithOwner"`
		} `json:"repository"`
	} `json:"nodes"`
}

func (c closingIssues) in(repo string) []int {
	var out []int
	for _, n := range c.Nodes {
		if n.Repository.NameWithOwner == repo {
			out = append(out, n.Number)
		}
	}
	sort.Ints(out)
	return out
}

func TakeSnapshot(api GraphQL, git Git, repo string, now time.Time) (*Snapshot, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" {
		return nil, fmt.Errorf("repository %q: use owner/name", repo)
	}
	vars := func(after string) map[string]any {
		v := map[string]any{"owner": owner, "name": name}
		if after != "" {
			v["after"] = after
		}
		return v
	}
	s := &Snapshot{Schema: SnapshotSchema, Repo: repo, ObservedAt: now.UTC()}

	for after := ""; ; {
		var out struct {
			Repository struct {
				Issues struct {
					PageInfo pageInfo   `json:"pageInfo"`
					Nodes    []gqlIssue `json:"nodes"`
				} `json:"issues"`
			} `json:"repository"`
		}
		if err := api.Query(issuesQuery, vars(after), &out); err != nil {
			return nil, err
		}
		for _, n := range out.Repository.Issues.Nodes {
			issue, err := convertIssue(api, owner, name, n)
			if err != nil {
				return nil, err
			}
			s.Issues = append(s.Issues, issue)
		}
		if !out.Repository.Issues.PageInfo.HasNextPage {
			break
		}
		after = out.Repository.Issues.PageInfo.EndCursor
	}

	for after := ""; ; {
		var out struct {
			Repository struct {
				NameWithOwner string `json:"nameWithOwner"`
				PullRequests  struct {
					PageInfo pageInfo `json:"pageInfo"`
					Nodes    []struct {
						Number      int        `json:"number"`
						Title       string     `json:"title"`
						State       string     `json:"state"`
						IsDraft     bool       `json:"isDraft"`
						Author      *gqlActor  `json:"author"`
						CreatedAt   time.Time  `json:"createdAt"`
						UpdatedAt   time.Time  `json:"updatedAt"`
						MergedAt    *time.Time `json:"mergedAt"`
						HeadRefName string     `json:"headRefName"`
						HeadRefOid  string     `json:"headRefOid"`
						BaseRefName string     `json:"baseRefName"`
						CrossRepo   bool       `json:"isCrossRepository"`
						MergeCommit *struct {
							OID string `json:"oid"`
						} `json:"mergeCommit"`
						Body      string `json:"body"`
						Milestone *struct {
							Title string `json:"title"`
						} `json:"milestone"`
						Labels struct {
							PageInfo pageInfo `json:"pageInfo"`
							Nodes    []struct {
								Name string `json:"name"`
							} `json:"nodes"`
						} `json:"labels"`
						ClosingIssuesReferences closingIssues `json:"closingIssuesReferences"`
					} `json:"nodes"`
				} `json:"pullRequests"`
			} `json:"repository"`
		}
		if err := api.Query(pullsQuery, vars(after), &out); err != nil {
			return nil, err
		}
		for _, n := range out.Repository.PullRequests.Nodes {
			p := Pull{
				Number: n.Number, Title: n.Title, State: strings.ToLower(n.State), Draft: n.IsDraft,
				Author: login(n.Author), CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt, MergedAt: n.MergedAt,
				HeadRef: n.HeadRefName, BaseRef: n.BaseRefName, CrossRepo: n.CrossRepo, Head: n.HeadRefOid,
				References: References(n.Body, repo), Mentions: Mentions(n.Title, n.Body, repo), Labels: []string{},
			}
			if n.Milestone != nil {
				p.Milestone = n.Milestone.Title
			}
			if n.Labels.PageInfo.HasNextPage {
				return nil, fmt.Errorf("pull request #%d has more than 100 labels; the snapshot would be incomplete", n.Number)
			}
			for _, l := range n.Labels.Nodes {
				p.Labels = append(p.Labels, l.Name)
			}
			if n.MergeCommit != nil {
				p.MergeCommit = n.MergeCommit.OID
			}
			if n.ClosingIssuesReferences.PageInfo.HasNextPage {
				return nil, fmt.Errorf("pull request #%d closes more than 100 issues; the snapshot would be incomplete", n.Number)
			}
			p.ClosingIssues = n.ClosingIssuesReferences.in(out.Repository.NameWithOwner)
			s.Pulls = append(s.Pulls, p)
		}
		if !out.Repository.PullRequests.PageInfo.HasNextPage {
			break
		}
		after = out.Repository.PullRequests.PageInfo.EndCursor
	}

	for after := ""; ; {
		var out struct {
			Repository struct {
				Milestones struct {
					PageInfo pageInfo `json:"pageInfo"`
					Nodes    []struct {
						Number      int        `json:"number"`
						Title       string     `json:"title"`
						State       string     `json:"state"`
						Description string     `json:"description"`
						DueOn       *time.Time `json:"dueOn"`
						ClosedAt    *time.Time `json:"closedAt"`
						Issues      struct {
							TotalCount int `json:"totalCount"`
						} `json:"issues"`
					} `json:"nodes"`
				} `json:"milestones"`
			} `json:"repository"`
		}
		if err := api.Query(milestonesQuery, vars(after), &out); err != nil {
			return nil, err
		}
		for _, n := range out.Repository.Milestones.Nodes {
			s.Milestones = append(s.Milestones, Milestone{
				Number: n.Number, Title: n.Title, State: strings.ToLower(n.State), Description: n.Description,
				DueOn: n.DueOn, ClosedAt: n.ClosedAt, OpenIssues: n.Issues.TotalCount,
			})
		}
		if !out.Repository.Milestones.PageInfo.HasNextPage {
			break
		}
		after = out.Repository.Milestones.PageInfo.EndCursor
	}

	for after := ""; ; {
		var out struct {
			Repository struct {
				Labels struct {
					PageInfo pageInfo `json:"pageInfo"`
					Nodes    []Label  `json:"nodes"`
				} `json:"labels"`
			} `json:"repository"`
		}
		if err := api.Query(labelsQuery, vars(after), &out); err != nil {
			return nil, err
		}
		s.Labels = append(s.Labels, out.Repository.Labels.Nodes...)
		if !out.Repository.Labels.PageInfo.HasNextPage {
			break
		}
		after = out.Repository.Labels.PageInfo.EndCursor
	}

	tags, err := git.Tags()
	if err != nil {
		return nil, err
	}
	s.Tags = tags
	s.normalize()
	return s, nil
}

func convertIssue(api GraphQL, owner, name string, n gqlIssue) (Issue, error) {
	if n.Labels.PageInfo.HasNextPage || n.TimelineItems.PageInfo.HasNextPage {
		return Issue{}, fmt.Errorf("issue #%d has more than 100 labels or close and reopen events; the snapshot would be incomplete", n.Number)
	}
	issue := Issue{
		Number: n.Number, Title: n.Title, State: strings.ToLower(n.State), StateReason: strings.ToLower(n.StateReason),
		Author: login(n.Author), CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt, ClosedAt: n.ClosedAt, Body: n.Body,
		Labels: []string{}, Comments: []Comment{},
	}
	if n.Milestone != nil {
		issue.Milestone = n.Milestone.Title
	}
	for _, l := range n.Labels.Nodes {
		issue.Labels = append(issue.Labels, l.Name)
	}
	for _, e := range n.TimelineItems.Nodes {
		switch e.Typename {
		case "ClosedEvent":
			issue.Events = append(issue.Events, Event{Type: "closed", At: e.CreatedAt, StateReason: strings.ToLower(e.StateReason)})
		case "ReopenedEvent":
			issue.Events = append(issue.Events, Event{Type: "reopened", At: e.CreatedAt})
		}
	}
	comments := n.Comments
	for {
		for _, c := range comments.Nodes {
			issue.Comments = append(issue.Comments, Comment{ID: c.ID, Author: login(c.Author), Role: c.Role, Body: c.Body, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt})
		}
		if !comments.PageInfo.HasNextPage {
			break
		}
		var out struct {
			Repository struct {
				Issue struct {
					Comments gqlComments `json:"comments"`
				} `json:"issue"`
			} `json:"repository"`
		}
		vars := map[string]any{"owner": owner, "name": name, "number": n.Number, "after": comments.PageInfo.EndCursor}
		if err := api.Query(commentsQuery, vars, &out); err != nil {
			return Issue{}, err
		}
		comments = out.Repository.Issue.Comments
	}
	return issue, nil
}
