package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/mattn/go-runewidth"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/gitref"
	"taba.sh/taba/internal/taba"
)

type statusTickMsg time.Time

type statusRefreshStartedMsg struct {
	events    <-chan tea.Msg
	requestID uint64
}

type statusProgressMsg struct {
	requestID uint64
	message   string
	at        time.Time
	events    <-chan tea.Msg
}

type statusLoadedMsg struct {
	receiver  *taba.Context
	requestID uint64
	intent    taba.StatusRefreshIntent
	snapshot  taba.StatusSnapshot
	processes []taba.StatusProcess
	fetched   taba.StatusFetchReport
	err       error
	at        time.Time
	// forgeUsage is the machine's forge usage line after this refresh.
	forgeUsage statusForgeUsage
}

// statusForgeUsage is the pane's line about how status reads the forges.
type statusForgeUsage struct {
	line string
	warn bool
}

func statusReadForgeUsage() statusForgeUsage {
	line, warn := taba.StatusForgeUsageLine(taba.StatusForgeUsages(), time.Now())
	return statusForgeUsage{line: line, warn: warn}
}

type statusOpenedMsg struct{ err error }

type statusDevMsg struct {
	state taba.DevFollowState
	err   error
}

// Only presentation crosses a restart. Selected action sets, confirmations,
// cancellation functions and pending work deliberately do not.
type statusTUIPresentation struct {
	Help, Archived, Log, Next bool
	Selected, AnchorKey       string
	AnchorOffset, Scroll      int
	Notice                    string
}

type statusDevRestart struct {
	collection, binary, generation string
	needsCheck                     bool
}

type statusTUIModel struct {
	uiContext         context.Context
	uiCancel          context.CancelFunc
	watcherPending    bool
	watcherCleanup    func()
	lifecycleErr      error
	refreshCancel     context.CancelFunc
	refreshID         uint64
	foreground        bool
	pendingForeground bool

	context           *taba.Context
	runtimeReading    bool      // a service state read is in flight
	runtimeReadAt     time.Time // when the last one started
	runtimeSeen       bool
	runtimeObservedAt time.Time
	observedUntil     time.Time
	resourceSignature string
	snapshotLoaded    bool
	snapshot          taba.StatusSnapshot
	all               bool
	procs             bool
	reposOnly         bool
	processes         []taba.StatusProcess
	noFetch           bool
	fetchAge          time.Duration
	noClick           bool
	interval          time.Duration
	background        time.Duration
	nextRefresh       time.Time
	lastRefresh       time.Time
	forgeUsage        statusForgeUsage
	paintAt           time.Time // UI clock only; never an observation timestamp
	width             int
	height            int
	scroll            int
	focused           bool
	refreshing        bool
	showHelp          bool
	showArchived      bool
	showLog           bool
	showNext          bool
	selectedNext      int
	nextRunning       bool
	nextNotice        string
	nextSelected      map[string]taba.StatusRepo
	nextPreview       []taba.StatusRepo
	nextPending       map[string]bool
	nextCancel        context.CancelFunc
	progressLog       []string
	progressStep      string
	stderr            statusStderrMsg // raw stderr kept out of the view
	progressKey       string
	devAllowed        bool
	devCollection     string
	devChecking       bool
	devCheckAt        time.Time
	devMessage        string
	devError          bool
	devRestart        *statusDevRestart
	devAutoExit       bool
	devResume         *statusTUIPresentation
	startedAt         time.Time
	errorText         string
	hover             string
	press             statusTUIPress
	mouseCapture      bool // --mouse: in-app wheel, click targets and hover text

	// Service details: problems, evidence and next steps. The selected
	// problem's identity and evidence follow it across refreshes.
	showDetails            bool
	selectedDetail         int
	selectedDetailIdentity string
	selectedDetailEvidence string
	detailRunning          bool
	detailNotice           string
	detailPending          map[string]bool
	detailCancel           context.CancelFunc
}

// statusTUIPress is a left-button press waiting for its release. Targets act
// on release at the press cell with the same target, so a drag that starts on
// a link selects text instead of opening it (issue 473).
type statusTUIPress struct {
	active, moved bool
	x, y          int
	row, target   string
}

// Row locations come from the renderers, including conditional detail lines.
// The viewport and hit testing use this same layout.
type statusTUIRow struct {
	key        string
	start, end int
	repo       *taba.StatusRepo
	service    *statusRuntimeGroup
	pr         *taba.StatusPRRow
}

type statusTUIContent struct {
	lines       []string
	rows        []statusTUIRow
	nextRows    []statusTUIRow
	detailRows  []statusTUIRow
	noticeStart int
}

type statusTUIViewport struct {
	header, body, scroll, limit int
}

type statusTUIAnchor struct {
	key    string
	offset int
}

func (m statusTUIModel) viewport(content statusTUIContent) statusTUIViewport {
	height := m.height
	if height <= 0 {
		height = 24
	}
	available := max(1, height-2)
	if height <= 3 {
		available = max(1, height-1)
	}
	header := min(len(content.lines), min(2, max(1, available-1)))
	body := max(0, available-header)
	limit := max(0, len(content.lines)-header-body)
	if body == 0 {
		limit = 0
	}
	return statusTUIViewport{header: header, body: body, scroll: min(max(0, m.scroll), limit), limit: limit}
}

func (m *statusTUIModel) scrollBy(delta int) {
	v := m.viewport(m.contentLayout())
	m.scroll = min(max(0, v.scroll+delta), v.limit)
	m.hover = ""
}

func (m statusTUIModel) scrollAnchor() statusTUIAnchor {
	content := m.contentLayout()
	v := m.viewport(content)
	if v.scroll == 0 {
		return statusTUIAnchor{}
	}
	line := v.header + v.scroll
	distance := func(a, b int) int { return max(a-b, b-a) }
	var closest *statusTUIRow
	for i := range content.rows {
		r := &content.rows[i]
		if closest == nil || distance(line, r.start) < distance(line, closest.start) {
			closest = r
		}
	}
	if closest != nil {
		return statusTUIAnchor{key: closest.key, offset: line - closest.start}
	}
	return statusTUIAnchor{}
}

func (m *statusTUIModel) restoreScroll(anchor statusTUIAnchor) {
	content := m.contentLayout()
	v := m.viewport(content)
	if anchor.key != "" {
		for _, row := range content.rows {
			if row.key == anchor.key {
				m.scroll = row.start + anchor.offset - v.header
				break
			}
		}
	}
	m.scroll = m.viewport(content).scroll
	m.hover = ""
}

func (m *statusTUIModel) revealNext() {
	content := m.contentLayout()
	v := m.viewport(content)
	if v.body == 0 || m.selectedNext >= len(content.nextRows) {
		m.scroll = v.scroll
		return
	}
	row := content.nextRows[m.selectedNext]
	start, end := row.start-v.header, row.end-v.header
	switch {
	case start < v.scroll || end-start > v.body:
		m.scroll = start
	case end > v.scroll+v.body:
		m.scroll = end - v.body
	default:
		m.scroll = v.scroll
	}
	m.scroll = m.viewport(content).scroll
	m.hover = ""
}

func (m statusTUIModel) selectedNextVisible() bool {
	if !m.showNext {
		return false
	}
	content := m.contentLayout()
	v := m.viewport(content)
	return m.selectedNext < len(content.nextRows) &&
		content.nextRows[m.selectedNext].start >= v.header+v.scroll &&
		content.nextRows[m.selectedNext].start < v.header+v.scroll+v.body
}

func (m *statusTUIModel) revealNextNotice() {
	if !m.showNext || m.showLog || m.nextNotice == "" {
		return
	}
	content := m.contentLayout()
	v := m.viewport(content)
	m.scroll = min(max(0, content.noticeStart-v.header), v.limit)
	m.hover = ""
}

func (m statusTUIModel) visibleRow(x, y int) (statusTUIRow, bool) {
	content := m.contentLayout()
	v := m.viewport(content)
	width := m.width
	if width <= 0 {
		width = 80
	}
	if x < 0 || x >= width || y < v.header || y >= v.header+v.body {
		return statusTUIRow{}, false
	}
	line := y + v.scroll
	for _, row := range content.rows {
		if line >= row.start && line < row.end {
			return row, true
		}
	}
	return statusTUIRow{}, false
}

func statusTUIRepoKey(row taba.StatusRepo) string {
	return "repo:" + row.Collection + "\x00" + row.Dir + "\x00" + row.Worktree
}

func statusTUITick() tea.Cmd {
	return tea.Tick(time.Second, func(at time.Time) tea.Msg { return statusTickMsg(at) })
}

func statusTUIRefreshContext(ctx context.Context, c *taba.Context, all, procs, noFetch bool, fetchAge time.Duration) tea.Cmd {
	return statusTUIRefreshID(ctx, c, all, procs, noFetch, fetchAge, 0)
}
func statusTUIRefreshID(ctx context.Context, c *taba.Context, all, procs, noFetch bool, fetchAge time.Duration, id uint64) tea.Cmd {
	return statusTUIRefreshCollectorContext(ctx, c, procs, id, func(collector *taba.Context) statusLoadedMsg {
		receiver, err := collector.StatusReadContext(ctx)
		if err != nil {
			return statusLoadedMsg{err: err, at: time.Now()}
		}
		snapshot, report, err := receiver.StatusLiveSnapshotWithFetchAge(all, noFetch, fetchAge)
		return statusLoadedMsg{receiver: receiver, snapshot: snapshot, fetched: report, err: err, at: time.Now(), forgeUsage: statusReadForgeUsage()}
	})
}
func statusTUIRefreshWithCollector(c *taba.Context, procs bool, collect func(*taba.Context) statusLoadedMsg) tea.Cmd {
	return statusTUIRefreshCollectorContext(context.Background(), c, procs, 0, collect)
}
func statusTUIRefreshCollectorContext(ctx context.Context, c *taba.Context, procs bool, id uint64, collect func(*taba.Context) statusLoadedMsg) tea.Cmd {
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		events := make(chan tea.Msg, 128)
		go func() {
			defer close(events)
			if procs {
				processes, err := statusProcesses(c)
				select {
				case events <- statusLoadedMsg{requestID: id, processes: processes, err: err, at: time.Now()}:
				case <-ctx.Done():
				}
				return
			}
			collector := *c
			collector.StatusProgress = func(message string) {
				select {
				case events <- statusProgressMsg{requestID: id, message: message, at: time.Now(), events: events}:
				default: // Drop progress when the UI cannot keep up; collection continues.
				}
			}
			result := collect(&collector)
			result.requestID = id
			select {
			case events <- result:
			case <-ctx.Done():
			}
		}()
		return statusRefreshStartedMsg{requestID: id, events: events}
	}
}
func (m *statusTUIModel) startPeriodicRefresh() tea.Cmd {
	m.startRefresh()
	m.foreground = false
	m.refreshID++
	parent := m.uiContext
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	m.refreshCancel = cancel
	return statusTUIRefreshID(ctx, m.context, m.all, m.procs, m.noFetch, m.fetchAge, m.refreshID)
}

func (m *statusTUIModel) startForegroundRefresh() tea.Cmd {
	m.startRefresh()
	m.foreground = true
	m.pendingForeground = false
	m.refreshID++
	parent := m.uiContext
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	m.refreshCancel = cancel
	c, id := m.context, m.refreshID
	return func() tea.Msg {
		events := make(chan tea.Msg, 128)
		go func() {
			defer close(events)
			collector := *c
			collector.StatusProgress = func(message string) {
				select {
				case events <- statusProgressMsg{requestID: id, message: message, at: time.Now(), events: events}:
				default: // Drop progress when the UI cannot keep up; collection continues.
				}
			}
			receiver, err := collector.StatusReadContext(ctx)
			var snapshot taba.StatusSnapshot
			if err == nil {
				snapshot, err = receiver.StatusForegroundSnapshot(ctx)
			}
			select {
			case events <- statusLoadedMsg{receiver: receiver, requestID: id, intent: taba.StatusRefreshForeground, snapshot: snapshot, err: err, at: time.Now(), forgeUsage: statusReadForgeUsage()}:
			case <-ctx.Done():
			}
		}()
		return statusRefreshStartedMsg{events: events, requestID: id}
	}
}

func statusCheckDev(collection string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		state, err := taba.EnsureDevFollow(ctx, collection)
		return statusDevMsg{state: state, err: err}
	}
}

func (m statusTUIModel) devIdle() bool {
	return !m.nextRunning && !m.refreshing && !m.runtimeReading && !m.devChecking
}

func (m statusTUIModel) devBlocksActions() bool {
	return m.devChecking || m.devError || m.devRestart != nil
}

func (m statusTUIModel) devRestartCommand() tea.Cmd {
	if m.devRestart != nil && !m.devRestart.needsCheck && m.devIdle() {
		return tea.Quit
	}
	return nil
}

