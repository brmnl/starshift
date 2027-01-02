// Package operation runs a deployment and a rollback across their
// targeted servers, as docs/design/design.md, section 7, states it: the
// phases from lock to finalise of the command "deploy" for an existing
// version (docs/spec/04-deployment-and-releases.md, REL-012), and of the
// command "rollback" (REL-038). It connects what the other packages hold:
// the locks, the audit log, the planner, the run of a release on one
// server, and the output of a command.
//
// # The phases
//
// Deploy makes these steps, and ends with the finalise phase on every way
// out once it holds a lock:
//
//   - It reaches every targeted server, asks the engine of each for what
//     it reports about itself, as the first request to it, and checks the
//     server: the identity of its engine, the registries that the engine
//     lists as insecure, the requirements of the engine, what the server
//     provides to the fixed scripts, and its state directory
//     (docs/spec/02-servers-and-ssh.md, HST-032 to HST-037). A blocking
//     finding refuses the operation before a lock is taken.
//   - Where the request names its images by references, it has the
//     engine of one targeted server resolve each to its digest and
//     computes the manifest hash of the release
//     (docs/spec/03-build-and-images.md, IMG-028).
//   - Without the option --yes it reads the targeted servers without a
//     lock and computes the plan. A plan that needs a confirmation is
//     shown, and the question is asked, before a lock is taken (REL-013,
//     docs/spec/15-cli-and-output.md, CLI-014). A question that waits
//     for its answer ends when the work of the invocation ends.
//   - lock: it reaches every targeted server, takes the lock of the
//     project and environment on all of them or on none
//     (docs/spec/05-state-locking-and-recovery.md, STA-009), and appends
//     the start entry to the audit log of each (STA-025).
//   - preflight: it compares the networks of the project with their
//     options (docs/spec/11-networking.md, NET-003), reads the release
//     records of every server, decides the release, compares every
//     selected service with what its server holds, and computes and shows
//     the plan. A plan that was confirmed before the lock is checked
//     against the plan that is computed under it. It then makes sure that
//     every server holds every image from which a container is created
//     there, pulling what is absent (IMG-042), and resolves the secrets of
//     those containers and of the hook entries that will run
//     (docs/spec/12-secrets.md, SCT-013). Last, it runs the entries of the
//     hook point pre-deploy. No service has been touched up to here.
//   - prepare: it writes the pending release record on every server on
//     which the plan holds a change (REL-005), and creates the default
//     network of the project where a server holds none (NET-002). It then
//     creates the stateful services that the servers lack, before an
//     application service on any server is touched (REL-023).
//   - rollout: it rolls out the servers in the batches of the plan. The
//     servers of a batch are processed at the same time, each by its own
//     run. Before the first batch it runs the entries of pre-switch, each
//     under the gate of the release on every targeted server (HKS-015),
//     and the entries of pre-batch and post-batch frame the batch
//     (docs/spec/13-hooks.md, HKS-012). After a server that did not
//     succeed, its batch runs to its end and no later batch starts: the
//     records of the servers of later batches are closed as not started
//     (REL-028).
//   - finalise: it applies the retention on every server whose record is
//     succeeded, appends the end entry to the audit log of every server,
//     and releases the locks. After it, without a lock, the entries of
//     post-deploy run when the outcome is succeeded or unchanged. The
//     entries of on-failure and finally belong to the command, which runs
//     them with Hooks.Close when the operation has returned.
//
// A server on which the plan holds no change takes no part in the
// prepare and rollout phases and gets no record (REL-019).
//
// # When the work of the invocation ends
//
// A signal and the limit of the option --timeout end the context that
// Deploy is given (package stop). No further phase, batch or server
// begins then, a service in hand is brought to the end that package
// deploy states, and the finalise phase still closes the audit log and
// releases the locks (REL-033, CLI-032). The locks do not end with that
// context: they are held until they are released.
//
// # A rollback
//
// Rollback is a deployment whose input is a stored record (REL-038): it
// runs the same phases by the same functions, and differs in these
// places. It reads every release record of a server, because it restores
// from a record that can lie below the record of the current release.
// Its plan is that of planner.PrepareRollback: the target, the checks of
// REL-039 and, per server, the stored definitions of the release. A
// check that fails on any server refuses the rollback before a record is
// written. Without the option --yes it always shows its plan and asks
// before a lock is taken, and the plan that it computes under the lock
// must hold nothing that was not shown. Its release records have the kind
// rollback and the identifier of the restored release, and its audit
// entries the kind rollback.
//
// # The run of a task
//
// Task runs a named task or an ad hoc command in a new container on each
// selected server (docs/spec/10-tasks-and-commands.md). It shares with a
// deployment how the servers are reached and checked, how the locks are
// taken and released, and the audit log, and it has none of the phases of
// a release: it reads the image of the base service, renders the
// definition of the container from the configuration, resolves its
// secrets, creates and starts the container under the lock, releases the
// lock, and waits for the end of the task without it. It writes no
// release record and changes no service.
//
// # A removal
//
// Remove removes what was deployed of a project and environment
// (docs/spec/14-operations.md, OPR-030 to OPR-035; design, section 9.2).
// It shares with a deployment how the servers are reached and checked,
// how the locks are taken and released, and the audit log, and it has
// none of the phases of a release: it observes every targeted server
// without a lock, computes the impact plan of package removal, shows it
// and asks for its confirmation, takes the locks, computes the plan
// again, and then removes the services, the task containers and, in the
// project scope, the networks, the images and the state, one server after
// another. It writes no release record. The removal of a stateful
// service and the withdrawal of routes are not built and are refused
// before anything changes.
//
// # What is not built yet
//
// The operation carries out what the planner plans: application services
// without a route, with an existing version. A plan that holds a service
// of a later milestone, the removal of a service, or pre-switch
// entries with in: release is refused before anything changes: the operation never acts
// on what is not planned. A stateful service that its server lacks is
// created from the configuration or from its record, and every other one
// is left as it is: none is updated. Of the output of a container that failed
// (docs/spec/14-operations.md, OPR-028) the operation shows the kept log
// tail, and not the state, the readiness checks and the timing. A server
// that was not set up is refused with the finding of its state directory;
// the capacity check and the check of needed services that a run does not
// replace are not made.
//
// A rollback shares the phases, so it makes the checks of the servers.
// It looks every image of the records up on its server when it computes
// its plan, pulls what a server does not hold in the preflight phase, and
// takes the readiness check of a restored container from what its image
// declares. It delivers the secrets that a recorded definition names,
// with the values of the time of the rollback, where the configuration
// gives each to the same service on the same server
// (docs/spec/12-secrets.md, SCT-026). A rollback runs the hook points of a
// deployment without pre-switch. It restores no route, removes no service
// and leaves every stateful service as it is.
// "recover --abort" is not built.
package operation

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/handoff"
	"github.com/brmnl/starshift/internal/hook"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
)

// Reach gives an operation its way to the servers of the inventory. A
// command creates one for its invocation and closes what it opened after
// the operation has returned.
type Reach interface {
	// Server returns the named server of the inventory as the operation
	// reaches it. An error means that the server cannot be reached; an
	// *exit.StructuredError is reported as it is.
	Server(ctx context.Context, server inventory.Server) (Link, error)
}

// Link is one server as an operation reaches it.
type Link struct {
	// Engine is the Docker Engine of the server.
	Engine engine.Engine
	// Runner runs the fixed scripts on the server and starts its lock
	// sessions.
	Runner lock.Runner
	// Account is the account under which the operation works on the
	// server, as the server reports it. The holder of a lock and the
	// audit log name it.
	Account string
	// Root is the absolute path of the state directory. An empty Root
	// means state.Dir.
	Root string
	// Socket is the path of the socket of the engine on the server, which
	// the checks of the server look at. An empty Socket means the socket
	// of docs/spec/02-servers-and-ssh.md, HST-032.
	Socket string
	// Forward adds and cancels the forwarding to the local registry on the
	// shared connection to the server. Nil is the value of a server that
	// is reached without one; a delivery through the local registry to it
	// fails.
	Forward Forwarder

	// clock is the time of the procedures on the server. Nil means the
	// clock of the operation. Only the tests of this package set it: a
	// model server has a clock of its own.
	clock deploy.Clock
}

// Reporter takes the events of an operation and asks its questions. An
// *output.Run is one. It is used by several goroutines.
type Reporter interface {
	// Emit takes an event.
	Emit(e output.Event)
	// Confirm prints the impact of a confirmation and obtains the answer.
	// The operation proceeds exactly when the error is nil. A question
	// that waits for its answer ends when ctx ends, with an error.
	Confirm(ctx context.Context, c output.Confirmation, stdin io.Reader) (output.Answer, error)
}

