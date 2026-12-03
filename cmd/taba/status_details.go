package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/next"
	"taba.sh/taba/internal/prompts"
	"taba.sh/taba/internal/taba"
)

// The SERVICES table keeps one short state per service. The details view
// carries the rest: each diagnosed problem once, with the services it
// affects, its full evidence, its exact target and the narrowest recommended
// step; then every service and tunnel with its address, exposure and log.

// statusRuntimeProblem is one diagnosed problem, shared by every item of a
// collection that reports the same cause, target and evidence.
type statusRuntimeProblem struct {
	collection string
	diagnosis  taba.RuntimeDiagnosis
	items      []taba.RuntimeItem
}

// identity names a problem without its evidence text, which may change from
// one read to the next: a recommendation is revalidated against it, and a
// pending handoff is not repeated while it holds.
func (p statusRuntimeProblem) identity() string {
	d := p.diagnosis
	return strings.Join([]string{p.collection, d.Cause, d.Scope, d.Target, d.Next}, "\x00")
}

func statusRuntimeProblems(runtime []taba.RuntimeItem) []statusRuntimeProblem {
	var problems []statusRuntimeProblem
	index := map[string]int{}
	for _, item := range runtime {
		if item.Diagnosis == nil {
			continue
		}
		p := statusRuntimeProblem{collection: item.Collection, diagnosis: *item.Diagnosis}
		key := p.identity() + "\x00" + p.diagnosis.Detail
		if at, ok := index[key]; ok {
			problems[at].items = append(problems[at].items, item)
			continue
		}
		index[key] = len(problems)
		p.items = []taba.RuntimeItem{item}
		problems = append(problems, p)
	}
	return problems
}

// statusRuntimeCause says in a few words what observation failed or what was
// observed wrong.
func statusRuntimeCause(cause string) string {
	switch cause {
	case taba.DiagnosisRunnerStarting:
		return "runner starting; task state not observable yet"
	case taba.DiagnosisRunnerDiscovery:
		return "runner discovery record unavailable; task state unknown"
	case taba.DiagnosisRunnerUnavailable:
		return "runner state unavailable; task state unknown"
	case taba.DiagnosisTaskMissing:
		return "runner has no record of this task"
	case taba.DiagnosisDeclaration:
		return "declaration refused"
	case taba.DiagnosisLogin:
		return "provider needs a login"
	case taba.DiagnosisNoAnswer:
		return "address does not answer now"
	case taba.DiagnosisFailed:
		return "task failed"
	case taba.DiagnosisTunnelLifecycle:
		return "tunnel lifecycle needs attention"
	}
	return cause
}

// statusRuntimeRecommendation is the narrowest supported step for a problem.
// Status only proposes it; the step keeps its own authority.
func statusRuntimeRecommendation(p statusRuntimeProblem, interactive ...bool) string {
	d := p.diagnosis
	switch d.Next {
	case taba.DiagnosisNextInspect:
		if d.Scope == taba.DiagnosisScopeRunner {
			return branding.Text("inspect the runner's evidence with {{command}} svc in collection ") + p.collection + "; this does not show that a restart is needed"
		}
		return branding.Text("read its output with {{command}} svc logs ") + d.Target + " in collection " + p.collection
	case taba.DiagnosisNextLogin:
		provider := d.Target
		if provider == "" {
			provider = "the provider"
		}
		return "log in with " + provider + "'s own flow, as the evidence says; status does not log in or change accounts"
	case taba.DiagnosisNextEdit:
		// The target is the refused file when the reader knew it, else the
		// repository or the collection that owns the configuration.
		item := p.items[0]
		switch {
		case item.Source != "" && d.Target == item.Source:
			return "edit " + d.Target + ", then refresh"
		case d.Target == item.Dir:
			return "fix repo " + d.Target + "'s service declarations where the evidence points, then refresh"
		}
		return "fix collection " + d.Target + "'s runtime configuration (declaration settings, tunnel policy or recorded tunnel state) where the evidence points, then refresh"
	case taba.DiagnosisNextInvestigate:
		if len(interactive) > 0 && !interactive[0] {
			return "no safe fix is known; ask collection " + p.collection + "'s agent to investigate this target and evidence"
		}
		return "Enter asks collection " + p.collection + "'s agent to investigate this target and evidence"
	}
	return "no step recommended"
}

