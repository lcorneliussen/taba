package taba

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

func (c *Context) statusRuntime(snapshot *StatusSnapshot, all bool) {
	if c.statusSweep {
		return
	}
	defer statusProfilePhase(c.resourceContext(), statusPhaseServices)()
	if !all {
		snapshot.Runtime, snapshot.RuntimeObservedAt = c.RuntimeStatusObserved()
	} else {
		// A sweep uses this collection's trusted executable, never a binary
		// selected by a foreign collection's manifest or hook.
		binary, binaryErr := c.runtimeBinary()
		dirs, err := c.WorkspaceSweepCollections()
		if err != nil {
			return
		}
		for _, dir := range dirs {
			target, err := OpenCollectionContext(c.resourceContext(), dir)
			if err != nil {
				continue
			}
			add := func(items []RuntimeItem) {
				snapshot.Runtime = append(snapshot.Runtime, target.runtimeWithDeclarations(items)...)
			}
			m, err := target.runtimeManifest()
			if err != nil {
				add([]RuntimeItem{{Collection: filepath.Base(dir), Path: "runtime", State: "unknown", Error: err.Error()}})
				continue
			}
			if m == nil {
				add(nil)
				continue
			}
			if binaryErr != nil {
				var items []RuntimeItem
				for _, task := range m.Tasks {
					item := task.RuntimeItem
					item.State = "unknown"
					item.Error = binaryErr.Error()
					items = append(items, item)
				}
				// Resource hook facts come from the manifest, not the runner.
				add(append(items, target.runtimeResourceItems(m, false)...))
				continue
			}
			m.Binary = binary
			// A sweep reads each collection's runner observation but never
			// records one in it.
			m.observeOnly = true
			add(runtimeTaskDiagnostics(target.runtimeStatusObservation(m)))
		}
	}
	if snapshot.RuntimeObservedAt.IsZero() {
		snapshot.RuntimeObservedAt = time.Now()
	}
	snapshot.Runtime = RuntimeDiagnose(snapshot.Runtime)
	for i := range snapshot.Repos {
		row := &snapshot.Repos[i]
		counts := map[string]int{}
		for _, item := range snapshot.Runtime {
			if item.Repo == row.Repo && item.Collection == row.Collection {
				counts[runtimeSummaryState(item)]++
			}
		}
		states := []string{}
		for state := range counts {
			states = append(states, state)
		}
		// Keep service state visible in a narrow repo column. The detailed
		// list retains the exact resource-hook fact rather than implying health.
		sort.Slice(states, func(i, j int) bool {
			rank := func(state string) int {
				switch state {
				case "ready":
					return 1
				case "provisioned":
					return 2
				default:
					return 0
				}
			}
			if rank(states[i]) != rank(states[j]) {
				return rank(states[i]) < rank(states[j])
			}
			return states[i] < states[j]
		})
		parts := []string{}
		for _, state := range states {
			parts = append(parts, fmt.Sprintf("%d %s", counts[state], state))
		}
		row.Runtime = strings.Join(parts, ", ")
	}
}

// runtimeSummaryState is the word an item counts under in a repo's runtime
// summary. A blocked tunnel keeps its state even when it was intended on:
// its reason names the dependency holding it, so it is not missing.
func runtimeSummaryState(item RuntimeItem) string {
	state := item.State
	if item.Lifecycle != "" && state != "unknown" {
		switch {
		case item.TunnelIntent == "stale":
			state = "choice stale"
		case state != "blocked":
			state = "tunnel missing"
		}
	}
	if item.Kind == "resources" && state == "provision-hook-completed" {
		state = "provisioned"
	}
	return state
}

func RuntimeText(items []RuntimeItem) string {
	if len(items) == 0 {
		return ""
	}
	items = append([]RuntimeItem(nil), items...)
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].Collection+"/"+items[i].Group+"/"+items[i].Path < items[j].Collection+"/"+items[j].Group+"/"+items[j].Path
	})
	var b strings.Builder
	b.WriteString("Services (dekit; ready = startup probe passed, then looked at now)\n")
	group := ""
	for _, item := range items {
		key := item.Collection + "/" + item.Group
		if key != group {
			fmt.Fprintf(&b, "  %s\n", runtimeTextSafe(key))
			group = key
		}
		name := strings.TrimPrefix(item.Path, item.Group+"/")
		if name == item.Path {
			name = filepath.Base(item.Path)
		}
		fmt.Fprintf(&b, "    %-12s %-10s %s", runtimeTextSafe(name), runtimeTextSafe(item.Kind), runtimeTextSafe(item.State))
		if item.Label != "" {
			fmt.Fprintf(&b, " · %s", runtimeTextSafe(item.Label))
		}
		if item.URL != "" {
			fmt.Fprintf(&b, " · %s", runtimeTextSafe(item.URL))
		}
		if item.Kind == "endpoint" {
			exposure := item.Exposure
			if exposure == "" {
				exposure = ExposureUnknown
			}
			fmt.Fprintf(&b, " · exposure: %s", runtimeTextSafe(exposure))
		}
		if item.TunnelListenerPort != 0 {
			fmt.Fprintf(&b, " · port %d (%s)", item.TunnelListenerPort, runtimeTunnelProvenance(item, tunnelDerivedListenerPort))
		}
		if item.TunnelRegistration != "" {
			fmt.Fprintf(&b, " · registration %s (%s)", runtimeTextSafe(item.TunnelRegistration), runtimeTunnelProvenance(item, tunnelDerivedRegistration))
		}
		if item.TunnelStoppedHere {
			b.WriteString(" · start-off (stopped here)")
		}
		if item.ExitCode != nil {
			fmt.Fprintf(&b, " · exit %d", *item.ExitCode)
		}
		if item.Signal != nil {
			fmt.Fprintf(&b, " · signal %d", *item.Signal)
		}
		if item.Reason != "" {
			fmt.Fprintf(&b, " · %s", runtimeTextSafe(item.Reason))
		}
		if item.Error != "" {
			fmt.Fprintf(&b, " · %s", runtimeTextSafe(item.Error))
		}
		if item.Answering == "no" {
			fmt.Fprintf(&b, " · not answering now: %s", runtimeTextSafe(item.AnswerDetail))
		}
		if item.Lifecycle != "" {
			fmt.Fprintf(&b, " · %s", runtimeTextSafe(item.Lifecycle))
		}
		if item.Login != "" {
			fmt.Fprintf(&b, " · %s", runtimeTextSafe(item.Login))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// runtimeTextSafe keeps a repo's labels and dekit's messages from writing
// escape sequences or control characters to the terminal.
func runtimeTextSafe(value string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r >= 0x80 && r <= 0x9f {
			return ' '
		}
		return r
	}, value)
}

// runtimeTunnelProvenance says whether a resolved tunnel option came from the
// policy or was derived for this collection.
func runtimeTunnelProvenance(item RuntimeItem, option string) string {
	if slices.Contains(item.TunnelDerived, option) {
		return "derived"
	}
	return "explicit"
}
