package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"taba.sh/taba/internal/prompts"
	"taba.sh/taba/internal/retry"
	"taba.sh/taba/internal/taba"
)

func openCollection(source *taba.Context, name string, opt openOptions, desired string, running, last bool) openItem {
	item := openItem{Collection: name, Layout: desired, Actions: []string{}}
	host := openHostFor(opt)
	opt.step(name + ": reading the workspace")
	targetDir := filepath.Join(source.Workspace, name)
	target, err := taba.OpenCollection(targetDir)
	if err != nil {
		item.Error = err.Error()
		return item
	}
	workspaces := []openWorkspaceInfo{}
	fresh := false
	if running {
		workspaces, err = host.Workspaces()
		if err != nil {
			item.Error = err.Error()
			return item
		}
	}
	for _, workspace := range workspaces {
		if workspace.Label == name {
			item.Workspace = workspace.ID
			break
		}
	}
	if item.Workspace == "" {
		if opt.List {
			item.Actions = append(item.Actions, "no workspace")
			return item
		}
		if opt.DryRun {
			item.Actions = append(item.Actions, "would create workspace ("+desired+")")
			return item
		}
		opt.step(name + ": creating the workspace")
		if err := openCreateWorkspace(target, host, name); err != nil {
			item.Error = err.Error()
			return item
		}
		workspaces, err = host.Workspaces()
		if err != nil {
			item.Error = err.Error()
			return item
		}
		for _, workspace := range workspaces {
			if workspace.Label == name {
				item.Workspace = workspace.ID
				break
			}
		}
		if item.Workspace == "" {
			item.Error = host.Kind() + " created a workspace but did not list it"
			return item
		}
		opt.step(name + ": arranging the " + desired + " layout")
		if _, err := openEnsureLayout(host, item.Workspace, target.Collection, desired); err != nil {
			item.Error = err.Error()
			return item
		}
		// Settled below, once tool panes have been split from these shells.
		fresh = true
		item.Actions = append(item.Actions, "workspace created ("+desired+")")
	} else {
		current, panes, err := openLayoutState(host, item.Workspace)
		if err != nil {
			item.Error = err.Error()
			return item
		}
		if opt.List {
			item.Layout = current
			item.Actions = append(item.Actions, openLayoutDescription(current, panes))
			for _, label := range []string{"agent", "browse", "shell", "review", "status"} {
				state, inspectErr := openLabelledPaneState(host, opt, name, openPaneByLabel(panes, label))
				item.Actions = append(item.Actions, label+": "+state)
				if inspectErr != nil {
					if item.Error != "" {
						item.Error += "; "
					}
					item.Error += fmt.Sprintf("%s: %v", label, inspectErr)
				}
			}
			return item
		}
		if current == "unstacked" && !opt.LayoutSet {
			desired, item.Layout = "narrow", "narrow" // Auto restacks; it does not flip to wide.
		}
		if current == "partial" || current == "unstacked" || opt.LayoutSet && current != desired {
			if opt.DryRun {
				item.Actions = append(item.Actions, "would layout "+current+" → "+desired)
			} else {
				opt.step(name + ": arranging the " + desired + " layout")
				change, err := openEnsureLayout(host, item.Workspace, target.Collection, desired)
				if err != nil {
					item.Error = err.Error()
					return item
				}
				if change != "unchanged" {
					item.Actions = append(item.Actions, "layout "+change+" ("+desired+")")
					opt.step(name + ": waiting for the panes to settle")
					openWaitWorkspaceIdle(host, item.Workspace)
				}
			}
		} else {
			item.Layout = current // Auto does not flip a narrow or wide workspace.
		}
	}
	if opt.DryRun {
		panes, err := host.Panes(item.Workspace)
		if err != nil {
			item.Error = err.Error()
			return item
		}
		for _, kind := range opt.Tools {
			if openPaneByLabel(panes, kind).ID == "" {
				item.Actions = append(item.Actions, "would add "+kind+" pane")
			}
		}
		if err := openPlanPanes(&item, panes, opt); err != nil {
			item.Error = err.Error()
		}
		return item
	}
	added, err := openEnsureTools(host, item.Workspace, target.Collection, item.Layout, opt.Tools, func(kind string) {
		opt.step(name + ": adding the " + kind + " pane")
	})
	if fresh || len(added) > 0 {
		opt.step(name + ": waiting for the panes to settle")
	}
	if fresh {
		// Tool panes are split after the layout shells, so settle once after
		// the split: the guard then covers every pane, the new ones included.
		openWaitWorkspaceIdle(host, item.Workspace)
	} else {
		for _, pane := range added {
			openWaitIdle(host, pane)
		}
	}
	if len(added) > 0 {
		item.Actions = append(item.Actions, fmt.Sprintf("%d tool pane(s) added", len(added)))
	}
	if err != nil {
		item.Error = err.Error()
		return item
	}
	panes, err := host.Panes(item.Workspace)
	if err != nil {
		item.Error = err.Error()
		return item
	}
	if err := openStartPanes(&item, target, panes, opt); err != nil {
		item.Error = err.Error()
	}
	if opt.Focus && last {
		if err := host.FocusWorkspace(item.Workspace); err != nil {
			item.Error = err.Error()
		}
	}
	if len(item.Actions) == 0 {
		item.Actions = append(item.Actions, "already open")
	}
	return item
}

