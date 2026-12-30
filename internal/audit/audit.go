// Package audit writes and reads the audit log of a server: the file
// audit.jsonl in the state directory and its one earlier generation,
// audit.jsonl.1 (docs/spec/05-state-locking-and-recovery.md, section 5).
//
// # Use
//
// An operation appends two entries to the audit log of each server it
// targets. It calls Start when it has taken its locks and before its
// first change on the server, and End when it ends on the server,
// whatever its outcome. The commands "run", "exec", "server exec" and
// "server shell" call both whether or not they take a lock; a command
// that only reads calls neither. An operation that is killed leaves a
// start entry without an end entry.
//
// Both return nil or an *AppendError. Its method Stops tells the caller
// whether the operation ends before it changes anything, and its method
// ExitClass gives the exit class that follows; in every other case the
// caller reports a warning.
//
// A command that shows the audit log calls Read.
//
// # What an entry holds
//
// An entry is built from an Operation, a Server and, at the end, a
// Result, and from nothing else. No field of these types takes free
// text of a command: the kind, the outcome and the answer to the hook
// entries are closed sets, an identifier and a name must have the form of
// its kind, the error of a failure is its code, and the exit status is a
// number. So no secret value, no command text, no argument, no
// environment value and no output can be given to an entry, and a value
// outside its form is refused: nothing of it reaches the server. The time
// of an entry is written on the server, from its clock.
//
// An entry is one line of at most 4096 bytes. A longer one is shortened
// by cutting its lists from their ends: the last name of the list that
// takes the most bytes is dropped until the line fits. Nothing marks a
// list that was cut.
//
// # Limits
//
// The audit log is a record for operators. No tamper resistance is
// claimed for it:
//
//   - every account with access to the state directory can change or
//     delete it: it is no evidence against an operator;
//   - it records operations of starshift only, not what is done with
//     Docker commands on the server;
//   - the operator is declared by the operator machine and is not
//     verified; the account is the one that the SSH server authenticated;
//   - times come from the clock of each server, so entries of different
//     servers can be ordered only as exactly as those clocks agree;
//   - its size is bounded at about 2 MiB for both files together, and
//     older entries are lost unless they are collected elsewhere.
package audit

