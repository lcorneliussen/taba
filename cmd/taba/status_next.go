package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"taba.sh/taba/internal/next"
	"taba.sh/taba/internal/prompts"
	"taba.sh/taba/internal/taba"
)

type statusNextDoneMsg struct {
	text    string
	err     error
	pending []string
	handoff *statusNextHandoff
}

type statusNextHandoff struct {
	owner  *taba.Context
	repo   taba.StatusRepo
	prompt prompts.Text
}

// Keep process boundaries replaceable in tests; state comparison and routing
// are the same as in the live view.
type statusNextRunner struct {
	readStatus func(*taba.Context) (taba.StatusSnapshot, error)
	busy       func(*taba.Context) (string, error)
	command    func(*taba.Context, []string) (string, error)
	openURL    func(string) error
	herdr      func(string, ...string) (openHerdrResponse, error)
}

func statusNextRepos(snapshot taba.StatusSnapshot) []taba.StatusRepo {
	var repos []taba.StatusRepo
	for _, r := range snapshot.Repos {
		if r.Next != nil {
			repos = append(repos, r)
		} else if r.Choices != nil && len(r.Choices.Actions) > 0 {
			s := r.Choices.Actions[0].Step
			r.Next = &s
			repos = append(repos, r)
		}
	}
	return repos
}

func statusNextLabel(s *next.Step) string {
	if label := map[string]string{"return-to-tip": "Return to tip", "catch-up": "Catch up", "new-branch": "Create a branch", "resolve": "Resolve conflicts", "merge": "Merge the base", "fix-checks": "Fix checks", "address-review": "Address review", "push": "Push", "merge-pr": "Open pull request", "commit": "Commit changes", "follow-pr": "Check PR progress", "review": "Run independent review"}[s.Step]; label != "" {
		return label
	}
	return s.Step
}

func statusNextLines(snapshot taba.StatusSnapshot, width int, styled bool, selected int, marked ...map[string]taba.StatusRepo) []string {
	lines, _ := statusNextRows(snapshot, width, styled, selected, marked...)
	return lines
}

func statusNextRows(snapshot taba.StatusSnapshot, width int, styled bool, selected int, marked ...map[string]taba.StatusRepo) ([]string, []statusTUIRow) {
	repos := statusNextRepos(snapshot)
	if len(repos) == 0 {
		return nil, nil
	}
	var rows []statusTUIRow
	lines := []string{"", "Next actions"}
	if styled {
		lines[1] = statusTUIStyle(lines[1], statusToneHeading)
	}
	for i, r := range repos {
		start := len(lines)
		checked := false
		if len(marked) > 0 {
			if choice, ok := marked[0][statusNextIdentity(r)]; ok {
				r.Next = choice.Next
				checked = true
			}
		}
		name := r.Dir
		if snapshot.ShowCollectionColumn {
			name = r.Collection + "/" + name
		}
		who := r.Next.By
		if r.Next.Approve != "" {
			who += "; " + r.Next.Approve + " approval"
		}
		prefix := "  "
		mark := ""
		if len(marked) > 0 {
			mark = "[ ] "
			if checked {
				mark = "[x] "
			}
		}
		if selected == i {
			prefix = "› "
		}
		lines = append(lines, statusTUIFit(statusTUISafe(fmt.Sprintf("%s%s · %s · %s", prefix+mark, name, statusNextLabel(r.Next), who)), width),
			statusTUIFit("    "+statusTUISafe(r.Next.Reason), width))
		if selected == i && r.Choices != nil {
			for _, a := range r.Choices.Actions {
				if !a.Available {
					lines = append(lines, statusTUIFit("    "+statusTUISafe(statusNextLabel(&a.Step)+": "+a.Blocked), width))
				}
			}
		}
		rows = append(rows, statusTUIRow{key: "next:" + statusNextIdentity(r), start: start, end: len(lines)})
	}
	return lines, rows
}

