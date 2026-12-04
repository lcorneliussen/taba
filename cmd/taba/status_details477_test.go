package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"taba.sh/taba/internal/taba"
)

const statusDetails477LongError = "synthetic upstream refused the connection while negotiating the session; the provider returned a long explanation that does not fit any table cell and keeps going for a while"

// statusDetails477Fixture is a synthetic collection with every problem the
// issue names: shared runner startup, a long error, expired login, refused
// configuration, no answer and a failed tunnel task. wtc.RuntimeDiagnose,
// the code status uses, diagnoses every item except the three runner-starting
// ones: their diagnosis is written here as the runner read records it (and
// JSON carries it), since that flag is internal to the read.
func statusDetails477Fixture() []taba.RuntimeItem {
	starting := func(path, group, kind string) taba.RuntimeItem {
		return taba.RuntimeItem{Collection: "task", Repo: "widget", Dir: "widget", Path: path, Group: group, Kind: kind, State: "checking",
			Reason:    "runner reports starting; task state is unavailable",
			Diagnosis: &taba.RuntimeDiagnosis{Cause: taba.DiagnosisRunnerStarting, Scope: taba.DiagnosisScopeRunner, Detail: "runner reports starting; task state is unavailable", Next: taba.DiagnosisNextInspect, Target: "task"}}
	}
	item := func(item taba.RuntimeItem) taba.RuntimeItem {
		item.Collection, item.Repo, item.Dir = "task", "widget", "widget"
		return item
	}
	return taba.RuntimeDiagnose([]taba.RuntimeItem{
		starting("widget/web/server", "widget/web", "service"),
		starting("widget/web/tunnel-preview", "widget/web", "endpoint"),
		starting("widget/docs/server", "widget/docs", "service"),
		item(taba.RuntimeItem{Path: "widget/api/server", Group: "widget/api", Kind: "service", State: "ready", URL: "http://127.0.0.1:3100", Answering: "no", AnswerDetail: "HTTP 502"}),
		item(taba.RuntimeItem{Path: "widget/api/tunnel-share", Group: "widget/api", Kind: "endpoint", Provider: "tailscale", Exposure: taba.ExposureTailnet, State: "ready", URL: "https://node.synthetic.ts.net", Login: "synthetic key expired; run the provider's login"}),
		item(taba.RuntimeItem{Path: "widget/admin/tunnel-public", Group: "widget/admin", Kind: "endpoint", Provider: "cloudflare", Exposure: taba.ExposurePublic, State: "failed", Error: statusDetails477LongError}),
		item(taba.RuntimeItem{Path: "widget/admin/server", Group: "widget/admin", Kind: "service", State: "ready", URL: "http://127.0.0.1:3200", Answering: "yes"}),
		// A repository's refused declarations, as discovery reports them.
		{Collection: "task", Dir: "widget", Path: "widget/@declarations", Group: "widget", Kind: "configuration", State: "unknown", Error: "unsupported desired tunnel access"},
	})
}

func statusDetails477Services(t *testing.T, lines []string) []string {
	t.Helper()
	var rows []string
	in := false
	for _, line := range lines {
		plain := ansi.Strip(line)
		switch {
		case strings.HasPrefix(plain, "SERVICES"):
			in = true
		case in && strings.HasPrefix(plain, "KEY"):
		case in && strings.TrimSpace(plain) == "":
			return rows
		case in:
			rows = append(rows, plain)
		}
	}
	return rows
}

