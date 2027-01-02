package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// image puts an image with a scripted process into the image store of
// the server and returns its reference.
func (w *world) image(process model.Process) string {
	w.suffix++
	reference := fmt.Sprintf("registry.example.com/shop/test@sha256:%064x", w.suffix)
	w.server.AddImage(model.Image{Process: process}, reference)
	return reference
}

// elapsed returns the time of the model that f takes.
func (w *world) elapsed(f func()) time.Duration {
	begin := w.clock.Now()
	f()
	return w.clock.Now().Sub(begin)
}

// running returns the containers of the service that run.
func (w *world) running() []engine.ContainerSummary {
	w.tb.Helper()
	var found []engine.ContainerSummary
	for _, c := range w.containers() {
		if c.State == engine.StateRunning {
			found = append(found, c)
		}
	}
	return found
}

// tail returns the content of the one kept log tail, or fails the test.
func (w *world) tail() (file string, content []byte) {
	w.tb.Helper()
	names := w.tails()
	if len(names) != 1 {
		w.tb.Fatalf("kept log tails: got %v, want one", names)
	}
	file = w.namespace.LogsDir() + "/" + names[0]
	content, err := w.server.Files().ReadFile(w.tb.Context(), file)
	if err != nil {
		w.tb.Fatalf("read the kept log tail: got %v, want no error", err)
	}
	return file, content
}

// anonymousVolumes returns the number of anonymous volumes of the
// server.
func (w *world) anonymousVolumes() int {
	w.tb.Helper()
	volumes, err := w.server.VolumeList(w.tb.Context(), nil)
	if err != nil {
		w.tb.Fatalf("VolumeList: got %v, want no error", err)
	}
	count := 0
	for _, v := range volumes {
		if _, anonymous := v.Labels["com.docker.volume.anonymous"]; anonymous {
			count++
		}
	}
	return count
}

// hooked is an engine that tells a test of a request before the request
// is sent.
type hooked struct {
	engine.Engine
	before func(op, subject string)
}

func (h hooked) ContainerCreate(ctx context.Context, spec engine.ContainerSpec) (string, error) {
	h.before("ContainerCreate", spec.Name)
	return h.Engine.ContainerCreate(ctx, spec)
}

func (h hooked) ContainerStart(ctx context.Context, id string) error {
	h.before("ContainerStart", id)
	return h.Engine.ContainerStart(ctx, id)
}

func (h hooked) ContainerInspect(ctx context.Context, id string) (engine.Container, error) {
	h.before("ContainerInspect", id)
	return h.Engine.ContainerInspect(ctx, id)
}

func (h hooked) ContainerKill(ctx context.Context, id, signal string) error {
	h.before("ContainerKill "+signal, id)
	return h.Engine.ContainerKill(ctx, id, signal)
}

// Spec: REL-015, REL-007, SVC-012, SVC-014, SVC-025, SVC-026, SVC-028, DAT-029, DAT-039
func TestDeploy_StartFirst_Replaces(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	former := w.container(oldDefinition(), true)
	w.put(state.WantedRunning, oldRelease, former, false)
	if _, err := w.server.VolumeCreate(t.Context(), engine.VolumeSpec{Name: "shop-production-uploads"}); err != nil {
		t.Fatalf("VolumeCreate: got %v, want no error", err)
	}

	service := w.wanted(StartFirst)
	service.Definition.StopTimeout = 2 * time.Minute
	service.Definition.Labels = map[string]string{"com.example.team": "storefront"}
	service.Definition.Mounts = []Mount{{Mount: engine.Mount{Type: engine.MountVolume, Source: "shop-production-uploads", Target: "/uploads"}, Shared: true}}

	// The former container gets its stop signal only after the new one
	// is current, and both have their own names while both run.
	server := w.direct(1)
	var names []string
	server.Engine = hooked{Engine: w.server, before: func(op, _ string) {
		if op != "ContainerKill SIGTERM" {
			return
		}
		record := w.record()
		if record.Container == nil || record.Container.ID == former.ID {
			t.Errorf("record at the stop signal for the former container: got %+v, want the new container as the current one", record.Container)
		}
		for _, c := range w.running() {
			names = append(names, c.Name)
		}
	}}
	out, err := server.Deploy(t.Context(), service)
	if err != nil {
		t.Fatalf("Deploy: got %v, want no error", err)
	}
	if out.Action != ActionReplace || out.Result != state.ResultDone || out.Retirement != nil || !out.Changed {
		t.Errorf("outcome: got %+v, want a replacement with the result done and no failed retirement", out)
	}
	if len(names) != 2 || !suffixPattern(newRelease).MatchString(names[1]) || names[0] != former.Name {
		t.Errorf("containers that run at the stop signal for the former one: got %q, want the former container and one of the new release", names)
	}

	listed := w.containers()
	if len(listed) != 1 {
		t.Fatalf("containers of the service: got %d, want the new one only", len(listed))
	}
	current := w.inspect(listed[0].ID)
	record := w.record()
	if record.Container == nil || record.Container.ID != current.ID || record.Container.Name != current.Name ||
		record.Wanted != state.WantedRunning || record.Release != newRelease || record.Replacing || record.Operation != operationOf(1) {
		t.Errorf("record: got %+v with the container %+v, want the new container %s of the new release, written by the operation", record, record.Container, current.ID)
	}
	if out.Current == nil || out.Current.ID != current.ID {
		t.Errorf("current container of the outcome: got %+v, want %s", out.Current, current.ID)
	}
	wantLabels := map[string]string{
		"com.example.team": "storefront",
		LabelProject:       project,
		LabelEnvironment:   environment,
		LabelService:       serviceName,
		LabelRelease:       newRelease,
		LabelHash:          newHash,
		LabelOperation:     operationOf(1),
	}
	for name, want := range wantLabels {
		if got := current.Labels[name]; got != want {
			t.Errorf("label %s: got %q, want %q", name, got, want)
		}
	}
	if len(current.Labels) != len(wantLabels) {
		t.Errorf("labels: got %v, want %v", current.Labels, wantLabels)
	}
	if !suffixPattern(newRelease).MatchString(current.Name) {
		t.Errorf("name: got %q, want project, environment, service, release and a suffix of four characters", current.Name)
	}
	if current.State != engine.StateRunning || current.Image != newImage || current.RestartPolicy != engine.RestartUnlessStopped || current.StopTimeout != 2*time.Minute {
		t.Errorf("new container: got state %s, image %s, restart policy %s and stop timeout %s, want a running container of the definition",
			current.State, current.Image, current.RestartPolicy, current.StopTimeout)
	}
	// The anonymous volume of the former container went with it, and the
	// declared volume stays.
	if got := w.anonymousVolumes(); got != 1 {
		t.Errorf("anonymous volumes: got %d, want that of the new container only", got)
	}
	if _, err := w.server.VolumeInspect(t.Context(), "shop-production-uploads"); err != nil {
		t.Errorf("declared volume after the replacement: got %v, want the volume", err)
	}
	if tails := w.tails(); len(tails) != 0 {
		t.Errorf("kept log tails: got %v, want none for a container that was retired", tails)
	}
}

