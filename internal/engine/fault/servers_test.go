package fault

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
)

// otherServer is the name of a second server of a test.
const otherServer = "web2"

// An interruption that names a server counts the boundaries of that
// server only: it is applied to the same request of the server whatever
// the requests to other servers before it.
func TestInjector_PerServer(t *testing.T) {
	ctx := context.Background()
	// before is the number of requests to the first server that precede
	// the two requests to the second one.
	for _, before := range []int{0, 1, 3} {
		injector := NewInjector(Interruption{Kind: LostBefore, At: 2, Server: otherServer})
		first := injector.Engine(serverName, newWorld(t).server)
		second := injector.Engine(otherServer, newWorld(t).server)
		for range before {
			if _, err := first.ContainerList(ctx, nil); err != nil {
				t.Fatalf("request to %s: got %v, want no error", serverName, err)
			}
		}
		if _, err := second.ContainerList(ctx, nil); err != nil {
			t.Errorf("first request to %s after %d requests to %s: got %v, want no error", otherServer, before, serverName, err)
		}
		if injector.Fired() {
			t.Errorf("Fired after the first request to %s: got true, want false", otherServer)
		}
		if _, err := second.ContainerList(ctx, nil); !errors.Is(err, ErrConnectionLost) {
			t.Errorf("second request to %s after %d requests to %s: got %v, want the lost connection", otherServer, before, serverName, err)
		}
		if !injector.Fired() {
			t.Errorf("Fired after the second request to %s: got false, want true", otherServer)
		}
		// The other server is still reached, and its second request was
		// no boundary of the interruption.
		if _, err := first.ContainerList(ctx, nil); err != nil {
			t.Errorf("request to %s after the loss of %s: got %v, want no error", serverName, otherServer, err)
		}
		calls := injector.Calls()
		last := calls[len(calls)-2]
		if last.Server != otherServer || last.Local != 2 || last.Number != before+2 {
			t.Errorf("call of the interruption: got the server %s, the number %d and the number %d on its server, want %s, %d and 2",
				last.Server, last.Number, last.Local, otherServer, before+2)
		}
	}
}

// A signal ends the context of the run with the reason of package stop
// after the request of its boundary was answered, and the process lives
// on. A second signal ends the process before the next request is sent.
func TestInjector_Signals(t *testing.T) {
	tests := []struct {
		kind Kind
		// third is what the run receives for its third request.
		third   error
		created []string
	}{
		{kind: Signal, created: []string{"a", "b", "c"}},
		{kind: SignalTwice, third: ErrProcessDied, created: []string{"a", "b"}},
	}
	for _, test := range tests {
		t.Run(test.kind.String(), func(t *testing.T) {
			base := context.Background()
			w := newWorld(t)
			injector := NewInjector(Interruption{Kind: test.kind, At: 2})
			ctx, cancel := injector.Context(base)
			defer cancel()
			eng := injector.Engine(serverName, w.server)
			for index, name := range []string{"a", "b", "c"} {
				// A request of an orderly stop does not end with the
				// context of the run.
				_, err := eng.ContainerCreate(context.WithoutCancel(ctx), w.spec(name, newRelease, newImage, newHash, 1))
				want := error(nil)
				if index == 2 {
					want = test.third
				}
				if !errors.Is(err, want) || (want == nil && err != nil) {
					t.Errorf("creation %d: got %v, want %v", index+1, err, want)
				}
				reason, ended := stop.Reason(ctx)
				if got := ended && reason.Signal == stop.Interrupt; got != (index >= 1) {
					t.Errorf("context of the run after creation %d has ended with an interrupt signal: got %t, want %t", index+1, got, index >= 1)
				}
			}
			if got := servicesOf(base, t, w); !slices.Equal(got, test.created) {
				t.Errorf("containers on the server: got %v, want %v", got, test.created)
			}
			if !injector.Fired() {
				t.Errorf("Fired: got false, want true")
			}
			// Only the second signal ends the process.
			_, err := eng.ContainerList(base, nil)
			if got := errors.Is(err, ErrProcessDied); got != (test.kind == SignalTwice) {
				t.Errorf("request after the interruption: got %v, want the death of the process only after a second signal", err)
			}
		})
	}
	if got := SignalKinds(); !slices.Equal(got, []Kind{Signal, SignalTwice}) {
		t.Errorf("SignalKinds: got %v, want the signal and the two signals", got)
	}
	if Signal.survives() != true || SignalTwice.survives() != false {
		t.Errorf("survives: got %t for a signal and %t for two, want true and false", Signal.survives(), SignalTwice.survives())
	}
}

