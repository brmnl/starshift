package deploy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/secret"
)

// renderedTasks is a configuration with the base service of the tests and
// three tasks, of which one has a variable of its own and one a variable
// that a secret fills. The base service publishes a port, which no task
// takes over.
//
//nolint:gosec // The text names the source of a secret and holds no value.
const renderedTasks = `version: 1
project: shop
environments:
  production: {}
servers:
  jobs1: {host: 203.0.113.10}
secrets:
  token: {environment: SHOP_TOKEN}
services:
  worker:
    environment: {RAILS_ENV: production}
    restart: always
    stop_timeout: 45s
    publish: [{published: 8443, exposure: loopback}]
    network: {aliases: [jobs]}
tasks:
  migrate: {service: worker, command: [bin/fail, --verbose]}
  console: {service: worker, command: [bin/hang], environment: {RAILS_ENV: maintenance}, timeout: 30m}
  seal: {service: worker, command: [bin/succeed], environment: {TOKEN: {secret: token}}}
`

// renderTask returns the complete definition of the container of a task
// of renderedTasks, for what the server states about its base service.
func renderTask(t *testing.T, name string, base TaskBase) rendered.Task {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte(renderedTasks), 0o600); err != nil {
		t.Fatalf("write the configuration: %v", err)
	}
	cfg, err := config.Load(t.Context(), config.Options{Dir: dir, ToolVersion: "1.0.0"})
	if err != nil {
		t.Fatalf("Load: got error %v, want a configuration", err)
	}
	effective, err := cfg.Resolve(environment, nil)
	if err != nil {
		t.Fatalf("Resolve: got error %v, want an effective configuration", err)
	}
	inv, err := inventory.New(effective)
	if err != nil {
		t.Fatalf("inventory.New: got error %v, want an inventory", err)
	}
	task, err := rendered.BuildTask(rendered.TaskRequest{
		Effective: effective,
		Inventory: inv,
		Task:      name,
		Image:     rendered.Image{Reference: base.Image},
		Release:   rendered.Release{ID: base.Release, Version: base.Version},
	})
	if err != nil {
		t.Fatalf("BuildTask: got error %v, want a definition", err)
	}
	return task
}

// The container of a task is created from the definition that the
// configuration renders for the image of the base service on the server:
// the process of the task sees the variables of the service, changed by
// those of the task; the container publishes no port and carries no name
// of the service; and Docker does not start it again after its end.
//
// Spec: TSK-002, TSK-004, NET-004
func TestTaskOf(t *testing.T) {
	w := liveWorld(t)
	if _, err := w.server.NetworkCreate(t.Context(), engine.NetworkSpec{Name: "shop-production-default", Labels: tasksOf(w.namespace)}); err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	base, err := w.unlockedServer(1).TaskBase(t.Context(), TaskBaseRequest{Target: w.target()})
	if err != nil {
		t.Fatalf("TaskBase: got %v, want no error", err)
	}
	variable := func(c engine.Container, name string) string {
		for _, v := range c.Environment {
			if v.Name == name {
				return v.Value
			}
		}
		return ""
	}
	tests := []struct {
		task    string
		command []string
		value   string
		limit   time.Duration
	}{
		// Case 1: the variable of the service.
		{task: "migrate", command: []string{fails, "--verbose"}, value: "production", limit: 10 * time.Minute},
		// Case 2: the variable of the task.
		{task: "console", command: []string{hangs}, value: "maintenance", limit: 30 * time.Minute},
	}
	for number, test := range tests {
		t.Run(test.task, func(t *testing.T) {
			definition := renderTask(t, test.task, base)
			task, err := TaskOf(definition, runOf(number+1))
			if err != nil {
				t.Fatalf("TaskOf: got %v, want a task", err)
			}
			if task.Name != test.task || task.Target != w.target() || task.Release != oldRelease || task.Hash != definition.Hash || definition.Timeout != test.limit {
				t.Errorf("task: got %+v with the time limit %s, want the task %s of the base service in the release of its image, with the limit %s", task, definition.Timeout, test.task, test.limit)
			}
			started, err := w.direct(number+1).StartTask(t.Context(), task)
			if err != nil {
				t.Fatalf("StartTask: got %v, want no error", err)
			}
			c := w.inspect(started.ID)
			if got := variable(c, "RAILS_ENV"); got != test.value {
				t.Errorf("RAILS_ENV of the task container: got %q, want %q", got, test.value)
			}
			if variable(c, "STARSHIFT_SERVICE") != serviceName || variable(c, "STARSHIFT_RELEASE") != oldRelease || variable(c, "STARSHIFT_VERSION") != version {
				t.Errorf("release metadata variables: got %+v, want those of the base service and of the release of its image", c.Environment)
			}
			if !slices.Equal(c.Command, test.command) || c.Image != oldImage || c.StopTimeout != 45*time.Second {
				t.Errorf("container: got the command %q, the image %q and the stop timeout %s, want the command of the task with the image and the stop timeout of the base service", c.Command, c.Image, c.StopTimeout)
			}
			// Case 3: no published port, no ingress network, no name of
			// the service.
			if len(c.Ports) != 0 || len(c.Networks) != 1 || c.Networks[0].Network != "shop-production-default" || len(c.Networks[0].Aliases) != 0 || c.Hostname != "" {
				t.Errorf("container: got the ports %+v, the networks %+v and the host name %q, want no port, the default network without an alias and no host name", c.Ports, c.Networks, c.Hostname)
			}
			if c.RestartPolicy != engine.RestartNo || !c.HealthCheck.Disable {
				t.Errorf("container: got the restart policy %q and the health check %+v, want no and a health check that is switched off", c.RestartPolicy, c.HealthCheck)
			}
		})
	}
	// Case 4: the task of migrate has ended with a status other than 0,
	// and Docker does not start it again.
	w.clock.Advance(time.Hour)
	found, err := w.unlockedServer(3).FindTask(t.Context(), w.namespace, runOf(1))
	if err != nil || found.State != TaskExited || found.ExitStatus == nil || *found.ExitStatus != 3 {
		t.Errorf("run of migrate an hour later: got %+v with the error %v, want the state exited with the status 3", found, err)
	}
}