func openReadEnvironment(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var settings []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found || key == "" {
			return nil, fmt.Errorf("invalid environment line in %s", path)
		}
		// Herdr receives these as environment assignments. Preserve the value
		// exactly as the shell compatibility entry point passes it.
		settings = append(settings, key+"="+value)
	}
	return settings, nil
}

func openCreateWorkspace(target *taba.Context, host terminalHost, name string) error {
	env, err := openWorkspaceEnvironment(target, host.Session(), name)
	if err != nil {
		return err
	}
	_, _, err = host.CreateWorkspace(name, target.Collection, env)
	return err
}

func openWorkspaceEnvironment(target *taba.Context, session, name string) ([]string, error) {
	scope, err := target.ValidateControlRoot()
	if err != nil {
		return nil, err
	}
	var env []string
	for _, file := range []string{".env.collection", ".env.collection.local"} {
		settings, err := openReadEnvironment(filepath.Join(target.Collection, file))
		if err != nil {
			return nil, err
		}
		for _, setting := range settings {
			if strings.HasPrefix(setting, "TABA_CONFIG_ROOT=") || strings.HasPrefix(setting, "WTC_CONFIG_ROOT=") {
				continue
			}
			env = append(env, setting)
		}
	}
	env = append(env, target.BothNames("WTC_CONFIG_ROOT", "'"+scope.Root+"'")...)
	path, err := target.AgentToolchainPath(true)
	if err == nil && path != "" {
		env = append(env, target.BothNames("WTC_TOOLCHAIN_PATH", path)...)
	}
	env = append(env, target.BothNames("WTC_AGENT_NAME", openAgentName(session, name))...)
	return env, nil
}

func openAgentName(session, collection string) string {
	return taba.AgentName(session, collection)
}

func openPaneState(host terminalHost, pane openPaneInfo) (string, error) {
	if pane.ID == "" {
		return "no pane", nil
	}
	argv, err := host.Foreground(pane.ID)
	if err != nil {
		return "unknown", err
	}
	if openShellCommand(argv) {
		if pane.Label == "shell" {
			return "ready", nil
		}
		if pane.Agent != "" && openAgentHolds(pane.AgentStatus) {
			return openHeldAgentState(pane.Agent, pane.AgentStatus, ""), nil
		}
		if pane.Agent != "" {
			return "empty (" + pane.Agent + " exited)", nil
		}
		return "empty", nil
	}
	if pane.Agent != "" {
		return pane.Agent + " " + pane.AgentStatus, nil
	}
	if len(argv) == 0 {
		return "busy", nil
	}
	for _, word := range argv {
		name := filepath.Base(word)
		if strings.HasPrefix(word, "-") || strings.Contains(word, "=") {
			continue
		}
		switch name {
		case "env", "zsh", "bash", "fish", "sh", "nu", "dash", "ksh", "python3", "python", "node", "ruby", "perl":
			continue
		}
		return name, nil
	}
	return filepath.Base(argv[0]), nil
}

