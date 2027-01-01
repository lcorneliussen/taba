package main

import (
	"fmt"
	"sort"
	"strings"
)

const tagsQuery = `query($owner:String!,$name:String!,$after:String){repository(owner:$owner,name:$name){refs(refPrefix:"refs/tags/",first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{name target{oid ... on Tag{target{oid}}}}}}}`

func RemoteTags(api GraphQL, repo string) (map[string]string, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" {
		return nil, fmt.Errorf("repository %q: use owner/name", repo)
	}
	tags := map[string]string{}
	after := ""
	for {
		vars := map[string]any{"owner": owner, "name": name}
		if after != "" {
			vars["after"] = after
		}
		var out struct {
			Repository struct {
				Refs struct {
					PageInfo pageInfo `json:"pageInfo"`
					Nodes    []struct {
						Name   string `json:"name"`
						Target struct {
							OID    string `json:"oid"`
							Target *struct {
								OID string `json:"oid"`
							} `json:"target"`
						} `json:"target"`
					} `json:"nodes"`
				} `json:"refs"`
			} `json:"repository"`
		}
		if err := api.Query(tagsQuery, vars, &out); err != nil {
			return nil, fmt.Errorf("tags: %w", err)
		}
		for _, n := range out.Repository.Refs.Nodes {
			commit := n.Target.OID
			if n.Target.Target != nil && n.Target.Target.OID != "" {
				commit = n.Target.Target.OID
			}
			tags[n.Name] = commit
		}
		if !out.Repository.Refs.PageInfo.HasNextPage {
			return tags, nil
		}
		after = out.Repository.Refs.PageInfo.EndCursor
	}
}

func VerifyTags(s *Snapshot, remote map[string]string) (dropped []string, err error) {
	var kept []Tag
	var errs []string
	for _, t := range s.Tags {
		if _, ok := ParseReleaseTag(t.Name); !ok {
			kept = append(kept, t)
			continue
		}
		commit, published := remote[t.Name]
		switch {
		case !published:
			dropped = append(dropped, t.Name)
		case commit != t.Commit:
			errs = append(errs, fmt.Sprintf("%s is %s in the checkout but %s on the forge", t.Name, t.Commit, commit))
		default:
			kept = append(kept, t)
		}
	}
	local := map[string]bool{}
	for _, t := range s.Tags {
		local[t.Name] = true
	}
	var missing []string
	for name := range remote {
		if _, ok := ParseReleaseTag(name); ok && !local[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		errs = append(errs, "the checkout lacks "+strings.Join(missing, ", "))
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("release tags differ from the forge; run git fetch --tags --force and rerun: %s", strings.Join(errs, "; "))
	}
	s.Tags = kept
	return dropped, nil
}
