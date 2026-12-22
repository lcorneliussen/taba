package main

import (
	"net/url"
	"strings"
	"unicode"

	"taba.sh/taba/internal/taba"
)

// statusRuntimeGroup is one line of the detail table: a service with its
// tunnels, or a repository's resource hooks. The line carries short states
// only; reasons, errors and recommendations are in the details view.
type statusRuntimeGroup struct {
	repo, name string
	members    []taba.RuntimeItem
	local      string
	localLive  bool               // the service with the local URL is running
	localTone  string             // its state colour
	tunnels    []taba.RuntimeItem // shown endpoints, in task order
}

func statusRuntimeGroups(snapshot taba.StatusSnapshot) []statusRuntimeGroup {
	var groups []statusRuntimeGroup
	index := map[string]int{}
	for _, item := range snapshot.Runtime {
		key := item.Collection + "\x00" + item.Group
		at, ok := index[key]
		if !ok {
			at, index[key] = len(groups), len(groups)
			groups = append(groups, statusRuntimeGroup{repo: item.Dir, name: strings.TrimPrefix(item.Group, item.Dir+"/")})
		}
		g := &groups[at]
		g.members = append(g.members, item)
		if item.Kind == "endpoint" {
			if statusRuntimeTunnelShown(item) {
				g.tunnels = append(g.tunnels, item)
			}
		} else if item.URL != "" && g.local == "" {
			g.local, g.localLive = item.URL, statusRuntimeLive(item)
			_, g.localTone = statusRuntimeMark(item)
		}
	}
	return groups
}

// statusRuntimeURLLabel is the short clickable name of a URL: the port for a
// loopback address, the provider for a known tunnel domain, else the host.
func statusRuntimeURLLabel(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return raw
	}
	host := u.Hostname()
	if host == "localhost" || strings.HasPrefix(host, "127.") || host == "::1" {
		if u.Port() != "" {
			return ":" + u.Port()
		}
		return host
	}
	if provider := taba.RuntimeTunnelProvider(raw); provider != "" {
		return provider
	}
	return host
}

// state is the member state that most needs attention, with its tone.
func (g statusRuntimeGroup) state() (string, string) {
	_, state, tone := g.attention()
	return state, tone
}

// attention is the first member whose state most needs attention, or -1,
// with that state and its tone.
func (g statusRuntimeGroup) attention() (int, string, string) {
	rank := map[string]int{statusToneDim: 1, statusToneLabel: 2, statusToneSuccess: 2, statusToneWarning: 3, statusToneFailure: 4}
	at, state, tone := -1, "", ""
	for i, item := range g.members {
		if _, t := statusRuntimeMark(item); rank[t] > rank[tone] {
			at, state, tone = i, statusRuntimeState(item), t
		}
	}
	return at, state, tone
}

// statusRuntimeLayout sizes the SERVICES table. Text columns take the width
// of their content up to a cap; all tunnels of a service share one TUNNELS
// column, as wide as the longest service's tunnel list.
type statusRuntimeLayout struct {
	marks, repo, name, state, local, tunnels int
}

// statusRuntimeTunnelShown includes tunnels in use, declaration defaults,
// explicit on choices and lifecycle problems.
func statusRuntimeTunnelShown(item taba.RuntimeItem) bool {
	switch item.State {
	case "starting", "running", "ready", "failed", "exited", "waiting", "blocked":
		return true
	}
	return item.URL != "" || item.Autostart || item.TunnelIntent == "on" || item.Lifecycle != ""
}

const statusRuntimeTunnelsHeader = "TUNNELS"

func statusTUIRuntimeLayout(snapshot taba.StatusSnapshot, width int) statusRuntimeLayout {
	l := statusRuntimeLayout{marks: len("KEY"), repo: len("REPO"), name: len("NAME"), state: len("STATE"), local: 5}
	for _, g := range statusRuntimeGroups(snapshot) {
		state, _ := g.state()
		l.marks = max(l.marks, len(statusRuntimeSlots(g.members)))
		l.repo = max(l.repo, len([]rune(g.repo)))
		l.name = max(l.name, len([]rune(g.name)))
		l.state = max(l.state, len([]rune(state)))
		l.local = max(l.local, len([]rune(statusRuntimeURLLabel(g.local))), len([]rune(g.resourceType())))
		if len(g.tunnels) > 0 {
			l.tunnels = max(l.tunnels, len(statusRuntimeTunnelsHeader), g.tunnelsWidth())
		}
	}
	// Repositories stay within the PR table's column; the rest is capped so
	// one long name cannot push the tunnels off the line.
	l.repo = min(l.repo, statusTUIPRLayout(width).repo)
	l.name, l.state, l.local = min(l.name, max(7, width/6)), min(l.state, 14), min(l.local, max(5, width/3))
	if l.tunnels > 0 {
		// The column ends at the line's edge, cutting its header if need be.
		l.tunnels = max(1, min(l.tunnels, width-l.tunnelsStart()))
	}
	return l
}