import (
	"context"
	"errors"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// Kind is the command of an operation, as its entries name it. The kinds
// are the commands of docs/design/design.md, section 6.
type Kind string

// The kinds.
const (
	KindDeploy         Kind = "deploy"
	KindRollback       Kind = "rollback"
	KindRecover        Kind = "recover"
	KindServiceStart   Kind = "service start"
	KindServiceStop    Kind = "service stop"
	KindServiceRestart Kind = "service restart"
	KindServiceUpdate  Kind = "service update"
	KindRun            Kind = "run"
	KindExec           Kind = "exec"
	KindServerExec     Kind = "server exec"
	KindServerShell    Kind = "server shell"
	KindServerSetup    Kind = "server setup"
	KindMaintenanceOn  Kind = "maintenance on"
	KindMaintenanceOff Kind = "maintenance off"
	KindIngressSetup   Kind = "ingress setup"
	KindIngressUpgrade Kind = "ingress upgrade"
	KindIngressRemove  Kind = "ingress remove"
	KindRemove         Kind = "remove"
	KindPrune          Kind = "prune"
	KindVolumeRemove   Kind = "volume remove"
	KindLockFreeze     Kind = "lock freeze"
	KindLockUnfreeze   Kind = "lock unfreeze"
	KindLockEvict      Kind = "lock evict"
)

// valid reports whether k is one of the kinds.
func (k Kind) valid() bool {
	switch k {
	case KindDeploy, KindRollback, KindRecover, KindServiceStart, KindServiceStop, KindServiceRestart,
		KindServiceUpdate, KindRun, KindExec, KindServerExec, KindServerShell, KindServerSetup,
		KindMaintenanceOn, KindMaintenanceOff, KindIngressSetup, KindIngressUpgrade, KindIngressRemove,
		KindRemove, KindPrune, KindVolumeRemove, KindLockFreeze, KindLockUnfreeze, KindLockEvict:
		return true
	default:
		return false
	}
}

// Outcome is the outcome of an operation on one server, as its end entry
// states it.
type Outcome string

// The outcomes of a server.
const (
	Succeeded  Outcome = "succeeded"
	Unchanged  Outcome = "unchanged"
	Failed     Outcome = "failed"
	Partial    Outcome = "partial"
	NotStarted Outcome = "not_started"
	Unknown    Outcome = "unknown"
)

// The outcomes of a task, which the end entry of "run" states in place of
// an outcome of a server. Unknown is an outcome of both. Started is the
// outcome of a detached run.
const (
	Exited        Outcome = "exited"
	TimedOut      Outcome = "timed_out"
	Cancelled     Outcome = "cancelled"
	FailedToStart Outcome = "failed_to_start"
	Started       Outcome = "started"
)

// fits reports whether o is an outcome that an end entry of the kind
// states. "run" has the outcomes of a task. "exec" has those of a server
// and, as its result has them, Exited and Unknown.
func (o Outcome) fits(kind Kind) bool {
	server := o == Succeeded || o == Unchanged || o == Failed || o == Partial || o == NotStarted || o == Unknown
	switch kind {
	case KindRun:
		return o == Exited || o == TimedOut || o == Cancelled || o == FailedToStart || o == Unknown || o == Started
	case KindExec:
		return server || o == Exited
	default:
		return server
	}
}

// Hooks is the answer that "recover" was given for the hook entries with
// unknown outcome, the value of its option --hooks.
type Hooks string

// The answers.
const (
	HooksCompleted Hooks = "completed"
	HooksRerun     Hooks = "rerun"
)

// Server is one server whose audit log an operation writes.
type Server struct {
	// Name is the name of the server in the inventory. It names the server
	// in an error and is no part of an entry.
	Name string
	// Account is the account under which the operation works on the
	// server, as the server reports it.
	Account string
	// Runner runs the fixed scripts on the server.
	Runner script.Runner
	// Root is the absolute path of the state directory. An empty Root
	// means state.Dir.
	Root string
}

func (s Server) root() string {
	if s.Root == "" {
		return state.Dir
	}
	return s.Root
}

// Operation describes an operation for its entries. It is the same for
// the start entry and the end entry, and for every server.
type Operation struct {
	// ID is the operation identifier.
	ID string
	// Kind is the command.
	Kind Kind
	// Namespace is the project and environment. It is the zero value for
	// an operation on the server as a whole.
	Namespace state.Namespace
	// Release is the release identifier, where one applies.
	Release string
	// Servers names the targeted servers, and Services the selected
	// services of the operation.
	Servers  []string
	Services []string
	// Operator is the identity that the operator machine declares, by
	// default the local user name and the name of the machine. It holds no
	// white space.
	Operator string
	// ToolVersion is the version of starshift.
	ToolVersion string
	// Task and Run belong to "run" and to no other kind: the task name, or
	// "-" for an ad hoc command, and the run identifier.
	Task string
	Run  string
	// Volumes names the volumes of "volume remove".
	Volumes []string
	// Hooks is the answer of "recover", where one was given.
	Hooks Hooks
}

// Result is how an operation ended on one server.
type Result struct {
	// Outcome is the outcome on the server. For "run" it is the outcome of
	// the task, or Started for a detached run.
	Outcome Outcome
	// ExitClass is the exit class. "run" and "exec" end with the exit
	// status of their command, which is then the value: a number from 0 to
	// 255 that need not be an exit class.
	ExitClass exit.Class
	// Duration is the time that the operation took on the server.
	Duration time.Duration
	// Error is the code of the error after a failure, and empty otherwise.
	// An entry holds no message of an error.
	Error exit.Code
	// ExitStatus is the exit status of the command of "run" or "exec",
	// where it was observed, and nil otherwise.
	ExitStatus *int
	// SkippedHooks names the hook entries that were skipped on request.
	SkippedHooks []string
}

// ErrNoRunner reports a Server without a Runner. No script was started.
var ErrNoRunner = errors.New("audit: the server has no runner for the fixed scripts")

// Start appends the start entry of an operation to the audit log of a
// server. It returns nil or an *AppendError.
func Start(ctx context.Context, server Server, operation Operation) error {
	return write(ctx, server, operation, state.EventStart, nil)
}

// End appends the end entry of an operation to the audit log of a
// server. It returns nil or an *AppendError. The context is one that
// still lasts when the operation was interrupted, so that the entry of an
// interrupted operation is written.
func End(ctx context.Context, server Server, operation Operation, result Result) error {
	return write(ctx, server, operation, state.EventEnd, &result)
}

// write builds one entry and appends it through the fixed script.
func write(ctx context.Context, server Server, operation Operation, event string, result *Result) error {
	fail := func(cause error) error {
		return &AppendError{Server: server.Name, Kind: operation.Kind, Event: event, Cause: cause}
	}
	if server.Runner == nil {
		return fail(ErrNoRunner)
	}
	line, err := encode(operation, server.Account, event, result)
	if err != nil {
		return fail(err)
	}
	if err := (script.AuditLog{Root: server.root()}).Append(ctx, server.Runner, line); err != nil {
		return fail(err)
	}
	return nil
}
