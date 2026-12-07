package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"taba.sh/taba/internal/taba"
)

// statusMixedTunnelSnapshot has three services behind devtunnel and
// tailscale tunnels: a public one, a tailnet one beside one of unknown
// exposure, and one whose intended tunnel is missing.
func statusMixedTunnelSnapshot() taba.StatusSnapshot {
	item := func(group, name, kind string) taba.RuntimeItem {
		return taba.RuntimeItem{Collection: "fixture", Repo: "widget", Dir: "widget", Group: "widget/" + group, Path: "widget/" + group + "/" + name, Kind: kind, State: "ready"}
	}
	service := func(group, port string) taba.RuntimeItem {
		s := item(group, "server", "service")
		s.URL = "http://127.0.0.1:" + port
		return s
	}
	tunnel := func(group, name, provider, url, exposure string) taba.RuntimeItem {
		t := item(group, name, "endpoint")
		t.Provider, t.URL, t.Exposure = provider, url, exposure
		return t
	}
	missing := tunnel("docs", "tunnel", "devtunnel", "", "")
	missing.State, missing.TunnelIntent, missing.Lifecycle = "idle", "on", "tunnel intended on but not running"
	return taba.StatusSnapshot{Collection: "fixture",
		Repos: []taba.StatusRepo{{Collection: "fixture", Repo: "widget", Dir: "widget", BranchDisplay: "feature", Tree: "clean"}},
		Runtime: []taba.RuntimeItem{
			service("api", "42001"), tunnel("api", "tunnel", "devtunnel", "https://synth0a1b-42001.euw.devtunnels.ms", taba.ExposurePublic),
			service("web", "42002"), tunnel("web", "tailnet", "tailscale", "https://workstation.example.ts.net:42002", taba.ExposureTailnet),
			tunnel("web", "tunnel", "devtunnel", "https://synth0a1b-42002.euw.devtunnels.ms", ""),
			service("docs", "42003"), missing,
		}}
}

