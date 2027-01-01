package audit

import (
	"fmt"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
)

// FieldError reports a value that does not have the form of its field.
// The entry was not built, and nothing was sent to the server. The error
// names the field and never holds the value, which may be the very text
// that no entry and no message is to hold.
type FieldError struct {
	// Field is the name of the field in the audit line, for example
	// "operator" or "skipped_hooks".
	Field string
}

// Error names the field.
func (e *FieldError) Error() string {
	return fmt.Sprintf("the value for the field %q of an audit entry does not have its form", e.Field)
}

// AppendError reports an entry that could not be appended to the audit
// log of a server. What follows for the operation depends on the entry
// and on the command, as the methods Stops and ExitClass state.
type AppendError struct {
	// Server is the name of the server.
	Server string
	// Kind is the command of the operation, as the caller gave it.
	Kind Kind
	// Event is state.EventStart or state.EventEnd.
	Event string
	// Cause states why the entry was not appended: a *FieldError for a
	// value without its form, ErrNoRunner, or the error of the fixed
	// script. A *script.RefusedError with the reason script.RefusedRoot or
	// script.RefusedSetup means that the server has no state directory, or
	// one that "server setup" has not completed.
	Cause error
}

// Error names the entry and the server. It does not print the kind,
// which the caller may have set to a text that is no command.
func (e *AppendError) Error() string {
	return fmt.Sprintf("the %s entry could not be appended to the audit log of the server %q: %v", e.event(), e.Server, e.Cause)
}

// Unwrap returns the cause.
func (e *AppendError) Unwrap() error { return e.Cause }

// event returns the event for a message.
func (e *AppendError) event() string {
	if e.Event == state.EventStart {
		return state.EventStart
	}
	return state.EventEnd
}

// Stops reports whether the operation ends before it changes anything.
// That is so for the start entry of every command except "server exec"
// and "server shell", which run with a warning that no audit record was
// written. A missing end entry never stops anything: it is a warning.
func (e *AppendError) Stops() bool {
	return e.Event == state.EventStart && e.Kind != KindServerExec && e.Kind != KindServerShell
}

// runsCommand reports whether the operation runs a command of the user,
// whose outcome decides the exit class, and for which a missing end entry
// is a warning only. It does not hold for "exec", whose command ends with
// a failure where its end entry is missing (docs/spec/10-tasks-and-commands.md,
// TSK-021).
func (k Kind) runsCommand() bool {
	return k == KindRun || k == KindServerExec || k == KindServerShell
}

// ExitClass returns the exit class with which the operation ends, given
// the class with which it would end if the entry had been appended:
//
//   - exit class 1 where Stops reports true;
//   - exit class 6 for an operation that had succeeded and whose end entry
//     is missing, except for the commands that run a command of the user;
//   - exit class 1 for "exec" whose command ended with the status 0 and
//     whose end entry is missing;
//   - the given class in every other case, in which the missing entry is
//     a warning only.
func (e *AppendError) ExitClass(class exit.Class) exit.Class {
	switch {
	case e.Stops():
		return exit.Failed
	case e.Event == state.EventEnd && e.Kind == KindExec && class == exit.Success:
		return exit.Failed
	case e.Event == state.EventEnd && !e.Kind.runsCommand() && class == exit.Success:
		return exit.LiveWithFailures
	default:
		return class
	}
}
