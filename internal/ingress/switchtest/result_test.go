package switchtest

import (
	"strings"
	"testing"
	"time"
)

// timeline returns two switches: to release r1, ready at 99s and reported
// at 100s, and to release r2, ready at 199s and reported at 200s. The times
// are offsets from the returned origin.
func timeline() (time.Time, []switchTime) {
	origin := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	return origin, []switchTime{
		{release: "r1", ready: origin.Add(99 * time.Second), reported: origin.Add(100 * time.Second)},
		{release: "r2", ready: origin.Add(199 * time.Second), reported: origin.Add(200 * time.Second)},
	}
}

// Spec: ING-036
func TestClassify(t *testing.T) {
	origin, switches := timeline()
	tests := []struct {
		name string
		// sent is the offset of the request from the origin.
		sent     time.Duration
		failure  string
		attempts int
		recorded int
		want     class
	}{
		{name: "recorded_at_a_switch", sent: 100 * time.Second, failure: "status 502", attempts: 1, recorded: 1, want: passed},
		{name: "recorded_far_from_a_switch", sent: 150 * time.Second, failure: "timeout", attempts: 1, recorded: 1, want: passed},
		{name: "not_recorded_before_the_reported_time", sent: 99500 * time.Millisecond, failure: "closed without a response", attempts: 1, want: before},
		{name: "not_recorded_at_the_start_of_the_window", sent: 98 * time.Second, failure: "reset", attempts: 1, want: before},
		{name: "not_recorded_at_the_end_of_the_window", sent: 101 * time.Second, failure: "reset", attempts: 1, want: before},
		{name: "not_recorded_in_the_window_of_the_second_switch", sent: 200500 * time.Millisecond, failure: "reset", attempts: 1, want: before},
		{name: "not_recorded_before_the_window", sent: 97999 * time.Millisecond, failure: "reset", attempts: 1, want: outside},
		{name: "not_recorded_after_the_window", sent: 101001 * time.Millisecond, failure: "reset", attempts: 1, want: outside},
		{name: "not_recorded_10s_after_the_reported_time", sent: 110 * time.Second, failure: "reset", attempts: 1, want: outside},
		{name: "never_written", sent: 100 * time.Second, failure: "connection error", attempts: 0, want: before},
		{name: "sent_again_and_recorded_once", sent: 100 * time.Second, attempts: 2, recorded: 1, want: before},
		{name: "sent_again_and_recorded_twice", sent: 100 * time.Second, attempts: 2, recorded: 2, want: passed},
		{name: "sent_again_and_failed_and_recorded_once", sent: 100 * time.Second, failure: "status 502", attempts: 2, recorded: 1, want: passed},
		{name: "sent_again_and_recorded_once_outside_the_window", sent: 150 * time.Second, attempts: 2, recorded: 1, want: outside},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := request{sent: origin.Add(tt.sent), failure: tt.failure, attempts: tt.attempts, recorded: tt.recorded}
			if !r.failed() {
				t.Fatalf("failed(): got false, want true")
			}
			if got := classify(r, switches); got != tt.want {
				t.Errorf("classify(): got %q, want %q", got, tt.want)
			}
		})
	}
}

// Spec: ING-036
func TestStale(t *testing.T) {
	origin, switches := timeline()
	tests := []struct {
		name    string
		target  target
		release string
		sent    time.Duration
		want    bool
	}{
		{name: "first_release_before_the_first_switch", target: targetA, release: "r0", sent: 50 * time.Second, want: false},
		{name: "first_release_within_1s_of_the_first_switch", target: targetA, release: "r0", sent: 101 * time.Second, want: false},
		{name: "first_release_more_than_1s_after_the_first_switch", target: targetA, release: "r0", sent: 101001 * time.Millisecond, want: true},
		{name: "second_release_before_the_second_switch", target: targetA, release: "r1", sent: 150 * time.Second, want: false},
		{name: "second_release_more_than_1s_after_the_second_switch", target: targetA, release: "r1", sent: 202 * time.Second, want: true},
		{name: "current_release", target: targetA, release: "r2", sent: 300 * time.Second, want: false},
		{name: "application_that_is_not_replaced", target: targetB, release: "r0", sent: 300 * time.Second, want: false},
		{name: "no_release_in_the_response", target: targetA, release: "", sent: 300 * time.Second, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := request{target: tt.target, release: tt.release, sent: origin.Add(tt.sent)}
			if got := stale(r, switches); got != tt.want {
				t.Errorf("stale(): got %t, want %t", got, tt.want)
			}
		})
	}
}

// Spec: ING-036
func TestConnection_Regular(t *testing.T) {
	origin, switches := timeline()
	tests := []struct {
		name       string
		opened     time.Duration
		ended      time.Duration
		closeFrame bool
		want       bool
	}{
		{name: "close_frame_during_a_change", opened: 10 * time.Second, ended: 99500 * time.Millisecond, closeFrame: true, want: true},
		{name: "close_frame_within_1s_of_the_reported_time", opened: 10 * time.Second, ended: 101 * time.Second, closeFrame: true, want: true},
		{name: "close_frame_without_a_change", opened: 10 * time.Second, ended: 50 * time.Second, closeFrame: true, want: false},
		{name: "close_frame_long_after_a_change", opened: 10 * time.Second, ended: 105 * time.Second, closeFrame: true, want: false},
		{name: "opened_after_the_change", opened: 100500 * time.Millisecond, ended: 100800 * time.Millisecond, closeFrame: true, want: false},
		{name: "no_close_frame_during_a_change", opened: 10 * time.Second, ended: 99500 * time.Millisecond, closeFrame: false, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := connection{opened: origin.Add(tt.opened), ended: origin.Add(tt.ended), closeFrame: tt.closeFrame}
			if got := c.regular(switches); got != tt.want {
				t.Errorf("regular(): got %t, want %t", got, tt.want)
			}
		})
	}
}