// Spec: REL-015, REL-030, SVC-019, SVC-020, OPR-028, SVC-025
func TestDeploy_NewContainerFails(t *testing.T) {
	scripttest.Require(t)
	lines := make([]string, 500)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+1)
	}
	tests := []struct {
		name    string
		process model.Process
		change  func(d *Definition, w *world)
		code    exit.Code
		// cause is a part of the cause of the error.
		cause string
		// atLeast and below bound the time of the model that the
		// procedure takes.
		atLeast, below time.Duration
		// lines is the number of lines of the kept log tail, or 0 when
		// none is kept.
		lines int
	}{
		{
			// REL-015-1 and SVC-020-3.
			name:    "exits_after_three_seconds",
			process: model.Process{Health: engine.HealthHealthy, HealthAfter: 10 * time.Second, Exit: &model.Exit{After: 3 * time.Second, Code: 1}, Output: []string{"missing DATABASE_URL"}},
			change:  func(d *Definition, _ *world) { d.RestartPolicy = engine.RestartNo },
			code:    exit.RolloutNotReady, cause: `the container is in the state "exited", with the exit code 1`,
			atLeast: 3 * time.Second, below: 5 * time.Second, lines: 1,
		},
		{
			name:    "exits_and_is_restarted",
			process: model.Process{Health: engine.HealthHealthy, HealthAfter: 10 * time.Second, Exit: &model.Exit{After: 2500 * time.Millisecond, Code: 1}, Output: []string{"crash"}},
			code:    exit.RolloutNotReady, cause: "restart",
			atLeast: 2 * time.Second, below: 5 * time.Second, lines: 2,
		},
		{
			name:    "never_healthy",
			process: model.Process{Health: engine.HealthStarting, Output: []string{"waiting"}},
			code:    exit.RolloutNotReady, cause: `the readiness timeout of 30s passed; the health check of the container reported "starting" last`,
			atLeast: 30 * time.Second, below: 35 * time.Second, lines: 1,
		},
		{
			// Unhealthy alone is no failure: the check fails at the
			// timeout only.
			name:    "unhealthy",
			process: model.Process{Health: engine.HealthUnhealthy, HealthAfter: time.Second, Output: []string{"waiting"}},
			code:    exit.RolloutNotReady, cause: `reported "unhealthy" last`,
			atLeast: 30 * time.Second, below: 35 * time.Second, lines: 1,
		},
		{
			// SVC-019-1.
			name:    "running_period_and_a_process_that_exits_after_each_start",
			process: model.Process{Exit: &model.Exit{After: 3 * time.Second, Code: 1}, Output: []string{"crash"}},
			change: func(d *Definition, _ *world) {
				d.Readiness = Readiness{Check: CheckRunning, Timeout: readyTimeout, StablePeriod: 10 * time.Second}
			},
			code: exit.RolloutNotReady, cause: "restart",
			atLeast: 3 * time.Second, below: 6 * time.Second, lines: 1,
		},
		{
			// SVC-020-4.
			name:    "five_hundred_log_lines",
			process: model.Process{Health: engine.HealthHealthy, HealthAfter: 10 * time.Second, Exit: &model.Exit{After: time.Second, Code: 3}, Output: lines},
			change:  func(d *Definition, _ *world) { d.RestartPolicy = engine.RestartNo },
			code:    exit.RolloutNotReady, cause: "exit code 3",
			atLeast: time.Second, below: 3 * time.Second, lines: 200,
		},
		{
			name:    "port_in_use",
			process: model.Process{Health: engine.HealthHealthy, Output: []string{"never written"}},
			change: func(d *Definition, w *world) {
				port := engine.Port{HostPort: 5000, ContainerPort: 5000, Protocol: "tcp"}
				d.Ports = []engine.Port{port}
				w.server.BindPort(port)
			},
			code: exit.RolloutCreateFailed, cause: "port is already allocated",
			below: time.Second,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			former := w.container(oldDefinition(), true)
			w.put(state.WantedRunning, oldRelease, former, false)
			before := w.inspect(former.ID)

			service := w.wanted(StartFirst)
			service.Definition.Image = w.image(tt.process)
			if tt.change != nil {
				tt.change(&service.Definition, w)
			}
			var out Outcome
			var err error
			took := w.elapsed(func() { out, err = w.direct(1).Deploy(t.Context(), service) })
			reported := structured(t, err)
			if reported.Class != exit.Failed || reported.Code != tt.code {
				t.Errorf("error: got class %d and code %s, want class 1 and %s", reported.Class, reported.Code, tt.code)
			}
			if !strings.Contains(reported.Cause, tt.cause) {
				t.Errorf("cause: got %q, want it to contain %q", reported.Cause, tt.cause)
			}
			want := exit.Scope{Server: serverName, Service: serviceName, Release: newRelease, Operation: operationOf(1)}
			if reported.Scope != want {
				t.Errorf("scope: got %+v, want %+v", reported.Scope, want)
			}
			if len(reported.Next) == 0 || reported.Message == "" {
				t.Errorf("error: got message %q and next actions %v, want both", reported.Message, reported.Next)
			}
			if took < tt.atLeast || took >= tt.below {
				t.Errorf("time of the procedure: got %s, want %s or more and less than %s", took, tt.atLeast, tt.below)
			}
			if out.Result != state.ResultFailed || out.Current == nil || out.Current.ID != former.ID {
				t.Errorf("outcome: got result %q and current container %+v, want failed and the former container", out.Result, out.Current)
			}

			// The current container is untouched, and the new container is
			// gone.
			listed := w.containers()
			if len(listed) != 1 || listed[0].ID != former.ID {
				t.Fatalf("containers of the service: got %d, want the former one only", len(listed))
			}
			after := w.inspect(former.ID)
			if after.State != engine.StateRunning || !after.StartedAt.Equal(before.StartedAt) || after.RestartPolicy != before.RestartPolicy {
				t.Errorf("former container: got state %s, start %s and policy %s, want it untouched", after.State, after.StartedAt, after.RestartPolicy)
			}
			if record := w.record(); record.Container == nil || record.Container.ID != former.ID || record.Release != oldRelease || record.Replacing {
				t.Errorf("record: got %+v, want it unchanged", record)
			}
			if !strings.Contains(reported.Observed, "is untouched and runs") {
				t.Errorf("observed state: got %q, want it to state that the current container runs untouched", reported.Observed)
			}

			// The log tail is kept before the removal and named in the
			// error.
			if tt.lines == 0 {
				if tails := w.tails(); len(tails) != 0 {
					t.Errorf("kept log tails: got %v, want none for a container that wrote nothing", tails)
				}
				return
			}
			file, content := w.tail()
			if got := bytes.Count(content, []byte("\n")); got != tt.lines {
				t.Errorf("lines of the kept log tail: got %d, want %d", got, tt.lines)
			}
			if tt.lines == logTail && (!bytes.Contains(content, []byte(" line 301\n")) || !bytes.HasSuffix(content, []byte(" line 500\n")) || bytes.Contains(content, []byte(" line 300\n"))) {
				t.Errorf("kept log tail: got lines other than the last 200")
			}
			if !strings.Contains(reported.Observed, file) || len(out.KeptLogs) != 1 || out.KeptLogs[0] != file {
				t.Errorf("kept log tail %q: got observed state %q and outcome %v, want both to name it", file, reported.Observed, out.KeptLogs)
			}
			if len(reported.Next) == 0 || reported.Next[0].Command != "starshift logs worker --kept" {
				t.Errorf("next actions: got %+v, want the command that reads the kept log tail first", reported.Next)
			}
		})
	}
}

// Spec: SVC-017, SVC-018, SVC-019, SVC-020
func TestDeploy_Readiness(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name      string
		process   model.Process
		readiness Readiness
		// atLeast and below bound the time from the start to readiness.
		atLeast, below time.Duration
	}{
		{
			// SVC-017-1: the check is first successful 6 s after the
			// start.
			name:      "healthy_after_six_seconds",
			process:   model.Process{Health: engine.HealthHealthy, HealthAfter: 6 * time.Second},
			readiness: Readiness{Check: CheckHealth, Timeout: 30 * time.Second},
			atLeast:   6 * time.Second, below: 7 * time.Second,
		},
		{
			// SVC-020-2.
			name:      "ready_after_seventy_seconds_within_two_minutes",
			process:   model.Process{Health: engine.HealthHealthy, HealthAfter: 70 * time.Second},
			readiness: Readiness{Check: CheckHealth, Timeout: 2 * time.Minute},
			atLeast:   70 * time.Second, below: 71 * time.Second,
		},
		{
			// SVC-019-2.
			name:      "running_period_of_ten_seconds",
			process:   model.Process{},
			readiness: Readiness{Check: CheckRunning, Timeout: 30 * time.Second, StablePeriod: 10 * time.Second},
			atLeast:   10 * time.Second, below: 11 * time.Second,
		},
		{
			name:      "running_period_of_a_container_with_a_health_check_that_fails",
			process:   model.Process{Health: engine.HealthUnhealthy, HealthAfter: time.Second},
			readiness: Readiness{Check: CheckRunning, Timeout: 30 * time.Second, StablePeriod: 5 * time.Second},
			atLeast:   5 * time.Second, below: 6 * time.Second,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			service := w.wanted(StartFirst)
			service.Definition.Image = w.image(tt.process)
			service.Definition.Readiness = tt.readiness
			var out Outcome
			var err error
			took := w.elapsed(func() { out, err = w.direct(1).Deploy(t.Context(), service) })
			if err != nil {
				t.Fatalf("Deploy: got %v, want no error", err)
			}
			if took < tt.atLeast || took >= tt.below {
				t.Errorf("time until the container is ready: got %s, want %s or more and less than %s", took, tt.atLeast, tt.below)
			}
			if out.Action != ActionCreate || out.Result != state.ResultDone || len(w.running()) != 1 {
				t.Errorf("outcome: got %+v with %d running containers, want the first container, created and current", out, len(w.running()))
			}
		})
	}
}

