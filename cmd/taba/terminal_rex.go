package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"taba.sh/taba/internal/prompts"
	"taba.sh/taba/internal/taba"
)

// rexHost keeps each collection in a Rex session labelled
// "<session>/<collection>"; its Rex windows are tabs and its blocks panes.
type rexHost struct {
	session string
	// ctx bounds every rex call; nil is no bound beyond each call's own.
	ctx context.Context
}

func (h *rexHost) Kind() string    { return "rex" }
func (h *rexHost) Session() string { return h.session }

func rexCommand() (string, error) {
	if path, err := exec.LookPath("rex"); err == nil {
		return path, nil
	}
	if dir := os.Getenv("REX_BIN_DIR"); dir != "" {
		path := filepath.Join(dir, "rex")
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", errors.New("rex not found on PATH")
}

func (h *rexHost) rex(args ...string) ([]byte, error) {
	binary, err := rexCommand()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(cmp.Or(h.ctx, context.Background()), 35*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, binary, append([]string{"--autostart=false"}, args...)...)
	command.Env = withoutCallerBlock(os.Environ())
	var stderr strings.Builder
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil {
		// Only rex's own message: what it printed to stdout before failing
		// can be pane contents (capture), which may hold secrets.
		return out, fmt.Errorf("rex %s: %w: %s", rexShownArgs(args), err, rexScrubbed(strings.TrimSpace(stderr.String()), args))
	}
	return out, nil
}

// rexShownArgs is how a failed rex call appears in an error. Everything
// after "--" (the pane command with its environment, or text sent to a pane)
// and JSON payloads (pasted prompts) can hold secrets, so they are elided.
func rexShownArgs(args []string) string {
	shown := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "--" {
			shown = append(shown, "-- …")
			break
		}
		if strings.HasPrefix(arg, "{") {
			arg = "{…}"
		}
		shown = append(shown, arg)
	}
	return strings.Join(shown, " ")
}

// rexScrubbed removes from rex's message the secrets the shown arguments
// hide, in case rex quotes a parameter it rejected: environment values and
// text sent to a pane after "--", and the strings in JSON payloads other than
// ids. Each is removed as written, line by line, and in its quoted and JSON
// encodings. Program paths and ids stay, so the message still says what failed.
func rexScrubbed(message string, args []string) string {
	var hidden []string
	for i, arg := range args {
		if arg == "--" {
			for _, word := range args[i+1:] {
				if key, value, ok := strings.Cut(word, "="); ok && key != "" && !strings.ContainsAny(key, " /\x15") {
					hidden = append(hidden, value)
				} else if len(args) > 0 && args[0] == "send" {
					hidden = append(hidden, word)
				}
			}
			break
		}
		if strings.HasPrefix(arg, "{") {
			var payload any
			if json.Unmarshal([]byte(arg), &payload) == nil {
				hidden = append(hidden, rexJSONStrings("", payload)...)
			} else {
				hidden = append(hidden, arg)
			}
		}
	}
	var forms []string
	for _, value := range hidden {
		pieces := append([]string{value}, strings.FieldsFunc(value, func(r rune) bool { return r == '\n' || r == '\r' || r == '\x15' })...)
		for _, piece := range pieces {
			encoded, _ := json.Marshal(piece)
			quoted := strconv.Quote(piece)
			forms = append(forms, piece, string(encoded[1:len(encoded)-1]), quoted[1:len(quoted)-1])
		}
	}
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) })
	for _, form := range forms {
		if len(strings.TrimSpace(form)) >= 3 {
			message = strings.ReplaceAll(message, form, "…")
		}
	}
	return message
}

// rexJSONStrings lists a payload's strings except ids, which taba makes up.
func rexJSONStrings(key string, value any) []string {
	switch v := value.(type) {
	case string:
		if key == "id" || strings.HasSuffix(key, "_id") || key == "type" {
			return nil
		}
		return []string{v}
	case map[string]any:
		var all []string
		for k, item := range v {
			all = append(all, rexJSONStrings(k, item)...)
		}
		return all
	case []any:
		var all []string
		for _, item := range v {
			all = append(all, rexJSONStrings(key, item)...)
		}
		return all
	}
	return nil
}

