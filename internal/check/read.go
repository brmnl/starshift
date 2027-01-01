package check

import (
	"context"
	"errors"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// Observed is what the checks of one server are made from: what its
// engine reports about itself, what the server states about itself, and
// the file VERSION of its state directory.
type Observed struct {
	// Server is the name of the server.
	Server string
	// Info is what the engine reports. Refused is the answer of an engine
	// that refused the request for it, or nil: the account cannot use the
	// engine, and Info is empty.
	Info    engine.Info
	Refused error
	// Facts is what the server states about itself. Failed is the error
	// of the fixed script that reads the facts where it failed or its
	// answer was not understood, or nil: Facts is then empty.
	Facts  script.Facts
	Failed error
	// Version is what the reading of the file VERSION gave. It is read
	// only from a state directory that is a directory.
	Version VersionFile
}

// Source is one server as the functions of this file ask it.
type Source struct {
	// Name is the name of the server.
	Name string
	// Engine is the Docker Engine of the server, and Runner runs the
	// fixed scripts on it.
	Engine engine.Engine
	Runner script.Runner
	// Root is the absolute path of the state directory. Empty means
	// state.Dir. Socket is the path of the engine socket. Empty means
	// script.EngineSocket.
	Root   string
	Socket string
}

// LostError reports that a server did not answer while it was asked: the
// request to its engine ended without an answer, or a fixed script did
// not run to its end. Nothing is known about the server, and nothing on
// it was changed.
type LostError struct {
	// Server is the name of the server, and Step what was asked.
	Server string
	Step   string
	// Cause is the error of the request or of the script.
	Cause error
}

// Error names the server, the step and the cause.
func (e *LostError) Error() string {
	return "the server " + e.Server + " did not answer (" + e.Step + "): " + e.Cause.Error()
}

// Unwrap returns the cause.
func (e *LostError) Unwrap() error { return e.Cause }

// AskEngine asks the engine of a server for what it reports about itself,
// with one request, and fills Info or Refused of observed. It is the
// first request that a command sends to an engine: the identity that it
// returns is compared before any other request and before any script
// that changes the server (docs/spec/02-servers-and-ssh.md, HST-034).
//
// An error is a *LostError: the engine did not answer. An engine that
// answers with an error is no error of AskEngine: observed.Refused holds
// its answer, which the checks report as the finding docker.engine.
func AskEngine(ctx context.Context, source Source, observed *Observed) error {
	observed.Server = source.Name
	info, err := source.Engine.Info(ctx)
	var unanswered *engine.NoAnswerError
	switch {
	case err == nil:
		observed.Info, observed.Refused = info, nil
	case errors.As(err, &unanswered):
		return &LostError{Server: source.Name, Step: "the properties of the Docker Engine", Cause: err}
	default:
		observed.Refused = err
	}
	return nil
}

// answered reports whether the error of a fixed script that reads is an
// answer of the server: the script ran to its end and stated why it read
// nothing.
func answered(err error) bool {
	var (
		missing *script.MissingError
		noRoot  *script.NoStateDirError
		large   *script.TooLargeError
		refused *script.RefusedError
		changed *script.ChangedError
		digest  *script.DigestError
		failed  *script.FailedError
	)
	return errors.As(err, &missing) || errors.As(err, &noRoot) || errors.As(err, &large) || errors.As(err, &refused) ||
		errors.As(err, &changed) || errors.As(err, &digest) || errors.As(err, &failed)
}

// AskServer asks a server for what it states about itself and fills
// Facts, Failed and Version of observed: it runs the fixed script of the
// facts and, where the state directory is a directory, the script that
// reads its file VERSION. It changes nothing on the server and takes no
// lock.
//
// An error is a *LostError: a script did not run to its end. A script
// that fails is no error of AskServer: the checks report it.
func AskServer(ctx context.Context, source Source, observed *Observed) error {
	observed.Server = source.Name
	root := source.Root
	if root == "" {
		root = state.Dir
	}
	facts, err := script.ReadFacts(ctx, source.Runner, root, source.Socket)
	switch {
	case err == nil:
		observed.Facts, observed.Failed = facts, nil
	case answered(err):
		observed.Facts, observed.Failed = script.Facts{}, err
		return nil
	default:
		return &LostError{Server: source.Name, Step: "the facts of the server", Cause: err}
	}
	if facts.State == script.KindDirectory {
		content, err := script.Reader{Runner: source.Runner, Root: root}.ReadFile(ctx, state.VersionFile)
		if err != nil && !answered(err) {
			return &LostError{Server: source.Name, Step: "the file " + state.VersionFile + " of the state directory", Cause: err}
		}
		observed.Version = VersionFile{Content: content, Err: err}
	}
	return nil
}

// Read asks one server for everything that its checks are made from:
// AskEngine, then AskServer. A command that only checks a server calls
// it; a command that changes servers asks the engine when it has reached
// the server and the server itself in its preflight phase.
func Read(ctx context.Context, source Source) (Observed, error) {
	var observed Observed
	if err := AskEngine(ctx, source, &observed); err != nil {
		return observed, err
	}
	if err := AskServer(ctx, source, &observed); err != nil {
		return observed, err
	}
	return observed, nil
}

// Reached returns the finding of the first requirement of HST-033: the
// account can reach the engine.
func Reached(observed Observed) Finding {
	if observed.Refused != nil {
		return Unreachable(observed.Server, observed.Refused)
	}
	return pass(DockerEngine, observed.Server, "the account reaches the engine", "an engine that answers for the account")
}

// Server returns the findings of the checks of a server that need what
// the server states about itself, in the order of the requirements: that
// the engine is the one of the server (HST-032), the requirements of the
// engine (HST-033), what the server provides to the fixed scripts and its
// state directory (HST-037, STA-002). The check of the registries that
// the engine lists as insecure (Registries) and of the engine identities
// (Identities) are made apart, when the engine was asked.
//
// A check that depends on one that did not pass is skipped: an engine
// that cannot be reached gives no further finding about the engine, and
// facts that could not be read give none about the server.
func Server(observed Observed) []Finding {
	server := observed.Server
	findings := []Finding{Reached(observed)}
	reached := observed.Refused == nil
	if observed.Failed != nil {
		return append(findings, Finding{
			ID: PlatformTools, Result: Unknown, Server: server,
			Observed:    "the fixed script that reads the facts of " + server + " failed: " + observed.Failed.Error(),
			Expected:    "a server that runs the fixed scripts: Bash 4.0 or later, started without output of a start-up file",
			Remediation: "check the shell of the account on the server; starshift server check reports what fails",
		})
	}
	if reached {
		findings = append(findings, Local(server, observed.Info, observed.Facts))
		findings = append(findings, Engine(server, observed.Info)...)
		if firewall := Firewall(server, observed.Info); firewall != nil {
			findings = append(findings, *firewall)
		}
	}
	findings = append(findings, Tools(server, observed.Facts))
	if reached {
		findings = append(findings, State(server, observed.Facts, observed.Version, observed.Info.ID))
	} else {
		findings = append(findings, Finding{
			ID: StateDirectory, Result: Skipped, Server: server,
			Observed: "not checked: the check " + DockerEngine + " did not pass", Expected: "the state directory as server setup prepares it",
		})
	}
	if !observed.Facts.IPv6 {
		findings = append(findings, NoIPv6(server))
	}
	return findings
}
