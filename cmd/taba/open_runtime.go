package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"taba.sh/taba/internal/taba"
)

type openRuntimeGroup struct {
	kind  string
	names []string
}

// openRuntimeGroups sorts the named collections by the runtime that holds
// them, in order of first appearance. With requested set, every collection
// opens there; one that still has a workspace in another runtime is refused,
// because a running agent cannot move between runtimes.
func openRuntimeGroups(c *taba.Context, names []string, requested, session string, inspectOnly bool) ([]openRuntimeGroup, []openItem, error) {
	if requested != "" && !taba.ValidCollectionRuntime(requested) {
		return nil, nil, fmt.Errorf("--runtime %q: expected %s", requested, taba.CollectionRuntimeNames())
	}
	var groups []openRuntimeGroup
	var refused []openItem
	index := map[string]int{}
	for _, name := range names {
		current, err := collectionMultiplexer(c, name)
		if err != nil {
			refused = append(refused, openItem{Collection: name, Actions: []string{}, Error: err.Error()})
			continue
		}
		kind := current
		if requested != "" {
			kind = requested
			if kind != current && !inspectOnly && openRuntimeHolds(current, openSession(c, session), name) {
				refused = append(refused, openItem{Collection: name, Actions: []string{}, Error: fmt.Sprintf(
					"%s is open in %s; close that workspace first (an agent cannot move between runtimes), then open it with --runtime %s",
					name, current, kind)})
				continue
			}
		}
		i, ok := index[kind]
		if !ok {
			i = len(groups)
			index[kind] = i
			groups = append(groups, openRuntimeGroup{kind: kind})
		}
		groups[i].names = append(groups[i].names, name)
	}
	return groups, refused, nil
}

// openRuntimeHolds reports whether kind has a workspace for the collection.
// A runtime that is not installed or not running holds nothing.
func openRuntimeHolds(kind, session, name string) bool {
	host := newTerminalHost(kind, session)
	if host.Available() != nil || !host.Running() {
		return false
	}
	workspaces, err := host.Workspaces()
	if err != nil {
		return false
	}
	for _, workspace := range workspaces {
		if workspace.Label == name {
			return true
		}
	}
	return false
}

// openRunGroup opens names in opt.Multiplexer. It returns the items, how many
// failed, the attach hint and notes for the summary.
func openRunGroup(c *taba.Context, names []string, opt openOptions, cmd *cobra.Command, asJSON *bool) ([]openItem, int, string, []string, error) {
	if host := newTerminalHost(opt.Multiplexer, ""); host.Available() != nil {
		return nil, 0, "", nil, errors.New(host.Kind() + " is not installed")
	}
	opt.Session = openSession(c, opt.Session)
	host := openHostFor(opt)
	running := host.Running()
	budget, low := openPtyReport(host)
	var notes []string
	if low {
		if *asJSON {
			notes = append(notes, budget)
		} else {
			fmt.Fprintln(os.Stderr, "warning: "+budget)
		}
	}
	if opt.Trim {
		items := openTrimItems(c, names, opt, running)
		failures := 0
		for _, item := range items {
			if item.Error != "" {
				failures++
			}
		}
		return items, failures, "", notes, nil
	}
	if !running && !opt.List && !opt.DryRun {
		if err := host.EnsureRunning(); err != nil {
			return nil, 0, "", nil, err
		}
		running = true
	}
	if opt.List && budget != "" && !low && !*asJSON {
		notes = append(notes, "pty budget: "+budget)
	}
	layout := openDesiredLayout(c, opt, running)
	items := make([]openItem, 0, len(names))
	failures := 0
	for i, name := range names {
		item := openCollection(c, name, opt, layout, running, i == len(names)-1)
		if item.Error != "" {
			failures++
			if strings.Contains(item.Error, "openpty") {
				item.Error += "; " + openPtyHint(host)
			}
		}
		items = append(items, item)
	}
	if opt.List && !running && !*asJSON {
		notes = append(notes, fmt.Sprintf("%s session %q: not running", host.Kind(), opt.Session))
		items = nil
	}
	return items, failures, host.AttachHint(), notes, nil
}

// recordOpenedRuntime records the runtime a collection was just opened in.
func recordOpenedRuntime(collection, kind string) error {
	if err := taba.RecordCollectionRuntime(collection, kind); err != nil {
		return fmt.Errorf("opened in %s, but recording that failed: %w", kind, err)
	}
	return nil
}
