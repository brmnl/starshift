package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"

	// The package is named ending here, because the tests of this
	// package have a function stop.
	ending "github.com/brmnl/starshift/internal/stop"
)

// Release identifies the release that a run brings a server to, with
// what its record on the server states about the operation
// (docs/spec/04-deployment-and-releases.md, REL-004).
type Release struct {
	// ID is the release identifier. A run that continues a release has
	// the identifier of that release (REL-003).
	ID string
	// ManifestHash is the manifest hash of the release.
	ManifestHash string
	// Version is the version of the release.
	Version string
	// Rollback states that the operation is a rollback. The record then
	// has the kind rollback, and the kind deploy otherwise.
	Rollback bool
	// Operator is the identity that the operator machine declares.
	Operator string
	// ToolVersion is the version of starshift.
	ToolVersion string
}

// Member is one application service of a release that is placed on the
// server.
type Member struct {
	// Service is the wanted state of the service on the server. For a
	// service that the operation does not select, its definition is that
	// of the container that keeps running.
	Service Service
	// Needs names the services that the service needs. A name that is no
	// selected member and no stateful service of the plan orders and
	// holds back nothing: the check of such a service is not part of the
	// run of a server.
	Needs []string
	// NotSelected states that the operation was limited to services and
	// does not name this one. The run leaves the service as it is, and
	// the record describes it.
	NotSelected bool
	// Platform is the platform of the image, for example linux/amd64.
	Platform string
	// Rendered is the rendered definition of the service as the record
	// holds it, a JSON value. It suffices to create the container without
	// the configuration and names each secret. Empty means an empty
	// object.
	Rendered json.RawMessage
	// Files, Assets and Routes are the provisioned files, the asset file
	// list and the routes of the service as the record holds them, each a
	// JSON value. Empty means an empty list for the files and the routes
	// and null for the assets.
	Files  json.RawMessage
	Assets json.RawMessage
	Routes json.RawMessage
}

// Stateful is one stateful service that is placed on the server, as the
// record of a release names it. The record is for information only: the
// authorised definition is the record of the stateful service.
type Stateful struct {
	// Name is the name of the service.
	Name string
	// Action is what the operation does with the service, for example
	// none.
	Action string
	// Left states that the run leaves the service as it is although it is
	// not ready for the services that need it: its update was interrupted
	// or has failed (design, section 5.4). That does not fail the run. The
	// members that need the service, directly or through other members,
	// are held back, and the others proceed (design, section 7.2, rule
	// 6).
	Left bool
	// Service is the wanted state of the service on the server, or nil.
	// With it the run handles the service in its prepare phase, by
	// DeployStateful: Action is then what the plan states, and the record
	// holds what the run did. Without it the run only lists the service
	// with its action.
	Service *StatefulService
	// Needs names the stateful services that the service needs. They are
	// handled before it (docs/spec/08-services.md, SVC-030).
	Needs []string
}

// Plan is what a run does for one release on one server.
type Plan struct {
	// Namespace is the project and the environment.
	Namespace state.Namespace
	// Release is the release.
	Release Release
	// Members are the application services of the release that are placed
	// on the server, in the order of the configuration file.
	Members []Member
	// Stateful are the stateful services that are placed on the server.
	Stateful []Stateful
	// Limited states that the operation was limited to services. The
	// record then has the scope of the selected members, and the scope
	// all otherwise.
	Limited bool
}

// ServerOutcome is the outcome of a run on one server
// (docs/spec/04-deployment-and-releases.md, REL-034). The outcome
// unchanged does not arise here: a server on which the plan holds no
// change takes no part in the run (Plan.Unchanged).
type ServerOutcome string

// The outcomes of a server.
const (
	// ServerSucceeded means that every selected service was brought to
	// the release, also where the retirement of a former container failed
	// afterwards. The record is succeeded.
	ServerSucceeded ServerOutcome = "succeeded"
	// ServerFailed means that a service failed, or was held back, before
	// any service was made current with the release: what served before
	// serves. The record is failed with the reason error.
	ServerFailed ServerOutcome = "failed"
	// ServerPartial means that a service failed, or was held back, after
	// one or more services were made current with the release, or that a
	// service whose container was serving is left being replaced. The
	// record is failed with the reason error.
	ServerPartial ServerOutcome = "partial"
	// ServerNotStarted means that the run ended before it handled a
	// service of the server. The record is failed with the reason
	// not_started.
	ServerNotStarted ServerOutcome = "not_started"
	// ServerUnknown means that the connection, the lock or a change of
	// the state directory was lost. The record stays as it is, which is
	// pending unless its closing was the change that was lost.
	ServerUnknown ServerOutcome = "unknown"
)

