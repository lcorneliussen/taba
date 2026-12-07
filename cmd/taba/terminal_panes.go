package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"taba.sh/taba/internal/taba"
)

// catchUpPanes is nil when every collection lives in herdr, which catch-up
// reaches itself. Otherwise it routes each collection to the runtime that
// holds it, so a sweep reaches collections in herdr and Rex side by side.
func catchUpPanes(c *taba.Context) (taba.CatchUpPanes, error) {
	kind, err := machineMultiplexer(c)
	if err != nil {
		return nil, err
	}
	if own, err := openMultiplexer(c); err != nil {
		return nil, err
	} else if own != kind {
		kind = "mixed"
	}
	if kind == "herdr" && !workspaceRecordsOtherRuntime(c, "herdr") {
		return nil, nil
	}
	if kind == "rex" && !workspaceRecordsOtherRuntime(c, "rex") {
		return rexCatchUpPanes{session: openSession(c, "")}, nil
	}
	return &routedCatchUpPanes{c: c, panes: map[string]taba.CatchUpPanes{}}, nil
}

// workspaceRecordsOtherRuntime reports whether a collection in c's workspace
// records a runtime other than kind. A record that cannot be read or names
// an unknown runtime counts as another one, so catch-up routes and reports
// it; a workspace that cannot be listed counts as having none.
func workspaceRecordsOtherRuntime(c *taba.Context, kind string) bool {
	if c == nil || c.Workspace == "" {
		return false
	}
	entries, err := os.ReadDir(c.Workspace)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		recorded, err := taba.CollectionRuntime(filepath.Join(c.Workspace, entry.Name()))
		if err != nil || recorded != "" && recorded != kind {
			return true
		}
	}
	return false
}

// routedCatchUpPanes sends each collection to the runtime that holds it and
// each pane to the runtime that reported it.
type routedCatchUpPanes struct {
	c     *taba.Context
	panes map[string]taba.CatchUpPanes // pane id → runtime that reported it
}

func (r *routedCatchUpPanes) forCollection(collection string) (taba.CatchUpPanes, error) {
	kind, err := collectionMultiplexer(r.c, collection)
	if err != nil {
		return nil, err
	}
	if kind == "rex" {
		return rexCatchUpPanes{session: openSession(r.c, "")}, nil
	}
	target, err := taba.OpenCollection(filepath.Join(r.c.Workspace, collection))
	if err != nil {
		return nil, err
	}
	return taba.HerdrCatchUpPanes(target), nil
}

// InHerdr leaves the status reload of a herdr collection to catch-up's own
// herdr path.
func (r *routedCatchUpPanes) InHerdr(collection string) bool {
	kind, err := collectionMultiplexer(r.c, collection)
	return err == nil && kind == "herdr"
}

func (r *routedCatchUpPanes) forPane(pane string) (taba.CatchUpPanes, error) {
	if panes, ok := r.panes[pane]; ok {
		return panes, nil
	}
	return nil, errors.New("pane " + pane + " was not reported by any runtime")
}

func (r *routedCatchUpPanes) AgentBusy(collection string) (string, error) {
	panes, err := r.forCollection(collection)
	if err != nil {
		return "", err
	}
	return panes.AgentBusy(collection)
}

func (r *routedCatchUpPanes) StatusPane(ctx context.Context, collection string) (string, bool, error) {
	panes, err := r.forCollection(collection)
	if err != nil {
		return "", false, err
	}
	pane, agent, err := panes.StatusPane(ctx, collection)
	if pane != "" {
		r.panes[pane] = panes
	}
	return pane, agent, err
}

func (r *routedCatchUpPanes) Foreground(ctx context.Context, pane string) ([]string, error) {
	panes, err := r.forPane(pane)
	if err != nil {
		return nil, err
	}
	return panes.Foreground(ctx, pane)
}

func (r *routedCatchUpPanes) Interrupt(ctx context.Context, pane string) error {
	panes, err := r.forPane(pane)
	if err != nil {
		return err
	}
	return panes.Interrupt(ctx, pane)
}

func (r *routedCatchUpPanes) Run(ctx context.Context, pane, command string) error {
	panes, err := r.forPane(pane)
	if err != nil {
		return err
	}
	return panes.Run(ctx, pane, command)
}