// withoutCallerBlock drops REX_BLOCK, which would make rex resolve names in
// the caller's own session rather than the session taba addresses.
func withoutCallerBlock(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(setting string) bool { return strings.HasPrefix(setting, "REX_BLOCK=") })
}

// rexUnreachable: rex exits 4 when no server answers.
func rexUnreachable(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 4
}

// rexGone: rex exits 3 for a block that no longer exists.
func rexGone(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 3
}

func (h *rexHost) rexJSON(result any, args ...string) error {
	out, err := h.rex(args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, result); err != nil {
		return fmt.Errorf("rex %s returned invalid JSON: %w", rexShownArgs(args), err)
	}
	return nil
}

func (h *rexHost) blockCall(result any, pane, method string) error {
	return h.rexJSON(result, "block", "call", "-b", pane, method)
}

func (h *rexHost) Available() error {
	_, err := rexCommand()
	return err
}

func (h *rexHost) Running() bool {
	_, err := h.rex("ls", "--json")
	return err == nil
}

func (h *rexHost) EnsureRunning() error {
	if h.Running() {
		return nil
	}
	return errors.New("the Rex server is not running; start Rex first")
}

func (h *rexHost) AttachHint() string {
	return "Rex session " + h.session + " (a tab per collection)"
}

type rexSessionInfo struct {
	ID    string `json:"session_id"`
	Label string `json:"label"`
}

func (h *rexHost) sessions() ([]rexSessionInfo, error) {
	var listing struct {
		Sessions []rexSessionInfo `json:"sessions"`
	}
	err := h.rexJSON(&listing, "ls", "--json")
	return listing.Sessions, err
}

// One Rex session per project holds every collection, so a Rex sidebar lists
// the collections as one flat list of tabs. A collection's first tab carries
// its name; any other tab it has is "<collection>/<tab>", next to it. The
// workspace ID taba uses is the first tab's window ID.

// rexTabOwner splits a window label into its collection and tab.
func rexTabOwner(label string) (collection, tab string) {
	if name, rest, ok := strings.Cut(label, "/"); ok {
		return name, rest
	}
	return label, "main"
}

// rexTabLabel is the window label of a collection's tab.
func rexTabLabel(collection, tab string) string {
	if tab == "main" {
		return collection
	}
	return collection + "/" + tab
}

// rexLegacySessionLabel is the session label of a collection opened before
// a project shared one Rex session.
func rexLegacySessionLabel(project, collection string) string {
	return project + "/" + collection
}

// project is the ID of the Rex session that holds this project's
// collections, or "" when there is none yet.
func (h *rexHost) project() (string, error) {
	sessions, err := h.sessions()
	if err != nil {
		return "", err
	}
	for _, session := range sessions {
		if session.Label == h.session {
			return session.ID, nil
		}
	}
	return "", nil
}

// workspaceView is the project session's view, reduced to the windows of the
// collection whose first tab is workspace.
func (h *rexHost) workspaceView(workspace string) (session, collection string, view rexView, err error) {
	if session, err = h.project(); err != nil {
		return "", "", rexView{}, err
	}
	if session == "" {
		return "", "", rexView{}, fmt.Errorf("no Rex session %s", h.session)
	}
	if view, err = h.view(session); err != nil {
		return "", "", rexView{}, err
	}
	for _, window := range view.Windows {
		if window.ID == workspace {
			collection, _ = rexTabOwner(window.Label)
		}
	}
	if collection == "" {
		return "", "", rexView{}, fmt.Errorf("no Rex tab %s in session %s", workspace, h.session)
	}
	windows := view.Windows[:0:0]
	for _, window := range view.Windows {
		if owner, _ := rexTabOwner(window.Label); owner == collection {
			windows = append(windows, window)
		}
	}
	view.Windows = windows
	return session, collection, view, nil
}