// Rows stay one line per service at narrow and wide widths: short states,
// no evidence prose, distinct tunnel identity and access.
func TestStatusRuntimeRowsStayCompact477(t *testing.T) {
	snapshot := taba.StatusSnapshot{Collection: "task", Runtime: statusDetails477Fixture()}
	for _, width := range []int{48, 80, 160, 240} {
		lines := statusTUIRuntimeLines(snapshot, width, true)
		rows := statusDetails477Services(t, lines)
		if len(rows) != len(statusRuntimeGroups(snapshot)) {
			t.Fatalf("width %d: %d rows for %d services:\n%s", width, len(rows), len(statusRuntimeGroups(snapshot)), strings.Join(rows, "\n"))
		}
		for _, row := range rows {
			if ansi.StringWidth(row) > width {
				t.Errorf("width %d: row overflows: %q", width, row)
			}
			for _, prose := range []string{"runner reports", "task state is unavailable", "synthetic upstream", "HTTP 502", "key expired", "unsupported desired"} {
				if strings.Contains(row, prose) {
					t.Errorf("width %d: row carries evidence %q: %q", width, prose, row)
				}
			}
		}
		if width < 160 {
			continue
		}
		want := map[string][]string{
			"web":    {"checking"},
			"api":    {"login", "tailscale"},
			"admin":  {"failed", "cloudflare", "[public]"},
			"widget": {"config error"},
		}
		for name, words := range want {
			found := false
			for _, row := range rows {
				if strings.Contains(row, "widget "+name+" ") {
					found = true
					for _, word := range words {
						if !strings.Contains(row, word) {
							t.Errorf("width %d: %s row lacks %q: %q", width, name, word, row)
						}
					}
				}
			}
			if !found {
				t.Errorf("width %d: no %s row", width, name)
			}
		}
		// A runner that is starting is not a confirmed starting tunnel, and a
		// public address is not health.
		for _, row := range rows {
			if strings.Contains(row, " web ") && (strings.Contains(row, "starting") || strings.Contains(row, "ready")) {
				t.Errorf("runner startup shown as task state: %q", row)
			}
		}
	}
}

// The details deduplicate the shared runner problem, list what it affects,
// and carry the full evidence, targets, observation time, logs and the
// narrowest recommended step for each problem.
func TestStatusRuntimeDetailsDeduplicateAndRecommend477(t *testing.T) {
	runtime := statusDetails477Fixture()
	problems := statusRuntimeProblems(runtime)
	if len(problems) != 5 {
		t.Fatalf("problems: %d", len(problems))
	}
	if p := problems[0]; p.diagnosis.Cause != taba.DiagnosisRunnerStarting || len(p.items) != 3 {
		t.Fatalf("runner problem not shared: %+v", p)
	}
	observed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	for _, width := range []int{48, 120} {
		lines, rows, _ := statusRuntimeDetailLines(runtime, width, false, 0, observed, observed.Add(90*time.Second), nil, "")
		text := strings.Join(lines, "\n")
		flat := strings.Join(strings.Fields(text), " ")
		if strings.Count(flat, "runner reports starting; task state is unavailable") != 1 {
			t.Errorf("width %d: shared runner evidence not reported once:\n%s", width, text)
		}
		for _, want := range []string{
			"affects: widget/web/server, widget/web/tunnel-preview, widget/docs/server",
			"observed 03:04:05, 1m30s ago; stale, r refreshes",
			strings.Join(strings.Fields(statusDetails477LongError), " "),
			"inspect the runner's evidence", "does not show that a restart is needed",
			"svc logs widget/api/server",
			"log in with tailscale's own flow",
			"fix repo widget's service declarations where the evidence points",
			"not answering now: HTTP 502",
			"Enter asks collection task's agent to investigate",
			"https://node.synthetic.ts.net", "tailnet only",
			"never restarts a service",
		} {
			if !strings.Contains(flat, want) {
				t.Errorf("width %d: details lack %q:\n%s", width, want, text)
			}
		}
		if len(rows) != len(problems) || !strings.HasPrefix(lines[rows[0].start], "› ") {
			t.Errorf("width %d: problem rows %v", width, rows)
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > width {
				t.Errorf("width %d: details line overflows: %q", width, line)
			}
		}
	}
	plain := statusTable(taba.StatusSnapshot{Collection: "task", Runtime: runtime}, true, 100)
	if !strings.Contains(plain, "SERVICE PROBLEMS (5)") || !strings.Contains(plain, "ask collection task's agent") || strings.Contains(plain, "Enter asks") {
		t.Errorf("plain table lacks problem note:\n%s", plain)
	}
}