func (l statusRuntimeLayout) localStart() int {
	return l.marks + 1 + l.repo + 1 + l.name + 1 + l.state + 1
}

// tunnelsStart is where the TUNNELS column begins.
func (l statusRuntimeLayout) tunnelsStart() int {
	return l.localStart() + l.local + 1
}

// statusRuntimeTunnelsSeparator joins the tunnels of one service.
const statusRuntimeTunnelsSeparator = ", "

// tunnelLabel names a tunnel by its provider, such as devtunnel or tailscale,
// else by its URL label, else as tunnel:
// its address is in hover and click, and the local port in URL. Tunnels of one
// service through the same provider add their task names, as in
// cloudflare/preview. A tunnel that is not serving, or is in trouble, adds
// its state, unless it is the service's only tunnel and the member STATE
// shows. Public exposure is labeled [public]; unknown exposure, which is
// treated as public, [public?].
func (g statusRuntimeGroup) tunnelLabel(item taba.RuntimeItem) string {
	name := func(item taba.RuntimeItem) string {
		if item.Provider != "" {
			return item.Provider
		}
		if label := statusRuntimeURLLabel(item.URL); label != "" {
			return label
		}
		return "tunnel"
	}
	label, same := name(item), 0
	for _, other := range g.tunnels {
		if name(other) == label {
			same++
		}
	}
	if same > 1 {
		label += "/" + item.Path[strings.LastIndex(item.Path, "/")+1:]
	}
	if state := strings.TrimPrefix(statusRuntimeState(item), "tunnel "); state != "" && (!statusRuntimeLive(item) || statusRuntimeTrouble(item)) {
		if at, _, _ := g.attention(); len(g.tunnels) != 1 || at < 0 || g.members[at].Path != item.Path {
			label += " " + state
		}
	}
	if item.Exposure == taba.ExposurePublic {
		return label + " [public]"
	}
	if statusRuntimeExposed(item) {
		return label + " [public?]"
	}
	return label
}

func (g statusRuntimeGroup) tunnelsWidth() int {
	width := 0
	for i, item := range g.tunnels {
		if i > 0 {
			width += len(statusRuntimeTunnelsSeparator)
		}
		width += len([]rune(statusTUISafe(g.tunnelLabel(item))))
	}
	return width
}

// statusRuntimeTunnelSpan is where one tunnel label is drawn on its line.
type statusRuntimeTunnelSpan struct {
	item         taba.RuntimeItem
	label, text  string // text is what is drawn: the label, or its start and …
	start, width int
}

// tunnelSpans lays out a service's tunnel labels in task order within the
// TUNNELS column. When the rest does not fit, the last label drawn ends in …,
// so a tunnel is never left off without a sign.
func (l statusRuntimeLayout) tunnelSpans(g statusRuntimeGroup) []statusRuntimeTunnelSpan {
	var spans []statusRuntimeTunnelSpan
	at, end := l.tunnelsStart(), l.tunnelsStart()+l.tunnels
	cut := func() {
		last := &spans[len(spans)-1]
		runes := []rune(last.label)
		last.text = string(runes[:min(len(runes), last.width)-1]) + "…"
	}
	for i, item := range g.tunnels {
		if i > 0 {
			at += len(statusRuntimeTunnelsSeparator)
		}
		if at >= end {
			if len(spans) > 0 {
				cut()
			}
			break
		}
		label := statusTUISafe(g.tunnelLabel(item))
		width := min(len([]rune(label)), end-at)
		spans = append(spans, statusRuntimeTunnelSpan{item: item, label: label, text: label, start: at, width: width})
		at += width
		if width < len([]rune(label)) {
			cut()
			break
		}
	}
	return spans
}