func (h *rexHost) Workspaces() ([]openWorkspaceInfo, error) {
	workspaces := []openWorkspaceInfo{}
	session, err := h.project()
	if err != nil || session == "" {
		return workspaces, err
	}
	view, err := h.view(session)
	if err != nil {
		return nil, err
	}
	for _, window := range view.Windows {
		if window.Label != "" && !strings.Contains(window.Label, "/") {
			workspaces = append(workspaces, openWorkspaceInfo{Label: window.Label, ID: window.ID})
		}
	}
	return workspaces, nil
}

func rexLoginShell() string {
	if shell := os.Getenv("SHELL"); filepath.IsAbs(shell) {
		return shell
	}
	return "/bin/sh"
}

// rexTerminal: a Rex terminal takes no environment, and env(1) passes its
// arguments on unchanged, the literal values herdr's --env sets.
func rexTerminal(cwd string, env []string) []string {
	args := []string{"-c", cwd, "--json"}
	if len(env) == 0 {
		return args
	}
	args = append(args, "--shell=none", "--", "/usr/bin/env")
	return append(append(args, env...), rexLoginShell(), "-l")
}

func (h *rexHost) collectionEnvironment(cwd string) ([]string, error) {
	target, err := taba.OpenCollection(cwd)
	if err != nil || target.Collection != cwd {
		return nil, nil //nolint:nilerr // Not a collection: a plain shell.
	}
	return openWorkspaceEnvironment(target, h.session, filepath.Base(cwd))
}

type rexCreated struct {
	SessionID      string   `json:"session_id"`
	WindowID       string   `json:"window_id"`
	BlockIDs       []string `json:"block_ids"`
	InitialWindows []struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	} `json:"initial_windows"`
}

func (c rexCreated) window() string {
	if c.WindowID != "" {
		return c.WindowID
	}
	if len(c.InitialWindows) > 0 {
		return c.InitialWindows[0].WindowID
	}
	return ""
}

func (c rexCreated) block() string {
	if len(c.BlockIDs) > 0 {
		return c.BlockIDs[0]
	}
	if len(c.InitialWindows) > 0 && len(c.InitialWindows[0].BlockIDs) > 0 {
		return c.InitialWindows[0].BlockIDs[0]
	}
	return ""
}

// Rex would call a new block "shell", the shell tool pane's label.
const rexUnassignedPane = "pane"

// CreateWorkspace adds the collection's tab to the project session, creating
// that session with it the first time.
func (h *rexHost) CreateWorkspace(label, cwd string, env []string) (string, string, error) {
	sessions, err := h.sessions()
	if err != nil {
		return "", "", err
	}
	session := ""
	for _, s := range sessions {
		switch s.Label {
		case h.session:
			session = s.ID
		case rexLegacySessionLabel(h.session, label):
			// Its agent still runs there; a new tab would start a second one.
			return "", "", fmt.Errorf("Rex session %q holds %s in the old layout (a session per collection); close it first (rex close %s), then open again", s.Label, label, s.ID)
		}
	}
	var args []string
	if session == "" {
		args = append([]string{"new", h.session, "--window", label}, rexTerminal(cwd, env)...)
	} else {
		args = append([]string{"window", "new", label, "-s", session, "--focus=false"}, rexTerminal(cwd, env)...)
	}
	var created rexCreated
	if err := h.rexJSON(&created, args...); err != nil {
		return "", "", err
	}
	window, pane := created.window(), created.block()
	if window == "" || pane == "" {
		return window, pane, errors.New("rex created a tab without a window and block ID")
	}
	return window, pane, h.RenamePane(pane, rexUnassignedPane)
}

// CloseWorkspace closes the collection's tabs; the project session stays for
// the other collections.
func (h *rexHost) CloseWorkspace(workspace string) error {
	_, _, view, err := h.workspaceView(workspace)
	if err != nil {
		return err
	}
	args := []string{"window", "close"}
	for _, window := range view.Windows {
		args = append(args, window.ID)
	}
	_, err = h.rex(args...)
	return err
}