// Request is what a deployment is run from.
type Request struct {
	// Operation is the operation identifier of the invocation, from
	// lock.NewOperation (STA-007).
	Operation string
	// Plan holds what the plan is computed from, apart from what the
	// operation observes: the effective configuration, the inventory, the
	// scope, the options and the release. The operation sets the mode,
	// the time, the accounts that the servers report and the
	// observations.
	Plan planner.Request
	// LockWait is the value of --lock-wait: the time for which a held
	// lock is tried again. Zero means that a held lock refuses at once
	// (STA-010).
	LockWait time.Duration
	// Confirm states that the environment demands a confirmation of
	// every change (docs/spec/01-configuration.md, CFG-025).
	Confirm bool
	// Yes is the option --yes, which gives the confirmation of the plan.
	Yes bool
	// Answers is the standard input, from which the answer to a question
	// is read.
	Answers io.Reader
	// Servers reaches the servers.
	Servers Reach
	// Events takes the events of the operation and asks its questions.
	Events Reporter
	// Clock is the time of the operation: the pause between two batches
	// and every duration come from it. Nil means the clock of the system.
	Clock deploy.Clock
	// Images names the image of every enabled application service, and of
	// every enabled stateful service on a targeted server, as the
	// configuration and the command line state it. The operation has the
	// engine of one targeted server resolve each to its digest before the
	// lock phase, fixes the image set and computes the manifest hash, and
	// so completes Plan.Release (docs/spec/03-build-and-images.md,
	// IMG-028, IMG-029). Without it, Plan.Release holds the images by
	// their digests and the manifest hash already.
	Images []Image
	// Credentials returns the credentials of a registry that a server is
	// asked to contact. Nil means that no request carries credentials.
	Credentials Credentials
	// Delivery is the local registry that holds the images of Images that
	// name its registry address, or nil for an operation that delivers no
	// image through the local registry (IMG-032).
	Delivery Delivery
	// Secrets resolves the secrets of the containers that the operation
	// creates. Nil is the value of a command whose definitions name none.
	Secrets Secrets
	// Engines is the record of the engine identities of the project. Nil
	// means that no identity is compared or recorded.
	Engines Engines
	// Ingress states what the command knows about the shared ingress: the
	// settings of one that the operation creates, and the image of the
	// project.
	Ingress Ingress
	// AllowRouteHazard is the option --allow-ipv6-route-hazard: the
	// finding of NET-036 is then a warning.
	AllowRouteHazard bool
	// Redact returns a text that came from a container with every known
	// form of a resolved secret replaced (docs/spec/12-secrets.md,
	// SCT-028). Nil leaves the text as it is.
	Redact func(text string) string
	// Hooks holds the hook entries of the invocation. Nil means that no
	// entry runs: a configuration with entries is then refused.
	Hooks *Hooks

	// take takes the locks. Nil means lock.Take. Only the tests of this
	// package set it, to reach the locks of a run.
	take func(ctx context.Context, request lock.Request, servers []lock.Server) (*lock.Set, error)
}

// site is one targeted server during an operation. Its fields are used
// by the goroutine that works on the server, and by the goroutine of the
// operation while no other one runs.
type site struct {
	server inventory.Server
	link   Link
	// reached is the server as the run of a release reaches it. Before
	// the locks are taken it only reads.
	reached *deploy.Server
	guard   *lock.Guard
	// audited states that the start entry was appended to the audit log
	// of the server, and began is the time at which the work under the
	// lock began there.
	audited bool
	began   time.Time
	// volumes holds what the entries of the audit log of the server name
	// for "volume remove": in the start entry the volumes that are to be
	// deleted, and in the end entry those that were.
	volumes []string
	// records is what the release records of the server state, and
	// rollout the run of the release on the server, once it is opened.
	// history holds every release record of the server, which only a
	// rollback reads.
	records deploy.Records
	// gates is what the server records of the pre-switch entries.
	gates   deploy.Gates
	history deploy.History
	rollout *deploy.Rollout
	// told holds the services whose end the run of the server reported
	// while it worked. The mutex guards it: services can end at the same
	// time.
	telling sync.Mutex
	told    map[string]bool
	// ended states that the end of the work of the invocation ended the
	// run of the server before every service was handled.
	ended bool
	// result is the result of the server, and finished states that its
	// outcome is decided and reported.
	result   Server
	finished bool
	// observed is what the checks of the server were made from.
	observed check.Observed
	// networkMissing states that the server holds no default network of
	// the project and environment: the prepare phase creates it.
	networkMissing bool
	// held holds every network of the server, as the preflight phase listed
	// them.
	held []engine.Network
	// volumesMissing holds the application services of the run with a
	// managed volume that the server lacks: the prepare phase creates
	// those volumes.
	volumesMissing []deploy.Service
	// images holds the images of the run that the server holds, by their
	// references, as the preflight phase read them, and secrets the names
	// of the secrets that the configuration gives to a service on the
	// server.
	images  map[string]engine.Image
	secrets map[string]bool
	// stateful holds what the last comparison of each stateful service of
	// the server found, by the name of the service.
	stateful map[string]deploy.StatefulComparison
	// edge is what the operation holds about the ingress of the server,
	// or nil where it does not use the ingress.
	edge *edge
}

// deployment is one run of Deploy or of Rollback.
type deployment struct {
	request Request
	// rollback is what the plan of a rollback is computed from, or nil
	// for a deployment. reversal is the plan of the rollback that was
	// computed under the lock, and target the release that a plan of the
	// rollback resolved, or empty.
	rollback *planner.RollbackRequest
	reversal *planner.Rollback
	target   string
	// task is the request of the command "run", or nil: the run of a task
	// shares the reach of the servers, their checks, the locks and the
	// audit log with a deployment, and none of its phases.
	task *TaskRequest
	// remove is the request of the command "remove", or nil: a removal
	// shares the reach of the servers, their checks, the locks and the
	// audit log with a deployment, and none of its phases.
	remove *RemoveRequest
	// prune is the run of the command "prune", or nil. It shares the same.
	prune *pruner
	// volumes is the run of the command "volume remove", or nil. It
	// shares the same.
	volumes *volumeRemover
	// serving is the run of a command for one service, or nil. It shares
	// the same.
	serving *serving
	// recovery is the request of the command "recover", or nil. It shares
	// with a deployment what a removal shares with it.
	recovery *RecoverRequest
	// exec is the request of the command "exec", or nil: a command in a
	// container shares the reach of its server, the checks of the server
	// and the audit log with a deployment, takes no lock and has none of
	// its phases.
	exec      *ExecRequest
	clock     deploy.Clock
	namespace state.Namespace
	sites     []*site
	services  []string
	// others holds the servers of the inventory that the operation does
	// not target and whose lock it takes as well, because it creates a
	// stateful service for the first time (DAT-044). Nothing on them is
	// changed. They are given up when the service was created. joined
	// says in words which creations need them, and unreleased holds the
	// failures of giving them up.
	others     []*site
	joined     string
	unreleased map[string]*lock.ReleaseError
	// connected states that every targeted server was reached and passed
	// the checks that precede every other request. record holds the engine
	// identities that the project has no record of, by the name of their
	// server.
	connected bool
	record    map[string]string
	// resolved states that the image set of the operation is fixed.
	// sources holds the registry of every image of the set by its
	// reference, and auths the credentials that were resolved for a
	// registry. mu guards both and the images of the sites while the
	// servers are processed at the same time.
	// withheld holds, by the name of a stateful service that its server
	// holds already, the refusal of its configured image: it is reported
	// only when the service turns out to be created from that image.
	// unchecked names those of them whose image has no digest.
	resolved  bool
	withheld  map[string]*exit.StructuredError
	unchecked map[string]bool
	mu        sync.Mutex
	sources   map[string]string
	auths     map[string]engine.RegistryAuth
	// platforms holds the platforms of every image whose registry named
	// them, by its reference.
	platforms map[string][]string
	// set holds the locks, and endHold ends the context under which they
	// are held.
	set     *lock.Set
	endHold context.CancelCauseFunc
	// phase is the phase in progress, or empty.
	phase output.Phase
	plan  *planner.Plan
	// errors holds every error that the operation reported, in the order
	// of their report, and first the one because of which it ended before
	// its work was complete.
	errors []*exit.StructuredError
	first  *exit.StructuredError
	// changed states that a change was made, or may have been made, on a
	// server. later states that a later step failed (REL-031). declined
	// states that a confirmation was declined.
	changed  bool
	later    bool
	declined bool
	// halt is the reason for which the work of the invocation ended
	// before the operation was complete, or nil, and haltPhase the phase
	// in which nothing further began.
	halt      *stop.EndError
	haltPhase output.Phase
	// failedAt is the phase or the hook point at which the operation
	// failed first, or empty.
	failedAt string
}

// unlocked is the lock of a server on which the operation holds none: it
// refuses every change. The server is read through it before the locks
// are taken.
type unlocked struct {
	server string
}

func (u unlocked) Check(context.Context) error {
	return &lock.NotLockedError{Server: u.server}
}

func (u unlocked) MakeDir(context.Context, string) error {
	return &lock.NotLockedError{Server: u.server}
}

func (u unlocked) WriteFile(context.Context, string, []byte) error {
	return &lock.NotLockedError{Server: u.server}
}

func (u unlocked) RemoveFile(context.Context, string) error {
	return &lock.NotLockedError{Server: u.server}
}

func (u unlocked) RemoveDirectory(context.Context, string) error {
	return &lock.NotLockedError{Server: u.server}
}

// silent is the reporter of a request that names none: it drops every
// event and can ask no question.
type silent struct{}

func (silent) Emit(output.Event) {}

func (silent) Confirm(ctx context.Context, c output.Confirmation, _ io.Reader) (output.Answer, error) {
	return output.AskContext(ctx, c, false, nil, io.Discard)
}

// Deploy runs the deployment of the request on its targeted servers and
// returns its result. It reports the targets of the operation, then
// every phase, step, warning and error to the reporter of the request
// while it works, and the outcome of every targeted server. The caller
// ends its presentation with Result.Final and exits with Result.Class.
//
// ctx is the context of the work of the invocation: a signal and the
// limit of --timeout end it with the reason of package stop, and the
// operation then stops in an orderly way.
func Deploy(ctx context.Context, request Request) Result {
	d, err := begin(request)
	if err != nil {
		return d.invalid(err)
	}
	d.emit(output.OperationStarted{Servers: d.names(), Services: d.services, Version: request.Plan.Release.Version})
	d.run(ctx)
	return d.end(ctx)
}

