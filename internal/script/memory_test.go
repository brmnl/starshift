package script

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/script/scripttest"
)

// The script states the memory that the kernel states as available, and
// starts no program besides the shell.
//
// Spec: SVC-037
func TestReadMemory(t *testing.T) {
	scripttest.Require(t)
	content, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		t.Skipf("this machine has no /proc/meminfo: %v", err)
	}
	var total int64
	for line := range strings.SplitSeq(string(content), "\n") {
		if words := strings.Fields(line); len(words) > 1 && words[0] == "MemTotal:" {
			if total, err = strconv.ParseInt(words[1], 10, 64); err != nil {
				t.Fatalf("MemTotal: got %v, want a number", err)
			}
		}
	}
	available, err := ReadMemory(t.Context(), LocalRunner{Path: toolDir(t, "bash")})
	if err != nil || available <= 0 || available > total {
		t.Errorf("ReadMemory: got %d KiB and %v, want more than 0 and at most the %d KiB of the machine", available, err, total)
	}
}

// Every answer that the script does not print is a failure.
//
// Spec: SVC-037
func TestReadMemory_Answers(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		status    int
		stdout    string
		available int64
		want      string
	}{
		{name: "memory", stdout: "starshift memory 307200\n", available: 307200},
		{name: "not_stated", status: 84, stdout: "starshift failed memory\n", want: "failed memory"},
		{name: "a_number_that_is_none", stdout: "starshift memory much\n", want: "failed shell"},
		{name: "a_second_word", stdout: "starshift memory 1 2\n", want: "failed shell"},
		{name: "another_status", status: 1, stdout: "starshift memory 1\n", want: "failed shell"},
		{name: "no_output", want: "failed shell"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			available, err := ReadMemory(t.Context(), answered{out: Output{Status: tt.status, Stdout: []byte(tt.stdout)}})
			if got := describe(err); (err == nil && tt.want != "") || (err != nil && got != tt.want) || available != tt.available {
				t.Errorf("ReadMemory: got %d and %q, want %d and %q", available, got, tt.available, tt.want)
			}
		})
	}
	if _, err := ReadMemory(t.Context(), probeRunner{err: context.DeadlineExceeded}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("ReadMemory of a script that did not end: got %v, want the error of the runner", err)
	}
	if !slices.Contains(Scripts(), ServerMemory()) {
		t.Error("Scripts: got no script server-memory, want one")
	}
}
