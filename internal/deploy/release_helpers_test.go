package deploy

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/state"
)

// The services of the tests of a run, beside the service "worker", a
// third release with its definition hash, and what a record states about
// a release.
const (
	cacheName    = "cache"
	webName      = "web"
	otherRelease = "20261225-080000-0a1b2c3d"
	otherHash    = "1:3333333333333333333333333333333333333333333333333333333333333333"
	manifestHash = "sha256:4444444444444444444444444444444444444444444444444444444444444444"
	version      = "4f2a91c"
	operator     = "ana@laptop"
	toolVersion  = "1.0.0"
	platform     = "linux/amd64"
)

// serverUnchanged is the outcome of a server on which the plan holds no
// change. The command of the tests reports it; a run does not.
const serverUnchanged ServerOutcome = "unchanged"

// targetOf returns a service of the tests.
func (w *world) targetOf(name string) Target {
	return Target{Namespace: w.namespace, Name: name}
}

// containerOf creates a container of a service on the server itself, as
// an earlier run left it, and starts it when running is set.
func (w *world) containerOf(name string, d Definition, running bool) *state.Container {
	w.tb.Helper()
	w.suffix++
	containerName := containerName(w.targetOf(name), d.Release, fmt.Sprintf("OLD%d", w.suffix))
	id, err := w.server.ContainerCreate(w.tb.Context(), d.spec(w.targetOf(name), containerName, operationOf(0)))
	if err != nil {
		w.tb.Fatalf("ContainerCreate: got %v, want no error", err)
	}
	if running {
		if err := w.server.ContainerStart(w.tb.Context(), id); err != nil {
			w.tb.Fatalf("ContainerStart: got %v, want no error", err)
		}
		// The container has passed its health check long ago.
		w.clock.Advance(time.Minute)
	}
	return &state.Container{ID: id, Name: containerName}
}

// putService writes the record of a service of the starting state,
// without a fixed script.
func (w *world) putService(name, wanted, release string, c *state.Container, replacing bool) {
	w.tb.Helper()
	record := state.Service{
		Format:    state.Format,
		Service:   name,
		Wanted:    wanted,
		Release:   release,
		Container: c,
		Replacing: replacing,
		Operation: operationOf(0),
		Time:      time.Date(2026, time.December, 20, 10, 15, 0, 0, time.UTC),
	}
	content, err := record.Encode()
	if err != nil {
		w.tb.Fatalf("encode the record: got %v, want no error", err)
	}
	file, err := w.namespace.ServiceFile(name)
	if err != nil {
		w.tb.Fatalf("ServiceFile: got %v, want no error", err)
	}
	w.server.Files().WriteFile(w.tb, file, content)
}

// serviceRecord returns the record of a service, or nil when it has none.
func (w *world) serviceRecord(name string) *state.Service {
	w.tb.Helper()
	file, err := w.namespace.ServiceFile(name)
	if err != nil {
		w.tb.Fatalf("ServiceFile: got %v, want no error", err)
	}
	data, err := w.server.Files().ReadFile(w.tb.Context(), file)
	if err != nil {
		return nil
	}
	record, err := state.DecodeService(file, data)
	if err != nil {
		w.tb.Fatalf("decode the record: got %v, want no error", err)
	}
	return &record
}

// containersOf returns the containers of a service on the server.
func (w *world) containersOf(name string) []engine.ContainerSummary {
	w.tb.Helper()
	listed, err := w.server.ContainerList(w.tb.Context(), w.targetOf(name).selection())
	if err != nil {
		w.tb.Fatalf("ContainerList: got %v, want no error", err)
	}
	return listed
}

// definitionOf returns the definition of a service of the tests in a
// release. The service "cache" has the same definition in the old and in
// the new release: no release after the old one changed it.
func definitionOf(name, release string) Definition {
	switch {
	case release == otherRelease:
		return definition(otherRelease, newImage, otherHash)
	case release == oldRelease, name == cacheName:
		return definition(release, oldImage, oldHash)
	default:
		return definition(release, newImage, newHash)
	}
}

// plan returns the plan of the tests: the new release with the three
// services in the order of their declaration. The service "worker" is
// replaced stop-first and needs "web", which is replaced with overlap,
// and "cache" is as the old release left it.
func (w *world) plan() Plan {
	former := oldDefinition()
	member := func(name string, mode Mode, needs ...string) Member {
		service := Service{Target: w.targetOf(name), Mode: mode, Definition: definitionOf(name, newRelease)}
		if mode == StopFirst {
			service.Former = &former
		}
		return Member{
			Service:  service,
			Needs:    needs,
			Platform: platform,
			Rendered: json.RawMessage(`{"command": ["serve", "` + name + `"]}`),
		}
	}
	return Plan{
		Namespace: w.namespace,
		Release:   Release{ID: newRelease, ManifestHash: manifestHash, Version: version, Operator: operator, ToolVersion: toolVersion},
		Members: []Member{
			member(serviceName, StopFirst, webName),
			member(webName, StartFirst),
			member(cacheName, StartFirst),
		},
	}
}