// A click selects a fact, not arbitrary argv. A refresh must still propose
// the same step in the same checkout before execution or an agent handoff.
func statusNextCurrent(wanted taba.StatusRepo, snapshot taba.StatusSnapshot) (taba.StatusRepo, error) {
	for _, r := range snapshot.Repos {
		if r.Collection != wanted.Collection || r.Dir != wanted.Dir || r.Worktree != wanted.Worktree || wanted.Next == nil {
			continue
		}
		if r.Choices != nil {
			if s := r.Choices.Select(wanted.Next.Key); s != nil && reflect.DeepEqual(s, wanted.Next) {
				r.Next = s
				return r, nil
			}
		} else if reflect.DeepEqual(r.Next, wanted.Next) {
			return r, nil
		}
	}
	return taba.StatusRepo{}, fmt.Errorf("the selected action changed or is blocked; refresh and choose again")
}

func statusNextCommand(r taba.StatusRepo, userSelected ...bool) ([]string, bool) {
	s := r.Next
	repo := r.Repo
	if repo == "" {
		repo = r.Dir
	}
	want := []string{"wtc", "catch-up", r.Collection, "--repos", repo}
	if s == nil || s.By != next.ByWTC || (s.Approve != "" && !(len(userSelected) > 0 && userSelected[0] && s.Step == "catch-up" && s.Approve == next.ApproveAgent)) || !reflect.DeepEqual(s.Command, want) {
		return nil, false
	}
	// Leave any newly dirty or busy checkout with its owner.
	return append(want[1:], "--clean-only", "--idle-only"), true
}

func statusNextRun(c *taba.Context, selected taba.StatusRepo) tea.Cmd {
	return statusNextRunWith(c, selected, statusNextDefaultRunner())
}

func statusNextDefaultRunner() statusNextRunner {
	return statusNextRunner{
		readStatus: (*taba.Context).StatusForgePreview,
		busy:       collectionAgentBusy,
		command: func(owner *taba.Context, argv []string) (string, error) {
			binary, err := os.Executable()
			if err != nil {
				return "", err
			}
			cmd := exec.Command(binary, argv...)
			cmd.Env = append(os.Environ(), taba.DevBuildBypassEnv()...)
			cmd.Dir = owner.Collection
			out, err := cmd.CombinedOutput()
			return strings.TrimSpace(string(out)), err
		},
		openURL: func(target string) error { return statusOpenURL(target)().(statusOpenedMsg).err },
		herdr:   openHerdr,
	}
}

func statusNextRunWith(c *taba.Context, selected taba.StatusRepo, run statusNextRunner) tea.Cmd {
	return statusNextRunInContext(context.Background(), c, selected, run, false)
}

func statusNextRunInContext(ctx context.Context, c *taba.Context, selected taba.StatusRepo, run statusNextRunner, deferHandoff bool) tea.Cmd {
	return func() tea.Msg {
		failed := func(err error) tea.Msg { return statusNextDoneMsg{err: err} }
		if c == nil || selected.Collection == "" || selected.Collection == "." || selected.Collection == ".." || filepath.Base(selected.Collection) != selected.Collection {
			return failed(fmt.Errorf("cannot locate this collection"))
		}
		owner, err := taba.OpenCollection(filepath.Join(c.Workspace, selected.Collection))
		if err != nil {
			return failed(err)
		}
		fresh, err := run.readStatus(owner)
		if err != nil {
			return failed(err)
		}
		r, err := statusNextCurrent(selected, fresh)
		if err != nil {
			return failed(err)
		}
		if err := ctx.Err(); err != nil {
			return failed(err)
		}
		if argv, ok := statusNextCommand(r, true); ok {
			state, err := run.busy(owner)
			if err != nil {
				return failed(err)
			}
			if state != "" {
				return failed(fmt.Errorf("the collection's agent is %s; leave the checkout with its owner", state))
			}
			if err := ctx.Err(); err != nil {
				return failed(err)
			}
			out, err := run.command(owner, argv)
			return statusNextDoneMsg{text: out, err: err}
		}
		if r.Next.By == next.ByPerson && r.Next.Step == "merge-pr" && r.PR != nil && r.PR.URL != "" {
			target := statusTUIURL(r.PR.URL)
			if target == "" {
				return failed(fmt.Errorf("the pull request has no web URL"))
			}
			if err := ctx.Err(); err != nil {
				return failed(err)
			}
			return statusNextDoneMsg{text: "Opened the pull request", err: run.openURL(target)}
		}
		skill := r.Next.Skill
		if r.Next.By == next.ByWTC && r.Next.Approve == next.ApproveAgent && r.Next.Step == "catch-up" {
			skill = "taba-catch-up"
		}
		if skill == "" || r.Next.Approve == next.ApprovePerson || (r.Next.By != next.ByAgent && r.Next.Approve != next.ApproveAgent) {
			return failed(fmt.Errorf("this step needs its owner's action"))
		}
		skill = renderedSkill(owner.Collection, skill)
		prompt, err := prompts.Render(owner.Prompts(), "next.step", map[string]string{"skill": skill, "dir": r.Dir, "reason": r.Next.Reason})
		if err != nil {
			return failed(err)
		}
		if deferHandoff {
			return statusNextDoneMsg{handoff: &statusNextHandoff{owner: owner, repo: r, prompt: prompt}}
		}
		return statusNextPrompt(owner, r, prompt, run, ctx)
	}
}