// A task whose environment refers to a secret is created with the value
// that the command resolved, as a secret of the container. Without a
// value no task exists, and no container is created from the definition.
//
// Spec: TSK-003, SCT-016, SCT-013
func TestTaskWith(t *testing.T) {
	const value = "a-value-of-the-secret-of-the-test"
	w := liveWorld(t)
	if _, err := w.server.NetworkCreate(t.Context(), engine.NetworkSpec{Name: "shop-production-default", Labels: tasksOf(w.namespace)}); err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	base, err := w.unlockedServer(1).TaskBase(t.Context(), TaskBaseRequest{Target: w.target()})
	if err != nil {
		t.Fatalf("TaskBase: got %v, want no error", err)
	}
	definition := renderTask(t, "seal", base)
	if len(definition.Secrets) != 1 || definition.Secrets[0].Name != "token" || !definition.Secrets[0].Granted {
		t.Fatalf("secrets of the definition: got %+v, want the secret token, which the task grants", definition.Secrets)
	}
	if _, err := TaskOf(definition, runOf(1)); err == nil {
		t.Errorf("TaskOf for a task whose environment refers to a secret: got no error, want one")
	}
	var invalid *InputError
	if _, err := TaskWith(definition, runOf(1), nil); !errors.As(err, &invalid) || !strings.Contains(invalid.Problem, "token") {
		t.Errorf("TaskWith without a value: got %v, want an *InputError that names the secret", err)
	}
	task, err := TaskWith(definition, runOf(1), func(name string) (engine.Secret, bool) {
		if name != "token" {
			return nil, false
		}
		return secret.New([]byte(value)), true
	})
	if err != nil {
		t.Fatalf("TaskWith: got %v, want a task", err)
	}
	started, err := w.direct(1).StartTask(t.Context(), task)
	if err != nil {
		t.Fatalf("StartTask: got %v, want no error", err)
	}
	// The Engine holds the value as the text of the variable (F-956).
	delivered := false
	for _, held := range w.inspect(started.ID).Environment {
		switch {
		case held.Name != "TOKEN":
		case held.IsSecret():
			delivered = string(held.Secret.Reveal()) == value
		default:
			delivered = held.Value == value
		}
	}
	if !delivered {
		t.Errorf("variable TOKEN of the task container: got no variable with the resolved value, want it")
	}
	if text := fmt.Sprintf("%+v %v", task, task.Spec); strings.Contains(text, value) {
		t.Errorf("formatted task: got the value of the secret in it, want it nowhere")
	}
}