func openPaneEmpty(state string) bool {
	return state == "empty" || strings.HasPrefix(state, "empty (")
}

func openAgentHolds(status string) bool {
	return status == "blocked" || status == "working"
}

func openHeldAgentState(kind, status, elsewhere string) string {
	if kind == "" {
		kind = "agent"
	}
	state := kind + " " + status
	if status == "blocked" {
		state = "blocked (" + kind + ")"
	}
	if elsewhere != "" {
		state += " in pane " + elsewhere
	}
	return state
}

func openLabelledPaneState(host terminalHost, opt openOptions, collection string, pane openPaneInfo) (string, error) {
	state, err := openPaneState(host, pane)
	if err != nil || pane.Label != "agent" || pane.ID == "" || !openPaneEmpty(state) {
		return state, err
	}
	lookup, ok := host.(agentLookup)
	if !ok {
		return state, nil
	}
	for _, ref := range []string{pane.ID, openAgentName(opt.Session, collection)} {
		agent, err := lookup.RegisteredAgent(ref)
		if err != nil || agent.Name == "" || !openAgentHolds(agent.Status) {
			continue
		}
		elsewhere := ""
		if agent.Pane != "" && agent.Pane != pane.ID {
			elsewhere = agent.Pane
		}
		return openHeldAgentState(agent.Kind, agent.Status, elsewhere), nil
	}
	return state, nil
}

func openPlanPanes(item *openItem, panes []openPaneInfo, opt openOptions) error {
	host := openHostFor(opt)
	var failures []error
	for _, label := range []string{"agent", "browse", "review", "status"} {
		if label == "review" && !openWants(opt, label) {
			continue
		}
		if label == "agent" && opt.NoAgent || label == "browse" && opt.NoBrowse || label == "status" && opt.NoStatus {
			continue
		}
		pane := openPaneByLabel(panes, label)
		state, err := openLabelledPaneState(host, opt, item.Collection, pane)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", label, err))
			continue
		}
		if openPaneEmpty(state) {
			item.Actions = append(item.Actions, label+" empty → would start")
		}
	}
	return errors.Join(failures...)
}

