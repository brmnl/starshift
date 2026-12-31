// Command caddy is the program of the ingress image of starshift: Caddy with
// the modules of its standard distribution and the switch module of the
// project, and nothing else.
//
// It is built in the way that the source of Caddy documents for a program
// with further modules: a main package that imports the command of Caddy,
// its standard modules and the modules to add. The module file of this Go
// module names the version of Caddy, and its checksum file records every
// dependency.
package main

import (
	caddycmd "github.com/caddyserver/caddy/v2/cmd"

	// The modules of the standard distribution of Caddy.
	_ "github.com/caddyserver/caddy/v2/modules/standard"

	// The switch module of starshift.
	_ "github.com/brmnl/starshift/caddy/trafficswitch"
)

func main() {
	caddycmd.Main()
}
