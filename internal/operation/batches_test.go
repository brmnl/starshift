package operation

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// fleetOf returns a configuration with the given number of servers, web1
// and so on, which all run the service web, with the lines of the key
// deploy and of the key hooks.
func fleetOf(servers int, rollout string, hooks ...string) string {
	var text strings.Builder
	text.WriteString("version: 1\nproject: shop\nservers:\n")
	var names []string
	for number := 1; number <= servers; number++ {
		name := fmt.Sprintf("web%d", number)
		names = append(names, name)
		fmt.Fprintf(&text, "  %s: {host: 203.0.113.%d, user: deploy}\n", name, 10+number)
	}
	text.WriteString("deploy: {" + rollout + "}\nservices:\n  web: {servers: [" + strings.Join(names, ", ") + "], command: [bin/web]}\n")
	if len(hooks) > 0 {
		text.WriteString("hooks:\n  " + strings.Join(hooks, "\n  ") + "\n")
	}
	return text.String()
}

// Each batch is framed by its hook entries, and the next batch begins
// after them. Case REL-027-1.
//
// Spec: REL-027, HKS-017
func TestDeploy_BatchesFramedByTheirEntries(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fleetOf(4, "batch_size: 3",
		`pre-batch: [{name: before, run: "`+notes("BATCH_INDEX", "BATCH_SERVERS")+`"}]`,
		`post-batch: [{name: after, run: "`+notes("BATCH_INDEX", "BATCH_SUCCEEDED")+`"}]`))
	// What each server serves at the start of an entry.
	var mu sync.Mutex
	var served []string
	result, h, _ := w.deployHooked(t.Context(), 1, w.one(), func(_ *Request, h *hookRun) {
		h.during = func(event output.Event) {
			started, is := event.(output.HookStarted)
			if !is {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			var serving []string
			for _, name := range w.names {
				if w.serving(name) != "" {
					serving = append(serving, name)
				}
			}
			served = append(served, started.Entry+":"+strings.Join(serving, ","))
		}
	})
	if result.Class != exit.Success {
		t.Fatalf("result: got the class %d with %q, want 0", result.Class, codes(result))
	}
	if got, want := h.notes(t), []string{"before|1|web1,web2,web3", "after|1|web1,web2,web3", "before|2|web4", "after|2|web4"}; !slices.Equal(got, want) {
		t.Errorf("entries that ran: got %q, want %q", got, want)
	}
	if want := []string{"before:", "after:web1,web2,web3", "before:web1,web2,web3", "after:web1,web2,web3,web4"}; !slices.Equal(served, want) {
		t.Errorf("servers with a container at the start of each entry: got %q, want %q", served, want)
	}
}

// The pause lies between the end of the post-batch entries of a batch and
// the start of the pre-batch entries of the next one, has its full
// length, and does not follow the last batch. Case REL-027-6.
//
// Spec: REL-010, REL-027
func TestDeploy_PauseBetweenTheBatches(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fleetOf(3, "batch_size: 1, batch_pause: 30s",
		`pre-batch: [{name: before, run: "true"}]`, `post-batch: [{name: after, run: "true"}]`))
	// The steps of the operation in their order, and the time on its clock
	// at each of them.
	var mu sync.Mutex
	var steps []string
	var times []time.Time
	step := func(name string) {
		mu.Lock()
		defer mu.Unlock()
		steps, times = append(steps, name), append(times, w.clock.Now())
	}
	result, _, _ := w.deployHooked(t.Context(), 1, w.one(), func(request *Request, h *hookRun) {
		request.Clock = pausing{Clock: w.clock, before: func(d time.Duration) { step("pause " + d.String()) }}
		h.during = func(event output.Event) {
			switch event := event.(type) {
			case output.HookStarted:
				step(event.Entry + " starts")
			case output.HookFinished:
				step(event.Entry + " ended")
			}
		}
	})
	if result.Class != exit.Success {
		t.Fatalf("result: got the class %d with %q, want 0", result.Class, codes(result))
	}
	batch := []string{"before starts", "before ended", "after starts", "after ended"}
	want := slices.Concat(batch, []string{"pause 30s"}, batch, []string{"pause 30s"}, batch)
	if !slices.Equal(steps, want) {
		t.Fatalf("steps:\n got %q\nwant %q", steps, want)
	}
	for at, name := range steps {
		if strings.HasPrefix(name, "pause") {
			if got := times[at+1].Sub(times[at-1]); got < 30*time.Second {
				t.Errorf("time between the post-batch entries and the next pre-batch entries: got %s, want 30s or more", got)
			}
		}
	}
}

// A server of the second of three batches fails: the batch runs to its
// end, and the third batch is not started. Case REL-028-1.
//
// Spec: REL-028, REL-030, REL-034, CLI-029
func TestDeploy_ServerFailsInTheSecondOfThreeBatches(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fleetOf(6, "batch_size: 2"))
	w.deployed()
	w.broken("web4", imageTwo)
	result, _ := w.deployOnce(1, w.two())
	if want := "web1:succeeded web2:succeeded web3:succeeded web4:failed web5:not_started web6:not_started"; result.Class != exit.Partial || outcomes(result) != want || codes(result) != "rollout.not_ready/1@web4" {
		t.Errorf("result: got the class %d, %q and %q, want 5, %q and the error of web4 alone", result.Class, outcomes(result), codes(result), want)
	}
	w.locksFree(t.Context())
	for _, name := range w.names {
		serving, records := "web:two:running", "1:one:succeeded 2:two:succeeded"
		switch name {
		case "web4":
			serving, records = "web:one:running", "1:one:succeeded 2:two:failed/error"
		case "web5", "web6":
			serving, records = "web:one:running", "1:one:succeeded 2:two:failed/not_started"
		}
		if got := w.serving(name); got != serving {
			t.Errorf("containers of %s: got %q, want %q", name, got, serving)
		}
		if got := w.records(name); got != records {
			t.Errorf("records of %s: got %q, want %q", name, got, records)
		}
	}
}
