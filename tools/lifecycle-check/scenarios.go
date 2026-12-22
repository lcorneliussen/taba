package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

func scenarios(sb *Sandbox) []Step {
	alpha, beta, hub := sb.Remote("alpha"), sb.Remote("beta"), sb.Remote("hub")
	var steps []Step
	add := func(s ...Step) { steps = append(steps, s...) }
	inspect := func(scenario, name, dir string, needs []string, doctorKnown ...Signature) {
		add(
			Step{ID: scenario + "/" + name + "-status", Dir: dir, Args: []string{"status"}, Needs: needs},
			Step{ID: scenario + "/" + name + "-catch-up", Dir: dir, Args: []string{"catch-up", "--dry-run"}, Needs: needs},
			Step{ID: scenario + "/" + name + "-doctor", Dir: dir, Args: []string{"doctor"}, Needs: needs, Doctor: true, Known: doctorKnown},
		)
	}

	add(
		Step{ID: "fresh/init", Dir: "fresh", Args: []string{"init", "--local", "--yes"}},
		Step{ID: "fresh/new", Dir: "fresh", Args: []string{"new", "one", "--no-open"}, Needs: []string{"fresh/init"}},
		Step{ID: "fresh/add-repo", Dir: "fresh/one", Args: []string{"add-repo", alpha}, Needs: []string{"fresh/new"}},
	)
	inspect("fresh", "member", "fresh/one", []string{"fresh/add-repo"})

	add(
		Step{ID: "promote/solo-a", Dir: "promote", Args: []string{"new", "--standalone", "solo-a", alpha}},
		Step{ID: "promote/solo-b", Dir: "promote", Args: []string{"new", "--standalone", "solo-b", beta}},
		Step{ID: "promote/promote", Dir: "promote/solo-a", Args: []string{"init", "--promote", "--yes"}, Needs: []string{"promote/solo-a", "promote/solo-b"}},
		Step{ID: "promote/joiner", Dir: "promote", Args: []string{"new", "--standalone", "joiner", alpha}, Needs: []string{"promote/promote"}},
		Step{ID: "promote/join", Dir: "promote", Args: []string{"init", "--join", "--yes"}, Needs: []string{"promote/joiner"}},
	)
	inspect("promote", "promoted", "promote/solo-a", []string{"promote/promote"})
	inspect("promote", "joined", "promote/joiner", []string{"promote/join"})
	// A project root is no collection: status and catch-up there need a
	// member name or --all (#783). Both select every member here, and must
	// select exactly the project's members.
	rootSelection := sig(`select an explicit collection for this command`, "status or catch-up at the project root does not resolve a member name or --all", 783)
	add(
		Step{ID: "promote/root-status", Dir: "promote", Args: []string{"status", "--all", "--json"}, Needs: []string{"promote/promote"},
			Known: []Signature{rootSelection}, Expect: selectsMembers("promote", "solo-a", "solo-b")},
		Step{ID: "promote/root-catch-up", Dir: "promote", Args: []string{"catch-up", "--all", "--dry-run", "--json"}, Needs: []string{"promote/promote"},
			Known: []Signature{rootSelection}, Expect: selectsMembers("promote", "solo-a", "solo-b")},
		Step{ID: "promote/root-doctor", Dir: "promote", Args: []string{"doctor"}, Needs: []string{"promote/promote"}, Doctor: true,
			Known: []Signature{sig(`not inside a worktree collection`, "doctor at the project root does not recognise the project", 755)}},
	)

	add(
		Step{ID: "attach-map/init", Dir: "attach-map", Args: []string{"init", "--local", "--yes"}},
		Step{ID: "attach-map/new", Dir: "attach-map", Args: []string{"new", "one", "--no-open"}, Needs: []string{"attach-map/init"}},
		Step{ID: "attach-map/add-repo", Dir: "attach-map/one", Args: []string{"add-repo", alpha}, Needs: []string{"attach-map/new"}},
		Step{ID: "attach-map/registry-refresh", Dir: "attach-map/one", Args: []string{"registry", "refresh"}, Needs: []string{"attach-map/add-repo"}},
		Step{ID: "attach-map/map-present", Dir: "attach-map", Needs: []string{"attach-map/registry-refresh"}, Severity: "warning",
			Probe: fileExists("attach-map/.taba/config/.harness-repos", "registry refresh wrote no bare-owner map, so the attach step cannot reproduce #762")},
		Step{ID: "attach-map/attach", Dir: "attach-map", Args: []string{"init", "--remote", hub, "--yes"}, Needs: []string{"attach-map/registry-refresh"}},
		Step{ID: "attach-map/one-status", Dir: "attach-map/one", Args: []string{"status"}, Needs: []string{"attach-map/attach"}},
		Step{ID: "attach-map/one-svc", Dir: "attach-map/one", Args: []string{"svc"}, Needs: []string{"attach-map/attach"}},
	)

	add(
		Step{ID: "attach-checkout/init", Dir: "attach-checkout", Args: []string{"init", "--local", "--yes"}},
		Step{ID: "attach-checkout/new-one", Dir: "attach-checkout", Args: []string{"new", "one", "--no-open"}, Needs: []string{"attach-checkout/init"}},
		Step{ID: "attach-checkout/add-one", Dir: "attach-checkout/one", Args: []string{"add-repo", alpha}, Needs: []string{"attach-checkout/new-one"}},
		Step{ID: "attach-checkout/new-two", Dir: "attach-checkout", Args: []string{"new", "two", "--no-open"}, Needs: []string{"attach-checkout/init"}},
		Step{ID: "attach-checkout/add-two", Dir: "attach-checkout/two", Args: []string{"add-repo", beta, hub}, Needs: []string{"attach-checkout/new-two"}},
		Step{ID: "attach-checkout/attach", Dir: "attach-checkout", Args: []string{"init", "--remote", hub, "--yes"},
			Needs: []string{"attach-checkout/add-one", "attach-checkout/add-two"}},
	)
	members := []string{"one", "two"}
	add(Step{ID: "attach-checkout/one-checkout", Dir: "attach-checkout", Needs: []string{"attach-checkout/attach"},
		Probe: oneCheckout("attach-checkout", "hub", members)})
	for _, m := range members {
		dir := "attach-checkout/" + m
		add(
			Step{ID: "attach-checkout/" + m + "-status", Dir: dir, Args: []string{"status"}, Needs: []string{"attach-checkout/attach"}},
			Step{ID: "attach-checkout/" + m + "-svc", Dir: dir, Args: []string{"svc"}, Needs: []string{"attach-checkout/attach"}},
		)
	}
	return steps
}