// Spec: ING-036
func TestSummarise(t *testing.T) {
	origin, switches := timeline()
	at := func(offset time.Duration) time.Time { return origin.Add(offset) }
	ok := request{target: targetA, kind: http2, sent: at(50 * time.Second), release: "r0", attempts: 1, recorded: 1}
	unrecorded := func(offset time.Duration) request {
		return request{target: targetA, kind: http1New, sent: at(offset), failure: "closed without a response", attempts: 1}
	}
	tests := []struct {
		name     string
		requests []request
		other    other
		// wantBefore is the measured value of the result.
		wantBefore int
		// wantPassed is the number that must be zero for the test of
		// ING-036 to pass, and wantOther the number of other failures.
		wantPassed   int
		wantOther    int
		wantFailures int
		// wantDelivered is the number of requests that an application
		// recorded more often than the client wrote them.
		wantDelivered int
	}{
		{
			name:     "no_failure",
			requests: []request{ok, ok},
		},
		{
			// ING-036-4.
			name: "three_requests_fail_unrecorded_within_1s_before_a_switch",
			requests: []request{
				ok,
				unrecorded(99200 * time.Millisecond),
				unrecorded(99900 * time.Millisecond),
				unrecorded(199500 * time.Millisecond),
			},
			wantBefore:   3,
			wantFailures: 3,
		},
		{
			// ING-036-5.
			name:         "a_request_fails_unrecorded_10s_after_a_switch",
			requests:     []request{ok, unrecorded(110 * time.Second)},
			wantPassed:   1,
			wantFailures: 1,
		},
		{
			name: "a_recorded_request_fails",
			requests: []request{
				{target: targetB, kind: http1Kept, sent: at(100 * time.Second), failure: "status 502", attempts: 1, recorded: 1},
			},
			wantPassed:   1,
			wantFailures: 1,
		},
		{
			name: "an_old_release_answers_after_a_switch",
			requests: []request{
				{target: targetA, kind: http2, sent: at(105 * time.Second), release: "r0", attempts: 1, recorded: 1},
			},
			wantOther:    1,
			wantFailures: 1,
		},
		{
			name: "a_request_is_sent_again_on_the_way",
			requests: []request{
				ok,
				{target: targetA, kind: http1Kept, sent: at(100 * time.Second), release: "r1", attempts: 1, recorded: 2},
				{target: targetA, kind: http1Kept, sent: at(100 * time.Second), release: "r1", attempts: 2, recorded: 2},
			},
			wantPassed:    1,
			wantFailures:  1,
			wantDelivered: 1,
		},
		{
			name:         "other_failures_are_kept",
			requests:     []request{ok},
			other:        other{early: 2, streams: 1, sockets: 1},
			wantOther:    4,
			wantFailures: 4,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := summarise(tt.requests, switches, tt.other)
			if got := s.total().sent; got != len(tt.requests) {
				t.Errorf("requests sent: got %d, want %d", got, len(tt.requests))
			}
			if got := s.total().before; got != tt.wantBefore {
				t.Errorf("failed before an upstream: got %d, want %d", got, tt.wantBefore)
			}
			if got := s.passedToUpstream(); got != tt.wantPassed {
				t.Errorf("failed and passed to an upstream: got %d, want %d", got, tt.wantPassed)
			}
			if got := s.other.total(); got != tt.wantOther {
				t.Errorf("other failures: got %d, want %d", got, tt.wantOther)
			}
			if got := s.failures(); got != tt.wantFailures {
				t.Errorf("failures of every kind: got %d, want %d", got, tt.wantFailures)
			}
			if got := s.delivered; got != tt.wantDelivered {
				t.Errorf("sent again on the way: got %d, want %d", got, tt.wantDelivered)
			}
		})
	}
}

// Spec: ING-036
func TestSummary_Table(t *testing.T) {
	origin, switches := timeline()
	s := summarise([]request{
		{target: targetA, kind: http1New, sent: origin.Add(100 * time.Second), failure: "reset", attempts: 1},
		{target: targetB, kind: http2, sent: origin.Add(50 * time.Second), release: "b", attempts: 1, recorded: 1},
	}, switches, other{streams: 1})
	got := s.table()
	for _, want := range []string{
		"HTTP/1.1, new connection",
		"HTTP/2",
		"failed before it reached an upstream",
		"1 event streams of B closed",
		"sent again on the way: 0 requests",
		"closed at a change: 0 WebSocket connections",
		"A, HTTP/1.1, new connection, before an upstream: reset",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("table(): got %q, want it to contain %q", got, want)
		}
	}
}
