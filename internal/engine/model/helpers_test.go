package model

import (
	"context"
	"errors"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
)

// The references of the images of the tests.
const (
	webImage   = "registry.example.com/shop/web@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	otherImage = "registry.example.com/shop/worker@sha256:2222222222222222222222222222222222222222222222222222222222222222"
	// stableTag is the tag that a delivered image gets on a server
	// (docs/spec/03-build-and-images.md, IMG-035).
	stableTag = "starshift.invalid/shop-production/web:1.4.0"
)

// newServer returns a model server with a clock of its own.
func newServer(t *testing.T) *Server {
	t.Helper()
	return New(t, NewClock(), Options{})
}

// create creates a container of an image with the given process and
// returns its identifier. The image is added under a reference of its own
// when it is missing.
func create(ctx context.Context, t *testing.T, s *Server, spec engine.ContainerSpec, process Process) string {
	t.Helper()
	if spec.Image == "" {
		spec.Image = "registry.example.com/shop/" + spec.Name + "@sha256:" + s.newID("digest")
		s.AddImage(Image{Process: process}, spec.Image)
	}
	id, err := s.ContainerCreate(ctx, spec)
	if err != nil {
		t.Fatalf("ContainerCreate(%s): got %v, want no error", spec.Name, err)
	}
	return id
}

// run creates and starts a container.
func run(ctx context.Context, t *testing.T, s *Server, spec engine.ContainerSpec, process Process) string {
	t.Helper()
	id := create(ctx, t, s, spec, process)
	if err := s.ContainerStart(ctx, id); err != nil {
		t.Fatalf("ContainerStart(%s): got %v, want no error", spec.Name, err)
	}
	return id
}

// inspect returns a container that must exist.
func inspect(ctx context.Context, t *testing.T, s *Server, id string) engine.Container {
	t.Helper()
	c, err := s.ContainerInspect(ctx, id)
	if err != nil {
		t.Fatalf("ContainerInspect: got %v, want no error", err)
	}
	return c
}

// stateOf returns the state of a container that must exist.
func stateOf(ctx context.Context, t *testing.T, s *Server, id string) engine.State {
	t.Helper()
	return inspect(ctx, t, s, id).State
}

// exists reports whether a listing of every container holds the
// identifier.
func exists(ctx context.Context, t *testing.T, s *Server, id string) bool {
	t.Helper()
	containers, err := s.ContainerList(ctx, nil)
	if err != nil {
		t.Fatalf("ContainerList: got %v, want no error", err)
	}
	for _, c := range containers {
		if c.ID == id {
			return true
		}
	}
	return false
}

// The answers that a test expects of a request.
const (
	wantOK           = "no error"
	wantNotFound     = "NotFoundError"
	wantNoSuchImage  = "NoSuchImageError"
	wantNameInUse    = "ConflictError, name in use"
	wantNotRunning   = "ConflictError, not running"
	wantRunning      = "ConflictError, running"
	wantInUse        = "ConflictError, in use"
	wantStarted      = "ConflictError, already started"
	wantResponse     = "ResponseError without a status"
	wantResponse400  = "ResponseError, status 400"
	wantResponse403  = "ResponseError, status 403"
	wantResponse404  = "ResponseError, status 404"
	wantResponse500  = "ResponseError, status 500"
	wantResponse501  = "ResponseError, status 501"
	wantNotModelled  = "NotModelledError"
	wantNoAnswer     = "NoAnswerError"
	wantOtherFailure = "another error"
)

// answer names the kind of an error in the words of the constants above.
func answer(err error) string {
	var (
		notFound    *engine.NotFoundError
		noImage     *engine.NoSuchImageError
		conflict    *engine.ConflictError
		response    *engine.ResponseError
		noAnswer    *engine.NoAnswerError
		notModelled *NotModelledError
	)
	switch {
	case err == nil:
		return wantOK
	case errors.As(err, &notFound):
		return wantNotFound
	case errors.As(err, &noImage):
		return wantNoSuchImage
	case errors.As(err, &conflict):
		switch conflict.Reason {
		case engine.ConflictNameInUse:
			return wantNameInUse
		case engine.ConflictNotRunning:
			return wantNotRunning
		case engine.ConflictRunning:
			return wantRunning
		case engine.ConflictInUse:
			return wantInUse
		case engine.ConflictAlreadyStarted:
			return wantStarted
		default:
			return wantOtherFailure
		}
	case errors.As(err, &response):
		switch response.Status {
		case 0:
			return wantResponse
		case 400:
			return wantResponse400
		case 403:
			return wantResponse403
		case 404:
			return wantResponse404
		case 500:
			return wantResponse500
		case 501:
			return wantResponse501
		default:
			return wantOtherFailure
		}
	case errors.As(err, &noAnswer):
		return wantNoAnswer
	case errors.As(err, &notModelled):
		return wantNotModelled
	default:
		return wantOtherFailure
	}
}

// expect fails the test when the answer of a request is not the wanted
// one.
func expect(t *testing.T, request string, err error, want string) {
	t.Helper()
	if got := answer(err); got != want {
		t.Errorf("%s: got %s (%v), want %s", request, got, err, want)
	}
}
