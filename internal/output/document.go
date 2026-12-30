package output

import (
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// Schema is a schema identifier: the kind of a JSON document and the major
// version of its form, written <kind>/v<major>, such as "status/v1". Within
// one major version members are added and nothing else changes.
type Schema string

// SchemaError identifies the document of a failure before the document of
// a command can be constructed. It has the common members only.
const SchemaError Schema = "error/v1"

// Declaration declares one kind of JSON document at one major version. The
// schema file of the kind is written from it.
type Declaration struct {
	// Schema is the identifier that every document of the kind carries.
	Schema Schema
	// Description states in one sentence what the document reports.
	Description string
	// Type is the Go type whose JSON form is the document: Document, or a
	// struct that embeds it first. It follows the conventions stated
	// there.
	Type reflect.Type
}

// Unknown is the value of a member whose state could not be observed. A
// value that does not exist is null instead.
const Unknown = "unknown"

// Timestamp is a point in time as a document writes it: a string in
// RFC 3339 form in UTC.
type Timestamp string

// TimestampOf returns the timestamp of a time, in UTC whatever the location
// of the time is.
func TimestampOf(t time.Time) Timestamp {
	return Timestamp(t.UTC().Format(time.RFC3339))
}

// OptionalTimestamp returns the timestamp of a time that may not exist:
// nil, which a document writes as null, for the zero time.
func OptionalTimestamp(t time.Time) *Timestamp {
	if t.IsZero() {
		return nil
	}
	timestamp := TimestampOf(t)
	return &timestamp
}

// Optional returns a value that may not exist: nil, which a document
// writes as null, for the empty string.
func Optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// Outcome is the outcome of a command in its JSON document. The outcomes
// form a closed enumeration.
type Outcome string

// The outcomes of a command, each with the exit class that it goes with.
const (
	// OutcomeSucceeded goes with class 0.
	OutcomeSucceeded Outcome = "succeeded"
	// OutcomeUnchanged goes with class 0: nothing needed to change.
	OutcomeUnchanged Outcome = "unchanged"
	// OutcomeFailed goes with class 1.
	OutcomeFailed Outcome = "failed"
	// OutcomeUsageError goes with class 2.
	OutcomeUsageError Outcome = "usage_error"
	// OutcomeInvalidConfiguration goes with class 3.
	OutcomeInvalidConfiguration Outcome = "invalid_configuration"
	// OutcomeRefused goes with class 4.
	OutcomeRefused Outcome = "refused"
	// OutcomeDeclined goes with class 4: a confirmation was answered with
	// no.
	OutcomeDeclined Outcome = "declined"
	// OutcomePartial goes with class 5.
	OutcomePartial Outcome = "partial"
	// OutcomeUnknown goes with class 5: the result could not be
	// established.
	OutcomeUnknown Outcome = Unknown
	// OutcomeLiveWithFailures goes with class 6.
	OutcomeLiveWithFailures Outcome = "live_with_failures"
	// OutcomeProblemsFound goes with class 7.
	OutcomeProblemsFound Outcome = "problems_found"
	// OutcomeInterrupted goes with the classes 130 and 143.
	OutcomeInterrupted Outcome = "interrupted"
	// OutcomeExited is the outcome of a command in a container that ran to
	// its end. The exit class is then the exit status of that command.
	OutcomeExited Outcome = "exited"
)

// Outcomes returns every outcome, in the order of the exit classes.
func Outcomes() []Outcome {
	return []Outcome{
		OutcomeSucceeded, OutcomeUnchanged, OutcomeFailed, OutcomeUsageError,
		OutcomeInvalidConfiguration, OutcomeRefused, OutcomeDeclined,
		OutcomePartial, OutcomeUnknown, OutcomeLiveWithFailures,
		OutcomeProblemsFound, OutcomeInterrupted, OutcomeExited,
	}
}

// OutcomeOf returns the outcome of a command that ends with the class and
// states no further distinction. A value that is no exit class reads as a
// failure.
func OutcomeOf(class exit.Class) Outcome {
	switch class {
	case exit.Success:
		return OutcomeSucceeded
	case exit.Usage:
		return OutcomeUsageError
	case exit.InvalidConfiguration:
		return OutcomeInvalidConfiguration
	case exit.Refused:
		return OutcomeRefused
	case exit.Partial:
		return OutcomePartial
	case exit.LiveWithFailures:
		return OutcomeLiveWithFailures
	case exit.ProblemsFound:
		return OutcomeProblemsFound
	case exit.Interrupted, exit.Terminated:
		return OutcomeInterrupted
	default:
		return OutcomeFailed
	}
}

// Scope names what an error or a warning concerns. A member is null when
// the error or the warning concerns no single server, service, release,
// operation or phase.
type Scope struct {
	Server    *string `json:"server"`
	Service   *string `json:"service"`
	Release   *string `json:"release"`
	Operation *string `json:"operation"`
	Phase     *string `json:"phase"`
}

// ScopeOf returns the scope as a document writes it.
func ScopeOf(s exit.Scope) Scope {
	return Scope{
		Server:    Optional(s.Server),
		Service:   Optional(s.Service),
		Release:   Optional(s.Release),
		Operation: Optional(s.Operation),
		Phase:     Optional(s.Phase),
	}
}

// Observed states what was observed when an error occurred.
type Observed struct {
	// Summary states what was observed and what is serving now.
	Summary string `json:"summary"`
}

// NextAction is one next action of an error: a sentence and a complete
// command line, which is null where none exists.
type NextAction struct {
	Action  string  `json:"action"`
	Command *string `json:"command"`
}

// ErrorEntry is a structured error as a document writes it. The text
// layout on standard error holds the same content.
type ErrorEntry struct {
	Class    exit.Class   `json:"class"`
	Code     exit.Code    `json:"code"`
	Message  string       `json:"message"`
	Scope    Scope        `json:"scope"`
	Cause    string       `json:"cause"`
	Observed Observed     `json:"observed"`
	Next     []NextAction `json:"next"`
}

// ErrorOf returns the error as a document writes it, with every member
// present.
func ErrorOf(e *exit.StructuredError) ErrorEntry {
	next := make([]NextAction, 0, len(e.Next))
	for _, n := range e.Next {
		next = append(next, NextAction{Action: n.Action, Command: Optional(n.Command)})
	}
	return ErrorEntry{
		Class:    e.Class,
		Code:     e.Code,
		Message:  e.Message,
		Scope:    ScopeOf(e.Scope),
		Cause:    e.Cause,
		Observed: Observed{Summary: e.Observed},
		Next:     next,
	}
}

// WarningCode is the stable identifier of the condition that a warning
// reports, in the form <area>.<condition>. The warning codes form an open
// enumeration: codes are added in any release.
type WarningCode string

// WarningEntry is a warning as a document writes it.
type WarningEntry struct {
	Code    WarningCode `json:"code"`
	Message string      `json:"message"`
	Scope   Scope       `json:"scope"`
}

// Document holds the members that every JSON document has. The type of the
// document of a command embeds it and adds the members of its kind; a
// document of the kind error is a Document alone.
//
// Every type of a document follows these conventions:
//
//   - A member name is in lower case with underscores, and no name occurs
//     twice in one object.
//   - A timestamp is a Timestamp. A duration is an integer in milliseconds
//     whose name ends in "_ms", and a size an integer in bytes whose name
//     ends in "_bytes".
//   - Every member is present in every document, so no member is left out
//     when it is empty. A value that does not exist is null: its Go type
//     is a pointer. A state that could not be observed is the string
//     Unknown. A list without an entry is an empty list, not null.
//   - No member holds a secret value.
type Document struct {
	Schema      Schema         `json:"schema"`
	ToolVersion string         `json:"tool_version"`
	Command     *string        `json:"command"`
	Project     *string        `json:"project"`
	Environment *string        `json:"environment"`
	Operation   *string        `json:"operation"`
	StartedAt   Timestamp      `json:"started_at"`
	FinishedAt  Timestamp      `json:"finished_at"`
	DurationMS  int64          `json:"duration_ms"`
	Outcome     Outcome        `json:"outcome"`
	ExitClass   exit.Class     `json:"exit_class"`
	Warnings    []WarningEntry `json:"warnings"`
	Errors      []ErrorEntry   `json:"errors"`
	LogFile     *string        `json:"log_file"`
}

// Common is what a command states for the common members of its document.
// A text that is left empty names a value that does not exist.
type Common struct {
	// Schema is the schema identifier of the document.
	Schema Schema
	// ToolVersion is the version of starshift.
	ToolVersion string
	// Command is the command, such as "deploy" or "lock status".
	Command string
	// Project and Environment are those of the loaded configuration.
	Project     string
	Environment string
	// Operation is the operation identifier of a command that changes
	// servers.
	Operation string
	// Started and Finished are the start and the end of the command on
	// the clock of the operator machine.
	Started  time.Time
	Finished time.Time
	// Class is the exit class that the process ends with.
	Class exit.Class
	// Outcome is the outcome of the command. Left empty, it is the
	// outcome that the class has without a further distinction.
	Outcome Outcome
	// Warnings and Errors are those of the command, in order of
	// occurrence.
	Warnings []WarningEntry
	Errors   []*exit.StructuredError
	// LogFile is the path of the local log file of the invocation.
	LogFile string
}

// NewDocument returns the common members of a document. The duration is
// the time from the start to the end.
func NewDocument(c Common) Document {
	outcome := c.Outcome
	if outcome == "" {
		outcome = OutcomeOf(c.Class)
	}
	warnings := c.Warnings
	if warnings == nil {
		warnings = []WarningEntry{}
	}
	errs := make([]ErrorEntry, 0, len(c.Errors))
	for _, e := range c.Errors {
		errs = append(errs, ErrorOf(e))
	}
	return Document{
		Schema:      c.Schema,
		ToolVersion: c.ToolVersion,
		Command:     Optional(c.Command),
		Project:     Optional(c.Project),
		Environment: Optional(c.Environment),
		Operation:   Optional(c.Operation),
		StartedAt:   TimestampOf(c.Started),
		FinishedAt:  TimestampOf(c.Finished),
		DurationMS:  c.Finished.Sub(c.Started).Milliseconds(),
		Outcome:     outcome,
		ExitClass:   c.Class,
		Warnings:    warnings,
		Errors:      errs,
		LogFile:     Optional(c.LogFile),
	}
}

// WriteDocument writes one JSON document followed by a line feed. With
// JSON output it is the only write of a command to standard output, so
// that standard output holds exactly one document and nothing else. A
// document is never styled.
func WriteDocument(stdout io.Writer, document any) error {
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the result document: %w", err)
	}
	if _, err := stdout.Write(append(encoded, '\n')); err != nil {
		return fmt.Errorf("write the result document: %w", err)
	}
	return nil
}
