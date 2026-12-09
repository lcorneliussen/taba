package taba

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const globalConfig = "/home/u/.config/mise/config.toml"

func globalEntry(tool, requested string) GlobalPinEntry {
	return GlobalPinEntry{Tool: tool, Requested: requested, Source: globalConfig,
		InstallPath: "/home/u/.local/share/mise/installs/" + strings.NewReplacer(":", "-", "/", "-").Replace(tool) + "/" + requested}
}

func TestObserveGlobalPin697(t *testing.T) {
	offline := errors.New("dial tcp: no route to host")
	collectionPin := GlobalPinEntry{Tool: cliMiseTool, Requested: "0.2.11", Source: "/w/c/mise.toml"}
	cases := []struct {
		name      string
		in        GlobalPinInputs
		state     string
		kinds     []string
		fix       string
		detailHas []string
	}{
		{name: "no global entry", in: GlobalPinInputs{Latest: "v0.2.11"}, state: GlobalPinOK, detailHas: []string{"no global taba entry"}},
		{name: "latest", in: GlobalPinInputs{Entries: []GlobalPinEntry{globalEntry(cliMiseTool, "latest")}}, state: GlobalPinOK, detailHas: []string{cliMiseTool + "@latest"}},
		{name: "latest offline", in: GlobalPinInputs{Entries: []GlobalPinEntry{globalEntry(cliMiseTool, "latest")}, LatestErr: offline}, state: GlobalPinOK},
		{name: "current exact version", in: GlobalPinInputs{Entries: []GlobalPinEntry{globalEntry(cliMiseTool, "0.2.11")}, Latest: "v0.2.11"}, state: GlobalPinOK},
		{name: "old exact version", in: GlobalPinInputs{Entries: []GlobalPinEntry{globalEntry(cliMiseTool, "0.2.0")}, Latest: "v0.2.11"},
			state: GlobalPinWarning, kinds: []string{GlobalPinOutdated}, fix: "mise use -g github:lcorneliussen/taba@latest", detailHas: []string{"0.2.0", "0.2.11"}},
		{name: "old exact version offline", in: GlobalPinInputs{Entries: []GlobalPinEntry{globalEntry(cliMiseTool, "0.2.0")}, LatestErr: offline},
			state: GlobalPinUnchecked, kinds: []string{GlobalPinLatestUnknown}, detailHas: []string{"could not check"}},
		{name: "old tool name", in: GlobalPinInputs{Entries: []GlobalPinEntry{globalEntry(legacyCLIMiseTool, "0.1.39")}},
			state: GlobalPinWarning, kinds: []string{GlobalPinOldName}, fix: "mise unuse -g " + legacyCLIMiseTool + ", then mise use -g github:lcorneliussen/taba@latest"},
		{name: "old tool name offline", in: GlobalPinInputs{Entries: []GlobalPinEntry{globalEntry(legacyCLIMiseTool, "0.1.39")}, LatestErr: offline},
			state: GlobalPinWarning, kinds: []string{GlobalPinOldName}},
		{name: "both names", in: GlobalPinInputs{Entries: []GlobalPinEntry{globalEntry(cliMiseTool, "latest"), globalEntry(legacyCLIMiseTool, "0.1.39")}},
			state: GlobalPinWarning, kinds: []string{GlobalPinBothNames}, fix: "mise unuse -g " + legacyCLIMiseTool, detailHas: []string{"whichever mise puts first"}},
		{name: "both names, old one on PATH", in: GlobalPinInputs{Entries: []GlobalPinEntry{globalEntry(cliMiseTool, "latest"), globalEntry(legacyCLIMiseTool, "0.1.39")},
			LegacyOnPath: globalEntry(legacyCLIMiseTool, "0.1.39").InstallPath + "/" + legacyCLICommand},
			state: GlobalPinWarning, kinds: []string{GlobalPinBothNames}, detailHas: []string{"the old one provides"}},
		{name: "global resolves in collection", in: GlobalPinInputs{Entries: []GlobalPinEntry{globalEntry(cliMiseTool, "latest")}, InCollection: true,
			Resolved: []GlobalPinEntry{globalEntry(cliMiseTool, "latest")}, CollectionSetup: "taba env setup"},
			state: GlobalPinWarning, kinds: []string{GlobalPinLocalMissing}, fix: "taba env setup", detailHas: []string{"selects no taba release"}},
		{name: "old name resolves in collection", in: GlobalPinInputs{Entries: []GlobalPinEntry{globalEntry(legacyCLIMiseTool, "0.1.39")}, InCollection: true,
			Resolved: []GlobalPinEntry{globalEntry(legacyCLIMiseTool, "0.1.39")}, CollectionSetup: "taba env setup"},
			state: GlobalPinWarning, kinds: []string{GlobalPinOldName, GlobalPinLocalMissing}, detailHas: []string{"(+1 more)"}},
		{name: "collection selects its own", in: GlobalPinInputs{Entries: []GlobalPinEntry{globalEntry(cliMiseTool, "latest"), globalEntry(legacyCLIMiseTool, "0.1.39")}, InCollection: true,
			Resolved: []GlobalPinEntry{collectionPin, globalEntry(legacyCLIMiseTool, "0.1.39")}},
			state: GlobalPinWarning, kinds: []string{GlobalPinBothNames}},
		{name: "collection resolution unreadable", in: GlobalPinInputs{InCollection: true, ResolvedErr: errors.New("untrusted")}, state: GlobalPinOK},
		{name: "mise missing", in: GlobalPinInputs{MiseMissing: true}, state: GlobalPinUnchecked, detailHas: []string{"mise not found"}},
		{name: "mise unreadable", in: GlobalPinInputs{ListErr: errors.New("exit status 1")}, state: GlobalPinUnchecked, detailHas: []string{"could not read"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := ObserveGlobalPin(tc.in)
			if r.State != tc.state {
				t.Fatalf("state = %q, want %q (%+v)", r.State, tc.state, r)
			}
			var kinds []string
			for _, f := range r.Findings {
				kinds = append(kinds, f.Kind)
			}
			if strings.Join(kinds, ",") != strings.Join(tc.kinds, ",") {
				t.Fatalf("kinds = %v, want %v", kinds, tc.kinds)
			}
			if tc.fix != "" && r.Findings[0].Fix != tc.fix {
				t.Fatalf("fix = %q, want %q", r.Findings[0].Fix, tc.fix)
			}
			for _, want := range tc.detailHas {
				if !strings.Contains(r.Detail, want) {
					t.Fatalf("detail %q lacks %q", r.Detail, want)
				}
			}
		})
	}
}

