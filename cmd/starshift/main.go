// Command starshift builds container images and deploys them to Linux
// servers over SSH.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"os/user"
	"syscall"
	"time"

	"github.com/brmnl/starshift/internal/cli"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/secret"
	"github.com/brmnl/starshift/internal/subprocess"
	"github.com/brmnl/starshift/internal/version"
)

func main() {
	// A file that was open when the program was started stays with the
	// program: no program that it starts inherits one (SEC-011). This
	// comes first, before a file is opened or a program is started.
	subprocess.MarkInherited()

	// No core file of the process is written, so no secret value that it
	// holds in memory reaches one (SCT-030). Lowering the limit does not
	// fail on the supported systems; where it does, nothing runs.
	if err := secret.DisableCoreDumps(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Error: starshift cannot disable core dumps of its own process: %v\n", err)
		os.Exit(int(exit.Refused))
	}

	// The interrupt and termination signals reach the program here and
	// nowhere else. The invocation takes them from the channel: the first
	// begins its orderly end, and the second ends it at once. The channel
	// has room for more than two signals, so that none of them is lost.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)

	err := cli.Run(context.Background(), cli.Invocation{
		Args:             os.Args[1:],
		Getenv:           os.Getenv,
		LookupEnv:        os.LookupEnv,
		Environ:          os.Environ,
		Stdin:            os.Stdin,
		Stdout:           os.Stdout,
		Stderr:           os.Stderr,
		Terminals:        output.Detect(output.Files{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}),
		Now:              time.Now,
		Signals:          signals,
		AccountHome:      accountHome(),
		SystemKnownHosts: systemKnownHosts(),
		Build:            version.Current(),
	})
	// The command has reported its error. Its exit class is the exit
	// status, and this is the only place that ends the process. After a
	// second signal the invocation returns without waiting for its
	// command, and the process ends here at once.
	os.Exit(int(exit.ClassOf(err)))
}

// systemKnownHosts returns the system-wide known hosts files of the
// machine, the ones that the OpenSSH client reads when no configuration
// names others. The transport knows the same names as the default that
// the client states, and reads the files through this list alone.
func systemKnownHosts() []string {
	return []string{"/etc/ssh/ssh_known_hosts", "/etc/ssh/ssh_known_hosts2"}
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
