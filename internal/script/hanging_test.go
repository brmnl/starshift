package script

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/script/scripttest"
)

// A script that hangs is killed at its deadline, and the error names the
// program in which it hung, without the arguments of the program.
func TestLocalRunner_HangingScript(t *testing.T) {
	scripttest.Require(t)
	runner := LocalRunner{Path: os.Getenv("PATH")}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	start := time.Now()
	_, err := runner.Run(ctx, testScript("\ttail -f -c 4711 /dev/null\n\texit 0"), nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run: got %v, want the error of the passed deadline", err)
	}
	if waited := time.Since(start); waited > 20*time.Second {
		t.Errorf("waited %s, want the script ended at its deadline of 2s", waited)
	}
	want := []string{"bash (state ", "tail (state "}
	if runtime.GOOS != "linux" {
		want = []string{"not available on this system"}
	}
	for _, part := range want {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("Run: got %q, want it to hold %q", err, part)
		}
	}
	if strings.Contains(err.Error(), "4711") {
		t.Errorf("Run: got %q, want no argument of a program", err)
	}
}

// The deadline ends a script also when its processes were not read: the
// error then says so.
func TestGroupWatch_NotRead(t *testing.T) {
	w := &groupWatch{}
	w.stop()
	if got, want := w.String(), "the processes of the script were not read before the deadline"; got != want {
		t.Errorf("String: got %q, want %q", got, want)
	}
}

// A script that is cancelled before its deadline has no list.
func TestLocalRunner_CancelledScript(t *testing.T) {
	scripttest.Require(t)
	runner := LocalRunner{Path: os.Getenv("PATH")}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err := runner.Run(ctx, testScript("\ttail -f /dev/null\n\texit 0"), nil)
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "deadline") {
		t.Errorf("Run: got %v, want the error of the cancelled context alone", err)
	}
}
