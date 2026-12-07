package taba

import (
	"strings"
	"time"
)

// Diagnosis causes: what observation failed or what was observed wrong. They
// are stable codes for JSON consumers; presentation picks its own words.
const (
	// The runner answered but is still starting, so task state is not
	// observable yet. Nothing is known about the task itself.
	DiagnosisRunnerStarting = "runner-starting"
	// The runner has reported starting for longer than its startup grace:
	// a live runner that lost its discovery record looks like this. Task
	// state is unknown; nothing about task ownership or readiness is
	// inferred, from a reachable port or otherwise.
	DiagnosisRunnerDiscovery = "runner-discovery-unavailable"
	// The runner, its binary or the collection's runtime manifest could not
	// be read. Task state is unknown, not stopped.
	DiagnosisRunnerUnavailable = "runner-unavailable"
	// The runner has no record of a planned task.
	DiagnosisTaskMissing = "task-missing"
	// A runtime declaration or tunnel policy was refused.
	DiagnosisDeclaration = "declaration"
	// A live tunnel's provider client cannot serve until someone logs in.
	DiagnosisLogin = "login"
	// A live task's address does not answer now.
	DiagnosisNoAnswer = "no-answer"
	// The task failed or exited.
	DiagnosisFailed = "failed"
	// The task was started, or a started task needs it, but a dependency
	// will not get ready by itself (dekit 0.11); the reason names it.
	DiagnosisBlocked = "blocked"
	// A tunnel's recorded lifecycle needs attention: missing, changed or
	// retained effects.
	DiagnosisTunnelLifecycle = "tunnel-lifecycle"
)

// Diagnosis scopes: where the problem lives, so a shared problem is reported
// once with the tasks it affects.
const (
	DiagnosisScopeRunner        = "runner"
	DiagnosisScopeTask          = "task"
	DiagnosisScopeProvider      = "provider"
	DiagnosisScopeConfiguration = "configuration"
)

// Recommended next steps. Each is a proposal: status never executes them, and
// each keeps the authority its own command or flow requires.
const (
	// Read the runner's state or the task's log; nothing is inferred.
	DiagnosisNextInspect = "inspect"
	// The provider's own scoped login flow.
	DiagnosisNextLogin = "login"
	// Edit the named declaration or policy input.
	DiagnosisNextEdit = "edit"
	// No safe deterministic remedy: an agent investigates the captured
	// target and evidence.
	DiagnosisNextInvestigate = "investigate"
)

// RuntimeDiagnosis is a structured account of a runtime item's problem: the
// cause, where it lives, the full evidence and the narrowest recommended
// step. Items without a problem, and transient states such as a task that is
// starting, carry none; a runner that is starting is a runner-level cause and
// does carry one.
type RuntimeDiagnosis struct {
	Cause string `json:"cause"`
	Scope string `json:"scope"`
	// Detail is the full evidence, as reported: reasons, errors, answer and
	// login detail, lifecycle.
	Detail string `json:"detail,omitempty"`
	Next   string `json:"next,omitempty"`
	// Target is what the recommendation acts on: the collection for a runner
	// problem, the task path, the provider, or the declaring directory.
	Target string `json:"target,omitempty"`
	// Since and LastObserved date a runner discovery problem (RFC 3339):
	// when Taba first saw the runner starting, and when it last recorded
	// the runner running (recorded at most once a minute while unchanged).
	// LastObserved is empty when Taba never recorded it running.
	Since        string `json:"since,omitempty"`
	LastObserved string `json:"last_observed,omitempty"`
}

// RuntimeDiagnose fills in the diagnosis of each item that has a problem, as
// status does; it also serves items read back from recorded output. An item
// that already carries one keeps it: runner-level causes are recorded where
// the runner was read.
func RuntimeDiagnose(items []RuntimeItem) []RuntimeItem {
	for i := range items {
		if items[i].Diagnosis == nil {
			items[i].Diagnosis = runtimeDiagnosis(items[i])
		}
	}
	return items
}

// runtimeEvidence joins an item's diagnostic text, in the order a reader
// needs it, without repeating a value.
func runtimeEvidence(item RuntimeItem) string {
	var parts []string
	answer := ""
	if item.Answering == "no" {
		answer = "not answering now"
		if item.AnswerDetail != "" {
			answer += ": " + item.AnswerDetail
		}
	}
	for _, part := range []string{item.Reason, item.Error, answer, item.Login, item.Lifecycle} {
		if part != "" && !strings.Contains(strings.Join(parts, "\n"), part) {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "; ")
}

func runtimeDiagnosis(item RuntimeItem) *RuntimeDiagnosis {
	d := &RuntimeDiagnosis{Detail: runtimeEvidence(item), Scope: DiagnosisScopeTask, Target: item.Path}
	live := item.State == "ready" || item.State == "running"
	switch {
	case item.runnerStarting && item.runnerDiscovery.Lost:
		d.Cause, d.Scope, d.Next, d.Target = DiagnosisRunnerDiscovery, DiagnosisScopeRunner, DiagnosisNextInspect, item.Collection
		d.Since = item.runnerDiscovery.StartingSince.Format(time.RFC3339)
		if !item.runnerDiscovery.LastRunningAt.IsZero() {
			d.LastObserved = item.runnerDiscovery.LastRunningAt.Format(time.RFC3339)
		}
	case item.runnerStarting:
		d.Cause, d.Scope, d.Next, d.Target = DiagnosisRunnerStarting, DiagnosisScopeRunner, DiagnosisNextInspect, item.Collection
	case item.Kind == "configuration" && item.Error != "":
		d.Cause, d.Scope, d.Next, d.Target = DiagnosisDeclaration, DiagnosisScopeConfiguration, DiagnosisNextEdit, item.Dir
		if item.Source != "" {
			d.Target = item.Source
		}
	case item.State == "unknown" && item.Error != "":
		d.Cause, d.Scope, d.Next, d.Target = DiagnosisRunnerUnavailable, DiagnosisScopeRunner, DiagnosisNextInspect, item.Collection
	case item.State == "missing":
		d.Cause, d.Next = DiagnosisTaskMissing, DiagnosisNextInspect
	case item.State == "blocked":
		// Before lifecycle: a blocked tunnel is not running for a reason
		// that names its dependency.
		d.Cause, d.Next = DiagnosisBlocked, DiagnosisNextInspect
	case item.Lifecycle != "" && item.Lifecycle != "disabled":
		// A tunnel whose lifecycle diverged has no safe deterministic fix.
		d.Cause, d.Next = DiagnosisTunnelLifecycle, DiagnosisNextInvestigate
		if item.State == "pending" {
			// A recorded operation awaits reconciliation: inspect it, do
			// not repeat it.
			d.Next = DiagnosisNextInspect
		}
	case live && item.Login != "":
		d.Cause, d.Scope, d.Next = DiagnosisLogin, DiagnosisScopeProvider, DiagnosisNextLogin
		if item.Provider != "" {
			d.Target = item.Provider
		}
	case live && item.Answering == "no":
		d.Cause, d.Next = DiagnosisNoAnswer, DiagnosisNextInspect
	case item.State == "failed" || item.State == "exited" && (item.ExitCode == nil || *item.ExitCode != 0 || item.Signal != nil):
		d.Cause, d.Next = DiagnosisFailed, DiagnosisNextInvestigate
	default:
		return nil
	}
	return d
}