// ServiceReport is what a run did for one selected service.
type ServiceReport struct {
	// Name is the name of the service.
	Name string
	// Result is the result of the service as the record holds it:
	// state.ResultDone, state.ResultStopped, state.ResultFailed or
	// state.ResultNotStarted. It is empty for a service whose procedure
	// stopped without a result, on a server with the outcome unknown.
	Result string
	// Outcome is what the procedure of the service did. It is the zero
	// value for a service that was not handled.
	Outcome Outcome
	// HeldBy names the stateful service because of which the service was
	// held back, or is empty.
	HeldBy string
	// Err is the error of the procedure of the service, or nil.
	Err error
}

// Report is what a run did on one server: the outcome of the server as
// the result of a command states it (REL-034 and REL-035).
type Report struct {
	// Server is the name of the server, and Release the release of the
	// run.
	Server  string
	Release string
	// Outcome is the outcome of the server.
	Outcome ServerOutcome
	// Record is the file of the release record of the run, relative to
	// the state directory, and Seq its sequence number.
	Record string
	Seq    uint64
	// Status is the status of the record as far as the run knows it:
	// state.StatusPending until the record is closed.
	Status string
	// Before is the current release of the server before the run, and
	// Current the one after it. Each is empty when no release is current,
	// and when the current release is not known: BeforeUnknown and
	// CurrentUnknown tell the two apart.
	Before         string
	BeforeUnknown  bool
	Current        string
	CurrentUnknown bool
	// Superseded are the releases whose pending record the run closed as
	// failed with the reason superseded.
	Superseded []string
	// Services holds the selected services in the order in which the run
	// handles them.
	Services []ServiceReport
	// Later holds the failures of later steps, which change neither the
	// result of a service nor the outcome of the server and are reported
	// apart: the retirement of a former container after its service was
	// made current (REL-031).
	Later []*exit.StructuredError
	// Stateful holds the stateful services of the server in the order in
	// which the run handles them, once its prepare phase has handled them.
	// They are reported apart: none of them changes the outcome of the
	// server unless its creation failed (REL-034 and REL-035).
	Stateful []StatefulReport
}

// Rollout is the run of one release on one server, from the pending
// record that Open writes to the closing of that record. It is used by
// one goroutine and closes its record once.
type Rollout struct {
	server *Server
	plan   Plan
	// order holds the names of the selected members in the order in which
	// they are handled, and members every member by its name.
	order   []string
	members map[string]Member
	// held holds, for each member that is held back, the stateful service
	// that holds it back.
	held map[string]string
	// recreate holds the members whose recorded intent to recreate the
	// run keeps.
	recreate map[string]bool
	record   state.Release
	report   Report
	closed   bool
	// stateful holds the names of the stateful services of the plan in
	// the order in which they are handled, and prepared states that they
	// were handled.
	stateful []string
	prepared bool
	// earlier holds, for each stateful service, the action that the
	// record of an interrupted run states which the run takes over.
	earlier map[string]string
}

// The bounds of what the error of a failed record holds: the bytes of
// its message, and those of its phase and of its code.
const (
	maxRecordMessage = 512
	maxRecordName    = 64
)

// recordError is the error of a failed release record: the phase, the
// service where applicable, the exit class and the code of the error, and
// its message. The message is the one sentence of the error, which holds
// no output of a container or of a hook.
type recordError struct {
	Phase     string  `json:"phase"`
	Service   *string `json:"service"`
	Class     int     `json:"class"`
	ErrorCode *string `json:"code"`
	Message   string  `json:"message"`
}

// complete checks that the server has what a run needs.
func (s *Server) complete() error {
	switch {
	case s.Engine == nil || s.Lock == nil || s.Directory == nil || s.Reader == nil || s.Clock == nil:
		return &InputError{Field: "server", Problem: "the engine, the lock, the directory, the reader or the clock is missing"}
	case !state.ValidOperation(s.Operation):
		return &InputError{Field: "operation", Problem: "the operation identifier has not its form"}
	}
	return nil
}