// collectionAgentBusy checks the collection's own agent in whichever
// multiplexer holds it, without catch-up's initiating-agent exemption.
func collectionAgentBusy(c *taba.Context) (string, error) {
	panes, err := catchUpPanes(c)
	if err != nil {
		return "", err
	}
	if panes == nil {
		return c.AgentBusy()
	}
	return panes.AgentBusy(filepath.Base(c.Collection))
}

func statusProcesses(c *taba.Context) ([]taba.StatusProcess, error) {
	kind, err := openMultiplexer(c)
	if err != nil {
		return nil, err
	}
	if kind == "herdr" {
		return c.StatusProcesses()
	}
	shells, err := (&rexHost{session: openSession(c, "")}).paneShells()
	if err != nil {
		return nil, err
	}
	return c.StatusProcessesIn(shells)
}

// paneShells are the processes Rex started in the collections' panes; none
// without a server.
func (h *rexHost) paneShells() (map[int]bool, error) {
	shells := map[int]bool{}
	workspaces, err := h.Workspaces()
	if rexUnreachable(err) {
		return shells, nil
	}
	if err != nil {
		return nil, err
	}
	for _, workspace := range workspaces {
		err := h.eachLiveBlock(workspace.ID, func(_ rexView, _ rexWindow, block rexBlock) (bool, error) {
			process, err := h.process(block.ID)
			if err == nil && process.Child != nil {
				shells[process.Child.PID] = true
			}
			return false, err
		})
		if err != nil {
			return nil, err
		}
	}
	return shells, nil
}

func (h *rexHost) workspace(collection string) (string, error) {
	workspaces, err := h.Workspaces()
	if err != nil {
		return "", err
	}
	for _, workspace := range workspaces {
		if workspace.Label == collection {
			return workspace.ID, nil
		}
	}
	return "", nil
}

type rexCatchUpPanes struct{ session string }

func (p rexCatchUpPanes) host(ctx context.Context) *rexHost {
	return &rexHost{session: p.session, ctx: ctx}
}

// AgentBusy leaves an agent that reports no state to its owner: only the
// owner can tell whether it is between turns.
func (p rexCatchUpPanes) AgentBusy(collection string) (string, error) {
	h := p.host(context.Background())
	if h.Available() != nil {
		return "", nil
	}
	workspace, err := h.workspace(collection)
	if rexUnreachable(err) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("rex session lookup failed")
	}
	if workspace == "" {
		return "", nil
	}
	busy := ""
	err = h.eachLiveBlock(workspace, func(_ rexView, _ rexWindow, block rexBlock) (bool, error) {
		kind, state, err := h.agentState(block.ID)
		if kind != "" && (state == "working" || state == "blocked" || state == "unknown") {
			busy = state
		}
		return busy != "", err
	})
	if err != nil {
		return "", errors.New("rex agent lookup failed")
	}
	return busy, nil
}

func (p rexCatchUpPanes) StatusPane(ctx context.Context, collection string) (string, bool, error) {
	h := p.host(ctx)
	workspace, err := h.workspace(collection)
	if err != nil {
		return "", false, errors.New("rex session lookup failed; no pane control attempted")
	}
	if workspace == "" {
		return "", false, nil
	}
	pane, agent := "", false
	err = h.eachLiveBlock(workspace, func(_ rexView, _ rexWindow, block rexBlock) (bool, error) {
		if block.Label != "status" {
			return false, nil
		}
		process, err := h.process(block.ID)
		if err != nil {
			return false, err
		}
		pane, agent = block.ID, rexAgentKind(process.Foreground) != ""
		return true, nil
	})
	if err != nil {
		return "", false, errors.New("rex pane lookup failed; no pane control attempted")
	}
	return pane, agent, nil
}

func (p rexCatchUpPanes) Foreground(ctx context.Context, pane string) ([]string, error) {
	return p.host(ctx).Foreground(pane)
}

func (p rexCatchUpPanes) Interrupt(ctx context.Context, pane string) error {
	_, err := p.host(ctx).rex("send-key", "-b", pane, "ctrl+c")
	return err
}

func (p rexCatchUpPanes) Run(ctx context.Context, pane, command string) error {
	return p.host(ctx).Run(pane, command)
}