// past returns a release record of a starting state: the record of a run
// of a release for the three services.
func (w *world) past(seq uint64, release, status string) state.Release {
	// Each record is one hour newer than the one before it.
	created := time.Date(2026, time.December, 20, 10, 15, 0, 0, time.UTC)
	for range seq {
		created = created.Add(time.Hour)
	}
	record := state.Release{
		Format:       state.Format,
		Release:      release,
		Seq:          seq,
		Kind:         state.ReleaseDeploy,
		Status:       status,
		ManifestHash: manifestHash,
		Version:      version,
		Scope:        state.Scope{All: true},
		Services:     map[string]state.ReleaseService{},
		Stateful:     map[string]state.ReleaseStateful{},
		Operation:    operationOf(0),
		Operator:     operator,
		ToolVersion:  toolVersion,
		Created:      created,
	}
	for _, name := range []string{serviceName, webName, cacheName} {
		d := definitionOf(name, release)
		mode := state.ModeStartFirst
		if name == serviceName {
			mode = state.ModeStopFirst
		}
		entry := state.ReleaseService{
			Image: d.Image, Platform: platform, DefinitionHash: d.Hash, Mode: mode,
			Definition: json.RawMessage(`{}`), Files: json.RawMessage(`[]`), Assets: json.RawMessage(`null`), Routes: json.RawMessage(`[]`),
		}
		if status == state.StatusSucceeded {
			done := state.ResultDone
			entry.Result = &done
		}
		record.Services[name] = entry
	}
	if status != state.StatusPending {
		finished := created.Add(time.Minute)
		record.Finished = &finished
	}
	if status == state.StatusFailed {
		reason := state.ReasonError
		record.Reason = &reason
	}
	return record
}

// putRelease writes a release record of the starting state, without a
// fixed script.
func (w *world) putRelease(record state.Release) {
	w.tb.Helper()
	file, err := w.namespace.ReleaseFile(record.Seq, record.Release)
	if err != nil {
		w.tb.Fatalf("ReleaseFile: got %v, want no error", err)
	}
	content, err := record.Encode()
	if err != nil {
		w.tb.Fatalf("encode the release record: got %v, want no error", err)
	}
	w.server.Files().WriteFile(w.tb, file, content)
}

// releases returns the release records of the server that can be read,
// in the order of their sequence numbers, and the names of the files that
// cannot.
func (w *world) releases() (records []state.Release, unreadable []string) {
	w.tb.Helper()
	names, err := w.server.Files().ReadDir(w.tb.Context(), w.namespace.ReleasesDir())
	if err != nil {
		return nil, nil
	}
	for _, name := range names {
		file := w.namespace.ReleasesDir() + "/" + name
		data, err := w.server.Files().ReadFile(w.tb.Context(), file)
		if err != nil {
			w.tb.Fatalf("read %s: got %v, want no error", file, err)
		}
		record, err := state.DecodeRelease(file, data)
		if err != nil {
			unreadable = append(unreadable, name)
			continue
		}
		records = append(records, record)
	}
	slices.SortFunc(records, func(a, b state.Release) int { return cmp.Compare(a.Seq, b.Seq) })
	return records, unreadable
}

// statuses describes the release records of the server in one line: the
// sequence number, the release and the status of each, with the reason of
// a failed one.
func (w *world) statuses() string {
	w.tb.Helper()
	records, unreadable := w.releases()
	text := ""
	for _, record := range records {
		name := map[string]string{oldRelease: "old", newRelease: "new", otherRelease: "other"}[record.Release]
		if name == "" {
			name = record.Release
		}
		text += fmt.Sprintf("%d:%s:%s", record.Seq, name, record.Status)
		if record.Reason != nil {
			text += "/" + *record.Reason
		}
		text += " "
	}
	for _, name := range unreadable {
		text += "unreadable:" + name + " "
	}
	return text
}

// The starting states of the tests of a run.

// live is a server on which the old release is current: its record is
// succeeded, and one container of each service runs.
func live(w *world) {
	for _, name := range []string{cacheName, webName, serviceName} {
		w.putService(name, state.WantedRunning, oldRelease, w.containerOf(name, oldDefinition(), true), false)
	}
	w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
}

// diedAfterOpen is a run of the new release that died after it wrote its
// pending record and before it handled a service.
func diedAfterOpen(w *world) {
	live(w)
	w.putRelease(w.past(2, newRelease, state.StatusPending))
}

// diedInWeb is a run of the new release that died while it replaced
// "web", before the current container changed: a new container of "web"
// runs as a leftover.
func diedInWeb(w *world) {
	diedAfterOpen(w)
	w.containerOf(webName, newDefinition(), true)
}