// validate checks a plan.
func (p Plan) validate() error {
	switch {
	case !state.ValidName(p.Namespace.Project()) || !state.ValidName(p.Namespace.Environment()):
		return &InputError{Field: "namespace", Problem: "the project or the environment has no valid name"}
	case !state.ValidRelease(p.Release.ID):
		return &InputError{Field: "release", Problem: "the release identifier has not its form"}
	case p.Release.ManifestHash == "" || p.Release.Version == "":
		return &InputError{Field: "release", Problem: "the manifest hash or the version is empty"}
	}
	names := map[string]bool{}
	for _, member := range p.Members {
		service := member.Service
		if err := service.validate(); err != nil {
			return err
		}
		field := "member " + service.Name
		switch {
		case names[service.Name]:
			return &InputError{Field: field, Problem: "the plan holds the service twice"}
		case service.Namespace != p.Namespace:
			return &InputError{Field: field, Problem: "the service belongs to another project and environment"}
		case member.NotSelected && !p.Limited:
			return &InputError{Field: field, Problem: "the service is not selected although the plan is not limited to services"}
		case !member.NotSelected && service.Definition.Release != p.Release.ID:
			return &InputError{Field: field, Problem: "the definition of a selected service is not of the release of the plan"}
		}
		for _, raw := range []json.RawMessage{member.Rendered, member.Files, member.Assets, member.Routes} {
			if len(raw) > 0 && !json.Valid(raw) {
				return &InputError{Field: field, Problem: "a value for the record is no JSON value"}
			}
		}
		names[service.Name] = true
	}
	for _, stateful := range p.Stateful {
		field := "stateful service " + stateful.Name
		switch {
		case !state.ValidName(stateful.Name):
			return &InputError{Field: "stateful service", Problem: "the name is not valid"}
		case names[stateful.Name]:
			return &InputError{Field: field, Problem: "the plan holds the service twice"}
		case stateful.Action == "":
			return &InputError{Field: field, Problem: "the action is empty"}
		case stateful.Service != nil && (stateful.Service.Name != stateful.Name || stateful.Service.Namespace != p.Namespace):
			return &InputError{Field: field, Problem: "the wanted state is that of another service, project or environment"}
		}
		names[stateful.Name] = true
	}
	return nil
}

// selected returns the names of the selected members in the order of the
// plan, and their dependencies.
func (p Plan) selected() (names []string, needs map[string][]string) {
	needs = map[string][]string{}
	for _, member := range p.Members {
		if member.NotSelected {
			continue
		}
		names = append(names, member.Service.Name)
		needs[member.Service.Name] = member.Needs
	}
	return names, needs
}

// heldBack returns, for each selected member that is held back, the
// stateful service that holds it back: one that the run leaves as it is
// and that the member needs, directly or through other selected members.
// order holds the selected members with each after those that it needs.
func (p Plan) heldBack(order []string, needs map[string][]string) map[string]string {
	held := map[string]string{}
	for _, stateful := range p.Stateful {
		if stateful.Left {
			// A stateful service that is left holds itself, for the
			// members that name it.
			held[stateful.Name] = stateful.Name
		}
	}
	for _, name := range order {
		for _, needed := range needs[name] {
			if by, is := held[needed]; is {
				held[name] = by
				break
			}
		}
	}
	for _, stateful := range p.Stateful {
		delete(held, stateful.Name)
	}
	return held
}

// entry returns the entry of a member in a release record. base is the
// entry of the member in the record that the run takes over, whose
// members that this version does not know are kept.
func (m Member) entry(base state.ReleaseService, recreate bool) state.ReleaseService {
	or := func(value json.RawMessage, empty string) json.RawMessage {
		if len(value) == 0 {
			return json.RawMessage(empty)
		}
		return value
	}
	base.Image = m.Service.Definition.Image
	base.Platform = m.Platform
	base.DefinitionHash = m.Service.Definition.Hash
	base.Definition = or(m.Rendered, "{}")
	base.Files = or(m.Files, "[]")
	base.Assets = or(m.Assets, "null")
	base.Routes = or(m.Routes, "[]")
	base.Mode = string(m.Service.Mode)
	base.Recreate = recreate
	base.Result = nil
	return base
}

