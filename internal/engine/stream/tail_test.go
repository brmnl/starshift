package stream

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// The selected part of a log reaches the two streams of the caller by the
// stream of each frame, with the timestamps of the engine. The request
// names the bounds of the selection as seconds with nine decimal places,
// the number of last lines or all of them, and whether the log is
// followed (F-1032, F-1033). An error answer is that of the request for
// the last lines (F-674), and an error of a stream of the caller ends the
// copy and is returned as it is.
//
// Spec: OPR-016, OPR-017, OPR-019
func TestEngine_ContainerTail(t *testing.T) {
	const logs = "GET /containers/" + containerID + "/logs"
	const first, second = "2026-12-29T10:15:02.184302117Z first\n", "2026-12-29T10:15:03.000000001Z to error\n"
	ctx := context.Background()
	body := frame(frameStdout, first) + frame(frameStderr, second)
	since := time.Date(2026, 12, 29, 10, 0, 0, 5, time.UTC)
	until := time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		selection engine.LogSelection
		want      []string
		without   []string
	}{
		{name: "last_lines", selection: engine.LogSelection{Tail: 100}, want: []string{"tail=100", "timestamps=1", "stdout=1", "stderr=1"}, without: []string{"follow=1", "since=", "until="}},
		{name: "no_line", selection: engine.LogSelection{Tail: 0, Follow: true}, want: []string{"tail=0", "follow=1"}},
		{name: "range", selection: engine.LogSelection{Tail: engine.AllLines, Since: since, Until: until}, want: []string{"since=1798538400.000000005", "until=1798542000.000000000"}, without: []string{"tail=0", "tail=1", "follow=1"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newStandin(t, map[string]reply{logs: {status: 200, kind: multiplexed, body: body}})
			e := s.engine()
			var stdout, stderr strings.Builder
			if err := e.ContainerTail(ctx, containerID, test.selection, engine.Streams{Stdout: &stdout, Stderr: &stderr}); err != nil {
				t.Fatalf("ContainerTail: got %v, want no error", err)
			}
			if stdout.String() != first || stderr.String() != second {
				t.Errorf("copied log: got %q and %q, want the frames of each stream as the engine sent them", stdout.String(), stderr.String())
			}
			query := s.last(logs).query.Encode()
			for _, want := range test.want {
				if !strings.Contains(query, want) {
					t.Errorf("query of the request: got %q, want %s in it", query, want)
				}
			}
			for _, without := range test.without {
				if strings.Contains(query, without) {
					t.Errorf("query of the request: got %q, want no %s in it", query, without)
				}
			}
			if used := e.pool.used(); used != 0 {
				t.Errorf("streams of the engine after the request: got %d, want none", used)
			}
		})
	}
	t.Run("streams_that_are_not_connected", func(t *testing.T) {
		s := newStandin(t, map[string]reply{logs: {status: 200, kind: multiplexed, body: body}})
		if err := s.engine().ContainerTail(ctx, containerID, engine.LogSelection{Tail: 1}, engine.Streams{}); err != nil {
			t.Errorf("ContainerTail without streams: got %v, want no error", err)
		}
	})
	t.Run("driver_that_cannot_be_read", func(t *testing.T) {
		s := newStandin(t, map[string]reply{logs: {status: 501, body: message("configured logging driver does not support reading")}})
		err := s.engine().ContainerTail(ctx, containerID, engine.LogSelection{Tail: 1}, engine.Streams{})
		var answered *engine.ResponseError
		if !errors.As(err, &answered) || answered.Status != 501 {
			t.Errorf("ContainerTail with a driver that cannot be read: got %v, want a ResponseError with the status 501", err)
		}
	})
	t.Run("stream_of_the_caller_that_fails", func(t *testing.T) {
		s := newStandin(t, map[string]reply{logs: {status: 200, kind: multiplexed, body: body}})
		failed := errors.New("the stream of the test takes nothing")
		err := s.engine().ContainerTail(ctx, containerID, engine.LogSelection{Tail: 1}, engine.Streams{Stdout: writerFunc(func([]byte) (int, error) { return 0, failed })})
		var noAnswer *engine.NoAnswerError
		if !errors.Is(err, failed) || errors.As(err, &noAnswer) {
			t.Errorf("ContainerTail to a stream that fails: got %v, want the error of the stream and no missing answer", err)
		}
	})
	t.Run("cut_frame", func(t *testing.T) {
		s := newStandin(t, map[string]reply{logs: {status: 200, kind: multiplexed, body: body[:10]}})
		err := s.engine().ContainerTail(ctx, containerID, engine.LogSelection{Tail: 1}, engine.Streams{})
		var noAnswer *engine.NoAnswerError
		if !errors.As(err, &noAnswer) {
			t.Errorf("ContainerTail of an answer that ends inside a frame: got %v, want a NoAnswerError", err)
		}
	})
	var none Engine
	if err := none.ContainerTail(ctx, "", engine.LogSelection{}, engine.Streams{}); err == nil {
		t.Errorf("ContainerTail without an identifier: got no error, want one")
	}
}
