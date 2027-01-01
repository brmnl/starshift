package model

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// The selected part of a log is copied with the timestamps of the engine:
// the last lines are counted first, and the bounds of the selection are
// applied to them (F-1033, F-1034). With Follow the request returns when
// the container does not run (F-985), and at its deadline only the copy
// ends (F-986). The time and the restart count of a container are those
// of its creation and of its restart manager (F-1030, F-1031).
func TestContainerTail(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	created := s.Clock().Now()
	id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a", RestartPolicy: engine.RestartAlways}, Process{Output: []string{"one", "two"}, Exit: &Exit{After: time.Minute, Code: 1}})
	// The restart manager starts the container again, which writes its
	// two lines a second time.
	s.Clock().Advance(time.Minute + time.Second)
	inspected, err := s.ContainerInspect(ctx, id)
	if err != nil || inspected.RestartCount != 1 || !inspected.Created.Equal(created) {
		t.Fatalf("container after one restart: got the restart count %d, the creation time %v and error %v, want 1 and %v", inspected.RestartCount, inspected.Created, err, created)
	}
	listed, err := s.ContainerList(ctx, nil)
	if err != nil || len(listed) != 1 || !listed[0].Created.Equal(created.Truncate(time.Second)) {
		t.Fatalf("listed container: got %v and error %v, want its creation time %v", listed, err, created.Truncate(time.Second))
	}
	restarted := inspected.StartedAt
	tests := []struct {
		name      string
		selection engine.LogSelection
		want      []string
	}{
		{name: "all", selection: engine.LogSelection{Tail: engine.AllLines}, want: []string{"one", "two", "one", "two"}},
		{name: "last_three", selection: engine.LogSelection{Tail: 3}, want: []string{"two", "one", "two"}},
		{name: "none", selection: engine.LogSelection{Tail: 0}},
		{name: "since_the_restart", selection: engine.LogSelection{Tail: engine.AllLines, Since: restarted}, want: []string{"one", "two"}},
		{name: "until_before_the_restart", selection: engine.LogSelection{Tail: engine.AllLines, Until: restarted.Add(-time.Nanosecond)}, want: []string{"one", "two"}},
		{name: "last_lines_counted_before_the_bound", selection: engine.LogSelection{Tail: 3, Until: restarted.Add(-time.Nanosecond)}, want: []string{"two"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if err := s.ContainerTail(ctx, id, test.selection, engine.Streams{Stdout: &stdout, Stderr: &stderr}); err != nil {
				t.Fatalf("ContainerTail: got %v, want no error", err)
			}
			var got []string
			for line := range strings.Lines(stdout.String()) {
				stamp, text, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
				if _, err := time.Parse(time.RFC3339Nano, stamp); err != nil {
					t.Errorf("line %q: got no timestamp at its beginning: %v", line, err)
				}
				got = append(got, text)
			}
			if !slices.Equal(got, test.want) || stderr.Len() != 0 {
				t.Errorf("copied log: got %q and %q, want %q on the standard output and nothing else", got, stderr.String(), test.want)
			}
		})
	}
	t.Run("followed_to_its_deadline", func(t *testing.T) {
		followCtx, cancel := s.Clock().WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var stdout strings.Builder
		err := s.ContainerTail(followCtx, id, engine.LogSelection{Tail: 1, Follow: true}, engine.Streams{Stdout: &stdout})
		expect(t, "ContainerTail", err, wantNoAnswer)
		if !errors.Is(err, context.DeadlineExceeded) || !strings.HasSuffix(stdout.String(), " two\n") || strings.Count(stdout.String(), "\n") != 1 {
			t.Errorf("followed log: got %q and %v, want the last line and an error that wraps context.DeadlineExceeded", stdout.String(), err)
		}
		if got := stateOf(ctx, t, s, id); got != engine.StateRunning {
			t.Errorf("state of the container: got %q, want %q", got, engine.StateRunning)
		}
	})
	t.Run("driver_that_cannot_be_read", func(t *testing.T) {
		unreadable := New(t, NewClock(), Options{UnreadableLogs: true})
		other := run(ctx, t, unreadable, engine.ContainerSpec{Name: "web-a"}, Process{Output: []string{"one"}})
		expect(t, "ContainerTail", unreadable.ContainerTail(ctx, other, engine.LogSelection{Tail: 1}, engine.Streams{}), wantResponse501)
	})
	t.Run("stream_that_fails", func(t *testing.T) {
		failed := errors.New("the stream of the test takes nothing")
		err := s.ContainerTail(ctx, id, engine.LogSelection{Tail: 1}, engine.Streams{Stdout: writerFunc(func([]byte) (int, error) { return 0, failed })})
		if !errors.Is(err, failed) {
			t.Errorf("ContainerTail to a stream that fails: got %v, want the error of the stream", err)
		}
	})
}