// Spec: REL-015, SVC-026
func TestDeploy_StopOfTheFormerContainer(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name string
		// process is the process of the former container.
		process    model.Process
		stopSignal string
		timeout    time.Duration
		// atLeast and below bound the time of the procedure: the two
		// seconds until the new container is ready, then the stop.
		atLeast, below time.Duration
	}{
		{
			// REL-015-2: the worker finishes its job and exits by
			// itself; it is not killed at the stop timeout.
			name:    "finishes_its_job_within_the_stop_timeout",
			process: model.Process{Signals: map[string]model.Reaction{engine.SignalTerminate: {After: 20 * time.Second}}},
			timeout: time.Minute, atLeast: 22 * time.Second, below: 24 * time.Second,
		},
		{
			// SVC-026-2.
			name:       "stop_signal_of_the_container",
			process:    model.Process{Signals: map[string]model.Reaction{"SIGQUIT": {After: 40 * time.Second, Code: 7}}},
			stopSignal: "SIGQUIT", timeout: 2 * time.Minute, atLeast: 42 * time.Second, below: 44 * time.Second,
		},
		{
			// The process ignores its stop signal and is ended with
			// force when its stop timeout has passed.
			name:    "ignores_its_stop_signal",
			process: model.Process{Signals: map[string]model.Reaction{engine.SignalTerminate: {Ignore: true}}},
			timeout: 10 * time.Second, atLeast: 12 * time.Second, below: 14 * time.Second,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			old := oldDefinition()
			old.Image = w.image(tt.process)
			old.StopSignal = tt.stopSignal
			old.StopTimeout = tt.timeout
			w.put(state.WantedRunning, oldRelease, w.container(old, true), false)

			var err error
			took := w.elapsed(func() { _, err = w.direct(1).Deploy(t.Context(), w.wanted(StartFirst)) })
			if err != nil {
				t.Fatalf("Deploy: got %v, want no error", err)
			}
			if took < tt.atLeast || took >= tt.below {
				t.Errorf("time of the procedure: got %s, want %s or more and less than %s", took, tt.atLeast, tt.below)
			}
			if listed := w.containers(); len(listed) != 1 || listed[0].Image != newImage {
				t.Errorf("containers of the service: got %d, want the new one only", len(listed))
			}
		})
	}
}

// Spec: REL-019, REL-020, STA-021
func TestDeploy_Unchanged(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	if _, err := w.direct(1).Deploy(t.Context(), w.wanted(StartFirst)); err != nil {
		t.Fatalf("first Deploy: got %v, want no error", err)
	}
	first := w.inspect(w.containers()[0].ID)

	for run, service := range []Service{w.wanted(StartFirst), w.wanted(StopFirst), {Target: w.target(), Mode: StartFirst, Definition: newDefinition(), Recreate: true}} {
		out, err := w.direct(run+2).Deploy(t.Context(), service)
		if err != nil {
			t.Fatalf("Deploy again: got %v, want no error", err)
		}
		if out.Action != ActionUnchanged || out.Result != state.ResultDone || out.Changed || out.Current == nil || out.Current.ID != first.ID {
			t.Errorf("outcome: got %+v, want unchanged, with nothing sent that changes the server", out)
		}
	}
	listed := w.containers()
	if len(listed) != 1 || listed[0].ID != first.ID || !w.inspect(first.ID).StartedAt.Equal(first.StartedAt) {
		t.Errorf("containers after the runs: got %d, want the same container with the same start time", len(listed))
	}
	if record := w.record(); record.Operation != operationOf(1) {
		t.Errorf("operation of the record: got %s, want that of the first run: the record was not written again", record.Operation)
	}

	// A release that keeps the intent to recreate replaces a container
	// that an earlier release created, although the definition is equal.
	later := w.wanted(StartFirst)
	later.Definition.Release = "20261230-090000-3f9a1c2b"
	later.Recreate = true
	out, err := w.direct(5).Deploy(t.Context(), later)
	if err != nil {
		t.Fatalf("Deploy with recreate: got %v, want no error", err)
	}
	listed = w.containers()
	if out.Action != ActionReplace || len(listed) != 1 || listed[0].ID == first.ID || listed[0].Labels[LabelRelease] != later.Definition.Release {
		t.Errorf("deployment with recreate: got %+v and %d containers, want one new container of the later release", out, len(listed))
	}
	out, err = w.direct(6).Deploy(t.Context(), later)
	if err != nil || out.Action != ActionUnchanged {
		t.Errorf("deployment with recreate, continued: got %+v and %v, want unchanged", out, err)
	}
}

