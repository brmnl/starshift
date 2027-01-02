package transport

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// tableProcess is one process of a table that the program ps wrote.
type tableProcess struct {
	parent int
	// started is the moment of its start, to the second. Together with the
	// number it tells a process from a later one with the same number.
	started string
}

// tableTime is the form in which ps writes the start of a process, with
// the spaces between its parts reduced to one.
const tableTime = "Mon Jan 2 15:04:05 2006"

// parseProcessTable reads the output of ps with the columns pid, ppid and
// lstart and without headings. The process with the number self, which is
// ps, has to be in it as a child of parent: it shows that the columns mean
// what they are taken for. A table with any line of another form is refused
// as a whole, because processes are ended by it.
func parseProcessTable(output string, self, parent int) (map[int]tableProcess, error) {
	if !strings.HasSuffix(output, "\n") {
		return nil, errors.New("the table of processes is not complete")
	}
	table := map[int]tableProcess{}
	for line := range strings.Lines(output) {
		fields := strings.Fields(line)
		if len(fields) != 7 {
			return nil, fmt.Errorf("line of the table of processes: got %d fields, want 7", len(fields))
		}
		pid, pidErr := processNumber(fields[0])
		above, aboveErr := processNumber(fields[1])
		started := strings.Join(fields[2:], " ")
		_, timeErr := time.Parse(tableTime, started)
		if err := errors.Join(pidErr, aboveErr, timeErr); err != nil {
			return nil, fmt.Errorf("line of the table of processes: %w", err)
		}
		if _, twice := table[pid]; twice {
			return nil, fmt.Errorf("the table of processes names the process %d twice", pid)
		}
		table[pid] = tableProcess{parent: above, started: started}
	}
	if own, listed := table[self]; !listed || own.parent != parent {
		return nil, errors.New("the table of processes does not name the process that wrote it as a child of starshift")
	}
	return table, nil
}

// processNumber reads the number of a process, in digits alone.
func processNumber(text string) (int, error) {
	number, err := strconv.ParseInt(text, 10, 32)
	if err != nil || strconv.FormatInt(number, 10) != text || number < 0 {
		return 0, fmt.Errorf("got %q, want the number of a process", text)
	}
	return int(number), nil
}

// parentsIn returns the parent of each process of the table.
func parentsIn(table map[int]tableProcess) map[int]int {
	parents := make(map[int]int, len(table))
	for pid, process := range table {
		parents[pid] = process.parent
	}
	return parents
}