// diedAfterWeb is a run of the new release that died after it made the
// new container of "web" current: the former one still runs.
func diedAfterWeb(w *world) {
	w.putService(cacheName, state.WantedRunning, oldRelease, w.containerOf(cacheName, oldDefinition(), true), false)
	w.containerOf(webName, oldDefinition(), true)
	w.putService(webName, state.WantedRunning, newRelease, w.containerOf(webName, newDefinition(), true), false)
	w.putService(serviceName, state.WantedRunning, oldRelease, w.containerOf(serviceName, oldDefinition(), true), false)
	w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
	w.putRelease(w.past(2, newRelease, state.StatusPending))
}

// diedInWorker is a run of the new release that died after the point of
// no return of "worker": "web" is done, the record of "worker" carries
// the mark, its old container still runs, and a new one has run.
func diedInWorker(w *world) {
	w.putService(cacheName, state.WantedRunning, oldRelease, w.containerOf(cacheName, oldDefinition(), true), false)
	w.putService(webName, state.WantedRunning, newRelease, w.containerOf(webName, newDefinition(), true), false)
	w.containerOf(serviceName, oldDefinition(), true)
	w.containerOf(serviceName, newDefinition(), true)
	w.putService(serviceName, state.WantedRunning, newRelease, nil, true)
	w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
	w.putRelease(w.past(2, newRelease, state.StatusPending))
}

// diedBeforeClose is a run of the new release that died after every
// service was made current and before it closed its record.
func diedBeforeClose(w *world) {
	w.putService(cacheName, state.WantedRunning, oldRelease, w.containerOf(cacheName, oldDefinition(), true), false)
	w.putService(webName, state.WantedRunning, newRelease, w.containerOf(webName, newDefinition(), true), false)
	w.putService(serviceName, state.WantedRunning, newRelease, w.containerOf(serviceName, newDefinition(), true), false)
	w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
	w.putRelease(w.past(2, newRelease, state.StatusPending))
}

// otherPending is a server on which the old release is current and a run
// of another release died: its record is pending, and a container of
// "web" that it created was never started.
func otherPending(w *world) {
	live(w)
	w.putRelease(w.past(2, otherRelease, state.StatusPending))
	w.containerOf(webName, definitionOf(webName, otherRelease), false)
}

// roll makes the steps of a deployment of a plan on one server, as a
// command makes them under its lock: it reads the release records,
// leaves a server alone on which the plan holds no change, and otherwise
// opens the run and handles the services. A server that is left alone
// has the outcome unchanged.
func roll(ctx context.Context, s *Server, plan Plan) (Report, error) {
	records, err := s.Records(ctx, plan.Namespace)
	if err != nil {
		return Report{}, err
	}
	// The services are compared only where the answer can be "unchanged".
	if current, known := records.CurrentRelease(); known && current == plan.Release.ID {
		comparisons := map[string]Comparison{}
		for _, member := range plan.Members {
			comparison, err := s.Compare(ctx, member.Service)
			if err != nil {
				return Report{}, err
			}
			comparisons[member.Service.Name] = comparison
		}
		if plan.Unchanged(records, comparisons) {
			return Report{Server: s.Name, Release: plan.Release.ID, Outcome: serverUnchanged, Before: current, Current: current}, nil
		}
	}
	rollout, err := s.Open(ctx, plan, records)
	if err != nil {
		return Report{}, err
	}
	return rollout.Run(ctx)
}

// rollScenario returns the scenario of a deployment of the plan of the
// tests from a starting state. The run of a deployment changes a server
// only while its record is pending, which the monitor of the scenario
// checks.
func rollScenario(build func(tb testing.TB) *world, setup func(w *world)) fault.Scenario {
	s := scenarioIn(build, setup, func(ctx context.Context, w *world, s *Server) (Outcome, error) {
		report, err := roll(ctx, s, w.plan())
		var stopped *UnknownError
		switch {
		case err == nil && report.Outcome != ServerSucceeded && report.Outcome != serverUnchanged:
			w.tb.Errorf("outcome of a run without an error: got %s, want succeeded or unchanged", report.Outcome)
		case errors.As(err, &stopped) && report.Outcome != ServerUnknown && report.Outcome != "":
			w.tb.Errorf("outcome of a run that stopped: got %s, want unknown", report.Outcome)
		}
		var out Outcome
		if len(report.Later) > 0 {
			out.Retirement = report.Later[0]
		}
		return out, err
	})
	s.Options = fault.Options{Release: true}
	return s
}

// putGate writes the gate of a release with one entry in a state, or a
// file that cannot be read where the state is empty.
func (w *world) putGate(release, entry string) {
	w.tb.Helper()
	file, err := w.namespace.ReleaseGateFile(release)
	if err != nil {
		w.tb.Fatalf("ReleaseGateFile: got %v, want no error", err)
	}
	content := []byte("{")
	if entry != "" {
		gate := state.Gate{Format: state.Format, Subject: release, Servers: []string{serverName}, Entries: []state.GateEntry{
			{Name: "migrate", Where: state.WhereOperator, State: entry, Operation: operationOf(0), Time: time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)},
		}}
		if content, err = gate.Encode(); err != nil {
			w.tb.Fatalf("encode the gate: got %v, want no error", err)
		}
	}
	w.server.Files().WriteFile(w.tb, file, content)
}
