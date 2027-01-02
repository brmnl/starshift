package stop

import (
	"os"
	"os/signal"
	"syscall"
)

// KeepPipes lets a write to a closed pipe on the standard output or the
// standard error fail with an error, until the returned function is
// called. Without it such a write ends the process at once, with SIGPIPE,
// and nothing that the process still has to do is done.
//
// The signal is taken and not ignored: a program that is started in the
// meantime would inherit a signal that is ignored.
func KeepPipes() (restore func()) {
	// The signals are dropped: the failed write states what there is to
	// know.
	received := make(chan os.Signal, 1)
	signal.Notify(received, syscall.SIGPIPE)
	return func() { signal.Stop(received) }
}