func (m statusTUIModel) finishDevUpdate() (tea.Model, tea.Cmd) {
	if m.devRestart != nil && m.devRestart.needsCheck && m.devIdle() {
		m.devChecking = true
		m.devMessage = "dev: revalidating source before restart"
		return m, statusCheckDev(m.devCollection)
	}
	if command := m.devRestartCommand(); command != nil {
		m.devAutoExit = true
		return m, command
	}
	return m, nil
}

func (m statusTUIModel) devPresentation() statusTUIPresentation {
	anchor := m.scrollAnchor()
	state := statusTUIPresentation{Help: m.showHelp, Archived: m.showArchived, Log: m.showLog, Next: m.showNext,
		AnchorKey: anchor.key, AnchorOffset: anchor.offset, Scroll: m.scroll, Notice: m.nextNotice}
	if len(state.Notice) > 4096 {
		state.Notice = state.Notice[:4096]
	}
	if repos := statusNextRepos(m.snapshot); m.selectedNext >= 0 && m.selectedNext < len(repos) {
		state.Selected = statusNextIdentity(repos[m.selectedNext])
	}
	return state
}

func (m *statusTUIModel) restoreDevPresentation() {
	if m.devResume == nil {
		return
	}
	s := m.devResume
	m.showHelp, m.showArchived, m.showLog, m.showNext, m.nextNotice = s.Help, s.Archived, s.Log, s.Next, s.Notice
	m.scroll = max(0, s.Scroll)
	m.restoreScroll(statusTUIAnchor{key: s.AnchorKey, offset: max(0, s.AnchorOffset)})
	for i, repo := range statusNextRepos(m.snapshot) {
		if statusNextIdentity(repo) == s.Selected {
			m.selectedNext = i
			break
		}
	}
}

func (m statusTUIModel) devTick() (tea.Model, tea.Cmd, bool) {
	if m.devRestart != nil {
		if m.devIdle() {
			revalidating := m.devRestart.needsCheck
			next, command := m.finishDevUpdate()
			if revalidating {
				command = tea.Batch(statusTUITick(), command)
			}
			return next, command, true
		}
		return m, statusTUITick(), true
	}
	every := 3 * time.Second
	if !m.resourceObserved(time.Now()) {
		every = 5 * time.Minute
	}
	if m.devAllowed && !m.devChecking && m.context != nil && time.Since(m.devCheckAt) >= every {
		if m.devCollection == "" {
			cwd, _ := os.Getwd()
			m.devCollection = taba.FindCollectionRoot(cwd)
		}
		if m.devCollection == "" {
			m.devAllowed = false
			return m, statusTUITick(), true
		}
		m.devChecking, m.devCheckAt = true, time.Now()
		m.devMessage = "dev: checking source / building changes"
		return m, tea.Batch(statusTUITick(), statusCheckDev(m.devCollection)), true
	}
	return m, nil, false
}

func (m *statusTUIModel) startRefresh() {
	m.refreshing = true
	m.startedAt = time.Now()
	m.progressStep = "Starting refresh"
	m.progressKey = m.progressStep
	m.progressLog = []string{"0s  Starting refresh"}
}

var statusTUIProgressCounter = regexp.MustCompile(`^(.*) [0-9]+(?:/[0-9]+)?$`)

func statusTUIProgressKey(message string) string {
	if parts := statusTUIProgressCounter.FindStringSubmatch(message); len(parts) == 2 {
		return parts[1]
	}
	return message
}

func (m *statusTUIModel) focusLogTail() {
	if m.showLog {
		m.scroll = m.viewport(m.contentLayout()).limit
	}
}

func (m statusTUIModel) Init() tea.Cmd {
	query := m.altScrollQuery()
	if m.watcherPending {
		return tea.Batch(query, m.resourceTick(), statusRegisterWatcher(m.context, m.uiContext, m.uiCancel))
	}
	cmds := []tea.Cmd{query, m.resourceTick(), statusTUIRefreshContext(m.uiContext, m.context, m.all, m.procs, m.noFetch, m.fetchAge)}
	if m.context != nil && !m.all && !m.procs {
		cmds = append(cmds, m.runtimeTick())
	}
	return tea.Batch(cmds...)
}

// statusRuntimeMsg carries service states. They are read on their own short
// cycle: a full refresh, with its fetches and forge calls, would show a
// stopped or crashed service only minutes later.
type statusRuntimeMsg struct {
	items []taba.RuntimeItem
	at    time.Time
}

// statusRuntimeTickMsg is the one service timer. Each tick reads the states
// when a wtc svc action signalled a change, or when the last read is older
// than the polling interval, and otherwise just ticks again.
type statusRuntimeTickMsg struct{}

func statusTUIRuntimeRefresh(c *taba.Context) tea.Cmd {
	return func() tea.Msg { items, at := c.RuntimeStatusObserved(); return statusRuntimeMsg{items: items, at: at} }
}

// runtimeDue says whether the next tick reads the service states.
func (m statusTUIModel) runtimeDue(now time.Time) bool {
	if m.runtimeReading {
		return false
	}
	if signal := m.context.ServicesChangedAt(); signal.After(m.runtimeReadAt) {
		return true
	}
	every := 3 * time.Second
	if !m.resourceObserved(now) {
		every = time.Minute
	}
	return now.Sub(m.runtimeReadAt) >= every
}

