package trafficswitch

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	caddycmd "github.com/caddyserver/caddy/v2/cmd"

	"github.com/brmnl/starshift/caddy/internal/probe"
)

// probeCommand returns the subcommand "caddy starshift-probe", the
// readiness probe that starshift runs by exec in the ingress container
// (docs/spec/06-ingress.md, ING-031). The package probe states its
// arguments and its answer.
func probeCommand() caddycmd.Command {
	flags, request := probe.Flags()
	return caddycmd.Command{
		Name:  probe.Name,
		Usage: "--address <host:port> [--connect | --certificate <name> [--root <file>]] [--method GET|HEAD] [--path <path>] [--header <name: value>]... [--timeout <duration>]",
		Short: "Sends the readiness probe of starshift to a container and never follows a redirect",
		Long: "Sends one HTTP request to the address, or with --connect opens one TCP connection, or with --certificate makes one TLS handshake for the name, " +
			"and writes the result as one line of JSON: the status of the first response, which is never followed when it is a redirect, whether the connection was opened, " +
			"or whether the certificate passed the verification against the root certificates of the system and those of the file of --root. " +
			"The status is 0 whenever the check was made, and 2 for arguments that are not accepted.",
		Flags: flags,
		Func: func(caddycmd.Flags) (int, error) {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return probe.Main(ctx, request, Line, os.Stdout, os.Stderr), nil
		},
	}
}
