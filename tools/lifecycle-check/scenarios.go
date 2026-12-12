package main

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

// scenarios is the lifecycle in four independent projects, so that one
// failure cannot hide the next: a fresh local project, ad-hoc collections
// promoted and joined, attaching a project repository after the bare-owner
// map was generated, and attaching one that a member already has checked out
// under its own name.
func scenarios(sb *Sandbox) []Step {
	alpha, beta, hub := sb.Remote("alpha"), sb.Remote("beta"), sb.Remote("hub")
	var steps []Step
	add := func(s ...Step) { steps = append(steps, s...) }
	// inspect adds status, catch-up and doctor in one directory.
	inspect := func(scenario, name, dir string, needs []string, doctorKnown ...Signature) {
		add(
			Step{ID: scenario + "/" + name + "-status", Dir: dir, Args: []string{"status"}, Needs: needs},
			Step{ID: scenario + "/" + name + "-catch-up", Dir: dir, Args: []string{"catch-up", "--dry-run"}, Needs: needs},
			Step{ID: scenario + "/" + name + "-doctor", Dir: dir, Args: []string{"doctor"}, Needs: needs, Doctor: true, Known: doctorKnown},
		)
	}

	// 1. init --local, new, add-repo, then status, catch-up and doctor in
	// the member (#754).
	add(
		Step{ID: "fresh/init", Dir: "fresh", Args: []string{"init", "--local", "--yes"}},
		Step{ID: "fresh/new", Dir: "fresh", Args: []string{"new", "one", "--no-open"}, Needs: []string{"fresh/init"}},
		Step{ID: "fresh/add-repo", Dir: "fresh/one", Args: []string{"add-repo", alpha}, Needs: []string{"fresh/new"}},
	)
	inspect("fresh", "member", "fresh/one", []string{"fresh/add-repo"})

	// 2. Two ad-hoc collections promoted into a project, a third joined,
	// then the same in both kinds of member and at the project root (#754,
	// #755).
	add(
		Step{ID: "promote/solo-a", Dir: "promote", Args: []string{"new", "--standalone", "solo-a", alpha}},
		Step{ID: "promote/solo-b", Dir: "promote", Args: []string{"new", "--standalone", "solo-b", beta}},
		Step{ID: "promote/promote", Dir: "promote/solo-a", Args: []string{"init", "--promote", "--yes"}, Needs: []string{"promote/solo-a", "promote/solo-b"}},
		Step{ID: "promote/joiner", Dir: "promote", Args: []string{"new", "--standalone", "joiner", alpha}, Needs: []string{"promote/promote"}},
		Step{ID: "promote/join", Dir: "promote", Args: []string{"init", "--join", "--yes"}, Needs: []string{"promote/joiner"}},
	)
	inspect("promote", "promoted", "promote/solo-a", []string{"promote/promote"})
	inspect("promote", "joined", "promote/joiner", []string{"promote/join"})
	inspect("promote", "root", "promote", []string{"promote/promote"},
		sig(`not inside a worktree collection`, "doctor at the project root does not recognise the project", 755))

	// 3. Attach a project repository once the bare-owner map exists (#762),
	// then status and services in the member.
	add(
		Step{ID: "attach-map/init", Dir: "attach-map", Args: []string{"init", "--local", "--yes"}},
		Step{ID: "attach-map/new", Dir: "attach-map", Args: []string{"new", "one", "--no-open"}, Needs: []string{"attach-map/init"}},
		Step{ID: "attach-map/add-repo", Dir: "attach-map/one", Args: []string{"add-repo", alpha}, Needs: []string{"attach-map/new"}},
		Step{ID: "attach-map/registry-refresh", Dir: "attach-map/one", Args: []string{"registry", "refresh"}, Needs: []string{"attach-map/add-repo"}},
		Step{ID: "attach-map/map-present", Dir: "attach-map", Needs: []string{"attach-map/registry-refresh"}, Severity: "warning",
			Probe: fileExists("attach-map/.taba/config/.harness-repos", "the generated bare-owner map is missing, so attach does not meet the #762 case")},
		Step{ID: "attach-map/attach", Dir: "attach-map", Args: []string{"init", "--remote", hub, "--yes"}, Needs: []string{"attach-map/registry-refresh"}},
		Step{ID: "attach-map/one-status", Dir: "attach-map/one", Args: []string{"status"}, Needs: []string{"attach-map/attach"}},
		Step{ID: "attach-map/one-svc", Dir: "attach-map/one", Args: []string{"svc"}, Needs: []string{"attach-map/attach"}},
	)

	// 4. Attach a project repository that one member already has checked
	// out as hub/ (#763), then one checkout of it, status and services in
	// every member.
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

func fileExists(rel, message string) func(*Sandbox) []Finding {
	return func(sb *Sandbox) []Finding {
		if _, err := os.Stat(filepath.Join(sb.WS, rel)); err != nil {
			return []Finding{{Check: "precondition", Message: message, Evidence: path.Join("<work>/ws", rel)}}
		}
		return nil
	}
}

// oneCheckout checks that each member collection has exactly one worktree of
// the project's owner of repo.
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
