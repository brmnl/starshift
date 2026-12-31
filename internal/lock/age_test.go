package lock

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// The age of a heartbeat counts from the time at which it was sent, not
// from the arrival of its answer. A lock session counts its lifetime of
// 30s from the arrival of a heartbeat, which is no earlier than its
// sending. A changing request is therefore sent only while the session
// has 10s of its lifetime left, however slow an answer was. The tests run
// on a clock that the test controls.
//
// Spec: STA-012
func TestGuard_AgeCountsFromTheSending(t *testing.T) {
	at := func(begin time.Time, seconds int) {
		time.Sleep(time.Until(begin.Add(time.Duration(seconds) * time.Second)))
		synctest.Wait()
	}

	t.Run("slow_answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// The heartbeat that is sent after 20s is answered after 15s,
			// and no later one is answered: the session last heard of the
			// operation after 20s and may end after 50s.
			session := &memory{answer: func(number int) (time.Duration, bool, string) {
				switch number {
				case 1:
					return 0, true, ""
				case 2:
					return 15 * time.Second, true, ""
				default:
					return 0, false, ""
				}
			}}
			set, err := Take(t.Context(), requestOf(t, operation), []Server{{Name: "web1", Runner: session}})
			if err != nil {
				t.Fatalf("Take: got %v, want the lock", err)
			}
			guard, begin := set.Guards()[0], time.Now()

			// After 36s the answer has arrived, and its heartbeat was sent
			// 16s ago: the request is sent.
			at(begin, 36)
			if err := guard.Check(t.Context()); err != nil {
				t.Errorf("Check after 36s: got %v, want no error", err)
			}
			if waited := time.Since(begin); waited != 36*time.Second {
				t.Errorf("Check after 36s returned after %s, want no wait", waited)
			}
			// After 45s the answer is 10s old, and its heartbeat was sent
			// 25s ago: no request is sent before a new heartbeat is
			// answered. None is, so the server is lost 20s after the
			// heartbeat that followed the slow answer.
			at(begin, 45)
			err = guard.Check(t.Context())
			var lost *LostError
			var silent *NoAnswerError
			if !errors.As(err, &lost) || !errors.As(err, &silent) {
				t.Errorf("Check after 45s: got %v, want a LostError for a heartbeat without an answer", err)
			}
			if waited := time.Since(begin); waited != 55*time.Second {
				t.Errorf("Check after 45s returned after %s, want 55s: 20s after the heartbeat that was not answered", waited)
			}
			if got, want := session.sent(begin), []int{10, 20, 35}; !slices.Equal(got, want) {
				t.Errorf("heartbeats after seconds: got %v, want %v", got, want)
			}
			if err := set.Release(t.Context()); err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
		})
	})

	t.Run("slow_acquisition", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// The session reports its lock 25s after it was started. When
			// it took the lock in that time is not known, so the
			// acquisition counts like a heartbeat that was sent at the
			// start: the first request waits for the answer to a heartbeat.
			session := &memory{answer: always, acquire: 25 * time.Second}
			begin := time.Now()
			set, err := Take(t.Context(), requestOf(t, operation), []Server{{Name: "web1", Runner: session}})
			if err != nil {
				t.Fatalf("Take: got %v, want the lock", err)
			}
			guard := set.Guards()[0]
			if waited := time.Since(begin); waited != 25*time.Second {
				t.Fatalf("Take returned after %s, want 25s", waited)
			}
			if err := guard.Check(t.Context()); err != nil {
				t.Errorf("Check after the acquisition: got %v, want no error", err)
			}
			synctest.Wait()
			if got, want := session.sent(begin), []int{25}; !slices.Equal(got, want) {
				t.Errorf("heartbeats after seconds: got %v, want %v: one at once, before the first request", got, want)
			}
			if err := set.Release(t.Context()); err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
		})
	})

	t.Run("quick_acquisition", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// An acquisition that is reported at once needs no heartbeat
			// before the first request.
			session := &memory{answer: always}
			begin := time.Now()
			set, err := Take(t.Context(), requestOf(t, operation), []Server{{Name: "web1", Runner: session}})
			if err != nil {
				t.Fatalf("Take: got %v, want the lock", err)
			}
			if err := set.Guards()[0].Check(t.Context()); err != nil {
				t.Errorf("Check after the acquisition: got %v, want no error", err)
			}
			synctest.Wait()
			if got := session.sent(begin); len(got) != 0 {
				t.Errorf("heartbeats after seconds: got %v, want none before the first interval has passed", got)
			}
			if err := set.Release(t.Context()); err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
		})
	})
}
