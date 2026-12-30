// Command starshift builds container images and deploys them to Linux
// servers over SSH.
package main

import (
	"context"
	"os"
	"time"

	"github.com/brmnl/starshift/internal/cli"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/version"
)

func main() {
	err := cli.Run(context.Background(), cli.Invocation{
		Args:      os.Args[1:],
		Getenv:    os.Getenv,
		LookupEnv: os.LookupEnv,
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
		Terminals: output.Detect(output.Files{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}),
		Now:       time.Now,
		Build:     version.Current(),
	})
	// The command has reported its error. Its exit class is the exit
	// status, and this is the only place that ends the process.
	os.Exit(int(exit.ClassOf(err)))
}
