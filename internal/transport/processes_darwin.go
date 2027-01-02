package transport

import (
	"context"
	"os"
	"os/exec"
	"time"
)

const (
	// processHandles states that an os.Process is the number of a process
	// and nothing more: the number can belong to another process later.
	processHandles = false

	// psProgram is the program that lists the processes of the system. It
	// is part of macOS and is not searched for (SEC-014).
	psProgram = "/bin/ps"
	// psLimit bounds one start of it, and psOutputLimit what is read of its
	// output. A longer output is refused.
	psLimit       = 2 * time.Second
	psOutputLimit = 8 << 20
)

// processTable returns the processes of the system, or none when ps does
// not answer in the expected form: then no process is ended. The start is
// no child process of the invocation for the package stop, because an end
// at once needs the table as well; psLimit bounds it.
func processTable(ctx context.Context) map[int]tableProcess {
	ctx, cancel := context.WithTimeout(ctx, psLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, psProgram, "-A", "-o", "pid=", "-o", "ppid=", "-o", "lstart=")
	// The form of the time depends on the language, and its value on the
	// time zone.
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC"}
	cmd.Dir = "/"
	cmd.WaitDelay = waitDelay
	output := limitedBuffer{limit: psOutputLimit + 1}
	complaints := limitedBuffer{limit: 1}
	cmd.Stdout, cmd.Stderr = &output, &complaints
	if err := cmd.Run(); err != nil || len(complaints.data) > 0 || len(output.data) > psOutputLimit {
		return nil
	}
	table, err := parseProcessTable(string(output.data), cmd.Process.Pid, os.Getpid())
	if err != nil {
		return nil
	}
	return table
}

// descendants is for a system with handles of processes.
func descendants(context.Context, int) []int { return nil }

// writersTo returns no process: ps does not tell which files a process has
// open. A process that the client started at the moment of its end, after
// the last look at the table, is therefore left. It ends by itself, at its
// own time limit or when the hop closes the connection.
func writersTo(*os.File) []*os.Process { return nil }
