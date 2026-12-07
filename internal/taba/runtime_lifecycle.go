package taba

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/retry"
	"time"
)

func runtimeDependencies(m *runtimeManifest, selected []runtimeTask) []runtimeTask {
	byPath := map[string]runtimeTask{}
	seen := map[string]bool{}
	result := []runtimeTask{}
	for _, task := range m.Tasks {
		byPath[task.Path] = task
	}
	var visit func(runtimeTask)
	visit = func(task runtimeTask) {
		if seen[task.Path] {
			return
		}
		seen[task.Path] = true
		for _, dep := range task.Deps {
			visit(byPath[dep])
		}
		result = append(result, task)
	}
	for _, task := range selected {
		visit(task)
	}
	return result
}

// Every client takes the legacy lock, whichever namespace holds the runtime.
func (c *Context) withRuntimeLock(fn func() error) error {
	path := filepath.Join(c.Collection, ".wtc-runtime.lock")
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("runtime lock must be a regular file")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	err = retry.Poll(context.Background(), retry.Policy{Every: 50 * time.Millisecond, Within: 10 * time.Second}, flockAttempt(int(f.Fd())))
	if errors.Is(err, retry.ErrExhausted) {
		err = unix.EWOULDBLOCK
	}
	if err != nil {
		return fmt.Errorf("runtime is busy: %w", err)
	}
	defer unix.Flock(int(f.Fd()), unix.LOCK_UN)
	return fn()
}

// runtimeDiagnostics keeps the start of stderr and discards the rest, so a
// noisy but successful call is never reported as failed.
type runtimeDiagnostics struct {
	data  []byte
	limit int
}

