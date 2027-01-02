package transport

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

const (
	startOne = "Sat Jan 2 10:11:12 2027"
	startTwo = "Sat Jan 2 10:11:13 2027"
)

// Spec: HST-015, SEC-014
func TestParseProcessTable(t *testing.T) {
	const good = "    1     0 Sat Jan  2 10:11:12 2027    \n  500     1 Sat Jan  2 10:11:12 2027    \n  501   500 Sat Jan  2 10:11:13 2027    \n"
	got, err := parseProcessTable(good, 501, 500)
	want := map[int]tableProcess{1: {0, startOne}, 500: {1, startOne}, 501: {500, startTwo}}
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("table: got %v and the error %v, want %v", got, err, want)
	}
	for name, output := range map[string]string{
		"empty":                    "",
		"last_line_cut":            strings.TrimRight(good, " \n"),
		"empty_line":               good + "\n",
		"heading":                  "  PID  PPID STARTED\n" + good,
		"further_column":           good + "  502   500 Sat Jan  2 10:11:12 2027 ssh\n",
		"missing_column":           good + "  502 Sat Jan  2 10:11:12 2027\n",
		"negative_number":          good + "  -1   500 Sat Jan  2 10:11:12 2027\n",
		"number_with_sign":         good + "  +502   500 Sat Jan  2 10:11:12 2027\n",
		"parent_that_is_no_value":  good + "  502   - Sat Jan  2 10:11:12 2027\n",
		"number_too_large":         good + "  99999999999   500 Sat Jan  2 10:11:12 2027\n",
		"time_of_another_form":     good + "  502   500 Sa 2 Jan 10:11:12 2027\n",
		"time_that_does_not_exist": good + "  502   500 Sat Jan 42 10:11:12 2027\n",
		"process_listed_twice":     good + "  500   1 Sat Jan  2 10:11:12 2027\n",
		"without_ps":               "  500     1 Sat Jan  2 10:11:12 2027\n",
		"ps_of_another_parent":     "  501     1 Sat Jan  2 10:11:12 2027\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parseProcessTable(output, 501, 500); err == nil || got != nil {
				t.Errorf("table: got %v and the error %v, want an error and no process", got, err)
			}
		})
	}
}

// Only a process that was seen to descend from the client, or that descends
// from such a process, is ended.
//
// Spec: HST-015
func TestCertain(t *testing.T) {
	noted := map[int]jumpProcess{20: {started: startOne}, 21: {started: startOne}, 30: {started: startOne}, 40: {started: startOne}}
	table := map[int]tableProcess{
		1:  {0, startOne},
		20: {1, startOne},  // noted, and its parent, the client, has ended
		21: {20, startOne}, // noted, a child of a noted one
		22: {21, startTwo}, // started after the last note
		30: {1, startTwo},  // the number belongs to a later process
		31: {30, startTwo}, // a child of that later process
		50: {1, startOne},  // never seen below the client
	}
	got := certain(noted, table)
	slices.Sort(got)
	if want := []int{20, 21, 22}; !slices.Equal(got, want) {
		t.Errorf("processes to end: got %v, want %v", got, want)
	}
	if got := certain(noted, nil); len(got) != 0 {
		t.Errorf("processes to end without a table: got %v, want none", got)
	}
}
