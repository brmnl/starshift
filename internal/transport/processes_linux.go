package transport

import (
	"context"
	"os"
	"strconv"
	"strings"
)

// processHandles states that an os.Process stands for one process for good:
// a signal through it never reaches a later process with the same number.
const processHandles = true

// processTable is for a system without such handles.
func processTable(context.Context) map[int]tableProcess { return nil }

// descendants returns the processes that descend from the given one, from
// the table of processes of the system. A process that ends meanwhile is
// left out, and without the table there is none.
func descendants(_ context.Context, root int) []int {
	proc, err := os.OpenRoot("/proc")
	if err != nil {
		return nil
	}
	defer func() { _ = proc.Close() }()
	directory, err := proc.Open(".")
	if err != nil {
		return nil
	}
	defer func() { _ = directory.Close() }()
	names, err := directory.Readdirnames(-1)
	if err != nil {
		return nil
	}
	parents := map[int]int{}
	for _, name := range names {
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		stat, err := proc.ReadFile(name + "/stat")
		if err != nil {
			continue
		}
		// The second field is the name of the program in parentheses, which
		// can hold any character. The state and the parent follow it.
		text := string(stat)
		fields := strings.Fields(text[strings.LastIndexByte(text, ')')+1:])
		if len(fields) < 2 {
			continue
		}
		if parent, err := strconv.Atoi(fields[1]); err == nil {
			parents[pid] = parent
		}
	}
	return descendantsOf(parents, root)
}

// writersTo returns the processes whose error output is the given file. The
// caller releases them. A process that has ended has no open file, so it is
// left out.
func writersTo(file *os.File) []*os.Process {
	proc, err := os.OpenRoot("/proc")
	if err != nil {
		return nil
	}
	defer func() { _ = proc.Close() }()
	// The system names an open file by its resolved path.
	want, err := proc.Readlink(strconv.Itoa(os.Getpid()) + "/fd/" + strconv.FormatUint(uint64(file.Fd()), 10))
	if err != nil {
		return nil
	}
	directory, err := proc.Open(".")
	if err != nil {
		return nil
	}
	defer func() { _ = directory.Close() }()
	names, err := directory.Readdirnames(-1)
	if err != nil {
		return nil
	}
	writes := func(name string) bool {
		target, err := proc.Readlink(name + "/fd/2")
		return err == nil && target == want
	}
	var found []*os.Process
	for _, name := range names {
		pid, err := strconv.Atoi(name)
		if err != nil || !writes(name) {
			continue
		}
		process, err := os.FindProcess(pid)
		if err != nil {
			continue
		}
		// The process can have ended before it was opened, and its number
		// can belong to another one by now.
		if !writes(name) {
			_ = process.Release()
			continue
		}
		found = append(found, process)
	}
	return found
}
