package state

import (
	"fmt"
	"strconv"

	"github.com/brmnl/starshift/internal/exit"
)

// Kind names a kind of file of the state directory.
type Kind int

// The kinds of file that this package decodes.
const (
	// KindVersion is the file VERSION.
	KindVersion Kind = iota + 1
	// KindRelease is a release record.
	KindRelease
	// KindService is the record of an application service.
	KindService
	// KindStateful is the record of a stateful service.
	KindStateful
	// KindGate is a gate of hook entries.
	KindGate
	// KindAudit is one line of the audit log.
	KindAudit
)

// String returns the name of the kind as the documentation uses it.
func (k Kind) String() string {
	switch k {
	case KindVersion:
		return "version file"
	case KindRelease:
		return "release record"
	case KindService:
		return "service record"
	case KindStateful:
		return "record of a stateful service"
	case KindGate:
		return "gate"
	case KindAudit:
		return "audit line"
	default:
		return "file of kind " + strconv.Itoa(int(k))
	}
}

// UnsupportedFormatError reports a file whose format is higher than this
// version supports. A command that changes state is refused while such a
// file exists; a command that only reads shows what it can interpret.
type UnsupportedFormatError struct {
	// File is the path of the file.
	File string
	// Kind is the kind of the file.
	Kind Kind
	// Found is the format that the file states.
	Found int
	// MinTool is the minimum version of starshift that the state directory
	// names. The decoder of VERSION sets it where the file states one in a
	// valid form; it is empty for another file until the caller sets it
	// from VERSION.
	MinTool string
}

// Error names the file, its format and the supported format.
func (e *UnsupportedFormatError) Error() string {
	return fmt.Sprintf("%s %q has format %d; this version of starshift supports format %d", e.Kind, e.File, e.Found, Format)
}

// Refusal returns the error with which a command that changes state on
// the named server ends: exit class 4 with the code
// state.unsupported_format. It names the file and the minimum version.
func (e *UnsupportedFormatError) Refusal(server string) *exit.StructuredError {
	needed := "a later version of starshift"
	if e.MinTool != "" {
		needed = "starshift " + e.MinTool + " or later"
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.StateUnsupportedFormat,
		Message:  fmt.Sprintf("the state directory of %s has a format that this version of starshift does not support; it needs %s", server, needed),
		Scope:    exit.Scope{Server: server},
		Cause:    e.Error(),
		Observed: "nothing was changed",
		Next:     []exit.Action{{Action: "run the command with " + needed}},
	}
}

// UnreadableError reports a file that cannot be parsed. Such a file is
// never repaired silently: the command that needs it names the file and
// the repair.
type UnreadableError struct {
	// File is the path of the file.
	File string
	// Kind is the kind of the file.
	Kind Kind
	// Reason states what is wrong with the content. It quotes no content.
	Reason string
}

// Error names the file and the reason.
func (e *UnreadableError) Error() string {
	return fmt.Sprintf("%s %q cannot be read: %s", e.Kind, e.File, e.Reason)
}

// Repair returns what repairs a file of the kind that cannot be parsed.
// A line of the audit log needs no repair: it is skipped when shown.
func (e *UnreadableError) Repair() []exit.Action {
	switch e.Kind {
	case KindVersion:
		return []exit.Action{
			{Action: "set up the state directory again; this needs a confirmation", Command: "starshift server setup"},
		}
	case KindRelease:
		return []exit.Action{
			{Action: "deploy again; the new record makes the current release known", Command: "starshift deploy"},
			{Action: "delete the file; this needs a confirmation", Command: "starshift prune"},
		}
	case KindService:
		return []exit.Action{
			{Action: "deploy again and confirm that the service is interrupted; the record is written new", Command: "starshift deploy"},
			{Action: "or roll back, with the same confirmation", Command: "starshift rollback"},
			{Action: "or continue the interrupted run, with the same confirmation", Command: "starshift recover --resume"},
			{Action: "or return to the current release, with the same confirmation", Command: "starshift recover --abort"},
		}
	case KindStateful:
		return []exit.Action{
			{Action: "run service update for the service and confirm; the record is written from the configuration and the previous definition is lost"},
		}
	case KindGate:
		return []exit.Action{
			{Action: "record every entry with unknown outcome as completed", Command: "starshift recover --hooks completed"},
			{Action: "or record it as failed, so that the next run starts it again", Command: "starshift recover --hooks rerun"},
		}
	default:
		return nil
	}
}