// invalid returns the result of an operation whose request is not valid:
// nothing was begun.
func (d *deployment) invalid(err error) Result {
	d.fail(d.internal(err))
	for _, s := range d.sites {
		d.finish(s, output.ServerNotStarted, "")
	}
	return d.result(exit.Failed)
}

// begin checks a request and returns its run. With an error the run only
// reports.
func begin(request Request) (*deployment, error) {
	d := &deployment{
		request: request, clock: request.Clock, sources: map[string]string{}, auths: map[string]engine.RegistryAuth{}, platforms: map[string][]string{},
		withheld: map[string]*exit.StructuredError{}, unchecked: map[string]bool{},
	}
	if d.clock == nil {
		d.clock = deploy.SystemClock{}
	}
	if d.request.Events == nil {
		d.request.Events = silent{}
	}
	if d.request.take == nil {
		d.request.take = lock.Take
	}
	for _, server := range request.Plan.Scope.Servers {
		// The current release of a server is not known before it is read.
		result := Server{Name: server.Name, BeforeUnknown: true, CurrentUnknown: true}
		d.sites = append(d.sites, &site{
			server: server, result: result, told: map[string]bool{},
			images: map[string]engine.Image{}, secrets: map[string]bool{}, stateful: map[string]deploy.StatefulComparison{},
		})
	}
	for _, service := range request.Plan.Scope.Services {
		if !service.Stateful {
			d.services = append(d.services, service.Name)
		}
	}
	switch {
	case request.Servers == nil:
		return d, &inputError{field: "servers", problem: "nothing reaches the servers"}
	case !state.ValidOperation(request.Operation):
		return d, &inputError{field: "operation", problem: "the operation identifier has not its form"}
	case request.Plan.Effective == nil || request.Plan.Effective.Document == nil || request.Plan.Inventory == nil:
		return d, &inputError{field: "plan", problem: "the effective configuration or the inventory is missing"}
	case len(d.sites) == 0:
		return d, &inputError{field: "plan", problem: "no server is targeted"}
	case request.LockWait < 0:
		return d, &inputError{field: "lock wait", problem: "the duration is negative"}
	}
	namespace, err := namespaceOf(request.Plan.Effective)
	if err != nil {
		return d, err
	}
	d.namespace = namespace
	return d, nil
}

// namespaceOf returns the project and environment of an effective
// configuration.
func namespaceOf(effective *config.Effective) (state.Namespace, error) {
	project := ""
	if entry, found := effective.Document.Entry("project"); found && entry.Value != nil {
		project = entry.Value.Text
	}
	return state.NewNamespace(project, effective.Environment)
}

// inputError reports a value of a request that is not valid. It is an
// error of the calling code.
type inputError struct {
	field   string
	problem string
}

func (e *inputError) Error() string {
	return "operation: " + e.field + ": " + e.problem
}

// names returns the names of the targeted servers in the order of the
// inventory.
func (d *deployment) names() []string {
	names := make([]string, 0, len(d.sites))
	for _, s := range d.sites {
		names = append(names, s.server.Name)
	}
	return names
}

// site returns the site of a server.
func (d *deployment) site(name string) *site {
	for _, s := range slices.Concat(d.sites, d.others) {
		if s.server.Name == name {
			return s
		}
	}
	return nil
}

// emit gives an event to the reporter.
func (d *deployment) emit(e output.Event) {
	d.request.Events.Emit(e)
}

// fail reports an error and keeps it. The first error is the one because
// of which the operation ended before its work was complete. The failure
// of a later step is none: it changes no outcome (REL-031).
func (d *deployment) fail(e *exit.StructuredError) {
	e = d.beside(d.worded(e))
	if e.Scope.Operation == "" {
		e.Scope.Operation = d.request.Operation
	}
	if d.failedAt == "" {
		d.failedAt = e.Scope.Phase
		if d.failedAt == "" {
			d.failedAt = string(d.phase)
		}
	}
	d.errors = append(d.errors, e)
	if d.first == nil && e.Class != exit.LiveWithFailures {
		d.first = e
	}
	d.emit(output.Errored{Err: e})
}

// begins reports the start of a phase.
func (d *deployment) begins(phase output.Phase) {
	d.phase = phase
	d.emit(output.PhaseStarted{Phase: phase})
}

// ends reports the end of the phase in progress. done states that the
// phase did what it was to do.
func (d *deployment) ends(done bool) bool {
	state := output.StateFailed
	if done {
		state = output.StateDone
	}
	d.emit(output.PhaseFinished{Phase: d.phase, State: state})
	d.phase = ""
	return done
}

// stopped reports whether the work of the invocation has ended, by a
// signal or by the limit of --timeout. The caller begins nothing further
// then, and the operation has not completed its work. The first call
// that finds the end keeps the phase in which nothing further began; the
// operation reports the end once, when it knows the outcome of every
// server.
func (d *deployment) stopped(ctx context.Context) bool {
	reason, ended := stop.Reason(ctx)
	if !ended {
		return false
	}
	if d.halt == nil {
		d.halt, d.haltPhase = reason, d.phase
		if d.haltPhase == "" {
			d.haltPhase = output.PhaseLock
		}
	}
	return true
}

// each runs f for every given site at the same time, waits for all, and
// returns the error of each in the order of the sites.
func each(sites []*site, f func(s *site) error) []error {
	errs := make([]error, len(sites))
	var work sync.WaitGroup
	for index, s := range sites {
		work.Go(func() { errs[index] = f(s) })
	}
	work.Wait()
	return errs
}

// run makes the phases from the reading of the servers to the rollout.
// It returns when the operation has done its work or cannot continue;
// end makes the finalise phase in both cases.
func (d *deployment) run(ctx context.Context) {
	var shown *computed
	asked := false
	// The image set is fixed before the lock phase: the engine of one
	// targeted server resolves the references (IMG-028).
	if len(d.request.Images) > 0 && (!d.connect(ctx) || !d.resolve(ctx)) {
		return
	}
	if !d.request.Yes {
		// The servers are read without a lock, so that a plan that needs
		// a confirmation is shown before a lock is taken (REL-013).
		if !d.connect(ctx) {
			return
		}
		plan, observed := d.observe(ctx)
		if !observed {
			return
		}
		impact := plan.impact()
		needed := impact.Needed || d.request.Confirm
		if needed || len(d.unbuilt(plan.plan)) > 0 {
			d.emit(output.Notice{Text: plan.text()})
		}
		if !d.checked(plan) || !d.built(plan.plan) {
			return
		}
		// A first creation that another server refuses is refused before
		// its plan is confirmed (DAT-044).
		if first := d.creations(); !d.join(ctx, first) || !d.sole(ctx, first) {
			return
		}
		if needed {
			answer, err := d.request.Events.Confirm(ctx, handoff.Confirmation(impact, false), d.request.Answers)
			if err != nil {
				if d.stopped(ctx) {
					// A signal or the limit of --timeout ended the
					// question before it was answered: nothing was
					// confirmed, no lock is taken and nothing is changed
					// (REL-033, CLI-032).
					return
				}
				d.declined = answer == output.AnswerNo
				d.fail(d.refusal(err))
				return
			}
			asked = true
		}
		shown = &plan
	} else if first, read := d.foreseen(ctx); !read || !d.join(ctx, first) {
		return
	}
	if !d.lock(ctx) {
		return
	}
	if !d.preflight(ctx, shown, asked) {
		return
	}
	if d.plan.Unchanged() {
		// Nothing needed to change (REL-019).
		for _, phase := range []output.Phase{output.PhasePrepare, output.PhaseRollout} {
			d.emit(output.PhaseFinished{Phase: phase, State: output.StateSkipped})
		}
		return
	}
	if !d.prepare(ctx) {
		return
	}
	d.rollout(ctx)
}

// connect reaches every targeted server, all at the same time. It
// reports one error for each server that cannot be reached (REL-029).
func (d *deployment) connect(ctx context.Context) bool {
	if d.connected {
		return true
	}
	d.connected = d.contact(ctx, d.sites, d.registries())
	return d.connected
}

// contact reaches the given servers, all at the same time, and checks
// them. The engines are asked to contact the given registries.
func (d *deployment) contact(ctx context.Context, sites []*site, registries []string) bool {
	if d.stopped(ctx) {
		return false
	}
	for _, s := range sites {
		d.emit(output.StepStarted{Place: output.Place{Phase: d.phase, Server: s.server.Name}, Step: output.StepConnect})
	}
	errs := each(sites, func(s *site) error {
		link, err := d.request.Servers.Server(ctx, s.server)
		if err == nil && (link.Engine == nil || link.Runner == nil) {
			err = &inputError{field: "servers", problem: "the engine or the runner of " + s.server.Name + " is missing"}
		}
		if err != nil {
			return err
		}
		s.link = link
		s.reached = d.reach(s, unlocked{server: s.server.Name}, unlocked{server: s.server.Name})
		return nil
	})
	reached := true
	for index, s := range sites {
		state := output.StateDone
		if errs[index] != nil {
			state, reached = output.StateFailed, false
		}
		d.emit(output.StepFinished{Place: output.Place{Phase: d.phase, Server: s.server.Name}, Step: output.StepConnect, State: state})
	}
	if !reached && d.stopped(ctx) {
		// The end of the work of the invocation ended the attempts: no
		// server is reported as one that cannot be reached.
		return false
	}
	for index, s := range sites {
		if errs[index] != nil {
			d.fail(d.unreachable(s.server.Name, errs[index]))
		}
	}
	// The engine of every server is asked first for what it reports
	// about itself (HST-034), and the server is checked before it is
	// observed and before its lock is taken (HST-033, HST-037).
	return reached && d.identify(ctx, sites, registries) && d.inspect(ctx, sites)
}