// urlAt is the URL drawn at a column of a group's line.
func (l statusRuntimeLayout) urlAt(g statusRuntimeGroup, x int) string {
	if x >= l.localStart() && x < l.localStart()+min(l.local, len([]rune(statusRuntimeURLLabel(g.local)))) {
		if !g.localLive {
			return ""
		}
		return g.local
	}
	for _, span := range l.tunnelSpans(g) {
		if x >= span.start && x < span.start+span.width {
			if !statusRuntimeLive(span.item) {
				return ""
			}
			return span.item.URL
		}
	}
	return ""
}

// statusRuntimeState shortens the hook fact the way the repo summary does.
func statusRuntimeState(item taba.RuntimeItem) string {
	switch {
	case item.Kind == "configuration" && item.Error != "":
		// A refused declaration, not an unobserved task.
		return "config error"
	case item.State == "unknown":
		return "unknown"
	case item.TunnelIntent == "stale":
		return "choice stale"
	case item.State == "blocked":
		// Before lifecycle: an intended tunnel that is blocked is held by a
		// dependency its reason names, not missing.
		return "blocked"
	case item.Lifecycle != "":
		return "tunnel missing"
	case item.Kind == "resources" && item.State == "provision-hook-completed":
		return "provisioned"
	case item.State == "absent" || item.State == "idle":
		// No runner, or a task it is not running: stopped, in plain words.
		return "stopped"
	case statusRuntimeTrouble(item) && item.Answering == "no":
		return "no answer"
	case statusRuntimeTrouble(item):
		return "login"
	}
	return item.State
}

// statusRuntimeTrouble includes tunnel lifecycle problems and live tasks that
// cannot answer or whose provider cannot serve: ready is only a startup probe.
func statusRuntimeTrouble(item taba.RuntimeItem) bool {
	running := item.State == "ready" || item.State == "running"
	return item.Lifecycle != "" || running && (item.Answering == "no" || item.Login != "")
}

// statusTUIRuntimeLines draws one line per service in the style of the PR
// list: the LOCAL marks of the service and its tunnels, repo, name, the state
// that most needs attention, the local URL, then its tunnels in one TUNNELS
// column, each named by its provider; hover and click give the full address.
func statusTUIRuntimeLines(snapshot taba.StatusSnapshot, width int, styled bool, position ...func(int, statusRuntimeGroup)) []string {
	if len(snapshot.Runtime) == 0 {
		return nil
	}
	l := statusTUIRuntimeLayout(snapshot, width)
	heading := "SERVICES"
	header := statusTUIFit("KEY", l.marks) + " " + statusTUIFit("REPO", l.repo) + " " + statusTUIFit("NAME", l.name) + " " +
		statusTUIFit("STATE", l.state) + " " + statusTUIFit("URL", l.local)
	if l.tunnels > 0 {
		header += " " + statusTUIFit(statusRuntimeTunnelsHeader, l.tunnels)
	}
	header = statusTUIFit(header, width)
	if styled {
		heading, header = statusTUIStyle(heading, statusToneHeading), statusTUIStyle(header, statusToneDim)
	}
	lines := []string{"", heading, header}
	for _, g := range statusRuntimeGroups(snapshot) {
		marks := statusRuntimeCell(g.members, l.marks, styled)
		state, tone := g.state()
		repo, name := statusTUIFit(statusTUISafe(g.repo), l.repo), statusTUIFit(statusTUISafe(g.name), l.name)
		stateCell := statusTUIFit(statusTUISafe(state), l.state)
		local := statusTUIFit(statusTUISafe(statusRuntimeURLLabel(g.local)), l.local)
		kind := g.resourceType()
		if styled {
			repo, name, stateCell = statusTUIStyle(repo, statusToneLabel), statusTUIStyle(name, statusToneLabel), statusTUIStyle(stateCell, tone)
			// The port takes its service's state colour: grey before it starts,
			// green while it runs and answers, red when it failed or doesn't
			// answer now; a link only while it runs.
			if statusTUIURL(g.local) != "" && g.localLive {
				local = statusTUIFitANSI(statusTUILinkTone(strings.TrimRight(local, " "), g.local, g.localTone), l.local)
			} else if g.local != "" {
				local = statusTUIStyle(local, g.localTone)
			}
		}
		if kind != "" && g.local == "" {
			// A resource has no address; say what it is instead.
			local = statusTUIFit(statusTUISafe(kind), l.local)
			if styled {
				local = statusTUIStyle(local, statusToneDim)
			}
		}
		var tail string
		if l.tunnels > 0 {
			used := 0
			for i, span := range l.tunnelSpans(g) {
				if i > 0 {
					tail += statusRuntimeTunnelsSeparator
				}
				text := span.text
				// Unknown exposure needs attention; public exposure is labeled.
				// Known exposure follows the task's health color.
				item := span.item
				_, tone := statusRuntimeMark(item)
				if item.Exposure != taba.ExposurePublic && statusRuntimeExposed(item) && statusRuntimeLive(item) && !statusRuntimeTrouble(item) {
					tone = statusToneWarning
				}
				if styled && statusTUIURL(item.URL) != "" && statusRuntimeLive(item) {
					text = statusTUILinkTone(text, item.URL, tone)
				} else if styled {
					text = statusTUIStyle(text, tone)
				}
				tail += text
				used = span.start + span.width - l.tunnelsStart()
			}
			tail += strings.Repeat(" ", max(0, l.tunnels-used))
		}
		line := marks + " " + repo + " " + name + " " + stateCell + " " + local
		if tail != "" {
			line += " " + tail
		}
		if styled {
			line = statusTUIFitANSI(line, width)
		} else {
			line = statusTUIFit(line, width)
		}
		if len(position) > 0 {
			position[0](len(lines), g)
		}
		lines = append(lines, line)
	}
	return lines
}

