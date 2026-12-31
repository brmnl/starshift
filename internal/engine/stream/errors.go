package stream

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/engine"
)

// daemonPrefix stands, in the text of the error that the library returns
// for an error answer with a message, before the message of the engine.
// The library documents no other way to the message.
const daemonPrefix = "Error response from daemon: "

// object is a kind of object that a request names and the engine may not
// find.
type object int

const (
	objectContainer object = iota
	objectExec
	objectNetwork
	objectVolume
	objectImage
)

// subject is one object that a request names: for an answer 404 whose
// message names an object of this kind, the request missed this object.
type subject struct {
	object object
	// id is the identifier, the name or the reference that the request
	// gave.
	id string
}

// expectation states what the error answers of one request mean, as the
// facts of docs/design/assumptions.md state them.
type expectation struct {
	// missing holds the objects whose absence the engine answers with the
	// status 404.
	missing []subject
	// conflicts holds the reasons that an answer 409 of the request can
	// have. An answer 409 whose message states none of them has the
	// reason engine.ConflictOther.
	conflicts []engine.ConflictReason
}

// named reports whether the message of an answer 404 names the subject as
// the object that does not exist, in the form in which the engine writes
// it. The engine puts other text before that form for some requests, such
// as the request that it could not carry out (F-791).
func (s subject) named(message string) bool {
	switch s.object {
	case objectContainer:
		// F-656, F-659, F-664, F-672, F-740 to F-746, F-791.
		return strings.HasSuffix(message, "No such container: "+s.id)
	case objectExec:
		// F-664, F-665.
		return strings.HasSuffix(message, "No such exec instance: "+s.id)
	case objectNetwork:
		// F-678, F-680, F-747.
		return strings.HasSuffix(message, "network "+s.id+" not found")
	case objectVolume:
		// F-784.
		return strings.HasSuffix(message, s.id+": no such volume")
	case objectImage:
		// F-547, F-785. The engine names an image without a tag with
		// the tag that it assumes.
		return strings.Contains(message, "No such image: "+s.id)
	default:
		return false
	}
}

// missing returns the error for an object that the engine did not find.
func (s subject) missing() error {
	switch s.object {
	case objectExec:
		return &engine.NotFoundError{Kind: engine.KindExec, ID: s.id}
	case objectNetwork:
		return &engine.NotFoundError{Kind: engine.KindNetwork, ID: s.id}
	case objectVolume:
		return &engine.NotFoundError{Kind: engine.KindVolume, ID: s.id}
	case objectImage:
		return &engine.NoSuchImageError{Reference: s.id}
	default:
		return &engine.NotFoundError{Kind: engine.KindContainer, ID: s.id}
	}
}

// fail turns the error of a request into an error of package engine. The
// status comes from the response hook, and the message of the engine from
// the text of the error of the library. ctx is the context of the
// request.
func (c *call) fail(ctx context.Context, err error, expected ...expectation) error {
	var e expectation
	if len(expected) > 0 {
		e = expected[0]
	}
	status := int(c.status.Load())
	message := messageOf(err)
	switch {
	case status == http.StatusNotFound:
		for _, s := range e.missing {
			if s.named(message) {
				return s.missing()
			}
		}
		return &engine.ResponseError{Status: status, Message: message}
	case status == http.StatusConflict:
		return &engine.ConflictError{Reason: reasonOf(message, e.conflicts), Message: message}
	case status >= http.StatusBadRequest:
		return &engine.ResponseError{Status: status, Message: message}
	default:
		return c.noAnswer(ctx, err)
	}
}

// noAnswer returns the error of a request that ended without an answer of
// the engine, or with an answer that did not arrive as a whole. The cause
// is the reason for which the context ended, when it has ended, and the
// error of the stream otherwise.
func (c *call) noAnswer(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	return &engine.NoAnswerError{Request: c.request, Err: err}
}

// messageOf returns the message that the engine sent with an error
// answer, or the empty string for an answer without one.
func messageOf(err error) string {
	if err == nil {
		return ""
	}
	_, text, _ := strings.Cut(err.Error(), daemonPrefix)
	return text
}

// phrases returns the texts by which the message of an answer 409 states
// a reason. The engine states the reason nowhere else.
func phrases(reason engine.ConflictReason) []string {
	switch reason {
	case engine.ConflictNameInUse:
		// F-116 for a container, F-677 for a network.
		return []string{" is already in use by container ", " already exists"}
	case engine.ConflictRemovalInProgress:
		// F-657.
		return []string{" is already in progress"}
	case engine.ConflictNotRunning:
		// F-659, F-664, F-672; a container that restarts, F-659.
		return []string{" is not running", " is restarting, wait until the container is running"}
	case engine.ConflictRunning:
		// F-656.
		return []string{": stop the container before removing or force remove"}
	case engine.ConflictInUse:
		// F-539 for a volume, F-542 for an image.
		return []string{"volume is in use", " is using its referenced image "}
	case engine.ConflictAlreadyStarted:
		// F-664.
		return []string{" is already running", " has already run"}
	default:
		return nil
	}
}

// reasonOf reads the reason of a conflict from the message of the engine,
// among the reasons that the request can meet.
func reasonOf(message string, possible []engine.ConflictReason) engine.ConflictReason {
	for _, reason := range possible {
		if slices.ContainsFunc(phrases(reason), func(phrase string) bool { return strings.Contains(message, phrase) }) {
			return reason
		}
	}
	return engine.ConflictOther
}