func openStartPanes(item *openItem, target *taba.Context, panes []openPaneInfo, opt openOptions) error {
	host := openHostFor(opt)
	var failures []error
	for _, label := range []string{"agent", "browse", "shell", "review", "status"} {
		if label == "agent" && opt.NoAgent || label == "browse" && opt.NoBrowse || label == "status" && opt.NoStatus {
			item.Actions = append(item.Actions, label+" skipped")
			continue
		}
		pane := openPaneByLabel(panes, label)
		if pane.ID == "" && (label == "browse" || label == "shell" || label == "review") && !openWants(opt, label) {
			continue // Tool panes come on demand.
		}
		opt.step(filepath.Base(target.Collection) + ": checking the " + label + " pane")
		state, inspectErr := openLabelledPaneState(host, opt, filepath.Base(target.Collection), pane)
		if inspectErr != nil {
			item.Actions = append(item.Actions, label+" inspection failed")
			failures = append(failures, fmt.Errorf("%s: %w", label, inspectErr))
			continue
		}
		switch label {
		case "agent":
			if pane.ID == "" {
				item.Actions = append(item.Actions, "agent no pane")
				failures = append(failures, errors.New("agent pane is missing"))
				continue
			}
			if strings.HasPrefix(state, "blocked (") {
				item.Actions = append(item.Actions, "agent "+state+"; not started: finish its startup in the pane")
				continue
			}
			if !openPaneEmpty(state) {
				item.Actions = append(item.Actions, "agent live ("+state+")")
				continue
			}
			opt.step(filepath.Base(target.Collection) + ": starting the agent")
			delivered, err := openStartAgent(target, opt, pane.ID)
			item.Bootstrap = delivered
			if err != nil {
				failures = append(failures, fmt.Errorf("agent: %w", err))
				var pending *openAgentStartedError
				if errors.As(err, &pending) {
					item.Actions = append(item.Actions, err.Error())
				} else if strings.Contains(err.Error(), "first prompt") {
					item.Actions = append(item.Actions, "agent started; "+err.Error())
				} else {
					item.Actions = append(item.Actions, "agent start failed: "+err.Error())
				}
			} else {
				item.Actions = append(item.Actions, "agent started")
			}
		case "browse", "review", "status":
			if pane.ID == "" {
				item.Actions = append(item.Actions, label+" no pane")
				failures = append(failures, fmt.Errorf("%s pane is missing", label))
				continue
			}
			if !openPaneEmpty(state) {
				item.Actions = append(item.Actions, label+" live ("+state+")")
				continue
			}
			if label == "review" && !openWants(opt, label) {
				item.Actions = append(item.Actions, "review empty (use --add review to restart)")
				continue
			}
			if label == "browse" {
				if _, err := exec.LookPath("nvim"); err != nil {
					item.Actions = append(item.Actions, "browse empty (no nvim)")
					continue
				}
			}
			command := target.CommandName() + " status --tui"
			if label == "browse" {
				command = target.CommandName() + " browse --here"
			}
			if label == "review" {
				var detail string
				var err error
				command, detail, err = openReviewCommand(target)
				if err != nil {
					failures = append(failures, fmt.Errorf("review: %w", err))
					continue
				}
				item.Actions = append(item.Actions, detail)
			}
			if !openPaneIdle(host, pane.ID) {
				item.Actions = append(item.Actions, label+" busy — left alone")
				continue
			}
			opt.step(filepath.Base(target.Collection) + ": starting the " + label + " pane")
			if err := host.Run(pane.ID, command); err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", label, err))
				item.Actions = append(item.Actions, label+" start failed: "+err.Error())
			} else {
				item.Actions = append(item.Actions, label+" started")
			}
		case "shell":
			item.Actions = append(item.Actions, "shell "+state)
			if pane.ID == "" {
				failures = append(failures, errors.New("shell pane is missing"))
			}
		}
	}
	return errors.Join(failures...)
}

func openWants(opt openOptions, kind string) bool {
	for _, tool := range opt.Tools {
		if tool == kind {
			return true
		}
	}
	return false
}

