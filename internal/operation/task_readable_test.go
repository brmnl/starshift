package operation

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// drivenBy is an engine with a default logging driver. With uncached set,
// its default options switch the cache of the log off, which only a
// container states (F-2006, F-2007).
type drivenBy struct {
	engine.Engine
	driver   string
	uncached bool
	unread   bool
}

func (e drivenBy) Info(ctx context.Context) (engine.Info, error) {
	info, err := e.Engine.Info(ctx)
	info.LoggingDriver = e.driver
	return info, err
}

func (e drivenBy) ContainerInspect(ctx context.Context, id string) (engine.Container, error) {
	c, err := e.Engine.ContainerInspect(ctx, id)
	if e.unread && err == nil && c.State == engine.StateCreated {
		return engine.Container{}, errors.New("the engine is out of order")
	}
	if c.Logging.Driver == "" {
		c.Logging.Driver = e.driver
		if e.uncached {
			c.Logging.Options = map[string]string{"cache-disabled": "true"}
		}
	}
	return c, err
}

// A run whose output cannot be read is refused with exit class 4 before a
// task is started, and the error names the servers, the driver and both
// settings that can be changed. A driver of the service applies before
// that of the engine. Where only a container states that the engine keeps
// no cache, the containers of all servers are created first, and where one
// of them has no log all are removed without a start.
//
// Cases TSK-010-6 to TSK-010-9.
//
// Spec: TSK-009, TSK-010, SVC-035
func TestTask_OutputThatCannotBeRead(t *testing.T) {
	t.Parallel()
	const standard = "logging: {driver: engine-default}"
	tests := []struct {
		name    string
		logging string
		// drivers are the default drivers of web1 and web2.
		drivers  [2]string
		uncached [2]bool
		// unread states that the new container on web2 cannot be read.
		unread  bool
		refused []string
		created bool
	}{
		{name: "engine_local", logging: standard, drivers: [2]string{"local", "local"}},
		{name: "engine_json_file", logging: standard, drivers: [2]string{"json-file", "json-file"}},
		{name: "engine_journald", logging: standard, drivers: [2]string{"journald", "journald"}},
		{name: "engine_syslog_with_the_cache", logging: standard, drivers: [2]string{"syslog", "syslog"}, created: true},
		{name: "engine_syslog_without_the_cache", logging: standard, drivers: [2]string{"syslog", "syslog"}, uncached: [2]bool{true, true}, refused: []string{web1, web2}, created: true},
		{name: "without_the_cache_on_one_server", logging: standard, drivers: [2]string{"json-file", "syslog"}, uncached: [2]bool{false, true}, refused: []string{web2}, created: true},
		{name: "container_not_read_on_one_server", logging: standard, drivers: [2]string{"json-file", "syslog"}, unread: true, refused: []string{web2}, created: true},
		{name: "engine_none", logging: standard, drivers: [2]string{"none", "none"}, refused: []string{web1, web2}},
		{name: "engine_none_on_one_server", logging: standard, drivers: [2]string{"json-file", "none"}, refused: []string{web2}},
		{name: "default_of_starshift", drivers: [2]string{"none", "none"}},
		{name: "service_local", logging: "logging: {driver: local}", drivers: [2]string{"none", "none"}},
		{name: "service_json_file", logging: "logging: {driver: json-file, options: {max-size: 10m}}", drivers: [2]string{"none", "none"}},
		{name: "service_journald", logging: "logging: {driver: journald}", drivers: [2]string{"none", "none"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := taskWorld(t)
			if tt.logging != "" {
				local := newWorld(t, strings.Replace(shopTasks, "  web:\n", "  web:\n    "+tt.logging+"\n", 1))
				w.effective, w.inventory = local.effective, local.inventory
			}
			got := w.task(t.Context(), 2, []string{web1, web2}, "bin/succeed", plain(), func(r *TaskRequest) {
				links := r.Reach.(fleet).links
				for index, server := range []string{web1, web2} {
					link := links[server]
					link.Engine = drivenBy{Engine: link.Engine, driver: tt.drivers[index], uncached: tt.uncached[index], unread: tt.unread && index == 1}
					links[server] = link
				}
			})
			starts := 0
			for _, server := range []string{web1, web2} {
				if slices.Contains(got.calls[server], "ContainerStart") {
					starts++
				}
				if creates := slices.Contains(got.calls[server], "ContainerCreate"); creates != (tt.created || tt.refused == nil) {
					t.Errorf("container on %s: got one created: %t, want %t", server, creates, !creates)
				}
			}
			if tt.refused == nil {
				if got.result.Class != exit.Success || starts != 2 {
					t.Fatalf("result: got the class %d, %q and %d starts, want 0 and two", got.result.Class, taskCodes(got.result), starts)
				}
				return
			}
			if got.result.Class != exit.Refused || starts != 0 || len(w.taskContainers()) != 0 {
				t.Fatalf("result: got the class %d, %q, %d starts and the containers %v, want 4 and nothing started or left", got.result.Class, taskCodes(got.result), starts, w.taskContainers())
			}
			text := ""
			for _, failure := range got.result.Errors {
				if failure.Code != exit.TaskOutputUnreadable {
					t.Errorf("error: got %s, want task.output_unreadable", failure.Code)
				}
				text += failure.Message + failure.Cause + failure.Observed
				for _, next := range failure.Next {
					text += next.Action
				}
			}
			wants := append(slices.Clone(tt.refused), "logging.driver of the service web")
			switch {
			case tt.unread:
				wants = append(wants, "could not be read on web2", "the engine is out of order")
			case tt.created:
				wants = append(wants, "cache-disabled=true", "remove cache-disabled from log-opts in /etc/docker/daemon.json on "+strings.Join(tt.refused, ", "))
			default:
				wants = append(wants, "is none there", "log-driver in /etc/docker/daemon.json")
			}
			for _, want := range wants {
				if !strings.Contains(text, want) {
					t.Errorf("errors: got %q, want %q in them", text, want)
				}
			}
			if document := NewTaskDocument(toolVersion, output.Summary{}, got.result); document.Servers[0].Outcome != output.ServerNotStarted {
				t.Errorf("document: got the outcome %s, want not_started", document.Servers[0].Outcome)
			}
		})
	}
}
