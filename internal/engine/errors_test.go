package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// A caller finds each case that the design distinguishes with errors.As,
// also when the error was wrapped on its way.
func TestErrors_As(t *testing.T) {
	tests := []struct {
		name string
		err  error
		is   func(error) bool
	}{
		{"not_found", &NotFoundError{Kind: KindContainer, ID: "4f1c"}, func(err error) bool {
			var target *NotFoundError
			return errors.As(err, &target) && target.Kind == KindContainer && target.ID == "4f1c"
		}},
		{"no_such_image", &NoSuchImageError{Reference: "web@sha256:0a"}, func(err error) bool {
			var target *NoSuchImageError
			return errors.As(err, &target) && target.Reference == "web@sha256:0a"
		}},
		{"conflict", &ConflictError{Reason: ConflictRemovalInProgress}, func(err error) bool {
			var target *ConflictError
			return errors.As(err, &target) && target.Reason == ConflictRemovalInProgress
		}},
		{"response", &ResponseError{Status: 501, Message: "not implemented"}, func(err error) bool {
			var target *ResponseError
			return errors.As(err, &target) && target.Status == 501
		}},
		{"no_answer", &NoAnswerError{Request: "ContainerCreate", Err: context.DeadlineExceeded}, func(err error) bool {
			var target *NoAnswerError
			return errors.As(err, &target) && target.Request == "ContainerCreate"
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if !test.is(test.err) {
				t.Errorf("errors.As(%v): got no match, want the type and its fields", test.err)
			}
			wrapped := fmt.Errorf("clear the service: %w", test.err)
			if !test.is(wrapped) {
				t.Errorf("errors.As(%v): got no match, want the type and its fields", wrapped)
			}
			for other, check := range tests {
				if tests[other].name != test.name && check.is(test.err) {
					t.Errorf("errors.As(%v): got a match as %s, want none", test.err, tests[other].name)
				}
			}
		})
	}
}

// The cause of a request without an answer is found with errors.Is, so
// that a wait that reached its deadline is told apart from a lost
// connection.
func TestNoAnswerError_Unwrap(t *testing.T) {
	err := error(&NoAnswerError{Request: "ContainerWait", Err: context.DeadlineExceeded})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("errors.Is(%v, context.DeadlineExceeded): got false, want true", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Errorf("errors.Is(%v, context.Canceled): got true, want false", err)
	}
}

// A message names what it concerns, and quotes what came from a server so
// that no control character reaches a terminal.
func TestErrors_Message(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"not_found", &NotFoundError{Kind: KindNetwork, ID: "shop\n"}, `no such network: "shop\n"`},
		{"no_such_image", &NoSuchImageError{Reference: "web@sha256:0a"}, `no such image: "web@sha256:0a"`},
		{"conflict_with_message", &ConflictError{Reason: ConflictNameInUse, Message: "Conflict.\x1b[2J"}, `the name is in use: "Conflict.\x1b[2J"`},
		{"conflict_without_message", &ConflictError{Reason: ConflictNotRunning}, "the container does not run"},
		{"conflict_other", &ConflictError{}, "conflict"},
		{"response_with_status", &ResponseError{Status: 403, Message: "active endpoints"}, `the engine answered with status 403: "active endpoints"`},
		{"response_without_status", &ResponseError{Message: "port is already allocated"}, `the engine answered with an error: "port is already allocated"`},
		{"no_answer", &NoAnswerError{Request: "ContainerStart", Err: context.DeadlineExceeded}, "ContainerStart: no answer from the engine: context deadline exceeded"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := test.err.Error()
			if got != test.want {
				t.Errorf("Error: got %q, want %q", got, test.want)
			}
			if strings.ContainsAny(got, "\n\x1b") {
				t.Errorf("Error: got %q, want no control character", got)
			}
		})
	}
}

// Every reason of a conflict has words of its own.
func TestConflictReason_String(t *testing.T) {
	seen := map[string]ConflictReason{}
	for reason := ConflictOther; reason <= ConflictAlreadyStarted; reason++ {
		words := reason.String()
		if other, ok := seen[words]; ok {
			t.Errorf("String of reason %d: got %q, want words that differ from those of reason %d", reason, words, other)
		}
		seen[words] = reason
	}
}
