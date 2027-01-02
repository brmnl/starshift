package cli

import (
	"context"
	"fmt"
	"sync"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/stop"
)

// The commands of the shared ingress (docs/spec/06-ingress.md).
const (
	commandIngress = "ingress"
	// commandIngressLogs prints the log of the ingress container of each
	// selected server (ING-045).
	commandIngressLogs = commandIngress + " logs"
)

func ingressLogsCommand() command {
	return command{
		name:     commandIngressLogs,
		group:    groupServers,
		purpose:  "Print the log of the shared ingress",
		synopsis: "starshift ingress logs [--tail <n>|all] [--since <time>] [--until <time>] [--follow] [--no-timestamps] [--servers <selection>] [--environment <name>] [--config <file>] [--timeout <duration>]",
		description: "Prints the log of the ingress container of each selected server, read\n" +
			"through the log interface of the Docker Engine: the messages of Caddy\n" +
			"and the access log entries of every project on the server. Every line\n" +
			"begins with the name of its server and the timestamp of the Docker\n" +
			"Engine. Without --follow the output is grouped by server; the command\n" +
			"does not sort lines by their timestamps. Lines go to standard output,\n" +
			"notices and errors to standard error. On a terminal, control characters\n" +
			"are shown in an escaped form, and a line of more than 64 KiB is split.\n" +
			"The command changes no server and takes no lock. It returns only what\n" +
			"the Docker Engine still holds: the log of a container exists as long as\n" +
			"the container, and its oldest lines are discarded first. The lines are\n" +
			"never written to the local log files of starshift. An access log entry\n" +
			"can hold the address of a client and the path of a request.",
		options: []option{
			{name: optionSince, kind: kindValue, value: "time", def: "none", meaning: "Print lines from this time on: an RFC 3339 timestamp, or a duration before the start of the command"},
			{name: optionUntil, kind: kindValue, value: "time", def: "none", meaning: "Print lines before this time: an RFC 3339 timestamp, or a duration before the start of the command"},
			{name: optionTail, kind: kindValue, value: "n|all", def: "100; all with --since", meaning: "Print the last n lines of each server within the range", check: checkTail},
			{name: optionFollow, short: "f", kind: kindSwitch, def: "off", meaning: "Print new lines as they arrive, until interrupted"},
			{name: optionNoTimestamps, kind: kindSwitch, def: "off", meaning: "Omit the timestamp of each line"},
		},
		globalDefaults: map[string]string{optionServers: "all servers of the environment"},
		globalMeanings: map[string]string{optionTimeout: "End the command after this time; with --follow this is no failure"},
		examples: []string{
			"starshift ingress logs",
			"starshift ingress logs --servers web1 --since 15m",
			"starshift ingress logs --follow",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "The log of every selected server was read, also when the range holds no line; following ended because every followed container stopped or the limit of --timeout was reached"},
			{class: exit.Failed, when: "A selected server could not be read, or the connections of all followed containers were lost; the lines that could be read are printed"},
			{class: exit.Usage, when: "The command line or a selection is not valid, or more servers are selected than are followed at the same time"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "A selected server has no ingress container, and every server was read; the OpenSSH client is missing or too old, or the connections could not be prepared"},
		}, signalClasses("the command")...),
		run: runIngressLogs,
	}
}

func runIngressLogs(a *app, cmd *cobra.Command) error {
	options := logsOptions{tail: defaultTail}
	for name, set := range map[string]*bool{optionFollow: &options.follow, optionNoTimestamps: &options.noTimestamps} {
		value, err := cmd.Flags().GetBool(name)
		*set = err == nil && value
	}
	if err := a.readRange(&options); err != nil {
		return err
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		l := &logsRun{
			a: a, r: r, options: options,
			sink: &logSink{out: a.inv.Stdout, terminal: a.inv.Terminals.Stdout, timestamps: !options.noTimestamps},
		}
		return l.onServers(ctx, func(servers []*watched) error { return l.ingresses(ctx, servers) })
	})
}

// ingresses reads the log of the ingress container of each server that
// has a connection. A server without one is an error of that server, and
// the others are read.
func (l *logsRun) ingresses(ctx context.Context, servers []*watched) error {
	found := make([]*engine.ContainerSummary, len(servers))
	var group sync.WaitGroup
	for i, server := range servers {
		if server.held == nil {
			continue
		}
		group.Go(func() {
			if ctx.Err() != nil {
				server.stopOpen(ctx)
				return
			}
			name := server.server.Name
			at := &ingress.Server{Name: name, Engine: server.link.Engine, Clock: deploy.SystemClock{}}
			container, err := at.Container(ctx)
			switch {
			case err != nil:
				server.fail(ctx, logsFailure(name, "", "the containers of the server could not be listed", err), stepReadLogs)
			case container == nil:
				server.fail(ctx, noIngress(name), stepReadLogs)
			default:
				found[i] = container
			}
		})
	}
	group.Wait()
	if _, ended := stop.Reason(ctx); ended {
		return nil
	}
	var sources []source
	for i, container := range found {
		if container != nil {
			sources = append(sources, source{server: servers[i], container: *container, prefix: servers[i].server.Name + " | "})
		}
	}
	return l.print(ctx, sources)
}

// noIngress returns the error of a server that has no ingress container
// (ING-045).
func noIngress(server string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.IngressNotInstalled,
		Message:  fmt.Sprintf("the server %s has no ingress container", server),
		Scope:    exit.Scope{Server: server},
		Cause:    "no container of the server is the shared ingress of starshift; the log of a container exists as long as the container",
		Observed: "no line of this server was printed, and no server was changed",
		Next: []exit.Action{
			{Action: "name the servers that have an ingress with --" + optionServers},
			{Action: "a deployment creates the ingress on each server on which a service with a route runs", Command: "starshift deploy"},
		},
	}
}