// selectsMembers checks the JSON of a status or catch-up run at the project
// root: it read exactly the project's members, the folders there with a
// collection descriptor, which include the named ones; a folder beside them
// that is not a member, such as a standalone collection, is not selected.
func selectsMembers(root string, include ...string) func(*Sandbox, string) []Finding {
	return func(sb *Sandbox, output string) []Finding {
		var want []string
		entries, _ := os.ReadDir(filepath.Join(sb.WS, root))
		for _, e := range entries {
			if _, err := os.Stat(filepath.Join(sb.WS, root, e.Name(), ".taba", "collection.toml")); err == nil && e.IsDir() {
				want = append(want, e.Name())
			}
		}
		for _, name := range include {
			if !slices.Contains(want, name) {
				return []Finding{{Check: "selection", Issues: []int{783}, Message: fmt.Sprintf("%s is not a member of the project, so the selection cannot be checked", name)}}
			}
		}
		got, err := selectedCollections(output)
		if err != nil {
			return []Finding{{Check: "selection", Issues: []int{783}, Message: "the output names no selected collections", Evidence: err.Error()}}
		}
		if !slices.Equal(got, want) {
			return []Finding{{Check: "selection", Issues: []int{783},
				Message:  fmt.Sprintf("selected %s, expected the project's members %s", strings.Join(got, ", "), strings.Join(want, ", ")),
				Evidence: strings.Join(got, ", ")}}
		}
		return nil
	}
}

// selectedCollections reads the collections a status (repository rows) or
// catch-up (outcome rows) JSON result covers, sorted and without repeats. A
// failed catch-up row is an error: a dry run plans every target.
func selectedCollections(output string) ([]string, error) {
	var result struct {
		Repos    *[]struct{ Collection string } `json:"repos"`
		Outcomes *[]struct {
			Collection, Outcome, Reason string
		} `json:"outcomes"`
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		return nil, err
	}
	var got []string
	switch {
	case result.Repos != nil:
		for _, r := range *result.Repos {
			got = append(got, r.Collection)
		}
	case result.Outcomes != nil:
		for _, o := range *result.Outcomes {
			if o.Outcome == "failed" {
				return nil, fmt.Errorf("%s: %s", o.Collection, o.Reason)
			}
			got = append(got, o.Collection)
		}
	default:
		return nil, fmt.Errorf("neither repository nor outcome rows")
	}
	slices.Sort(got)
	return slices.Compact(got), nil
}

func fileExists(rel, message string) func(*Sandbox) []Finding {
	return func(sb *Sandbox) []Finding {
		if _, err := os.Stat(filepath.Join(sb.WS, rel)); err != nil {
			return []Finding{{Check: "precondition", Message: message, Evidence: path.Join("<work>/ws", rel)}}
		}
		return nil
	}
}

func oneCheckout(root, repo string, members []string) func(*Sandbox) []Finding {
	return func(sb *Sandbox) []Finding {
		owner, err := filepath.EvalSymlinks(filepath.Join(sb.WS, root, ".bare", repo+".git"))
		if err != nil {
			return []Finding{{Check: "structure", Message: fmt.Sprintf("the project has no owner for %s", repo), Evidence: err.Error()}}
		}
		var out []Finding
		for _, m := range members {
			dir := filepath.Join(sb.WS, root, m)
			entries, err := os.ReadDir(dir)
			if err != nil {
				out = append(out, Finding{Check: "structure", Message: fmt.Sprintf("member %s is missing", m), Evidence: err.Error()})
				continue
			}
			var checkouts []string
			for _, e := range entries {
				if _, err := os.Lstat(filepath.Join(dir, e.Name(), ".git")); err != nil {
					continue
				}
				cmd := exec.Command("git", "-C", filepath.Join(dir, e.Name()), "rev-parse", "--path-format=absolute", "--git-common-dir")
				cmd.Env = sb.Env()
				common, err := cmd.Output()
				if err != nil {
					continue
				}
				if resolved, err := filepath.EvalSymlinks(strings.TrimSpace(string(common))); err == nil && resolved == owner {
					checkouts = append(checkouts, e.Name()+"/")
				}
			}
			if len(checkouts) != 1 {
				out = append(out, Finding{Check: "structure", Issues: []int{763},
					Message:  fmt.Sprintf("member %s has %d checkouts of the project repository, expected 1", m, len(checkouts)),
					Evidence: strings.Join(checkouts, ", ")})
			}
		}
		return out
	}
}