// Spec: REL-016, SVC-023, SCT-026
func TestDeploy_StopFirst(t *testing.T) {
	scripttest.Require(t)
	failing := model.Process{Health: engine.HealthHealthy, HealthAfter: 10 * time.Second, Exit: &model.Exit{After: time.Second, Code: 1}, Output: []string{"crash"}}
	tests := []struct {
		name string
		// oldProcess replaces the process of the old container.
		oldProcess *model.Process
		// oldExited makes a starting state in which the old container
		// does not run.
		oldExited bool
		// newFails makes the new container exit before it is ready, and
		// formerFails does the same for a container of the old release.
		newFails, formerFails bool
		// noFormer gives the procedure no definition of the old release, and
		// withheld names the secrets for which the caller withheld it.
		noFormer bool
		withheld []string
		// createdBy is the release that created the old container, where
		// it is not the release of the record that describes it, and
		// otherHash gives that container another definition hash than the
		// record holds.
		createdBy string
		otherHash bool
		// class is the exit class of the error, or 0 for success.
		class exit.Class
		code  exit.Code
		// serves is the release of the container that is current
		// afterwards, or empty for a service without one.
		serves string
	}{
		{name: "replaced", serves: newRelease},
		{
			// REL-016-2 and SVC-023-2.
			name: "new_container_fails_and_the_previous_release_serves_again", newFails: true,
			class: exit.Failed, code: exit.RolloutNotReady, serves: oldRelease,
		},
		{
			// REL-016-4.
			name: "no_container_becomes_ready", newFails: true, formerFails: true,
			class: exit.Partial, code: exit.RolloutNotReady,
		},
		{
			// REL-016-5.
			name: "no_container_becomes_ready_and_nothing_was_serving", newFails: true, formerFails: true, oldExited: true,
			class: exit.Failed, code: exit.RolloutNotReady,
		},
		{
			name: "new_container_fails_and_the_previous_definition_is_not_known", newFails: true, noFormer: true,
			class: exit.Partial, code: exit.RolloutNotReady,
		},
		{
			// REL-016-8: the previous definition names a secret that the
			// configuration no longer gives to the service.
			name: "new_container_fails_and_the_previous_definition_is_withheld", newFails: true, noFormer: true, withheld: []string{"token"},
			class: exit.Partial, code: exit.RolloutNotReady,
		},
		{
			name: "new_container_fails_and_the_previous_definition_is_withheld_while_nothing_was_serving", newFails: true, noFormer: true, withheld: []string{"token", "uploads_key"}, oldExited: true,
			class: exit.Failed, code: exit.RolloutNotReady,
		},
		{
			// REL-016-7: the new container becomes ready, and the withheld
			// definition changes nothing.
			name: "replaced_while_the_previous_definition_is_withheld", noFormer: true, withheld: []string{"token"}, serves: newRelease,
		},
		{
			// REL-016-6: an earlier release created the old container, and
			// the release of the newest record left it unchanged. The
			// record holds its definition, so the service is brought back.
			name: "new_container_fails_and_an_earlier_release_created_the_old_container", newFails: true, createdBy: earlierRelease,
			class: exit.Failed, code: exit.RolloutNotReady, serves: oldRelease,
		},
		{
			// The record describes another container than the one that
			// ran: nothing is created from it.
			name: "new_container_fails_and_the_record_holds_another_definition", newFails: true, createdBy: earlierRelease, otherHash: true,
			class: exit.Partial, code: exit.RolloutNotReady,
		},
		{
			name:       "removal_of_the_old_container_is_not_confirmed",
			oldProcess: &model.Process{Unkillable: true, Signals: map[string]model.Reaction{engine.SignalTerminate: {Ignore: true}}},
			class:      exit.Partial, code: exit.ContainerNotRemoved,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			old := oldDefinition()
			if tt.oldProcess != nil {
				old.Image = w.image(*tt.oldProcess)
			}
			if tt.createdBy != "" {
				old.Release = tt.createdBy
			}
			if tt.otherHash {
				old.Hash = earlierHash
			}
			former := w.container(old, true)
			if tt.oldExited {
				w.stopped(former)
			}
			w.put(state.WantedRunning, oldRelease, former, false)

			service := w.wanted(StopFirst)
			if tt.newFails {
				service.Definition.Image = w.image(failing)
			}
			if !tt.noFormer {
				previous := oldDefinition()
				if tt.formerFails {
					previous.Image = w.image(failing)
				}
				service.Former = &previous
			}
			service.Withheld = tt.withheld
			// Two containers of the service never run at the same time:
			// none runs when one is started.
			server := w.direct(1)
			server.Engine = hooked{Engine: w.server, before: func(op, _ string) {
				if running := w.running(); op == "ContainerStart" && len(running) != 0 {
					t.Errorf("containers that run when a container is started: got %d, want none", len(running))
				}
			}}
			out, err := server.Deploy(t.Context(), service)

			record := w.record()
			listed := w.containers()
			if tt.class == 0 {
				if err != nil {
					t.Fatalf("Deploy: got %v, want no error", err)
				}
			} else {
				reported := structured(t, err)
				if reported.Class != tt.class || reported.Code != tt.code {
					t.Errorf("error: got class %d and code %s, want class %d and %s", reported.Class, reported.Code, tt.class, tt.code)
				}
				if out.Result != state.ResultFailed {
					t.Errorf("result: got %q, want failed", out.Result)
				}
				if tt.serves == "" {
					// The message names the three commands.
					var commands []string
					for _, action := range reported.Next {
						commands = append(commands, action.Command)
					}
					all := strings.Join(commands, "; ")
					for _, want := range []string{"starshift service start worker", "starshift rollback", "starshift recover --resume"} {
						if !strings.Contains(all, want) {
							t.Errorf("next actions: got %q, want %q among them", all, want)
						}
					}
					if !strings.Contains(reported.Observed, noContainer) {
						t.Errorf("observed state: got %q, want it to state that the service has no container", reported.Observed)
					}
					if len(tt.withheld) > 0 {
						want := "the former definition was not started again, because it names " + secretWords(tt.withheld) + ", which the configuration no longer gives to the service"
						if !strings.Contains(reported.Observed, want) {
							t.Errorf("observed state: got %q, want %q in it", reported.Observed, want)
						}
					} else if strings.Contains(reported.Observed, "former definition") {
						t.Errorf("observed state: got %q, want no statement of a withheld definition", reported.Observed)
					}
				}
			}
			if tt.serves == "" {
				if record.Container != nil || !record.Replacing || record.Release != newRelease || out.Current != nil {
					t.Errorf("record: got %+v, want the mark and no container", record)
				}
				if tt.code == exit.ContainerNotRemoved {
					if len(listed) != 1 || listed[0].ID != former.ID {
						t.Errorf("containers of the service: got %d, want the old one, whose removal was not confirmed", len(listed))
					}
				} else if len(listed) != 0 {
					t.Errorf("containers of the service: got %d, want none", len(listed))
				}
				return
			}
			if len(listed) != 1 || listed[0].ID == former.ID || listed[0].State != engine.StateRunning || listed[0].Labels[LabelRelease] != tt.serves {
				t.Fatalf("containers of the service: got %d, want one new container of the release %s that runs", len(listed), tt.serves)
			}
			if record.Container == nil || record.Container.ID != listed[0].ID || record.Replacing || record.Release != tt.serves {
				t.Errorf("record: got %+v with the container %+v, want the container %s of the release %s and no mark", record, record.Container, listed[0].ID, tt.serves)
			}
			if out.Current == nil || out.Current.ID != listed[0].ID {
				t.Errorf("current container of the outcome: got %+v, want %s", out.Current, listed[0].ID)
			}
			if tt.newFails && len(w.tails()) != 1 {
				t.Errorf("kept log tails: got %v, want that of the failed container", w.tails())
			}
		})
	}
}

// Spec: DAT-028, REL-016
func TestDeploy_StopFirst_ExclusiveStorage(t *testing.T) {
	scripttest.Require(t)
	volume := func(name string, readOnly bool) engine.Mount {
		return engine.Mount{Type: engine.MountVolume, Source: name, Target: "/data", ReadOnly: readOnly}
	}
	bind := func(source string) engine.Mount {
		return engine.Mount{Type: engine.MountBind, Source: source, Target: "/data"}
	}
	tests := []struct {
		name string
		// mount is the mount of the service, and other that of a
		// container of another project.
		mount Mount
		other engine.Mount
		// otherStopped makes the other container one that does not run.
		otherStopped bool
		refused      bool
	}{
		{name: "same_volume_for_writing", mount: Mount{Mount: volume("external-data", false)}, other: volume("external-data", false), refused: true},
		{name: "same_volume_read_only_in_the_other_container", mount: Mount{Mount: volume("external-data", false)}, other: volume("external-data", true)},
		{name: "same_volume_read_only_in_the_service", mount: Mount{Mount: volume("external-data", true)}, other: volume("external-data", false)},
		{name: "same_volume_declared_as_shared", mount: Mount{Mount: volume("external-data", false), Shared: true}, other: volume("external-data", false)},
		{name: "other_volume", mount: Mount{Mount: volume("external-data", false)}, other: volume("external-cache", false)},
		{name: "other_container_does_not_run", mount: Mount{Mount: volume("external-data", false)}, other: volume("external-data", false), otherStopped: true},
		{name: "bind_source_inside_that_of_the_other_container", mount: Mount{Mount: bind("/srv/data/reports")}, other: bind("/srv/data"), refused: true},
		{name: "other_bind_source", mount: Mount{Mount: bind("/srv/data")}, other: bind("/srv/database")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			for _, name := range []string{"external-data", "external-cache"} {
				if _, err := w.server.VolumeCreate(t.Context(), engine.VolumeSpec{Name: name}); err != nil {
					t.Fatalf("VolumeCreate: got %v, want no error", err)
				}
			}
			// The service runs with its mount, and a container of another
			// project uses the other mount.
			old := oldDefinition()
			old.Mounts = []Mount{tt.mount}
			former := w.container(old, true)
			w.put(state.WantedRunning, oldRelease, former, false)
			otherID, err := w.server.ContainerCreate(t.Context(), engine.ContainerSpec{
				Name:   "reports-production-export-20261220-101500-9b8c7d6e-x1y2",
				Image:  plainImage,
				Labels: map[string]string{LabelProject: "reports", LabelEnvironment: environment, LabelService: "export"},
				Mounts: []engine.Mount{tt.other},
			})
			if err != nil {
				t.Fatalf("ContainerCreate: got %v, want no error", err)
			}
			if !tt.otherStopped {
				if err := w.server.ContainerStart(t.Context(), otherID); err != nil {
					t.Fatalf("ContainerStart: got %v, want no error", err)
				}
			}

			service := w.wanted(StopFirst)
			service.Definition.Mounts = []Mount{tt.mount}
			out, err := w.direct(1).Deploy(t.Context(), service)
			listed := w.containers()
			if !tt.refused {
				if err != nil {
					t.Fatalf("Deploy: got %v, want no error", err)
				}
				if len(listed) != 1 || listed[0].Image != newImage {
					t.Errorf("containers of the service: got %d, want the new one only", len(listed))
				}
				return
			}
			reported := structured(t, err)
			if reported.Class != exit.Failed || reported.Code != exit.MountInUse {
				t.Errorf("error: got class %d and code %s, want class 1 and %s", reported.Class, reported.Code, exit.MountInUse)
			}
			for _, want := range []string{"reports-production-export-20261220-101500-9b8c7d6e-x1y2", tt.other.Source} {
				if !strings.Contains(reported.Cause, want) {
					t.Errorf("cause: got %q, want it to name %q", reported.Cause, want)
				}
			}
			// Nothing was changed for the service.
			if out.Changed || out.Result != state.ResultFailed || len(listed) != 1 || listed[0].ID != former.ID || listed[0].State != engine.StateRunning {
				t.Errorf("after the refusal: got outcome %+v and %d containers, want nothing changed and the old container running", out, len(listed))
			}
			if record := w.record(); record.Replacing || record.Container == nil || record.Container.ID != former.ID {
				t.Errorf("record: got %+v, want it unchanged, without the mark", record)
			}
		})
	}
}