func (m statusTUIModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// An unchanged service timer is not a second display clock. The UI
	// heartbeat still advances ages. Input and new observations update the
	// display clock; physical paints remain subject to the renderer frame cap.
	if _, unchangedClock := msg.(statusRuntimeTickMsg); !unchangedClock {
		m.paintAt = time.Now()
	}
	switch msg := msg.(type) {
	case statusStderrMsg:
		// New lines keep an open log at its end, unless the reader has
		// scrolled back.
		following := m.showLog && m.scroll >= m.viewport(m.contentLayout()).limit
		m.stderr = msg
		if following {
			m.focusLogTail()
		}
		return m, nil
	case statusWatcherReadyMsg:
		if msg.err != nil {
			m.lifecycleErr = msg.err
			return m, tea.Quit
		}
		if m.uiContext.Err() != nil {
			msg.cleanup()
			return m, tea.Quit
		}
		m.watcherPending, m.watcherCleanup = false, msg.cleanup
		m.resourceSignature = m.context.StatusResourceSignature()
		full := m.startPeriodicRefresh()
		if !m.all && !m.procs {
			m.runtimeReading, m.runtimeReadAt = true, time.Now()
			return m, tea.Batch(full, statusTUIRuntimeRefresh(m.context))
		}
		return m, full
	case tea.WindowSizeMsg:
		anchor := m.scrollAnchor()
		selectedVisible := m.selectedNextVisible()
		m.width, m.height = msg.Width, msg.Height
		m.restoreScroll(anchor)
		if selectedVisible {
			m.revealNext()
		}
	case tea.FocusMsg:
		m.focused = true
		m.observedUntil = time.Now().Add(time.Minute)
		if m.interval > 0 {
			m.nextRefresh = time.Now().Add(m.interval)
		}
	case tea.BlurMsg:
		m.focused = false
		m.observedUntil = time.Time{}
		if m.background > 0 {
			m.nextRefresh = time.Now().Add(m.background)
		}
	case statusRuntimeMsg:
		m.runtimeReading = false
		if !m.runtimeObservedAt.IsZero() && msg.at.Before(m.runtimeObservedAt) {
			return m, m.runtimeTick()
		}
		anchor := m.scrollAnchor()
		m.snapshot.Runtime, m.runtimeObservedAt = msg.items, msg.at
		m.snapshot.RuntimeObservedAt = msg.at
		m.runtimeSeen = true
		m.prunePending()
		m.followDetail()
		m.restoreScroll(anchor)
		if m.devRestart != nil {
			next, command := m.finishDevUpdate()
			return next, tea.Batch(m.runtimeTick(), command)
		}
		return m, m.runtimeTick()
	case statusRuntimeTickMsg:
		if m.devRestart != nil {
			next, command := m.finishDevUpdate()
			return next, tea.Batch(m.runtimeTick(), command)
		}
		if m.context == nil {
			return m, m.runtimeTick()
		}
		if now := time.Now(); m.runtimeDue(now) {
			// Stamp the read when it starts: a signal during it reads again.
			m.runtimeReading, m.runtimeReadAt = true, now
			return m, statusTUIRuntimeRefresh(m.context)
		}
		return m, m.runtimeTick()
	case statusRefreshStartedMsg:
		if msg.requestID != 0 && msg.requestID != m.refreshID {
			return m, nil
		}
		return m, statusTUIWaitInContext(m.uiContext, msg.events)
	case statusProgressMsg:
		if msg.requestID != 0 && msg.requestID != m.refreshID {
			return m, nil
		}
		if m.startedAt.IsZero() {
			m.startedAt = msg.at
		}
		m.progressStep = msg.message
		entry := fmt.Sprintf("%s  %s", msg.at.Sub(m.startedAt).Truncate(time.Second), msg.message)
		key := statusTUIProgressKey(msg.message)
		if key == m.progressKey && len(m.progressLog) > 0 {
			m.progressLog[len(m.progressLog)-1] = entry
		} else {
			m.progressLog = append(m.progressLog, entry)
		}
		m.progressKey = key
		m.focusLogTail()
		return m, statusTUIWaitInContext(m.uiContext, msg.events)
	case statusLoadedMsg:
		if msg.requestID != 0 && msg.requestID != m.refreshID {
			return m, nil
		}
		if clean, changed := taba.StatusWithoutChangedAuth(m.snapshot); changed {
			m.snapshot = clean
			m.snapshotLoaded = false
		}
		if msg.err == nil && !taba.StatusSnapshotAuthCurrent(msg.snapshot) {
			msg.err = fmt.Errorf("forge credential context changed before delivery")
			msg.snapshot = taba.StatusSnapshot{}
		}

		if m.refreshCancel != nil {
			m.refreshCancel()
			m.refreshCancel = nil
		}
		m.foreground = false
		anchor := m.scrollAnchor()
		selectedVisible := m.selectedNextVisible()
		selectedKey := ""
		if rows := statusNextRepos(m.snapshot); m.selectedNext < len(rows) {
			selectedKey = statusNextIdentity(rows[m.selectedNext])
		}
		if m.startedAt.IsZero() {
			m.startedAt = msg.at
		}
		m.refreshing = false
		m.progressStep = ""
		outcome := "Refresh finished"
		if msg.err != nil {
			outcome = "Refresh failed: " + msg.err.Error()
		} else if msg.intent == taba.StatusRefreshForeground {
			deferred, unavailable, observed := 0, 0, 0
			for _, row := range msg.snapshot.PRs {
				switch row.Freshness {
				case "deferred":
					deferred++
				case "unavailable", "stale":
					unavailable++
				case "live":
					observed++
				}
			}
			outcome = fmt.Sprintf("Refresh: %d live, %d deferred, %d unavailable/stale (l log; ? details)", observed, deferred, unavailable)
		} else if msg.fetched.Failed != 0 {
			plural := "es"
			if msg.fetched.Failed == 1 {
				plural = ""
			}
			outcome = fmt.Sprintf("Refresh finished: %d ref refresh%s failed; showing local refs", msg.fetched.Failed, plural)
		}
		m.progressLog = append(m.progressLog, fmt.Sprintf("%s  %s", msg.at.Sub(m.startedAt).Truncate(time.Second), outcome))
		m.focusLogTail()
		if msg.intent == taba.StatusRefreshForeground {
			for _, row := range msg.snapshot.PRs {
				m.progressLog = append(m.progressLog, statusTUISafe(taba.StatusPRObservationDetail(row)))
			}
		}
		if msg.forgeUsage.line != "" {
			m.forgeUsage = msg.forgeUsage
		}
		if msg.err == nil {
			m.lastRefresh = statusSnapshotTime(msg.snapshot)
			if m.procs {
				m.lastRefresh = msg.at
			}
			m.snapshotLoaded = true
		}
		m.nextRefresh = msg.at.Add(m.interval)
		if !m.resourceObserved(msg.at) {
			m.nextRefresh = msg.at.Add(m.background)
		}
		if m.context != nil {
			m.resourceSignature = m.context.StatusResourceSignature()
		}
		if msg.err != nil {
			m.errorText = msg.err.Error()
		} else {
			if msg.receiver != nil {
				m.context = msg.receiver.WithStatusContext(m.uiContext)
				m.context.StatusProgress = nil
			}
			// Service states from the short cycle are newer than the ones a
			// full refresh read when it started.
			live := m.snapshot.Runtime
			runtimeAt := msg.snapshot.RuntimeObservedAt
			if runtimeAt.IsZero() {
				runtimeAt = statusSnapshotTime(msg.snapshot)
			}
			m.snapshot = taba.StatusPreferNewerObservations(msg.snapshot, m.snapshot)
			m.selectedNext = min(m.selectedNext, max(0, len(statusNextRepos(m.snapshot))-1))
			for i, row := range statusNextRepos(m.snapshot) {
				if statusNextIdentity(row) == selectedKey {
					m.selectedNext = i
					break
				}
			}
			if live != nil && m.context != nil && !m.all && !m.procs && (m.runtimeSeen || !m.runtimeObservedAt.IsZero()) && (runtimeAt.IsZero() || m.runtimeObservedAt.After(runtimeAt)) {
				m.snapshot.Runtime = live
				m.snapshot.RuntimeObservedAt = m.runtimeObservedAt
			} else {
				m.runtimeObservedAt = runtimeAt
				m.snapshot.RuntimeObservedAt = runtimeAt
			}
			m.processes = msg.processes
			m.errorText = ""
			if msg.fetched.Failed != 0 {
				m.errorText = fmt.Sprintf("%d ref refresh(es) failed; showing local refs", msg.fetched.Failed)
			}
		}
		if m.showLog {
			m.focusLogTail()
		} else {
			m.restoreScroll(anchor)
			if selectedVisible {
				m.revealNext()
			}
		}
		if m.devResume != nil {
			m.restoreDevPresentation()
			m.devResume = nil
		}
		if m.pendingForeground && m.context != nil && !m.all && !m.procs {
			command := m.startForegroundRefresh()
			return m, command
		}
	case statusDevMsg:
		m.devChecking, m.devError = false, msg.err != nil
		m.devCheckAt = time.Now()
		m.devRestart = nil
		m.devMessage = ""
		if msg.err != nil {
			m.devMessage = "dev build stale: " + statusTUISafe(msg.err.Error())
		} else if msg.state.Active && msg.state.Build != nil && msg.state.Build.Generation != devRunningGeneration {
			m.devRestart = &statusDevRestart{collection: m.devCollection, binary: msg.state.Build.Binary, generation: msg.state.Build.Generation, needsCheck: !m.devIdle()}
			m.devMessage = "dev build ready; waiting for active work before restart"
		} else if !msg.state.Active && devRunningGeneration != "" {
			if devAmbientExecutable != "" {
				m.devRestart = &statusDevRestart{collection: m.devCollection, binary: devAmbientExecutable, needsCheck: !m.devIdle()}
				m.devMessage = "dev mode inactive; returning to the selected CLI when idle"
			} else {
				m.devError = true
				m.devMessage = "dev mode inactive; restart status with the selected CLI"
			}
		}
	case statusTickMsg:
		now := time.Now()
		if m.focused && !m.observedUntil.IsZero() && !now.Before(m.observedUntil) {
			m.focused = false
			base := m.lastRefresh
			if base.IsZero() {
				base = now
			}
			m.nextRefresh = base.Add(m.background)
		}
		changed := false
		if m.context != nil && !m.watcherPending {
			signature := m.context.StatusResourceSignature()
			changed = m.resourceSignature != "" && signature != m.resourceSignature
			m.resourceSignature = signature
			if changed {
				if clean, invalid := taba.StatusWithoutChangedAuth(m.snapshot); invalid {
					m.snapshot = clean
					m.snapshotLoaded = false
				}
			}

		}
		if !m.watcherPending && !m.refreshing && !m.nextRunning && (changed || !m.nextRefresh.IsZero() && !now.Before(m.nextRefresh)) {
			if m.devRestart == nil {
				command := m.startPeriodicRefresh()
				return m, tea.Batch(m.resourceTick(), command)
			}
		}
		if next, command, handled := m.devTick(); handled {
			return next, command
		}
		return m, m.resourceTick()
	case tea.MouseMotionMsg:
		if m.press.active && msg.Button != tea.MouseNone && (msg.X != m.press.x || msg.Y != m.press.y) {
			m.press.moved = true
		}
		m.hover = ""
		if item, ok := m.runtimeItemAt(msg.X, msg.Y); ok {
			m.hover = statusRuntimeHover(item)
		}
	case tea.MouseWheelMsg:
		m.press = statusTUIPress{}
		switch msg.Button {
		case tea.MouseWheelUp:
			m.scrollBy(-3)
		case tea.MouseWheelDown:
			m.scrollBy(3)
		}
	case tea.MouseClickMsg:
		m.press = statusTUIPress{}
		if msg.Button == tea.MouseLeft {
			row, target := m.pointerTarget(msg.X, msg.Y)
			m.press = statusTUIPress{active: true, x: msg.X, y: msg.Y, row: row, target: target}
		}
	case tea.MouseReleaseMsg:
		press := m.press
		m.press = statusTUIPress{}
		if !press.active || press.moved || msg.X != press.x || msg.Y != press.y || press.target == "" {
			break
		}
		// A redraw under a held press must not open another row's target.
		if row, target := m.pointerTarget(msg.X, msg.Y); row != press.row || target != press.target {
			break
		}
		if collection, group, ok := strings.Cut(strings.TrimPrefix(press.target, statusTUIDetailsTarget), "\x00"); ok && strings.HasPrefix(press.target, statusTUIDetailsTarget) {
			m.openDetails(collection, group)
			return m, nil
		}
		if press.target == statusTUIRefreshTarget {
			m.showLog = !m.showLog
			m.scroll = 0
			m.focusLogTail()
			if !m.showLog && m.showNext {
				m.revealNext()
			}
			return m, nil
		}
		return m, statusOpenURL(press.target)
	case tea.ModeReportMsg:
		if msg.Mode == statusAltScrollMode {
			return m, statusAltScrollReport(msg.Value)
		}
	case statusSelectionDoneMsg:
		if msg.err != nil {
			m.errorText = "selection view: " + msg.err.Error()
		}
		if msg.quit {
			return m.quit()
		}
	case statusOpenedMsg:
		if msg.err != nil {
			m.errorText = msg.err.Error()
		}
	case statusNextDoneMsg:
		if m.nextPending == nil {
			m.nextPending = map[string]bool{}
		}
		for _, key := range msg.pending {
			m.nextPending[key] = true
		}
		if m.nextCancel != nil {
			m.nextCancel()
			m.nextCancel = nil
		}
		m.nextPreview = nil
		m.nextSelected = nil
		m.nextRunning = false
		m.nextNotice = msg.text
		if msg.err != nil {
			m.nextNotice = msg.err.Error() + "\n" + msg.text
		}
		m.revealNextNotice()
		if m.devRestart != nil {
			return m.finishDevUpdate()
		}
		if !m.refreshing {
			command := m.startPeriodicRefresh()
			return m, command
		}
	case statusDetailsDoneMsg:
		m = m.detailsDone(msg)
		return m, nil
	case tea.KeyPressMsg:
		if m.watcherPending && (msg.String() == "enter" || msg.String() == "n" || msg.String() == "r") {
			return m, nil
		}
		if msg.String() == "v" {
			m.press, m.hover = statusTUIPress{}, ""
			return m, statusSelectionCommand(m.selectionView(time.Now()))
		}
		if m.interval > 0 && !m.resourceObserved(time.Now()) {
			m.nextRefresh = time.Now().Add(m.interval)
		}
		m.focused = true
		m.observedUntil = time.Now().Add(time.Minute)
		if m.showNext && !m.showLog && msg.String() != "q" && msg.String() != "ctrl+c" {
			repos := statusNextRepos(m.snapshot)
			switch msg.String() {
			case "esc", "n":
				m.showNext, m.scroll = false, 0
			case "up", "k":
				m.selectedNext = max(0, m.selectedNext-1)
				m.revealNext()
			case "down", "j":
				m.selectedNext = min(max(0, len(repos)-1), m.selectedNext+1)
				m.revealNext()
			case "pgup":
				m.scrollBy(-max(1, m.viewport(m.contentLayout()).body))
			case "pgdown":
				m.scrollBy(max(1, m.viewport(m.contentLayout()).body))
			case "home":
				m.scroll, m.hover = 0, ""
			case "end":
				m.scroll = m.viewport(m.contentLayout()).limit
				m.hover = ""
			case "space", " ":
				if !m.nextRunning && m.selectedNext < len(repos) {
					if m.nextSelected == nil {
						m.nextSelected = map[string]taba.StatusRepo{}
					}
					r := repos[m.selectedNext]
					id := statusNextIdentity(r)
					if _, ok := m.nextSelected[id]; ok {
						delete(m.nextSelected, id)
					} else if !m.nextPending[statusNextPendingKey(r)] {
						m.nextSelected[id] = r
					}
					m.nextPreview = nil
				}
			case "right", "l":
				if !m.nextRunning && m.selectedNext < len(repos) {
					if m.nextSelected == nil {
						m.nextSelected = map[string]taba.StatusRepo{}
					}
					r := repos[m.selectedNext]
					id := statusNextIdentity(r)
					if old, ok := m.nextSelected[id]; ok {
						r.Next = old.Next
					}
					m.nextSelected[id] = statusNextCycle(r)
					m.nextPreview = nil
				}
			case "s":
				if !m.nextRunning {
					if m.nextSelected == nil {
						m.nextSelected = map[string]taba.StatusRepo{}
					}
					for _, r := range repos {
						if _, ok := m.nextSelected[statusNextIdentity(r)]; !ok && !m.nextPending[statusNextPendingKey(r)] && (r.Choices == nil || r.Choices.Select(r.Next.Key) != nil) {
							m.nextSelected[statusNextIdentity(r)] = r
						}
					}
					m.nextPreview = nil
				}
			case "x":
				if !m.nextRunning {
					m.nextPending = nil
					m.nextNotice = "Retry enabled. Check the author conversation before selecting unchanged work again."
					m.revealNextNotice()
				}
			case "c":
				if m.nextCancel != nil {
					m.nextCancel()
					m.nextNotice = "Cancelling queued actions; active work is not undone…"
					m.revealNextNotice()
				}
			case "enter":
				if m.devBlocksActions() {
					return m, nil
				}
				if !m.refreshing && !m.nextRunning && len(m.nextSelected) > 0 {
					for _, r := range m.nextSelected {
						if m.nextPending[statusNextPendingKey(r)] {
							m.nextNotice = "An unchanged handoff is pending. Check the author conversation; x allows an explicit retry."
							m.revealNextNotice()
							return m, nil
						}
					}
					if m.nextPreview == nil && statusNextConfirmTargets(statusNextTargets(m.snapshot, m.nextSelected)) {
						var lines []string
						m.nextPreview = statusNextTargets(m.snapshot, m.nextSelected)
						for _, target := range m.nextPreview {
							lines = append(lines, target.Dir+": "+statusNextLabel(target.Next))
						}
						m.nextNotice = "Selected single steps:\n" + strings.Join(lines, "\n") + "\nEnter confirms; Space changes selection. Publication retains its authority requirements."
						m.revealNextNotice()
						return m, nil
					}
					if m.nextPreview == nil {
						m.nextPreview = statusNextTargets(m.snapshot, m.nextSelected)
					}
					ctx, cancel := context.WithCancel(context.Background())
					m.nextCancel = cancel
					m.nextRunning = true
					m.nextNotice = "Rechecking selected actions; c cancels queued work…"
					m.revealNextNotice()
					return m, statusNextBatch(ctx, m.context, append([]taba.StatusRepo(nil), m.nextPreview...), statusNextDefaultRunner())
				}
				if !m.refreshing && !m.nextRunning && m.selectedNext < len(repos) {
					if m.nextPending[statusNextPendingKey(repos[m.selectedNext])] {
						m.nextNotice = "An unchanged handoff is pending. Check the author conversation; x allows an explicit retry."
						m.revealNextNotice()
						return m, nil
					}
					m.nextRunning, m.nextNotice = true, "Rechecking the selected step…"
					m.revealNextNotice()
					ctx, cancel := context.WithCancel(context.Background())
					m.nextCancel = cancel
					return m, statusNextRunInContext(ctx, m.context, repos[m.selectedNext], statusNextDefaultRunner(), false)
				}
			}
			return m, nil
		}
		if m.showDetails && !m.showLog {
			if next, command, handled := m.detailsKey(msg.String()); handled {
				return next, command
			}
		}
		switch msg.String() {
		case "q", "ctrl+c":
			return m.quit()
		case "esc":
			m.showHelp = false
		case "?":
			m.showHelp = !m.showHelp
			m.scroll = 0
		case "n":
			if !m.procs && !m.watcherPending {
				m.showNext, m.showLog, m.showDetails, m.selectedNext, m.scroll = true, false, false, 0, 0
				m.revealNext()
			}
		case "d":
			if !m.procs && len(m.snapshot.Runtime) > 0 {
				m.openDetails("", "")
			}
		case "a":
			anchor := m.scrollAnchor()
			m.showArchived = !m.showArchived
			m.restoreScroll(anchor)
		case "r":
			if !m.nextRunning && !m.watcherPending {
				if m.refreshing {
					if !m.foreground {
						m.pendingForeground = true
						m.progressStep = "Refresh queued after current collection"
					}
				} else if m.context != nil && !m.all && !m.procs {
					command := m.startForegroundRefresh()
					return m, command
				} else {
					command := m.startPeriodicRefresh()
					return m, command
				}
			}
		case "l":
			m.showLog = !m.showLog
			m.scroll = 0
			m.focusLogTail()
			if !m.showLog && m.showNext {
				m.revealNext()
			}
		case "up", "k":
			m.scrollBy(-1)
		case "down", "j":
			m.scrollBy(1)
		case "pgup":
			m.scrollBy(-max(1, m.viewport(m.contentLayout()).body))
		case "pgdown":
			m.scrollBy(max(1, m.viewport(m.contentLayout()).body))
		case "home":
			m.scroll, m.hover = 0, ""
		case "end":
			m.scroll = m.viewport(m.contentLayout()).limit
			m.hover = ""
		}
	}
	return m.finishDevUpdate()
}