// statusRuntimeAffected lists the items a problem affects by task path.
func statusRuntimeAffected(p statusRuntimeProblem) string {
	var paths []string
	for _, item := range p.items {
		paths = append(paths, item.Path)
	}
	return strings.Join(paths, ", ")
}

// statusRuntimeObservedText dates the service facts shown.
func statusRuntimeObservedText(at, now time.Time) string {
	if at.IsZero() {
		return "observation time unknown"
	}
	age := max(0, now.Sub(at)).Truncate(time.Second)
	text := "observed " + at.Format("15:04:05") + ", " + age.String() + " ago"
	if age > time.Minute {
		text += "; stale, r refreshes"
	}
	return text
}

// statusRuntimeDetailsHint is the main view's pointer to the details: only
// how many problems there are. Their causes and evidence belong to the
// details view, never clipped onto the main view.
func statusRuntimeDetailsHint(runtime []taba.RuntimeItem, width int) string {
	problems := statusRuntimeProblems(runtime)
	if len(problems) == 0 {
		return ""
	}
	noun := "problems"
	if len(problems) == 1 {
		noun = "problem"
	}
	return statusTUIFit(fmt.Sprintf("[d] Details · %d service %s", len(problems), noun), width)
}

// statusRuntimeWrap wraps sanitized text to width, indenting every line.
func statusRuntimeWrap(text, indent string, width int) []string {
	var out []string
	for _, line := range strings.Split(ansi.Wrap(statusTUISafe(text), max(1, width-len(indent)), ""), "\n") {
		out = append(out, indent+line)
	}
	return out
}

// statusRuntimeDetailLines draws the details view. Each problem is one
// selectable row; selected marks the one Enter acts on.
//
// notice, the result of the last key, follows the problems it is about, not
// the full service list, so revealing it rarely hides the selected problem.
// The returned notice row is empty without a notice.
func statusRuntimeDetailLines(runtime []taba.RuntimeItem, width int, styled bool, selected int, observed, now time.Time, pending map[string]bool, notice string) ([]string, []statusTUIRow, statusTUIRow) {
	wrap := func(text, indent string) []string { return statusRuntimeWrap(text, indent, width) }
	heading := func(text string) string {
		if styled {
			return statusTUIStyle(text, statusToneHeading)
		}
		return text
	}
	problems := statusRuntimeProblems(runtime)
	var lines []string
	for _, line := range wrap("SERVICE DETAILS · "+statusRuntimeObservedText(observed, now), "") {
		lines = append(lines, heading(line))
	}
	lines = append(lines, wrap("Status recommends; it never restarts a service, logs in, changes accounts or widens tunnel access. Investigation requests are rechecked before they are sent.", "")...)
	lines = append(lines, "", heading(fmt.Sprintf("PROBLEMS (%d)", len(problems))))
	if len(problems) == 0 {
		lines = append(lines, "No service problems observed.")
	}
	problemLines, rows := statusRuntimeProblemLines(problems, width, styled, selected, pending, true)
	for i := range rows {
		rows[i].start, rows[i].end = rows[i].start+len(lines), rows[i].end+len(lines)
	}
	lines = append(lines, problemLines...)
	var noticeRow statusTUIRow
	if notice != "" {
		lines = append(lines, "")
		noticeRow = statusTUIRow{key: "details-notice", start: len(lines)}
		for _, paragraph := range strings.Split(notice, "\n") {
			lines = append(lines, wrap(paragraph, "")...)
		}
		noticeRow.end = len(lines)
	}
	lines = append(lines, "", heading("SERVICES AND TUNNELS"))
	for _, item := range runtime {
		if item.Kind == "configuration" {
			continue
		}
		parts := []string{item.Path, statusRuntimeState(item)}
		switch item.Kind {
		case "endpoint":
			parts = append(parts, statusRuntimeExposure(item))
		case "resources":
			parts = append(parts, strings.TrimSpace(item.Type+" resource"))
		default:
			parts = append(parts, item.Kind)
		}
		if item.URL != "" {
			parts = append(parts, item.URL)
		}
		if item.Kind != "resources" {
			parts = append(parts, branding.Text("log: {{command}} svc logs ")+item.Path)
		}
		lines = append(lines, wrap(strings.Join(parts, " · "), "  ")...)
	}
	return lines, rows, noticeRow
}