func openStartAgent(target *taba.Context, opt openOptions, pane string) (string, error) {
	kind := opt.Agent
	if kind == "" {
		kind = statusSetting(target, "WTC_AGENT_KIND")
	}
	if kind == "" {
		kind = "claude"
	}
	args := opt.AgentArgs
	configuredArgs := false
	if !opt.AgentArgsSet {
		args = statusSetting(target, "WTC_AGENT_ARGS")
		configuredArgs = args != ""
	}
	if !opt.AgentArgsSet && !configuredArgs && kind == "claude" {
		args = "--dangerously-skip-permissions"
	}
	if kind == "claude" && !opt.NoRemoteControl && !opt.AgentArgsSet && !configuredArgs {
		args += " --remote-control " + openAgentName(opt.Session, filepath.Base(target.Collection))
	}
	host := openHostFor(opt)
	name := openAgentName(opt.Session, filepath.Base(target.Collection))
	argv := strings.Fields(args)
	startPrompt := host.PromptsAtStart(kind)
	delivered := ""
	if startPrompt && !opt.NoFirstPrompt {
		prompt, ok, err := openFirstPrompt(target, opt, kind)
		if err == nil && ok && opt.Bootstrap != "" && !openTypeable(prompt.String()) {
			if err := taba.AppendBootstrap(target.Prompts(), target.Collection, opt.Bootstrap); err != nil {
				return "", fmt.Errorf("the --bootstrap message was not added to HANDOFF.md; no agent started: %w", err)
			}
			delivered = "handoff"
			withoutBootstrap := opt
			withoutBootstrap.Bootstrap = ""
			prompt, ok, err = openFirstPrompt(target, withoutBootstrap, kind)
		}
		if err != nil {
			return delivered, fmt.Errorf("first prompt was not rendered; no agent started: %w", err)
		}
		if ok {
			argv = append(argv, prompt.String())
		}
		if ok && delivered == "" && opt.Bootstrap != "" {
			delivered = "prompt"
		}
	}
	start := func(context.Context) (retry.Outcome, error) {
		err := host.StartAgent(name, kind, pane, argv)
		var failure *openHerdrError
		switch {
		case err == nil:
			return retry.Applied, nil
		case !errors.As(err, &failure):
			return retry.Unknown, err
		case failure.Code == "agent_not_ready":
			// Only a host that keeps agents by name (herdr) can tell
			// whether the start went through; elsewhere the error stands.
			if registry, ok := host.(agentRegistry); ok {
				err = openReconcileStartedAgent(target, registry, name, kind, pane, err)
			}
			var started *openAgentStartedError
			if errors.As(err, &started) {
				return retry.Applied, err
			}
			return retry.Unknown, err
		case failure.Code == "agent_pane_busy" && openPaneIdle(host, pane):
			opt.step(filepath.Base(target.Collection) + ": waiting for the agent pane")
			return retry.Busy, err // A busy shell can settle during cold startup.
		case failure.Code == "agent_pane_busy", failure.Code == "agent_name_taken", failure.Code == "agent_start_failed":
			return retry.Refused, err
		}
		return retry.Unknown, err
	}
	marker := filepath.Join(target.Collection, ".wtc-agent-start.pending")
	occupied := func() (bool, error) {
		argv, err := host.Foreground(pane)
		return err == nil && !openShellCommand(argv), err
	}
	err := retry.Intent{Marker: marker, Done: occupied}.Do(context.Background(), retry.Policy{Every: time.Second, Attempts: 15}, start)
	switch {
	case errors.Is(err, retry.ErrUnresolved):
		return openUndelivered(delivered), fmt.Errorf("an agent start in this collection is in progress or has no confirmed outcome; when no taba open is running, inspect pane %s, then remove %s to allow another start", pane, marker)
	case errors.Is(err, retry.ErrDone):
		return openUndelivered(delivered), fmt.Errorf("another open started a process in pane %s meanwhile; no agent start sent", pane)
	case err != nil:
		return openUndelivered(delivered), err
	}
	if opt.NoFirstPrompt || startPrompt {
		return delivered, nil
	}
	prompt, ok, err := openFirstPrompt(target, opt, kind)
	if err != nil {
		return "", fmt.Errorf("agent started, but first prompt was not rendered: %w", err)
	}
	if !ok {
		return "", nil
	}
	if err := host.SubmitFirstPrompt(pane, prompt); err != nil {
		return "", err
	}
	if opt.Bootstrap == "" {
		return "", nil
	}
	return "prompt", nil
}

func openUndelivered(delivered string) string {
	if delivered == "handoff" {
		return delivered
	}
	return ""
}

func openTypeable(text string) bool {
	return !strings.ContainsFunc(text, unicode.IsControl)
}

func openFirstPrompt(target *taba.Context, opt openOptions, kind string) (prompts.Text, bool, error) {
	if opt.Bootstrap == "" {
		if _, err := os.Stat(filepath.Join(target.Collection, "HANDOFF.md")); err != nil {
			return prompts.Text{}, false, nil
		}
	}
	prompt, err := firstAgentPrompt(target.Prompts(), target.Collection, kind)
	if err != nil || opt.Bootstrap == "" {
		return prompt, err == nil, err
	}
	prompt, err = prompts.Render(target.Prompts(), "launch.first-agent-bootstrap", map[string]string{"start": prompt.String(), "bootstrap": opt.Bootstrap})
	return prompt, err == nil, err
}