func (m statusTUIModel) quit() (tea.Model, tea.Cmd) {
	if m.uiCancel != nil {
		m.uiCancel()
	}
	if m.refreshCancel != nil {
		m.refreshCancel()
	}
	m.devAutoExit, m.devRestart = false, nil
	if m.nextCancel != nil {
		m.nextCancel()
	}
	if m.detailCancel != nil {
		m.detailCancel()
	}
	return m, tea.Quit
}

const statusTUIRefreshTarget = "\x00refresh-log"

// statusTUIDetailsTarget opens the details view; the collection and service
// group of the clicked row follow it, separated by NUL.
const statusTUIDetailsTarget = "\x00details\x00"

// pointerTarget is what a completed click at a cell would act on: the
// refresh-log marker, the details target of a service row or the details
// line, an ordinary TUI link, or nothing, with the logical row that owns it.
func (m statusTUIModel) pointerTarget(x, y int) (string, string) {
	header := m.headerLine()
	refreshIndex := strings.Index(header, "refreshing")
	headerWidth := m.width
	if headerWidth <= 0 {
		headerWidth = 80
	}
	if y == 0 && m.refreshing && refreshIndex >= 0 &&
		x >= runewidth.StringWidth(header[:refreshIndex]) &&
		x < min(headerWidth, runewidth.StringWidth(header)) {
		return "header", statusTUIRefreshTarget
	}
	if !m.noClick && !m.procs && !m.showNext {
		if target := m.buildClickTarget(x, y); target != "" {
			row, _ := m.visibleRow(x, y)
			return row.key, target
		}
	}
	if !m.procs && !m.showNext && !m.showLog && !m.showDetails {
		// A service's repo, name or state, or the details line, opens the
		// details: the keyboard's d, for the pointer.
		row, ok := m.visibleRow(x, y)
		width := m.width
		if width <= 0 {
			width = 80
		}
		if ok && row.service != nil && x < statusTUIRuntimeLayout(m.snapshot, width).localStart() {
			first := row.service.members[0]
			return row.key, statusTUIDetailsTarget + first.Collection + "\x00" + first.Group
		}
		if ok && row.key == "details-hint" {
			return row.key, statusTUIDetailsTarget + "\x00"
		}
	}
	return "", ""
}

func statusTUIFit(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if runewidth.StringWidth(value) <= width {
		return value + strings.Repeat(" ", width-runewidth.StringWidth(value))
	}
	if width == 1 {
		return "…"
	}
	var b strings.Builder
	used := 0
	for _, r := range value {
		w := runewidth.RuneWidth(r)
		if used+w >= width {
			break
		}
		b.WriteRune(r)
		used += w
	}
	return b.String() + strings.Repeat(" ", width-1-used) + "…"
}

func statusTUIPRConflict(pr *taba.StatusPRFacts) bool {
	return pr != nil && (pr.Merge == "CONFLICTING" || pr.Merge == "DIRTY")
}

func statusTUIBehind(row taba.StatusRepo) string {
	count := ""
	if row.Behind > 0 {
		count = fmt.Sprint(row.Behind)
	} else if row.BehindUnknown {
		count = "?"
	}
	if row.Conflict || statusTUIPRConflict(row.PR) {
		return "✗" + count
	}
	if count == "" {
		return "·"
	}
	return count
}

func statusTUIPRNumber(number string) string {
	if number == "" {
		return "·"
	}
	return "#" + statusTUISafe(number)
}

func statusTUIPRSignals(checks, merge, review *string, styled bool) [3]string {
	cells := [3]string{statusTUIPRGlyph(checks), statusTUIPRGlyph(merge), statusTUIPRGlyph(review)}
	if styled {
		for i := range cells {
			cells[i] = statusTUIGlyphStyle(cells[i])
		}
	}
	return cells
}

func statusTUIPRSuffix(pr *taba.StatusPRFacts, styled bool) string {
	cells := statusTUIPRSignals(&pr.Checks, &pr.Merge, &pr.Review, styled)
	suffix := strings.Join(cells[:], " ")
	if pr.Freshness == "stale" || pr.Freshness == "deferred" || pr.Freshness == "unavailable" {
		return pr.Freshness
	}
	if statusTUIPRConflict(pr) {
		warning := " conflict"
		if styled {
			warning = statusTUIStyle(warning, statusToneFailure)
		}
		suffix += warning
	}
	if pr.Draft {
		suffix += " ◇"
	}
	return suffix
}

// Numbers use the cohort width. Reserve " ↗" when it fits; the identifier
// takes priority over that optional marker within the same column.
func statusTUIPRNumberCell(number, target string, width int, styled bool, tone string) string {
	labelWidth, slot := max(1, width-2), "  "
	if ansi.StringWidth(statusTUIPRNumber(number)) > labelWidth {
		labelWidth, slot = width, ""
	}
	label := statusTUIFit(statusTUIPRNumber(number), labelWidth)
	if styled && number != "" && statusTUIURL(target) != "" {
		if slot != "" {
			slot = " ↗"
		}
		return statusTUILinkTone(label+slot, target, tone)
	}
	if styled {
		label = statusTUIStyle(label, statusToneLabel)
	}
	return label + slot
}

type statusRepoLayout struct {
	name, branch, pr, number, tree, ahead, behind, tip, prod, runtime int
	showTree, showSync, showBuilds, showRuntime                       bool
	hasTip, hasProd                                                   bool
}

func statusTUIRepoLayout(snapshot taba.StatusSnapshot, width int) statusRepoLayout {
	l := statusRepoLayout{name: 16, branch: 30, pr: 15, number: 1, tree: 4, ahead: 3, behind: 3, tip: 8, prod: 8,
		showTree: true, showSync: true}
	compactPRWidth := 1
	hasPR := false
	for _, row := range snapshot.Repos {
		if marks := len(statusRuntimeSlots(statusRuntimeItems(snapshot, row))); marks > 0 && width >= 60 {
			l.showRuntime = true
			// One column of air after the marks so they do not run into PR.
			l.runtime = max(l.runtime, len("LOCAL")+1, marks+1)
		}
		l.hasTip = l.hasTip || row.Tip != nil
		l.hasProd = l.hasProd || row.Prod != nil
		if row.Tree != "clean" {
			l.tree = max(l.tree, runewidth.StringWidth(row.Tree))
		}
		l.ahead = max(l.ahead, len(fmt.Sprint(row.Ahead)))
		l.behind = max(l.behind, runewidth.StringWidth(statusTUIBehindCell(row)))
		if row.PR != nil && row.PR.Number != "" {
			hasPR = true
			identifierWidth := ansi.StringWidth(statusTUIPRNumber(row.PR.Number))
			l.number = max(l.number, identifierWidth)
			if row.PR.Draft {
				identifierWidth += 2
			}
			if statusTUIPRConflict(row.PR) {
				identifierWidth += 2
			}
			compactPRWidth = max(compactPRWidth, identifierWidth)
		}
	}
	l.pr = max(l.pr, l.number+8)
	suffixWidth := 5
	for _, row := range snapshot.Repos {
		if row.PR != nil && row.PR.Number != "" {
			suffixWidth = max(suffixWidth, ansi.StringWidth(statusTUIPRSuffix(row.PR, false)))
		}
	}
	l.pr = max(l.pr, l.number+3+suffixWidth)
	// Build columns exist only for the tiers a provider reported on.
	l.showBuilds = l.hasTip || l.hasProd
	if !l.hasTip {
		l.tip = 0
	}
	if !l.hasProd {
		l.prod = 0
	}
	if width >= 100 {
		l.name = 20
	}
	if width < 72 {
		l.showBuilds = false
	}
	if width < 55 {
		l.showSync = false
	}
	if width < 46 {
		l.name = 10
	}
	if width < 40 {
		l.name = 8
		if !hasPR {
			l.pr = 8
		}
		l.showSync, l.showBuilds = false, false
		l.showTree = width >= 31
	}
	other := func() int {
		n := l.name + 1 + l.pr
		if l.showRuntime {
			n += 1 + l.runtime
		}
		if l.showTree {
			n += 1 + l.tree
		}
		if l.showSync {
			n += 1 + l.ahead + 1 + l.behind
		}
		if l.showBuilds {
			n += l.buildsWidth()
		}
		return n
	}
	minBranch := 8
	if width < 31 {
		minBranch = 6
	}
	if other()+minBranch+1 > width {
		l.showBuilds = false
	}
	if other()+minBranch+1 > width {
		l.showSync = false
	}
	if other()+minBranch+1 > width {
		l.showTree = false
	}
	// Reclaim descriptive space before clipping an identifier and its state markers.
	compactBudget := width - (other() - l.pr) - minBranch - 1
	l.name -= min(max(0, compactPRWidth-compactBudget), max(0, l.name-len("REPO")))
	l.pr = min(l.pr, max(1, width-(other()-l.pr)-minBranch-1))
	l.branch = max(minBranch, min(l.branch, width-other()-1))
	// Reserve two number-field spare cells, one gap and the five-cell C/M/R suffix.
	// Per-row state labels compact before they can displace another row's signals.
	l.number = min(l.number, max(0, l.pr-2-1-5))
	return l
}

// LOCAL sits between BRANCH and PR: what runs here comes before what is
// under review.
func (l statusRepoLayout) runtimeStart() int { return l.name + 1 + l.branch + 1 }
func (l statusRepoLayout) prStart() int {
	if l.showRuntime {
		return l.runtimeStart() + l.runtime + 1
	}
	return l.runtimeStart()
}

// buildsWidth is the width of the build columns, each with its leading space.
func (l statusRepoLayout) buildsWidth() int {
	n := 0
	if l.hasTip {
		n += 1 + l.tip
	}
	if l.hasProd {
		n += 1 + l.prod
	}
	return n
}

func (l statusRepoLayout) prodStart() int {
	if l.hasTip {
		return l.tipStart() + l.tip + 1
	}
	return l.tipStart()
}
func (l statusRepoLayout) tipStart() int {
	start := l.prStart() + l.pr + 1 + l.tree
	if l.showSync {
		start += 1 + l.ahead + 1 + l.behind
	}
	return start + 1
}