// statusRuntimeProblemNote lists the problems below the plain table, which
// has no details view to open.
func statusRuntimeProblemNote(runtime []taba.RuntimeItem, width int) []string {
	problems := statusRuntimeProblems(runtime)
	if len(problems) == 0 {
		return nil
	}
	lines, _ := statusRuntimeProblemLines(problems, width, false, -1, nil, false)
	return append([]string{"", fmt.Sprintf("SERVICE PROBLEMS (%d)", len(problems))}, lines...)
}

// statusRuntimeProblemLines draws each problem once: its cause and target,
// the items it affects, its evidence and the recommended step.
func statusRuntimeProblemLines(problems []statusRuntimeProblem, width int, styled bool, selected int, pending map[string]bool, interactive bool) ([]string, []statusTUIRow) {
	wrap := func(text, indent string) []string { return statusRuntimeWrap(text, indent, width) }
	var lines []string
	var rows []statusTUIRow
	for i, p := range problems {
		start := len(lines)
		d := p.diagnosis
		mark := "  "
		if i == selected {
			mark = "› "
		}
		title := mark + "[" + d.Scope + "] " + statusRuntimeCause(d.Cause) + " · " + d.Target
		if d.Scope == taba.DiagnosisScopeRunner {
			title = mark + "[runner] " + statusRuntimeCause(d.Cause) + " · collection " + p.collection
		}
		titleLines := wrap(title, "")
		if styled {
			tone := statusToneFailure
			if d.Cause == taba.DiagnosisRunnerStarting {
				tone = statusToneWarning
			}
			for j := range titleLines {
				titleLines[j] = statusTUIStyle(titleLines[j], tone)
			}
		}
		lines = append(lines, titleLines...)
		lines = append(lines, wrap("affects: "+statusRuntimeAffected(p), "    ")...)
		if d.Detail != "" {
			lines = append(lines, wrap("evidence: "+d.Detail, "    ")...)
		}
		next := "next: " + statusRuntimeRecommendation(p, interactive)
		if pending[p.identity()] {
			next += " (sent; completion pending, x allows a retry)"
		}
		lines = append(lines, wrap(next, "    ")...)
		rows = append(rows, statusTUIRow{key: "detail:" + p.identity(), start: start, end: len(lines)})
	}
	return lines, rows
}

// statusDetailsDoneMsg reports an investigation request from the details view.
type statusDetailsDoneMsg struct {
	text    string
	err     error
	pending string
}

// statusDetailsRunner keeps the process boundaries replaceable in tests.
type statusDetailsRunner struct {
	read func(*taba.Context) []taba.RuntimeItem
	next statusNextRunner
}

func statusDetailsDefaultRunner() statusDetailsRunner {
	return statusDetailsRunner{
		read: func(c *taba.Context) []taba.RuntimeItem { items, _ := c.RuntimeStatusObserved(); return items },
		next: statusNextDefaultRunner(),
	}
}

// statusRuntimeProblemCurrent finds the selected problem in a fresh read:
// the same cause, scope, target and step in the same collection.
func statusRuntimeProblemCurrent(wanted statusRuntimeProblem, fresh []taba.RuntimeItem) (statusRuntimeProblem, bool) {
	for _, p := range statusRuntimeProblems(fresh) {
		if p.identity() == wanted.identity() {
			return p, true
		}
	}
	return statusRuntimeProblem{}, false
}