func (d *runtimeDiagnostics) Write(p []byte) (int, error) {
	if room := d.limit - len(d.data); room > 0 {
		d.data = append(d.data, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (d *runtimeDiagnostics) String() string { return string(d.data) }

func runtimeCommand(m *runtimeManifest, sourceEnv bool, args ...string) ([]byte, error) {
	return runtimeCommandContext(context.Background(), m, sourceEnv, args...)
}

func runtimeCommandContext(parent context.Context, m *runtimeManifest, sourceEnv bool, args ...string) ([]byte, error) {
	if err := parent.Err(); err != nil {
		return nil, fmt.Errorf("dekit %s: %w", strings.Join(args, " "), err)
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	argv := append([]string{"-C", m.Root, "--json"}, args...)
	receiver, err := OpenCollectionContext(ctx, filepath.Dir(filepath.Dir(m.Root)))
	if err != nil {
		return nil, err
	}
	var cmd *exec.Cmd
	if sourceEnv {
		cmd, err = receiver.ReceivingCommand(m.Binary, argv...)
		if err != nil {
			return nil, err
		}
		// Attach cancellation without changing the validated argv/environment.
		args, env := cmd.Args, cmd.Env
		cmd = exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Env = env
	} else {
		cmd = exec.CommandContext(ctx, m.Binary, argv...)
		cmd.Env, err = receiver.ReceivingEnvironment(os.Environ())
		if err != nil {
			return nil, err
		}
	}
	cmd.Dir = m.Root
	cmd.WaitDelay = 200 * time.Millisecond
	var stdout statusLimitedBuffer
	stdout.limit = 1 << 20
	stderr := runtimeDiagnostics{limit: 4096}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if parent.Err() != nil {
			err = parent.Err()
		}
		return nil, fmt.Errorf("dekit %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func runtimeRunnerState(m *runtimeManifest) (string, error) {
	return runtimeRunnerStateContext(context.Background(), m)
}

func runtimeRunnerStateContext(ctx context.Context, m *runtimeManifest) (string, error) {
	state, _, err := runtimeRunnerObservedContext(ctx, m)
	return state, err
}

// runtimeRunnerObservedContext reads the runner's state and records it, so a
// runner that keeps reporting starting can be told apart from one that has
// just started. Every runner read of the collection's own manifest records;
// a workspace sweep's read-only view (observeOnly) reads the observation
// without recording one. Not every start is preceded by a read (a targeted
// up with unchanged configuration is not), so a fresh runner can briefly
// continue an old starting run; the readiness wait after up or restart (when
// the wait is not zero) reads the runner until it is running, which ends that
// run.
func runtimeRunnerObservedContext(ctx context.Context, m *runtimeManifest) (string, runtimeRunnerObservation, error) {
	data, err := runtimeCommandContext(ctx, m, false, "runner", "status")
	if err != nil {
		return "", runtimeRunnerObservation{}, err
	}
	var state struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return "", runtimeRunnerObservation{}, err
	}
	if state.Status == "" {
		return "", runtimeRunnerObservation{}, fmt.Errorf("dekit returned no runner state")
	}
	// The runner's pid and start time are history for a later report; a
	// reply whose facts do not decode still has its state.
	var report runtimeRunnerReport
	if json.Unmarshal(data, &report) != nil {
		report = runtimeRunnerReport{}
	}
	report.Status = state.Status
	return state.Status, runtimeObserveRunner(m, report), nil
}

func (c *Context) runtimeHooks(m *runtimeManifest, tasks []runtimeTask, hook string) error {
	seen := map[string]bool{}
	for _, task := range tasks {
		if task.Dir == "" {
			return fmt.Errorf("invalid runtime hook owner")
		}
		if seen[task.Dir] {
			continue
		}
		seen[task.Dir] = true
		worktree := filepath.Join(c.Collection, task.Dir)
		path := filepath.Join(worktree, ".harness", "runtime-"+hook+".sh")
		if err := runtimeRegular(path); os.IsNotExist(err) {
			if hook == "teardown" {
				for _, resource := range m.Resources {
					if resource.Dir == task.Dir {
						return fmt.Errorf("%s: resource teardown hook is missing", task.Dir)
					}
				}
			}
			continue
		} else if err != nil {
			return err
		}
		// Record ownership before a provision attempt, including partial failure.
		resourceIndex := -1
		for i := range m.Resources {
			if m.Resources[i].Dir == task.Dir {
				resourceIndex = i
				break
			}
		}
		if hook == "teardown" && resourceIndex < 0 {
			// Nothing provisioned here, so nothing of this collection's to destroy.
			continue
		}
		if hook == "provision" {
			teardown := filepath.Join(worktree, ".harness", "runtime-teardown.sh")
			if err := runtimeRegular(teardown); err != nil {
				return fmt.Errorf("%s: provision requires a teardown hook: %w", task.Dir, err)
			}
			info, err := os.Stat(teardown)
			if err != nil {
				return err
			}
			if info.Mode()&0111 == 0 {
				return fmt.Errorf("runtime teardown hook must be executable: %s", teardown)
			}
			if resourceIndex < 0 {
				m.Resources = append(m.Resources, runtimeResource{Dir: task.Dir, Repo: task.Repo})
				resourceIndex = len(m.Resources) - 1
			}
			m.Resources[resourceIndex].State = "provision-attempted"
			if err := runtimeSaveManifest(m); err != nil {
				return err
			}
		}
		info, _ := os.Stat(path)
		if info.Mode()&0111 == 0 {
			return fmt.Errorf("runtime hook must be executable: %s", path)
		}
		if hook == "teardown" {
			// Say what is about to be destroyed, when the repo declares it.
			var names []string
			for _, d := range m.Declared {
				if d.Dir == task.Dir {
					name := d.Name
					if d.Type != "" {
						name += " (" + d.Type + ")"
					}
					names = append(names, name)
				}
			}
			if len(names) > 0 {
				fmt.Fprintf(os.Stderr, "%s: tearing down %s\n", task.Dir, strings.Join(names, ", "))
			}
		}
		cmd, err := c.ReceivingCommand(path)
		if err != nil {
			return err
		}
		cmd.Dir = worktree
		logPath := filepath.Join(m.Root, "hook-logs", task.Dir, hook+".log")
		if err := runtimeSafeParents(m.Root, logPath); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(logPath), 0700); err != nil {
			return err
		}
		log, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY|unix.O_NOFOLLOW, 0600)
		if err != nil {
			return err
		}
		cmd.Stdout, cmd.Stderr = io.MultiWriter(os.Stderr, log), io.MultiWriter(os.Stderr, log)
		runErr := cmd.Run()
		log.Close()
		if resourceIndex >= 0 {
			if hook == "provision" {
				if runErr == nil {
					m.Resources[resourceIndex].State = "provision-hook-completed"
				}
			} else if runErr == nil {
				m.Resources = append(m.Resources[:resourceIndex], m.Resources[resourceIndex+1:]...)
			} else {
				m.Resources[resourceIndex].State = "teardown-failed"
			}
			if err := runtimeSaveManifest(m); err != nil {
				return err
			}
		}
		if runErr != nil {
			err := runErr
			return fmt.Errorf("%s runtime %s failed: %w", task.Dir, hook, err)
		}
	}
	return nil
}

// runtimeGroupTasks picks a group's processes and private autostart defaults.
// Explicit choices are restored separately after provider checks.
func runtimeGroupTasks(selector string, tasks []runtimeTask, starting bool) ([]runtimeTask, error) {
	var picked []runtimeTask
	for _, task := range tasks {
		if task.Kind != "endpoint" {
			picked = append(picked, task)
			continue
		}
		if task.TunnelIntent != "" {
			continue
		}
		switch task.Exposure {
		case ExposureTailnet, ExposureAccount, ExposureProtected:
			if starting && task.Autostart {
				picked = append(picked, task)
			}
		}
	}
	if len(picked) == 0 {
		group := strings.TrimSuffix(selector, "/**")
		return nil, fmt.Errorf(branding.Text("%s has only tunnels; open one with {{command}} svc tunnel"), group)
	}
	return picked, nil
}

func (c *Context) RuntimeAction(action, target string, wait time.Duration) (RuntimeResult, error) {
	return c.managedRuntimeAction(action, target, wait)
}

func (c *Context) runtimeAction(action, target string, wait time.Duration, choice *runtimeTunnelIntent) (RuntimeResult, error) {
	defer c.signalServicesChanged()
	result := RuntimeResult{Root: c.runtimeRoot(), Action: action, Items: []RuntimeItem{}}
	err := c.withRuntimeLock(func() error {
		m, err := c.runtimeManifest()
		if err != nil {
			return err
		}
		if action == "up" || action == "provision" || action == "restart" || m == nil && choice != nil {
			m, err = c.renderRuntime()
			if err != nil {
				return err
			}
		}
		if m == nil {
			return errors.New(branding.Text("runtime is not configured; run {{command}} up"))
		}
		if action != "down" {
			if err := runtimeOutputPathsSafe(m); err != nil {
				return err
			}
		}
		if choice != nil && !choice.On && !slices.ContainsFunc(m.Tasks, func(t runtimeTask) bool { return t.Path == target }) {
			// A declaration added since the last render has no running task
			// to stop. Persist off before rendering so it cannot autostart.
			if m.TunnelIntents == nil {
				m.TunnelIntents = map[string]runtimeTunnelIntent{}
			}
			m.TunnelIntents[target] = *choice
			if err := runtimeSaveManifest(m); err != nil {
				return err
			}
			m, err = c.renderRuntime()
			if err != nil {
				return err
			}
		}
		selector, tasks, err := runtimeSelect(m, target)
		if err != nil {
			return err
		}
		// Named managed hosts are controlled only by their persisted lifecycle.
		// Native application selectors cannot restart them behind the journal.
		tasks = slices.DeleteFunc(slices.Clone(tasks), func(t runtimeTask) bool { return t.ManagedTunnel })

		if choice != nil {
			if len(tasks) != 1 || tasks[0].Kind != "endpoint" || choice.On && tasks[0].Definition != choice.Definition {
				return fmt.Errorf("tunnel declaration changed; choose the tunnel again")
			}
			if m.TunnelIntents == nil {
				m.TunnelIntents = map[string]runtimeTunnelIntent{}
			}
			m.TunnelIntents[tasks[0].Path] = *choice
			for i := range m.Tasks {
				if m.Tasks[i].Path == tasks[0].Path {
					m.Tasks[i].TunnelIntent = "off"
					if choice.On {
						m.Tasks[i].TunnelIntent = "on"
					}
				}
			}
			if err := runtimeSaveManifest(m); err != nil {
				return err
			}
			if choice.On {
				m, err = c.renderRuntime()
				if err != nil {
					return err
				}
				selector, tasks, err = runtimeSelect(m, target)
				if err != nil {
					return err
				}
			}
		}
		if choice == nil && (action == "up" || action == "restart") && len(tasks) == 1 && (tasks[0].TunnelIntent == "off" || tasks[0].TunnelIntent == "stale") {
			return fmt.Errorf(branding.Text("%s: choose the tunnel again with {{command}} svc tunnel"), tasks[0].Path)
		}
		if action == "up" || action == "restart" {
			for _, task := range tasks {
				if selector != "" && task.TunnelIntent == "on" {
					if missing := runtimeLoginCheck(task.Provider); missing != "" {
						return fmt.Errorf("%s: %s", task.Path, missing)
					}
				}
			}
		}
		grouped := strings.HasSuffix(selector, "/**")
		// Restore choices for the services selected by this action. Untargeted
		// restart retains its existing rule of restarting only live services.
		live := map[string]bool{}
		if action == "up" && target == "" {
			for _, item := range c.runtimeStatus(m) {
				if item.State == "ready" || item.State == "running" || item.State == "starting" || item.State == "waiting" {
					live[item.Path] = true
				}
			}
		}
		selectedGroups := map[string]bool{}
		for _, task := range tasks {
			if task.Kind != "endpoint" && (target != "" || action != "up" || task.Autostart || live[task.Path]) {
				selectedGroups[task.Group] = true
			}
		}
		var restored []runtimeTask
		restore := func() error {
			for _, task := range m.Tasks {
				if task.Kind != "endpoint" || task.TunnelIntent != "on" || !selectedGroups[task.Group] {
					continue
				}
				if action == "restart" && target == "" {
					active := false
					for _, service := range m.Tasks {
						if service.Group == task.Group && service.Kind != "endpoint" && live[service.Path] {
							active = true
						}
					}
					if !active {
						continue
					}
				}
				if missing := runtimeLoginCheck(task.Provider); missing != "" {
					return fmt.Errorf("%s: %s", task.Path, missing)
				}
				if _, err := runtimeCommand(m, true, "start", task.Path); err != nil {
					return err
				}
				restored = append(restored, task)
			}
			return nil
		}
		switch action {
		case "up", "provision":
			if err := c.runtimeHooks(m, runtimeDependencies(m, tasks), "provision"); err != nil {
				return err
			}
			if action == "provision" {
				return nil
			}
			if grouped {
				if tasks, err = runtimeGroupTasks(selector, tasks, true); err != nil {
					return err
				}
				for _, task := range tasks {
					if _, err := runtimeCommand(m, true, "start", task.Path); err != nil {
						return err
					}
				}
				break
			}
			args := []string{"up"}
			if selector != "" {
				args = []string{"start", selector}
			}
			if _, err := runtimeCommand(m, true, args...); err != nil {
				return err
			}
		case "down":
			state, err := runtimeRunnerState(m)
			if err != nil {
				return err
			}
			if state == "absent" {
				if choice != nil {
					_, err := c.renderRuntime()
					return err
				}
				return nil
			}
			args := []string{"down"}
			if selector != "" {
				args = []string{"veto", selector}
			}
			if _, err := runtimeCommand(m, false, args...); err != nil {
				return err
			}
		case "restart":
			state, err := runtimeRunnerState(m)
			if err != nil {
				return err
			}
			if state != "running" {
				return fmt.Errorf(branding.Text("runner is %s; run {{command}} up first"), state)
			}
			for _, item := range c.runtimeStatus(m) {
				if item.State == "ready" || item.State == "running" || item.State == "starting" {
					live[item.Path] = true
				}
			}
			if selector == "" {
				// Restart what runs, never a stopped tunnel or a service left
				// off. A running dependent restarts with its dependency.
				var running []runtimeTask
				for _, task := range tasks {
					if !live[task.Path] || slices.ContainsFunc(task.Deps, func(dep string) bool { return live[dep] }) {
						continue
					}
					running = append(running, task)
				}
				if len(running) == 0 {
					return errors.New(branding.Text("nothing is running; start services with {{command}} up"))
				}
				tasks = running
				for _, task := range tasks {
					if _, err := runtimeCommand(m, false, "restart", task.Path); err != nil {
						return err
					}
				}
				break
			}
			if grouped {
				if tasks, err = runtimeGroupTasks(selector, tasks, false); err != nil {
					return err
				}
				for _, task := range tasks {
					if _, err := runtimeCommand(m, false, "restart", task.Path); err != nil {
						return err
					}
				}
				break
			}
			if _, err := runtimeCommand(m, false, "restart", selector); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unknown runtime action %q", action)
		}
		if action == "up" || action == "restart" {
			if err := restore(); err != nil {
				return err
			}
			tasks = append(tasks, restored...)
		}
		if action == "down" && target == "" {
			if err := runtimeWaitAbsent(m); err != nil {
				return err
			}
		}
		if action == "down" && target != "" {
			stopped := map[string]bool{}
			for _, task := range tasks {
				stopped[task.Path] = true
			}
			for changed := true; changed; {
				changed = false
				for _, task := range m.Tasks {
					for _, dep := range task.Deps {
						if stopped[dep] && !stopped[task.Path] {
							stopped[task.Path] = true
							changed = true
						}
					}
				}
			}
			if err := c.runtimeWaitStopped(m, stopped); err != nil {
				return err
			}
		}
		if choice != nil && !choice.On {
			// Confirm this endpoint stopped before applying configuration. A
			// different provider's failed stop must not prevent this one.
			if _, err := c.renderRuntime(); err != nil {
				return err
			}
		}
		if wait > 0 && (action == "up" || action == "restart") {
			wanted := map[string]bool{}
			for _, task := range tasks {
				if target == "" && task.TunnelIntent != "" && !slices.ContainsFunc(restored, func(t runtimeTask) bool { return t.Path == task.Path }) {
					continue
				}
				if target != "" || task.Autostart || task.TunnelIntent == "on" || action == "restart" {
					wanted[task.Path] = true
				}
			}
			// dekit restarts running dependents with their dependency, such as a
			// tunnel with its service; wait for those too.
			for changed := action == "restart"; changed; {
				changed = false
				for _, task := range m.Tasks {
					for _, dep := range task.Deps {
						if wanted[dep] && live[task.Path] && !wanted[task.Path] {
							wanted[task.Path], changed = true, true
						}
					}
				}
			}
			deadline := time.Now().Add(wait)
			reachable := map[string]bool{}
			var pending string
			err := retry.Poll(context.Background(), retry.Policy{Every: 100 * time.Millisecond, Within: wait}, func(context.Context) (bool, error) {
				items := c.runtimeStatusOnly()
				ready := true
				pending = ""
				observed := map[string]bool{}
				for _, item := range items {
					if !wanted[item.Path] {
						continue
					}
					observed[item.Path] = true
					switch item.State {
					case "ready", "done":
						// A tunnel can announce its URL before it serves through it.
						for _, task := range m.Tasks {
							if task.Path == item.Path && task.URLLog != "" && !reachable[item.Path] {
								if reachable[item.Path] = item.URL != "" && runtimeURLReachable(item.URL, time.Until(deadline)); !reachable[item.Path] {
									ready, pending = false, item.Path+": endpoint URL not reachable yet"
								}
							}
						}
					case "running":
						for _, task := range m.Tasks {
							if task.Path == item.Path && (task.Ready || task.Kind == "job") {
								ready = false
							}
						}
					case "exited", "unknown", "missing", "failed", "absent", "blocked":
						// A blocked task waits on a dependency that will not
						// get ready by itself: waiting longer cannot help.
						return false, fmt.Errorf("%s: %s %s %s", item.Path, item.State, item.Reason, item.Error)
					default:
						ready = false
					}
				}
				for path := range wanted {
					if !observed[path] {
						return false, fmt.Errorf("%s: runtime state unavailable", path)
					}
				}
				return ready, nil
			})
			if errors.Is(err, retry.ErrExhausted) && pending != "" {
				return fmt.Errorf(branding.Text("%s after %s; inspect {{command}} status and {{command}} logs"), pending, wait)
			}
			if errors.Is(err, retry.ErrExhausted) {
				return fmt.Errorf(branding.Text("runtime readiness timed out after %s; inspect {{command}} status and {{command}} logs"), wait)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	result.Items = c.RuntimeStatus()
	if err != nil && (action == "up" || action == "restart") {
		if m, mErr := c.runtimeManifest(); mErr == nil && m != nil {
			for _, item := range result.Items {
				named := strings.Contains(err.Error(), item.Path+":")
				named = named || item.runnerStarting && strings.Contains(err.Error(), "timed out")
				switch item.State {
				case "exited", "failed":
					named = true
				case "starting", "running":
					// Still compiling or waiting for its probe when time ran out.
					named = named || strings.Contains(err.Error(), "timed out")
				}
				if !named {
					continue
				}
				for _, task := range m.Tasks {
					if task.Path == item.Path && runtimeSafeParents(m.Root, task.Log) == nil {
						if tail := runtimeLogTail(task.Log, 40); tail != "" {
							result.Logs = append(result.Logs, RuntimeLogTail{Path: task.Path, File: task.Log, Tail: tail})
						}
					}
				}
			}
		}
	}
	return result, err
}

// runtimeURLReachable reports whether an endpoint answers through its URL. Any
// response short of a gateway error counts; the page itself is the project's.
// One attempt never outlasts the caller's remaining wait by much.
func runtimeURLReachable(url string, budget time.Duration) bool {
	client := http.Client{Timeout: max(100*time.Millisecond, min(2*time.Second, budget)), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(url)
	if err != nil {
		return false
	}
	response.Body.Close()
	return response.StatusCode < 500
}

// RetireRuntime uses the target's manifest even if runtime opt-in was removed.
// An unconfirmed shutdown or failed teardown keeps the worktrees and record.
func (c *Context) RetireRuntime() (resultErr error) {
	// A successful collection retirement has already disposed its journaled
	// obligations and removed this directory. Repeated cleanup is a no-op,
	// not permission to recreate it or to infer remote absence. An existing
	// collection still reads the journal even when its manifest is missing.
	info, pathErr := os.Lstat(c.Collection)
	if os.IsNotExist(pathErr) {
		return nil
	}
	if pathErr != nil {
		return pathErr
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("runtime cleanup requires the actual collection directory")
	}
	if err := c.runtimeConflict(); err != nil {
		return err
	}
	state, err := c.readTunnelJournal()
	if err != nil {
		return err
	}
	manifest, err := c.runtimeManifest()
	if err != nil {
		return err
	}
	if manifest == nil && state.Policy == nil && len(state.Entries) == 0 && !state.Retiring {
		// Nothing was enlisted. Do not create a journal/root just to retire it.
		return nil
	}
	defer c.signalServicesChanged()
	attempt, err := c.beginTunnelRetirement(context.Background())
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, c.endTunnelRetirement(context.Background(), attempt, true)) }()
	if err := c.cleanupManagedTunnels(context.Background()); err != nil {
		return err
	}
	return c.withRuntimeLock(c.retireRuntime)
}

func (c *Context) retireRuntime() error {
	if err := c.refuseTunnelObligations(); err != nil {
		return err
	}
	m, err := c.runtimeManifest()
	if err != nil {
		return err
	}
	if m == nil {
		return nil
	}
	state, err := runtimeRunnerState(m)
	if err != nil {
		return err
	}
	_, stopErr := runtimeCommand(m, false, "runner", "stop")
	if stopErr != nil && !(state == "absent" && strings.Contains(stopErr.Error(), "Runner is not running.")) {
		return stopErr
	}
	if err := runtimeWaitAbsent(m); err != nil {
		return err
	}
	tasks := append([]runtimeTask(nil), m.Tasks...)
	for _, resource := range m.Resources {
		tasks = append(tasks, runtimeTask{RuntimeItem: RuntimeItem{Dir: resource.Dir, Repo: resource.Repo}})
	}
	return c.runtimeHooks(m, tasks, "teardown")
}

func runtimeWaitAbsent(m *runtimeManifest) error {
	var state string
	err := retry.Poll(context.Background(), retry.Policy{Every: 100 * time.Millisecond, Within: 30 * time.Second}, func(context.Context) (bool, error) {
		var err error
		state, err = runtimeRunnerState(m)
		return state == "absent", err
	})
	if errors.Is(err, retry.ErrExhausted) {
		return fmt.Errorf("runtime shutdown not confirmed: %s", state)
	}
	return err
}

// runtimeWaitStopped confirms veto completion before config changes can
// replace a tunnel command or restart one of its dependencies.
func (c *Context) runtimeWaitStopped(m *runtimeManifest, stopped map[string]bool) error {
	err := retry.Poll(context.Background(), retry.Policy{Every: 100 * time.Millisecond, Within: 30 * time.Second}, func(context.Context) (bool, error) {
		complete := true
		for _, item := range c.runtimeStatus(m) {
			if !stopped[item.Path] {
				continue
			}
			switch item.State {
			case "idle", "exited", "done", "absent", "blocked":
			case "unknown", "missing":
				return false, fmt.Errorf("%s: shutdown not confirmed: %s", item.Path, item.State)
			default:
				complete = false
			}
		}
		return complete, nil
	})
	if errors.Is(err, retry.ErrExhausted) {
		return fmt.Errorf("target runtime shutdown not confirmed")
	}
	return err
}
