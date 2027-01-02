package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
)

// serviceConfiguration is a project of two servers with the service web
// on both, the service worker on the first, a stateful service, and a
// service that is disabled.
const serviceConfiguration = `version: 1
project: myapp
servers:
  web1: {host: 203.0.113.11, user: deploy}
  web2: {host: 203.0.113.12, user: deploy}
services:
  web:
    image: registry.example.com/myapp/web:1.4.0
    servers: [web1, web2]
  worker:
    image: registry.example.com/myapp/web:1.4.0
    servers: [web1]
  db:
    image: registry.example.com/postgres:17.2
    stateful: true
    servers: [web1]
  old:
    image: registry.example.com/myapp/web:1.4.0
    servers: [web1]
    enabled: false
`

// What the command line names is checked before a server is contacted: a
// service that the configuration does not declare is a usage error that
// lists the services, so is a selection of servers on none of which the
// service is placed, and a disabled service is refused.
//
// Case SVC-050-1.
//
// Spec: SVC-050, CLI-007, CFG-028
func TestServiceStop_Refusals(t *testing.T) {
	tests := []struct {
		name          string
		configuration string
		args          []string
		class         exit.Class
		code          exit.Code
		names         []string
	}{
		{"unknown_service", "", []string{"wrker"}, exit.Usage, exit.UsageUnknownTarget, []string{"wrker", "web, worker, db, old"}},
		{"word_all", "", []string{"all"}, exit.Usage, exit.UsageUnknownTarget, []string{"all", "web, worker"}},
		{"no_service", "", nil, exit.Usage, exit.UsageMissingArgument, []string{"service stop needs the name of a service"}},
		{"two_services", "", []string{"web", "worker"}, exit.Usage, exit.UsageUnexpectedArgument, []string{"worker"}},
		{"unknown_server", "", []string{"web", "--servers", "web9"}, exit.Usage, exit.UsageUnknownTarget, []string{"web9"}},
		{"server_without_the_service", "", []string{"worker", "--servers", "web2"}, exit.Usage, exit.UsageEmptySelection, []string{"web1"}},
		{"option_services", "", []string{"web", "--services", "web"}, exit.Usage, exit.UsageOptionNotApplicable, []string{"--services"}},
		{"disabled_service", "", []string{"old"}, exit.Refused, exit.ServiceDisabled, []string{"old"}},
		{"stateful_service", "", []string{"db"}, exit.Refused, exit.ServiceNotBuilt, []string{"the service db is a stateful service", "no server was contacted"}},
		{"skipped_hook", "", []string{"web", "--skip-hook", "finally"}, exit.Refused, exit.ServiceNotBuilt, []string{"--skip-hook"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": serviceConfiguration + tt.configuration}, nil)
			got := s.run(invocation{args: append([]string{"service", "stop"}, tt.args...)})
			if got.class != tt.class || codeOf(got.err) != string(tt.code) || got.stdout != "" {
				t.Fatalf("got the class %d, the code %q and the standard output %q, want %d, %s and no output\n%s", got.class, codeOf(got.err), got.stdout, tt.class, tt.code, got.stderr)
			}
			for _, want := range tt.names {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error: got no %q in %q", want, got.stderr)
				}
			}
			if contacted := s.contacted(); len(contacted) != 0 {
				t.Errorf("servers that were contacted: got %v, want none", contacted)
			}
		})
	}
}

// A targeted server that cannot be reached refuses the stop on every
// server with exit class 4. The command contacts only the servers on
// which the service is placed, and writes the document of the kind
// operation.
//
// Spec: SVC-050, CLI-023, CLI-024
func TestServiceStop_ServerThatCannotBeReached(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": serviceConfiguration}, map[string]standInHost{
		"203.0.113.11": refusing("203.0.113.11"), "203.0.113.12": refusing("203.0.113.12"),
	})
	got := s.run(invocation{args: []string{"service", "stop", "worker", "--output", "json"}})
	if got.class != exit.Refused {
		t.Fatalf("got the class %d, want 4\n%s", got.class, got.stderr)
	}
	doc := decode(t, got.stdout)
	servers, _ := doc["servers"].([]any)
	if doc["schema"] != "operation/v1" || doc["command"] != "service stop" || doc["state_after"] != "unchanged" || len(servers) != 1 {
		t.Errorf("document: got %s, want the kind operation with one server and nothing changed", got.stdout)
	}
}

