package output

import (
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// Event is something that a command reports while it works. An event is a
// plain value: it states what happened and nothing about how it is shown.
// The command gives its events to a Run, which shows them as progress on
// standard error, records them in the operation log and keeps what the
// final summary needs.
//
// An event carries no time and no duration. The Run takes both from its
// clock when the event arrives, so every elapsed time is measured on the
// operator machine.
//
// Every event is recorded in the operation log and so in the local log
// file. What must not reach a log file is therefore no event: a secret
// value, a log line that the command "logs" retrieved, and the output of
// a command run with "exec", "run", "server exec" or "server shell".
type Event interface {
	event()
}

// Phase names a lifecycle phase of a command.
type Phase string

// The phases of a deployment, in their order. Another command names the
// phases of its own lifecycle.
const (
	PhaseValidate  Phase = "validate"
	PhaseBuild     Phase = "build"
	PhaseCheck     Phase = "check"
	PhasePublish   Phase = "publish"
	PhaseLock      Phase = "lock"
	PhasePreflight Phase = "preflight"
	PhasePrepare   Phase = "prepare"
	PhaseRollout   Phase = "rollout"
	PhaseFinalise  Phase = "finalise"
)

// Step names a step on a server or on the operator machine. The step
// names form an open enumeration: names are added in any release.
type Step string

// The step names that the operation log lists.
const (
	StepConnect         Step = "connect"
	StepTakeLock        Step = "take_lock"
	StepReleaseLock     Step = "release_lock"
	StepCheckServer     Step = "check_server"
	StepPullImage       Step = "pull_image"
	StepCreateNetwork   Step = "create_network"
	StepCreateVolume    Step = "create_volume"
	StepCreateContainer Step = "create_container"
	StepStartContainer  Step = "start_container"
	StepWaitReady       Step = "wait_ready"
	StepRunTask         Step = "run_task"
	StepApplyRoute      Step = "apply_route"
	StepRemoveRoute     Step = "remove_route"
	StepDrain           Step = "drain"
	StepStopContainer   Step = "stop_container"
	StepRemoveContainer Step = "remove_container"
	StepRemoveImage     Step = "remove_image"
	StepRemoveVolume    Step = "remove_volume"
	StepWriteRecord     Step = "write_record"
	StepRunHook         Step = "run_hook"
	// StepBuildImage is the build of an image on the operator machine
	// (docs/spec/03-build-and-images.md, IMG-023). Its output is the
	// output of the build.
	StepBuildImage Step = "build_image"
	// StepWaitCertificate is the wait for the certificates of host names
	// of the TLS mode auto (docs/spec/07-tls-and-request-handling.md,
	// TLS-005).
	StepWaitCertificate Step = "wait_certificate"
)

// Place names where an event belongs: the phase, and the server and the
// service where they apply. An empty field means that the event concerns
// no single phase, server or service.
type Place struct {
	Phase   Phase
	Server  string
	Service string
}

// State is how a phase, a step or a hook entry ended. The zero value is
// StateNotKnown, so that an end without a stated result is never shown as
// done.
type State int

// The states of an end.
const (
	// StateNotKnown is the state of a step whose result was not received,
	// for example because the connection was lost.
	StateNotKnown State = iota
	// StateDone is the state of a phase or step whose result was verified. A
	// command reports it only after the verification.
	StateDone
	// StateFailed is the state of a phase or step that failed.
	StateFailed
	// StateSkipped is the state of a phase that did not run.
	StateSkipped
)

// word returns the status word of the state.
func (s State) word() Word {
	switch s {
	case StateDone:
		return WordDone
	case StateFailed:
		return WordFailed
	case StateSkipped:
		return WordSkipped
	default:
		return WordUnknown
	}
}

// String returns the status word of the state.
func (s State) String() string {
	return s.word().String()
}

// ServerOutcome is the outcome of a targeted server. The outcomes form a
// closed enumeration.
type ServerOutcome string

// The outcomes of a server.
const (
	// ServerSucceeded: every selected service was brought to the release.
	ServerSucceeded ServerOutcome = "succeeded"
	// ServerUnchanged: the plan held no change.
	ServerUnchanged ServerOutcome = "unchanged"
	// ServerFailed: a service failed before any service was made current
	// with the release.
	ServerFailed ServerOutcome = "failed"
	// ServerPartial: a service failed after one or more services were
	// made current, or a service is left being replaced.
	ServerPartial ServerOutcome = "partial"
	// ServerNotStarted: the run ended before it handled a service of the
	// server.
	ServerNotStarted ServerOutcome = "not_started"
	// ServerUnknown: the connection or the lock was lost after the first
	// change.
	ServerUnknown ServerOutcome = Unknown
)

// ServiceOutcome is the outcome of a service on a server. The outcomes
// form a closed enumeration.
type ServiceOutcome string

// The outcomes of a service.
const (
	// ServiceDone: the action of the plan was carried out.
	ServiceDone ServiceOutcome = "done"
	// ServiceFailed: the action failed.
	ServiceFailed ServiceOutcome = "failed"
	// ServiceNotStarted: the run ended before the service was handled.
	ServiceNotStarted ServiceOutcome = "not_started"
	// ServiceStopped: the service is stopped on purpose.
	ServiceStopped ServiceOutcome = "stopped"
	// ServiceUnknown: the connection or the lock was lost while the
	// service was handled, so its state is not known. A release record
	// holds no such result.
	ServiceUnknown ServiceOutcome = Unknown
)

// StateAfter states what is being served after a command, compared with
// before.
type StateAfter string

// The values of StateAfter.
const (
	// AfterUnchanged: no service was made current and none passed its
	// point of no return.
	AfterUnchanged StateAfter = "unchanged"
	// AfterChanged: every change of the plan was made.
	AfterChanged StateAfter = "changed"
	// AfterPartial: some changes of the plan were made.
	AfterPartial StateAfter = "partial"
	// AfterUnknown: it could not be established.
	AfterUnknown StateAfter = Unknown
)

// Answer is the answer to a confirmation as the operation log records it.
type Answer string

// The answers to a confirmation.
const (
	// AnswerYes: the person confirmed.
	AnswerYes Answer = "yes"
	// AnswerNo: the person declined, also by an empty answer or by the
	// end of the input.
	AnswerNo Answer = "no"
	// AnswerPreset: the option that answers the question in advance was
	// given, so no question was asked.
	AnswerPreset Answer = "preset"
	// AnswerAbsent: the invocation is not interactive and the option was
	// not given, so no question could be asked.
	AnswerAbsent Answer = "absent"
)

// OperationStarted reports the targets of the command. It is given once,
// after the targets are known.
type OperationStarted struct {
	// Servers holds the targeted servers in inventory order. The final
	// summary has one row for each.
	Servers []string
	// Services holds the selected services in configuration order.
	Services []string
	// Release and Version are those acted on, where applicable.
	Release string
	Version string
}

// ReleaseDecided reports the release that the command acts on, for a
// command that decides it after its targets are known: a deployment
// decides under its lock whether it creates a release or continues one.
// Every later event of the operation log names the release, and so does
// the final summary.
type ReleaseDecided struct {
	Release string
}

// PhaseStarted reports the start of a lifecycle phase.
type PhaseStarted struct {
	Phase Phase
}

// PhaseFinished reports the end of a lifecycle phase. A phase that did
// not run is reported with the state StateSkipped and without a start.
type PhaseFinished struct {
	Phase Phase
	State State
}

// ServerStarted reports the start of the work on a server.
type ServerStarted struct {
	Place
	// Batch is the number of the batch of the server, from 1, and Batches
	// the number of batches. Both are 0 for a server that belongs to no
	// batch.
	Batch   int
	Batches int
}

// ServerFinished reports the outcome of a server. It is given once for
// every targeted server, also for one on which no work started.
type ServerFinished struct {
	Place
	Outcome ServerOutcome
	// Release is the current release of the server after the command,
	// and Before the one before it. An empty text means that the release
	// is not known.
	Release string
	Before  string
	// Detail names, for a failed or partial server, the service and the
	// cause, and for a partial one which services run which release.
	Detail string
}

// ServiceStarted reports the start of the work on a service of a server.
type ServiceStarted struct {
	Place
}

// ServiceFinished reports the outcome of a service of a server.
type ServiceFinished struct {
	Place
	Outcome ServiceOutcome
}

// StatefulFinished reports a stateful service that the command created,
// created again from its record or was asked to update. It is given also
// when a later step failed.
type StatefulFinished struct {
	Place
	// Outcome is the outcome in the words of the owning document, such
	// as "created" or "updated".
	Outcome string
}

// StepStarted reports the start of a step. A step is identified by its
// place and its name: one step of a name runs in one place at a time.
type StepStarted struct {
	Place
	Step Step
	// Waits names what the step waits for, such as "readiness", for a
	// step that is a wait. Limit is the timeout that bounds the wait; 0
	// means that no limit applies.
	Waits string
	Limit time.Duration
}

// StepProgress reports progress of a running step in units that the
// component that does the work reported. It never holds an estimate.
type StepProgress struct {
	Place
	Step Step
	// Detail states the progress in words. It may be empty when Bytes is
	// given.
	Detail string
	// Bytes is an amount transferred so far and Total the known total. A
	// Total of 0 means that the total is not known.
	Bytes int64
	Total int64
}

// StepOutput is one line that a program of a step wrote, such as a line
// of a build. The line has no line feed at its end.
type StepOutput struct {
	Place
	Step Step
	Line string
}

// StepFinished reports the end of a step. The state StateDone is reported
// only after the result of the step was verified, and StateNotKnown when
// the result was not received.
type StepFinished struct {
	Place
	Step  Step
	State State
	// Detail adds what the end is worth saying beyond the state.
	Detail string
}

// HookStarted reports the start of a hook entry.
type HookStarted struct {
	Place
	// Point is the hook point, such as "pre-deploy", and Entry the
	// identifier of the entry: its name, or a text such as
	// "pre-deploy[1]".
	Point string
	Entry string
	// In states where the entry runs, in the words of the key in of an
	// entry: HookLocal or HookRelease. An event without it states no
	// place.
	In string
}

// The places where a hook entry runs.
const (
	// HookLocal: the entry runs on the operator machine.
	HookLocal = "local"
	// HookRelease: the entry runs in a container of the new release.
	HookRelease = "release"
)

// HookOutput is one line that a hook entry wrote.
type HookOutput struct {
	Place
	Point string
	Entry string
	Line  string
}

// HookStatus is the status of a hook entry that an event of its end
// states, in the words of the result of a command (HKS-016). The statuses
// form a closed enumeration.
type HookStatus string

// The statuses of a hook entry at its end.
const (
	// HookSucceeded: the entry ended with the exit status 0.
	HookSucceeded HookStatus = "succeeded"
	// HookFailed: the entry ended with another exit status, or could not
	// be started.
	HookFailed HookStatus = "failed"
	// HookTimedOut: the entry was ended at its timeout or at the time
	// limit of its hook point.
	HookTimedOut HookStatus = "timed_out"
	// HookCancelled: the entry was ended because the work of the
	// invocation was stopped.
	HookCancelled HookStatus = "cancelled"
	// HookNotRun: the entry was not started, because an earlier entry of
	// its hook point did not succeed, a time limit was reached or the
	// work of the invocation had ended.
	HookNotRun HookStatus = "not_run"
	// HookAlreadyCompleted: the entry was not started, because it is
	// recorded as completed for the release.
	HookAlreadyCompleted HookStatus = "already_completed"
)

// HookFinished reports the end of a hook entry.
type HookFinished struct {
	Place
	Point string
	Entry string
	// State is StateDone for an entry that succeeded or is recorded as
	// completed, and StateFailed for
	// every other end.
	State State
	// Status is the status of the entry. An event without one has the
	// status that its state gives: HookSucceeded or HookFailed. An entry
	// that timed out or was cancelled is shown with its own word and not
	// as failed (HKS-022).
	Status HookStatus
	// Exited states that the entry ran to its end, and ExitCode is then
	// its exit code.
	Exited   bool
	ExitCode int
}

// ContainerOutput is one line of the output captured from a container
// that failed.
type ContainerOutput struct {
	Place
	Container string
	// Stream is "stdout" or "stderr".
	Stream string
	Line   string
}

// Confirmed records a confirmation with its answer.
type Confirmed struct {
	Question string
	Answer   Answer
}

// SignalReceived reports an interrupt or termination signal.
type SignalReceived struct {
	// Signal is the name of the signal, such as "SIGINT".
	Signal string
	// Count is 1 for the first signal and 2 for the second.
	Count int
}

// StopLimitReached reports that the orderly stop after a signal, or after
// the limit of the option --timeout, did not end within its limit:
// starshift ends as after a second signal.
type StopLimitReached struct {
	// Limit is the time that the orderly stop had.
	Limit time.Duration
}

// Warned reports a warning.
type Warned struct {
	Place
	Code    WarningCode
	Message string
}

// Errored reports an error. Every error of a command is reported, not
// only the first one.
type Errored struct {
	Err *exit.StructuredError
}

// Notice is a remark that is neither a warning nor an error, such as the
// plan of a deployment. The text may have several lines.
type Notice struct {
	Place
	Text string
}

// CommandRun reports a command that starshift runs on the operator
// machine or on a server. The arguments hold no secret value.
type CommandRun struct {
	Place
	Arguments []string
}

// CommandEnded reports the end of a command that a CommandRun reported:
// how it ended, in words such as "exit status 0", and how long it ran.
// The arguments hold no secret value.
type CommandEnded struct {
	Place
	Arguments []string
	Outcome   string
	Duration  time.Duration
}

// Diagnostic is detail for diagnosis: a request to the Docker Engine, a
// diagnostic of an SSH connection, a timing detail or the stack trace of
// an internal error. The text may have several lines.
type Diagnostic struct {
	Place
	Text string
}

func (OperationStarted) event() {}
func (ReleaseDecided) event()   {}
func (PhaseStarted) event()     {}
func (PhaseFinished) event()    {}
func (ServerStarted) event()    {}
func (ServerFinished) event()   {}
func (ServiceStarted) event()   {}
func (ServiceFinished) event()  {}
func (StatefulFinished) event() {}
func (StepStarted) event()      {}
func (StepProgress) event()     {}
func (StepOutput) event()       {}
func (StepFinished) event()     {}
func (HookStarted) event()      {}
func (HookOutput) event()       {}
func (HookFinished) event()     {}
func (ContainerOutput) event()  {}
func (Confirmed) event()        {}
func (SignalReceived) event()   {}
func (StopLimitReached) event() {}
func (Warned) event()           {}
func (Errored) event()          {}
func (Notice) event()           {}
func (CommandRun) event()       {}
func (CommandEnded) event()     {}
func (Diagnostic) event()       {}