// The names of the kinds of a signal and of an interruption on one
// server are those of the subtests.
func TestInterruption_String_OfAServer(t *testing.T) {
	tests := []struct {
		interruption Interruption
		want         string
	}{
		{Interruption{Kind: Signal, At: 3}, "signal/3"},
		{Interruption{Kind: SignalTwice, At: 4}, "signal_twice/4"},
		{Interruption{Kind: LostAfter, At: 2, Server: otherServer}, "lost_after/web2/2"},
		{Interruption{Server: otherServer}, "none"},
	}
	for _, test := range tests {
		if got := test.interruption.String(); got != test.want {
			t.Errorf("String: got %q, want %q", got, test.want)
		}
	}
}

// With interruptions by server, a scenario names each case by the server
// and by the number of the boundary on that server, and the loss of the
// lock is left out after the last boundary of each server.
func TestScenario_Cases_PerServer(t *testing.T) {
	calls := []Call{
		{Number: 1, Local: 1, Server: serverName, Op: "ContainerList", Interface: EngineRequest},
		{Number: 2, Local: 1, Server: otherServer, Op: "ContainerCreate", Interface: EngineRequest, Changes: true, Late: true},
		{Number: 3, Local: 2, Server: otherServer, Op: "state-write", Interface: FixedScript, Changes: true},
		{Number: 4, Local: 2, Server: serverName, Op: "ContainerRemove", Interface: EngineRequest, Changes: true, Late: true},
	}
	tests := []struct {
		name     string
		scenario Scenario
		want     string
	}{
		{
			name: "every_kind", scenario: Scenario{PerServer: true},
			want: "death_before/web1/1 death_after/web1/1 lost_before/web1/1 lost_after/web1/1 lock_lost/web1/1 " +
				"death_before/web2/1 death_after/web2/1 lost_before/web2/1 lost_after/web2/1 late/web2/1 lock_lost/web2/1 " +
				"death_before/web2/2 death_after/web2/2 lost_before/web2/2 lost_after/web2/2 " +
				"death_before/web1/2 death_after/web1/2 lost_before/web1/2 lost_after/web1/2 late/web1/2",
		},
		{
			name: "signals", scenario: Scenario{PerServer: true, Kinds: SignalKinds()},
			want: "signal/web1/1 signal_twice/web1/1 signal/web2/1 signal_twice/web2/1 signal/web2/2 signal_twice/web2/2 signal/web1/2 signal_twice/web1/2",
		},
		{
			name: "signals_by_the_number_of_the_run", scenario: Scenario{Kinds: []Kind{Signal}},
			want: "signal/1 signal/2 signal/3 signal/4",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, interruption := range tt.scenario.cases(calls) {
				got = append(got, interruption.String())
			}
			if joined := strings.Join(got, " "); joined != tt.want {
				t.Errorf("interruptions:\n got %q\nwant %q", joined, tt.want)
			}
		})
	}
}

// reading returns the scenario of a command across two servers: it
// lists the containers of each server three times, on both servers at
// the same time.
func reading() Scenario {
	return Scenario{
		PerServer: true,
		Setup: func(tb testing.TB) Stage {
			tb.Helper()
			first, second := newWorld(tb), newWorld(tb)
			targets := []Target{first.target(), second.target()}
			targets[1].Name = otherServer
			return Stage{
				Targets: targets,
				Run: func(ctx context.Context, servers []Server, _ int) error {
					errs := make([]error, len(servers))
					var work sync.WaitGroup
					for index, server := range servers {
						work.Go(func() {
							for range 3 {
								if _, err := server.Engine.ContainerList(ctx, nil); err != nil {
									errs[index] = err
									return
								}
							}
						})
					}
					work.Wait()
					return errors.Join(errs...)
				},
			}
		},
	}
}