// reach returns a server as the run of a release reaches it, with the
// given lock.
func (d *deployment) reach(s *site, held deploy.Lock, directory deploy.Directory) *deploy.Server {
	clock := s.link.clock
	if clock == nil {
		clock = d.clock
	}
	root := s.link.Root
	if root == "" {
		root = state.Dir
	}
	reached := &deploy.Server{
		Name:      s.server.Name,
		Engine:    s.link.Engine,
		Lock:      held,
		Directory: directory,
		Reader:    script.Reader{Runner: s.link.Runner, Root: root},
		Clock:     clock,
		Operation: d.request.Operation,
		Watch:     d.watch(s),
		Auth:      d.auth,
		Paths: func(ctx context.Context, paths []string) (map[string]script.Path, error) {
			return script.ReadPaths(ctx, s.link.Runner, paths)
		},
	}
	// The shared ingress of the server, which a service with a route
	// needs, and the server-wide lock where the operation holds its lock.
	reached.Ingress = &ingress.Server{
		Name:      s.server.Name,
		Engine:    s.link.Engine,
		Lock:      held,
		Directory: directory,
		Reader:    reached.Reader,
		Clock:     clock,
		Operation: d.request.Operation,
		Root:      root,
		Auth:      d.auth,
		ACME:      d.request.Ingress.ACME,
	}
	if wide, ok := held.(deploy.ServerWide); ok {
		// The services of the operation take it one after another.
		reached.Wide = newTurns(wide)
	}
	return reached
}

// tell notes that the run of the server reported the end of a service.
func (s *site) tell(service string) {
	s.telling.Lock()
	defer s.telling.Unlock()
	s.told[service] = true
}

// wasTold reports whether the run of the server reported the end of a
// service.
func (s *site) wasTold(service string) bool {
	s.telling.Lock()
	defer s.telling.Unlock()
	return s.told[service]
}

// watch returns what the run of a server tells its progress to: the
// events of the services and of their steps, in the rollout phase, and
// for the stateful services in the prepare phase.
func (d *deployment) watch(s *site) func(deploy.Progress) {
	return func(p deploy.Progress) {
		place := output.Place{Phase: d.working(), Server: s.server.Name, Service: p.Service}
		switch {
		case len(p.Output) > 0:
			// The output of a new container that failed, with every
			// known form of a resolved secret replaced (OPR-028, SCT-028).
			text := string(p.Output)
			if d.request.Redact != nil {
				text = d.request.Redact(text)
			}
			for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
				d.emit(output.ContainerOutput{Place: place, Container: p.Container, Stream: "output", Line: line})
			}
		case p.Step == "" && !p.Ended:
			d.emit(output.ServiceStarted{Place: place})
		case p.Step == "":
			s.tell(p.Service)
			d.emit(output.ServiceFinished{Place: place, Outcome: serviceOutcome(p.Result)})
		case !p.Ended:
			started := output.StepStarted{Place: place, Step: output.Step(p.Step), Limit: p.Limit}
			if started.Step == output.StepWaitReady {
				started.Waits = "readiness"
			}
			d.emit(started)
		default:
			d.emit(output.StepFinished{Place: place, Step: output.Step(p.Step), State: stateOf(p.Err)})
		}
	}
}

// working returns the phase in which the runs of the servers work: the
// prepare phase while it is in progress, and otherwise the rollout phase.
// The phase does not change while a run works.
func (d *deployment) working() output.Phase {
	if d.phase == output.PhasePrepare {
		return output.PhasePrepare
	}
	return output.PhaseRollout
}

// computed is a plan as the phases of an operation use it: the plan in
// the form of the plan of a deployment, and for a rollback what only a
// rollback states.
type computed struct {
	plan     *planner.Plan
	rollback *planner.Rollback
}

// text returns the plan as the text that the command shows.
func (c computed) text() string {
	if c.rollback != nil {
		return c.rollback.Text()
	}
	return c.plan.Text()
}

// impact returns the impact of the plan for its confirmation. A rollback
// always needs one (REL-038).
func (c computed) impact() planner.Impact {
	if c.rollback != nil {
		return c.rollback.Impact()
	}
	return c.plan.Impact()
}

// notice returns the event that shows the plan in the preflight phase.
func (c computed) notice() output.Notice {
	if c.rollback != nil {
		return handoff.RollbackNotice(c.rollback)
	}
	return handoff.Notice(c.plan)
}

// confirmed checks the plan, which was computed under the lock, against
// the plan that was shown before the confirmation (REL-013, REL-038).
func (c computed) confirmed(shown *computed) error {
	if c.rollback != nil {
		return planner.RollbackConfirmed(shown.rollback, c.rollback)
	}
	return planner.Confirmed(shown.plan, c.plan)
}

// accounts returns the effective account of every server: those that
// the request states, and those that the servers report.
func (d *deployment) accounts() map[string]string {
	accounts := map[string]string{}
	for name, account := range d.request.Plan.Accounts {
		accounts[name] = account
	}
	for _, s := range d.sites {
		if s.link.Account != "" {
			accounts[s.server.Name] = s.link.Account
		}
	}
	return accounts
}

// observe reads the release records of every targeted server, computes
// the plan of the operation from them and from the comparison of every
// selected service with what its server holds, and returns the plan. It
// changes nothing. It reports one error for each server that could not
// be observed.
func (d *deployment) observe(ctx context.Context) (computed, bool) {
	if d.stopped(ctx) {
		return computed{}, false
	}
	var plan computed
	var planned bool
	if d.rollback != nil {
		plan, planned = d.restoring(ctx)
	} else {
		plan, planned = d.deploying(ctx)
	}
	if !planned {
		return computed{}, false
	}
	// The plan states what each server holds before the run.
	for _, server := range plan.plan.Servers {
		result := &d.site(server.Name).result
		result.Batch = server.Batch
		result.Before, result.BeforeUnknown = server.Current, server.CurrentUnknown
		result.Current, result.CurrentUnknown = server.Current, server.CurrentUnknown
		result.Stateful = nil
		for _, stateful := range server.Stateful {
			result.Stateful = append(result.Stateful, Stateful{
				Name: stateful.Name, Action: stateful.Action, Left: stateful.Left, NotApplied: slices.Clone(stateful.Differs),
			})
		}
	}
	return plan, true
}

// deploying computes the plan of a deployment: it reads the release
// records of every targeted server down to the record of the current
// release, decides the release, and compares every selected service.
func (d *deployment) deploying(ctx context.Context) (computed, bool) {
	request := d.request.Plan
	request.Mode = planner.ModeDeploy
	request.Accounts = d.accounts()
	request.Observed = map[string]planner.Observation{}
	// refusal returns the refusal that the planner states for a
	// deployment of which a server was not observed.
	refusal := func(causes map[string]string) error {
		for _, s := range d.sites {
			request.Observed[s.server.Name] = handoff.Observation(s.records)
			if cause, missing := causes[s.server.Name]; missing {
				request.Observed[s.server.Name] = planner.Observation{Unobserved: true, Cause: cause}
			}
		}
		request.Now = d.clock.Now()
		_, err := planner.Prepare(request)
		return err
	}
	errs := each(d.sites, func(s *site) error {
		records, err := s.reached.Records(ctx, d.namespace)
		if err != nil {
			return err
		}
		s.records = records
		s.gates, err = s.reached.Gates(ctx, d.namespace)
		return err
	})
	if !d.observed(errs, refusal) || !d.settled() {
		return computed{}, false
	}
	for _, s := range d.sites {
		request.Observed[s.server.Name] = handoff.Observation(s.records)
	}
	var draft *planner.Draft
	for attempt := 1; ; attempt++ {
		request.Now = d.clock.Now()
		prepared, err := planner.Prepare(request)
		if err != nil {
			d.fail(d.planning(err))
			return computed{}, false
		}
		draft = prepared
		if !draft.Decision.Taken {
			break
		}
		// The identifier of the new release is taken: the operation
		// waits one second and decides again (REL-001).
		if attempt == identifierAttempts {
			d.fail(d.internal(&inputError{field: "release", problem: "the identifier of the new release is taken in every attempt"}))
			return computed{}, false
		}
		if err := d.clock.Sleep(ctx, time.Second); err != nil {
			d.stopped(ctx)
			return computed{}, false
		}
	}
	compared, errs := d.compare(ctx, draft.Runs)
	if !d.observed(errs, refusal) {
		return computed{}, false
	}
	plan, err := draft.Plan(compared)
	if err != nil {
		d.fail(d.planning(err))
		return computed{}, false
	}
	file, err := d.namespace.ReleaseGateFile(plan.Decision.Release)
	if err != nil {
		d.fail(d.internal(err))
		return computed{}, false
	}
	plan.Record(func(entry string) planner.Recorded { return d.recorded(file, entry) })
	return computed{plan: plan}, true
}

