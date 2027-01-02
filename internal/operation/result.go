package operation

import (
	"errors"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/hook"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/stop"
)

// Service is the result of one selected service on a server.
type Service struct {
	// Name is the name of the service.
	Name string
	// Outcome is the outcome of the service.
	Outcome output.ServiceOutcome
	// Release is the release recorded for the service on the server. Only
	// a command for one service states it.
	Release string
}

// Server is the result of one targeted server
// (docs/spec/04-deployment-and-releases.md, REL-034 and REL-035).
type Server struct {
	// Name is the name of the server.
	Name string
	// Batch is the number of the batch of the server, from 1, or 0 for a
	// server that belongs to no batch.
	Batch int
	// Outcome is the outcome of the server.
	Outcome output.ServerOutcome
	// Before is the current release of the server before the operation,
	// and Current the one after it. Each is empty when no release is
	// current, and when the current release is not known: BeforeUnknown
	// and CurrentUnknown tell the two apart.
	Before         string
	BeforeUnknown  bool
	Current        string
	CurrentUnknown bool
	// Services holds the selected services of a server that took part in
	// the run, in the order in which the run handles them.
	Services []Service
	// Stateful holds the stateful services of the server, in the order of
	// the plan.
	Stateful []Stateful
	// Detail names, for a failed or partial server, the service and the
	// cause, and for a partial one which services run the release.
	Detail string
}

// Result is what a deployment or a rollback did: the outcome of each
// targeted server and of the operation.
type Result struct {
	// Operation is the operation identifier.
	Operation string
	// Release is the release of the run, or empty when the operation
	// ended before it was decided, and Version the version.
	Release string
	Version string
	// Class is the exit class that the command ends with (REL-034,
	// docs/spec/15-cli-and-output.md, CLI-029), and Outcome the outcome
	// of the command in its JSON document (CLI-023).
	Class   exit.Class
	Outcome output.Outcome
	// StateAfter states what is being served after the operation,
	// compared with before.
	StateAfter output.StateAfter
	// Servers holds the targeted servers in the order of the inventory.
	Servers []Server
	// Mixed states that the targeted servers do not all have the same
	// current release after the operation (REL-035). Next then holds the
	// commands that settle it.
	Mixed bool
	Next  []exit.Action
	// Plan is the plan that was computed under the lock, or nil when the
	// operation ended before. Rollback is the plan of a rollback, of which
	// Plan is a part, and nil for a deployment.
	Plan     *planner.Plan
	Rollback *planner.Rollback
	// Errors holds every error that the operation reported, in the order
	// of their report.
	Errors []*exit.StructuredError
	// FailedAt is the phase or the hook point at which the operation
	// failed first, or empty.
	FailedAt string
	// Hooks holds the result of every entry of every hook point that the
	// command reached (docs/spec/13-hooks.md, HKS-016). The entries of
	// on-failure and finally run after the operation: the command adds
	// them.
	Hooks []hook.Result
}

// Final returns what the command states when it ends its presentation.
func (r Result) Final() output.Final {
	return output.Final{Class: r.Class, Outcome: r.Outcome, StateAfter: r.StateAfter, Next: r.Next}
}

// Ending returns how the operation ended, as the entries of on-failure
// and finally receive it.
func (r Result) Ending() Ending {
	ending := Ending{Outcome: r.Outcome, Class: r.Class}
	var primary *exit.StructuredError
	if errors.As(r.Err(), &primary) {
		ending.FailedAt, ending.Err = r.FailedAt, primary
	}
	return ending
}

// Err returns the error with which the command ends: nil for the exit
// class 0, and otherwise an *exit.ClassError that carries the exit class
// of the command. The class of a command that acts on several servers
// follows from the outcomes of all of them, so the error that it wraps
// keeps the class of its own: the first error with the class of the
// command, or the first error of the operation.
func (r Result) Err() error {
	if r.Class == exit.Success || len(r.Errors) == 0 {
		return nil
	}
	primary := r.Errors[0]
	for _, reported := range r.Errors {
		if reported.Class == r.Class {
			primary = reported
			break
		}
	}
	return &exit.ClassError{Class: r.Class, Err: primary}
}