// Spec: REL-030, REL-031, REL-037
func TestDeploy_RetirementNotConfirmed(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	old := oldDefinition()
	old.Image = w.image(model.Process{Unkillable: true, Signals: map[string]model.Reaction{engine.SignalTerminate: {Ignore: true}}, Output: []string{"worker waits for jobs"}})
	former := w.container(old, true)
	w.put(state.WantedRunning, oldRelease, former, false)

	// The service has reached its release; the failed retirement is
	// reported apart and does not fail it.
	out, err := w.direct(1).Deploy(t.Context(), w.wanted(StartFirst))
	if err != nil {
		t.Fatalf("Deploy: got %v, want no error", err)
	}
	if out.Result != state.ResultDone || out.Retirement == nil || out.Retirement.Class != exit.LiveWithFailures || out.Retirement.Code != exit.ContainerNotRemoved {
		t.Fatalf("outcome: got result %q and retirement %v, want done and a retirement that was not confirmed, with class 6", out.Result, out.Retirement)
	}
	if !strings.Contains(out.Retirement.Cause, former.Name) || !strings.Contains(out.Retirement.Cause, "3 attempts") {
		t.Errorf("cause of the failed retirement: got %q, want the container and the three attempts", out.Retirement.Cause)
	}
	record := w.record()
	if record.Container == nil || record.Container.ID == former.ID || record.Release != newRelease {
		t.Errorf("record: got %+v with the container %+v, want the new container of the new release", record, record.Container)
	}
	if listed := w.containers(); len(listed) != 2 {
		t.Fatalf("containers of the service: got %d, want the new one and the leftover", len(listed))
	}
	if policy := w.inspect(former.ID).RestartPolicy; policy != engine.RestartNo {
		t.Errorf("restart policy of the former container: got %q, want %q: the daemon never starts it", policy, engine.RestartNo)
	}

	// The next run removes the leftover first. While that is not
	// confirmed, it does nothing else for the service.
	current := record.Container.ID
	out, err = w.direct(2).Deploy(t.Context(), w.wanted(StartFirst))
	reported := structured(t, err)
	if reported.Class != exit.Failed || reported.Code != exit.ContainerNotRemoved {
		t.Errorf("error of the next run: got class %d and code %s, want class 1 and %s", reported.Class, reported.Code, exit.ContainerNotRemoved)
	}
	if out.Cleared != 0 || w.record().Container.ID != current || w.inspect(current).State != engine.StateRunning {
		t.Errorf("after the next run: got outcome %+v, want the current container untouched and nothing cleared", out)
	}
}

// fixedSuffix is the random source of a test that needs to know the name
// of the next container: it gives the suffix "abcd" for every creation.
func fixedSuffix() *bytes.Reader {
	return bytes.NewReader(bytes.Repeat([]byte{0, 1, 2, 3}, 64))
}

// Spec: REL-030
func TestDeploy_NameInUse(t *testing.T) {
	scripttest.Require(t)
	name := containerName(Target{Name: serviceName, Namespace: namespace(t)}, newRelease, "abcd")

	t.Run("held_by_an_object_without_the_labels", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		former := w.container(oldDefinition(), true)
		w.put(state.WantedRunning, oldRelease, former, false)
		if _, err := w.server.ContainerCreate(t.Context(), engine.ContainerSpec{Name: name, Image: plainImage}); err != nil {
			t.Fatalf("ContainerCreate: got %v, want no error", err)
		}
		server := w.direct(1)
		server.random = fixedSuffix()
		out, err := server.Deploy(t.Context(), w.wanted(StartFirst))
		reported := structured(t, err)
		if reported.Class != exit.Failed || reported.Code != exit.NameCollision || !strings.Contains(reported.Cause, name) {
			t.Errorf("error: got class %d, code %s and cause %q, want class 1, %s and the name", reported.Class, reported.Code, reported.Cause, exit.NameCollision)
		}
		if out.Result != state.ResultFailed || len(w.running()) != 1 || w.record().Container.ID != former.ID {
			t.Errorf("after the collision: got outcome %+v, want the current container untouched", out)
		}
		all, err := w.server.ContainerList(t.Context(), nil)
		if err != nil || len(all) != 2 {
			t.Errorf("containers of the server: got %d and %v, want the current container and the holder of the name, which is not removed", len(all), err)
		}
	})

	t.Run("held_by_a_leftover_that_appeared_after_the_observation", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		former := w.container(oldDefinition(), true)
		w.put(state.WantedRunning, oldRelease, former, false)
		// A creation that an earlier run sent takes effect after this run
		// has listed the containers.
		server := w.direct(1)
		server.random = fixedSuffix()
		late := ""
		server.Engine = hooked{Engine: w.server, before: func(op, _ string) {
			if op != "ContainerCreate" || late != "" {
				return
			}
			id, err := w.server.ContainerCreate(t.Context(), newDefinition().spec(w.target(), name, operationOf(0)))
			if err != nil {
				t.Errorf("ContainerCreate: got %v, want no error", err)
			}
			late = id
		}}
		out, err := server.Deploy(t.Context(), w.wanted(StartFirst))
		if err != nil {
			t.Fatalf("Deploy: got %v, want no error", err)
		}
		listed := w.containers()
		if len(listed) != 1 || listed[0].ID == late || listed[0].Name != name || listed[0].State != engine.StateRunning {
			t.Errorf("containers of the service: got %d, want one new container with the name, and the leftover cleared", len(listed))
		}
		if out.Cleared != 1 || out.Result != state.ResultDone {
			t.Errorf("outcome: got %+v, want one leftover cleared and the result done", out)
		}
	})
}

// The server does not hold the image: another project may have deleted
// it. The digest is pulled and the creation repeated once (design, rule
// R3, step 2).
func TestDeploy_PullsAMissingImage(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	const reference = "registry.example.com/shop/worker@sha256:4444444444444444444444444444444444444444444444444444444444444444"
	w.server.Publish(model.Image{Process: model.Process{Health: engine.HealthHealthy}}, reference)
	service := w.wanted(StartFirst)
	service.Definition.Image = reference
	out, err := w.direct(1).Deploy(t.Context(), service)
	if err != nil {
		t.Fatalf("Deploy: got %v, want no error", err)
	}
	if listed := w.running(); len(listed) != 1 || listed[0].Image != reference || out.Result != state.ResultDone {
		t.Errorf("after the deployment: got %d running containers and outcome %+v, want one container of the pulled image", len(listed), out)
	}
}

// Spec: SVC-051, REL-019
func TestDeploy_ServiceStoppedOnPurpose(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name  string
		setup func(w *world)
		// definition is the definition of the deployment.
		definition Definition
		action     Action
		// kept states that the kept container exists afterwards.
		kept bool
		// release is the release of the record afterwards.
		release string
	}{
		{
			// SVC-051-3.
			name: "changed_definition", setup: keptStopped, definition: newDefinition(),
			action: ActionRecord, kept: false, release: newRelease,
		},
		{
			// SVC-051-5.
			name: "unchanged_definition", setup: keptStopped, definition: oldDefinition(),
			action: ActionUnchanged, kept: true, release: oldRelease,
		},
		{
			// SVC-051-6.
			name: "stop_was_interrupted", setup: stopInterrupted, definition: oldDefinition(),
			action: ActionStop, kept: true, release: oldRelease,
		},
		{
			name: "stop_was_interrupted_and_the_definition_changed", setup: stopInterrupted, definition: newDefinition(),
			action: ActionRecord, kept: false, release: newRelease,
		},
		{
			name: "no_kept_container", setup: func(w *world) { w.put(state.WantedStopped, oldRelease, nil, false) }, definition: newDefinition(),
			action: ActionRecord, kept: false, release: newRelease,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			tt.setup(w)
			out, err := w.direct(1).Deploy(t.Context(), Service{Target: w.target(), Mode: StartFirst, Definition: tt.definition})
			if err != nil {
				t.Fatalf("Deploy: got %v, want no error", err)
			}
			if out.Action != tt.action || out.Result != state.ResultStopped || out.Retirement != nil {
				t.Errorf("outcome: got %+v, want the action %s and the result stopped", out, tt.action)
			}
			listed := w.containers()
			record := w.record()
			if record.Wanted != state.WantedStopped || record.Release != tt.release || record.Replacing {
				t.Errorf("record: got %+v, want the service stopped on purpose with the release %s", record, tt.release)
			}
			if !tt.kept {
				if len(listed) != 0 || record.Container != nil {
					t.Errorf("after the deployment: got %d containers and the record %+v, want no container", len(listed), record.Container)
				}
				return
			}
			if len(listed) != 1 || listed[0].State != engine.StateExited || record.Container == nil || record.Container.ID != listed[0].ID {
				t.Fatalf("after the deployment: got %d containers, want the kept container, exited and current", len(listed))
			}
			if policy := w.inspect(listed[0].ID).RestartPolicy; policy != engine.RestartNo {
				t.Errorf("restart policy of the kept container: got %q, want %q", policy, engine.RestartNo)
			}
		})
	}
}