// statusRuntimeInvestigate asks the owning collection's agent to investigate
// a problem that has no safe deterministic remedy. It rereads the services
// first: a problem that changed or cleared is not sent. The prompt carries the
// fresh target and evidence and is the overridable svc.investigate prompt.
func statusRuntimeInvestigate(ctx context.Context, c *taba.Context, selected statusRuntimeProblem, run statusDetailsRunner) tea.Cmd {
	return func() tea.Msg {
		failed := func(err error) tea.Msg { return statusDetailsDoneMsg{err: err} }
		if selected.diagnosis.Next != taba.DiagnosisNextInvestigate {
			return failed(fmt.Errorf("status does not run this step: %s", statusRuntimeRecommendation(selected)))
		}
		name := selected.collection
		if c == nil || name == "" || name == "." || name == ".." || filepath.Base(name) != name {
			return failed(fmt.Errorf("cannot locate this collection"))
		}
		owner, err := taba.OpenCollection(filepath.Join(c.Workspace, name))
		if err != nil {
			return failed(err)
		}
		p, ok := statusRuntimeProblemCurrent(selected, run.read(owner))
		if !ok {
			return failed(fmt.Errorf("the problem changed or cleared; refresh and choose again"))
		}
		if err := ctx.Err(); err != nil {
			return failed(err)
		}
		prompt, err := prompts.Render(owner.Prompts(), "svc.investigate", map[string]string{
			"collection": name,
			"cause":      statusRuntimeCause(p.diagnosis.Cause),
			"target":     p.diagnosis.Target,
			"affected":   statusRuntimeAffected(p),
			"evidence":   p.diagnosis.Detail,
		})
		if err != nil {
			return failed(err)
		}
		repo := taba.StatusRepo{Collection: name, Dir: p.items[0].Dir, Next: &next.Step{Key: "svc-investigate:" + p.identity()}}
		sent, _ := statusNextPrompt(owner, repo, prompt, run.next, ctx).(statusNextDoneMsg)
		done := statusDetailsDoneMsg{text: sent.text, err: sent.err}
		if len(sent.pending) > 0 {
			done.pending = p.identity()
		}
		return done
	}
}

// statusTUIRevealScroll scrolls as little as possible to show body lines
// start..end, or their start when they do not fit.
func statusTUIRevealScroll(v statusTUIViewport, start, end int) int {
	switch {
	case start < v.scroll || end-start > v.body:
		return start
	case end > v.scroll+v.body:
		return end - v.body
	}
	return v.scroll
}

// revealDetail scrolls the selected problem into view.
func (m *statusTUIModel) revealDetail() {
	content := m.contentLayout()
	v := m.viewport(content)
	if v.body == 0 || m.selectedDetail >= len(content.detailRows) {
		m.scroll = v.scroll
		return
	}
	row := content.detailRows[m.selectedDetail]
	m.scroll = statusTUIRevealScroll(v, row.start-v.header, row.end-v.header)
	m.scroll = m.viewport(content).scroll
	m.hover = ""
}

// revealDetailNotice scrolls the details notice into view: it is the only
// feedback for Enter and x.
func (m *statusTUIModel) revealDetailNotice() {
	if !m.showDetails || m.showLog || m.detailNotice == "" {
		return
	}
	content := m.contentLayout()
	v := m.viewport(content)
	for _, row := range content.rows {
		if row.key == "details-notice" && v.body > 0 {
			m.scroll = statusTUIRevealScroll(v, row.start-v.header, row.end-v.header)
			m.scroll = m.viewport(content).scroll
			m.hover = ""
		}
	}
}

// selectDetail selects problem i and remembers which problem that is, so a
// refresh that reorders the list does not move Enter to another problem.
// The notice answered a key on the previous problem: selecting another one
// clears it, unless an investigation is still in flight.
func (m *statusTUIModel) selectDetail(i int) {
	problems := statusRuntimeProblems(m.snapshot.Runtime)
	previous := m.selectedDetailIdentity
	m.selectedDetail = min(max(0, i), max(0, len(problems)-1))
	m.selectedDetailIdentity, m.selectedDetailEvidence = "", ""
	if m.selectedDetail < len(problems) {
		p := problems[m.selectedDetail]
		m.selectedDetailIdentity, m.selectedDetailEvidence = p.identity(), p.diagnosis.Detail
	}
	// Newer evidence for the same problem keeps its notice.
	if m.selectedDetailIdentity != previous && !m.detailRunning {
		m.detailNotice = ""
	}
}

