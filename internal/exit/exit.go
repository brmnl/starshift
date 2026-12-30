// Package exit defines the exit classes of starshift and the error type
// that carries one. A command ends through that error type: the main
// function turns the class of the error into the exit status, and nothing
// else ends the process.
package exit

import (
	"encoding/json"
	"errors"
)

// Class is an exit class: the exit status of the process and the category
// of its outcome.
type Class int

// The exit classes. The values 8 to 125 are reserved for future classes.
const (
	// Success also means that nothing needed to change.
	Success Class = 0
	// Failed means that a step failed and what is being served did not change.
	Failed Class = 1
	// Usage means that the command line is not valid.
	Usage Class = 2
	// InvalidConfiguration means that the configuration cannot be found or is not valid.
	InvalidConfiguration Class = 3
	// Refused means that a precondition was not met before any change was attempted.
	Refused Class = 4
	// Partial means a partial or unknown state.
	Partial Class = 5
	// LiveWithFailures means that the new release serves and a later step failed.
	LiveWithFailures Class = 6
	// ProblemsFound means that a checking or reporting command found a problem.
	ProblemsFound Class = 7
	// Interrupted is the class after SIGINT.
	Interrupted Class = 130
	// Terminated is the class after SIGTERM or SIGHUP.
	Terminated Class = 143
)

// Valid reports whether c is one of the defined exit classes.
func (c Class) Valid() bool {
	switch c {
	case Success, Failed, Usage, InvalidConfiguration, Refused, Partial,
		LiveWithFailures, ProblemsFound, Interrupted, Terminated:
		return true
	default:
		return false
	}
}

// Scope names what an error concerns. An empty field means that the error
// concerns no single server, service, release, operation or phase.
type Scope struct {
	Server    string
	Service   string
	Release   string
	Operation string
	Phase     string
}

// Action is one next action of an error: a sentence and, where one exists,
// a complete command line.
type Action struct {
	Action  string
	Command string
}

// StructuredError is the one form of every error that starshift reports.
// Class is the exit class that the error leads to on its own.
type StructuredError struct {
	Class    Class
	Code     Code
	Message  string
	Scope    Scope
	Cause    string
	Observed string
	Next     []Action
}

// Error returns the message followed by the code.
func (e *StructuredError) Error() string {
	return e.Message + " (" + string(e.Code) + ")"
}

// MarshalJSON writes the error with every member present. A scope field
// without a value and an action without a command line are null.
func (e *StructuredError) MarshalJSON() ([]byte, error) {
	type scope struct {
		Server    *string `json:"server"`
		Service   *string `json:"service"`
		Release   *string `json:"release"`
		Operation *string `json:"operation"`
		Phase     *string `json:"phase"`
	}
	type observed struct {
		Summary string `json:"summary"`
	}
	type action struct {
		Action  string  `json:"action"`
		Command *string `json:"command"`
	}
	next := make([]action, 0, len(e.Next))
	for _, n := range e.Next {
		next = append(next, action{Action: n.Action, Command: optional(n.Command)})
	}
	return json.Marshal(struct {
		Class    Class    `json:"class"`
		Code     Code     `json:"code"`
		Message  string   `json:"message"`
		Scope    scope    `json:"scope"`
		Cause    string   `json:"cause"`
		Observed observed `json:"observed"`
		Next     []action `json:"next"`
	}{
		Class:   e.Class,
		Code:    e.Code,
		Message: e.Message,
		Scope: scope{
			Server:    optional(e.Scope.Server),
			Service:   optional(e.Scope.Service),
			Release:   optional(e.Scope.Release),
			Operation: optional(e.Scope.Operation),
			Phase:     optional(e.Scope.Phase),
		},
		Cause:    e.Cause,
		Observed: observed{Summary: e.Observed},
		Next:     next,
	})
}

// ClassOf returns the exit class that err leads to: Success for nil, the
// class of a StructuredError, and Failed for any other error.
func ClassOf(err error) Class {
	if err == nil {
		return Success
	}
	var structured *StructuredError
	if errors.As(err, &structured) {
		return structured.Class
	}
	return Failed
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