func statusNextHost(owner *taba.Context, run statusNextRunner) (terminalHost, error) {
	kind, err := openMultiplexer(owner)
	switch {
	case err != nil:
		return nil, err
	case kind == "rex":
		return newTerminalHost(kind, openSession(owner, "")), nil
	}
	return &herdrHost{session: openSession(owner, ""), call: run.herdr}, nil
}

func statusNextPrompt(owner *taba.Context, r taba.StatusRepo, prompt prompts.Text, run statusNextRunner, contexts ...context.Context) tea.Msg {
	failed := func(err error) tea.Msg { return statusNextDoneMsg{err: err} }
	ctx := context.Background()
	if len(contexts) > 0 {
		ctx = contexts[0]
	}
	if err := ctx.Err(); err != nil {
		return failed(err)
	}
	instruction := func(reason string) tea.Msg {
		return statusNextDoneMsg{text: reason + ". Not sent. Ask the collection's agent: " + prompt.String()}
	}
	// The owning collection's named author pane is the destination. Focus can
	// point to status, a shell or a reviewer, so it never selects a recipient.
	host, err := statusNextHost(owner, run)
	if err != nil {
		return instruction(err.Error())
	}
	workspaces, err := host.Workspaces()
	if err := ctx.Err(); err != nil {
		return failed(err)
	}
	if err != nil {
		return instruction("No " + host.Kind() + " destination available")
	}
	var matches []openWorkspaceInfo
	for _, workspace := range workspaces {
		if workspace.Label == r.Collection {
			matches = append(matches, workspace)
		}
	}
	if len(matches) != 1 {
		return instruction("Cannot identify one workspace for " + r.Collection)
	}
	panes, err := host.Panes(matches[0].ID)
	if err := ctx.Err(); err != nil {
		return failed(err)
	}
	if err != nil {
		return failed(err)
	}
	var agents []openPaneInfo
	for _, pane := range panes {
		if pane.Label == "agent" && pane.ID != "" && pane.Agent != "" {
			agents = append(agents, pane)
		}
	}
	if len(agents) != 1 {
		return instruction("Cannot identify one author agent pane in " + r.Collection)
	}
	pane := agents[0]
	destination := r.Collection + " / " + pane.Agent + " (" + pane.ID + ")"
	if pane.AgentStatus != "idle" && pane.AgentStatus != "done" {
		return instruction("Author agent " + destination + " is " + pane.AgentStatus)
	}
	if err := ctx.Err(); err != nil {
		return failed(err)
	}
	err = host.PromptAgent(pane.ID, prompt)
	result := statusNextDoneMsg{err: err}
	if err == nil {
		result.text = "Sent to " + destination + "; completion pending"
		result.pending = []string{statusNextPendingKey(r)}
	} else {
		result.text = "Could not send to " + destination
	}
	return result
}