// A command that works on two servers at the same time is interrupted
// at every boundary of each server: every case is applied, whatever the
// order of the requests between the servers was in the run without an
// interruption.
func TestScenario_PerServer(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	scenario := reading()
	scenario.Kinds = []Kind{LostBefore, DeathAfter, Signal}
	var mu sync.Mutex
	failed := map[string]int{}
	scenario.Outcome = func(interruption Interruption, err error) error {
		mu.Lock()
		defer mu.Unlock()
		// The lost connection fails its server, and a signal ends the
		// requests of both servers that follow it.
		if err == nil && interruption.Kind == LostBefore {
			return errors.New("the run reports success although a request was not answered")
		}
		failed[interruption.Server]++
		return nil
	}
	result := Explore(t.Context(), t, scenario)
	for _, failure := range result.Failures {
		t.Errorf("scenario: got %s, want no finding", failure)
	}
	if result.Boundaries != 6 || result.Cases != 3*6 {
		t.Errorf("boundaries and interrupted runs: got %d and %d, want 6 and 18", result.Boundaries, result.Cases)
	}
	// The outcome is checked for the two kinds that the process survives.
	if failed[serverName] != 6 || failed[otherServer] != 6 {
		t.Errorf("runs whose result was checked: got %v, want 6 for each server", failed)
	}
	perServer := map[string][]int{}
	for _, call := range result.Calls {
		perServer[call.Server] = append(perServer[call.Server], call.Local)
	}
	for _, server := range []string{serverName, otherServer} {
		if !slices.Equal(perServer[server], []int{1, 2, 3}) {
			t.Errorf("numbers of the boundaries of %s: got %v, want 1, 2 and 3", server, perServer[server])
		}
	}
}

// history returns a stage of one server that holds the given release
// records, each written as its sequence number, its release and its
// status, such as "2:new:failed".
func history(t *testing.T, records ...string) Stage {
	t.Helper()
	w := newWorld(t)
	releases := map[string]string{"old": oldRelease, "new": newRelease, "third": thirdRelease}
	for _, text := range records {
		parts := strings.Split(text, ":")
		seq := uint64(len(parts[0]))
		release, known := releases[parts[1]]
		if len(parts) < 3 || !known {
			t.Fatalf("record of the test: got %q, want a sequence number, a release and a status", text)
		}
		record := releaseRecordOf(seq, release, parts[2], 0)
		if len(parts) == 4 {
			record.Version = parts[3]
		}
		w.put(w.releaseFile(seq, release), encode(t, record))
	}
	return Stage{Targets: []Target{w.target()}}
}

