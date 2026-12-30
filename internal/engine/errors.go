package engine

import (
	"fmt"
	"strconv"
)

// Kind names a kind of object of the engine.
type Kind string

// The kinds of object.
const (
	KindContainer Kind = "container"
	KindExec      Kind = "exec"
	KindNetwork   Kind = "network"
	KindVolume    Kind = "volume"
)

// NotFoundError reports that the object that a request names does not
// exist (status 404). The request changed nothing.
type NotFoundError struct {
	// Kind is the kind of the object.
	Kind Kind
	// ID is the identifier or the name that the request gave.
	ID string
}

// Error names the object in quoted form.
func (e *NotFoundError) Error() string {
	return fmt.Sprintf("no such %s: %q", e.Kind, e.ID)
}

// NoSuchImageError reports that the server does not hold the image that a
// request names (status 404, F-547). The request changed nothing.
type NoSuchImageError struct {
	// Reference is the reference that the request gave.
	Reference string
}

// Error names the reference in quoted form.
func (e *NoSuchImageError) Error() string {
	return fmt.Sprintf("no such image: %q", e.Reference)
}

// ConflictReason states why the engine refused a request with a conflict.
type ConflictReason int

// The reasons of a conflict that the design distinguishes.
const (
	// ConflictOther is a conflict without a reason of its own.
	ConflictOther ConflictReason = iota
	// ConflictNameInUse means that another object has the name (F-116,
	// F-677).
	ConflictNameInUse
	// ConflictRemovalInProgress means that another request already removes
	// the container (F-657). The request is repeated.
	ConflictRemovalInProgress
	// ConflictNotRunning means that the container does not run (F-659,
	// F-664, F-672).
	ConflictNotRunning
	// ConflictRunning means that the container runs and the request needs
	// one that does not (F-656).
	ConflictRunning
	// ConflictInUse means that a container uses the image or the volume
	// (F-539, F-542).
	ConflictInUse
	// ConflictAlreadyStarted means that the exec was started before
	// (F-664).
	ConflictAlreadyStarted
)

// String returns the reason in words.
func (r ConflictReason) String() string {
	switch r {
	case ConflictNameInUse:
		return "the name is in use"
	case ConflictRemovalInProgress:
		return "a removal is already in progress"
	case ConflictNotRunning:
		return "the container does not run"
	case ConflictRunning:
		return "the container runs"
	case ConflictInUse:
		return "the object is in use"
	case ConflictAlreadyStarted:
		return "the exec was started before"
	default:
		return "conflict"
	}
}

// ConflictError reports that the engine refused a request because of the
// state of an object (status 409). The request changed nothing.
type ConflictError struct {
	// Reason is the case that the design distinguishes.
	Reason ConflictReason
	// Message is the message of the engine. It comes from a server and is
	// data.
	Message string
}

// Error gives the reason and quotes the message of the engine.
func (e *ConflictError) Error() string {
	if e.Message == "" {
		return e.Reason.String()
	}
	return fmt.Sprintf("%s: %q", e.Reason, e.Message)
}

// ResponseError reports an error answer of the engine that has no type of
// its own.
type ResponseError struct {
	// Status is the HTTP status of the answer, or 0 where it is not
	// known.
	Status int
	// Message is the message of the engine. It comes from a server and is
	// data.
	Message string
}

// Error gives the status and quotes the message of the engine.
func (e *ResponseError) Error() string {
	status := "an error"
	if e.Status != 0 {
		status = "status " + strconv.Itoa(e.Status)
	}
	return fmt.Sprintf("the engine answered with %s: %q", status, e.Message)
}

// NoAnswerError reports a request that ended without the answer of the
// engine: the connection was lost, or the deadline of the request passed.
// The request may or may not have been carried out. What the daemon does
// with it when its client is gone differs by request (design, section 2,
// item 7).
type NoAnswerError struct {
	// Request names the request, for example "ContainerCreate".
	Request string
	// Err is the cause: the error of the context or of the connection.
	Err error
}

// Error names the request and the cause.
func (e *NoAnswerError) Error() string {
	return fmt.Sprintf("%s: no answer from the engine: %v", e.Request, e.Err)
}

// Unwrap returns the cause, so that a caller finds a passed deadline with
// errors.Is.
func (e *NoAnswerError) Unwrap() error { return e.Err }