func statusDetails477Key(t *testing.T, m statusTUIModel, key string) (statusTUIModel, tea.Cmd) {
	t.Helper()
	msg := tea.KeyPressMsg{Text: key, Code: []rune(key)[0]}
	switch key {
	case "down":
		msg = tea.KeyPressMsg{Code: tea.KeyDown}
	case "esc":
		msg = tea.KeyPressMsg{Code: tea.KeyEscape}
	case "enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	}
	next, command := m.Update(msg)
	return next.(statusTUIModel), command
}

// d opens the details from the keyboard; a click on a service opens them
// with its problem selected. Enter only proposes steps status does not run,
// and an investigation already handed off is not repeated.
func TestStatusRuntimeDetailsKeyboardAndPointer477(t *testing.T) {
	m := statusTUIModel{width: 100, height: 60, snapshot: taba.StatusSnapshot{Collection: "task", Runtime: statusDetails477Fixture()}, paintAt: time.Now()}
	main := ansi.Strip(strings.Join(m.contentLines(), "\n"))
	if !strings.Contains(main, "[d] Details · 5 service problems") || !strings.Contains(ansi.Strip(m.View().Content), "d details") {
		t.Fatalf("details not discoverable:\n%s", main)
	}
	// The pointer stays a count: no clipped problem prose on the main view.
	for _, width := range []int{48, 80, 240} {
		hint := strings.TrimRight(statusRuntimeDetailsHint(m.snapshot.Runtime, width), " ")
		if hint != "[d] Details · 5 service problems" {
			t.Errorf("width %d: details hint carries prose: %q", width, hint)
		}
	}
	if hint := strings.TrimRight(statusRuntimeDetailsHint(statusDetails477Fixture()[3:5], 80), " "); hint != "[d] Details · 2 service problems" {
		t.Errorf("hint: %q", hint)
	}
	m, _ = statusDetails477Key(t, m, "d")
	if !m.showDetails || !strings.Contains(ansi.Strip(strings.Join(m.contentLines(), "\n")), "SERVICE DETAILS") {
		t.Fatal("d did not open the details")
	}
	// The first problem is the runner's: Enter proposes, never runs.
	m, command := statusDetails477Key(t, m, "enter")
	if command != nil || m.detailRunning || !strings.Contains(m.detailNotice, "Status does not run this step") {
		t.Fatalf("inspect step executed: %q", m.detailNotice)
	}
	for range 3 {
		m, _ = statusDetails477Key(t, m, "down")
	}
	if p := statusRuntimeProblems(m.snapshot.Runtime)[m.selectedDetail]; p.diagnosis.Cause != taba.DiagnosisFailed {
		t.Fatalf("selected %+v", p.diagnosis)
	}
	m.detailPending = map[string]bool{statusRuntimeProblems(m.snapshot.Runtime)[m.selectedDetail].identity(): true}
	m, command = statusDetails477Key(t, m, "enter")
	if command != nil || !strings.Contains(m.detailNotice, "pending") {
		t.Fatalf("pending investigation repeated: %q", m.detailNotice)
	}
	m, _ = statusDetails477Key(t, m, "x")
	if len(m.detailPending) != 0 {
		t.Fatal("x did not allow a retry")
	}
	m, _ = statusDetails477Key(t, m, "esc")
	if m.showDetails {
		t.Fatal("Esc did not close the details")
	}

	// Pointer: release on the api service's name opens its problem.
	content := m.contentLayout()
	v := m.viewport(content)
	for _, row := range content.rows {
		if row.service == nil || row.service.name != "api" {
			continue
		}
		y := row.start - v.scroll
		x := statusTUIRuntimeLayout(m.snapshot, m.width).localStart() - 2
		next, _ := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		next, _ = next.(statusTUIModel).Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
		opened := next.(statusTUIModel)
		if !opened.showDetails {
			t.Fatal("click did not open the details")
		}
		if p := statusRuntimeProblems(opened.snapshot.Runtime)[opened.selectedDetail]; p.items[0].Group != "widget/api" {
			t.Fatalf("click selected %+v", p.diagnosis)
		}
		return
	}
	t.Fatal("no api service row")
}

// An investigation rereads the services first: a problem that cleared or
// changed is not sent; a current one goes to the owning author agent with
// its fresh target and evidence, and is then pending.
func TestStatusRuntimeInvestigateRevalidates477(t *testing.T) {
	collection := filepath.Join(t.TempDir(), "task")
	if err := os.MkdirAll(filepath.Join(collection, "harness"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(collection, "harness", ".harness-repos.yml"), []byte("repos:\n  - name: widget\n    remote: https://github.com/example/widget.git\n    default_ref: origin/main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	c, err := taba.OpenCollection(collection)
	if err != nil {
		t.Fatal(err)
	}
	runtime := statusDetails477Fixture()
	var failed statusRuntimeProblem
	for _, p := range statusRuntimeProblems(runtime) {
		if p.diagnosis.Cause == taba.DiagnosisFailed {
			failed = p
		}
	}
	var prompt string
	run := statusDetailsRunner{next: statusNextRunner{herdr: func(_ string, argv ...string) (openHerdrResponse, error) {
		var out openHerdrResponse
		switch argv[0] {
		case "workspace":
			out.Result.Workspaces = []openWorkspaceInfo{{ID: "w", Label: "task"}}
		case "pane":
			out.Result.Panes = []openPaneInfo{{ID: "author", Label: "agent", Agent: "codex", AgentStatus: "idle"}}
		case "agent":
			prompt = argv[3]
		default:
			return out, errors.New("unexpected herdr call")
		}
		return out, nil
	}}}

	// Cleared: the tunnel task runs again.
	run.read = func(*taba.Context) []taba.RuntimeItem { return runtime[:3] }
	if done := statusRuntimeInvestigate(context.Background(), c, failed, run)().(statusDetailsDoneMsg); done.err == nil || prompt != "" || done.pending != "" {
		t.Fatalf("cleared problem sent: %+v %q", done, prompt)
	}
	// Changed: the same task now has a different cause.
	changed := append([]taba.RuntimeItem(nil), runtime...)
	changed[5].Diagnosis = &taba.RuntimeDiagnosis{Cause: taba.DiagnosisNoAnswer, Scope: taba.DiagnosisScopeTask, Next: taba.DiagnosisNextInspect, Target: changed[5].Path}
	run.read = func(*taba.Context) []taba.RuntimeItem { return changed }
	if done := statusRuntimeInvestigate(context.Background(), c, failed, run)().(statusDetailsDoneMsg); done.err == nil || prompt != "" {
		t.Fatalf("changed problem sent: %+v", done)
	}
	// Current, with newer evidence: sent once with the fresh evidence.
	fresh := append([]taba.RuntimeItem(nil), runtime...)
	d := *fresh[5].Diagnosis
	d.Detail = "synthetic newer evidence"
	fresh[5].Diagnosis = &d
	run.read = func(*taba.Context) []taba.RuntimeItem { return fresh }
	// Cancelled, as quitting does: nothing is sent.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if done := statusRuntimeInvestigate(cancelled, c, failed, run)().(statusDetailsDoneMsg); done.err == nil || prompt != "" || done.pending != "" {
		t.Fatalf("cancelled investigation sent: %+v %q", done, prompt)
	}
	// Cancelled while the handoff looks for the agent pane: nothing is sent.
	cancelled, cancel = context.WithCancel(context.Background())
	herdr := run.next.herdr
	run.next.herdr = func(session string, argv ...string) (openHerdrResponse, error) {
		if argv[0] == "pane" {
			cancel()
		}
		return herdr(session, argv...)
	}
	if done := statusRuntimeInvestigate(cancelled, c, failed, run)().(statusDetailsDoneMsg); done.err == nil || prompt != "" || done.pending != "" {
		t.Fatalf("investigation cancelled during handoff sent: %+v %q", done, prompt)
	}
	run.next.herdr = herdr
	done := statusRuntimeInvestigate(context.Background(), c, failed, run)().(statusDetailsDoneMsg)
	if done.err != nil || done.pending != failed.identity() || !strings.Contains(done.text, "Sent to task / codex (author)") {
		t.Fatalf("current problem not sent: %+v", done)
	}
	for _, want := range []string{"widget/admin/tunnel-public", "synthetic newer evidence", "task failed", "do not restart services"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q: %s", want, prompt)
		}
	}
	// Steps with their own authority are never dispatched.
	login := statusRuntimeProblems(runtime)[2]
	prompt = ""
	if done := statusRuntimeInvestigate(context.Background(), c, login, run)().(statusDetailsDoneMsg); done.err == nil || prompt != "" {
		t.Fatalf("login step dispatched: %+v", done)
	}
	// A pending handoff is forgotten once its problem is gone.
	m := statusTUIModel{snapshot: taba.StatusSnapshot{Runtime: runtime}, detailPending: map[string]bool{failed.identity(): true}}
	next, _ := m.Update(statusRuntimeMsg{items: runtime[:3], at: time.Now()})
	if len(next.(statusTUIModel).detailPending) != 0 {
		t.Fatal("pending handoff kept after the problem cleared")
	}
}

// statusDetails477Open is a details view on the fixture with problem i
// selected.
func statusDetails477Open(t *testing.T, height, i int) statusTUIModel {
	t.Helper()
	m := statusTUIModel{width: 100, height: height, snapshot: taba.StatusSnapshot{Collection: "task", Runtime: statusDetails477Fixture()}, paintAt: time.Now()}
	m, _ = statusDetails477Key(t, m, "d")
	for range i {
		m, _ = statusDetails477Key(t, m, "down")
	}
	return m
}

// Quitting the TUI cancels an investigation in flight, so nothing is sent
// to the agent after the person left.
func TestStatusRuntimeQuitCancelsInvestigation477(t *testing.T) {
	m := statusDetails477Open(t, 60, 3)
	m.uiContext, m.uiCancel = context.WithCancel(context.Background())
	m, command := statusDetails477Key(t, m, "enter")
	if command == nil || !m.detailRunning || m.detailCancel == nil {
		t.Fatalf("investigation not started: %q", m.detailNotice)
	}
	cancelled := false
	started := m.detailCancel
	m.detailCancel = func() { cancelled = true; started() }
	if _, command = statusDetails477Key(t, m, "q"); command == nil || !cancelled {
		t.Fatal("quit left the investigation running")
	}
}

// A refresh that reorders, changes or shrinks the problem list keeps the
// selection on its problem, or says that it moved; Enter never acts on a
// problem the view does not mark.
func TestStatusRuntimeDetailsSelectionFollowsRefresh477(t *testing.T) {
	m := statusDetails477Open(t, 60, 3)
	selected := func(m statusTUIModel) statusRuntimeProblem {
		t.Helper()
		problems := statusRuntimeProblems(m.snapshot.Runtime)
		if m.selectedDetail >= len(problems) {
			t.Fatalf("selection %d outside %d problems", m.selectedDetail, len(problems))
		}
		return problems[m.selectedDetail]
	}
	failed := selected(m)
	if failed.diagnosis.Cause != taba.DiagnosisFailed {
		t.Fatalf("selected %+v", failed.diagnosis)
	}
	refresh := func(m statusTUIModel, items []taba.RuntimeItem) statusTUIModel {
		t.Helper()
		next, _ := m.Update(statusRuntimeMsg{items: items, at: time.Now()})
		return next.(statusTUIModel)
	}
	// A new problem listed first shifts every index.
	earlier := taba.RuntimeItem{Collection: "task", Repo: "widget", Dir: "widget", Path: "widget/aaa/server", Group: "widget/aaa", Kind: "service", State: "missing",
		Diagnosis: &taba.RuntimeDiagnosis{Cause: taba.DiagnosisTaskMissing, Scope: taba.DiagnosisScopeTask, Next: taba.DiagnosisNextInspect, Target: "widget/aaa/server"}}
	m = refresh(m, append([]taba.RuntimeItem{earlier}, statusDetails477Fixture()...))
	if p := selected(m); p.identity() != failed.identity() || m.selectedDetail != 4 {
		t.Fatalf("selection drifted to %d %+v", m.selectedDetail, p.diagnosis)
	}
	if text := ansi.Strip(strings.Join(m.contentLines(), "\n")); !strings.Contains(text, "› [task] failed") && !strings.Contains(text, "› [task] task failed") {
		t.Errorf("mark not on the failed problem:\n%s", text)
	}
	// Newer evidence for the same problem keeps it selected.
	fresh := statusDetails477Fixture()
	d := *fresh[5].Diagnosis
	d.Detail = "synthetic newer evidence"
	fresh[5].Diagnosis = &d
	m.detailNotice = "Sent to task / codex (author)."
	m = refresh(m, fresh)
	if p := selected(m); p.identity() != failed.identity() || p.diagnosis.Detail != "synthetic newer evidence" || m.detailNotice != "Sent to task / codex (author)." {
		t.Fatalf("selection lost with newer evidence: %+v %q", p.diagnosis, m.detailNotice)
	}
	// The selected problem cleared and the list shrank below the index:
	// the selection stays inside the list and the view says it moved.
	m = refresh(m, statusDetails477Fixture()[:5])
	if p := selected(m); p.identity() == failed.identity() || !strings.Contains(m.detailNotice, "selection moved") {
		t.Fatalf("cleared problem kept or silent: %+v %q", p.diagnosis, m.detailNotice)
	}
	// Enter acts on the problem the view marks: the login step is explained.
	marked := selected(m)
	m, command := statusDetails477Key(t, m, "enter")
	if command != nil || !strings.Contains(m.detailNotice, statusRuntimeRecommendation(marked)) {
		t.Fatalf("Enter did not act on the marked problem: %q", m.detailNotice)
	}
	// Every problem gone.
	m = refresh(m, statusDetails477Fixture()[6:7])
	if m.selectedDetail != 0 || !strings.Contains(m.detailNotice, "no service problems remain") {
		t.Fatalf("empty list: %d %q", m.selectedDetail, m.detailNotice)
	}
	if _, command := statusDetails477Key(t, m, "enter"); command != nil {
		t.Fatal("Enter acted without a problem")
	}
}

// The notice is the only feedback for Enter and x; it is scrolled into view
// on a short terminal, next to the problem it is about.
func TestStatusRuntimeDetailsNoticeVisible477(t *testing.T) {
	visible := func(m statusTUIModel, want string) {
		t.Helper()
		view := strings.Join(strings.Fields(ansi.Strip(m.View().Content)), " ")
		if !strings.Contains(view, want) {
			t.Fatalf("notice %q not visible:\n%s", want, ansi.Strip(m.View().Content))
		}
	}
	for _, i := range []int{0, 4} {
		m := statusDetails477Open(t, 16, i)
		marked := statusRuntimeProblems(m.snapshot.Runtime)[i]
		m, _ = statusDetails477Key(t, m, "enter")
		visible(m, "Status does not run this step")
		if marked.diagnosis.Next == taba.DiagnosisNextEdit {
			visible(m, "› [configuration]")
		}
	}
	// An investigation result arrives after the person scrolled away.
	m := statusDetails477Open(t, 16, 3)
	m.scroll = 0
	next, _ := m.Update(statusDetailsDoneMsg{err: errors.New("the problem changed or cleared; refresh and choose again")})
	visible(next.(statusTUIModel), "the problem changed or cleared")
	// x confirms the retry where it can be seen.
	m = statusDetails477Open(t, 16, 3)
	m.detailPending = map[string]bool{statusRuntimeProblems(m.snapshot.Runtime)[3].identity(): true}
	m.scroll = 0
	m, _ = statusDetails477Key(t, m, "x")
	visible(m, "Retry enabled")
}

// A notice answers the last key on one problem: reopening the details or
// choosing another problem does not show it under a different one. An
// investigation in flight keeps its notice until its result arrives.
func TestStatusRuntimeDetailsNoticeFollowsProblem477(t *testing.T) {
	m := statusDetails477Open(t, 60, 0)
	m, _ = statusDetails477Key(t, m, "enter")
	if m.detailNotice == "" {
		t.Fatal("no notice for the inspect step")
	}
	m, _ = statusDetails477Key(t, m, "esc")
	m, _ = statusDetails477Key(t, m, "d")
	if m.detailNotice != "" {
		t.Fatalf("notice survived reopening: %q", m.detailNotice)
	}
	m, _ = statusDetails477Key(t, m, "enter")
	m, _ = statusDetails477Key(t, m, "down")
	if m.detailNotice != "" || strings.Contains(ansi.Strip(strings.Join(m.contentLines(), "\n")), "Status does not run this step") {
		t.Fatalf("notice shown under another problem: %q", m.detailNotice)
	}
	// Clicking another service reopens with its problem and no old notice.
	m, _ = statusDetails477Key(t, m, "enter")
	m, _ = statusDetails477Key(t, m, "esc")
	m.openDetails("task", "widget/admin")
	if m.detailNotice != "" {
		t.Fatalf("notice survived a click: %q", m.detailNotice)
	}
	// In flight: the notice stays while the selection moves.
	m.detailRunning, m.detailNotice = true, "Rechecking the problem before asking the agent…"
	m, _ = statusDetails477Key(t, m, "down")
	m.openDetails("task", "widget/api")
	if !strings.Contains(m.detailNotice, "Rechecking") {
		t.Fatalf("in-flight notice dropped: %q", m.detailNotice)
	}
}

// A refused declaration names the repository or collection that owns it,
// and a file only when the reader knew it.
func TestStatusRuntimeDeclarationRecommendation477(t *testing.T) {
	for _, tc := range []struct {
		item taba.RuntimeItem
		want string
	}{
		{taba.RuntimeItem{Collection: "task", Dir: "widget", Path: "widget/@declarations", Kind: "configuration", State: "unknown", Error: "synthetic refusal"}, "fix repo widget's service declarations"},
		{taba.RuntimeItem{Collection: "task", Dir: "runtime", Path: "runtime/@declarations", Kind: "configuration", State: "unknown", Error: "synthetic refusal",
			Diagnosis: &taba.RuntimeDiagnosis{Cause: taba.DiagnosisDeclaration, Scope: taba.DiagnosisScopeConfiguration, Next: taba.DiagnosisNextEdit, Target: "task", Detail: "synthetic refusal"}}, "fix collection task's runtime configuration"},
		{taba.RuntimeItem{Collection: "task", Dir: "widget", Path: "widget/@declarations", Kind: "configuration", State: "unknown", Error: "synthetic refusal", Source: "widget/tasks.yaml"}, "edit widget/tasks.yaml, then refresh"},
	} {
		problems := statusRuntimeProblems(taba.RuntimeDiagnose([]taba.RuntimeItem{tc.item}))
		if len(problems) != 1 || !strings.Contains(statusRuntimeRecommendation(problems[0]), tc.want) {
			t.Errorf("%s: %+v", tc.want, problems)
		}
	}
}

// A running session that serves more than the policy now declares says so,
// instead of crediting the narrower declaration.
func TestStatusRuntimeRecordedExposureLabel477(t *testing.T) {
	item := taba.RuntimeItem{Kind: "endpoint", ManagedTunnel: true, Provider: "cloudflare", Exposure: taba.ExposurePublic, ExposureBasis: taba.ExposureRecorded}
	if got := statusRuntimeExposure(item); !strings.Contains(got, "public, reachable from the internet (as the running session was started; the policy now declares less)") {
		t.Fatalf("recorded exposure: %q", got)
	}
}