// With the history of the release records, the comparison of the final
// states accepts the failed record that an interrupted run of a command
// across several servers leaves, and the higher sequence number of the
// record after it. It still finds every other difference: another
// current release, a record with other content, a record that is
// pending, and a failed record that is gone. Without the history, the
// further record is a difference.
//
// The sequence number of a record of these tests is the number of
// characters of its first part: "1", "22", "333".
func TestConverged_History(t *testing.T) {
	ctx := context.Background()
	const releases = "web1: projects/shop/production/releases"
	tests := []struct {
		name      string
		reference []string
		got       []string
		// strict compares without the history.
		strict bool
		// want are parts of the findings, one for each finding.
		want []string
	}{
		{
			name:      "same_records",
			reference: []string{"1:old:succeeded", "22:new:succeeded"},
			got:       []string{"1:old:succeeded", "22:new:succeeded"},
		},
		{
			name:      "failed_record_of_an_interrupted_run",
			reference: []string{"1:old:succeeded", "22:new:succeeded"},
			got:       []string{"1:old:succeeded", "22:new:failed", "333:new:succeeded"},
		},
		{
			name:      "failed_record_of_an_interrupted_run_without_the_history",
			reference: []string{"1:old:succeeded", "22:new:succeeded"},
			got:       []string{"1:old:succeeded", "22:new:failed", "333:new:succeeded"},
			strict:    true,
			want: []string{
				`the final state differs: + web1: file projects/shop/production/releases/2-` + newRelease + `.json`,
				`the final state differs: + web1: file projects/shop/production/releases/3-` + newRelease + `.json`,
				`the final state differs: - web1: file projects/shop/production/releases/2-` + newRelease + `.json`,
			},
		},
		{
			name:      "another_current_release",
			reference: []string{"1:old:succeeded", "22:new:succeeded"},
			got:       []string{"1:old:succeeded", "22:new:failed", "333:third:succeeded"},
			want: []string{
				"the final state differs: + web1: current release in projects/shop/production/releases: " + thirdRelease,
				"the final state differs: + web1: release record in projects/shop/production/releases: ",
				"the final state differs: - web1: current release in projects/shop/production/releases: " + newRelease,
				"the final state differs: - web1: release record in projects/shop/production/releases: ",
			},
		},
		{
			// The same succeeded records, of which the older release is
			// the newer record.
			name:      "current_release_is_the_older_one",
			reference: []string{"1:old:succeeded", "22:new:succeeded"},
			got:       []string{"1:new:succeeded", "22:old:succeeded"},
			want: []string{
				"the final state differs: + web1: current release in projects/shop/production/releases: " + oldRelease,
				"the final state differs: - web1: current release in projects/shop/production/releases: " + newRelease,
			},
		},
		{
			name:      "succeeded_record_with_other_content",
			reference: []string{"1:old:succeeded", "22:new:succeeded"},
			got:       []string{"1:old:succeeded", "22:new:failed", "333:new:succeeded:9d0e3b7"},
			want: []string{
				`"version":"9d0e3b7"`,
				`"version":"4f2a91c"`,
			},
		},
		{
			name:      "no_succeeded_record_of_the_release",
			reference: []string{"1:old:succeeded", "22:new:succeeded"},
			got:       []string{"1:old:succeeded", "22:new:failed"},
			want: []string{
				"the final state differs: + web1: current release in projects/shop/production/releases: " + oldRelease,
				"the final state differs: - web1: current release in projects/shop/production/releases: " + newRelease,
				"the final state differs: - web1: release record in projects/shop/production/releases: ",
			},
		},
		{
			name:      "pending_record",
			reference: []string{"1:old:succeeded", "22:new:succeeded"},
			got:       []string{"1:old:succeeded", "22:new:succeeded", "333:new:pending"},
			want: []string{
				"web1: pending: the release record projects/shop/production/releases/3-" + newRelease + ".json",
				"the final state differs: + web1: release record in projects/shop/production/releases: ",
			},
		},
		{
			name:      "failed_record_that_is_gone",
			reference: []string{"1:old:succeeded", "22:new:failed", "333:new:succeeded"},
			got:       []string{"1:old:succeeded", "22:new:succeeded"},
			want:      []string{"the final state differs: " + releases + " holds 0 failed release records, want 1 or more"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, reference, err := final(ctx, history(t, test.reference...), Options{}, !test.strict)
			if err != nil {
				t.Fatalf("final: got %v, want no error", err)
			}
			got, err := Scenario{History: !test.strict}.converged(ctx, history(t, test.got...), reference)
			if err != nil {
				t.Fatalf("converged: got %v, want no error", err)
			}
			if len(got) != len(test.want) {
				t.Fatalf("findings: got %d, want %d:\n%s", len(got), len(test.want), strings.Join(got, "\n"))
			}
			for index, want := range test.want {
				if !strings.Contains(got[index], want) {
					t.Errorf("finding %d: got %q, want one that contains %q", index+1, got[index], want)
				}
			}
		})
	}
}

// The number of failed records is compared in one direction only.
func TestFewerFailed(t *testing.T) {
	const releases = "web1: projects/shop/production/releases"
	if got := fewerFailed(map[string]int{releases: 1}, map[string]int{releases: 3}); len(got) != 0 {
		t.Errorf("more failed records: got %q, want no finding", got)
	}
	if got := fewerFailed(nil, map[string]int{releases: 1}); len(got) != 0 {
		t.Errorf("failed records where the reference has none: got %q, want no finding", got)
	}
	want := []string{"the final state differs: " + releases + " holds 1 failed release records, want 2 or more"}
	if got := fewerFailed(map[string]int{releases: 2}, map[string]int{releases: 1}); !slices.Equal(got, want) {
		t.Errorf("fewer failed records: got %q, want %q", got, want)
	}
}

// A release record that cannot be read is described as it is, with the
// history as without it, so that it is never lost from a comparison.
func TestConverged_History_UnreadableRecord(t *testing.T) {
	ctx := context.Background()
	_, reference, err := final(ctx, history(t, "1:old:succeeded"), Options{}, true)
	if err != nil {
		t.Fatalf("final: got %v, want no error", err)
	}
	stage := history(t, "1:old:succeeded")
	w := newWorld(t)
	w.put(w.releaseFile(1, oldRelease), encode(t, releaseRecordOf(1, oldRelease, state.StatusSucceeded, 0)))
	w.put(w.releaseFile(2, newRelease), []byte("{"))
	stage.Targets = []Target{w.target()}
	got, err := Scenario{History: true}.converged(ctx, stage, reference)
	if err != nil {
		t.Fatalf("converged: got %v, want no error", err)
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{"unreadable: ", "the final state differs: + web1: file projects/shop/production/releases/2-" + newRelease + ".json: sha256:"} {
		if !strings.Contains(all, want) {
			t.Errorf("findings: got\n%s\nwant one that contains %q", all, want)
		}
	}
}
