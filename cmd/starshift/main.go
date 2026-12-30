// Command starshift builds container images and deploys them to Linux
// servers over SSH.
package main

import (
	"context"
	"os"
	"os/user"
	"time"

	"github.com/brmnl/starshift/internal/cli"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/version"
)

func main() {
	err := cli.Run(context.Background(), cli.Invocation{
		Args:        os.Args[1:],
		Getenv:      os.Getenv,
		LookupEnv:   os.LookupEnv,
		Stdin:       os.Stdin,
		Stdout:      os.Stdout,
		Stderr:      os.Stderr,
		Terminals:   output.Detect(output.Files{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}),
		Now:         time.Now,
		AccountHome: accountHome(),
		Build:       version.Current(),
	})
	// The command has reported its error. Its exit class is the exit
	// status, and this is the only place that ends the process.
	os.Exit(int(exit.ClassOf(err)))
}

// accountHome returns the home directory of the account that runs the
// program, as the account database states it, or the empty string when
// the account cannot be read. The OpenSSH client takes its own files from
// that directory and not from the variable HOME.
func accountHome() string {
	account, err := user.Current()
	if err != nil {
		// Without the directory a command that contacts servers reads no
		// file of the account by itself.
		return ""
	}
	return account.HomeDir
}
