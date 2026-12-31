package hook

import (
	"context"
	"os/exec"

	"github.com/brmnl/starshift/internal/subprocess"
)

// shell is the program that runs an entry on the operator machine:
// HKS-005 names it by this path, and its one operand after "-c" and "--"
// is the text of the key run.
const shell = "/bin/sh"

// Shell returns the path of the program that runs an entry on the
// operator machine, for a check that looks at the file and starts
// nothing.
func Shell() string {
	return shell
}

// killDelay is the time between the SIGTERM and the SIGKILL that end the
// process group of an entry (HKS-014).
const killDelay = subprocess.KillDelay

// command returns the command of an entry that is ready to start: the
// shell with the text of the key run as its one operand after "-c" and
// "--", unchanged, the given environment and nothing else of the
// environment of starshift, and the folder of the configuration file as
// its working directory (HKS-005). No shell option is added, and nothing
// precedes or follows the text. The "--" ends the options of the shell,
// so that a text which begins with "-" is the command and no option
// (SEC-016). Its standard input is the null device.
//
// It is the one place of the package that starts a program, and the text
// of a declared entry is the only thing that it is called with (HKS-003).
//
// The command is not ended through ctx by the package os/exec, which
// would signal the shell alone: the Runner ends the whole process group.
func command(ctx context.Context, run, directory string, environment []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, shell, "-c", "--", run) //nolint:gosec // A hook entry is a declared command: its text is passed to the shell as the loaded configuration writes it (HKS-005, SEC-015).
	cmd.Env = environment
	cmd.Dir = directory
	return cmd
}