// classOf returns the exit class of a deployment from the outcomes of
// its targeted servers and from what it had changed when it stopped: the
// first row of the table of CLI-029 that applies, with the outcomes of
// REL-034.
//
//   - A command that a signal ended has the class of the signal.
//   - Row 1: a server is partial or unknown, or the command left the
//     targeted servers on different releases: it brought some to the
//     release and not others. Class 5.
//   - Row 2: a stateful service was created, and a later step failed
//     before every targeted server served the release. Class 5.
//   - Row 3: the change is complete on every targeted server, and a later
//     step failed. Class 6.
//   - Row 6: the command failed or was refused, and nothing that is being
//     served changed. Class 1, or 4 for a refusal before any change.
//   - Row 7: every targeted server succeeded or is unchanged. Class 0.
//
// Rows 4 and 5 concern hook entries and "service stop", which a
// deployment does not have yet.
// The classes 2, 3 and 4 arise before any server is changed and do not
// combine with the outcomes of the servers: an operation that ended with
// such an error before any change has the class of that error.
//
// changed states that a change was made on a server, such as a release
// record, and stateful that a stateful service was created. first is the class of the error because of which the operation
// ended before its work was complete, or 0. later states that a later
// step failed (REL-031). signal is the signal because of which the
// operation did not complete its work, or zero.
func classOf(outcomes []output.ServerOutcome, changed, stateful bool, first exit.Class, later bool, signal stop.Signal) exit.Class {
	if signal != 0 {
		return signal.Class()
	}
	has := func(wanted ...output.ServerOutcome) bool {
		return slices.ContainsFunc(outcomes, func(outcome output.ServerOutcome) bool { return slices.Contains(wanted, outcome) })
	}
	behind := has(output.ServerFailed, output.ServerNotStarted)
	switch {
	case has(output.ServerPartial, output.ServerUnknown):
		return exit.Partial
	case (stateful || has(output.ServerSucceeded)) && behind:
		return exit.Partial
	case behind && !changed && (first == exit.Usage || first == exit.InvalidConfiguration || first == exit.Refused):
		return first
	case behind:
		return exit.Failed
	case later:
		return exit.LiveWithFailures
	default:
		return exit.Success
	}
}

// stateAfter states what is being served after a deployment, compared
// with before, from the outcomes of its targeted servers (CLI-023):
//
//   - unknown when it could not be established for a server;
//   - changed when every change of the plan was made;
//   - partial when some were made: a server reached the release, or a
//     service of a server was made current, and another server did not,
//     or a stateful service was created and a server did not reach the
//     release;
//   - unchanged when no service was made current and none is left without
//     its container.
func stateAfter(outcomes []output.ServerOutcome, stateful bool) output.StateAfter {
	count := map[output.ServerOutcome]int{}
	for _, outcome := range outcomes {
		count[outcome]++
	}
	behind := count[output.ServerFailed] + count[output.ServerNotStarted]
	switch {
	case count[output.ServerUnknown] > 0:
		return output.AfterUnknown
	case count[output.ServerPartial] > 0:
		return output.AfterPartial
	case (stateful || count[output.ServerSucceeded] > 0) && behind > 0:
		return output.AfterPartial
	case count[output.ServerSucceeded] > 0:
		return output.AfterChanged
	default:
		return output.AfterUnchanged
	}
}

// outcomeOf returns the outcome of the command in its JSON document, for
// its exit class (CLI-023). The classes 0, 4 and 5 have two outcomes
// each: unchanged when no server needed a change, declined when a
// confirmation was answered with no, and unknown when the state of a
// server could not be established.
func outcomeOf(class exit.Class, outcomes []output.ServerOutcome, declined bool) output.Outcome {
	switch {
	case class == exit.Success && !slices.Contains(outcomes, output.ServerSucceeded):
		return output.OutcomeUnchanged
	case class == exit.Refused && declined:
		return output.OutcomeDeclined
	case class == exit.Partial && slices.Contains(outcomes, output.ServerUnknown):
		return output.OutcomeUnknown
	}
	return output.OutcomeOf(class)
}

// outcomes returns the outcome of every targeted server.
func (d *deployment) outcomes() []output.ServerOutcome {
	outcomes := make([]output.ServerOutcome, 0, len(d.sites))
	for _, s := range d.sites {
		outcomes = append(outcomes, s.result.Outcome)
	}
	return outcomes
}

