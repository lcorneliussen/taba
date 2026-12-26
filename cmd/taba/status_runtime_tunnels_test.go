package main

import (
	"strconv"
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
				if drawn != span.text {
					t.Fatalf("%d: %q drawn as %q", width, span.text, drawn)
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

func TestStatusRuntimeNarrowTunnelsCountTheHiddenOnes(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	snapshot := statusMixedTunnelSnapshot()
	for _, tc := range []struct {
		width int
		want  string
	}{
		{70, "tailscale, devtunnel [public?]"},
		{69, "tailscale, +1 [public?]"},
		{63, "tailscale, +1 [public?]"},
		{62, "tailsca…, +1 [public?]"},
		{58, "tai…, +1 [public?]"},
		{57, "+2 [public?]"},
		{52, "+2 [public?]"},
		{51, "+2 [public…"},
		{41, "…"},
	} {
		layout := statusTUIRuntimeLayout(snapshot, tc.width)
		found := false
		for _, line := range statusTUIRuntimeLines(snapshot, tc.width, false)[3:] {
			if len([]rune(line)) > tc.width {
				t.Fatalf("%d: too wide: %q", tc.width, line)
			}
			if !strings.HasPrefix(line, "w/t/T") {
				continue
			}
			found = true
			if got := strings.TrimRight(string([]rune(line)[layout.tunnelsStart():]), " "); got != tc.want {
				t.Errorf("%d: drawn %q, want %q", tc.width, got, tc.want)
			}
		}
		if !found {
			t.Fatalf("%d: web row missing", tc.width)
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
	if plain := render(); !strings.Contains(plain, "tailscale, cloudflare/preview [public], docs [public]") {
		t.Fatalf("same-provider tunnels not told apart: %s", plain)
	}
	// No tunnels, no TUNNELS column.
	snapshot.Runtime = snapshot.Runtime[:1]
	if plain := render(); strings.Contains(plain, "TUNNELS") {
		t.Fatalf("empty TUNNELS column: %s", plain)
	}
}

type tunnel800 struct {
	task, provider, state, exposure string
}

func tunnelSnapshot800(tunnels ...tunnel800) taba.StatusSnapshot {
	item := func(name, kind string) taba.RuntimeItem {
		return taba.RuntimeItem{Collection: "fixture", Repo: "widget", Dir: "widget", Group: "widget/web", Path: "widget/web/" + name, Kind: kind, State: "ready"}
	}
	service := item("server", "service")
	service.URL = "http://127.0.0.1:42002"
	snapshot := taba.StatusSnapshot{Collection: "fixture",
		Repos:   []taba.StatusRepo{{Collection: "fixture", Repo: "widget", Dir: "widget", BranchDisplay: "feature", Tree: "clean"}},
		Runtime: []taba.RuntimeItem{service}}
	for _, tunnel := range tunnels {
		endpoint := item(tunnel.task, "endpoint")
		endpoint.Provider, endpoint.State, endpoint.Exposure = tunnel.provider, tunnel.state, tunnel.exposure
		endpoint.URL = "https://" + strings.ReplaceAll(tunnel.task, "/", "-") + ".example.com"
		snapshot.Runtime = append(snapshot.Runtime, endpoint)
	}
	return snapshot
}

func tunnelCell800(t *testing.T, snapshot taba.StatusSnapshot, column int) (string, []statusRuntimeTunnelSpan) {
	t.Helper()
	layout := statusTUIRuntimeLayout(snapshot, 400)
	layout.tunnels = min(layout.tunnels, column)
	spans := layout.tunnelSpans(statusRuntimeGroups(snapshot)[0])
	var texts []string
	for _, span := range spans {
		texts = append(texts, span.text)
	}
	cell := strings.Join(texts, ", ")
	if ansi.StringWidth(cell) > layout.tunnels {
		t.Fatalf("%q is wider than %d cells", cell, layout.tunnels)
	}
	return cell, spans
}

func TestStatusRuntimeTunnelLabels800(t *testing.T) {
	const wide = 400
	ready := func(task, provider string) tunnel800 {
		return tunnel800{task, provider, "ready", taba.ExposureTailnet}
	}
	with := func(tunnel tunnel800, state, exposure string) tunnel800 {
		tunnel.state, tunnel.exposure = state, exposure
		return tunnel
	}
	eastWest := []tunnel800{ready("preview-east", "cloudflare"), ready("preview-west", "cloudflare")}
	long := []tunnel800{ready("preview-customer-portal-east", "cloudflare"), ready("preview-customer-portal-west", "cloudflare")}
	for _, tc := range []struct {
		name    string
		tunnels []tunnel800
		column  int
		want    string
	}{
		{"short unambiguous label", []tunnel800{ready("tunnel-preview", "ngrok")}, wide, "ngrok"},
		{"provider shown once", eastWest, wide, "cloudflare/preview-east, preview-west"},
		{"shared prefix elided", eastWest, 36, "cloudflare/…east, …west"},
		{"provider dropped last", eastWest, 22, "…east, …west"},
		{"long shared prefix, wide", long, wide, "cloudflare/preview-customer-portal-east, preview-customer-portal-west"},
		{"long shared prefix", long, 39, "cloudflare/…east, …west"},
		{"self-named tunnel shows the provider", []tunnel800{ready("tunnel-tailnet", "tailscale"), ready("tailscale", "tailscale")}, wide, "tailnet, tailscale"},
		{"generated prefix kept on collision", []tunnel800{ready("preview", "cloudflare"), ready("tunnel-preview", "cloudflare")}, wide, "cloudflare/preview, tunnel-preview"},
		{"generated prefix kept beside a self-named task", []tunnel800{ready("tailscale", "tailscale"), ready("tunnel-tailscale", "tailscale")}, wide, "tailscale, tunnel-tailscale"},
		{"elided names would collide", []tunnel800{ready("a-east", "ngrok"), ready("a-west", "ngrok"), ready("b-east", "ngrok"), ready("b-west", "ngrok")}, 34, "a-east, a-west, b-east, b-west"},
		{"one name is the prefix of another", []tunnel800{ready("preview", "ngrok"), ready("preview-east", "ngrok")}, 25, "preview, preview-east"},
		{"nested tasks with the same last name", []tunnel800{ready("east/share", "ngrok"), ready("west/share", "ngrok")}, wide, "ngrok/east/share, west/share"},
		{"task named like another provider", []tunnel800{ready("docs", "cloudflare"), ready("tunnel-ngrok", "cloudflare"), ready("tunnel", "ngrok")}, wide, "cloudflare/docs, cloudflare/ngrok, ngrok"},
		{"same task names through two providers", []tunnel800{ready("a", "cloudflare"), ready("docs", "cloudflare"), ready("b", "ngrok"), ready("docs", "ngrok")}, wide, "cloudflare/a, cloudflare/docs, ngrok/b, ngrok/docs"},
		{"provider repeated after another", []tunnel800{ready("a", "cloudflare"), ready("tunnel", "ngrok"), ready("b", "cloudflare")}, wide, "cloudflare/a, ngrok, cloudflare/b"},
		{"exposure and failure stay with their tunnel", []tunnel800{with(eastWest[0], "ready", taba.ExposurePublic), with(eastWest[1], "failed", taba.ExposureUnknown)}, 39, "…east [public], …west failed [public?]"},
		{"unknown state is not unknown exposure", []tunnel800{with(eastWest[0], "unknown", taba.ExposureTailnet), with(eastWest[1], "ready", taba.ExposureUnknown)}, wide, "cloudflare/preview-east unknown, preview-west [public?]"},
		{"hidden exposure", []tunnel800{eastWest[0], with(eastWest[1], "ready", taba.ExposurePublic)}, 20, "…east, +1 [public]"},
		{"hidden failure and unknown exposure", []tunnel800{eastWest[0], with(eastWest[1], "failed", taba.ExposureUnknown)}, 27, "…east, +1 failed [public?]"},
		{"hidden stop is no warning", []tunnel800{eastWest[0], eastWest[1], with(ready("docs", "cloudflare"), "stopped", taba.ExposureTailnet)}, 23, "…east, …west, +1"},
		{"different hidden warnings", []tunnel800{ready("a", "ngrok"), with(ready("b", "ngrok"), "failed", taba.ExposurePublic), with(ready("c", "ngrok"), "unknown", taba.ExposureUnknown)}, 38, "a, +2 problems [public?] [public]"},
		{"one hidden failure among healthy tunnels", []tunnel800{ready("docs", "ngrok"), ready("storybook", "ngrok"), with(ready("console", "ngrok"), "failed", taba.ExposureTailnet)}, 20, "docs, +2: 1 failed"},
		{"different failures among healthy tunnels", []tunnel800{ready("docs", "ngrok"), ready("storybook", "ngrok"), with(ready("console", "ngrok"), "failed", taba.ExposureTailnet), with(ready("api", "ngrok"), "unknown", taba.ExposureTailnet)}, 22, "docs, +3: 2 problems"},
		{"self-named tunnel after another provider", []tunnel800{ready("a", "ngrok"), ready("b", "ngrok"), ready("docs", "tailscale"), ready("tailscale", "tailscale")}, wide, "ngrok/a, b, tailscale/docs, tailscale"},
		{"self-named tunnel before another provider", []tunnel800{ready("tailscale", "tailscale"), ready("docs", "tailscale"), ready("tunnel", "ngrok"), ready("tailnet", "tailscale")}, wide, "tailscale, docs, ngrok, tailscale/tailnet"},
		{"clipped name keeps its own warnings", []tunnel800{with(ready("a", "synthetic-provider"), "ready", taba.ExposureUnknown)}, 16, "synth… [public?]"},
		{"nothing but the count fits", []tunnel800{with(eastWest[0], "ready", taba.ExposurePublic), eastWest[1]}, 12, "+2 [public]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := tunnelSnapshot800(tc.tunnels...)
			if got, _ := tunnelCell800(t, snapshot, tc.column); got != tc.want {
				t.Fatalf("%d cells: %q, want %q", tc.column, got, tc.want)
			}
		})
	}
}

func TestStatusRuntimeSharedProviderRow800(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	unknown := tunnelSnapshot800(tunnel800{"tailscale", "tailscale", "unknown", taba.ExposureTailnet}, tunnel800{"tunnel-tailnet", "tailscale", "unknown", taba.ExposureTailnet})
	unknown.Runtime[0].State = "unknown"
	live := tunnelSnapshot800(
		tunnel800{"preview-east", "cloudflare", "ready", taba.ExposurePublic},
		tunnel800{"preview-west", "cloudflare", "ready", taba.ExposureUnknown},
		tunnel800{"docs", "cloudflare", "failed", taba.ExposureTailnet},
		tunnel800{"tunnel", "ngrok", "ready", taba.ExposurePublic})
	for _, tc := range []struct {
		name     string
		snapshot taba.StatusSnapshot
		width    int
		want     string
		links    int
	}{
		{"unknown", unknown, 72, "tailscale unknown, tailnet unknown", 0},
		{"unknown", unknown, 80, "tailscale unknown, tailnet unknown", 0},
		{"unknown", unknown, 160, "tailscale unknown, tailnet unknown", 0},
		{"live", live, 72, "+4: 1 failed [public?] [public]", 0},
		{"live", live, 80, "+4: 1 failed [public?] [public]", 0},
		{"live", live, 84, "…east [public], +3: 1 failed [public?] [public]", 1},
		{"live", live, 160, "cloudflare/preview-east [public], preview-west [public?], docs failed, ngrok [public]", 3},
	} {
		for _, mode := range []struct {
			name, noColor string
			styled        bool
		}{{"plain", "", false}, {"styled", "", true}, {"no-color", "1", true}} {
			t.Run(tc.name+"/"+strconv.Itoa(tc.width)+"/"+mode.name, func(t *testing.T) {
				t.Setenv("NO_COLOR", mode.noColor)
				line := statusTUIRuntimeLines(tc.snapshot, tc.width, mode.styled)[3]
				layout := statusTUIRuntimeLayout(tc.snapshot, tc.width)
				plain := []rune(ansi.Strip(line))
				if got := strings.TrimRight(string(plain[layout.tunnelsStart():]), " "); got != tc.want {
					t.Fatalf("drawn %q, want %q", got, tc.want)
				}
				if ansi.StringWidth(line) > tc.width {
					t.Fatalf("too wide: %q", string(plain))
				}
				if colored := strings.Contains(line, "\x1b["); colored != (mode.name == "styled") {
					t.Fatalf("colored %v: %q", colored, line)
				}
				if !mode.styled {
					return
				}
				cell := line[strings.LastIndex(line, ":42002"):]
				if got := strings.Count(cell, "\x1b]8;;https://"); got != tc.links {
					t.Fatalf("%d links, want %d: %q", got, tc.links, line)
				}
				model := statusTUIModel{width: tc.width, height: 80, snapshot: tc.snapshot}
				for y := range model.contentLines() {
					row, ok := model.visibleRow(1, y)
					if !ok || row.service == nil {
						continue
					}
					want := make([]string, tc.width)
					for _, span := range layout.tunnelSpans(*row.service) {
						if span.item.State == "ready" {
							for x := span.start; x < span.start+span.width; x++ {
								want[x] = span.item.URL
							}
						}
					}
					targets := map[string]bool{}
					for x := layout.tunnelsStart() - 1; x < tc.width; x++ {
						got := model.buildClickTarget(x, y)
						if got != want[x] {
							t.Fatalf("x=%d opened %q, want %q in %q", x, got, want[x], string(plain))
						}
						if got != "" {
							targets[got] = true
						}
					}
					if len(targets) != tc.links {
						t.Fatalf("%d click targets, want %d", len(targets), tc.links)
					}
					return
				}
				t.Fatal("service row missing")
			})
		}
	}
	for _, item := range live.Runtime[1:] {
		if hover := statusRuntimeHover(item); !strings.Contains(hover, item.Path) || !strings.Contains(hover, item.URL) {
			t.Errorf("hover shortened: %q", hover)
		}
	}
}

func TestStatusRuntimeEveryTunnelIsNamedOrCounted800(t *testing.T) {
	snapshot := tunnelSnapshot800(
		tunnel800{"preview-east", "cloudflare", "ready", taba.ExposurePublic},
		tunnel800{"preview-west", "cloudflare", "failed", taba.ExposureUnknown},
		tunnel800{"tailscale", "tailscale", "ready", taba.ExposureTailnet},
		tunnel800{"tunnel-tailnet", "tailscale", "unknown", taba.ExposureTailnet})
	tunnels := snapshot.Runtime[1:]
	const wholeCount = len("+4: 2 problems [public?] [public]")
	for column := 1; column <= 120; column++ {
		cell, spans := tunnelCell800(t, snapshot, column)
		named := 0
		for _, span := range spans {
			if span.item.Path != "" {
				if span.item.Path != tunnels[named].Path {
					t.Fatalf("%d: %q is not tunnel %d", column, span.text, named)
				}
				named++
			}
		}
		if hidden := len(tunnels) - named; column >= wholeCount && hidden > 0 && !strings.Contains(cell, "+"+strconv.Itoa(hidden)) {
			t.Fatalf("%d: %d tunnels not counted in %q", column, hidden, cell)
		}
		for _, warning := range []string{"[public]", "[public?]"} {
			if column >= wholeCount && !strings.Contains(cell, warning) {
				t.Fatalf("%d: %s lost in %q", column, warning, cell)
			}
		}
		if column >= wholeCount && !strings.Contains(cell, "failed") && !strings.Contains(cell, "problems") {
			t.Fatalf("%d: failure lost in %q", column, cell)
		}
		if column < wholeCount && !strings.HasSuffix(cell, "…") {
			t.Fatalf("%d: cut without a sign: %q", column, cell)
		}
	}
}

func TestStatusRuntimeHiddenTunnelCountTone800(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	for _, tc := range []struct {
		name, state, exposure, count, tone string
	}{
		{"failed", "failed", taba.ExposureUnknown, "+2: 1 failed [public?]", statusToneFailure},
		{"unknown exposure", "ready", taba.ExposureUnknown, "+2 [public?]", statusToneWarning},
		{"healthy", "ready", taba.ExposureTailnet, "+2", statusToneSuccess},
	} {
		t.Run(tc.name, func(t *testing.T) {
			long := strings.Repeat("x", 60)
			snapshot := tunnelSnapshot800(
				tunnel800{"docs", "cloudflare", "ready", taba.ExposureTailnet},
				tunnel800{"a" + long, "cloudflare", "ready", taba.ExposureTailnet},
				tunnel800{"b" + long, "cloudflare", tc.state, tc.exposure})
			line := statusTUIRuntimeLines(snapshot, 80, true)[3]
			if want := ", " + statusTUIStyle(tc.count, tc.tone); !strings.Contains(line, want) {
				t.Fatalf("missing %q in %q", want, line)
			}
		})
	}
}
