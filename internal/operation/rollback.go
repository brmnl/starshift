package operation

import (
	"context"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
)

// RollbackRequest is what a rollback is run from.
type RollbackRequest struct {
	// Operation is the operation identifier of the invocation, from
	// lock.NewOperation (STA-007).
	Operation string
	// Plan holds what the plan of the rollback is computed from, apart
	// from what the operation observes: the effective configuration, the
	// inventory, the targeted servers, the release that the command line
	// names, and the selection of services. The operation sets the
	// accounts that the servers report, the observations and the target
	// that it resolved. A plan of a dry run is no operation.
	Plan planner.RollbackRequest
	// LockWait is the value of --lock-wait: the time for which a held
	// lock is tried again. Zero means that a held lock refuses at once
	// (STA-010).
	LockWait time.Duration
	// Yes is the option --yes, which gives the confirmation. Without it
	// a rollback always shows its plan and asks before a lock is taken
	// (REL-038).
	Yes bool
	// AllowRouteHazard is the option --allow-ipv6-route-hazard, as for
	// Request.
	AllowRouteHazard bool
	// Answers is the standard input, from which the answer to the
	// question is read.
	Answers io.Reader
	// Servers reaches the servers.
	Servers Reach
	// Events takes the events of the operation and asks its question.
	Events Reporter
	// Clock is the time of the operation. Nil means the clock of the
	// system.
	Clock deploy.Clock
	// Credentials returns the credentials of a registry that a server is
	// asked to contact, for the pull of an image that a record names and
	// that the server does not hold. Nil means that no request carries
	// credentials.
	Credentials Credentials
	// Secrets resolves the secrets that the recorded definitions name, with
	// the values that the sources of the local configuration return at the
	// time of the rollback (docs/spec/12-secrets.md, SCT-026). Nil is the
	// value of a command whose records name none.
	Secrets Secrets
	// Engines is the record of the engine identities of the project. Nil
	// means that no identity is compared or recorded.
	Engines Engines
	// Redact returns a text that came from a container with every known
	// form of a resolved secret replaced (SCT-028). Nil leaves the text as
	// it is.
	Redact func(text string) string
	// Hooks holds the hook entries of the invocation. Nil means that no
	// entry runs: a configuration with entries is then refused.
	Hooks *Hooks

	// take takes the locks. Nil means lock.Take. Only the tests of this
	// package set it, to reach the locks of a run.
	take func(ctx context.Context, request lock.Request, servers []lock.Server) (*lock.Set, error)
}

// Rollback runs the rollback of the request on its targeted servers and
// returns its result (docs/spec/04-deployment-and-releases.md, REL-038).
// It brings the servers back to a release that succeeded on them
// earlier, from the release records on the servers: it builds nothing
// and takes no definition of a service from the configuration. It runs
// the phases of Deploy from lock to finalise, with the same batches,
// replacements, failure behaviour and exit classes, and reports as
// Deploy does.
//
//   - The target is the release that the request names, or the previous
//     release of the targeted servers, which must be one release. It is
//     resolved once; Result.Release and every proposal to run the
//     rollback again name its identifier.
//   - Before anything changes, with the lock held on every targeted
//     server, the checks of REL-039 are made: the source record, the
//     images, which are looked up and pulled where a server does not hold
//     them, the secrets that the recorded definitions name, which the
//     configuration must declare and give to the same service on the same
//     server and which are resolved, and the checks of the server. If one
//     fails on any server, the rollback ends with exit class 4 before any
//     service is touched, with every failed check reported.
//   - On each server it restores what the record of the release holds
//     for the selected services (REL-040), by the procedures of a
//     deployment, and writes a record of the kind rollback with the
//     identifier of the restored release. A server on which everything
//     matches and whose current release is the restored one is unchanged
//     and gets no record.
//
// The caller ends its presentation with Result.Final and exits with
// Result.Class. ctx is the context of the work of the invocation, as for
// Deploy.
func Rollback(ctx context.Context, request RollbackRequest) Result {
	plan := request.Plan
	d, err := begin(Request{
		Operation: request.Operation,
		Plan: planner.Request{
			Effective: plan.Effective,
			Inventory: plan.Inventory,
			Scope:     inventory.Scope{Servers: plan.Servers},
			Release:   planner.Release{Operator: plan.Operator, ToolVersion: plan.ToolVersion},
			Accounts:  plan.Accounts,
		},
		LockWait: request.LockWait,
		// A rollback always needs its confirmation.
		Confirm:     true,
		Yes:         request.Yes,
		Answers:     request.Answers,
		Servers:     request.Servers,
		Events:      request.Events,
		Clock:       request.Clock,
		Credentials: request.Credentials,
		Secrets:     request.Secrets,
		Engines:     request.Engines,
		Redact:      request.Redact,
		Hooks:       request.Hooks,
		take:        request.take,

		AllowRouteHazard: request.AllowRouteHazard,
	})
	d.rollback, d.services = &plan, slices.Clone(plan.Services)
	if err == nil && plan.DryRun {
		err = &inputError{field: "plan", problem: "the plan of a dry run changes nothing and is no operation"}
	}
	if err != nil {
		return d.invalid(err)
	}
	d.emit(output.OperationStarted{Servers: d.names(), Services: d.services, Release: plan.Release})
	d.run(ctx)
	return d.end(ctx)
}