// #585: services with tunnels of several providers stay on one unclipped
// line at ordinary widths, plain and styled, and every tunnel opens its own
// address where it is drawn.
func TestStatusRuntimeMixedProviderTunnelsFitOneLine(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	snapshot := statusMixedTunnelSnapshot()
	rows := map[string]struct{ key, tunnels string }{
		"api":  {"a/T", "devtunnel [public]"},
		"web":  {"w/t/T", "tailscale, devtunnel [public?]"},
		"docs": {"d/T", "devtunnel [public?]"},
	}
	for _, width := range []int{72, 100, 160} {
		for _, mode := range []struct {
			name, noColor string
			styled        bool
		}{{"plain", "", false}, {"styled", "", true}, {"no-color", "1", true}} {
			t.Setenv("NO_COLOR", mode.noColor)
			lines := statusTUIRuntimeLines(snapshot, width, mode.styled)
			header := ansi.Strip(lines[2])
			if !strings.Contains(header, " TUNNELS") || strings.Contains(header, "DEVTUNNEL") || strings.Contains(header, "TAILSCALE") {
				t.Fatalf("%d %s: want one TUNNELS column: %q", width, mode.name, header)
			}
			start := strings.Index(header, "TUNNELS")
			for _, line := range lines[3:] {
				plain := ansi.Strip(line)
				if ansi.StringWidth(line) > width || strings.Contains(plain, "…") {
					t.Fatalf("%d %s: line clipped or too wide: %q", width, mode.name, plain)
				}
				name := strings.Fields(plain)[2]
				want, ok := rows[name]
				if !ok || !strings.HasPrefix(plain, want.key+" ") {
					t.Fatalf("%d %s: unexpected row %q", width, mode.name, plain)
				}
				if got := strings.TrimRight(plain[start:], " "); got != want.tunnels {
					t.Fatalf("%d %s: %s tunnels %q, want %q", width, mode.name, name, got, want.tunnels)
				}
				// A failure is named once: STATE says the tunnel is missing.
				if name == "docs" && (strings.Count(plain, "missing") != 1 || !strings.Contains(plain, " tunnel missing ")) {
					t.Fatalf("%d %s: missing tunnel unclear or repeated: %q", width, mode.name, plain)
				}
			}
			text := strings.Join(lines, "\n")
			if mode.name != "styled" {
				// Plain output and NO_COLOR draw no colors.
				if strings.Contains(text, "\x1b[") {
					t.Fatalf("%d %s: colored: %q", width, mode.name, text)
				}
				continue
			}
			for _, want := range []string{
				"\x1b]8;;https://synth0a1b-42001.euw.devtunnels.ms\a\x1b[" + statusToneSuccess + "mdevtunnel [public]",
				"\x1b]8;;https://workstation.example.ts.net:42002\a\x1b[" + statusToneSuccess + "mtailscale",
				"\x1b]8;;https://synth0a1b-42002.euw.devtunnels.ms\a\x1b[" + statusToneWarning + "mdevtunnel [public?]",
				"\x1b[" + statusToneFailure + "mdevtunnel [public?]",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("%d styled: missing %q in %q", width, want, text)
				}
			}
		}
	}

	t.Setenv("NO_COLOR", "")
	for _, width := range []int{56, 72, 100, 160} {
		model := statusTUIModel{width: width, height: 80, snapshot: snapshot}
		layout := statusTUIRuntimeLayout(snapshot, width)
		clicks := 0
		for y, line := range model.contentLines() {
			row, ok := model.visibleRow(1, y)
			if !ok || row.service == nil {
				continue
			}
			plain := []rune(ansi.Strip(line))
			if ansi.StringWidth(line) > width {
				t.Fatalf("%d: line too wide: %q", width, string(plain))
			}
			want := make([]string, width)
			for _, span := range layout.tunnelSpans(*row.service) {
				drawn := string(plain[span.start : span.start+span.width])
				if drawn != span.text || !strings.HasPrefix(span.label, strings.TrimSuffix(drawn, "…")) {
					t.Fatalf("%d: %q drawn as %q", width, span.label, drawn)
				}
				for x := span.start; x < span.start+span.width; x++ {
					if statusRuntimeLive(span.item) {
						want[x] = span.item.URL
					}
				}
			}
			for x := layout.tunnelsStart() - 1; x < width; x++ {
				if got := model.buildClickTarget(x, y); got != want[x] {
					t.Fatalf("%d: %s at %d opened %q, want %q in %q", width, row.service.name, x, got, want[x], string(plain))
				}
				if want[x] != "" {
					clicks++
				}
			}
		}
		if clicks == 0 {
			t.Fatalf("%d: no tunnel opened its address", width)
		}
	}

	// Full addresses and diagnostics stay in hover.
	for _, tc := range []struct {
		item int
		want string
	}{
		{1, "https://synth0a1b-42001.euw.devtunnels.ms"},
		{1, "public, reachable from the internet"},
		{3, "tailnet only"},
		{4, "exposure unknown"},
		{6, "tunnel intended on but not running"},
	} {
		if hover := statusRuntimeHover(snapshot.Runtime[tc.item]); !strings.Contains(hover, tc.want) {
			t.Errorf("hover of %s lacks %q: %q", snapshot.Runtime[tc.item].Path, tc.want, hover)
		}
	}
}

// A narrow terminal cuts the TUNNELS cell short rather than the line before
// it, and a tunnel left off is signaled by … on the last one drawn, also when
// the column ends exactly after a label or inside the separator.
func TestStatusRuntimeNarrowTunnelsCutShortInTheirColumn(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	snapshot := statusMixedTunnelSnapshot()
	lines := statusTUIRuntimeLines(snapshot, 56, false)
	for _, line := range lines[3:] {
		if len([]rune(line)) > 56 {
			t.Fatalf("too wide: %q", line)
		}
		if strings.HasPrefix(line, "w/t/T") && !strings.Contains(line, ":42002 tailscale, devt…") {
			t.Fatalf("tunnels not cut short within their column: %q", line)
		}
	}
	var web statusRuntimeGroup
	for _, g := range statusRuntimeGroups(snapshot) {
		if g.name == "web" {
			web = g
		}
	}
	for width := 46; width <= 58; width++ {
		layout := statusTUIRuntimeLayout(snapshot, width)
		spans := layout.tunnelSpans(web)
		if len(spans) == 0 {
			t.Fatalf("%d: no tunnel drawn", width)
		}
		last := spans[len(spans)-1]
		if hidden := len(spans) < len(web.tunnels) || last.width < len([]rune(last.label)); hidden != strings.HasSuffix(last.text, "…") {
			t.Fatalf("%d: %d of %d tunnels drawn, last %q", width, len(spans), len(web.tunnels), last.text)
		}
		var row string
		for _, line := range statusTUIRuntimeLines(snapshot, width, false)[3:] {
			if strings.HasPrefix(line, "w/t/T") {
				row = line
			}
		}
		if got := strings.TrimRight(string([]rune(row)[layout.tunnelsStart():]), " "); !strings.HasSuffix(got, last.text) || len([]rune(row)) > width {
			t.Fatalf("%d: drawn %q, want it to end with %q", width, got, last.text)
		}
	}
}

