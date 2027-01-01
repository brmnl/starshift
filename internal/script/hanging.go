package script

import (
	"context"
	"sync"
	"time"
)

// maxLead is the longest time before the deadline of a script at which
// the processes of its group are read.
const maxLead = time.Second

// groupWatch reads the processes of a script shortly before its deadline,
// so that the error of a script that hangs names the program in which it
// hangs. Only the LocalRunner uses it, which runs scripts for tests.
//
// The reading has a goroutine of its own, and nothing waits for it: the
// deadline kills the script at the same time as without a watch, also
// when the processes cannot be read.
type groupWatch struct {
	timer *time.Timer

	// mu guards list, which is empty until the processes were read.
	mu   sync.Mutex
	list string
}

// watchGroup starts the watch of a process group for a script that runs
// until the deadline of ctx.
func watchGroup(ctx context.Context, group int) *groupWatch {
	w := &groupWatch{}
	deadline, ok := ctx.Deadline()
	if !ok {
		return w
	}
	left := time.Until(deadline)
	w.timer = time.AfterFunc(left-min(maxLead, left/4), func() {
		list := groupProcesses(group)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.list = list
	})
	return w
}

// stop ends the watch. A reading that has begun is not waited for.
func (w *groupWatch) stop() {
	if w.timer != nil {
		w.timer.Stop()
	}
}

// String returns what the error of a passed deadline says about the
// processes.
func (w *groupWatch) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.list == "" {
		return "the processes of the script were not read before the deadline"
	}
	return "shortly before the deadline: " + w.list
}