// kept returns the members whose recorded intent to recreate a run of the
// release keeps: the newest record is a pending or failed record of the
// release, and it records the intent for a service whose result is not
// done (design, section 3.3, release record, item 3).
func kept(records Records, release string) map[string]bool {
	recreate := map[string]bool{}
	newest := records.Newest
	if newest == nil || newest.Release != release || newest.Status == state.StatusSucceeded {
		return recreate
	}
	for name, entry := range newest.Services {
		if entry.Recreate && (entry.Result == nil || *entry.Result != state.ResultDone) {
			recreate[name] = true
		}
	}
	return recreate
}

// now returns the time of a record and of every other file of the state
// directory: the time on the clock of the server, in UTC and in whole
// seconds (REL-004). With an Epoch it is the time of the server at that
// moment and what has passed on the clock of the procedures since, so a
// record never carries the time of the operator machine.
func (s *Server) now() time.Time {
	at := s.Clock.Now()
	if !s.Epoch.Local.IsZero() {
		at = s.Epoch.Server.Add(at.Sub(s.Epoch.Local))
	}
	return at.UTC().Truncate(time.Second)
}

// Open begins the run of a release on the server, in the prepare phase:
// it writes the pending release record before the first change there
// (design, section 7.2, rule 2). A pending record of another release is
// closed first, as failed with the reason superseded. A pending record of
// the release itself shows an interrupted run of it, which the run
// continues: the record is taken over under its sequence number. On a
// server that holds nothing of the project and environment, the
// directories of its records are created first.
//
// records is what Records returned under the lock that the operation
// still holds. A server on which the plan holds no change is not opened
// (Plan.Unchanged).
//
// The error is an *InputError or a *CycleError for a plan that is not
// valid, an *exit.StructuredError of the class refused when nothing was
// changed and the run cannot begin, and an *UnknownError when a change of
// the state directory was not confirmed; its field Changed states whether
// the server may have been changed.
func (s *Server) Open(ctx context.Context, plan Plan, records Records) (*Rollout, error) {
	if err := s.complete(); err != nil {
		return nil, err
	}
	// A write that has begun is finished whatever becomes of ctx.
	ctx = context.WithoutCancel(ctx)
	if err := plan.validate(); err != nil {
		return nil, err
	}
	names, needs := plan.selected()
	order, err := Order(names, needs)
	if err != nil {
		return nil, err
	}
	stateful, err := plan.statefulOrder()
	if err != nil {
		return nil, err
	}
	r := &Rollout{
		server:   s,
		plan:     plan,
		order:    order,
		stateful: stateful,
		members:  map[string]Member{},
		held:     plan.heldBack(order, needs),
		recreate: kept(records, plan.Release.ID),
	}
	for _, member := range plan.Members {
		r.members[member.Service.Name] = member
	}

	// The record of an interrupted run of the release is taken over when
	// it is the newest record. Under any other record the release would
	// not become the current release of the server.
	var takeover *state.Release
	var superseded []state.Release
	for i, newer := range records.Newer {
		switch {
		case newer.Status != state.StatusPending:
		case i == 0 && newer.Release == plan.Release.ID && newer.Seq == records.Highest:
			takeover = &records.Newer[i]
		default:
			superseded = append(superseded, newer)
		}
	}
	record := r.pending(records, takeover)
	file, err := plan.Namespace.ReleaseFile(record.Seq, record.Release)
	if err != nil {
		return nil, &InputError{Field: "release", Problem: err.Error()}
	}
	content, err := record.Encode()
	if err != nil {
		return nil, &InputError{Field: "record", Problem: err.Error()}
	}
	if err := r.fits(record); err != nil {
		return nil, err
	}

	changed := false
	change := func(err error) error {
		if err == nil || !nothingChanged(err) {
			changed = true
		}
		if err != nil {
			return &UnknownError{Server: s.Name, Step: stepRecord, Changed: changed, Cause: err}
		}
		return nil
	}
	if records.Missing {
		// The directory of the release records is created last: a run
		// that finds it finds the other two as well.
		for _, directory := range []string{plan.Namespace.LogsDir(), plan.Namespace.ServicesDir(), plan.Namespace.ReleasesDir()} {
			if err := change(s.Directory.MakeDir(ctx, directory)); err != nil {
				return nil, err
			}
		}
	}
	// The oldest pending record is closed first.
	for i := len(superseded) - 1; i >= 0; i-- {
		other := superseded[i]
		reason := state.ReasonSuperseded
		finished := s.now()
		other.Status, other.Reason, other.Finished = state.StatusFailed, &reason, &finished
		otherFile, err := plan.Namespace.ReleaseFile(other.Seq, other.Release)
		if err != nil {
			return nil, &InputError{Field: "record", Problem: err.Error()}
		}
		closed, err := other.Encode()
		if err != nil {
			return nil, &InputError{Field: "record", Problem: err.Error()}
		}
		if err := change(s.Directory.WriteFile(ctx, otherFile, closed)); err != nil {
			return nil, err
		}
		r.report.Superseded = append(r.report.Superseded, other.Release)
	}
	if err := change(s.Directory.WriteFile(ctx, file, content)); err != nil {
		return nil, err
	}

	r.record = record
	r.report.Server, r.report.Release = s.Name, plan.Release.ID
	r.report.Outcome = ServerUnknown
	r.report.Record, r.report.Seq, r.report.Status = file, record.Seq, state.StatusPending
	r.report.Before, r.report.BeforeUnknown = "", records.CurrentUnknown
	if before, known := records.CurrentRelease(); known {
		r.report.Before = before
	}
	r.report.Current, r.report.CurrentUnknown = r.report.Before, r.report.BeforeUnknown
	return r, nil
}

