package check

import (
	"context"
	"errors"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// Subject is one server that was reached, as Examine asks it.
type Subject struct {
	// Name is the name of the server.
	Name string
	// Runner runs the fixed scripts on the server.
	Runner script.Runner
	// Sessions opens the given number of sessions on the connection at
	// the same time and returns how many the server opened. Nil leaves
	// the sessions uncounted, which the item reports as not established.
	Sessions func(ctx context.Context, wanted int) (int, error)
	// Engine returns the Docker Engine of the server. It is called at
	// most once, and only for a server on which the account can use the
	// socket of an engine: no session is opened towards an engine that is
	// not installed.
	Engine func() (engine.Engine, error)
	// Root is the absolute path of the state directory. Empty means
	// state.Dir. Socket is the path of the engine socket. Empty means
	// script.EngineSocket.
	Root   string
	Socket string
	// Link describes the connection, and Registries holds the registry
	// addresses of the configuration.
	Link       Link
	Registries []string
}

// engineLimit is the deadline of the request for the properties of an
// engine, a request that does not stream
// (docs/spec/02-servers-and-ssh.md, HST-038).
const engineLimit = 30 * time.Second

// errNotCounted states that a Subject has no function that counts
// sessions.
var errNotCounted = errors.New("the sessions were not counted")

// Examine asks one reached server for everything that the items of
// "server check" are made from (docs/spec/02-servers-and-ssh.md,
// HST-044), in this order: the sessions that it permits, what a session
// prints, its facts with the file VERSION of its state directory, its
// survey, its engine, and the free space on the file system of the data
// directory that the engine names. It changes nothing on the server and
// takes no lock. The sessions are counted first, while nothing else uses the
// connection.
//
// A question that the server does not answer is no error of Examine: the
// item that needs it reports that its result could not be established.
// The engine is asked only where the docker program is installed and the
// account may use the socket; without them the item docker.engine states
// which is missing. An error is returned only when ctx has ended: the
// examination is then incomplete, and its result is not to be used.
func Examine(ctx context.Context, subject Subject) (Examined, error) {
	e := Examined{Link: subject.Link, Registries: subject.Registries}
	e.Server = subject.Name
	root := subject.Root
	if root == "" {
		root = state.Dir
	}
	ended := func() error {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		return nil
	}

	e.SessionsErr = errNotCounted
	if subject.Sessions != nil {
		e.Sessions, e.SessionsErr = subject.Sessions(ctx, SessionsAsked)
	}
	if err := ended(); err != nil {
		return e, err
	}
	_, e.OutputErr = script.Probe(ctx, subject.Runner)
	if err := ended(); err != nil {
		return e, err
	}

	source := Source{Name: subject.Name, Runner: subject.Runner, Root: root, Socket: subject.Socket}
	if err := AskServer(ctx, source, &e.Observed); err != nil {
		// The script did not run to its end: nothing is known of the
		// server, which the items report.
		e.Facts, e.Failed = script.Facts{}, err
	}
	if err := ended(); err != nil {
		return e, err
	}
	e.Survey, e.SurveyErr = script.ReadSurvey(ctx, subject.Runner, root, subject.Socket)
	if err := ended(); err != nil {
		return e, err
	}

	if e.Failed != nil || e.SurveyErr != nil || subject.Engine == nil ||
		!e.Survey.DockerProgram || e.Facts.Socket != script.KindSocket || !e.Survey.SocketAccess {
		return e, nil
	}
	docker, err := subject.Engine()
	if err != nil {
		e.Asked, e.Refused = true, err
		return e, nil
	}
	source.Engine = docker
	e.Asked = true
	limited, cancel := context.WithTimeout(ctx, engineLimit)
	defer cancel()
	if err := AskEngine(limited, source, &e.Observed); err != nil {
		// The engine did not answer the request for its properties.
		e.Refused = err
	}
	if err := ended(); err != nil {
		return e, err
	}
	// The engine names its data directory, and the server states the free
	// space on the file system that holds it.
	if e.Refused == nil && e.Info.DataRoot != "" {
		e.SpaceAsked = true
		e.FreeKiB, e.SpaceErr = script.ReadSpace(ctx, subject.Runner, e.Info.DataRoot)
		if err := ended(); err != nil {
			return e, err
		}
	}
	return e, nil
}