// Spec: SVC-052, SVC-025
func TestStop(t *testing.T) {
	scripttest.Require(t)
	restarting := func(w *world) {
		old := oldDefinition()
		old.Image = w.image(model.Process{Exit: &model.Exit{After: time.Hour, Code: 1}, Output: []string{"worker waits for jobs"}})
		old.RestartPolicy = engine.RestartAlways
		c := w.container(old, true)
		// The clock stands at the end of the process: the restart is
		// scheduled and not made yet.
		w.clock.Advance(time.Hour - time.Minute)
		if got := w.inspect(c.ID).State; got != engine.StateRestarting {
			w.tb.Fatalf("state of the container of the starting state: got %s, want restarting", got)
		}
		w.put(state.WantedRunning, oldRelease, c, false)
	}
	ignoring := func(w *world) {
		old := oldDefinition()
		old.Image = w.image(model.Process{Signals: map[string]model.Reaction{engine.SignalTerminate: {Ignore: true}}, Output: []string{"worker waits for jobs"}})
		w.put(state.WantedRunning, oldRelease, w.container(old, true), false)
	}
	tests := []struct {
		name   string
		setup  func(w *world)
		action Action
		// changed states that the procedure changes the server.
		changed bool
		// exitCode is the exit status of the kept container. The process
		// of the tests ends with 0 after its stop signal.
		exitCode int
		atLeast  time.Duration
	}{
		// SVC-052-6.
		{name: "running_service", setup: serving, action: ActionStop, changed: true, atLeast: stopsAfter},
		// SVC-052-3.
		{name: "already_stopped", setup: keptStopped, action: ActionUnchanged, changed: false},
		// SVC-052-5.
		{name: "recorded_as_stopped_and_the_container_runs", setup: stopInterrupted, action: ActionStop, changed: true, atLeast: stopsAfter},
		{name: "process_that_ignores_its_stop_signal", setup: ignoring, action: ActionStop, changed: true, exitCode: 137, atLeast: stopTimeout},
		{name: "container_that_is_about_to_be_restarted", setup: restarting, action: ActionStop, changed: true, exitCode: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			tt.setup(w)
			before := w.record().Container
			var out Outcome
			var err error
			took := w.elapsed(func() { out, err = w.direct(1).Stop(t.Context(), w.target(), drainTimeout) })
			if err != nil {
				t.Fatalf("Stop: got %v, want no error", err)
			}
			if out.Action != tt.action || out.Result != state.ResultStopped || out.Changed != tt.changed {
				t.Errorf("outcome: got %+v, want the action %s, the result stopped and changed %t", out, tt.action, tt.changed)
			}
			if took < tt.atLeast {
				t.Errorf("time of the procedure: got %s, want %s or more", took, tt.atLeast)
			}
			// The container is kept and stays current; nothing starts it
			// again.
			listed := w.containers()
			if len(listed) != 1 || listed[0].ID != before.ID {
				t.Fatalf("containers of the service: got %d, want the kept one", len(listed))
			}
			kept := w.inspect(before.ID)
			if kept.State != engine.StateExited || kept.RestartPolicy != engine.RestartNo || kept.ExitCode != tt.exitCode {
				t.Errorf("kept container: got state %s, restart policy %q and exit code %d, want exited, %q and %d",
					kept.State, kept.RestartPolicy, kept.ExitCode, engine.RestartNo, tt.exitCode)
			}
			record := w.record()
			if record.Wanted != state.WantedStopped || record.Container == nil || record.Container.ID != before.ID || record.Release != oldRelease {
				t.Errorf("record: got %+v, want the service stopped on purpose with its container unchanged", record)
			}
			if out.Current == nil || out.Current.ID != before.ID {
				t.Errorf("current container of the outcome: got %+v, want the kept container", out.Current)
			}
			if logs, err := w.server.ContainerLogs(t.Context(), before.ID, logTail); err != nil || len(logs) == 0 {
				t.Errorf("log of the kept container: got %q and %v, want it readable", logs, err)
			}
		})
	}
}

// Spec: SVC-050
func TestStop_ServiceThatIsNotDeployed(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name  string
		setup func(w *world)
	}{
		{name: "no_record", setup: func(*world) {}},
		{name: "record_of_a_removal", setup: func(w *world) { w.put(state.WantedRemoved, oldRelease, nil, false) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			tt.setup(w)
			out, err := w.direct(1).Stop(t.Context(), w.target(), drainTimeout)
			reported := structured(t, err)
			if reported.Class != exit.Refused || reported.Code != exit.ServiceNotDeployed || out.Changed {
				t.Errorf("error: got class %d and code %s with outcome %+v, want class 4, %s and nothing changed", reported.Class, reported.Code, out, exit.ServiceNotDeployed)
			}
			if len(reported.Next) == 0 || reported.Next[0].Command != "starshift deploy" {
				t.Errorf("next actions: got %+v, want the deployment", reported.Next)
			}
		})
	}
}

// Spec: REL-022, DAT-029, DAT-039, STA-021
func TestRemove(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	if _, err := w.server.VolumeCreate(t.Context(), engine.VolumeSpec{Name: "shop-production-uploads"}); err != nil {
		t.Fatalf("VolumeCreate: got %v, want no error", err)
	}
	old := oldDefinition()
	old.Mounts = []Mount{{Mount: engine.Mount{Type: engine.MountVolume, Source: "shop-production-uploads", Target: "/uploads"}, Shared: true}}
	w.put(state.WantedRunning, oldRelease, w.container(old, true), false)

	out, err := w.direct(1).Remove(t.Context(), w.target())
	if err != nil {
		t.Fatalf("Remove: got %v, want no error", err)
	}
	if out.Action != ActionRemove || out.Result != state.ResultDone || out.Current != nil {
		t.Errorf("outcome: got %+v, want a removal with the result done", out)
	}
	if listed := w.containers(); len(listed) != 0 || w.record() != nil {
		t.Errorf("after the removal: got %d containers and the record %+v, want neither", len(listed), w.record())
	}
	// No declared volume is deleted, and the anonymous volume went with
	// its container.
	if _, err := w.server.VolumeInspect(t.Context(), "shop-production-uploads"); err != nil {
		t.Errorf("declared volume after the removal: got %v, want the volume", err)
	}
	if got := w.anonymousVolumes(); got != 0 {
		t.Errorf("anonymous volumes: got %d, want none", got)
	}

	// A service that is gone counts as removed.
	out, err = w.direct(2).Remove(t.Context(), w.target())
	if err != nil || out.Action != ActionUnchanged || out.Changed {
		t.Errorf("removal of a service that is gone: got %+v and %v, want unchanged", out, err)
	}
}