// pending returns the pending record of the run. takeover is the record
// of an interrupted run of the release that the run takes over, or nil.
func (r *Rollout) pending(records Records, takeover *state.Release) state.Release {
	plan := r.plan
	var record state.Release
	base := map[string]state.ReleaseService{}
	record.Seq = records.Highest + 1
	if takeover != nil {
		// The members of the record that this version does not know are
		// kept.
		record, base = *takeover, takeover.Services
	}
	record.Format = state.Format
	record.Release = plan.Release.ID
	record.Kind = state.ReleaseDeploy
	if plan.Release.Rollback {
		record.Kind = state.ReleaseRollback
	}
	record.Status, record.Reason = state.StatusPending, nil
	record.ManifestHash, record.Version = plan.Release.ManifestHash, plan.Release.Version
	record.Previous = nil
	if before, known := records.CurrentRelease(); known {
		record.Previous = &before
	}
	record.Scope = state.Scope{All: true}
	if plan.Limited {
		record.Scope = state.Scope{Services: []string{}}
	}
	record.Services = map[string]state.ReleaseService{}
	for _, member := range plan.Members {
		name := member.Service.Name
		recreate := false
		if !member.NotSelected {
			recreate = member.Service.Recreate || r.recreate[name]
			if plan.Limited {
				record.Scope.Services = append(record.Scope.Services, name)
			}
		}
		record.Services[name] = member.entry(base[name], recreate)
	}
	// The entry of a stateful service keeps the members that this version
	// does not know, and the creation that the interrupted run of the
	// record states.
	earlier := record.Stateful
	record.Stateful = map[string]state.ReleaseStateful{}
	r.earlier = map[string]string{}
	for _, stateful := range plan.Stateful {
		entry := earlier[stateful.Name]
		r.earlier[stateful.Name] = entry.Action
		entry.Action, entry.Result = continued(entry.Action, stateful.Action), nil
		record.Stateful[stateful.Name] = entry
	}
	record.Operation = r.server.Operation
	record.Operator, record.ToolVersion = plan.Release.Operator, plan.Release.ToolVersion
	record.Created, record.Finished, record.Error = r.server.now(), nil, nil
	return record
}