// restoring computes the plan of a rollback: it reads every release
// record of every targeted server, resolves the target once, takes the
// stored definitions of the release from the records, and compares every
// service that the rollback restores (REL-038 to REL-040).
func (d *deployment) restoring(ctx context.Context) (computed, bool) {
	request := *d.rollback
	request.Accounts = d.accounts()
	request.Observed = map[string]planner.Past{}
	// The target is resolved once: a plan that is computed again names
	// the release that the first one resolved.
	request.Resolved = d.target
	// refusal returns the refusal that the planner states for a rollback
	// of which a server was not observed.
	refusal := func(causes map[string]string) error {
		for _, s := range d.sites {
			request.Observed[s.server.Name] = d.past(s, nil)
			if cause, missing := causes[s.server.Name]; missing {
				request.Observed[s.server.Name] = planner.Past{Unobserved: true, Cause: cause}
			}
		}
		_, err := planner.PrepareRollback(request)
		return err
	}
	errs := each(d.sites, func(s *site) error {
		history, records, err := s.reached.Past(ctx, d.namespace)
		if err != nil {
			return err
		}
		s.history, s.records = history, records
		s.gates, err = s.reached.Gates(ctx, d.namespace)
		return err
	})
	if !d.observed(errs, refusal) {
		return computed{}, false
	}
	for _, s := range d.sites {
		request.Observed[s.server.Name] = d.past(s, nil)
	}
	draft, err := planner.PrepareRollback(request)
	if err != nil {
		d.fail(d.planning(err))
		return computed{}, false
	}
	d.target = draft.Target.Release
	// The images that the records name are looked up on their servers: the
	// plan states which of them a server holds, and what an image declares
	// decides the readiness check of its container (REL-039, SVC-015). The
	// plan is then computed from what was found.
	stored, errs := d.stored(ctx, draft.Runs)
	if !d.observed(errs, refusal) {
		return computed{}, false
	}
	request.Images = map[string]definition.Image{}
	for reference, image := range d.rollback.Images {
		request.Images[reference] = image
	}
	for _, s := range d.sites {
		request.Observed[s.server.Name] = d.past(s, stored[s.server.Name])
		for reference, image := range s.images {
			request.Images[reference] = definition.Image{Reference: reference, HealthCheck: image.HealthCheck, StartPeriod: image.StartPeriod}
		}
	}
	if draft, err = planner.PrepareRollback(request); err != nil {
		d.fail(d.planning(err))
		return computed{}, false
	}
	compared, errs := d.compare(ctx, draft.Runs)
	if !d.observed(errs, refusal) {
		return computed{}, false
	}
	plan, err := draft.Plan(compared)
	if err != nil {
		d.fail(d.planning(err))
		return computed{}, false
	}
	return computed{plan: plan.Plan, rollback: plan}, true
}

// past returns what the planner takes of a server for a rollback: its
// release records, that the server passed the server checks, which
// precede every plan of an operation, and what the lookup of its images
// found.
func (d *deployment) past(s *site, stored map[string]planner.Stored) planner.Past {
	past := handoff.Past(s.history, s.records)
	past.Checked, past.Images = d.connected, stored
	past.HooksRead, past.OpenHooks = true, d.open(s)
	return past
}

// stored looks every image up from which a run of a rollback restores a
// selected service, in the engine of its server, the servers at the same
// time. It changes nothing and contacts no registry. It returns what it
// found by the name of the server and the reference of the image, and
// the error of each server in the order of the sites. An image that a
// server holds is kept with what it declares; one that a server does not
// hold is pulled by its digest in the preflight phase (REL-039, IMG-042).
func (d *deployment) stored(ctx context.Context, runs []planner.Run) (map[string]map[string]planner.Stored, []error) {
	found := make([]map[string]planner.Stored, len(d.sites))
	errs := each(d.sites, func(s *site) error {
		index := slices.Index(d.sites, s)
		found[index] = map[string]planner.Stored{}
		for _, run := range runs {
			if run.Server != s.server.Name {
				continue
			}
			for _, member := range run.Members {
				reference := member.Container.Image
				if _, looked := found[index][reference]; member.NotSelected || looked {
					continue
				}
				// A read that is sent is not cut off when the work of the
				// invocation ends, as the reads of the records are not: its
				// own deadline bounds it, and the phase that follows finds
				// the end of the work. A lookup that a signal cut off would
				// count as a server that could not be observed.
				image, held, err := s.reached.ImageHeld(context.WithoutCancel(ctx), reference)
				if err != nil {
					return err
				}
				found[index][reference] = planner.Stored{Absent: !held}
				d.mu.Lock()
				// The registry of an image that a record names is the one
				// of its reference: the credentials that the configuration
				// declares for that registry travel with its pull, and
				// those of no other registry do (IMG-031).
				d.sources[reference] = config.RegistryOf(reference)
				if held {
					s.images[reference] = image
				} else {
					delete(s.images, reference)
				}
				d.mu.Unlock()
			}
		}
		return nil
	})
	byServer := map[string]map[string]planner.Stored{}
	for index, s := range d.sites {
		byServer[s.server.Name] = found[index]
	}
	return byServer, errs
}

// compare compares every selected service and every stateful service of
// every run with what its server holds: the services of the servers at
// the same time, those of one server one after another. The stateful
// services of a run without their definition, such as that of a rollback,
// are not compared. It returns the comparisons by the name
// of the server and of the service, and the error of each server in the
// order of the sites.
func (d *deployment) compare(ctx context.Context, runs []planner.Run) (map[string]map[string]planner.Compared, []error) {
	compared := make([]map[string]planner.Compared, len(d.sites))
	errs := each(d.sites, func(s *site) error {
		index := slices.Index(d.sites, s)
		compared[index] = map[string]planner.Compared{}
		for _, run := range runs {
			if run.Server != s.server.Name {
				continue
			}
			services, err := handoff.Services(run)
			if err != nil {
				return err
			}
			for _, service := range services {
				comparison, err := s.reached.Compare(ctx, service)
				if err != nil {
					return err
				}
				compared[index][service.Name] = handoff.Compared(comparison)
			}
			stateful, err := handoff.Stateful(run)
			if err != nil {
				return err
			}
			for _, service := range stateful {
				comparison, err := s.reached.CompareStateful(ctx, service)
				if err != nil {
					return err
				}
				if comparison, err = d.withholds(service.Name, comparison); err != nil {
					return err
				}
				s.stateful[service.Name] = comparison
				compared[index][service.Name] = handoff.ComparedStateful(comparison)
			}
		}
		return nil
	})
	byServer := map[string]map[string]planner.Compared{}
	for index, s := range d.sites {
		byServer[s.server.Name] = compared[index]
	}
	return byServer, errs
}

// withholds applies to the comparison of a stateful service what is known
// about its configured image. Where the image was refused and the service
// is to be created from it, the error is that refusal. An image without a
// digest is not compared with the recorded one (IMG-029).
func (d *deployment) withholds(service string, comparison deploy.StatefulComparison) (deploy.StatefulComparison, error) {
	refusal, withheld := d.withheld[service]
	if withheld && comparison.Action == deploy.ActionCreate {
		reported := *refusal
		reported.Observed = nothingChanged
		return comparison, &reported
	}
	if d.unchecked[service] {
		comparison.Differs = slices.DeleteFunc(slices.Clone(comparison.Differs), func(name string) bool { return name == deploy.DiffersImage })
	}
	return comparison, nil
}

// identifierAttempts is the number of attempts to decide a release whose
// identifier no targeted server holds.
const identifierAttempts = 3

// observed returns whether every server was observed, for the errors of
// the observation of each. An operation with a server that could not be
// observed, because its connection or the reading of its state directory
// was lost, gets no plan: the planner states the refusal, which names
// every such server with its cause (REL-029, REL-032), and refusal
// returns it for the causes by the names of the servers. Every other
// error is reported for its server: a state directory of a later format,
// and a record that is missing or cannot be read.
func (d *deployment) observed(errs []error, refusal func(causes map[string]string) error) bool {
	causes := map[string]string{}
	unobserved := false
	for index, s := range d.sites {
		var lost *deploy.UnknownError
		switch {
		case errs[index] == nil:
			continue
		case errors.As(errs[index], &lost):
			unobserved = true
			causes[s.server.Name] = lost.Error()
		default:
			d.fail(d.notObserved(s.server.Name, errs[index]))
			causes[s.server.Name] = errs[index].Error()
		}
	}
	if !unobserved {
		return len(causes) == 0
	}
	err := refusal(causes)
	if err == nil {
		err = &inputError{field: "plan", problem: "the planner gave a plan although a server was not observed"}
	}
	d.fail(d.planning(err))
	return false
}

// unbuilt returns what a plan holds that this version does not carry out
// yet: a service that uses a feature of a later milestone, the removal
// of a service, and the pre-switch entries with in: release.
func (d *deployment) unbuilt(plan *planner.Plan) []string {
	var parts []string
	for _, server := range plan.Servers {
		for _, step := range server.Steps {
			switch step.Action {
			case planner.ActionNotPlanned:
				parts = append(parts, step.Service+" on "+server.Name+": "+step.Reason)
			case planner.ActionRemove:
				parts = append(parts, "the removal of "+step.Service+" on "+server.Name)
			default:
			}
		}
	}
	for _, listed := range plan.Hooks {
		if d.request.Hooks == nil {
			parts = append(parts, "the hook point "+listed.Point+" has "+strconv.Itoa(len(listed.Entries))+" entries, which the command does not run")
		}
	}
	if d.rollback == nil {
		for _, entry := range d.request.Hooks.entries(hook.PreSwitch) {
			if entry.In != hook.InLocal {
				parts = append(parts, "the pre-switch entry "+entry.ID+" runs in a container of the new release, which this version does not hold yet")
			}
		}
	}
	return parts
}

