//go:build integration

package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/testserver"
)

// A run of a service with the default logging driver of the engine is
// refused before a task is started where the engine cannot read that
// driver: at the older engine the driver none, which the engine reports
// about itself, and at the newer one a driver without the cache of the
// engine, which only a container states. A run of a service with a driver
// of its own is not affected.
//
// It measures the facts F-2006 and F-2007 at both versions of the engine.
//
// Cases TSK-010-6 and TSK-010-8.
//
// Spec: TSK-009, TSK-010, SVC-035
func TestIntegrationRunWithAnUnreadableLog(t *testing.T) {
	ctx := context.Background()
	const uncached = `{"log-driver":"gelf","log-opts":{"gelf-address":"udp://127.0.0.1:12201","cache-disabled":"true"}}`
	project := startShop(ctx, t, testserver.DaemonSettings(`{"log-driver":"none"}`), testserver.DaemonSettings(uncached))
	for _, server := range project.servers {
		server.SetUp(ctx, t)
	}
	s := project.site(t, deployShape{names: []string{"web1", "web2"}, more: "  quiet:\n    servers: [web1, web2]\n    command: [/usr/bin/sleep, \"600\"]\n    init: true\n    stop_timeout: 2s\n    logging: {driver: engine-default}\n    health:\n      stable_period: 2s\n"})
	if got := s.run(invocation{args: []string{"deploy", "--version", "v1", "--yes"}, clock: true}); got.class != exit.Success {
		t.Fatalf("deploy: got the class %d and %q, want 0", got.class, got.stderr)
	}

	for index, want := range []struct{ driver, options, cause string }{
		{driver: "none", options: "map[]", cause: "is none there and keeps no log"},
		{driver: "gelf", options: "map[cache-disabled:true gelf-address:udp://127.0.0.1:12201]", cause: "cache-disabled=true"},
	} {
		server, name := project.servers[index], "web"+string(rune('1'+index))
		t.Run(want.driver, func(t *testing.T) {
			if got := strings.TrimSpace(server.Docker(ctx, t, "info", "--format", "{{.LoggingDriver}}")); got != want.driver {
				t.Errorf("default driver of the engine: got %q, want %q", got, want.driver)
			}
			if stated := server.Docker(ctx, t, "info", "--format", "{{json .}}"); strings.Contains(stated, "cache-disabled") || strings.Contains(stated, "gelf-address") {
				t.Errorf("properties of the engine: got the default options of its logging driver in %s, want none (F-2006)", stated)
			}
			container := strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--quiet", "--filter", "label=dev.starshift.service=quiet"))
			if got := strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", "{{.HostConfig.LogConfig.Type}} {{.HostConfig.LogConfig.Config}}", container)); got != want.driver+" "+want.options {
				t.Errorf("logging of a container without a driver of its own: got %q, want %q (F-2007)", got, want.driver+" "+want.options)
			}
			refused := s.run(invocation{ //nolint:contextcheck // An invocation has a context of its own, as the main function gives it one.
				args: []string{"run", "quiet", "--servers", name, "--", "/usr/bin/sh", "-c", "echo ran"}, clock: true,
			})
			if refused.class != exit.Refused || codeOf(refused.err) != "task.output_unreadable" || strings.Contains(refused.stdout+refused.stderr, "\nran") ||
				!strings.Contains(refused.stderr, want.cause) || !strings.Contains(refused.stderr, "logging.driver of the service quiet") {
				t.Errorf("run with the default driver %s: got the class %d, the code %q, %q and %q, want 4, task.output_unreadable and the setting to change", want.driver, refused.class, codeOf(refused.err), refused.stdout, refused.stderr)
			}
			if left := strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--all", "--quiet", "--filter", "label=dev.starshift.run")); left != "" {
				t.Errorf("task containers after the refusal: got %q, want none", left)
			}
			if got := s.run(invocation{ //nolint:contextcheck // An invocation has a context of its own, as the main function gives it one.
				args: []string{"run", "web", "--servers", name, "--", "/usr/bin/sh", "-c", "echo ran"}, clock: true,
			}); got.class != exit.Success || !strings.Contains(got.stdout, "ran\n") {
				t.Errorf("run with the driver of the service: got the class %d, %q and %q, want 0 and the output", got.class, got.stdout, got.stderr)
			}
		})
	}
}