// Spec: STA-005
func TestProcedures_RecordMissingOrUnreadable(t *testing.T) {
	scripttest.Require(t)
	procedures := map[string]func(ctx context.Context, w *world, s *Server) (Outcome, error){
		"deploy": deploy(StartFirst),
		"stop":   stop,
		"remove": remove,
	}
	states := []struct {
		name  string
		setup func(w *world)
		check func(t *testing.T, err error)
	}{
		{
			name:  "containers_without_a_record",
			setup: func(w *world) { w.container(oldDefinition(), true) },
			check: func(t *testing.T, err error) {
				t.Helper()
				var missing *MissingRecordError
				if !errors.As(err, &missing) || missing.Containers != 1 || missing.File != "projects/shop/production/services/worker.json" {
					t.Errorf("error: got %v, want a MissingRecordError that names the file and one container", err)
				}
			},
		},
		{
			name: "record_that_cannot_be_parsed",
			setup: func(w *world) {
				w.container(oldDefinition(), true)
				w.server.Files().WriteFile(w.tb, w.file(), []byte(`{"format": 1, "service": "worker", "wanted": "run`))
			},
			check: func(t *testing.T, err error) {
				t.Helper()
				var unreadable *state.UnreadableError
				if !errors.As(err, &unreadable) || unreadable.Kind != state.KindService {
					t.Errorf("error: got %v, want a state.UnreadableError for the service record", err)
				}
			},
		},
		{
			name: "record_of_a_later_format",
			setup: func(w *world) {
				w.container(oldDefinition(), true)
				w.server.Files().WriteFile(w.tb, w.file(), []byte(`{"format": 2, "service": "worker"}`))
			},
			check: func(t *testing.T, err error) {
				t.Helper()
				var unsupported *state.UnsupportedFormatError
				if !errors.As(err, &unsupported) || unsupported.Found != 2 {
					t.Errorf("error: got %v, want a state.UnsupportedFormatError for the format 2", err)
				}
			},
		},
	}
	for name, procedure := range procedures {
		for _, tt := range states {
			t.Run(name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				w := newWorld(t)
				tt.setup(w)
				out, err := procedure(t.Context(), w, w.direct(1))
				tt.check(t, err)
				// The containers are not cleared, and nothing is changed.
				if listed := w.running(); len(listed) != 1 || out.Changed || len(w.tails()) != 0 {
					t.Errorf("after the refusal: got %d running containers and outcome %+v, want the container untouched", len(listed), out)
				}
			})
		}
	}
}

// Spec: STA-012, REL-032
func TestProcedures_LockLostBeforeTheFirstChange(t *testing.T) {
	scripttest.Require(t)
	procedures := map[string]func(ctx context.Context, w *world, s *Server) (Outcome, error){
		"deploy_start_first": deploy(StartFirst),
		"deploy_stop_first":  deploy(StopFirst),
		"stop":               stop,
		"remove":             remove,
	}
	for name, procedure := range procedures {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			serving(w)
			before := w.record()
			server := w.direct(1)
			if err := server.Lock.(held).hold.Release(); err != nil {
				t.Fatalf("release the lock: got %v, want no error", err)
			}
			out, err := procedure(t.Context(), w, server)
			var unknown *UnknownError
			if !errors.As(err, &unknown) {
				t.Fatalf("error: got %v, want an UnknownError", err)
			}
			// A fixed script makes the check itself and changes nothing;
			// no changing request reached the engine.
			after := w.record()
			if after.Operation != before.Operation || after.Wanted != before.Wanted || after.Container.ID != before.Container.ID {
				t.Errorf("record: got %+v, want it unchanged", after)
			}
			if listed := w.containers(); len(listed) != 1 || listed[0].State != engine.StateRunning || listed[0].ID != before.Container.ID {
				t.Errorf("containers of the service: got %d, want the current container, running", len(listed))
			}
			if out.Result != "" || out.Changed || unknown.Changed {
				t.Errorf("outcome: got %+v and an error with changed %t, want no result and nothing changed", out, unknown.Changed)
			}
		})
	}
}

// Spec: OPR-028
func TestClear_KeepsTheLogTail(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name    string
		options model.Options
		// started states that the leftover was started.
		started bool
		kept    bool
	}{
		{name: "leftover_that_ran", started: true, kept: true},
		{name: "leftover_that_was_never_started", started: false, kept: false},
		{name: "logging_driver_that_cannot_be_read", options: model.Options{UnreadableLogs: true}, started: true, kept: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			if tt.options.UnreadableLogs {
				// The world of this case has a daemon whose logs cannot be
				// read.
				w.server = model.New(t, w.clock, tt.options)
				w.server.AddImage(model.Image{Process: model.Process{Health: engine.HealthHealthy, Output: []string{"worker waits for jobs"}}}, newImage)
				w.server.Files().MakeDirs(t, w.namespace)
			}
			current := w.container(newDefinition(), true)
			leftover := w.container(newDefinition(), tt.started)
			w.put(state.WantedRunning, newRelease, current, false)
			at := w.clock.Now()

			out, err := w.direct(1).Deploy(t.Context(), w.wanted(StartFirst))
			if err != nil {
				t.Fatalf("Deploy: got %v, want no error", err)
			}
			// The refusal of the log does not delay the removal.
			if listed := w.containers(); len(listed) != 1 || listed[0].ID != current.ID || out.Cleared != 1 || out.Action != ActionUnchanged {
				t.Errorf("after the run: got %d containers and outcome %+v, want the leftover cleared and the service unchanged", len(listed), out)
			}
			if !tt.kept {
				if tails := w.tails(); len(tails) != 0 || len(out.KeptLogs) != 0 {
					t.Errorf("kept log tails: got %v, want none", tails)
				}
				return
			}
			file, content := w.tail()
			want, err := w.namespace.LogFile(at.Add(stopsAfter), serviceName, leftover.ID)
			if err != nil {
				t.Fatalf("LogFile: got %v, want no error", err)
			}
			if file != want || len(out.KeptLogs) != 1 || out.KeptLogs[0] != want {
				t.Errorf("file of the kept log tail: got %q and outcome %v, want %q", file, out.KeptLogs, want)
			}
			if !strings.HasSuffix(string(content), " worker waits for jobs\n") || bytes.Count(content, []byte("\n")) != 2 {
				t.Errorf("kept log tail: got %q, want the two lines of the container with the timestamps of the engine", content)
			}
		})
	}
}

// answers is an engine that gives a test the answer to a request: an
// error of the engine, or the loss of an answer to a request that was
// carried out.
type answers struct {
	engine.Engine
	// listErr is the answer to every listing.
	listErr error
	// createUnanswered and startUnanswered carry the request out and
	// lose its answer at the deadline of the request.
	createUnanswered, startUnanswered bool
	// createLost loses the answer to every creation without carrying the
	// request out, and listErrAfter is the answer to every listing after
	// the first such creation.
	createLost   *bool
	listErrAfter error
	// killErr is the answer to a signal, by the name of the signal.
	killErr map[string]error
	// removeBusy is the number of removals that are answered as already
	// in progress before one is carried out.
	removeBusy *int
}

func (a answers) ContainerList(ctx context.Context, labels map[string]string) ([]engine.ContainerSummary, error) {
	if a.listErr != nil {
		return nil, a.listErr
	}
	if a.listErrAfter != nil && a.createLost != nil && *a.createLost {
		return nil, a.listErrAfter
	}
	return a.Engine.ContainerList(ctx, labels)
}

func (a answers) ContainerCreate(ctx context.Context, spec engine.ContainerSpec) (string, error) {
	if a.createLost != nil {
		*a.createLost = true
		return "", &engine.NoAnswerError{Request: "ContainerCreate", Err: context.DeadlineExceeded}
	}
	id, err := a.Engine.ContainerCreate(ctx, spec)
	if err == nil && a.createUnanswered {
		return "", &engine.NoAnswerError{Request: "ContainerCreate", Err: context.DeadlineExceeded}
	}
	return id, err
}

func (a answers) ContainerStart(ctx context.Context, id string) error {
	err := a.Engine.ContainerStart(ctx, id)
	if err == nil && a.startUnanswered {
		return &engine.NoAnswerError{Request: "ContainerStart", Err: context.DeadlineExceeded}
	}
	return err
}

func (a answers) ContainerKill(ctx context.Context, id, signal string) error {
	if err := a.killErr[signal]; err != nil {
		return err
	}
	return a.Engine.ContainerKill(ctx, id, signal)
}

func (a answers) ContainerRemove(ctx context.Context, id string, options engine.RemoveOptions) error {
	if a.removeBusy != nil && *a.removeBusy > 0 {
		*a.removeBusy--
		return &engine.ConflictError{Reason: engine.ConflictRemovalInProgress, Message: "removal of container " + id + " is already in progress"}
	}
	return a.Engine.ContainerRemove(ctx, id, options)
}