func (h *rexHost) FocusWorkspace(workspace string) error {
	session, _, _, err := h.workspaceView(workspace)
	if err != nil {
		return err
	}
	if _, err := h.rex("do", "session.select", "session_id="+session); err != nil {
		return fmt.Errorf("the Rex app did not show the session (it needs Remote Control): %w", err)
	}
	return h.focusWindow(session, workspace)
}

func (h *rexHost) focusWindow(session, window string) error {
	payload, err := json.Marshal(map[string]string{"session_id": session, "window_id": window})
	if err != nil {
		return err
	}
	_, err = h.rex("api", "call", "session.focus_window", string(payload))
	return err
}

type rexLayoutNode struct {
	Rect  []float64 `json:"rect"`
	Block string    `json:"block_id"`
	Split *struct {
		Before *rexLayoutNode `json:"before"`
		After  *rexLayoutNode `json:"after"`
	} `json:"split"`
}

type rexBlock struct {
	ID    string `json:"block_id"`
	Label string `json:"label"`
	Owner string `json:"owner"`
}

type rexWindow struct {
	ID      string `json:"window_id"`
	Label   string `json:"label"`
	Focused string `json:"focused_block_id"`
	Layers  []struct {
		Kind   string         `json:"kind"`
		Layout *rexLayoutNode `json:"layout"`
		Blocks []rexBlock     `json:"blocks"`
	} `json:"layers"`
}

type rexView struct {
	ActiveWindow string      `json:"active_window_id"`
	Windows      []rexWindow `json:"windows"`
}

func (v rexView) hasWindow(id string) bool {
	return slices.ContainsFunc(v.Windows, func(w rexWindow) bool { return w.ID == id })
}

func (h *rexHost) view(workspace string) (rexView, error) {
	var view rexView
	err := h.rexJSON(&view, "session", "inspect", workspace, "--json")
	return view, err
}

func (h *rexHost) Tabs(workspace string) ([]openTabInfo, error) {
	_, _, view, err := h.workspaceView(workspace)
	if err != nil {
		return nil, err
	}
	tabs := []openTabInfo{}
	for _, window := range view.Windows {
		_, tab := rexTabOwner(window.Label)
		tabs = append(tabs, openTabInfo{Label: tab, ID: window.ID})
	}
	return tabs, nil
}

func (h *rexHost) CreateTab(workspace, cwd, label string, env []string) (string, error) {
	if env == nil {
		var err error
		if env, err = h.collectionEnvironment(cwd); err != nil {
			return "", err
		}
	}
	session, collection, _, err := h.workspaceView(workspace)
	if err != nil {
		return "", err
	}
	var created rexCreated
	args := append([]string{"window", "new", rexTabLabel(collection, label), "-s", session, "--focus=false"}, rexTerminal(cwd, env)...)
	if err := h.rexJSON(&created, args...); err != nil {
		return "", err
	}
	pane := created.block()
	if pane == "" {
		return "", errors.New("rex created a window without a block ID")
	}
	return pane, h.RenamePane(pane, rexUnassignedPane)
}

// RenameTab keeps the tab with its collection: "main" is the collection's
// name, any other tab "<collection>/<label>".
func (h *rexHost) RenameTab(tab, label string) error {
	var inspected struct {
		Label string `json:"label"`
	}
	if err := h.rexJSON(&inspected, "window", "inspect", tab, "--json"); err != nil {
		return err
	}
	collection, _ := rexTabOwner(inspected.Label)
	if collection == "" {
		return fmt.Errorf("rex tab %s has no collection label", tab)
	}
	_, err := h.rex("window", "rename", tab, rexTabLabel(collection, label))
	return err
}