// fits checks that the record can be read again in every form that the
// run can give it: a file of the state directory is read up to
// script.MaxFile bytes. The largest form is a failed record with its
// error.
func (r *Rollout) fits(record state.Release) error {
	// A control character takes the most bytes in a JSON text.
	largest := strings.Repeat("\x01", maxRecordMessage)
	service := strings.Repeat("x", maxRecordName)
	code := strings.Repeat("x", maxRecordName)
	closed, err := r.close(record, state.StatusFailed, state.ReasonNotStarted, func(string) string { return state.ResultNotStarted },
		&recordError{Phase: strings.Repeat("x", maxRecordName), Service: &service, Class: int(exit.Terminated), ErrorCode: &code, Message: largest})
	if err != nil {
		return err
	}
	content, err := closed.Encode()
	if err != nil {
		return &InputError{Field: "record", Problem: err.Error()}
	}
	if len(content) <= script.MaxFile {
		return nil
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.StateRecordTooLarge,
		Message:  "the release record of " + r.server.Name + " would be larger than a record that can be read again",
		Scope:    exit.Scope{Server: r.server.Name, Release: r.plan.Release.ID, Operation: r.server.Operation},
		Cause:    fmt.Sprintf("the record of the %d services of the server can take %d bytes, and a file of the state directory is read up to %d bytes", len(r.plan.Members), len(content), script.MaxFile),
		Observed: "nothing was changed",
		Next: []exit.Action{
			{Action: "reduce the definitions of the services that are placed on the server, or place fewer services on it, then deploy again", Command: "starshift deploy"},
		},
	}
}

// close returns the record of the run as it is closed: with its status,
// the reason of a failed record, the result of every selected service
// and, for a failed record, its error.
func (r *Rollout) close(record state.Release, status, reason string, result func(name string) string, failure *recordError) (state.Release, error) {
	finished := r.server.now()
	record.Status, record.Reason, record.Finished, record.Error = status, nil, &finished, nil
	if status == state.StatusFailed {
		record.Reason = &reason
	}
	services := make(map[string]state.ReleaseService, len(record.Services))
	for name, entry := range record.Services {
		entry.Result = nil
		if member, is := r.members[name]; is && !member.NotSelected {
			if got := result(name); got != "" {
				entry.Result = &got
			}
		}
		services[name] = entry
	}
	record.Services = services
	record.Stateful = r.statefulEntries(record.Stateful)
	if failure != nil {
		encoded, err := json.Marshal(failure)
		if err != nil {
			return state.Release{}, &InputError{Field: "record", Problem: err.Error()}
		}
		record.Error = encoded
	}
	return record, nil
}

// errorOf returns the error of a failed record for the error of a run.
func errorOf(phase, service string, err error) *recordError {
	failure := &recordError{Phase: phase, Class: int(exit.ClassOf(err)), Message: err.Error()}
	if service != "" {
		failure.Service = &service
	}
	var reported *exit.StructuredError
	if errors.As(err, &reported) {
		code := string(reported.Code)
		if len(code) > maxRecordName {
			code = code[:maxRecordName]
		}
		failure.ErrorCode, failure.Message = &code, reported.Message
		if reported.Scope.Phase != "" {
			failure.Phase = reported.Scope.Phase
		}
	}
	if len(failure.Phase) > maxRecordName {
		failure.Phase = failure.Phase[:maxRecordName]
	}
	failure.Phase = strings.ToValidUTF8(failure.Phase, "?")
	// A message is cut at a character, so that the record stays text.
	for len(failure.Message) > maxRecordMessage {
		_, size := utf8.DecodeLastRuneInString(failure.Message)
		failure.Message = failure.Message[:len(failure.Message)-size]
	}
	failure.Message = strings.ToValidUTF8(failure.Message, "?")
	return failure
}

// phaseRollout is the phase in which the services of a server are
// handled, as an error and a record name it.
const phaseRollout = "rollout"

