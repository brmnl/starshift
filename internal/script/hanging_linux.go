package script

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// groupProcesses lists the processes of a process group: for each the
// name of its program, its state, the function of the kernel in which it
// waits and the number of the system call, where the system states them.
// It reads neither the arguments nor the environment of a process, which
// could hold values that do not belong in a log.
func groupProcesses(group int) string {
	const unavailable = "the list of processes is not available"
	proc, err := os.OpenRoot("/proc")
	if err != nil {
		return unavailable
	}
	defer func() { _ = proc.Close() }()
	directory, err := proc.Open(".")
	if err != nil {
		return unavailable
	}
	defer func() { _ = directory.Close() }()
	names, err := directory.Readdirnames(-1)
	if err != nil {
		return unavailable
	}
	var found []string
	for _, name := range names {
		if _, err := strconv.Atoi(name); err != nil {
			continue
		}
		// A process that has ended in the meantime is left out.
		stat, err := proc.ReadFile(name + "/stat")
		if err != nil {
			continue
		}
		program, state, its, ok := parseStat(string(stat))
		if !ok || its != group {
			continue
		}
		wait, call := "unknown", "unknown"
		if text, err := proc.ReadFile(name + "/wchan"); err == nil && len(text) > 0 && string(text) != "0" {
			wait = string(text)
		}
		if text, err := proc.ReadFile(name + "/syscall"); err == nil {
			// The further fields are the arguments of the call.
			if fields := strings.Fields(string(text)); len(fields) > 0 {
				call = fields[0]
			}
		}
		found = append(found, fmt.Sprintf("%s (state %s, waits in %s, system call %s)", program, state, wait, call))
	}
	if len(found) == 0 {
		return "no process of the script was found"
	}
	return strings.Join(found, ", ")
}

// parseStat returns the name of the program, the state and the process
// group that the file stat of a process states. The name stands in
// parentheses and may hold any character.
func parseStat(stat string) (program, state string, group int, ok bool) {
	begin, end := strings.IndexByte(stat, '('), strings.LastIndexByte(stat, ')')
	if begin < 0 || end < begin {
		return "", "", 0, false
	}
	// The state, the parent and the process group follow the name.
	fields := strings.Fields(stat[end+1:])
	if len(fields) < 3 {
		return "", "", 0, false
	}
	group, err := strconv.Atoi(fields[2])
	if err != nil {
		return "", "", 0, false
	}
	return stat[begin+1 : end], fields[0], group, true
}
