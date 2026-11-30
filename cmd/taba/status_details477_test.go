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

	"taba.sh/taba/internal/wtc"
)

const statusDetails477LongError = "synthetic upstream refused the connection while negotiating the session; the provider returned a long explanation that does not fit any table cell and keeps going for a while"

// statusDetails477Fixture is a synthetic collection with every problem the
// issue names: shared runner startup, a long error, expired login, refused
// configuration, no answer and a failed tunnel task.
func statusDetails477Fixture() []wtc.RuntimeItem {
	starting := func(path, group, kind string) wtc.RuntimeItem {
		return wtc.RuntimeItem{Collection: "task", Repo: "widget", Dir: "widget", Path: path, Group: group, Kind: kind, State: "checking",
			Reason:    "runner reports starting; task state is unavailable",
			Diagnosis: &wtc.RuntimeDiagnosis{Cause: wtc.DiagnosisRunnerStarting, Scope: wtc.DiagnosisScopeRunner, Detail: "runner reports starting; task state is unavailable", Next: wtc.DiagnosisNextInspect, Target: "task"}}
	}
	diagnosed := func(item wtc.RuntimeItem, cause, scope, next, target string) wtc.RuntimeItem {
		item.Collection, item.Repo, item.Dir = "task", "widget", "widget"
		detail := strings.Trim(strings.Join([]string{item.Reason, item.Error, item.Login, item.AnswerDetail}, " "), " ")
		item.Diagnosis = &wtc.RuntimeDiagnosis{Cause: cause, Scope: scope, Detail: detail, Next: next, Target: target}
		return item
	}
	return []wtc.RuntimeItem{
		starting("widget/web/server", "widget/web", "service"),
		starting("widget/web/tunnel-preview", "widget/web", "endpoint"),
		starting("widget/docs/server", "widget/docs", "service"),
		diagnosed(wtc.RuntimeItem{Path: "widget/api/server", Group: "widget/api", Kind: "service", State: "ready", URL: "http://127.0.0.1:3100", Answering: "no", AnswerDetail: "HTTP 502"}, wtc.DiagnosisNoAnswer, wtc.DiagnosisScopeTask, wtc.DiagnosisNextInspect, "widget/api/server"),
		diagnosed(wtc.RuntimeItem{Path: "widget/api/tunnel-share", Group: "widget/api", Kind: "endpoint", Provider: "tailscale", Exposure: wtc.ExposureTailnet, State: "ready", URL: "https://node.synthetic.ts.net", Login: "synthetic key expired; run the provider's login"}, wtc.DiagnosisLogin, wtc.DiagnosisScopeProvider, wtc.DiagnosisNextLogin, "tailscale"),
		diagnosed(wtc.RuntimeItem{Path: "widget/admin/tunnel-public", Group: "widget/admin", Kind: "endpoint", Provider: "cloudflare", Exposure: wtc.ExposurePublic, State: "failed", Error: statusDetails477LongError}, wtc.DiagnosisFailed, wtc.DiagnosisScopeTask, wtc.DiagnosisNextInvestigate, "widget/admin/tunnel-public"),
		{Collection: "task", Repo: "widget", Dir: "widget", Path: "widget/admin/server", Group: "widget/admin", Kind: "service", State: "ready", URL: "http://127.0.0.1:3200", Answering: "yes"},
		diagnosed(wtc.RuntimeItem{Path: "widget/@declarations", Group: "widget", Kind: "configuration", State: "unknown", Error: "unsupported desired tunnel access"}, wtc.DiagnosisDeclaration, wtc.DiagnosisScopeConfiguration, wtc.DiagnosisNextEdit, "widget/.harness/dekit.tasks.yaml"),
	}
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
	snapshot := wtc.StatusSnapshot{Collection: "task", Runtime: statusDetails477Fixture()}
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
	if p := problems[0]; p.diagnosis.Cause != wtc.DiagnosisRunnerStarting || len(p.items) != 3 {
		t.Fatalf("runner problem not shared: %+v", p)
	}
	observed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	for _, width := range []int{48, 120} {
		lines, rows := statusRuntimeDetailLines(runtime, width, false, 0, observed, observed.Add(90*time.Second), nil)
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
			"edit widget/.harness/dekit.tasks.yaml",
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
	plain := statusTable(wtc.StatusSnapshot{Collection: "task", Runtime: runtime}, true, 100)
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
	m := statusTUIModel{width: 100, height: 60, snapshot: wtc.StatusSnapshot{Collection: "task", Runtime: statusDetails477Fixture()}, paintAt: time.Now()}
	main := ansi.Strip(strings.Join(m.contentLines(), "\n"))
	if !strings.Contains(main, "[d] Details · 5 service problems") || !strings.Contains(ansi.Strip(m.View().Content), "d details") {
		t.Fatalf("details not discoverable:\n%s", main)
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
	if p := statusRuntimeProblems(m.snapshot.Runtime)[m.selectedDetail]; p.diagnosis.Cause != wtc.DiagnosisFailed {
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
	c, err := wtc.OpenCollection(collection)
	if err != nil {
		t.Fatal(err)
	}
	runtime := statusDetails477Fixture()
	var failed statusRuntimeProblem
	for _, p := range statusRuntimeProblems(runtime) {
		if p.diagnosis.Cause == wtc.DiagnosisFailed {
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
	run.read = func(*wtc.Context) []wtc.RuntimeItem { return runtime[:3] }
	if done := statusRuntimeInvestigate(context.Background(), c, failed, run)().(statusDetailsDoneMsg); done.err == nil || prompt != "" || done.pending != "" {
		t.Fatalf("cleared problem sent: %+v %q", done, prompt)
	}
	// Changed: the same task now has a different cause.
	changed := append([]wtc.RuntimeItem(nil), runtime...)
	changed[5].Diagnosis = &wtc.RuntimeDiagnosis{Cause: wtc.DiagnosisNoAnswer, Scope: wtc.DiagnosisScopeTask, Next: wtc.DiagnosisNextInspect, Target: changed[5].Path}
	run.read = func(*wtc.Context) []wtc.RuntimeItem { return changed }
	if done := statusRuntimeInvestigate(context.Background(), c, failed, run)().(statusDetailsDoneMsg); done.err == nil || prompt != "" {
		t.Fatalf("changed problem sent: %+v", done)
	}
	// Current, with newer evidence: sent once with the fresh evidence.
	fresh := append([]wtc.RuntimeItem(nil), runtime...)
	d := *fresh[5].Diagnosis
	d.Detail = "synthetic newer evidence"
	fresh[5].Diagnosis = &d
	run.read = func(*wtc.Context) []wtc.RuntimeItem { return fresh }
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
	m := statusTUIModel{snapshot: wtc.StatusSnapshot{Runtime: runtime}, detailPending: map[string]bool{failed.identity(): true}}
	next, _ := m.Update(statusRuntimeMsg{items: runtime[:3], at: time.Now()})
	if len(next.(statusTUIModel).detailPending) != 0 {
		t.Fatal("pending handoff kept after the problem cleared")
	}
}