// Selected batches serialize collection-wide commands and send one prompt per
// author conversation. Each target is freshly checked; failures do not roll
// back independent work, and an accepted handoff is never called completed.
func statusNextBatch(ctx context.Context, c *taba.Context, targets []taba.StatusRepo, run statusNextRunner) tea.Cmd {
	return func() tea.Msg {
		var lines []string
		var pending []string
		groups := map[string][]statusNextHandoff{}
		var order []string
		for _, r := range targets {
			if ctx.Err() != nil {
				lines = append(lines, r.Dir+": cancelled before dispatch")
				continue
			}
			result := statusNextRunInContext(ctx, c, r, run, true)().(statusNextDoneMsg)
			if result.handoff != nil {
				key := result.handoff.owner.Collection
				if _, ok := groups[key]; !ok {
					order = append(order, key)
				}
				groups[key] = append(groups[key], *result.handoff)
				continue
			}
			if result.err != nil {
				lines = append(lines, r.Dir+": failed or stale: "+result.err.Error())
			} else {
				lines = append(lines, r.Dir+": "+result.text)
			}
		}
		for _, key := range order {
			var current []statusNextHandoff
			for _, h := range groups[key] {
				if ctx.Err() != nil {
					lines = append(lines, h.repo.Dir+": cancelled before handoff")
					continue
				}
				fresh, err := run.readStatus(h.owner)
				if err == nil {
					_, err = statusNextCurrent(h.repo, fresh)
				}
				if err != nil {
					lines = append(lines, h.repo.Dir+": failed or stale: "+err.Error())
					continue
				}
				current = append(current, h)
			}
			if len(current) == 0 {
				continue
			}
			var steps []string
			for _, h := range current {
				steps = append(steps, h.prompt.String())
			}
			prompt, err := prompts.Render(current[0].owner.Prompts(), "next.batch", map[string]string{"steps": strings.Join(steps, "\n")})
			if err != nil {
				for _, h := range current {
					lines = append(lines, h.repo.Dir+": handoff failed: "+err.Error())
				}
				continue
			}
			if ctx.Err() != nil {
				for _, h := range current {
					lines = append(lines, h.repo.Dir+": cancelled before handoff")
				}
				continue
			}
			result := statusNextPrompt(current[0].owner, current[0].repo, prompt, run, ctx).(statusNextDoneMsg)
			if result.err != nil {
				lines = append(lines, key+": handoff failed: "+result.err.Error())
			} else {
				lines = append(lines, result.text)
				if len(result.pending) > 0 {
					for _, h := range current {
						pending = append(pending, statusNextPendingKey(h.repo))
					}
				}
				if len(result.pending) > 0 {
					for _, h := range current {
						lines = append(lines, h.repo.Dir+": handoff pending; verify completion in the author conversation")
					}
				}
			}
		}
		return statusNextDoneMsg{text: strings.Join(lines, "\n"), pending: pending}
	}
}

func statusNextIdentity(r taba.StatusRepo) string { return r.Collection + "/" + r.Dir }

func statusNextCycle(r taba.StatusRepo) taba.StatusRepo {
	if r.Choices == nil || len(r.Choices.Actions) == 0 {
		return r
	}
	for i, a := range r.Choices.Actions {
		if r.Next != nil && a.Key == r.Next.Key {
			r.Next = &r.Choices.Actions[(i+1)%len(r.Choices.Actions)].Step
			return r
		}
	}
	r.Next = &r.Choices.Actions[0].Step
	return r
}

// Keep captured targets even when a refresh removes their row. They must fail
// revalidation visibly instead of silently disappearing from the user's batch.
func statusNextTargets(snapshot taba.StatusSnapshot, selected map[string]taba.StatusRepo) []taba.StatusRepo {
	var out []taba.StatusRepo
	seen := map[string]bool{}
	for _, r := range statusNextRepos(snapshot) {
		key := statusNextIdentity(r)
		if target, ok := selected[key]; ok {
			out = append(out, target)
			seen[key] = true
		}
	}
	var missing []string
	for key := range selected {
		if !seen[key] {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	for _, key := range missing {
		out = append(out, selected[key])
	}
	return out
}

func statusNextPendingKey(r taba.StatusRepo) string {
	key := r.Next.Key
	if r.Choices != nil {
		parts := strings.Split(key, ":")
		key = parts[len(parts)-1]
	}
	return statusNextIdentity(r) + ":" + key
}

// Person-approved operations and pushes keep a preview. Catch-up, local work
// and handoffs run directly; Then hints never grant follow-up authority.
func statusNextConfirmTargets(targets []taba.StatusRepo) bool {
	for _, r := range targets {
		if r.Next.Approve == next.ApprovePerson || r.Next.Step == "push" {
			return true
		}
	}
	return false
}