// Run handles the selected services of the server one after another, each
// after the services that it needs, each by its procedure, and closes the
// record (design, section 7.2, rule 3;
// docs/spec/04-deployment-and-releases.md, REL-017):
//
//   - When a service fails, no further service is handled: the later
//     services keep their containers and get the result not_started.
//     Services that were made current are not reverted.
//   - A service that needs a stateful service which the run leaves as it
//     is, directly or through other services, is held back with the
//     result not_started, and the others proceed.
//   - The record is closed as succeeded when every selected service
//     reached the wanted state, which a service that is stopped on
//     purpose does with the result stopped, and as failed with the reason
//     error otherwise. A retirement that failed after its service was
//     made current does not fail the service: it is in Report.Later.
//   - When the connection, the lock or a change of the state directory is
//     lost, no further change is made, and the record stays as it is.
//   - When the work of the invocation ends with ctx, by a signal or by the
//     limit of --timeout, no further service begins, and the service in
//     hand is brought to the end that Deploy states. The server is then
//     closed as after a failure (REL-033), or as NotStarted closes it
//     when no service was handled yet.
//
// A run whose stateful services Prepare has not handled handles them
// first, as Prepare does.
//
// The error is nil for the outcome succeeded. For failed and partial it
// is the error of the service that failed, an *exit.StructuredError that
// names the services that were held back, or the error of the end of the
// work. For not_started it is the error of the end of the work. For
// unknown it is an *UnknownError.
func (r *Rollout) Run(ctx context.Context) (Report, error) {
	if r.closed {
		return r.report, &InputError{Field: "rollout", Problem: "the run has ended already"}
	}
	if !r.prepared {
		// The stateful services come before every application service.
		if report, err := r.prepare(ctx); err != nil {
			return report, err
		}
	}
	r.closed = true
	// The record is closed whatever becomes of ctx.
	work := context.WithoutCancel(ctx)
	var failure error
	failed, current, handled := "", false, 0
	results := map[string]string{}
	// A stateful service that was held back counts with the members that
	// are.
	heldBack := r.heldStateful()
	for _, name := range r.order {
		service := ServiceReport{Name: name}
		if reason := halted(ctx); failure == nil && reason != nil {
			// No further service begins.
			failure = r.haltedError(reason, handled)
		}
		switch {
		case failure != nil:
			service.Result = state.ResultNotStarted
		case r.held[name] != "":
			handled++
			service.Result, service.HeldBy = state.ResultNotStarted, r.held[name]
			heldBack = append(heldBack, name)
		default:
			handled++
			wanted := r.members[name].Service
			wanted.Recreate = wanted.Recreate || r.recreate[name]
			r.server.tell(Progress{Service: name})
			out, err := r.server.Deploy(ctx, wanted)
			service.Outcome, service.Err = out, err
			var stopped *UnknownError
			switch {
			case err == nil:
				service.Result = out.Result
				if out.Retirement != nil {
					r.report.Later = append(r.report.Later, out.Retirement)
				}
			case errors.As(err, &stopped):
				// No further change is made on the server.
				r.server.tell(Progress{Service: name, Ended: true, Err: err})
				r.report.Services = append(r.report.Services, service)
				r.report.Outcome, r.report.Current, r.report.CurrentUnknown = ServerUnknown, "", true
				return r.report, err
			default:
				service.Result = state.ResultFailed
				failure, failed = err, name
			}
			if (out.Action == ActionCreate || out.Action == ActionReplace) && out.Result == state.ResultDone {
				current = true
			}
			r.server.tell(Progress{Service: name, Ended: true, Result: service.Result, Err: err})
		}
		results[name] = service.Result
		r.report.Services = append(r.report.Services, service)
	}

	if failure == nil && len(heldBack) == 0 {
		return r.finish(work, state.StatusSucceeded, "", ServerSucceeded, results, nil, nil)
	}
	if handled == 0 && failure != nil {
		// The work ended before a service of the server was handled.
		return r.finish(work, state.StatusFailed, state.ReasonNotStarted, ServerNotStarted, results, errorOf(phaseRollout, "", failure), failure)
	}
	outcome := ServerFailed
	if current || exit.ClassOf(failure) == exit.Partial {
		outcome = ServerPartial
	}
	if failure == nil {
		failure, failed = r.heldBackError(heldBack, outcome == ServerPartial), heldBack[0]
	}
	return r.finish(work, state.StatusFailed, state.ReasonError, outcome, results, errorOf(phaseRollout, failed, failure), failure)
}

// haltedError returns the error of a server on which the work of the
// invocation ended before every selected service was handled. handled is
// the number of services that were handled before.
func (r *Rollout) haltedError(reason *ending.EndError, handled int) *exit.StructuredError {
	observed := "no service of the server was handled; what served before serves"
	if handled > 0 {
		observed = "the services that were not handled keep their containers; the services that were handled before are as their results state"
	}
	stopped := &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.TimeoutInvocation,
		Message:  "the rollout on " + r.server.Name + " was stopped before every service was handled, because the limit of --timeout was reached",
		Scope:    exit.Scope{Server: r.server.Name, Release: r.plan.Release.ID, Operation: r.server.Operation, Phase: phaseRollout},
		Cause:    reason.Error(),
		Observed: observed,
		Next:     []exit.Action{{Action: "deploy again: the run continues the release", Command: "starshift deploy"}},
	}
	if reason.Signal != 0 {
		stopped.Class, stopped.Code = reason.Signal.Class(), exit.InterruptedSignal
		stopped.Message = "the rollout on " + r.server.Name + " was stopped before every service was handled, because a signal arrived"
	}
	return stopped
}