// statusRuntimeItems lists the services, tunnels and resource hooks a repo row owns.
func statusRuntimeItems(snapshot taba.StatusSnapshot, row taba.StatusRepo) []taba.RuntimeItem {
	var items []taba.RuntimeItem
	for _, item := range snapshot.Runtime {
		if item.Repo == row.Repo && item.Collection == row.Collection {
			items = append(items, item)
		}
	}
	return items
}

// statusRuntimeMark is one letter for a task, toned by its state, and red
// for a live task that doesn't answer now or needs a provider login. A configured
// mark wins. Otherwise a service takes the first letter of its service name
// (w for web), a tunnel the first letter of its own name (t for tunnel), in
// upper case when it is public, and resource hooks are r.
func statusRuntimeMark(item taba.RuntimeItem) (string, string) {
	first := func(name string) rune {
		for _, r := range strings.TrimPrefix(name[strings.LastIndex(name, "/")+1:], "@") {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return unicode.ToLower(r)
			}
		}
		return '?'
	}
	letter := first(item.Group)
	if item.Kind == "endpoint" {
		letter = first(item.Path)
		if statusRuntimeExposed(item) {
			letter = unicode.ToUpper(letter)
		}
	}
	if item.Mark != "" {
		letter = []rune(item.Mark)[0]
	}
	tone := statusToneFailure
	if item.Kind == "resources" {
		// A resource exists or not; it does not run, so it is never green.
		switch item.State {
		case "provision-hook-completed":
			return string(letter), statusToneLabel
		case "provision-attempted":
			return string(letter), statusToneWarning
		case "checking", "unprovisioned":
			return string(letter), statusToneDim
		}
		return string(letter), statusToneFailure
	}
	if statusRuntimeTrouble(item) {
		return string(letter), statusToneFailure
	}
	switch item.State {
	case "ready", "provision-hook-completed", "done":
		tone = statusToneSuccess
	case "starting", "running", "waiting", "provision-attempted":
		tone = statusToneWarning
	case "absent", "unconfigured", "stopped", "idle", "checking", "unprovisioned":
		tone = statusToneDim
	}
	return string(letter), tone
}

// statusRuntimeSlot is one column of a LOCAL cell: the mark of items[item],
// or a separator when item is -1.
type statusRuntimeSlot struct {
	sep  string
	item int
}

// statusRuntimeSlots lays out marks per service: a service and its tunnels
// joined by "/", services apart by a space, so "w/t r" reads as web with its
// tunnel, then resources.
func statusRuntimeSlots(items []taba.RuntimeItem) []statusRuntimeSlot {
	var keys []string
	members := map[string][]int{}
	for i, item := range items {
		key := item.Collection + "\x00" + item.Group
		if _, ok := members[key]; !ok {
			keys = append(keys, key)
		}
		members[key] = append(members[key], i)
	}
	var slots []statusRuntimeSlot
	for g, key := range keys {
		if g > 0 {
			slots = append(slots, statusRuntimeSlot{sep: " ", item: -1})
		}
		for m, i := range members[key] {
			if m > 0 {
				slots = append(slots, statusRuntimeSlot{sep: "/", item: -1})
			}
			slots = append(slots, statusRuntimeSlot{item: i})
		}
	}
	return slots
}