// A tunnel's state is left out only when it is the service's only tunnel and
// the member STATE shows; trouble on a live tunnel is named too.
func TestStatusRuntimeTunnelStateWords(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	base := func(name, kind, state string) taba.RuntimeItem {
		return taba.RuntimeItem{Collection: "fixture", Repo: "widget", Dir: "widget", Group: "widget/web", Path: "widget/web/" + name, Kind: kind, State: state, Exposure: taba.ExposureTailnet}
	}
	service := base("server", "service", "ready")
	service.URL = "http://127.0.0.1:42002"
	tailnet := base("tailnet", "endpoint", "ready")
	tailnet.Provider, tailnet.URL = "tailscale", "https://workstation.example.ts.net:42002"
	missing := base("tunnel", "endpoint", "idle")
	missing.Provider, missing.TunnelIntent, missing.Lifecycle = "devtunnel", "on", "tunnel intended on but not running"
	blocked := missing
	blocked.State, blocked.Reason = "blocked", "blocked by deps: widget/web/auth"
	login := tailnet
	login.Login = "synthetic login expired"
	failedService := service
	failedService.State = "failed"
	failedTunnel := base("tunnel", "endpoint", "failed")
	failedTunnel.Provider = "devtunnel"
	unobserved := base("tunnel", "endpoint", "")
	unobserved.URL = "https://synthetic-preview.trycloudflare.com"
	for _, tc := range []struct {
		name         string
		items        []taba.RuntimeItem
		state, cells string
	}{
		{"only tunnel missing", []taba.RuntimeItem{service, missing}, "tunnel missing", "devtunnel"},
		{"missing beside another", []taba.RuntimeItem{service, tailnet, missing}, "tunnel missing", "tailscale, devtunnel missing"},
		{"live trouble beside another", []taba.RuntimeItem{service, login, missing}, "login", "tailscale login, devtunnel missing"},
		{"service failed, tunnel missing", []taba.RuntimeItem{failedService, missing}, "failed", "devtunnel missing"},
		{"only tunnel blocked", []taba.RuntimeItem{service, blocked}, "blocked", "devtunnel"},
		{"blocked beside another", []taba.RuntimeItem{service, tailnet, blocked}, "blocked", "tailscale, devtunnel blocked"},
		{"service and tunnel failed", []taba.RuntimeItem{failedService, failedTunnel}, "failed", "devtunnel failed"},
		{"only tunnel failed", []taba.RuntimeItem{service, failedTunnel}, "failed", "devtunnel"},
		{"tunnel state not observed", []taba.RuntimeItem{service, unobserved, tailnet}, "", "cloudflare, tailscale"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := statusTUIRuntimeLines(taba.StatusSnapshot{Runtime: tc.items}, 120, false)
			header, row := lines[2], lines[3]
			if got := strings.TrimSpace(row[strings.Index(header, "STATE"):strings.Index(header, "URL")]); tc.state != "" && got != tc.state {
				t.Fatalf("STATE %q, want %q: %q", got, tc.state, row)
			}
			if got := strings.TrimRight(row[strings.Index(header, "TUNNELS"):], " "); got != tc.cells {
				t.Fatalf("TUNNELS %q, want %q: %q", got, tc.cells, row)
			}
		})
	}
}