func TestParseMiseToolList697(t *testing.T) {
	data := fmt.Sprintf(`{
  "go": [{"version": "1.27.4", "requested_version": "latest", "source": {"type": "mise.toml", "path": "/g.toml"}}],
  %q: [{"version": "0.1.39", "requested_version": "0.1.39", "install_path": "/i/old/0.1.39", "source": {"type": "mise.toml", "path": "/g.toml"}}],
  %q: [{"version": "0.2.11", "requested_version": "latest", "install_path": "/i/taba/0.2.11", "source": {"type": "mise.toml", "path": "/g.toml"}}]
}`, legacyCLIMiseTool, cliMiseTool)
	entries, err := ParseMiseToolList([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Tool != cliMiseTool || entries[0].Requested != "latest" || entries[1].Tool != legacyCLIMiseTool || entries[1].Source != "/g.toml" || entries[1].InstallPath != "/i/old/0.1.39" {
		t.Fatalf("entries = %+v", entries)
	}
	for _, empty := range []string{"{}", "[]", " \n"} {
		if entries, err := ParseMiseToolList([]byte(empty)); err != nil || entries != nil {
			t.Fatalf("%q: %v %v", empty, entries, err)
		}
	}
	if _, err := ParseMiseToolList([]byte("mise ERROR")); err == nil {
		t.Fatal("non-JSON output parsed")
	}
}