func (h *rexHost) Panes(workspace string) ([]openPaneInfo, error) {
	panes := []openPaneInfo{}
	err := h.eachLiveBlock(workspace, func(view rexView, window rexWindow, block rexBlock) (bool, error) {
		pane := openPaneInfo{Label: block.Label, ID: block.ID, TabID: window.ID}
		pane.Focused = window.ID == view.ActiveWindow && window.Focused == block.ID && rexShownInApp(block)
		var err error
		if pane.Agent, pane.AgentStatus, err = h.agentState(block.ID); err != nil {
			return false, fmt.Errorf("cannot tell whether pane %s runs an agent: %w", block.ID, err)
		}
		panes = append(panes, pane)
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return panes, nil
}

// eachLiveBlock visits the workspace's blocks until visit is done, skipping a
// block that closed after the workspace was inspected.
func (h *rexHost) eachLiveBlock(workspace string, visit func(rexView, rexWindow, rexBlock) (done bool, err error)) error {
	_, _, view, err := h.workspaceView(workspace)
	if err != nil {
		return err
	}
	for _, window := range view.Windows {
		for _, layer := range window.Layers {
			for _, block := range layer.Blocks {
				done, err := visit(view, window, block)
				if rexGone(err) {
					continue
				}
				if err != nil || done {
					return err
				}
			}
		}
	}
	return nil
}

// rexTabaOpened: a collection tab holds a pane taba labelled; a tab Rex or
// the person opened holds only Rex's own labels.
func rexTabaOpened(window rexWindow) bool {
	for _, layer := range window.Layers {
		for _, block := range layer.Blocks {
			switch block.Label {
			case "agent", "status", "browse", "review", rexUnassignedPane:
				return true
			}
		}
	}
	return false
}

// rexShownInApp: every Rex window has a focused block, but only a session an
// app has open can hold the person's focus, and the app owns all its blocks.
func rexShownInApp(block rexBlock) bool {
	return block.Owner != ""
}

type rexProcessInfo struct {
	PID        int    `json:"pid"`
	Name       string `json:"name"`
	Argv0      string `json:"argv0"`
	Script     string `json:"script"`
	InvokedVia string `json:"invoked_path"`
}

type rexProcess struct {
	Child      *rexProcessInfo  `json:"child"`
	Foreground *rexProcessInfo  `json:"foreground"`
	Ancestors  []rexProcessInfo `json:"ancestors"`
}

func (h *rexHost) process(pane string) (rexProcess, error) {
	var process rexProcess
	err := h.blockCall(&process, pane, "process")
	return process, err
}

var rexAgentPrograms = map[string]string{"claude": "claude", "codex": "codex", "gemini": "gemini", "opencode": "opencode", "cursor": "cursor-agent", "pi": "pi", "agy": "agy"}

// rexPromptArgumentKinds open an interactive session on a prompt argument.
var rexPromptArgumentKinds = []string{"claude", "codex"}

func rexAgentKind(process *rexProcessInfo) string {
	if process == nil {
		return ""
	}
	for _, name := range []string{process.Argv0, process.Script, process.InvokedVia, process.Name} {
		program := filepath.Base(strings.TrimPrefix(name, "-"))
		for kind, agent := range rexAgentPrograms {
			if program == agent {
				return kind
			}
		}
	}
	switch {
	case strings.Contains(process.Script, "claude-code"):
		return "claude"
	case strings.Contains(process.Script, "codex"):
		return "codex"
	}
	return ""
}

// agentState is "unknown" for an agent that reports no OSC 7501 state.
func (h *rexHost) agentState(pane string) (kind, state string, err error) {
	process, err := h.process(pane)
	if err != nil {
		return "", "", err
	}
	kind = rexAgentKind(process.Foreground)
	if kind == "" {
		return "", "", nil
	}
	var status struct {
		Records []struct {
			State string `json:"state"`
			Owner *struct {
				PID  int    `json:"pid"`
				Name string `json:"name"`
			} `json:"owner"`
		} `json:"records"`
	}
	if err := h.blockCall(&status, pane, "program_status"); err != nil {
		return "", "", err
	}
	for _, record := range status.Records {
		if record.Owner == nil || record.Owner.PID != process.Foreground.PID || record.Owner.Name != process.Foreground.Name {
			continue
		}
		switch record.State {
		case "working", "blocked", "done", "error", "idle":
			return kind, record.State, nil
		}
		return kind, "idle", nil
	}
	return kind, "unknown", nil
}

func (h *rexHost) PaneTab(pane string) string {
	var inspected struct {
		Block struct {
			WindowID string `json:"window_id"`
		} `json:"block"`
	}
	if h.rexJSON(&inspected, "block", "inspect", pane, "--json") != nil {
		return ""
	}
	return inspected.Block.WindowID
}

func (h *rexHost) paneSession(pane string) (string, error) {
	var inspected struct {
		SessionID string `json:"session_id"`
	}
	if err := h.rexJSON(&inspected, "block", "inspect", pane, "--json"); err != nil {
		return "", err
	}
	if inspected.SessionID == "" {
		return "", fmt.Errorf("cannot find the Rex session of pane %s", pane)
	}
	return inspected.SessionID, nil
}

func rexDirection(direction string) string {
	if direction == "down" {
		return "below"
	}
	return direction
}

// rexPercent turns herdr's ratio, the share the existing pane keeps, into the
// percentage Rex gives the new or moved pane.
func rexPercent(ratio string) string {
	value, err := strconv.ParseFloat(ratio, 64)
	if err != nil || value <= 0 || value >= 1 {
		return "50"
	}
	return strconv.Itoa(int(math.Round((1 - value) * 100)))
}

func (h *rexHost) Split(pane, direction, ratio, cwd string) (string, error) {
	env, err := h.collectionEnvironment(cwd)
	if err != nil {
		return "", err
	}
	var created rexCreated
	args := append([]string{"split", "-b", pane, "--split", rexDirection(direction), "--ratio", rexPercent(ratio), "--label", rexUnassignedPane, "--focus=false"}, rexTerminal(cwd, env)...)
	if err := h.rexJSON(&created, args...); err != nil {
		return "", err
	}
	if created.block() == "" {
		return "", fmt.Errorf("rex did not return a block id after splitting %s", pane)
	}
	return created.block(), nil
}

func (h *rexHost) RenamePane(pane, label string) error {
	_, err := h.rex("block", "rename", pane, label)
	return err
}

// MovePaneToNewTab moves pane beside a placeholder in a new tab, then closes
// the placeholder: Rex places a block only next to another one.
func (h *rexHost) MovePaneToNewTab(workspace, pane, label string) error {
	session, collection, _, err := h.workspaceView(workspace)
	if err != nil {
		return err
	}
	return h.keepingActiveWindow(session, func() error {
		var created rexCreated
		if err := h.rexJSON(&created, "window", "new", rexTabLabel(collection, label), "-s", session, "--focus=false", "--json"); err != nil {
			return err
		}
		placeholder := created.block()
		if placeholder == "" {
			return errors.New("rex created a window without a block ID")
		}
		if _, err := h.rex("move", pane, "right", placeholder, "-s", session); err != nil {
			return errors.Join(err, h.ClosePane(placeholder))
		}
		return h.ClosePane(placeholder)
	})
}

func (h *rexHost) MovePane(pane, tab, direction, target, ratio string) error {
	session, err := h.paneSession(target)
	if err != nil {
		return err
	}
	return h.keepingActiveWindow(session, func() error {
		_, err := h.rex("move", pane, rexDirection(direction), target, "--ratio", rexPercent(ratio), "-s", session)
		return err
	})
}

// keepingActiveWindow undoes the switch Rex makes when a focused block moves
// to another window, so a repair does not change what an app shows.
func (h *rexHost) keepingActiveWindow(session string, move func() error) error {
	before, err := h.view(session)
	if err != nil {
		return err
	}
	if err := move(); err != nil {
		return err
	}
	after, err := h.view(session)
	if err != nil || after.ActiveWindow == before.ActiveWindow || !after.hasWindow(before.ActiveWindow) {
		return err
	}
	return h.focusWindow(session, before.ActiveWindow)
}

func (h *rexHost) ClosePane(pane string) error {
	_, err := h.rex("block", "close", pane)
	return err
}

// Run types command in one write, behind a Ctrl-U that clears whatever an
// earlier write left on the prompt line.
func (h *rexHost) Run(pane, command string) error {
	_, err := h.rex("send", "-b", pane, "--", "\x15"+command+"\r")
	return err
}

func (h *rexHost) Foreground(pane string) ([]string, error) {
	process, err := h.process(pane)
	if err != nil {
		return nil, err
	}
	if process.Foreground == nil {
		return nil, fmt.Errorf("foreground process unavailable for pane %s", pane)
	}
	return rexArgv(*process.Foreground), nil
}

// rexArgv takes the arguments Rex withholds from ps.
func rexArgv(process rexProcessInfo) []string {
	name := cmp.Or(process.Argv0, process.Name)
	out, err := exec.Command("ps", "-ww", "-o", "args=", "-p", strconv.Itoa(process.PID)).Output()
	if args, found := strings.CutPrefix(strings.TrimSpace(string(out)), name); err == nil && found {
		return append([]string{name}, strings.Fields(args)...)
	}
	if process.Script != "" {
		return []string{name, process.Script}
	}
	return []string{name}
}

func (h *rexHost) ProcessIDs(pane string) (map[int]bool, error) {
	process, err := h.process(pane)
	if err != nil {
		return nil, err
	}
	pids := map[int]bool{}
	for _, info := range append([]*rexProcessInfo{process.Child, process.Foreground}, rexPointers(process.Ancestors)...) {
		if info != nil {
			pids[info.PID] = true
		}
	}
	return withDescendants(pids)
}

func rexPointers(processes []rexProcessInfo) []*rexProcessInfo {
	pointers := make([]*rexProcessInfo, len(processes))
	for i := range processes {
		pointers[i] = &processes[i]
	}
	return pointers
}

func withDescendants(pids map[int]bool) (map[int]bool, error) {
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=").Output()
	if err != nil {
		return nil, fmt.Errorf("cannot list processes: %w", err)
	}
	children := map[int][]int{}
	for _, line := range strings.Split(string(out), "\n") {
		var pid, parent int
		if _, err := fmt.Sscan(line, &pid, &parent); err == nil {
			children[parent] = append(children[parent], pid)
		}
	}
	queue := slices.Collect(maps.Keys(pids))
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		for _, child := range children[pid] {
			if !pids[child] {
				pids[child] = true
				queue = append(queue, child)
			}
		}
	}
	return pids, nil
}

func (h *rexHost) Layouts(workspace string) ([]openTabLayout, error) {
	_, _, view, err := h.workspaceView(workspace)
	if err != nil {
		return nil, err
	}
	var layouts []openTabLayout
	for _, window := range view.Windows {
		tab := openTabLayout{TabID: window.ID}
		for _, layer := range window.Layers {
			if layer.Kind == "tiled" {
				tab.Panes = rexRects(layer.Layout, tab.Panes)
			}
		}
		layouts = append(layouts, tab)
	}
	return layouts, nil
}

func rexRects(node *rexLayoutNode, rects []openPaneRect) []openPaneRect {
	if node == nil {
		return rects
	}
	if node.Block != "" && len(node.Rect) >= 2 {
		return append(rects, openPaneRect{ID: node.Block, X: int(math.Round(node.Rect[0] * 10000)), Y: int(math.Round(node.Rect[1] * 10000))})
	}
	if node.Split != nil {
		rects = rexRects(node.Split.Before, rects)
		rects = rexRects(node.Split.After, rects)
	}
	return rects
}

// SessionWidth estimates the caller's window width in columns from its pane's
// columns and the pane's share of the layout; without that share it is the
// pane's own columns.
func (h *rexHost) SessionWidth() int {
	block := os.Getenv("REX_BLOCK")
	if block == "" {
		return 0
	}
	var size struct {
		Columns int `json:"columns"`
	}
	if h.blockCall(&size, block, "size") != nil || size.Columns <= 0 {
		return 0
	}
	session, err := h.paneSession(block)
	if err != nil {
		return 0
	}
	view, err := h.view(session)
	if err != nil {
		return 0
	}
	for _, window := range view.Windows {
		for _, layer := range window.Layers {
			if node := rexFind(layer.Layout, block); node != nil && len(node.Rect) >= 3 && node.Rect[2] > 0 {
				return int(math.Round(float64(size.Columns) / node.Rect[2]))
			}
		}
	}
	return size.Columns
}

func rexFind(node *rexLayoutNode, block string) *rexLayoutNode {
	if node == nil {
		return nil
	}
	if node.Block == block {
		return node
	}
	if node.Split != nil {
		if found := rexFind(node.Split.Before, block); found != nil {
			return found
		}
		return rexFind(node.Split.After, block)
	}
	return nil
}

func (h *rexHost) PromptsAtStart(kind string) bool {
	return slices.Contains(rexPromptArgumentKinds, kind)
}

// StartAgent types the agent's command at the shell prompt, so the shell
// returns when the agent exits and a later open can start it again.
func (h *rexHost) StartAgent(name, kind, pane string, args []string) error {
	program := rexAgentPrograms[kind]
	if program == "" {
		return fmt.Errorf("taba cannot start agent kind %q in Rex; known kinds: %s", kind, strings.Join(slices.Sorted(maps.Keys(rexAgentPrograms)), ", "))
	}
	words := []string{shellQuote(program)}
	for _, arg := range args {
		words = append(words, shellQuote(arg))
	}
	return h.Run(pane, strings.Join(words, " "))
}

func (h *rexHost) PromptAgent(pane string, text prompts.Text) error {
	payload, err := json.Marshal(map[string]any{"block_id": pane, "event": map[string]any{"type": "paste", "payload": map[string]string{"text": text.String()}}})
	if err != nil {
		return err
	}
	session, err := h.paneSession(pane)
	if err != nil {
		return err
	}
	if _, err := h.rex("api", "call", "-s", session, "block.event", string(payload)); err != nil {
		return err
	}
	_, err = h.rex("send-key", "-b", pane, "enter")
	return err
}

func (h *rexHost) SubmitFirstPrompt(string, prompts.Text) error {
	return errors.New("first prompt not sent: Rex cannot tell when this agent takes input; submit the initial task in its pane")
}

func (h *rexHost) Here() (openHostLocation, bool) {
	block := os.Getenv("REX_BLOCK")
	if block == "" {
		return openHostLocation{}, false
	}
	session, err := h.paneSession(block)
	if err != nil {
		return openHostLocation{}, false
	}
	// The caller's collection is the owner of its tab; its workspace is that
	// collection's first tab in the project session.
	view, err := h.view(session)
	if err != nil {
		return openHostLocation{}, false
	}
	sessionLabel := ""
	if sessions, err := h.sessions(); err == nil {
		for _, s := range sessions {
			if s.ID == session {
				sessionLabel = s.Label
			}
		}
	}
	tab := h.PaneTab(block)
	collection := ""
	for _, window := range view.Windows {
		if window.ID == tab {
			collection, _ = rexTabOwner(window.Label)
		}
	}
	for _, window := range view.Windows {
		if collection != "" && window.Label == collection && sessionLabel != "" && rexTabaOpened(window) {
			return openHostLocation{Session: sessionLabel, Workspace: window.ID, Pane: block}, true
		}
	}
	// A Rex terminal taba did not open is a plain terminal, as one outside herdr.
	return openHostLocation{}, false
}

func (h *rexHost) SessionPanes() []openSessionPanes {
	sessions, err := h.sessions()
	if err != nil {
		return nil
	}
	var all []openSessionPanes
	for _, session := range sessions {
		view, err := h.view(session.ID)
		if err != nil {
			continue
		}
		entry := openSessionPanes{Session: session.Label}
		for _, window := range view.Windows {
			for _, layer := range window.Layers {
				for _, block := range layer.Blocks {
					entry.Panes = append(entry.Panes, openPaneInfo{Label: block.Label, ID: block.ID, TabID: window.ID})
				}
			}
		}
		all = append(all, entry)
	}
	return all
}

func (h *rexHost) VisibleText(pane string) (string, error) {
	var size struct {
		Rows int `json:"rows"`
	}
	if err := h.blockCall(&size, pane, "size"); err != nil {
		return "", err
	}
	out, err := h.rex("capture", "-b", pane)
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-size.Rows):], "\n"), nil
}