func statusTUIRepoURL(row taba.StatusRepo) string {
	if row.Forge != "github.com" && row.Forge != "bitbucket.org" {
		return ""
	}
	parts := strings.Split(row.Slug, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return "https://" + row.Forge + "/" + url.PathEscape(parts[0]) + "/" + url.PathEscape(parts[1])
}

func statusTUIBranchURL(row taba.StatusRepo) string {
	base := statusTUIRepoURL(row)
	if base == "" || row.Branch == "" {
		return ""
	}
	if row.Forge == "bitbucket.org" {
		return base + "/src/" + url.PathEscape(row.Branch) + "/"
	}
	return base + "/tree/" + strings.ReplaceAll(url.PathEscape(row.Branch), "%2F", "/")
}

func statusTUIBuildCell(prefix string, build *taba.StatusBuild) string {
	if build == nil {
		return "·"
	}
	glyph := "·"
	if build.Checks != nil {
		switch *build.Checks {
		case "SUCCESS":
			glyph = "✓"
		case "FAILURE", "ERROR":
			glyph = "✗"
		case "PENDING", "EXPECTED":
			glyph = "●"
		}
	}
	if build.Error == "" && build.HeadInBuild != nil && !*build.HeadInBuild {
		// The build is real but does not contain this row's HEAD.
		glyph = "○"
	}
	cell := prefix + glyph
	if build.Build != nil && *build.Build != "" {
		cell += "#" + *build.Build
	}
	return cell
}

func statusTUIRepoPRCell(pr *taba.StatusPRFacts, width int, styled bool, numberWidth ...int) string {
	if pr == nil || pr.Number == "" {
		return statusTUIFit("·", width)
	}
	if pr.Merge != "MERGED" {
		copy := *pr
		copy.Freshness = taba.StatusPRPresentationFreshness(copy.Freshness, copy.ObservedAt, copy.URL, time.Now())
		pr = &copy
	}
	n := ansi.StringWidth(statusTUIPRNumber(pr.Number))
	if len(numberWidth) > 0 {
		n = numberWidth[0]
	}
	cell := statusTUIPRNumberCell(pr.Number, pr.URL, n+2, styled, statusToneLink) + " " + statusTUIPRSuffix(pr, styled)
	if ansi.StringWidth(cell) > width || ansi.StringWidth(statusTUIPRNumber(pr.Number)) > n+2 {
		// Draft state can use spare number-field cells while signals stay aligned.
		// The merge signal itself preserves conflict state without the long label.
		draft := ""
		if pr.Draft {
			draft = " ◇"
			if styled {
				draft = statusTUIStyle(draft, statusToneDim)
			}
		}
		signals := statusTUIPRSignals(&pr.Checks, &pr.Merge, &pr.Review, styled)
		suffix := strings.Join(signals[:], " ")
		numberCells, draftWidth := n+2, ansi.StringWidth(draft)
		if ansi.StringWidth(statusTUIPRNumber(pr.Number))+draftWidth <= numberCells && numberCells+1+ansi.StringWidth(suffix) <= width {
			compact := statusTUIPRNumberCell(pr.Number, pr.URL, numberCells-draftWidth, styled, statusToneLink) + draft + " " + suffix
			if !styled {
				return statusTUIFit(compact, width)
			}
			return statusTUIFitANSI(compact, width)
		}
		// Preserve PR state before optional signals if the cell or full identifier exceeds its column.
		marker, label := "", statusTUIPRNumber(pr.Number)
		if statusTUIPRConflict(pr) {
			marker = "✗ "
			if styled {
				marker = statusTUIStyle(marker, statusToneFailure)
			}
		}
		if pr.Draft {
			draft := "◇ "
			if styled {
				draft = statusTUIStyle(draft, statusToneDim)
			}
			marker += draft
		}
		if styled {
			label = statusTUILinkCell(label, pr.URL, statusToneLabel)
		}
		if !styled {
			return statusTUIFit(marker+label, width)
		}
		return statusTUIFitANSI(marker+label, width)
	}
	if !styled {
		return statusTUIFit(cell, width)
	}
	return statusTUIFitANSI(cell, width)
}

// statusTUIBaseMarker follows a ↓ count taken against a collection-local base
// override. The row shows only this marker. The ref and reason are in ? help,
// Markdown, JSON and `repo base show`; plain output names the repositories.
const statusTUIBaseMarker = "*"

func statusTUIBaseOverride(row taba.StatusRepo) bool {
	return row.DevelopmentBase != nil && row.DevelopmentBase.Source == "collection"
}

// statusTUIComparesOverride reports whether the ↓ count uses the override:
//   - no comparison_ref (older snapshots): the count used the development
//     base, which is the override;
//   - origin/<override branch>, or the override branch itself as a local
//     branch for an owner without a remote: it uses the override;
//   - any other ref is an open PR's base, which replaced the comparison.
func statusTUIComparesOverride(row taba.StatusRepo) bool {
	return statusTUIBaseOverride(row) && (row.ComparisonRef == "" ||
		gitref.OriginBranch(row.ComparisonRef) == gitref.OriginBranch(row.DevelopmentBase.EffectiveRef))
}

// statusTUIBehindCell is the ↓ cell text, marked while it uses the override.
func statusTUIBehindCell(row taba.StatusRepo) string {
	text := statusTUIBehind(row)
	if statusTUIComparesOverride(row) {
		text += statusTUIBaseMarker
	}
	return text
}

// statusTUIBaseOverrideDetails describes collection base overrides for an
// explicit detail surface. Repositories that share a ref and reason share one
// entry, so a repeated reason is shown once.
func statusTUIBaseOverrideDetails(snapshot taba.StatusSnapshot) []string {
	type group struct {
		ref, reason string
		names       []string
		comparisons []string
	}
	var groups []*group
	byKey := map[[2]string]*group{}
	for _, row := range snapshot.Repos {
		if !statusTUIBaseOverride(row) {
			continue
		}
		key := [2]string{row.DevelopmentBase.EffectiveRef, row.DevelopmentBase.Reason}
		g := byKey[key]
		if g == nil {
			g = &group{ref: key[0], reason: key[1]}
			byKey[key] = g
			groups = append(groups, g)
		}
		name := statusTUIRepoName(snapshot, row)
		g.names = append(g.names, name)
		if !statusTUIComparesOverride(row) {
			g.comparisons = append(g.comparisons, name+" ↓ vs PR base "+fmt.Sprintf("%q", row.ComparisonRef))
		}
	}
	var lines []string
	for _, g := range groups {
		text := "Base " + fmt.Sprintf("%q", g.ref) + " (collection) for " + strings.Join(g.names, ", ") + ": " + fmt.Sprintf("%q", g.reason)
		if len(g.comparisons) > 0 {
			text += "; " + strings.Join(g.comparisons, "; ")
		}
		lines = append(lines, statusTUISafe(text))
	}
	return lines
}

// statusTUIBaseOverrideNote is plain output's pointer to the override details,
// which a non-interactive table cannot open: a blank separator and one line.
func statusTUIBaseOverrideNote(snapshot taba.StatusSnapshot, width int) []string {
	var names []string
	for _, row := range snapshot.Repos {
		if statusTUIBaseOverride(row) {
			names = append(names, statusTUIRepoName(snapshot, row))
		}
	}
	if len(names) == 0 {
		return nil
	}
	text := statusTUIBaseMarker + " collection base override (" + fmt.Sprint(len(names)) + "): " + branding.Text("{{command}} repo base show <repo>") + " · " + strings.Join(names, ", ")
	return []string{"", statusTUIFit(statusTUISafe(text), max(1, width))}
}

const statusTUIUnenlistedMarker = "unenlisted"

func statusTUIUnenlisted(row taba.StatusPRRow) bool {
	return row.NotEnlisted && row.EnlistCommand != ""
}

func statusTUIUnenlistedDetail(row taba.StatusPRRow) string {
	text := "#" + row.Number + " " + row.Repo + " not enlisted"
	if row.EnlistHold != "" {
		text += " (" + row.EnlistHold + ")"
	}
	return statusTUISafe(text + ": " + row.EnlistCommand)
}

func statusTUIUnenlistedDetails(snapshot taba.StatusSnapshot) []string {
	var lines []string
	for _, row := range snapshot.PRs {
		if statusTUIUnenlisted(row) {
			lines = append(lines, statusTUIUnenlistedDetail(row))
		}
	}
	return lines
}

func statusTUIUnenlistedNote(snapshot taba.StatusSnapshot, width int) []string {
	var rows []taba.StatusPRRow
	for _, row := range snapshot.PRs {
		if statusTUIUnenlisted(row) {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 || snapshot.ShowCollectionColumn {
		return nil
	}
	text := statusTUISafe(statusTUIUnenlistedMarker + " (1): " + rows[0].EnlistCommand)
	if rows[0].EnlistHold != "" {
		text += statusTUISafe(" · " + rows[0].EnlistHold)
	}
	if len(rows) > 1 {
		var names []string
		for _, row := range rows {
			names = append(names, row.Repo+"#"+row.Number)
		}
		text = statusTUISafe(statusTUIUnenlistedMarker + " (" + fmt.Sprint(len(rows)) + "): " + branding.Text("{{command}} pr enlist <repo> <n> --branch <branch>") + " · " + strings.Join(names, ", "))
	}
	return []string{"", statusTUIFit(text, max(1, width))}
}

func statusTUIRepoName(snapshot taba.StatusSnapshot, row taba.StatusRepo) string {
	if snapshot.ShowCollectionColumn {
		return row.Collection + "/" + row.Dir
	}
	return row.Dir
}

func statusTUIRepoLines(snapshot taba.StatusSnapshot, width int, styled bool, position ...func(int, taba.StatusRepo)) []string {
	l := statusTUIRepoLayout(snapshot, width)
	header := statusTUIFit("REPO", l.name) + " " + statusTUIFit("BRANCH", l.branch)
	if l.showRuntime {
		header += " " + statusTUIFit("LOCAL", l.runtime)
	}
	header += " " + statusTUIFit(statusTUIFit("PR", l.number+2)+" C M R", l.pr)
	if l.showTree {
		header += " " + statusTUIFit("±", l.tree)
	}
	if l.showSync {
		header += " " + statusTUIFit("↑", l.ahead) + " " + statusTUIFit("↓", l.behind)
	}
	if l.showBuilds && l.hasTip {
		header += " " + statusTUIFit("TEST", l.tip)
	}
	if l.showBuilds && l.hasProd {
		header += " " + statusTUIFit("PROD", l.prod)
	}
	if styled {
		header = statusTUIStyle(header, statusToneHeading)
	}
	lines := []string{header}
	for _, row := range snapshot.Repos {
		if len(position) > 0 {
			position[0](len(lines), row)
		}
		lines = append(lines, statusTUIRepoRow(snapshot, l, row, styled))
	}
	if len(snapshot.Repos) == 0 {
		lines = append(lines, "(no worktrees)")
	}
	return lines
}

// statusTUIRepoRow renders one repository as exactly one physical line. Row
// renderers return a string, not lines: explanations, reasons and diagnostics
// belong in an explicit detail surface, never beneath the row.
func statusTUIRepoRow(snapshot taba.StatusSnapshot, l statusRepoLayout, row taba.StatusRepo, styled bool) string {
	name := statusTUIRepoName(snapshot, row)
	tree := "·"
	if row.Conflict {
		tree = "✗"
	} else if row.Operation != "" {
		tree = "⚠"
	} else if row.Tree != "" && row.Tree != "clean" {
		tree = row.Tree
	}
	nameCell := statusTUIFit(statusTUISafe(name), l.name)
	branchCell := statusTUIFit(statusTUISafe(row.BranchDisplay), l.branch)
	prCell := statusTUIRepoPRCell(row.PR, l.pr, styled, l.number)
	if styled {
		if target := statusTUIRepoURL(row); target != "" {
			nameCell = statusTUILinkCell(nameCell, target, statusToneLabel)
		} else {
			nameCell = statusTUIStyle(nameCell, statusToneLabel)
		}
		if target := statusTUIBranchURL(row); target != "" {
			tone := statusToneSecondaryLink
			if row.BranchKind == "detached" {
				tone = statusToneDim
			}
			branchCell = statusTUILinkCell(branchCell, target, tone)
		} else if row.BranchKind == "detached" {
			branchCell = statusTUIStyle(branchCell, statusToneDim)
		}
	}
	treeCell := statusTUIFit(tree, l.tree)
	if styled {
		if tree == "·" {
			treeCell = statusTUIStyle(treeCell, statusToneDim)
		} else if row.Conflict {
			treeCell = statusTUIStyle(treeCell, statusToneFailure)
		} else {
			treeCell = statusTUIStyle(treeCell, statusToneWarning)
		}
	}
	line := nameCell + " " + branchCell
	if l.showRuntime {
		line += " " + statusRuntimeCell(statusRuntimeItems(snapshot, row), l.runtime, styled)
	}
	line += " " + prCell
	if l.showTree {
		line += " " + treeCell
	}
	if l.showSync {
		ahead, behind := "·", statusTUIBehindCell(row)
		if row.Ahead > 0 {
			ahead = fmt.Sprint(row.Ahead)
		} else if row.AheadUnknown {
			ahead = "?"
		}
		aheadCell, behindCell := statusTUIFit(ahead, l.ahead), statusTUIFit(behind, l.behind)
		if styled {
			if row.Ahead > 0 {
				aheadCell = statusTUIStyle(aheadCell, statusToneSuccess)
			} else {
				aheadCell = statusTUIStyle(aheadCell, statusToneDim)
			}
			if row.Conflict || statusTUIPRConflict(row.PR) {
				behindCell = statusTUIStyle(behindCell, statusToneFailure)
			} else if row.Behind > 0 || row.BehindUnknown {
				behindCell = statusTUIStyle(behindCell, statusToneWarning)
			} else {
				behindCell = statusTUIStyle(behindCell, statusToneDim)
			}
		}
		line += " " + aheadCell + " " + behindCell
	}
	if l.showBuilds {
		tipCell := statusTUIFit(statusTUIBuildCell("T", row.Tip), l.tip)
		prodCell := statusTUIFit(statusTUIBuildCell("P", row.Prod), l.prod)
		if styled {
			tipCell = statusTUIBuildLink(tipCell, row.Tip)
			prodCell = statusTUIBuildLink(prodCell, row.Prod)
		}
		if l.hasTip {
			line += " " + tipCell
		}
		if l.hasProd {
			line += " " + prodCell
		}
	}
	return line
}

// runtimeItemAt returns the service, tunnel or resource whose mark is at a cell.
func (m statusTUIModel) runtimeItemAt(x, y int) (taba.RuntimeItem, bool) {
	if m.showLog || m.showNext || m.procs {
		return taba.RuntimeItem{}, false
	}
	row, ok := m.visibleRow(x, y)
	if !ok || row.repo == nil {
		return taba.RuntimeItem{}, false
	}
	width := m.width
	if width <= 0 {
		width = 80
	}
	layout := statusTUIRepoLayout(m.snapshot, width)
	items := statusRuntimeItems(m.snapshot, *row.repo)
	slots := statusRuntimeSlots(items)
	if index := x - layout.runtimeStart(); layout.showRuntime && index >= 0 && index < min(len(slots), layout.runtime) && slots[index].item >= 0 {
		return items[slots[index].item], true
	}
	return taba.RuntimeItem{}, false
}

func (m statusTUIModel) buildClickTarget(x, y int) string {
	if m.showLog || m.showNext || m.procs || os.Getenv("TERM") == "dumb" {
		return ""
	}
	row, ok := m.visibleRow(x, y)
	if !ok {
		return ""
	}
	width := m.width
	if width <= 0 {
		width = 80
	}
	if row.repo != nil {
		r := *row.repo
		if item, ok := m.runtimeItemAt(x, y); ok {
			if statusRuntimeLive(item) {
				return statusTUIURL(item.URL)
			}
			return ""
		}
		layout := statusTUIRepoLayout(m.snapshot, width)
		if x < layout.name {
			return statusTUIURL(statusTUIRepoURL(r))
		}
		if x >= layout.name+1 && x < layout.name+1+layout.branch {
			return statusTUIURL(statusTUIBranchURL(r))
		}
		prStart := layout.prStart()
		if x >= prStart && x < prStart+layout.pr && r.PR != nil {
			return statusTUIURL(r.PR.URL)
		}
		if !layout.showBuilds {
			return ""
		}
		var build *taba.StatusBuild
		if start := layout.tipStart(); layout.hasTip && x >= start && x < start+layout.tip {
			build = r.Tip
		} else if start := layout.prodStart(); layout.hasProd && x >= start && x < start+layout.prod {
			build = r.Prod
		}
		if build != nil && build.URL != nil {
			return statusTUIURL(*build.URL)
		}
		return ""
	}
	if m.reposOnly || m.snapshot.ShowCollectionColumn {
		return ""
	}
	if row.service != nil {
		return statusTUIURL(statusTUIRuntimeLayout(m.snapshot, width).urlAt(*row.service, x))
	}
	visible, _ := statusTUIVisiblePRs(m.snapshot, m.showArchived)
	if row.pr != nil && row.pr.URL != nil && x < statusTUIPRLayout(width, visible...).number {
		return statusTUIURL(*row.pr.URL)
	}
	return ""
}

func (m statusTUIModel) effectiveScroll() int {
	return m.viewport(m.contentLayout()).scroll
}

func statusOpenURL(target string) tea.Cmd {
	return func() tea.Msg {
		tool := "xdg-open"
		if runtime.GOOS == "darwin" {
			tool = "open"
		}
		command := exec.Command(tool, target)
		if err := command.Run(); err != nil {
			return statusOpenedMsg{err: fmt.Errorf("open status URL: %w", err)}
		}
		return statusOpenedMsg{}
	}
}

func statusTUIPRGlyph(value *string) string {
	if value == nil {
		return "·"
	}
	switch *value {
	case "SUCCESS", "approved", "MERGEABLE", "CLEAN":
		return "✓"
	case "FAILURE", "ERROR", "changes", "CONFLICTING", "DIRTY":
		return "✗"
	case "PENDING", "EXPECTED", "waiting":
		return "●"
	case "BEHIND":
		return "↓"
	case "BLOCKED":
		return "⊘"
	case "commented":
		return "✎"
	case "noreviewers":
		return "∅"
	}
	return "·"
}

// statusTUIFollowState names the tier a merged PR is waiting on and how that
// tier's build stands, with the tone to show it in.
func statusTUIFollowState(follow *taba.StatusFollow) (string, string) {
	if follow == nil {
		return "merged", statusToneDim
	}
	if follow.Stage == "done" {
		return "✓ built", statusToneSuccess
	}
	stage := "test"
	if follow.Stage == "prod" {
		stage = "prod"
	}
	switch follow.Checks {
	case "WAITING":
		return "→ " + stage, statusToneWarning
	case "PENDING", "EXPECTED":
		return "● " + stage, statusToneWarning
	case "FAILURE", "ERROR":
		return "✗ " + stage, statusToneFailure
	case "UNKNOWN":
		return "? " + stage, statusToneDim
	}
	return "merged", statusToneDim
}

func statusTUIMergedPR(row taba.StatusPRRow) bool {
	// Match the existing retention rule when an older snapshot lacks optional
	// merge signals. Unconfirmed state-only payloads gain no new authority.
	knownState := row.State == "MERGED" && row.Freshness != "stale" && row.Freshness != "deferred" && row.Freshness != "unavailable"
	return knownState || row.Merge != nil && *row.Merge == "MERGED" || row.MergedOn != nil && *row.MergedOn != ""
}

func statusTUIPresentationRow(row taba.StatusPRRow, now time.Time) taba.StatusPRRow {
	if row.Archived || statusTUIMergedPR(row) {
		return row
	}
	old := row.Freshness
	url := ""
	if row.URL != nil {
		url = *row.URL
	}
	row.Freshness = taba.StatusPRPresentationFreshness(old, row.ObservedAt, url, now)
	if row.Freshness != old {
		row.ObservationReason = "unknown"
		if row.Freshness == "stale" {
			row.ObservationReason = "observation-expired"
		}
	}
	return row
}

func statusTUIVisiblePRs(snapshot taba.StatusSnapshot, showArchived bool) ([]taba.StatusPRRow, int) {
	active := make([]taba.StatusPRRow, 0, len(snapshot.PRs))
	merged := make([]taba.StatusPRRow, 0)
	archived := make([]taba.StatusPRRow, 0)
	for _, row := range taba.StatusPRsByPriority(snapshot.PRs) {
		switch {
		case row.Archived:
			archived = append(archived, row)
		case statusTUIMergedPR(row) && !row.OnBranch:
			merged = append(merged, row)
		default:
			active = append(active, row)
		}
	}
	active = append(active, merged...)
	if showArchived {
		active = append(active, archived...)
	}
	return active, len(archived)
}

type statusPRLayout struct {
	number, repo, state, title int
	signalWidths               [3]int
	signals                    bool
}

func statusTUIPRLayout(width int, rows ...taba.StatusPRRow) statusPRLayout {
	l := statusPRLayout{number: 5, repo: 16, state: 10, signalWidths: [3]int{1, 1, 1}, signals: true}
	identifier := 1
	for _, row := range rows {
		identifier = max(identifier, ansi.StringWidth(statusTUIPRNumber(row.Number)))
		l.number = max(l.number, identifier+2)
	}
	switch {
	case width >= 52:
	case width >= 40:
		l.repo, l.state = 12, 8
	case width >= 34:
		l.repo, l.state, l.signals = 10, 8, false
	default:
		l.repo, l.state, l.signals = 8, 7, false
	}
	if width >= 100 {
		l.repo = 20
	}
	if width >= 80 {
		l.signalWidths = [3]int{6, 5, 7}
	}
	signalWidth := 0
	if l.signals {
		for _, n := range l.signalWidths {
			signalWidth += n + 1
		}
	}
	// Prefer the identifier to optional signals and wider descriptive columns.
	numberBudget := func() int { return width - l.repo - l.state - signalWidth - 4 }
	if identifier > numberBudget() && l.signals {
		l.signals, signalWidth = false, 0
	}
	if identifier > numberBudget() {
		l.repo -= min(identifier-numberBudget(), max(0, l.repo-len("REPO")))
	}
	if identifier > numberBudget() {
		l.state -= min(identifier-numberBudget(), max(0, l.state-len("STATE")))
	}
	l.number = min(l.number, max(3, numberBudget()))
	prefix := l.number + 1 + l.repo + 1 + l.state + 1 + signalWidth
	l.title = max(1, width-prefix)
	return l
}

func statusTUIPRLines(snapshot taba.StatusSnapshot, width int, showArchived, styled bool, position ...func(int, taba.StatusPRRow)) []string {
	if snapshot.ShowCollectionColumn {
		return nil
	}
	heading := "PRs"
	if styled {
		heading = statusTUIStyle(heading, statusToneHeading)
	}
	visible, archived := statusTUIVisiblePRs(snapshot, showArchived)
	l := statusTUIPRLayout(width, visible...)
	header := statusTUIFit("PR", l.number) + " " + statusTUIFit("REPO", l.repo) + " " + statusTUIFit("STATE", l.state) + " "
	if l.signals {
		labels := [3]string{"C", "M", "R"}
		if l.signalWidths[0] > 1 {
			labels = [3]string{"CHECKS", "MERGE", "REVIEWS"}
		}
		for i, label := range labels {
			header += statusTUIFit(label, l.signalWidths[i]) + " "
		}
	}
	header += statusTUIFit("TITLE", l.title)
	if styled {
		header = statusTUIStyle(header, statusToneDim)
	}
	lines := []string{"", heading, header}
	for _, row := range visible {
		// Lifecycle and freshness are separate: expiry, a deferred or a failed
		// recheck ages the observation, not a known closure. Keep the terminal
		// label while showing its recheck age separately below.
		knownClosed := taba.StatusPRKnownClosure(row, time.Now())
		row = statusTUIPresentationRow(row, time.Now())
		label := statusTUISafe(row.DisplayTitle)
		if label == "" {
			label = statusTUISafe(row.Title)
		}
		if label == "" {
			label = "PR " + statusTUIPRNumber(row.Number)
		}
		state := "open"
		merged := statusTUIMergedPR(row)
		retained := row.OnBranch && (row.State == "MERGED" || merged)
		if title := statusTUISafe(row.Title); retained && title != "" {
			// One line per PR: the title leads; STATE carries the landing state
			// (unless a merge conflict takes precedence) and the full explanation
			// follows only where it fits. Help repeats it for every retained branch.
			label = title + " · " + row.LandingLabel()
		}
		if statusTUIUnenlisted(row) {
			if title := statusTUISafe(row.Title); title != "" {
				label = title
			}
			label = statusTUIUnenlistedMarker + " · " + label
		}
		closed := !merged && knownClosed
		if closed {
			state = strings.ToLower(row.State)
		} else if row.Merge != nil && (*row.Merge == "CONFLICTING" || *row.Merge == "DIRTY") {
			state = "✗ conflict"
		} else if row.OnBranch {
			state = "⚠ catch-up"
			if row.Landing != nil {
				switch row.Landing.State {
				case "follow-up":
					state = "⚠ extra"
				case "unknown":
					state = "unknown"
					if row.State == "MERGED" || merged {
						state = "merged?"
					}
				}
			}
		} else if row.Draft {
			state = "◇ draft"
		} else if merged {
			state, _ = statusTUIFollowState(row.Follow)
		} else if row.State == "UNKNOWN" {
			state = "unknown"
		}
		target := ""
		if row.URL != nil {
			target = *row.URL
		}
		linkTone := statusToneLink
		if merged && !row.OnBranch {
			linkTone = statusToneDim
		}
		// A known closure is struck through at once; archiving only
		// decides whether the row is listed.
		if closed {
			linkTone = statusToneDim + ";9"
		}
		number := statusTUIPRNumberCell(row.Number, target, l.number, styled, linkTone)
		repo := statusTUIFit(statusTUISafe(row.Repo), l.repo)
		if mark := taba.StatusPRFreshnessMark(row.Freshness, row.ObservedAt, time.Now()); mark != "" && !merged {
			if closed {
				label = mark + " " + label
			} else if retained {
				// The merge is not confirmed, so no landing outcome is shown, but
				// the row still warns that the worktree remains on its branch.
				state = "⚠ " + mark
			} else {
				state = mark
			}
		}
		stateCell := statusTUIFit(state, l.state)
		signals := statusTUIPRSignals(row.Checks, row.Merge, row.Review, styled)
		// Completed or closed work carries no active check, merge or review signals:
		// their scope is historical.
		if merged && !row.OnBranch || closed {
			signals = statusTUIPRSignals(nil, nil, nil, styled)
		}
		title := statusTUIFit(label, l.title)
		if styled {
			rowTone := statusToneLabel
			if merged && !row.OnBranch {
				rowTone = statusToneDim
			}
			if closed {
				rowTone = statusToneDim + ";9"
			}
			repo = statusTUIStyle(repo, rowTone)
			title = statusTUIStyle(title, rowTone)
			if row.Merge != nil && (*row.Merge == "CONFLICTING" || *row.Merge == "DIRTY") {
				stateCell = statusTUIStyle(stateCell, statusToneFailure)
			} else if row.OnBranch {
				stateCell = statusTUIStyle(stateCell, statusToneWarning)
			} else if merged {
				_, tone := statusTUIFollowState(row.Follow)
				stateCell = statusTUIStyle(stateCell, tone)
			} else {
				stateCell = statusTUIStyle(stateCell, statusToneDim)
			}
		}
		line := number + " " + repo + " " + stateCell + " "
		if l.signals {
			for i, signal := range signals {
				line += statusTUIFitANSI(signal, l.signalWidths[i]) + " "
			}
		}
		if len(position) > 0 {
			position[0](len(lines), row)
		}
		lines = append(lines, line+title)
	}
	if len(snapshot.PRs) == 0 {
		lines = append(lines, "(none enlisted)")
	}
	if archived > 0 && !showArchived {
		hint := fmt.Sprintf("%d archived PR(s) hidden; press a", archived)
		if width < 40 {
			hint = fmt.Sprintf("archived (%d) · a", archived)
		}
		if styled {
			if width >= 40 {
				hint = fmt.Sprintf("▸ archived (%d) · a to show", archived)
			}
			hint = statusTUIStyle(statusTUIFit(hint, width), statusToneDim)
		} else {
			hint = statusTUIFit(hint, width)
		}
		lines = append(lines, hint)
	}
	for _, orphan := range snapshot.Orphans {
		warning := fmt.Sprintf("⚠ %s on %s: PR %s; catch-up", orphan.Repo, orphan.Branch, orphan.State)
		if styled {
			warning = statusTUIStyle(statusTUIFit(warning, width), statusToneWarning)
		} else {
			warning = statusTUIFit(warning, width)
		}
		lines = append(lines, warning)
	}
	return lines
}

// statusTUIRetiredLines lists the folders a retire left behind. Only workspace
// sweeps carry them, so they render outside the collection's PR section.
func statusTUIRetiredLines(snapshot taba.StatusSnapshot, width int, styled bool) []string {
	var lines []string
	for _, retired := range snapshot.Retired {
		// Names come from the filesystem or the marker; keep controls out.
		note := statusTUISafe(fmt.Sprintf("retired %s: leftovers %s", retired.Folder, strings.Join(retired.BlockingPaths, ", ")))
		if styled {
			note = statusTUIStyle(statusTUIFit(note, width), statusToneDim)
		} else {
			note = statusTUIFit(note, width)
		}
		lines = append(lines, note)
	}
	if len(lines) != 0 {
		lines = append([]string{""}, lines...)
	}
	return lines
}

func statusTUIGlyphStyle(glyph string) string {
	switch glyph {
	case "✓":
		return statusTUIStyle(glyph, statusToneSuccess)
	case "✗", "⊘":
		return statusTUIStyle(glyph, statusToneFailure)
	case "●", "↓", "⚠":
		return statusTUIStyle(glyph, statusToneWarning)
	default:
		return statusTUIStyle(glyph, statusToneDim)
	}
}

// headerLine is the primary heading; refresh hit testing excludes the optional
// version suffix so clicking release notes never toggles the log.
func (m statusTUIModel) headerLine() string {
	name := m.snapshot.Collection
	if m.procs {
		name = "processes"
	}
	if name == "" {
		name = "(all)"
	}
	if m.snapshot.Standalone && !m.procs {
		name += " · " + taba.StatusStandaloneLabel
	} else if m.snapshot.AdHoc && !m.procs && !m.all {
		name += " · " + taba.StatusAdHocLabel
	}
	age := "loading"
	if m.snapshotLoaded {
		age = "age unknown"
	}
	if !m.lastRefresh.IsZero() {
		age = fmt.Sprintf("%ds old", max(0, int(m.paintTime().Sub(m.lastRefresh).Seconds())))
	}
	if m.refreshing {
		age += " · refreshing"
	}
	return fmt.Sprintf("%s status · %s · %s", branding.Product, name, age)
}

func (m statusTUIModel) paintTime() time.Time {
	if !m.paintAt.IsZero() {
		return m.paintAt
	}
	return time.Now()
}

func statusTUIProgressLine(step string, elapsed time.Duration, width int) string {
	full := fmt.Sprintf("↻ %s · %s  (l: log)", elapsed, statusTUISafe(step))
	if runewidth.StringWidth(full) <= width {
		return full
	}
	if parts := statusTUIProgressCounter.FindStringSubmatch(step); len(parts) == 2 {
		count := strings.TrimPrefix(step, parts[1]+" ")
		return fmt.Sprintf("↻ %s · %s", count, statusTUISafe(parts[1]))
	}
	return "↻ " + statusTUISafe(step)
}

func (m statusTUIModel) contentLines() []string {
	return m.contentLayout().lines
}

func (m statusTUIModel) contentLayout() statusTUIContent {
	var rows, nextRows []statusTUIRow
	noticeStart := -1
	width := m.width
	if width <= 0 {
		width = 80
	}
	primary := m.headerLine()
	header := statusTUIStyle(primary, statusToneHeading)
	if remaining := width - ansi.StringWidth(primary); remaining > 0 {
		suffix := " · " + taba.RunningCLIVersion()
		if target := taba.StatusVersionNotesURL(taba.CLIVersion); target != "" {
			suffix = statusTUILinkTone(suffix, target, statusToneDim)
		} else {
			suffix = statusTUIStyle(suffix, statusToneDim)
		}
		header += statusTUIFitANSI(suffix, remaining)
	}
	lines := []string{header, ""}
	if m.forgeUsage.line != "" {
		tone := statusToneDim
		if m.forgeUsage.warn {
			tone = statusToneWarning
		}
		lines[1] = statusTUIStyle(statusTUIFitANSI(statusTUISafe(m.forgeUsage.line), width), tone)
	}
	if m.refreshing && m.progressStep != "" {
		elapsed := time.Since(m.startedAt).Truncate(time.Second)
		if m.startedAt.IsZero() {
			elapsed = 0
		}
		lines[1] = statusTUIStyle(statusTUIProgressLine(m.progressStep, elapsed, width), statusToneWarning)
	}
	if notices := statusVersionNoticeLines(m.snapshot, width, true); len(notices) > 0 {
		lines = append(lines, notices...)
		lines = append(lines, "")
	}
	if m.showHelp {
		keys := "n next actions   d service details   r refresh   l log   a archived PRs   v select/copy   ? help   q quit"
		if m.procs {
			keys = "r refresh   l log   v select/copy   ? help   q quit"
		}
		mode := "Recently observed view; normal refresh cadence."
		if !m.resourceObserved(time.Now()) {
			mode = "Idle or focus unknown; background cadence. r requests Refresh."
		}
		if m.watcherPending {
			mode = "Waiting for status watcher; cached actions unavailable."
		}
		help := []string{keys, mode,
			"Mouse: drag selects and copies the visible rows with the terminal or multiplexer. ↗ links open with the terminal's modifier-click. The wheel scrolls where the terminal turns it into ↑/↓; otherwise use ↑/↓, PgUp/PgDn, Home/End. --mouse captures the mouse for in-app wheel, click-release targets and runtime hover text (then use the terminal's selection modifier).",
			"v select/copy: shows the full output, including rows outside the view, on the terminal's normal screen; select, scroll and copy there, then Enter, q or v returns. Refresh continues meanwhile.",
			"PR signals, left to right: C checks · M mergeability · R reviews. ? toggles this help.",
			"C checks: ✓ passed; ✗ failed/error; ● pending/expected; · absent/unknown.",
			"M mergeability: ✓ clean/mergeable; ✗ conflict; ↓ behind base; ⊘ blocked; · absent/unknown/other.",
			"R reviews: ✓ approved; ✗ changes requested; ● waiting; ✎ commented (not approval); ∅ no reviewers; · absent/unknown.",
			"PR freshness in STATE: s:age stale, d:age deferred, u:age unavailable, r:age refreshing, never = no observation; age ? = unknown. r refresh explicitly rechecks active enlisted PR metadata; repeated keys coalesce. Details below and l log. Shared limits apply; stale/deferred facts keep their observation time. ◇ draft; ↗ opens a link. Merged PRs off their branch use · signals; retained branches keep recorded observations. See STATE for follow-up; still on a merged branch: ⚠ catch-up fully landed or no landing record, ⚠ extra follow-up work, merged? landing unknown; ⚠ before a freshness mark: still on a merged branch whose merge is not currently confirmed (details below).",
		}
		if len(m.snapshot.Runtime) > 0 {
			help = append(help, "SERVICES: one short state per service; [public] says who can reach a tunnel, not that it is healthy. d (or a click on a service with --mouse) opens service details: each problem once with what it affects, full evidence, targets, observation time, logs and the recommended step.")
		}
		for _, row := range m.snapshot.Repos {
			if row.AheadUnknown || row.BehindUnknown {
				help = append(help, "? in ↑/↓: unknown, because the comparison ref does not resolve. Set one with "+branding.Text("{{command}} repo base set <repo> <ref> --reason '…'")+".")
				break
			}
		}
		if overrides := statusTUIBaseOverrideDetails(m.snapshot); len(overrides) > 0 {
			help = append(help, statusTUIBaseMarker+" after a ↓ count: counted against a collection base override. Full values: "+branding.Text("{{command}} repo base show <repo>")+".")
			help = append(help, overrides...)
		}
		if unenlisted := statusTUIUnenlistedDetails(m.snapshot); len(unenlisted) > 0 {
			help = append(help, statusTUIUnenlistedMarker+" before a PR title: found on a checked-out branch but not enlisted in this collection. Run its command in the collection the PR belongs to.")
			help = append(help, unenlisted...)
		}
		for _, row := range m.snapshot.PRs {
			if row.Archived && !m.showArchived {
				continue
			}
			help = append(help, statusTUISafe(taba.StatusPRObservationDetail(statusTUIPresentationRow(row, time.Now()))))
			if row.OnBranch && (row.State == "MERGED" || statusTUIMergedPR(row)) {
				help = append(help, row.LandingLabel())
			}
		}
		for _, text := range help {
			lines = append(lines, strings.Split(ansi.Wrap(text, width, ""), "\n")...)
		}
		lines = append(lines, "")
	}
	if m.showLog {
		lines = append(lines, statusTUIStyle("Refresh log", statusToneHeading), "")
		for _, entry := range m.progressLog {
			lines = append(lines, strings.Split(ansi.Wrap(statusTUISafe(entry), width, ""), "\n")...)
		}
		lines = append(lines, statusStderrLogLines(m.stderr, width)...)
		return statusTUIContent{lines: lines, rows: rows, nextRows: nextRows, noticeStart: noticeStart}
	}
	if m.showDetails {
		lines = append(lines, statusTUIFit("↑/↓ choose · Enter ask agent (investigate steps only) · x allow retry · r refresh · Esc back", width))
		observed := m.runtimeObservedAt
		if observed.IsZero() {
			observed = m.snapshot.RuntimeObservedAt
		}
		base := len(lines)
		selected := min(m.selectedDetail, max(0, len(statusRuntimeProblems(m.snapshot.Runtime))-1))
		detailLines, positions, notice := statusRuntimeDetailLines(m.snapshot.Runtime, width, true, selected, observed, m.paintTime(), m.detailPending, m.detailNotice)
		var detailRows []statusTUIRow
		for _, row := range positions {
			row.start, row.end = row.start+base, row.end+base
			detailRows = append(detailRows, row)
		}
		rows = append(rows, detailRows...)
		if notice.key != "" {
			notice.start, notice.end = notice.start+base, notice.end+base
			noticeStart = notice.start
			rows = append(rows, notice)
		}
		lines = append(lines, detailLines...)
		return statusTUIContent{lines: lines, rows: rows, detailRows: detailRows, noticeStart: noticeStart}
	}
	if m.showNext {
		lines = append(lines, "↑/↓ choose · Enter run or ask agent · Space select · → alternative · s suggested · c cancel · x allow retry · Esc back")
		selected := min(m.selectedNext, max(0, len(statusNextRepos(m.snapshot))-1))
		lines = append(lines, statusTUIFit("Local steps run here · Agent steps → owning collection's idle agent pane", width))
		base := len(lines)
		nextLines, positions := statusNextRows(m.snapshot, width, true, selected, m.nextSelected)
		for _, row := range positions {
			row.start, row.end = row.start+base, row.end+base
			nextRows = append(nextRows, row)
		}
		rows = append(rows, nextRows...)
		lines = append(lines, nextLines...)
		if len(statusNextRepos(m.snapshot)) == 0 {
			lines = append(lines, "", "No next actions.")
		}
		if m.nextNotice != "" {
			lines = append(lines, "")
			noticeStart = len(lines)
			for _, paragraph := range strings.Split(m.nextNotice, "\n") {
				lines = append(lines, strings.Split(ansi.Wrap(statusTUISafe(paragraph), width, ""), "\n")...)
			}
			rows = append(rows, statusTUIRow{key: "next-notice", start: noticeStart, end: len(lines)})
		}
		return statusTUIContent{lines: lines, rows: rows, nextRows: nextRows, noticeStart: noticeStart}
	}
	if m.procs {
		lines = append(lines, strings.Split(strings.TrimSuffix(taba.StatusProcessesText(m.processes), "\n"), "\n")...)
	} else {
		base := len(lines)
		lines = append(lines, statusTUIRepoLines(m.snapshot, width, true, func(line int, row taba.StatusRepo) {
			rows = append(rows, statusTUIRow{key: statusTUIRepoKey(row), start: base + line, end: base + line + 1, repo: &row})
		})...)
		base = len(lines)
		lines = append(lines, statusTUIRuntimeLines(m.snapshot, width, true, func(line int, group statusRuntimeGroup) {
			key := "service:" + group.members[0].Collection + "\x00" + group.members[0].Group
			rows = append(rows, statusTUIRow{key: key, start: base + line, end: base + line + 1, service: &group})
		})...)
		if hint := statusRuntimeDetailsHint(m.snapshot.Runtime, width); hint != "" {
			rows = append(rows, statusTUIRow{key: "details-hint", start: len(lines), end: len(lines) + 1})
			lines = append(lines, hint)
		}
		if !m.reposOnly {
			base = len(lines)
			lines = append(lines, statusTUIPRLines(m.snapshot, width, m.showArchived, true, func(line int, row taba.StatusPRRow) {
				rows = append(rows, statusTUIRow{key: "pr:" + row.Repo + "#" + row.Number, start: base + line, end: base + line + 1, pr: &row})
			})...)
		}
		lines = append(lines, statusTUIRetiredLines(m.snapshot, width, true)...)
		lines = append(lines, statusUnreadableLines(m.snapshot, width)...)
		if repos := statusNextRepos(m.snapshot); len(repos) > 0 {
			var hints []string
			for _, r := range repos {
				name := r.Dir
				if m.snapshot.ShowCollectionColumn {
					name = r.Collection + "/" + name
				}
				hints = append(hints, statusTUISafe(name+": "+statusNextLabel(r.Next)))
			}
			lines = append(lines, "", statusTUIFit("[n] Next · "+strings.Join(hints, " · "), width))
		}
		if m.snapshot.StaleCount > 0 {
			lines = append(lines, "", fmt.Sprintf("%d worktree(s) behind the development tip", m.snapshot.StaleCount))
		}
	}
	if !m.procs {
		lines = append(lines, statusRetirementLines(m.snapshot, width)...)
		lines = append(lines, statusSyncNotes(m.snapshot, width)...)
	}
	if m.errorText != "" {
		lines = append(lines, "")
		for _, line := range strings.Split(ansi.Wrap("warning: "+statusTUISafe(m.errorText), width, ""), "\n") {
			lines = append(lines, statusTUIStyle(line, statusToneWarning))
		}
	}
	if m.stderr.total > 0 {
		lines = append(lines, "", statusTUIStyle(statusTUIFit(fmt.Sprintf("stderr: %d line(s) kept out of this view · l log", m.stderr.total), width), statusToneDim))
	}
	return statusTUIContent{lines: lines, rows: rows, nextRows: nextRows, noticeStart: noticeStart}
}

func (m statusTUIModel) View() tea.View {
	width := m.width
	if width <= 0 {
		width = 80
	}
	height := m.height
	if height <= 0 {
		height = 24
	}
	content := m.contentLayout()
	v := m.viewport(content)
	footer := "n next actions · r refresh · l log · a archived · ↗ link · v select · ? help · q quit"
	if len(m.snapshot.Runtime) > 0 {
		footer = "n next · d details · r refresh · l log · a archived · ↗ link · v select · ? help · q quit"
	}
	if m.procs {
		footer = "r refresh · l log · v select · ? help · q quit"
	}
	if m.showNext && !m.showLog {
		footer = "↑/↓ choose · PgUp/PgDn scroll · Home/End · Enter run · v select · Esc back"
	} else if m.showDetails && !m.showLog {
		footer = "↑/↓ choose · PgUp/PgDn scroll · Enter ask agent · r refresh · v select · Esc back"
	} else if v.limit > 0 {
		footer = "↑/↓ wheel · PgUp/PgDn · Home/End · n next · r refresh · v select · ? help · q quit"
		if m.procs || m.showLog {
			footer = "↑/↓ wheel · PgUp/PgDn · Home/End · l log · r refresh · v select · ? help · q quit"
		}
	}
	if !m.nextRefresh.IsZero() && !m.refreshing {
		footer += fmt.Sprintf(" · next %ds", max(0, int(m.nextRefresh.Sub(m.paintTime()).Seconds())))
	}
	if m.hover != "" {
		footer = m.hover
	}
	if m.devMessage != "" {
		footer = m.devMessage + " · q quit"
	}
	visible := append([]string(nil), content.lines[:v.header]...)
	start := v.header + v.scroll
	for i := 0; i < v.body; i++ {
		line := ""
		if start+i < len(content.lines) {
			line = content.lines[start+i]
		}
		visible = append(visible, line)
	}
	if height > 1 {
		tone := statusToneDim
		if m.devError {
			tone = statusToneWarning
		}
		visible = append(visible, statusTUIStyle(footer, tone))
	}
	visibleLink := false
	for i, line := range visible {
		fitted := statusTUIFitANSI(line, width)
		// The renderer clears its frame before drawing. Keep row positions
		// and ANSI closures; trim padding to avoid writing unused right-edge cells.
		visible[i] = strings.TrimRight(fitted, " ")
		if statusTUIHasVisibleLink(fitted) {
			visibleLink = true
		}
	}
	view := tea.NewView(strings.Join(visible, "\n"))
	view.AltScreen = true
	view.ReportFocus = os.Getenv("TERM") != "dumb"
	// Without --mouse the view requests no mouse reporting: drag selection
	// stays with the terminal or multiplexer, and links stay OSC 8 hyperlinks.
	if m.mouseCapture && os.Getenv("TERM") != "dumb" && (m.refreshing || v.limit > 0 || visibleLink && !m.noClick) {
		view.MouseMode = tea.MouseModeCellMotion
	}
	// Hover text for the LOCAL marks needs motion without a pressed button.
	if m.mouseCapture && os.Getenv("TERM") != "dumb" && !m.procs && !m.showLog && !m.showNext && statusTUIRepoLayout(m.snapshot, width).showRuntime {
		view.MouseMode = tea.MouseModeAllMotion
	}
	return view
}

type statusWatcherReadyMsg struct {
	cleanup func()
	err     error
}

func statusRegisterWatcher(c *taba.Context, ctx context.Context, cancel context.CancelFunc) tea.Cmd {
	return func() tea.Msg {
		registration, stopWaiting := context.WithTimeout(ctx, 5*time.Second)
		defer stopWaiting()
		cleanup, err := c.RegisterStatusWatcherContext(registration, cancel)
		if err == nil && ctx.Err() != nil {
			cleanup()
			return statusWatcherReadyMsg{err: ctx.Err()}
		}
		return statusWatcherReadyMsg{cleanup: cleanup, err: err}
	}
}

func newStatusTUIModel(c *taba.Context, all, procs, reposOnly, noFetch, noClick, mouse bool, interval, background, fetchAge time.Duration, ctx context.Context, cancel context.CancelFunc) statusTUIModel {
	c = c.WithStatusContext(ctx)
	model := statusTUIModel{context: c, uiContext: ctx, uiCancel: cancel, watcherPending: true, all: all, procs: procs, reposOnly: reposOnly, noFetch: noFetch, noClick: noClick, mouseCapture: mouse, fetchAge: fetchAge, interval: interval, background: background, refreshing: true}
	model.startedAt = time.Now()
	model.progressStep = "Registering status watcher"
	if !all && !procs {
		model.snapshot.Collection = filepath.Base(c.Collection)
		model.snapshot.Standalone = c.Standalone
		model.snapshot.AdHoc = c.AdHoc && !c.Standalone && !all
		if cached, err := c.ReadScopedStatusSnapshot(); err == nil {
			// Saved runtime may come from another process for this collection.
			// Display its original snapshot age until a newer observation replaces it.
			model.snapshot = cached
			model.snapshot.AdHoc = c.AdHoc && !c.Standalone && !all
			model.snapshot.Version = nil
			model.snapshotLoaded = true
			model.lastRefresh = statusSnapshotTime(cached)
			model.runtimeObservedAt = model.lastRefresh
		}
	}
	model.devAllowed = !taba.DevBuildDisabled() && version != "dev"
	model.devCheckAt = time.Now()
	cwd, _ := os.Getwd()
	model.devCollection = taba.FindCollectionRoot(cwd)
	model.devResume = takeStatusDevPresentation()
	model.restoreDevPresentation()
	return model
}

func runStatusTUI(c *taba.Context, all, procs, reposOnly, noFetch, noClick, mouse bool, interval, background, fetchAge time.Duration) error {
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		return fmt.Errorf("status TUI requires a terminal")
	}
	ctx, cancel := context.WithCancel(context.Background())
	_, err := runStatusProgram(newStatusTUIModel(c, all, procs, reposOnly, noFetch, noClick, mouse, interval, background, fetchAge, ctx, cancel), ctx, cancel)
	return err
}

// statusFrameRate is the status renderer's paint cadence (frames per second).
const statusFrameRate = 30

func runStatusProgram(model tea.Model, ctx context.Context, cancel context.CancelFunc) (final tea.Model, err error) {
	defer cancel()
	// Each interactive CLI has its own scheduler. One CPU execution slot
	// avoids waking spare workers for an otherwise idle view; concurrent
	// collector I/O still uses its existing goroutines and admission limits.
	// Restore the caller's setting on every return.
	previous := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(previous)
	// Every paint, including scroll and key feedback, waits for the next
	// renderer frame, so the frame rate bounds input-to-screen latency. View
	// runs per message rather than per frame, and a frame with an unchanged
	// view writes nothing. An idle frame still wakes the renderer, which
	// re-measures the cached view before skipping the write, so this stays
	// below the renderer's default sixty.
	// Input and collector work run independently of this cadence.
	// Alternate scroll is set only after the terminal reported it reset; this
	// returns it to that state on every return, including Bubble Tea's
	// recovered panics, SIGINT/SIGTERM and cancellation.
	defer statusAltScrollRestore()
	// Raw writes to descriptor 2 are kept while the program runs: the live
	// view shows them in its refresh log, and lines it did not show are
	// printed when the program ends (all of them after the loading frame
	// alone). Descriptor 2 is restored as soon as Run returns, so everything
	// after it, including a dev handover's exec and the returned error, has
	// the original stderr. See status_stderr.go.
	capture := startStatusStderr()
	defer func() { capture.report(final, err != nil, os.Stderr) }()
	// Replies to terminal queries are read before a tea.Quit; exits through
	// ctx skip that. See status_replies.go.
	program := newStatusProgram(model, append([]tea.ProgramOption{tea.WithContext(ctx), tea.WithFPS(statusFrameRate)}, statusProgramOptions...)...)
	stopDelivery := capture.deliver(program)
	final, err = program.Run()
	stopDelivery()
	capture.stop()
	interrupted := ctx.Err() != nil
	if start, ok := final.(statusStartupModel); ok && start.err != nil {
		return final, start.err
	}
	if updated, ok := final.(statusTUIModel); ok {
		cancel()
		if updated.watcherCleanup != nil {
			updated.watcherCleanup()
		}
		if updated.lifecycleErr != nil && !interrupted {
			return final, updated.lifecycleErr
		}
		if err == nil && updated.devAutoExit && updated.devRestart != nil && updated.devIdle() {
			return final, statusStderrHandover(capture, updated)
		}
	}
	if interrupted {
		return final, nil
	}
	return final, err
}

// statusDevHandover replaces this process with the rebuilt CLI. The exec
// skips deferred calls, so an owned alternate-scroll mode is reset first; the
// new process queries the terminal again.
func statusDevHandover(m statusTUIModel) error {
	statusAltScrollRestore()
	return statusRestartDev(m.devRestart.collection, m.devRestart.binary, m.devRestart.generation, m.devPresentation())
}

var statusRestartDev = restartStatusDev

// statusStderrHandover reports kept stderr before a dev handover: the exec
// skips deferred calls.
func statusStderrHandover(capture *statusStderrCapture, m statusTUIModel) error {
	capture.report(m, false, os.Stderr)
	return statusDevHandover(m)
}

// Focus reporting is a bounded positive hint, not an attached-client contract.
// Unknown/no-event views keep a safety refresh; focus hints do not gate explicit Refresh.
func (m statusTUIModel) resourceObserved(now time.Time) bool {
	if !m.focused {
		return false
	}
	return m.observedUntil.IsZero() || now.Before(m.observedUntil)
}
func (m statusTUIModel) resourceTick() tea.Cmd {
	every := 5 * time.Second
	if m.resourceObserved(time.Now()) {
		every = time.Second
	}
	return tea.Tick(every, func(at time.Time) tea.Msg { return statusTickMsg(at) })
}

func (m statusTUIModel) runtimeTick() tea.Cmd {
	every := 5 * time.Second
	if m.resourceObserved(time.Now()) {
		every = time.Second
	}
	return tea.Tick(every, func(time.Time) tea.Msg { return statusRuntimeTickMsg{} })
}

func statusTUIWaitInContext(ctx context.Context, events <-chan tea.Msg) tea.Cmd {
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		select {
		case message := <-events:
			return message
		case <-ctx.Done():
			return nil
		}
	}
}