// A command that an error suggests names the environment and the
// configuration file that the command line gave, as they were typed.
//
// Case SVC-050-11.
//
// Spec: SVC-050, CLI-032
func TestServiceStop_SuggestedCommand(t *testing.T) {
	configuration := serviceConfiguration + "environments:\n  staging: {}\n"
	s := newSite(t, map[string]string{"starshift.yaml": configuration, "my shop.yaml": configuration}, map[string]standInHost{
		"203.0.113.11": {Keys: offered(hostKey(t, 1))}, "203.0.113.12": {Keys: offered(hostKey(t, 2))},
	})
	const options = " --environment staging --config 'my shop.yaml'"
	for _, scoped := range []bool{true, false} {
		args := []string{"service", "stop", "web"}
		if scoped {
			args = append(args, "--servers", "web1", "--environment=staging", "--config", "my shop.yaml")
		}
		got := s.run(invocation{args: args})
		want := "starshift service stop web\n"
		if scoped {
			want = "starshift service stop web --servers web1" + options + "\n"
		}
		if got.class != exit.Refused || !strings.Contains(got.stderr, want) || strings.Contains(got.stderr, " --environment") != scoped {
			t.Errorf("options on the command line: %t, got the class %d and\n%s\nwant 4 and the suggestion %q", scoped, got.class, got.stderr, want)
		}
	}
}

// The result of a stop as text has one line for each server with the
// service, its release and the result, and the last line states the
// outcome and the exit class.
//
// Spec: SVC-050, CLI-016
func TestServiceStop_Text(t *testing.T) {
	service := func(outcome output.ServiceOutcome, release string) []operations.Service {
		return []operations.Service{{Name: "web", Outcome: outcome, Release: release}}
	}
	result := operations.ServiceResult{Service: "web", Result: operations.Result{Class: exit.Partial, Servers: []operations.Server{
		{Name: "web1", Outcome: output.ServerSucceeded, Services: service(output.ServiceStopped, "r1")},
		{Name: "web2", Outcome: output.ServerUnchanged, Services: service(output.ServiceStopped, "r1")},
		{Name: "web3", Outcome: output.ServerPartial, Services: service(output.ServiceFailed, "r2")},
		{Name: "web4", Outcome: output.ServerNotStarted, Services: service(output.ServiceNotStarted, "r2")},
		{Name: "web5", Outcome: output.ServerNotStarted},
	}}}
	a := &app{}
	got := a.served(&session{}, "the service is stopped", result).text(output.Summary{Command: "service stop", Outcome: output.OutcomePartial, Class: exit.Partial})
	want := "web1: service web, release r1: stopped\n" +
		"web2: service web, release r1: unchanged\n" +
		"web3: service web, release r2: partial\n" +
		"web4: service web, release r2: not started\n" +
		"web5: service web, release unknown: not started\n" +
		"service stop: partial (exit class 5)\n"
	if got != want {
		t.Errorf("text:\n got %q\nwant %q", got, want)
	}
}

// The help of service stop states what the command changes, what it
// keeps, and what starts the service again.
//
// Spec: CLI-002, SVC-050, SVC-051, SVC-052
func TestServiceStop_Help(t *testing.T) {
	got := run(t, nil, "service", "stop", "--help")
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d with %q, want 0", got.class, got.stderr)
	}
	for _, want := range []string{"starshift service stop <service> [--servers <selection>]", "--yes", "The container is\nkept", "no reboot starts it", "--skip-hook"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("help: got no %q in\n%s", want, got.stdout)
		}
	}
}

// Every command for one service runs the entries of on-failure and
// finally, and no other hook point, also after a refusal. Their results are
// in the document.
//
// Spec: HKS-004, HKS-007, HKS-013, HKS-016, SVC-050, CLI-023
func TestServiceCommands_HookEntries(t *testing.T) {
	for verb, service := range map[string]string{"stop": "worker"} {
		t.Run(verb, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": serviceConfiguration + hookNotes}, map[string]standInHost{"203.0.113.11": refusing("203.0.113.11")})
			s.env["PATH"] += string(os.PathListSeparator) + os.Getenv("PATH")
			got := s.run(invocation{args: []string{"service", verb, service, "--output", "json"}, env: isolated()})
			if got.class != exit.Refused || codeOf(got.err) != string(exit.SSHRefused) {
				t.Fatalf("got the class %d and the code %q, want 4 and %s\n%s", got.class, codeOf(got.err), exit.SSHRefused, got.stderr)
			}
			want := "on-failure service " + verb + " refused 4 [lock] [] [" + service + "] web1\nfinally service " + verb + " refused 4 [lock] [] [" + service + "] web1\n"
			if notes := notesOf(t, s); notes != want {
				t.Errorf("entries that ran: got %q, want %q", notes, want)
			}
			if entries, _ := decode(t, got.stdout)["hooks"].([]any); len(entries) != 2 {
				t.Errorf("document: got the entries %v, want two", entries)
			}
			s.noStandInLeft()
		})
	}
}
