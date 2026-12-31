package secret

import (
	"strings"

	"github.com/brmnl/starshift/internal/exit"
)

// notRead is the observed state of every error of a resolution: a secret
// is resolved at most once in an invocation (SCT-011).
const notRead = "no value was taken, and the source is not read again in this invocation"

// UndefinedError is the error of a name that the configuration of the
// operator machine defines as no secret. Nothing was resolved for the
// call that named it.
type UndefinedError struct {
	// Name is the name that is not defined.
	Name string
}

// Error returns the message.
func (e *UndefinedError) Error() string {
	return "the secret " + e.Name + " is not defined in the configuration"
}

// fault is why a source could not be read, or why its content gives no
// value: the part of an error of SCT-014 that does not depend on the
// secrets that the fault applies to. It holds no value, no part of a
// content and no output of a command.
type fault struct {
	code exit.Code
	// reason follows the words "could not be resolved: " in the message.
	// It names the kind of the source and the source itself.
	reason string
	// cause states the rule that the source or its content did not meet,
	// or the message of the operating system.
	cause string
	next  []exit.Action
	// command is true for the fault of a command that ran: the error
	// then names the command that shows its error output.
	command bool
}

// origin names the source of a definition for a message: its kind and
// the source as the configuration writes it.
func (d Definition) origin() string {
	switch d.Kind {
	case SourceCommand:
		return "the command " + d.Source
	case SourceEnvironment:
		return "the environment variable " + d.Source
	case SourceFile:
		return "the file " + d.Source
	}
	return "a source of an unknown kind"
}

// failure returns the error of a fault for the secrets that it applies
// to, as SCT-014 states it. As the error of a command it has the exit
// class 4.
func (f *fault) failure(names []string) *exit.StructuredError {
	subject := "the secret " + names[0]
	if len(names) > 1 {
		subject = "the secrets " + strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
	next := append([]exit.Action{}, f.next...)
	if f.command {
		next = append(next, exit.Action{
			Action:  "see the error output of the command, on a terminal only",
			Command: "starshift secrets check --show-command-output " + strings.Join(names, " "),
		})
	}
	failure := withCode(f.code)
	failure.Message = subject + " could not be resolved: " + f.reason
	failure.Cause = f.cause
	failure.Observed = notRead
	failure.Next = next
	return failure
}

// withCode returns an error with one of the codes of the table of
// SCT-014 and the exit class 4, which each of them has as the error of a
// command. Every code is written as its constant here, so that the place
// that creates an error with it is found by its name.
func withCode(code exit.Code) *exit.StructuredError {
	switch code {
	case exit.SecretCommandFailed:
		return &exit.StructuredError{Class: exit.Refused, Code: exit.SecretCommandFailed}
	case exit.SecretCommandTimeout:
		return &exit.StructuredError{Class: exit.Refused, Code: exit.SecretCommandTimeout}
	case exit.SecretEmpty:
		return &exit.StructuredError{Class: exit.Refused, Code: exit.SecretEmpty}
	case exit.SecretFieldMissing:
		return &exit.StructuredError{Class: exit.Refused, Code: exit.SecretFieldMissing}
	case exit.SecretFieldNotString:
		return &exit.StructuredError{Class: exit.Refused, Code: exit.SecretFieldNotString}
	case exit.SecretFilePermissions:
		return &exit.StructuredError{Class: exit.Refused, Code: exit.SecretFilePermissions}
	case exit.SecretSourceInvalid:
		return &exit.StructuredError{Class: exit.Refused, Code: exit.SecretSourceInvalid}
	case exit.SecretSourceMissing:
		return &exit.StructuredError{Class: exit.Refused, Code: exit.SecretSourceMissing}
	case exit.SecretTooLarge:
		return &exit.StructuredError{Class: exit.Refused, Code: exit.SecretTooLarge}
	case exit.SecretValueInvalid:
		return &exit.StructuredError{Class: exit.Refused, Code: exit.SecretValueInvalid}
	}
	// No fault of this package has another code.
	return &exit.StructuredError{Class: exit.Failed, Code: exit.InternalUnexpected}
}

// tooLarge returns the fault of a content of more than 1 MiB.
func tooLarge(definition Definition) *fault {
	reason := definition.origin() + " holds more than 1 MiB"
	switch definition.Kind {
	case SourceCommand:
		reason = definition.origin() + " wrote more than 1 MiB to its standard output"
	case SourceFile:
		reason = definition.origin() + " is larger than 1 MiB"
	}
	return &fault{
		code:   exit.SecretTooLarge,
		reason: reason,
		cause:  "the content of a secret source has at most 1 MiB",
		next:   []exit.Action{{Action: "let the source supply the value alone"}},
	}
}