// built reports whether the run of the plan is built. A plan that holds
// what is not carried out yet is refused with nothing changed: the
// operation never acts on a service that is not planned.
func (d *deployment) built(plan *planner.Plan) bool {
	parts := d.unbuilt(plan)
	if len(parts) == 0 {
		return true
	}
	d.fail(d.notBuilt(plan, parts))
	return false
}

// checked reports whether the checks of the plan passed. A check of a
// rollback that failed on a server refuses the rollback before any
// service on any server is touched, and every failed check is reported
// with its server (REL-039).
func (d *deployment) checked(plan computed) bool {
	if plan.rollback == nil || !plan.rollback.Refused() {
		return true
	}
	for _, refusal := range plan.rollback.Refusals {
		reported := *refusal
		reported.Scope.Phase = string(d.phase)
		if d.phase == "" {
			reported.Scope.Phase = string(output.PhasePreflight)
		}
		d.fail(&reported)
	}
	return false
}

// kind returns the kind of the operation, as the lock and the audit log
// name it.
func (d *deployment) kind() audit.Kind {
	switch {
	case d.task != nil:
		return audit.KindRun
	case d.exec != nil:
		return audit.KindExec
	case d.remove != nil:
		return audit.KindRemove
	case d.prune != nil:
		return audit.KindPrune
	case d.volumes != nil:
		return audit.KindVolumeRemove
	case d.serving != nil:
		return d.serving.kind
	case d.recovery != nil:
		return audit.KindRecover
	case d.rollback != nil:
		return audit.KindRollback
	}
	return audit.KindDeploy
}

// lock makes the lock phase: it reaches the servers, takes the lock on
// all of them, and appends the start entry to the audit log of each.
func (d *deployment) lock(ctx context.Context) bool {
	d.begins(output.PhaseLock)
	return d.ends(d.taken(ctx) && d.started(ctx))
}

// taken reaches the servers, takes the lock on all of them or on none,
// and reads their clocks.
func (d *deployment) taken(ctx context.Context) bool {
	if !d.connect(ctx) {
		return false
	}
	if d.stopped(ctx) {
		return false
	}
	for _, s := range d.locked() {
		d.emit(output.StepStarted{Place: output.Place{Phase: d.phase, Server: s.server.Name}, Step: output.StepTakeLock})
	}
	set, failed := d.take(ctx)
	refused := map[string]bool{}
	if failed != nil {
		for _, failure := range failed.Failures {
			refused[failure.Server] = true
		}
	}
	for _, s := range d.locked() {
		finished := output.StepFinished{Place: output.Place{Phase: d.phase, Server: s.server.Name}, Step: output.StepTakeLock, State: output.StateDone}
		switch {
		case refused[s.server.Name]:
			finished.State = output.StateFailed
		case set == nil:
			// The lock of this server was taken and released again, or
			// was not tried any more.
			finished.State, finished.Detail = output.StateSkipped, "the operation holds no lock"
		}
		d.emit(finished)
	}
	if failed != nil {
		for _, refusal := range refusals(failed) {
			refusal.Scope.Phase = string(output.PhaseLock)
			d.fail(refusal)
		}
	}
	if set == nil {
		return false
	}
	d.set = set
	for _, s := range d.locked() {
		guard, held := set.Guard(s.server.Name)
		if !held {
			d.fail(d.internal(&inputError{field: "locks", problem: "the lock of " + s.server.Name + " is missing"}))
			return false
		}
		s.guard, s.began = guard, d.clock.Now()
		s.reached = d.reach(s, guard, guard)
	}
	if d.stopped(ctx) {
		return false
	}

	// The times of the records of a server come from the clock of that
	// server (REL-004). It is read once, under the lock and before the
	// first change.
	read := true
	for index, err := range each(d.sites, func(s *site) error { return d.readClock(ctx, s) }) {
		if err != nil {
			read = false
			d.fail(d.clockNotRead(d.sites[index].server.Name, err))
		}
	}
	return read
}

// started appends the start entry to the audit log of every server
// whose lock the operation holds for its work.
func (d *deployment) started(ctx context.Context) bool {
	// The start entry is appended before the first change (STA-025). An
	// append that has begun is finished whatever becomes of ctx.
	work := context.WithoutCancel(ctx)
	sites := d.sites
	if d.volumes != nil {
		// A server on which nothing is left to delete gets no entry.
		sites = slices.DeleteFunc(slices.Clone(sites), func(s *site) bool { return len(s.volumes) == 0 })
	}
	errs := each(sites, func(s *site) error {
		return audit.Start(work, d.auditLog(s), d.entryOn(s))
	})
	appended := true
	for index, s := range sites {
		if errs[index] != nil {
			appended = false
			d.fail(d.startNotAppended(s.server.Name, errs[index]))
			continue
		}
		s.audited = true
	}
	return appended
}

// readClock ties the clock of the procedures of a server to the clock of
// that server, so that every time which the run writes into the state
// directory is a time of the server. A link with a clock of its own is a
// model server of the tests of this package: that clock is the clock of
// the server, and nothing is read.
func (d *deployment) readClock(ctx context.Context, s *site) error {
	if s.link.clock != nil {
		return nil
	}
	epoch, err := serverEpoch(ctx, s.link.Runner, s.reached.Clock)
	if err != nil {
		return err
	}
	s.reached.Epoch = epoch
	return nil
}

// serverEpoch reads the clock of a server through its fixed script and
// returns that moment on both clocks. The script states whole seconds and
// ran between the two readings of the clock of the procedures, so the
// middle is taken on each side: the times that follow are those of the
// server to within a second and the time that the script took.
func serverEpoch(ctx context.Context, runner script.Runner, clock deploy.Clock) (deploy.Epoch, error) {
	sent := clock.Now()
	at, err := script.ServerTime(ctx, runner)
	if err != nil {
		return deploy.Epoch{}, err
	}
	answered := clock.Now()
	return deploy.Epoch{Server: at.Add(500 * time.Millisecond), Local: sent.Add(answered.Sub(sent) / 2)}, nil
}

// take takes the lock of the project and environment on every targeted
// server and on those of a first creation (DAT-044), in the order of the
// inventory and all or none (STA-009). The locks do not end with ctx: they are held until the
// operation releases them. Only the wait for a held lock ends with it.
func (d *deployment) take(ctx context.Context) (*lock.Set, *lock.TakeError) {
	servers := make([]lock.Server, 0, len(d.sites)+len(d.others))
	for _, s := range d.locked() {
		servers = append(servers, lock.Server{Name: s.server.Name, Account: s.link.Account, Runner: s.link.Runner, Root: s.link.Root})
	}
	request := lock.Request{
		Operation:   d.request.Operation,
		Namespace:   d.namespace,
		Kind:        string(d.kind()),
		Operator:    d.request.Plan.Release.Operator,
		Started:     d.clock.Now(),
		ToolVersion: d.request.Plan.Release.ToolVersion,
		Wait:        d.request.LockWait,
		Waiting: func(waiting lock.Waiting) {
			d.emit(output.Notice{Place: output.Place{Phase: output.PhaseLock}, Text: waitingText(waiting)})
		},
	}
	hold, end := context.WithCancelCause(context.WithoutCancel(ctx))
	taken := make(chan struct{})
	var watch sync.WaitGroup
	watch.Go(func() {
		select {
		case <-ctx.Done():
			end(context.Cause(ctx))
		case <-taken:
		}
	})
	set, err := d.request.take(hold, request, servers)
	close(taken)
	watch.Wait()

	var failed *lock.TakeError
	switch {
	case hold.Err() != nil:
		// The work of the invocation ended while the locks were taken:
		// the sessions have ended with it.
		if set != nil {
			// The sessions have ended with the context: nothing is left
			// to release in an orderly way.
			_ = set.Release(context.WithoutCancel(ctx))
		}
		end(nil)
		if !d.stopped(ctx) {
			// The context ended for a reason that is no stop of the
			// invocation.
			d.fail(d.internal(context.Cause(ctx)))
		}
		return nil, nil
	case err == nil:
		d.endHold = end
		return set, nil
	case asTakeError(err, &failed):
		end(nil)
		return nil, failed
	default:
		end(nil)
		d.fail(d.internal(err))
		return nil, nil
	}
}

// auditLog returns a server as the audit log is written on it.
func (d *deployment) auditLog(s *site) audit.Server {
	return audit.Server{Name: s.server.Name, Account: s.link.Account, Runner: s.link.Runner, Root: s.link.Root}
}

// entry returns what the entries of the operation in an audit log state.
// The release is empty until it is decided, under the lock.
func (d *deployment) entry(release string) audit.Operation {
	entry := audit.Operation{
		ID:          d.request.Operation,
		Kind:        d.kind(),
		Namespace:   d.namespace,
		Release:     release,
		Servers:     d.names(),
		Services:    d.services,
		Operator:    d.request.Plan.Release.Operator,
		ToolVersion: d.request.Plan.Release.ToolVersion,
	}
	if d.recovery != nil {
		entry.Hooks = d.recovery.Hooks
	}
	if d.task != nil {
		// The entries of a run name its task, or "-" for an ad hoc
		// command, and its run identifier, and nothing of its command
		// (docs/spec/10-tasks-and-commands.md, TSK-030).
		entry.Task, entry.Run = d.task.Task, d.task.Run
		if entry.Task == "" {
			entry.Task = definition.AdHoc
		}
	}
	return entry
}

// entryOn returns what the entries of the operation in the audit log of a
// server state, with the volumes that "volume remove" deletes there.
func (d *deployment) entryOn(s *site) audit.Operation {
	entry := d.entry("")
	entry.Volumes = s.volumes
	return entry
}

