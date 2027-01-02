package transport

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"testing"
)

// The table comes from the program /bin/ps of the system that runs the
// test: a change of its output fails here.
//
// Spec: HST-015, SEC-014
func TestProcessTable(t *testing.T) {
	f := newFake(t, behaviour{}, Settings{}, twoJumps())
	process := exec.Command(f.dialer.client.Path, masterArgument) //nolint:gosec,noctx // The stand-in of this test, which the test ends.
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = process.Process.Kill(); _ = process.Wait() })
	pid := process.Process.Pid

	table := processTable(context.Background())
	found, listed := table[pid]
	if !listed || found.parent != os.Getpid() {
		t.Fatalf("process %d in the table of %d processes: got %+v, want it as a child of %d", pid, len(table), found, os.Getpid())
	}
	if got := descendantsOf(parentsIn(table), os.Getpid()); !slices.Contains(got, pid) {
		t.Errorf("descendants of the test: got %v, want %d among them", got, pid)
	}

	// The number belongs to a process with another start than the noted one.
	other := jumpProcesses{noted: map[int]jumpProcess{pid: {started: startOne}}}
	other.end(context.Background())
	if processEnded(pid) {
		t.Fatal("process with another start than the noted one: got an ended process, want it untouched")
	}
	same := jumpProcesses{noted: map[int]jumpProcess{pid: {started: found.started}}}
	same.end(context.Background())
	if !processGone(pid) {
		t.Error("noted process: got a running process, want it ended")
	}
}