// followDetail keeps the selection on its problem after a refresh: the same
// problem, or the same cause and target with newer evidence. When it cleared,
// the nearest remaining problem is selected and the notice says so.
func (m *statusTUIModel) followDetail() {
	if m.selectedDetailIdentity == "" {
		m.selectDetail(m.selectedDetail)
		return
	}
	problems := statusRuntimeProblems(m.snapshot.Runtime)
	found := -1
	for i, p := range problems {
		if p.identity() != m.selectedDetailIdentity {
			continue
		}
		if found < 0 || p.diagnosis.Detail == m.selectedDetailEvidence {
			found = i
		}
	}
	if found >= 0 {
		m.selectDetail(found)
		return
	}
	m.selectDetail(m.selectedDetail)
	if m.showDetails {
		m.detailNotice = "The selected problem changed or cleared; the selection moved. Check it before pressing Enter."
		if len(problems) == 0 {
			m.detailNotice = "The selected problem cleared; no service problems remain."
		}
	}
}

// openDetails shows the details view with the first problem that affects
// the given service group selected, or the first problem.
func (m *statusTUIModel) openDetails(collection, group string) {
	m.showDetails, m.showNext, m.showLog, m.showHelp = true, false, false, false
	m.scroll = 0
	if !m.detailRunning {
		m.detailNotice = ""
	}
	m.selectDetail(0)
	for i, p := range statusRuntimeProblems(m.snapshot.Runtime) {
		for _, item := range p.items {
			if group != "" && item.Collection == collection && item.Group == group {
				m.selectDetail(i)
				m.revealDetail()
				return
			}
		}
	}
	m.revealDetail()
}

// detailsKey handles a key in the details view; handled is false for keys
// the main view handles the same way, such as refresh and quit.
func (m statusTUIModel) detailsKey(key string) (statusTUIModel, tea.Cmd, bool) {
	problems := statusRuntimeProblems(m.snapshot.Runtime)
	switch key {
	case "esc", "d":
		m.showDetails, m.scroll = false, 0
	case "up", "k":
		m.selectDetail(m.selectedDetail - 1)
		m.revealDetail()
	case "down", "j":
		m.selectDetail(m.selectedDetail + 1)
		m.revealDetail()
	case "x":
		if m.selectedDetail < len(problems) {
			delete(m.detailPending, problems[m.selectedDetail].identity())
			m.detailNotice = "Retry enabled. Check the agent conversation before asking again."
			m.revealDetailNotice()
		}
	case "enter":
		if m.detailRunning || m.selectedDetail >= len(problems) || m.devBlocksActions() {
			return m, nil, true
		}
		p := problems[m.selectedDetail]
		if p.diagnosis.Next != taba.DiagnosisNextInvestigate {
			m.detailNotice = "Status does not run this step: " + statusRuntimeRecommendation(p) + "."
			m.revealDetailNotice()
			return m, nil, true
		}
		if m.detailPending[p.identity()] {
			m.detailNotice = "An investigation of this problem is pending. Check the agent conversation; x allows an explicit retry."
			m.revealDetailNotice()
			return m, nil, true
		}
		// Quitting cancels the investigation with the rest of the UI.
		parent := m.uiContext
		if parent == nil {
			parent = context.Background()
		}
		ctx, cancel := context.WithCancel(parent)
		m.detailCancel, m.detailRunning = cancel, true
		m.detailNotice = "Rechecking the problem before asking the agent…"
		m.revealDetailNotice()
		return m, statusRuntimeInvestigate(ctx, m.context, p, statusDetailsDefaultRunner()), true
	default:
		return m, nil, false
	}
	return m, nil, true
}

// detailsDone applies an investigation result.
func (m statusTUIModel) detailsDone(msg statusDetailsDoneMsg) statusTUIModel {
	if m.detailCancel != nil {
		m.detailCancel()
		m.detailCancel = nil
	}
	m.detailRunning = false
	m.detailNotice = msg.text
	if msg.err != nil {
		m.detailNotice = strings.TrimSpace(msg.err.Error() + "\n" + msg.text)
	}
	if msg.pending != "" {
		if m.detailPending == nil {
			m.detailPending = map[string]bool{}
		}
		m.detailPending[msg.pending] = true
	}
	m.revealDetailNotice()
	return m
}

// prunePending forgets handoffs whose problem is gone, so a problem that
// returns later can be investigated again.
func (m *statusTUIModel) prunePending() {
	if len(m.detailPending) == 0 {
		return
	}
	current := map[string]bool{}
	for _, p := range statusRuntimeProblems(m.snapshot.Runtime) {
		current[p.identity()] = true
	}
	for key := range m.detailPending {
		if !current[key] {
			delete(m.detailPending, key)
		}
	}
}
