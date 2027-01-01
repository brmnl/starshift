package operation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/stop"
)

// shopTasks is a project whose service web runs on two servers and
// receives a secret, with a named task that is based on it.
const shopTasks = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
  web2: {host: 203.0.113.12, user: deploy}
secrets:
  token: {environment: SHOP_TOKEN}
services:
  web:
    servers: [web1, web2]
    command: [bin/web]
    environment:
      MODE: live
      TOKEN: {secret: token}
tasks:
  migrate: {service: web, command: [bin/migrate], timeout: 2m}
`

// The run identifier and the value of the secret of the tests.
const (
	taskRun   = "0000000a0001"
	taskToken = "the-value-of-the-secret-of-the-task"
)

// taskWorld returns a world of shopTasks on which the first release is
// deployed. The image of web scripts the commands of the tasks: one that
// ends with the status 0 after five seconds, one that ends with the
// status 3, and one that runs until it is stopped.
func taskWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, shopTasks)
	image := model.Image{Process: healthy(), StartPeriod: true, Commands: map[string]model.Process{
		"bin/succeed": {Exit: &model.Exit{After: 5 * time.Second}, Output: []string{"working", "done"}},
		"bin/migrate": {Exit: &model.Exit{After: 5 * time.Second}, Output: []string{"migrating", "migrated"}},
		"bin/fail":    {Exit: &model.Exit{After: 5 * time.Second, Code: 3}, Output: []string{"working", "it failed"}},
		"bin/hang":    {Signals: map[string]model.Reaction{engine.SignalTerminate: {After: time.Second, Code: 143}}, Output: []string{"waiting"}},
	}}
	for _, name := range w.names {
		if err := w.servers[name].ImageRemove(t.Context(), imageOne); err != nil {
			t.Fatalf("ImageRemove: got %v, want no error", err)
		}
		w.servers[name].AddImage(image, imageOne)
	}
	deployed := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) {
		request.Secrets = &vault{values: map[string]string{"token": taskToken}}
	})
	if deployed.result.Class != exit.Success {
		t.Fatalf("deployment before the task: got the class %d with %s, want 0", deployed.result.Class, codes(deployed.result))
	}
	return w
}

// taken takes the output of the tasks of a test, by the name of the
// server.
type taken struct {
	mu      sync.Mutex
	outputs map[string]*strings.Builder
}

// of returns the streams of a server.
func (o *taken) of(server string) engine.Streams {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.outputs == nil {
		o.outputs = map[string]*strings.Builder{}
	}
	if o.outputs[server] == nil {
		o.outputs[server] = &strings.Builder{}
	}
	return engine.Streams{Stdout: o.outputs[server], Stderr: o.outputs[server]}
}

// text returns what the task of a server wrote.
func (o *taken) text(server string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.outputs[server] == nil {
		return ""
	}
	return o.outputs[server].String()
}

// tasked is one run of the command "run" in a test.
type tasked struct {
	attempt
	result TaskResult
	output *taken
}

// task runs an ad hoc command, or with change another run, on the given
// servers, with an interruption, as attempt runs a deployment.
func (w *world) task(ctx context.Context, run int, servers []string, command string, interruption fault.Interruption, change func(*TaskRequest)) tasked {
	w.tb.Helper()
	got := tasked{output: &taken{}}
	got.attempt = w.injected(ctx, interruption, fault.Options{Task: true}, func(ctx context.Context, reach fleet, events *recorder, held *locks) {
		request := TaskRequest{
			Operation:   operationOf(run),
			Run:         taskRun,
			Effective:   w.effective,
			Inventory:   w.inventory,
			Service:     web,
			Arguments:   []string{command},
			Operator:    operator,
			ToolVersion: toolVersion,
			Reach:       reach,
			Events:      events,
			Clock:       w.clock,
			Secrets:     &vault{values: map[string]string{"token": taskToken}},
			Output:      got.output.of,
			take:        held.take,
		}
		for _, name := range servers {
			server, _ := w.inventory.Server(name)
			request.Servers = append(request.Servers, server)
		}
		if change != nil {
			change(&request)
		}
		got.result = Task(ctx, request)
	})
	return got
}

// taskContainers returns the task containers of the project on web1,
// each with its run identifier, its task and its state.
func (w *world) taskContainers() []string {
	w.tb.Helper()
	listed, err := w.servers[web1].ContainerList(w.tb.Context(), map[string]string{deploy.LabelProject: "shop"})
	if err != nil {
		w.tb.Fatalf("ContainerList: got %v, want no error", err)
	}
	var found []string
	for _, c := range listed {
		if run, task := c.Labels[deploy.LabelRun]; task {
			found = append(found, run+":"+c.Labels[deploy.LabelTask]+":"+string(c.State))
		}
	}
	slices.Sort(found)
	return found
}

// serviceContainers returns the identifiers of the containers of the
// services of the project on a server, without its task containers, with
// the state of each.
func (w *world) serviceContainers(name string) string {
	w.tb.Helper()
	listed, err := w.servers[name].ContainerList(w.tb.Context(), map[string]string{deploy.LabelProject: "shop"})
	if err != nil {
		w.tb.Fatalf("ContainerList: got %v, want no error", err)
	}
	var parts []string
	for _, c := range listed {
		if _, task := c.Labels[deploy.LabelRun]; !task {
			parts = append(parts, c.ID+":"+string(c.State))
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, " ")
}

// taskCodes describes the errors of a result in one line.
func taskCodes(result TaskResult) string {
	var parts []string
	for _, failure := range result.Errors {
		part := fmt.Sprintf("%s/%d", failure.Code, failure.Class)
		if failure.Scope.Server != "" {
			part += "@" + failure.Scope.Server
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

// A run on one server creates one container from the image that the base
// service runs there, with the definition of the configuration and the
// secrets of the service, hands the output of the command over, and ends
// with the exit status of the command. The container is removed after
// the status 0 and kept after another one. The lock is held only while
// the container is created and started, and the audit log of the server
// has the two entries of the run.
//
// Spec: TSK-002, TSK-003, TSK-004, TSK-008, TSK-009, TSK-010, TSK-012, TSK-017, TSK-030, SCT-013, STA-025
func TestTask_OneServer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		command   string
		change    func(*TaskRequest)
		class     exit.Class
		output    string
		container []string
		audit     string
	}{
		{name: "status_0", command: "bin/succeed", class: 0, output: "working\ndone\n", audit: "start end:exited:0"},
		{name: "status_3", command: "bin/fail", class: 3, output: "working\nit failed\n", container: []string{taskRun + ":-:exited"}, audit: "start end:exited:3"},
		{
			name: "named_task_that_is_kept", command: "--step", change: func(r *TaskRequest) { r.Task, r.Service, r.Keep = "migrate", "", true },
			class: 0, output: "migrating\nmigrated\n", container: []string{taskRun + ":migrate:exited"}, audit: "start end:exited:0",
		},
		{
			name: "status_0_and_kept", command: "bin/succeed", change: func(r *TaskRequest) { r.Keep = true },
			class: 0, output: "working\ndone\n", container: []string{taskRun + ":-:exited"}, audit: "start end:exited:0",
		},
		{
			name: "named_task_with_arguments", command: "--step", change: func(r *TaskRequest) { r.Task, r.Service = "migrate", "" },
			class: 0, output: "migrating\nmigrated\n", audit: "start end:exited:0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := taskWorld(t)
			services := w.serviceContainers(web1)
			got := w.task(t.Context(), 2, []string{web1}, tt.command, plain(), tt.change)
			if got.result.Class != tt.class || got.result.Outcome != output.OutcomeExited || len(got.result.Errors) != 0 {
				t.Fatalf("result: got the class %d, the outcome %s and %q, want %d, exited and no error", got.result.Class, got.result.Outcome, taskCodes(got.result), tt.class)
			}
			run := got.result.Runs[0]
			if len(got.result.Runs) != 1 || run.Server != web1 || run.Run != taskRun || run.Service != web || run.Image != imageOne ||
				run.Outcome != audit.Exited || run.ExitStatus == nil || exit.Class(*run.ExitStatus) != tt.class || !run.Followed {
				t.Errorf("run: got %+v, want the run on web1 with the image of the base service and the exit status %d", run, tt.class)
			}
			if !strings.HasPrefix(run.Line(), "run "+taskRun+" on web1: exited with status "+fmt.Sprint(int(tt.class))+" after ") {
				t.Errorf("final line: got %q, want the run identifier, the server, the outcome and the duration", run.Line())
			}
			if got := got.output.text(web1); got != tt.output {
				t.Errorf("output of the task: got %q, want %q", got, tt.output)
			}
			if found := w.taskContainers(); !slices.Equal(found, tt.container) {
				t.Errorf("task containers of web1: got %v, want %v", found, tt.container)
			}
			if got := w.entries(web1, 2); got != tt.audit {
				t.Errorf("audit entries of web1: got %q, want %q", got, tt.audit)
			}
			// The run changes no service, and the other server is not
			// contacted.
			if after := w.serviceContainers(web1); after != services || w.entries(web2, 2) != "" || len(got.calls[web2]) != 0 {
				t.Errorf("services of web1 and requests to web2: got %q and %v, want the services untouched and no request", after, got.calls[web2])
			}
			// The summary names the server, the image and the secret, and
			// nothing reported holds a value.
			text := fmt.Sprintf("%+v", got.events.events)
			for _, want := range []string{"Run " + taskRun, "on web1", "image:   " + imageOne, "secret:  token", "time limit: "} {
				if !strings.Contains(text, want) {
					t.Errorf("events of the run: got no %q, want it in the summary before the container is created", want)
				}
			}
			if strings.Contains(text, taskToken) || strings.Contains(fmt.Sprintf("%+v", got.result), taskToken) {
				t.Errorf("events and result of the run: got the value of the secret in them, want it nowhere")
			}
			if got, want := got.events.phases(), "preflight:done lock:done rollout:done finalise:done"; got != want {
				t.Errorf("phases: got %q, want %q", got, want)
			}
		})
	}
}

// The container of a run receives the secrets of its base service with
// the values that the command resolved, and with --no-secrets none.
//
// Spec: TSK-002, TSK-003, SCT-016
func TestTask_Secrets(t *testing.T) {
	t.Parallel()
	for _, without := range []bool{false, true} {
		t.Run(fmt.Sprintf("no_secrets_%t", without), func(t *testing.T) {
			t.Parallel()
			w := taskWorld(t)
			got := w.task(t.Context(), 2, []string{web1}, "bin/fail", plain(), func(r *TaskRequest) { r.NoSecrets = without })
			if got.result.Class != 3 {
				t.Fatalf("result: got the class %d with %q, want the exit status 3", got.result.Class, taskCodes(got.result))
			}
			listed, err := w.servers[web1].ContainerList(t.Context(), map[string]string{deploy.LabelRun: taskRun})
			if err != nil || len(listed) != 1 {
				t.Fatalf("container of the run: got %d and %v, want one", len(listed), err)
			}
			inspected, err := w.servers[web1].ContainerInspect(t.Context(), listed[0].ID)
			if err != nil {
				t.Fatalf("ContainerInspect: got %v, want no error", err)
			}
			held, mode := "", ""
			for _, variable := range inspected.Environment {
				switch {
				case variable.Name == "TOKEN" && variable.IsSecret():
					held = string(variable.Secret.Reveal())
				case variable.Name == "TOKEN":
					held = variable.Value
				case variable.Name == "MODE":
					mode = variable.Value
				}
			}
			want := taskToken
			if without {
				want = ""
			}
			if held != want || mode != "live" {
				t.Errorf("environment of the task container: got the secret set: %t, and MODE %q, want the secret set: %t, and MODE live", held != "", mode, !without)
			}
			if inspected.RestartPolicy != engine.RestartNo || !slices.Equal(inspected.Command, []string{"bin/fail"}) || inspected.Labels[deploy.LabelTask] != "-" {
				t.Errorf("task container: got the restart policy %q, the command %q and the task %q, want no, the command of the command line and -", inspected.RestartPolicy, inspected.Command, inspected.Labels[deploy.LabelTask])
			}
		})
	}
}

// A task is stopped at its time limit, which is that of the option
// --timeout and otherwise that of the task: its container is removed,
// its log tail is kept, and the command ends with exit class 1.
//
// Spec: TSK-011, TSK-012, TSK-017
func TestTask_TimeLimit(t *testing.T) {
	t.Parallel()
	limit := 30 * time.Second
	tests := []struct {
		name   string
		change func(*TaskRequest)
		passed time.Duration
	}{
		{name: "limit_of_the_option", change: func(r *TaskRequest) { r.Limit = &limit }, passed: 30 * time.Second},
		{name: "limit_of_the_task", change: func(r *TaskRequest) { r.Task, r.Service, r.Arguments = "migrate", "", nil }, passed: 2 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := taskWorld(t)
			// The command of the named task runs until it is stopped.
			image := model.Image{Process: healthy(), StartPeriod: true, Commands: map[string]model.Process{
				"bin/migrate": {Signals: map[string]model.Reaction{engine.SignalTerminate: {After: time.Second, Code: 143}}, Output: []string{"waiting"}},
				"bin/hang":    {Signals: map[string]model.Reaction{engine.SignalTerminate: {After: time.Second, Code: 143}}, Output: []string{"waiting"}},
			}}
			w.servers[web1].AddImage(image, imageOne)
			begin := w.servers[web1].Clock().Now()
			got := w.task(t.Context(), 2, []string{web1}, "bin/hang", plain(), tt.change)
			if got.result.Class != exit.Failed || got.result.Outcome != output.OutcomeFailed || taskCodes(got.result) != "task.timed_out/1@web1" {
				t.Fatalf("result: got the class %d, the outcome %s and %q, want 1, failed and task.timed_out", got.result.Class, got.result.Outcome, taskCodes(got.result))
			}
			run := got.result.Runs[0]
			if run.Outcome != audit.TimedOut || run.ExitStatus != nil || !run.Removed || run.KeptLog == "" || run.Line() == "" || !strings.Contains(run.Line(), "timed out") {
				t.Errorf("run: got %+v, want the outcome timed_out, the container removed and its log tail kept", run)
			}
			if passed := w.servers[web1].Clock().Now().Sub(begin); passed < tt.passed {
				t.Errorf("time until the stop: got %s, want the limit of %s or more", passed, tt.passed)
			}
			if found := w.taskContainers(); len(found) != 0 {
				t.Errorf("task containers of web1: got %v, want none", found)
			}
			if got.output.text(web1) != "waiting\n" || w.entries(web1, 2) != "start end:timed_out:1:task.timed_out" {
				t.Errorf("output and audit entries: got %q and %q, want the output of the task and the outcome timed_out", got.output.text(web1), w.entries(web1, 2))
			}
		})
	}
}

// A run on several servers starts the task on each at the same time with
// one run identifier, and a failure on one server does not end the run on
// the others. Every command that exits with 0 gives the exit class 0, and
// a command that exits with another status the exit class 1.
//
// Spec: TSK-007, TSK-004, TSK-012
func TestTask_SeveralServers(t *testing.T) {
	t.Parallel()
	t.Run("every_command_exits_with_0", func(t *testing.T) {
		t.Parallel()
		w := taskWorld(t)
		got := w.task(t.Context(), 2, []string{web1, web2}, "bin/succeed", plain(), nil)
		if got.result.Class != exit.Success || got.result.Outcome != output.OutcomeSucceeded || len(got.result.Runs) != 2 {
			t.Fatalf("result: got the class %d, the outcome %s and %d runs with %q, want 0, succeeded and two runs", got.result.Class, got.result.Outcome, len(got.result.Runs), taskCodes(got.result))
		}
		for index, name := range []string{web1, web2} {
			run := got.result.Runs[index]
			if run.Server != name || run.Run != taskRun || run.Outcome != audit.Exited || got.output.text(name) != "working\ndone\n" || w.entries(name, 2) != "start end:exited:0" {
				t.Errorf("run of %s: got %+v with the output %q and the audit entries %q, want the same run identifier, the exit status 0 and the output", name, run, got.output.text(name), w.entries(name, 2))
			}
		}
	})
	t.Run("one_command_exits_with_another_status", func(t *testing.T) {
		t.Parallel()
		w := taskWorld(t)
		// On web2 the command ends with the status 3.
		w.servers[web2].AddImage(model.Image{Process: healthy(), StartPeriod: true, Commands: map[string]model.Process{
			"bin/succeed": {Exit: &model.Exit{After: time.Second, Code: 3}, Output: []string{"it failed"}},
		}}, imageOne)
		got := w.task(t.Context(), 2, []string{web1, web2}, "bin/succeed", plain(), nil)
		if got.result.Class != exit.Failed || got.result.Outcome != output.OutcomeFailed {
			t.Fatalf("result: got the class %d and the outcome %s, want 1 and failed", got.result.Class, got.result.Outcome)
		}
		first, second := got.result.Runs[0], got.result.Runs[1]
		if first.ExitStatus == nil || *first.ExitStatus != 0 || second.ExitStatus == nil || *second.ExitStatus != 3 {
			t.Errorf("runs: got %+v and %+v, want the exit status 0 on web1 and 3 on web2", first, second)
		}
		if w.entries(web1, 2) != "start end:exited:0" || w.entries(web2, 2) != "start end:exited:3" {
			t.Errorf("audit entries: got %q and %q, want the exit status of each server", w.entries(web1, 2), w.entries(web2, 2))
		}
	})
}

// What refuses the run on one selected server before the lock is taken
// refuses it on every one of them: with a server that cannot be reached,
// no container is created on the other server either, and the command
// ends with exit class 4.
//
// Case TSK-007-4.
//
// Spec: TSK-007, TSK-006, TSK-009
func TestTask_ServerThatCannotBeReached(t *testing.T) {
	t.Parallel()
	w := taskWorld(t)
	reach := w.direct()
	reach.down[web2] = errors.New("ssh: connect to host 203.0.113.12 port 22: connection timed out")
	var servers []inventory.Server
	for _, name := range []string{web1, web2} {
		server, _ := w.inventory.Server(name)
		servers = append(servers, server)
	}
	events := &recorder{}
	result := Task(t.Context(), TaskRequest{
		Operation: operationOf(2), Run: taskRun, Effective: w.effective, Inventory: w.inventory, Servers: servers,
		Service: web, Arguments: []string{"bin/succeed"}, Operator: operator, ToolVersion: toolVersion, Reach: reach, Events: events, Clock: w.clock,
		Secrets: &vault{values: map[string]string{"token": taskToken}},
	})
	w.locksFree(t.Context())
	if result.Class != exit.Refused || result.Outcome != output.OutcomeRefused || len(result.Errors) != 1 || result.Errors[0].Scope.Server != web2 {
		t.Fatalf("result: got the class %d, the outcome %s and %q, want 4, refused and one error that names web2", result.Class, result.Outcome, taskCodes(result))
	}
	for _, run := range result.Runs {
		if run.Outcome != "" || run.Container != "" {
			t.Errorf("run of %s: got %+v, want no outcome and no container", run.Server, run)
		}
	}
	if found := w.taskContainers(); len(found) != 0 || w.entries(web1, 2) != "" {
		t.Errorf("web1: got the task containers %v and the audit entries %q, want no container and no entry", found, w.entries(web1, 2))
	}
}

// What refuses a run is found before a container is created: a base
// service that is not deployed on the server, a release that the server
// does not keep, a secret that cannot be resolved, and a lock that
// another operation holds. Each ends the command with exit class 4, and
// no container of the run exists. A run that is refused under the lock
// has its two audit entries, and its end entry states that no container
// could be started.
//
// Case TSK-030-3 with an earlier run of the task that runs.
//
// Spec: TSK-008, TSK-009, TSK-012, TSK-019, TSK-030, SCT-013, STA-009
func TestTask_Refused(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup prepares the world and returns what ends its preparation.
		setup  func(t *testing.T, w *world) func()
		change func(*TaskRequest)
		errors string
		audit  string
		phases string
	}{
		{
			name: "release_that_is_not_kept", change: func(r *TaskRequest) { r.Release = releaseTwo },
			errors: "task.image_unknown/4@web1", phases: "preflight:failed",
		},
		{
			name: "secret_that_cannot_be_resolved", change: func(r *TaskRequest) { r.Secrets = &vault{} },
			errors: "secret.source_missing/4", phases: "preflight:failed",
		},
		{
			name: "lock_held_by_another_operation",
			setup: func(t *testing.T, w *world) func() {
				t.Helper()
				server := w.servers[web1]
				set, err := lock.Take(t.Context(), lock.Request{
					Operation: operationOf(9), Namespace: w.namespace, Kind: "deploy", Operator: "another@machine", Started: w.clock.Now(), ToolVersion: toolVersion,
				}, []lock.Server{{Name: web1, Account: account, Runner: server.Runner(), Root: server.Files().Root()}})
				if err != nil {
					t.Fatalf("Take: got %v, want the lock of the other operation", err)
				}
				return func() {
					if err := set.Release(t.Context()); err != nil {
						t.Errorf("Release: got %v, want no error", err)
					}
				}
			},
			errors: "lock.held/4@web1", phases: "preflight:done lock:failed",
		},
		{
			// An earlier run of the named task runs on the server: the run
			// is refused under the lock (TSK-019).
			name: "earlier_run_of_the_task_that_runs",
			setup: func(t *testing.T, w *world) func() {
				t.Helper()
				server := w.servers[web1]
				id, err := server.ContainerCreate(t.Context(), engine.ContainerSpec{
					Name: "shop-default-web-task-0000000a0009", Image: imageOne, Command: []string{"bin/hang"}, RestartPolicy: engine.RestartNo,
					Labels: map[string]string{
						deploy.LabelProject: "shop", deploy.LabelEnvironment: "default", deploy.LabelService: web,
						deploy.LabelTask: "migrate", deploy.LabelRun: "0000000a0009",
					},
				})
				if err == nil {
					err = server.ContainerStart(t.Context(), id)
				}
				if err != nil {
					t.Fatalf("start the earlier run: got %v, want no error", err)
				}
				return func() {
					if err := server.ContainerRemove(t.Context(), id, engine.RemoveOptions{Force: true}); err != nil {
						t.Errorf("remove the earlier run: got %v, want no error", err)
					}
				}
			},
			change: func(r *TaskRequest) { r.Task, r.Service, r.Arguments = "migrate", "", nil },
			errors: "task.already_running/4@web1", audit: "start end:failed_to_start:4:task.already_running",
			phases: "preflight:done lock:done rollout:failed finalise:done",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := taskWorld(t)
			if tt.setup != nil {
				defer tt.setup(t, w)()
			}
			events := &recorder{}
			held := &taken{}
			request := TaskRequest{
				Operation: operationOf(2), Run: taskRun, Effective: w.effective, Inventory: w.inventory, Service: web, Arguments: []string{"bin/succeed"},
				Operator: operator, ToolVersion: toolVersion, Reach: w.direct(), Events: events, Clock: w.clock,
				Secrets: &vault{values: map[string]string{"token": taskToken}}, Output: held.of,
			}
			server, _ := w.inventory.Server(web1)
			request.Servers = append(request.Servers, server)
			if tt.change != nil {
				tt.change(&request)
			}
			result := Task(t.Context(), request)
			if result.Class != exit.Refused || result.Outcome != output.OutcomeRefused || taskCodes(result) != tt.errors {
				t.Fatalf("result: got the class %d, the outcome %s and %q, want 4, refused and %q", result.Class, result.Outcome, taskCodes(result), tt.errors)
			}
			if run := result.Runs[0]; run.Outcome != "" || run.Container != "" || !strings.Contains(run.Line(), "not started") {
				t.Errorf("run: got %+v, want a run without an outcome and without a container", run)
			}
			if found := w.taskContainers(); slices.ContainsFunc(found, func(c string) bool { return strings.HasPrefix(c, taskRun+":") }) || held.text(web1) != "" {
				t.Errorf("task containers and output: got %v and %q, want no container of the run and no output", found, held.text(web1))
			}
			if got := w.entries(web1, 2); got != tt.audit {
				t.Errorf("audit entries of web1: got %q, want %q", got, tt.audit)
			}
			if got := events.phases(); got != tt.phases {
				t.Errorf("phases: got %q, want %q", got, tt.phases)
			}
		})
	}
}

// A container that the Engine does not create is no refusal: the command
// of the task did not run, the outcome is failed_to_start, and the
// command ends with exit class 1.
//
// Spec: TSK-009, TSK-010, TSK-012
func TestTask_FailsToStart(t *testing.T) {
	t.Parallel()
	w := taskWorld(t)
	events := &recorder{}
	reach := w.direct()
	link := reach.links[web1]
	link.Engine = uncreating{Engine: link.Engine}
	reach.links[web1] = link
	server, _ := w.inventory.Server(web1)
	result := Task(t.Context(), TaskRequest{
		Operation: operationOf(2), Run: taskRun, Effective: w.effective, Inventory: w.inventory, Servers: []inventory.Server{server},
		Service: web, Arguments: []string{"bin/succeed"}, Operator: operator, ToolVersion: toolVersion, Reach: reach, Events: events, Clock: w.clock,
		Secrets: &vault{values: map[string]string{"token": taskToken}},
	})
	w.locksFree(t.Context())
	if result.Class != exit.Failed || result.Outcome != output.OutcomeFailed || taskCodes(result) != "task.failed_to_start/1@web1" {
		t.Fatalf("result: got the class %d, the outcome %s and %q, want 1, failed and task.failed_to_start", result.Class, result.Outcome, taskCodes(result))
	}
	run := result.Runs[0]
	if run.Outcome != audit.FailedToStart || run.ExitStatus != nil || !strings.Contains(run.Line(), "failed to start") || !strings.Contains(run.Err.Cause, "no space left on device") {
		t.Errorf("run: got %+v with the line %q, want the outcome failed_to_start and the answer of the Engine in the cause", run, run.Line())
	}
	if found := w.taskContainers(); len(found) != 0 || w.entries(web1, 2) != "start end:failed_to_start:1:task.failed_to_start" {
		t.Errorf("after the run: got the task containers %v and the audit entries %q, want none and the outcome failed_to_start", found, w.entries(web1, 2))
	}
}

// uncreating is an engine that answers every creation of a container
// with an error.
type uncreating struct {
	engine.Engine
}

func (uncreating) ContainerCreate(context.Context, engine.ContainerSpec) (string, error) {
	return "", &engine.ResponseError{Status: 500, Message: "no space left on device"}
}

// A signal that arrives while the run waits cancels the task: its
// container is stopped and removed, its log tail is kept, the outcome is
// cancelled, and the command ends with the exit status of the signal. A
// connection that is lost while the run waits leaves the outcome
// unknown, with exit class 5: the container keeps running, and nothing
// reports an end that was not observed.
//
// Spec: TSK-013, TSK-018, TSK-012, TSK-010
func TestTask_SignalAndLostConnection(t *testing.T) {
	t.Parallel()
	// The boundaries of a run on one server up to the followed log: the
	// requests of the checks, of the image of the base service and of the
	// lock, the creation and the start.
	const followed = "ContainerFollow"
	place := func(t *testing.T, w *world) int {
		t.Helper()
		plain := w.task(t.Context(), 2, []string{web1}, "bin/succeed", plain(), nil)
		at := slices.Index(plain.calls[web1], followed)
		if at < 0 {
			t.Fatalf("boundaries of a run: got %q, want the followed log among them", plain.boundaries(web1))
		}
		return at + 1
	}
	t.Run("signal", func(t *testing.T) {
		t.Parallel()
		w := taskWorld(t)
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		got := tasked{output: &taken{}}
		got.attempt = w.injected(ctx, plain(), fault.Options{Task: true}, func(ctx context.Context, reach fleet, events *recorder, held *locks) {
			link := reach.links[web1]
			link.Engine = &interrupting{Engine: link.Engine, clock: w.servers[web1].Clock(), cancel: cancel}
			reach.links[web1] = link
			server, _ := w.inventory.Server(web1)
			got.result = Task(ctx, TaskRequest{
				Operation: operationOf(3), Run: "0000000a0003", Effective: w.effective, Inventory: w.inventory, Servers: []inventory.Server{server},
				Service: web, Arguments: []string{"bin/hang"}, Operator: operator, ToolVersion: toolVersion, Reach: reach, Events: events, Clock: w.clock,
				Secrets: &vault{values: map[string]string{"token": taskToken}}, Output: got.output.of, take: held.take,
			})
		})
		if got.result.Class != exit.Interrupted || got.result.Outcome != output.OutcomeInterrupted || taskCodes(got.result) != "interrupted.signal/130" {
			t.Fatalf("result: got the class %d, the outcome %s and %q, want 130, interrupted and interrupted.signal", got.result.Class, got.result.Outcome, taskCodes(got.result))
		}
		run := got.result.Runs[0]
		if run.Outcome != audit.Cancelled || !run.Removed || run.KeptLog == "" || !strings.Contains(run.Line(), "cancelled") {
			t.Errorf("run: got %+v, want the outcome cancelled, the container removed and its log tail kept", run)
		}
		if found := w.taskContainers(); len(found) != 0 || w.entries(web1, 3) != "start end:cancelled:130" {
			t.Errorf("after the signal: got the task containers %v and the audit entries %q, want none and the outcome cancelled", found, w.entries(web1, 3))
		}
	})
	t.Run("connection_lost", func(t *testing.T) {
		t.Parallel()
		w := taskWorld(t)
		at := place(t, w)
		got := w.task(t.Context(), 3, []string{web1}, "bin/succeed", fault.Interruption{Kind: fault.LostBefore, Server: web1, At: at}, func(r *TaskRequest) { r.Run = "0000000a0003" })
		if got.result.Class != exit.Partial || got.result.Outcome != output.OutcomeUnknown {
			t.Fatalf("result: got the class %d, the outcome %s and %q, want 5 and unknown", got.result.Class, got.result.Outcome, taskCodes(got.result))
		}
		run := got.result.Runs[0]
		if run.Outcome != audit.Unknown || run.ExitStatus != nil || run.Removed || run.Err == nil || run.Err.Code != exit.TaskOutcomeUnknown || !strings.Contains(run.Line(), "outcome unknown") {
			t.Errorf("run: got %+v, want the outcome unknown with its container kept", run)
		}
		commands := ""
		for _, next := range run.Err.Next {
			commands += next.Command + "\n"
		}
		for _, want := range []string{"starshift run --status 0000000a0003", "starshift run --wait 0000000a0003", "starshift run --cancel 0000000a0003"} {
			if !strings.Contains(commands, want) {
				t.Errorf("next actions: got %q, want %q among them", commands, want)
			}
		}
		if found := w.taskContainers(); len(found) != 1 || !strings.HasPrefix(found[0], "0000000a0003:") {
			t.Errorf("task containers after the loss: got %v, want the one of the run", found)
		}
	})
}

// What happens to a run after the start of its container was answered:
// a lock that is lost before the run released it ends the work of the
// run on the server, which neither waits for the task nor ends it, and
// the outcome is unknown with exit class 5; a signal that arrives at that
// moment cancels the task, whose container is stopped and removed.
//
// Case TSK-009-10.
//
// Spec: TSK-009, TSK-013, TSK-018, STA-012
func TestTask_InterruptedAfterTheStart(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		kind      fault.Kind
		class     exit.Class
		outcome   audit.Outcome
		container []string
		// waited states that the run waited for the task.
		waited bool
	}{
		{name: "lock_lost", kind: fault.LockLost, class: exit.Partial, outcome: audit.Unknown, container: []string{"0000000a0003:-:running"}},
		{name: "signal", kind: fault.Signal, class: exit.Interrupted, outcome: audit.Cancelled, waited: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := taskWorld(t)
			plain := w.task(t.Context(), 2, []string{web1}, "bin/succeed", plain(), nil)
			at := slices.Index(plain.calls[web1], "ContainerStart")
			if at < 0 {
				t.Fatalf("boundaries of a run: got %q, want the start of the container among them", plain.boundaries(web1))
			}
			got := w.task(t.Context(), 3, []string{web1}, "bin/hang", fault.Interruption{Kind: tt.kind, Server: web1, At: at + 1}, func(r *TaskRequest) { r.Run = "0000000a0003" })
			run := got.result.Runs[0]
			if got.result.Class != tt.class || run.Outcome != tt.outcome || run.ExitStatus != nil {
				t.Fatalf("result: got the class %d and the run %+v with %q, want %d and the outcome %s", got.result.Class, run, taskCodes(got.result), tt.class, tt.outcome)
			}
			if found := w.taskContainers(); !slices.Equal(found, tt.container) {
				t.Errorf("task containers of web1: got %v, want %v", found, tt.container)
			}
			if waited := slices.Contains(got.calls[web1], "ContainerWait"); waited != tt.waited {
				t.Errorf("boundaries after the start: got %q, want a wait for the task: %t", got.boundaries(web1), tt.waited)
			}
			if tt.kind == fault.LockLost {
				if run.Err == nil || run.Err.Code != exit.TaskOutcomeUnknown || !strings.Contains(run.Err.Next[0].Command, "starshift run --status 0000000a0003") || !strings.Contains(run.Err.Observed, "neither waits for it nor ends it") {
					t.Errorf("error: got %+v, want the outcome unknown with the command that reads the state of the run", run.Err)
				}
			}
		})
	}
}

// interrupting is an engine through which a run follows the log of its
// task when an interrupt signal arrives after some seconds: the context
// of the invocation ends with the signal as its reason, and the followed
// log ends without an answer.
type interrupting struct {
	engine.Engine
	clock  *model.Clock
	cancel context.CancelCauseFunc
	fired  bool
}

// ContainerFollow follows the log until the signal arrives.
func (i *interrupting) ContainerFollow(ctx context.Context, id string, streams engine.Streams) error {
	if i.fired {
		return i.Engine.ContainerFollow(ctx, id, streams)
	}
	i.fired = true
	followCtx, release := i.clock.WithTimeout(ctx, 5*time.Second)
	err := i.Engine.ContainerFollow(followCtx, id, streams)
	release()
	if err == nil {
		return nil
	}
	reason := &stop.EndError{Signal: stop.Interrupt}
	i.cancel(reason)
	return &engine.NoAnswerError{Request: "ContainerFollow", Err: reason}
}