// preflight makes the preflight phase: it computes the plan under the
// lock, shows it, and checks it. shown is the plan that was computed
// before the lock, or nil, and asked states that its confirmation was
// asked for and given.
func (d *deployment) preflight(ctx context.Context, shown *computed, asked bool) bool {
	d.begins(output.PhasePreflight)
	// The networks of the project are compared with their options before
	// the servers are observed for the plan (NET-003).
	if !d.networks(ctx) {
		return d.ends(false)
	}
	under, observed := d.observe(ctx)
	if !observed {
		return d.ends(false)
	}
	plan := under.plan
	d.plan, d.reversal = plan, under.rollback
	d.describe()
	d.emit(output.ReleaseDecided{Release: plan.Decision.Release})
	d.emit(under.notice())
	d.warn(plan.Warnings)
	if !d.checked(under) || !d.built(plan) || !d.externalNetworks() || !d.routeHazard(ctx) {
		return d.ends(false)
	}
	// A stateful service is created for the first time only where no other
	// server of the inventory holds it: every one of them is locked and is
	// searched now (DAT-044).
	if !d.sole(ctx, d.creations()) {
		return d.ends(false)
	}
	impact := under.impact()
	switch {
	case d.request.Yes && (impact.Needed || d.request.Confirm):
		// The impact is printed and carried out without a question
		// (CLI-014).
		if _, err := d.request.Events.Confirm(ctx, handoff.Confirmation(impact, true), d.request.Answers); err != nil {
			d.fail(d.refusal(err))
			return d.ends(false)
		}
	case !d.request.Yes && (asked || impact.Needed):
		// What is removed or interrupted beyond the plan that was shown
		// was not confirmed (REL-013). The plan of a rollback holds no
		// change, no other target and no other image than the one that
		// was shown (REL-038).
		if err := under.confirmed(shown); err != nil {
			d.fail(d.refusal(err))
			return d.ends(false)
		}
	}
	if d.stopped(ctx) {
		return d.ends(false)
	}
	// The storage of every application service whose container is created
	// is checked before anything is pulled (DAT-027, DAT-028).
	if !d.storage(ctx) {
		return d.ends(false)
	}
	// Every targeted server holds every image before the rollout, and
	// the secrets of the containers are resolved (IMG-042, SCT-013).
	if !d.images(ctx) {
		return d.ends(false)
	}
	d.volumePaths()
	if !d.secrets(ctx) {
		return d.ends(false)
	}
	// The checks of the ingress, on the servers on which the run has a
	// route (ING-048), before anything is created there (ING-012).
	if !d.checkIngress(ctx) {
		return d.ends(false)
	}
	// A server on which the plan holds no change takes no part in the
	// run and gets no record (REL-019).
	for _, server := range plan.Servers {
		if server.Status == planner.StatusUnchanged {
			d.finish(d.site(server.Name), output.ServerUnchanged, "")
		}
	}
	// The entries of pre-deploy run before anything on a server changes,
	// unless nothing will change (HKS-004).
	if !plan.Unchanged() && !d.hooked(ctx, hook.PreDeploy, exit.Failed) {
		return d.ends(false)
	}
	return d.ends(true)
}

// warn reports the warnings of a plan.
func (d *deployment) warn(warnings []planner.Warning) {
	for _, warning := range warnings {
		d.emit(output.Warned{
			Place:   output.Place{Phase: output.PhasePreflight, Server: warning.Server, Service: warning.Service},
			Code:    output.WarningCode(warning.Condition),
			Message: warning.Message,
		})
	}
}

// rolling returns the sites of the servers on which the plan holds a
// change, in the order of the inventory.
func (d *deployment) rolling() []*site {
	var sites []*site
	for _, s := range d.sites {
		if _, runs := d.plan.Run(s.server.Name); runs {
			sites = append(sites, s)
		}
	}
	return sites
}

// prepare makes the prepare phase: it writes the pending release record
// on every server on which the plan holds a change, before the first
// change there, and then provides the networks, the volumes of the
// application services, the ingress and the stateful services. When a record cannot be written, or a step that
// follows fails, the records that were opened are closed as not started,
// and the rollout does not begin (REL-029, REL-023).
func (d *deployment) prepare(ctx context.Context) bool {
	d.begins(output.PhasePrepare)
	sites := d.rolling()
	if d.stopped(ctx) || !d.held(ctx) {
		return d.ends(false)
	}
	plans := make([]deploy.Plan, len(sites))
	for index, s := range sites {
		// The readiness check of a service without a route follows from
		// what its image declares on the server, for a deployment and for a
		// rollback alike: a record does not hold it (SVC-015).
		run, _ := d.plan.Run(s.server.Name)
		plan, err := handoff.Plan(d.declared(s, run), d.secretsOf(s))
		if err != nil {
			d.fail(d.internal(err))
			return d.ends(false)
		}
		d.declaredStateful(s, plan)
		plans[index] = plan
	}
	place := func(s *site) output.Place {
		return output.Place{Phase: output.PhasePrepare, Server: s.server.Name}
	}
	for _, s := range sites {
		d.emit(output.StepStarted{Place: place(s), Step: output.StepWriteRecord})
	}
	errs := each(sites, func(s *site) error {
		rollout, err := s.reached.Open(ctx, plans[slices.Index(sites, s)], s.records)
		s.rollout = rollout
		return err
	})
	opened := true
	for index, s := range sites {
		d.emit(output.StepFinished{Place: place(s), Step: output.StepWriteRecord, State: stateOf(errs[index])})
		if errs[index] == nil {
			d.changed = true
			continue
		}
		opened = false
		failure, changed := d.notOpened(s.server.Name, errs[index])
		d.changed = d.changed || changed
		d.fail(failure)
		if changed {
			// Whether the record was written is not known.
			d.finish(s, output.ServerUnknown, failure.Message)
		}
	}
	// The networks of the project are created where they are missing,
	// after the pending record and before a service is touched (NET-002).
	if opened && !d.provide(ctx, sites) {
		opened = false
	}
	// The managed volumes of the application services are created where
	// they are missing, with their labels (DAT-022).
	if opened && !d.provideVolumes(ctx, sites) {
		opened = false
	}
	// The ingress, where the release has routes: it is created where the
	// server has none, and attached to the ingress network of the
	// project (ING-012, NET-005).
	if opened && !d.provideIngress(ctx, sites) {
		opened = false
	}
	// The stateful services that a server lacks are created on every
	// server before an application service on any server is touched
	// (REL-023).
	if opened && !d.provideStateful(ctx, sites) {
		opened = false
	}
	d.part(ctx)
	if !opened {
		d.notStarted(ctx, sites)
	}
	return d.ends(opened)
}

// held reports whether the operation still holds every lock that it took,
// before its first change. A lock that was lost before
// anything changed refuses the operation: no server is changed then
// (docs/spec/05-state-locking-and-recovery.md, STA-012).
func (d *deployment) held(ctx context.Context) bool {
	all := true
	for _, s := range d.locked() {
		err := s.guard.Check(ctx)
		if err == nil {
			continue
		}
		if d.stopped(ctx) {
			return false
		}
		all = false
		stopped := &deploy.UnknownError{Server: s.server.Name, Step: string(output.StepTakeLock), Cause: err}
		d.fail(d.lost(s.server.Name, stopped, exit.Refused, "nothing was changed on any server"))
	}
	return all
}

// notStarted closes the record of every given server whose run is opened
// and has not ended, as failed with the reason not_started, and reports
// the server as not started. The cause that the records name is the
// first error of the operation.
func (d *deployment) notStarted(ctx context.Context, sites []*site) {
	work := context.WithoutCancel(ctx)
	for _, s := range sites {
		if s.finished {
			continue
		}
		if s.rollout == nil {
			d.finish(s, output.ServerNotStarted, "")
			continue
		}
		cause := d.first
		if cause == nil && d.halt != nil {
			cause = d.halted()
		}
		report, err := s.rollout.NotStarted(work, cause)
		d.close(ctx, s, report, err)
	}
}

// rollout makes the rollout phase: it rolls out the servers in the
// batches of the plan (REL-027). The servers of a batch are processed at
// the same time, each by its own run. After a server that did not
// succeed, its batch runs to its end, and no later batch starts
// (REL-028).
func (d *deployment) rollout(ctx context.Context) {
	d.begins(output.PhaseRollout)
	batches := d.plan.Batches.List
	// The entries of pre-switch run once, before the first container of
	// the release is started on any server (HKS-015).
	if !d.switching(ctx) {
		d.notStarted(ctx, d.rolling())
		d.ends(false)
		return
	}
	stop := false
	for number, names := range batches {
		batch := make([]*site, 0, len(names))
		for _, name := range names {
			batch = append(batch, d.site(name))
		}
		// The pause lies between two batches, and none follows the last
		// one. It ends with the work of the invocation.
		if pause := d.plan.Batches.Pause; number > 0 && !stop && pause > 0 && !d.stopped(ctx) {
			d.emit(output.Notice{
				Place: output.Place{Phase: output.PhaseRollout},
				Text:  "pause of " + duration.Format(pause) + " before batch " + strconv.Itoa(number+1) + " of " + strconv.Itoa(len(batches)) + " (deploy.batch_pause)",
			})
			// A pause that the end of the work cut short is found by the
			// check that follows.
			_ = d.clock.Sleep(ctx, pause)
		}
		if stop || d.stopped(ctx) {
			stop = true
			d.notStarted(ctx, batch)
			continue
		}
		d.batchOf(number+1, len(batches), batch)
		if !d.hooked(ctx, hook.PreBatch, d.behind()) {
			// No server of the batch is changed (HKS-017).
			stop = true
			d.notStarted(ctx, batch)
			continue
		}
		for _, s := range batch {
			d.emit(output.ServerStarted{Place: output.Place{Phase: output.PhaseRollout, Server: s.server.Name}, Batch: number + 1, Batches: len(batches)})
		}
		reports := make([]deploy.Report, len(batch))
		errs := each(batch, func(s *site) error {
			report, err := s.rollout.Run(ctx)
			reports[slices.Index(batch, s)] = report
			return err
		})
		for index, s := range batch {
			d.close(ctx, s, reports[index], errs[index])
			if s.result.Outcome != output.ServerSucceeded {
				stop = true
			}
		}
		if !d.batchEnded(ctx, batch, stop, number == len(batches)-1) {
			stop = true
		}
		if stop {
			// A server may have stopped because the work of the
			// invocation ended.
			d.stopped(ctx)
		}
	}
	d.ends(!stop)
}