// NotStarted closes the record of a server whose services the run does
// not handle: a server of a later batch after a failure, and every server
// when the run ends between the prepare phase and the first service
// (docs/spec/04-deployment-and-releases.md, REL-028 and REL-029). The
// record is closed as failed with the reason not_started, and every
// selected service has the result not_started. cause is the error
// because of which the run ended, which the record names, or nil.
//
// The error is nil when the record is closed, and an *UnknownError when
// its closing was not confirmed.
func (r *Rollout) NotStarted(ctx context.Context, cause *exit.StructuredError) (Report, error) {
	if r.closed {
		return r.report, &InputError{Field: "rollout", Problem: "the run has ended already"}
	}
	r.closed = true
	// The record is closed whatever becomes of ctx.
	ctx = context.WithoutCancel(ctx)
	r.notPrepared()
	results := map[string]string{}
	for _, name := range r.order {
		results[name] = state.ResultNotStarted
		r.report.Services = append(r.report.Services, ServiceReport{Name: name, Result: state.ResultNotStarted})
	}
	var recorded *recordError
	if cause != nil {
		recorded = errorOf("", "", cause)
	}
	return r.finish(ctx, state.StatusFailed, state.ReasonNotStarted, ServerNotStarted, results, recorded, nil)
}

// finish closes the record with one durable write and completes the
// report. reported is the error that the run returns when the record is
// closed.
func (r *Rollout) finish(ctx context.Context, status, reason string, outcome ServerOutcome, results map[string]string, recorded *recordError, reported error) (Report, error) {
	closed, err := r.close(r.record, status, reason, func(name string) string { return results[name] }, recorded)
	if err != nil {
		return r.report, err
	}
	content, err := closed.Encode()
	if err != nil {
		return r.report, &InputError{Field: "record", Problem: err.Error()}
	}
	if err := r.server.Directory.WriteFile(ctx, r.report.Record, content); err != nil {
		// Whether the record is closed is not known.
		r.report.Outcome, r.report.Current, r.report.CurrentUnknown = ServerUnknown, "", true
		return r.report, &UnknownError{Server: r.server.Name, Step: stepRecord, Changed: true, Cause: err}
	}
	r.record = closed
	r.report.Outcome, r.report.Status = outcome, status
	if status == state.StatusSucceeded {
		r.report.Current, r.report.CurrentUnknown = r.plan.Release.ID, false
	}
	return r.report, reported
}

// heldBackError returns the error of a server on which services were held
// back and no service failed. It names the services, the stateful
// services that hold them back and both commands that settle an update
// (docs/spec/04-deployment-and-releases.md, REL-029).
func (r *Rollout) heldBackError(names []string, partial bool) *exit.StructuredError {
	class, observed := exit.Failed, "the services that were held back keep their containers, and nothing that serves was changed"
	if partial {
		class, observed = exit.Partial, "the services that were held back keep their containers, and other services of the server run the release"
	}
	var causes []string
	var next []exit.Action
	seen := map[string]bool{}
	for _, name := range names {
		by := r.held[name]
		causes = append(causes, fmt.Sprintf("%s needs the stateful service %s, directly or through other services", name, by))
		if seen[by] {
			continue
		}
		seen[by] = true
		next = append(next,
			exit.Action{Action: "continue the update of " + by, Command: "starshift service update " + by},
			exit.Action{Action: "or return " + by + " to its previous definition", Command: "starshift service update " + by + " --previous"},
		)
	}
	return &exit.StructuredError{
		Class:    class,
		Code:     exit.RolloutHeldBack,
		Message:  "services were held back on " + r.server.Name + ": " + strings.Join(names, ", "),
		Scope:    exit.Scope{Server: r.server.Name, Service: names[0], Release: r.plan.Release.ID, Operation: r.server.Operation, Phase: phaseRollout},
		Cause:    strings.Join(causes, "; ") + "; the update of a stateful service that was interrupted or has failed is left as it is",
		Observed: observed,
		Next:     append(next, exit.Action{Action: "then deploy again", Command: "starshift deploy"}),
	}
}