// All tunnels of a service share one TUNNELS column, each named by its
// provider; a tunnel that is not serving says so unless STATE already does.
func TestStatusRuntimeTunnelsShareOneColumn(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	item := func(name, kind, provider, url string, public bool) taba.RuntimeItem {
		return taba.RuntimeItem{Collection: "fixture", Repo: "widget", Dir: "widget", Path: "widget/web/" + name, Group: "widget/web", Kind: kind, State: "ready", URL: url, Provider: provider, Exposure: map[bool]string{true: taba.ExposurePublic, false: taba.ExposureTailnet}[public]}
	}
	snapshot := taba.StatusSnapshot{Collection: "fixture", Repos: []taba.StatusRepo{{Collection: "fixture", Repo: "widget", Dir: "widget", BranchDisplay: "feature", Tree: "clean"}},
		Runtime: []taba.RuntimeItem{item("server", "service", "", "http://127.0.0.1:3000", false),
			item("tailnet", "endpoint", "tailscale", "https://workstation.example.ts.net:8443", false),
			item("preview", "endpoint", "cloudflare", "https://calm-river.trycloudflare.com", true)}}
	model := statusTUIModel{width: 120, height: 40, snapshot: snapshot}
	lines := model.contentLines()
	header, row, y := "", "", -1
	for i, line := range lines {
		if plain := ansi.Strip(line); strings.HasPrefix(plain, "w/t/P widget") {
			header, row, y = ansi.Strip(lines[i-1]), plain, i
		}
	}
	if y < 0 {
		t.Fatalf("service line missing: %q", lines)
	}
	column := func(name string) int { return len([]rune(header[:strings.Index(header, name)])) }
	if got := strings.TrimSpace(row[column("TUNNELS"):]); got != "tailscale, cloudflare [public]" || !strings.HasPrefix(row[column("URL"):], ":3000 ") {
		t.Fatalf("columns wrong: %q / %q", header, row)
	}
	second := column("TUNNELS") + len("tailscale, ")
	for x, want := range map[int]string{
		column("URL"):                           "http://127.0.0.1:3000",
		column("TUNNELS"):                       "https://workstation.example.ts.net:8443",
		column("TUNNELS") + 8:                   "https://workstation.example.ts.net:8443",
		column("TUNNELS") + 9:                   "",
		column("TUNNELS") + 10:                  "",
		second:                                  "https://calm-river.trycloudflare.com",
		second + len("cloudflare [public]") - 1: "https://calm-river.trycloudflare.com",
		second + len("cloudflare [public]"):     "",
	} {
		if got := model.buildClickTarget(x, y); got != want {
			t.Errorf("x=%d opened %q, want %q", x, got, want)
		}
	}
	if !strings.Contains(lines[y], "\x1b[32mcloudflare [public]") || !strings.Contains(lines[y], "\x1b[32mtailscale") {
		t.Errorf("healthy tunnels are not green or public exposure is unlabeled: %q", lines[y])
	}
	// A configured tunnel nobody started is not shown; one that starts by
	// default shows its state beside the ready service until it has an address.
	snapshot.Runtime[2].State, snapshot.Runtime[2].URL = "idle", ""
	render := func() string {
		return ansi.Strip(strings.Join(statusTUIModel{width: 120, height: 40, snapshot: snapshot}.contentLines(), "\n"))
	}
	if plain := render(); strings.Contains(plain, "cloudflare") || !strings.Contains(plain, ":3000 tailscale ") {
		t.Fatalf("idle tunnel shown or running one missing: %s", plain)
	}
	snapshot.Runtime[2].Autostart = true
	if plain := render(); !strings.Contains(plain, "tailscale, cloudflare stopped [public]") {
		t.Fatalf("default tunnel not shown with its state: %s", plain)
	}
	// Tunnels through the same provider are told apart by their task names.
	snapshot.Runtime[2] = item("preview", "endpoint", "cloudflare", "https://calm-river.trycloudflare.com", true)
	snapshot.Runtime = append(snapshot.Runtime, item("docs", "endpoint", "cloudflare", "https://quiet-lake.trycloudflare.com", true))
	if plain := render(); !strings.Contains(plain, "tailscale, cloudflare/preview [public], cloudflare/docs [public]") {
		t.Fatalf("same-provider tunnels not told apart: %s", plain)
	}
	// No tunnels, no TUNNELS column.
	snapshot.Runtime = snapshot.Runtime[:1]
	if plain := render(); strings.Contains(plain, "TUNNELS") {
		t.Fatalf("empty TUNNELS column: %s", plain)
	}
}
