package audit

import (
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
)

// The forms of the values of an entry: an identifier and a name have the
// form of their kind, and a text of another form is refused.
//
// Spec: STA-025, SEC-017
func TestForms(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	tests := []struct {
		name     string
		valid    func(string) bool
		accepted []string
		refused  []string
	}{
		{
			name: "server", valid: validServer,
			accepted: []string{"web1", "0", "a-b", "web-1-eu", long(63)},
			refused:  []string{"", "-a", "a-", "Web1", "a_b", "a.b", "a b", "a/b", "..", long(64), "web1\n"},
		},
		{
			name: "volume", valid: validVolume,
			accepted: []string{"pgdata", "Cache_1.v2", "0", "shop-production-pgdata", "starshift-ingress-data", long(128)},
			refused:  []string{"", "_a", ".a", "-a", "a/b", "a b", "a:b", "..", long(129), "pgdata\n"},
		},
		{
			name: "hook", valid: validHook,
			accepted: []string{"notify", "post-deploy", "warm_cache", "finally", "post-build[2]", "a[123456789]", long(63), long(63) + "[1]"},
			refused: []string{
				"", "Notify", "1a", "-a", "_a", "a b", "post-build[0]", "post-build[]", "post-build[02]", "post-build[2",
				"post-build2]", "a[1][2]", "a[1234567890]", "a[-1]", "a[x]", "[1]", long(64), "notify\n",
			},
		},
		{
			name: "task", valid: validTask,
			accepted: []string{"-", "migrate", "db-migrate2"},
			refused:  []string{"", "--", "Migrate", "a_b", "-a", "a-", long(33), "migrate\n"},
		},
		{
			name: "run", valid: validRun,
			accepted: []string{"7c1d0a9b8e7f", "000000000000", "ffffffffffff"},
			refused:  []string{"", "7c1d0a9b8e7", "7c1d0a9b8e7f0", "7C1D0A9B8E7F", "7c1d0a9b8e7g", "7c1d0a9b8e7\n"},
		},
		{
			name: "code", valid: validCode,
			accepted: []string{"lock.held", "ssh.connection_lost", "a.b.c", "a1.b_2", long(31) + "." + long(32)},
			refused: []string{
				"", "lock", "lock.", ".held", "lock..held", "Lock.held", "lock.Held", "1lock.held", "lock.1held", "_lock.held",
				"lock held", "lock.held\n", "lock.held: the lock is held", long(32) + "." + long(32),
			},
		},
		{
			name: "tool_version", valid: validToolVersion,
			accepted: []string{"1.0.0", "0.0.0-dev", "1.4.0-rc.1+build.7", long(64)},
			refused:  []string{"", "v 1", "-1", ".1", "+1", "1.0.0\n", "1.0.0 (dirty)", long(65)},
		},
		{
			name: "identity", valid: validIdentity,
			accepted: []string{"ana@laptop", "deploy", "zoë@büro", "ci-runner-7@build.example.com", `a"b\c`, long(128)},
			refused: []string{
				"", "ana laptop", "ana\tlaptop", "ana\nlaptop", "ana\u00a0laptop", "ana\u200dlaptop", "ana\u202elaptop",
				"ana\x00laptop", "ana\x7flaptop", "ana\xfflaptop", long(129),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, value := range tt.accepted {
				if !tt.valid(value) {
					t.Errorf("%q: got it refused, want it accepted", value)
				}
			}
			for _, value := range tt.refused {
				if tt.valid(value) {
					t.Errorf("%q: got it accepted, want it refused", value)
				}
			}
		})
	}

	// Every error code of starshift has the form of a code.
	t.Run("declared_codes", func(t *testing.T) {
		for _, declaration := range exit.Codes() {
			if !validCode(string(declaration.Code)) {
				t.Errorf("%q: got it refused, want every declared code accepted", declaration.Code)
			}
		}
	})
}

// The kinds are the commands of the design, each under the name that a
// user types, and the outcomes are those of the specification.
//
// Spec: STA-025
func TestKindsAndOutcomes(t *testing.T) {
	kinds := []Kind{
		KindDeploy, KindRollback, KindRecover, KindServiceStart, KindServiceStop, KindServiceRestart, KindServiceUpdate,
		KindRun, KindExec, KindServerExec, KindServerShell, KindServerSetup, KindMaintenanceOn, KindMaintenanceOff,
		KindIngressSetup, KindIngressUpgrade, KindIngressRemove, KindRemove, KindPrune, KindVolumeRemove,
		KindLockFreeze, KindLockUnfreeze, KindLockEvict,
	}
	want := []string{
		"deploy", "rollback", "recover", "service start", "service stop", "service restart", "service update",
		"run", "exec", "server exec", "server shell", "server setup", "maintenance on", "maintenance off",
		"ingress setup", "ingress upgrade", "ingress remove", "remove", "prune", "volume remove",
		"lock freeze", "lock unfreeze", "lock evict",
	}
	var got []string
	for _, kind := range kinds {
		got = append(got, string(kind))
		if !kind.valid() {
			t.Errorf("%q: got it refused, want a kind", kind)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("kinds: got %q, want %q", got, want)
	}
	// A command that only reads writes no entry and is no kind.
	for _, kind := range []Kind{"", "status", "releases", "logs", "audit", "lock status", "server check", "Deploy", "deploy ", "deploy\n"} {
		if kind.valid() {
			t.Errorf("%q: got a kind, want it refused", kind)
		}
	}

	server := []Outcome{Succeeded, Unchanged, Failed, Partial, NotStarted, Unknown}
	task := []Outcome{Exited, TimedOut, Cancelled, FailedToStart, Unknown, Started}
	all := []Outcome{"succeeded", "unchanged", "failed", "partial", "not_started", "unknown", "exited", "timed_out", "cancelled", "failed_to_start", "started"}
	if got := slices.Concat(server, []Outcome{Exited, TimedOut, Cancelled, FailedToStart, Started}); !slices.Equal(got, all) {
		t.Errorf("outcomes: got %q, want %q", got, all)
	}
	for _, kind := range kinds {
		fitting := server
		switch kind {
		case KindRun:
			fitting = task
		case KindExec:
			fitting = append(slices.Clone(server), Exited)
		}
		for _, outcome := range append(slices.Clone(all), "", "done", "Succeeded") {
			if got, want := outcome.fits(kind), slices.Contains(fitting, outcome); got != want {
				t.Errorf("outcome %q of %q: got %t, want %t", outcome, kind, got, want)
			}
		}
	}

	if state.EventStart != "start" || state.EventEnd != "end" {
		t.Errorf("events: got %q and %q, want \"start\" and \"end\"", state.EventStart, state.EventEnd)
	}
}