// noun names the operation in a message: deployment or rollback.
func (d *deployment) noun() string {
	switch {
	case d.task != nil:
		return "run"
	case d.exec != nil:
		return "command"
	case d.remove != nil:
		return "removal"
	case d.prune != nil:
		return "clean-up"
	case d.volumes != nil:
		return "deletion"
	case d.serving != nil:
		return strings.TrimPrefix(string(d.serving.kind), "service ") + " of " + d.serving.request.Service
	case d.recovery != nil:
		return "recovery"
	case d.rollback != nil:
		return "rollback"
	}
	return "deployment"
}

// command returns the command that runs the operation again. For a
// rollback whose target is resolved it names the identifier of the
// target: only this form has the same effect however often it runs
// (REL-038).
func (d *deployment) command() string {
	switch {
	case d.remove != nil:
		return "starshift remove"
	case d.prune != nil:
		return "starshift prune"
	case d.volumes != nil:
		return d.volumes.command(d.volumes.request.Names)
	case d.serving != nil:
		return d.serving.again()
	case d.recovery != nil:
		return "starshift recover --hooks " + string(d.recovery.Hooks)
	case d.rollback == nil:
		return "starshift deploy"
	case d.reversal != nil:
		return d.reversal.Again()
	case d.target != "":
		return d.rollback.Command(d.target)
	}
	return "starshift rollback"
}

// worded returns an error as a rollback, a run of a task and the other
// commands report it. The errors of the run of a server and of the shared
// phases propose the next deployment; a rollback proposes itself, with the
// identifier of its target. The error of a deployment is returned as it
// is.
func (d *deployment) worded(e *exit.StructuredError) *exit.StructuredError {
	if d.rollback == nil && d.task == nil && d.remove == nil && d.prune == nil && d.volumes == nil && d.serving == nil && d.recovery == nil && d.exec == nil {
		return e
	}
	reported := *e
	reported.Next = slices.Clone(e.Next)
	words := strings.NewReplacer("deploy again", "run the rollback again", "limit the deployment", "limit the rollback")
	if d.task != nil {
		// A run of a task is a new run every time: no command continues
		// one.
		words = strings.NewReplacer("deploy again", "run the task again", "limit the deployment", "limit the run")
	}
	if d.remove != nil {
		// The same removal again observes what is left and completes it
		// (OPR-035).
		words = strings.NewReplacer("deploy again", "run the removal again", "limit the deployment", "limit the removal")
	}
	if d.prune != nil {
		words = strings.NewReplacer("deploy again", "run the clean-up again", "limit the deployment", "limit the clean-up")
	}
	if d.recovery != nil || d.volumes != nil || d.serving != nil {
		words = strings.NewReplacer("deploy again", "run the command again", "limit the deployment", "limit the command")
	}
	if d.exec != nil {
		// A command that runs again is a new one: no command continues it.
		words = strings.NewReplacer("or limit the deployment to the other servers with --servers, then deploy again", "or name another server of the service with --servers", "deploy again", "run the command again")
	}
	for i, next := range reported.Next {
		switch {
		case next.Command != "starshift deploy":
		case (d.exec != nil || d.serving != nil) && e.Code == exit.ServiceNotDeployed:
			// Here the deployment itself is what has to be done.
		case d.task != nil, d.exec != nil:
			reported.Next[i].Command = ""
		default:
			reported.Next[i].Command = d.command()
		}
		if d.serving != nil {
			reported.Next[i].Command = d.serving.request.Given.scoped(reported.Next[i].Command)
		}
		reported.Next[i].Action = words.Replace(next.Action)
	}
	return &reported
}