// A verified partial launch remains incomplete. Never submit the initial task
// after an interrupted startup: the owner must inspect and finish its UI first.
type openAgentStartedError struct{ State string }

func (e *openAgentStartedError) Error() string {
	return "agent started; " + e.State + "; inspect the agent pane, finish startup manually, and submit the initial task when ready (no first prompt sent)"
}

func openReconcileStartedAgent(target *taba.Context, host agentRegistry, name, kind, pane string, startErr error) error {
	a, b, err := host.AgentIdentity(name, pane)
	if err != nil {
		return fmt.Errorf("%w; %v", startErr, err)
	}
	workspaces, err := host.Workspaces()
	if err != nil {
		return fmt.Errorf("%w; live startup workspace lookup failed: %v", startErr, err)
	}
	workspace := ""
	for _, w := range workspaces {
		if w.Label == filepath.Base(target.Collection) {
			if workspace != "" {
				return fmt.Errorf("%w; ambiguous startup workspace", startErr)
			}
			workspace = w.ID
		}
	}
	matches := func(a openAgentInfo) bool {
		return a.Name == name && a.Kind == kind && a.Pane == pane &&
			a.Terminal != "" && workspace != "" && a.Workspace == workspace &&
			a.Cwd == target.Collection && a.ForegroundCwd == target.Collection
	}
	if !matches(a) || !matches(b) || a.Terminal != b.Terminal {
		return fmt.Errorf("%w; live startup identity could not be verified; inspect the intended pane before retrying", startErr)
	}
	state := "not ready (" + b.Status + ")"
	if b.Status == "blocked" {
		state = "waiting for input"
	}
	if (b.Status == "idle" || b.Status == "done") && b.InteractiveReady && !b.LaunchPending {
		state = "now ready after interrupted startup"
	}
	return &openAgentStartedError{State: state}
}

// startSkill is the orientation skill this collection's pinned CLI rendered:
// taba-start after the skill-name migration, wtc-start before.
func startSkill(collection string) string {
	for _, root := range []string{".claude", ".agents"} {
		if _, err := os.Stat(filepath.Join(collection, root, "skills", "taba-start", "SKILL.md")); err == nil {
			return "taba-start"
		}
	}
	return "wtc-start"
}

// renderedSkill names a taba-* skill the way the collection has it rendered:
// a collection last rendered before the skill-name migration has only wtc-*
// names, so a handoff to it uses the old name.
func renderedSkill(collection, name string) string {
	old, ok := strings.CutPrefix(name, "taba-")
	if !ok {
		return name
	}
	old = "wtc-" + old
	for _, root := range []string{".claude", ".agents"} {
		if _, err := os.Stat(filepath.Join(collection, root, "skills", name, "SKILL.md")); err == nil {
			return name
		}
	}
	for _, root := range []string{".claude", ".agents"} {
		if _, err := os.Stat(filepath.Join(collection, root, "skills", old, "SKILL.md")); err == nil {
			return old
		}
	}
	return name
}

// firstAgentPrompt starts the agent of a new collection on its launch note,
// and says so up front when the collection only reviews someone else's PR.
func firstAgentPrompt(ctx prompts.Context, collection, kind string) (prompts.Text, error) {
	skill := map[string]string{"skill": startSkill(collection)}
	prompt, err := prompts.Render(ctx, "launch.first-agent", skill)
	if kind == "claude" {
		prompt, err = prompts.Render(ctx, "launch.first-agent-slash", skill)
	}
	if err != nil {
		return prompt, err
	}
	if _, ok := taba.ReadReviewMode(collection); ok {
		return prompts.Render(ctx, "launch.first-agent-review", map[string]string{"start": prompt.String()})
	}
	return prompt, nil
}