func statusRuntimeCell(items []taba.RuntimeItem, width int, styled bool) string {
	var b strings.Builder
	slots := statusRuntimeSlots(items)
	for i, slot := range slots {
		if i >= width {
			break
		}
		if slot.item < 0 {
			text := slot.sep
			if styled && text != " " {
				text = statusTUIStyle(text, statusToneDim)
			}
			b.WriteString(text)
			continue
		}
		letter, tone := statusRuntimeMark(items[slot.item])
		if styled {
			// A letter with an address is a terminal link to it, like a PR number.
			if raw := statusTUIURL(items[slot.item].URL); raw != "" && statusRuntimeLive(items[slot.item]) {
				letter = statusTUILinkTone(letter, raw, tone)
			} else {
				letter = statusTUIStyle(letter, tone)
			}
		}
		b.WriteString(letter)
	}
	return b.String() + strings.Repeat(" ", max(0, width-min(len(slots), width)))
}

// statusRuntimeHover is the footer text for the mark under the pointer.
func statusRuntimeHover(item taba.RuntimeItem) string {
	parts := []string{item.Path, item.Kind, item.State}
	if item.Kind == "endpoint" {
		parts[1] = statusRuntimeExposure(item)
	} else if item.Kind == "resources" {
		parts[1] = strings.TrimSpace(item.Type + " resource")
		if item.State == "provision-hook-completed" {
			parts[2] = "provisioned: created by the repo's provision hook, kept by down, removed by teardown or retire"
		}
	}
	answer := ""
	if item.Answering == "no" {
		answer = "not answering now: " + item.AnswerDetail
	}
	for _, extra := range []string{item.Label, item.URL, item.Reason, item.Error, answer, item.Login, item.Lifecycle} {
		if extra != "" {
			parts = append(parts, extra)
		}
	}
	return statusTUISafe(strings.Join(parts, " · "))
}

// statusRuntimeExposed is true for an endpoint that may be reachable from the
// internet: public, or not known to be protected.
func statusRuntimeExposed(item taba.RuntimeItem) bool {
	if item.Kind != "endpoint" {
		return false
	}
	switch item.Exposure {
	case taba.ExposureTailnet, taba.ExposureAccount, taba.ExposureProtected:
		return false
	}
	return true
}

// statusRuntimeExposure says who can reach an endpoint and how wtc knows.
func statusRuntimeExposure(item taba.RuntimeItem) string {
	what := "tunnel"
	if item.Provider != "" {
		what = item.Provider + " tunnel"
	}
	reach := map[string]string{
		taba.ExposureTailnet:   "tailnet only",
		taba.ExposureAccount:   "allowed accounts only",
		taba.ExposureProtected: "protected",
		taba.ExposurePublic:    "public, reachable from the internet",
	}[item.Exposure]
	if reach == "" {
		if item.ManagedTunnel {
			return what + ", exposure unknown (treated as public; declare its access in the tunnel policy)"
		}
		return what + ", exposure unknown (treated as public; set x-taba public: false if it is protected)"
	}
	how := map[string]string{
		taba.ExposureVerified: "checked with the provider",
		taba.ExposureDeclared: "declared",
		taba.ExposureRecorded: "as the running session was started; the policy now declares less",
		taba.ExposureCommand:  "from its command",
		taba.ExposureDefault:  "provider default",
	}[item.ExposureBasis]
	if how != "" {
		reach += " (" + how + ")"
	}
	return what + ", " + reach
}

// resourceType is the declared type of a resource line, such as postgres.
func (g statusRuntimeGroup) resourceType() string {
	for _, item := range g.members {
		if item.Kind == "resources" {
			return item.Type
		}
	}
	return ""
}

// statusRuntimeLive is true while a task runs, so its address can answer.
func statusRuntimeLive(item taba.RuntimeItem) bool {
	switch item.State {
	case "ready", "running", "starting":
		return true
	}
	return false
}