// close takes the report of the run of a server: it reports the error of
// the server, its later failures, the services that the run did not tell
// of, and the outcome.
func (d *deployment) close(ctx context.Context, s *site, report deploy.Report, err error) {
	outcome := output.ServerOutcome(report.Outcome)
	detail := ""
	switch failure, lost := d.ran(s.server.Name, err); {
	case err == nil:
	case lost:
		outcome = output.ServerUnknown
		d.fail(failure)
		detail = failure.Message
	case failure.Code == exit.InterruptedSignal || failure.Code == exit.TimeoutInvocation:
		// The end of the work of the invocation ended the run. The
		// operation reports that once, for all its servers.
		s.ended = true
		detail = failure.Message
	default:
		d.fail(failure)
		detail = failure.Message
		if failure.Scope.Service != "" {
			detail = failure.Scope.Service + ": " + failure.Message
		}
	}
	d.keepStateful(s, report.Stateful)
	for _, later := range report.Later {
		d.later = true
		d.fail(later)
	}
	for _, service := range report.Services {
		// A warning of a procedure changes no outcome (TLS-005).
		for _, warning := range service.Outcome.Warnings {
			if warning.Host != "" {
				if reached := d.connections(ctx, warning.Host); reached != "" {
					warning.Message += "; " + reached
				}
			}
			d.emit(output.Warned{
				Place:   output.Place{Phase: output.PhaseRollout, Server: s.server.Name, Service: service.Name},
				Code:    output.WarningCode(warning.Code),
				Message: warning.Message,
			})
		}
		s.result.Services = append(s.result.Services, Service{Name: service.Name, Outcome: serviceOutcome(service.Result)})
		if !s.wasTold(service.Name) {
			d.emit(output.ServiceFinished{
				Place:   output.Place{Phase: output.PhaseRollout, Server: s.server.Name, Service: service.Name},
				Outcome: serviceOutcome(service.Result),
			})
		}
	}
	if report.Record != "" {
		s.result.Before, s.result.BeforeUnknown = report.Before, report.BeforeUnknown
		s.result.Current, s.result.CurrentUnknown = report.Current, report.CurrentUnknown
	}
	if outcome == output.ServerPartial {
		detail += "; " + reached(s.result.Services)
	}
	d.finish(s, outcome, detail)
}

// finish decides and reports the outcome of a server, once.
func (d *deployment) finish(s *site, outcome output.ServerOutcome, detail string) {
	if s.finished {
		return
	}
	s.finished = true
	s.result.Outcome, s.result.Detail = outcome, detail
	if outcome == output.ServerUnknown {
		s.result.Current, s.result.CurrentUnknown = "", true
	}
	d.emit(output.ServerFinished{
		Place:   output.Place{Server: s.server.Name},
		Outcome: outcome,
		Release: s.result.Current,
		Before:  s.result.Before,
		Detail:  detail,
	})
}

// end makes the finalise phase and returns the result of the operation.
// It runs on every way out: the retention where the release is live, the
// end entry of the audit log on every server whose log has the start
// entry, and the release of the locks. What it has begun is completed
// whatever becomes of ctx.
func (d *deployment) end(ctx context.Context) Result {
	if d.set == nil {
		// The operation holds no lock: nothing was changed.
		for _, s := range d.sites {
			d.finish(s, output.ServerNotStarted, "")
		}
		if d.halt != nil {
			d.fail(d.halted())
		}
		return d.result(d.class())
	}
	d.begins(output.PhaseFinalise)
	work := context.WithoutCancel(ctx)
	done := true

	// Retention, on the servers whose record is succeeded (REL-008). It
	// is a later step: its failure changes no outcome (REL-031).
	var live []*site
	for _, s := range d.sites {
		if s.finished && s.result.Outcome == output.ServerSucceeded {
			live = append(live, s)
		}
	}
	var limits deploy.Retention
	if len(live) > 0 {
		kept, err := d.retention()
		switch {
		case d.stopped(ctx):
			// No further step begins once the work of the invocation
			// ended.
			d.later, done, live = true, false, nil
		case err != nil:
			d.later, done, live = true, false, nil
			d.fail(d.internal(err))
		}
		limits = kept
	}
	for index, err := range each(live, func(s *site) error {
		_, err := s.reached.Retain(work, d.namespace, limits)
		return err
	}) {
		if err != nil {
			d.later, done = true, false
			d.fail(d.notRetained(live[index].server.Name, err))
		}
	}
	// The notice of a newer image of the ingress (ING-002). It never
	// changes the result.
	if !d.stopped(ctx) {
		d.noticeIngress(ctx)
	}
	// A server without an outcome was not started.
	for _, s := range d.sites {
		d.finish(s, output.ServerNotStarted, "")
	}
	// The end of the work of the invocation is reported once, with the
	// servers whose work it ended and those that were not started.
	if d.halt != nil {
		done = false
		d.fail(d.halted())
	}

	// The end entry of the audit log, with the exit class as far as it is
	// decided here (STA-025).
	class := d.class()
	release := ""
	if d.plan != nil {
		release = d.plan.Decision.Release
	}
	var audited []*site
	for _, s := range d.sites {
		if s.audited {
			audited = append(audited, s)
		}
	}
	now := d.clock.Now()
	for index, err := range each(audited, func(s *site) error {
		result := audit.Result{Outcome: audit.Outcome(s.result.Outcome), ExitClass: class, Duration: max(now.Sub(s.began), 0), Error: d.code(s)}
		return audit.End(work, d.auditLog(s), d.entry(release), result)
	}) {
		if err != nil {
			done = false
			d.endNotAppended(audited[index].server.Name, err, class)
		}
	}

	// The locks are released whatever the outcome is; a failure is
	// reported and does not replace the outcome (STA-011).
	locked := d.locked()
	for _, s := range locked {
		d.emit(output.StepStarted{Place: output.Place{Phase: output.PhaseFinalise, Server: s.server.Name}, Step: output.StepReleaseLock})
	}
	failures := d.release(work)
	for _, s := range locked {
		state := output.StateDone
		switch {
		case failures[s.server.Name] != nil:
			state = output.StateFailed
		case s.guard == nil:
			state = output.StateSkipped
		}
		d.emit(output.StepFinished{Place: output.Place{Phase: output.PhaseFinalise, Server: s.server.Name}, Step: output.StepReleaseLock, State: state})
	}
	for _, s := range locked {
		if failure := failures[s.server.Name]; failure != nil {
			done = false
			d.notReleased(s.server.Name, failure, class)
		}
	}
	d.endHold(nil)
	d.ends(done)
	d.deployed(ctx)
	return d.result(d.class())
}

// release releases the locks on every server, in the reverse order of
// their taking, and returns the failures by the name of their server.
func (d *deployment) release(ctx context.Context) map[string]*lock.ReleaseError {
	failures := map[string]*lock.ReleaseError{}
	maps.Copy(failures, d.unreleased)
	guards := d.set.Guards()
	for _, guard := range slices.Backward(guards) {
		if err := guard.Release(ctx); err != nil {
			failures[guard.Server()] = releaseError(guard.Server(), err)
		}
	}
	return failures
}

// retention returns the limits of the retention: the key
// deploy.keep_releases of the effective configuration, which holds its
// default (REL-009).
func (d *deployment) retention() (deploy.Retention, error) {
	text := ""
	if keys, found := d.request.Plan.Effective.Document.Entry("deploy"); found && keys.Value != nil && keys.Value.Kind == config.KindMap {
		if entry, found := keys.Value.Entry("keep_releases"); found && entry.Value != nil {
			text = entry.Value.Text
		}
	}
	releases, err := strconv.Atoi(text)
	if err != nil || releases < 1 {
		return deploy.Retention{}, &inputError{field: "deploy.keep_releases", problem: "the effective configuration holds no number of 1 or more"}
	}
	return deploy.Retention{Releases: releases}, nil
}

// code returns the error code that the end entry of a server states: the
// code of the error of the server, or of the error because of which the
// operation ended, for a server that did not reach the release.
func (d *deployment) code(s *site) exit.Code {
	if s.result.Outcome == output.ServerSucceeded || s.result.Outcome == output.ServerUnchanged {
		return ""
	}
	if s.ended {
		return d.halted().Code
	}
	for _, reported := range d.errors {
		if reported.Scope.Server == s.server.Name && reported.Class != exit.LiveWithFailures {
			return reported.Code
		}
	}
	if d.first != nil {
		return d.first.Code
	}
	return ""
}