// Spec: REL-030
func TestDeploy_AnswersOfTheEngine(t *testing.T) {
	scripttest.Require(t)
	busy := func(n int) *int { return &n }
	tests := []struct {
		name    string
		answers answers
		// class and code are those of the error, or zero for success.
		class exit.Class
		code  exit.Code
		// observed is a part of the observed state of the error.
		observed string
		// changed states that the procedure changed the server.
		changed bool
		// tails is the number of kept log tails.
		tails int
	}{
		{
			name:    "listing_fails",
			answers: answers{listErr: &engine.ResponseError{Status: 500, Message: "the daemon is not ready"}},
			class:   exit.Refused, code: exit.EngineRequestFailed, observed: "nothing was changed",
		},
		{
			// The container exists although its creation stayed unanswered:
			// it is found by its name and cleared.
			name:    "creation_stays_unanswered",
			answers: answers{createUnanswered: true},
			class:   exit.Failed, code: exit.RolloutCreateFailed, observed: "the new container was removed", changed: true,
		},
		{
			name:    "creation_stays_unanswered_without_a_container",
			answers: answers{createLost: new(bool)},
			class:   exit.Failed, code: exit.RolloutCreateFailed, observed: "no container of that name was found afterwards", changed: true,
		},
		{
			// Nothing is established when the listing fails, and the error
			// does not say that there is no container.
			name:    "listing_fails_after_an_unanswered_creation",
			answers: answers{createLost: new(bool), listErrAfter: &engine.ResponseError{Status: 500, Message: "the daemon is not ready"}},
			class:   exit.Failed, code: exit.RolloutCreateFailed, observed: "whether a container of that name exists could not be established", changed: true,
		},
		{
			name:    "start_stays_unanswered",
			answers: answers{startUnanswered: true},
			class:   exit.Failed, code: exit.RolloutCreateFailed, observed: "the new container was removed and its log tail kept", changed: true, tails: 1,
		},
		{
			// A removal that is already in progress is repeated.
			name:    "removal_of_the_former_container_is_in_progress",
			answers: answers{removeBusy: busy(2)},
			changed: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			former := w.container(oldDefinition(), true)
			w.put(state.WantedRunning, oldRelease, former, false)
			server := w.direct(1)
			tt.answers.Engine = w.server
			server.Engine = tt.answers

			out, err := server.Deploy(t.Context(), w.wanted(StartFirst))
			listed := w.containers()
			if out.Changed != tt.changed || len(w.tails()) != tt.tails {
				t.Errorf("outcome: got changed %t and the kept log tails %v, want changed %t and %d tails", out.Changed, w.tails(), tt.changed, tt.tails)
			}
			if tt.class == 0 {
				if err != nil || out.Retirement != nil {
					t.Fatalf("Deploy: got %v and the retirement %v, want no error", err, out.Retirement)
				}
				if len(listed) != 1 || listed[0].Image != newImage {
					t.Errorf("containers of the service: got %d, want the new one only", len(listed))
				}
				return
			}
			reported := structured(t, err)
			if reported.Class != tt.class || reported.Code != tt.code || !strings.Contains(reported.Observed, tt.observed) {
				t.Errorf("error: got class %d, code %s and observed state %q, want class %d, %s and %q", reported.Class, reported.Code, reported.Observed, tt.class, tt.code, tt.observed)
			}
			if len(listed) != 1 || listed[0].ID != former.ID || listed[0].State != engine.StateRunning || w.record().Container.ID != former.ID {
				t.Errorf("containers of the service: got %d, want the former container, running and current", len(listed))
			}
		})
	}
}

// Spec: SVC-052
func TestStop_ContainerThatCannotBeStopped(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	old := oldDefinition()
	old.Image = w.image(model.Process{Signals: map[string]model.Reaction{engine.SignalTerminate: {Ignore: true}}})
	current := w.container(old, true)
	w.put(state.WantedRunning, oldRelease, current, false)
	server := w.direct(1)
	server.Engine = answers{Engine: w.server, killErr: map[string]error{engine.SignalKill: &engine.ResponseError{Status: 500, Message: "cannot kill container"}}}

	out, err := server.Stop(t.Context(), w.target(), drainTimeout)
	reported := structured(t, err)
	if reported.Class != exit.Failed || reported.Code != exit.ContainerNotStopped || !strings.Contains(reported.Observed, current.Name) {
		t.Errorf("error: got class %d, code %s and observed state %q, want class 1, %s and the container", reported.Class, reported.Code, reported.Observed, exit.ContainerNotStopped)
	}
	// The service stays recorded as stopped on purpose, so that the next
	// stop completes it.
	record := w.record()
	if record.Wanted != state.WantedStopped || record.Container == nil || record.Container.ID != current.ID || out.Result != "" {
		t.Errorf("after the failed stop: got the record %+v and the result %q, want the service recorded as stopped and no result", record, out.Result)
	}
	if inspected := w.inspect(current.ID); inspected.State != engine.StateRunning || inspected.RestartPolicy != engine.RestartNo {
		t.Errorf("container: got state %s and restart policy %q, want it running with the policy %q", inspected.State, inspected.RestartPolicy, engine.RestartNo)
	}
	out, err = w.direct(2).Stop(t.Context(), w.target(), drainTimeout)
	if err != nil || out.Action != ActionStop || w.inspect(current.ID).State != engine.StateExited {
		t.Errorf("stop run again: got %+v and %v, want the stop completed", out, err)
	}
}

// A leftover whose removal is never confirmed gets one more kept log tail
// from every run that tries to clear it, because the name of a tail holds
// the time at which it was kept. Retention keeps the newest of them only
// (design, section 3.3), so that they do not push out the tails of other
// containers.
func TestClear_LeftoverThatIsNotRemovedGetsATailInEveryRun(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	stuck := oldDefinition()
	stuck.Image = w.image(model.Process{Unkillable: true, Signals: map[string]model.Reaction{engine.SignalTerminate: {Ignore: true}}, Output: []string{"worker waits for jobs"}})
	current := w.container(newDefinition(), true)
	leftover := w.container(stuck, true)
	w.put(state.WantedRunning, newRelease, current, false)
	for run := 1; run <= 3; run++ {
		_, err := w.direct(run).Deploy(t.Context(), w.wanted(StartFirst))
		if reported := structured(t, err); reported.Code != exit.ContainerNotRemoved {
			t.Fatalf("run %d: got the code %s, want %s", run, reported.Code, exit.ContainerNotRemoved)
		}
		tails := w.tails()
		if len(tails) != run {
			t.Fatalf("kept log tails after run %d: got %v, want %d", run, tails, run)
		}
		for _, name := range tails {
			if _, service, container, ok := state.ParseLogFile(name); !ok || service != serviceName || !strings.HasPrefix(leftover.ID, container) {
				t.Errorf("kept log tail %q: got the service %q and the container %q, want a tail of the leftover", name, service, container)
			}
		}
		w.clock.Advance(5 * time.Minute)
	}
}

// A container that a request of an earlier run removes after this run has
// listed the containers does not exist any more: nothing is left to stop
// or to remove, and the procedure completes (F-740, F-743, F-656).
func TestProcedures_ContainerThatIsGoneAfterTheListing(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name      string
		setup     func(w *world)
		procedure func(ctx context.Context, w *world, s *Server) (Outcome, error)
		result    string
	}{
		{name: "stop", setup: serving, procedure: stop, result: state.ResultStopped},
		{name: "removal", setup: serving, procedure: remove, result: state.ResultDone},
		{name: "leftover_of_a_deployment", setup: diedAfterCurrent, procedure: deploy(StartFirst), result: state.ResultDone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			tt.setup(w)
			// The container of the old release goes before the first
			// request that names a container.
			var old string
			for _, c := range w.containers() {
				if c.Labels[LabelRelease] == oldRelease {
					old = c.ID
				}
			}
			server := w.direct(1)
			removed := false
			server.Engine = hooked{Engine: w.server, before: func(string, string) {
				if removed {
					return
				}
				removed = true
				if err := w.server.ContainerRemove(t.Context(), old, engine.RemoveOptions{Force: true, Volumes: true}); err != nil {
					t.Errorf("ContainerRemove: got %v, want no error", err)
				}
			}}
			out, err := tt.procedure(t.Context(), w, server)
			if err != nil || out.Result != tt.result || out.Retirement != nil {
				t.Errorf("procedure: got %+v and %v, want the result %s and no error", out, err, tt.result)
			}
			for _, c := range w.containers() {
				if c.ID == old {
					t.Errorf("containers of the service: got the container of the old release, want it gone")
				}
			}
		})
	}
}