// class returns the exit class of the operation as far as it is decided.
func (d *deployment) class() exit.Class {
	first := exit.Success
	if d.first != nil {
		first = d.first.Class
	}
	var signal stop.Signal
	if d.halt != nil {
		signal = d.halt.Signal
	}
	if d.prune != nil {
		return pruneClass(d.outcomes(), d.prune.begun, first, d.later, signal)
	}
	if d.volumes != nil && signal == 0 && first == exit.Partial {
		// A server that was lost after its start entry, also where no
		// deletion had been requested on it (DAT-040).
		return exit.Partial
	}
	return classOf(d.outcomes(), d.changed, d.createdAny(), first, d.later, signal)
}

// result returns the result of the operation with the given exit class.
func (d *deployment) result(class exit.Class) Result {
	r := Result{
		Operation:  d.request.Operation,
		Version:    d.request.Plan.Release.Version,
		Class:      class,
		Outcome:    outcomeOf(class, d.outcomes(), d.declined),
		StateAfter: stateAfter(d.outcomes(), d.createdAny()),
		Plan:       d.plan,
		Errors:     slices.Clone(d.errors),
		FailedAt:   d.failedAt,
		Hooks:      d.request.Hooks.Results(),
	}
	if d.plan != nil {
		r.Release = d.plan.Decision.Release
		// The version of a rollback is that of the release, which its
		// records state.
		if r.Version == "" {
			r.Version = d.plan.Version
		}
	}
	r.Rollback = d.reversal
	for _, s := range d.sites {
		r.Servers = append(r.Servers, s.result)
	}
	environment := ""
	if d.request.Plan.Effective != nil {
		environment = d.request.Plan.Effective.Environment
	}
	r.Mixed, r.Next = settle(r.Release, r.Version, environment, r.Servers, d.rollback != nil)
	return r
}

// settle reports whether the targeted servers do not all have the same
// current release, and returns the two kinds of command that settle such
// a mixed state, with the server names filled in (REL-035): the
// deployment that continues the release on the servers that did not
// reach it (REL-037), and the rollback, with its release identifier,
// that returns the servers that reached it to the release that they had
// before (REL-038). Servers that had different releases before get one
// rollback each. After a rollback, the command that brings the other
// servers to the release is the rollback with its identifier.
func settle(release, version, environment string, servers []Server, rollback bool) (mixed bool, next []exit.Action) {
	if release == "" || len(servers) == 0 {
		return false, nil
	}
	var behind []string
	// The servers that the run brought to the release, by the release
	// that each had before, in the order of the servers.
	var befores []string
	returned := map[string][]string{}
	for _, server := range servers {
		switch {
		case server.CurrentUnknown || server.Current != release:
			behind = append(behind, server.Name)
		case server.Outcome == output.ServerSucceeded && !server.BeforeUnknown && server.Before != "" && server.Before != release:
			if _, seen := returned[server.Before]; !seen {
				befores = append(befores, server.Before)
			}
			returned[server.Before] = append(returned[server.Before], server.Name)
		}
	}
	if !differ(servers) {
		return false, nil
	}
	selection := ""
	if environment != "" && environment != config.DefaultEnvironment {
		selection = " --environment " + environment
	}
	switch {
	case len(behind) > 0 && rollback:
		next = append(next, exit.Action{
			Action:  "run the rollback again on the servers that did not reach the release",
			Command: "starshift rollback " + release + selection + " --servers " + strings.Join(behind, ","),
		})
	case len(behind) > 0:
		next = append(next, exit.Action{
			Action:  "continue the release on the servers that did not reach it",
			Command: "starshift deploy" + selection + " --version " + version + " --servers " + strings.Join(behind, ","),
		})
	}
	for _, before := range befores {
		next = append(next, exit.Action{
			Action:  "or return the servers that reached it to the release that they had before",
			Command: "starshift rollback " + before + selection + " --servers " + strings.Join(returned[before], ","),
		})
	}
	return true, next
}

// differ reports whether the servers do not all have the same current
// release. A release that is not known differs from every other.
func differ(servers []Server) bool {
	for _, server := range servers {
		if server.CurrentUnknown || server.Current != servers[0].Current || servers[0].CurrentUnknown {
			return true
		}
	}
	return false
}
