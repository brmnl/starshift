package operation

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/hook"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/secret"
	"github.com/brmnl/starshift/internal/stop"
)

// hooked returns the configuration shop with the given entries at hook
// points, each as a line "<hook point>: <list of entries>".
func hooked(lines ...string) string {
	return shop + "hooks:\n  " + strings.Join(lines, "\n  ") + "\n"
}

// notes is a command of an entry that appends the values of variables to
// the file notes of the project.
func notes(names ...string) string {
	words := []string{"$STARSHIFT_HOOK_NAME"}
	for _, name := range names {
		words = append(words, "$STARSHIFT_"+name)
	}
	return `echo \"` + strings.Join(words, "|") + `\" >>notes`
}

// hookRun holds the hook entries of one command, whose commands run in
// dir.
type hookRun struct {
	hooks *Hooks
	dir   string
	// during is called with every event of an entry.
	during func(output.Event)
}

// notes returns the lines of the file notes.
func (h *hookRun) notes(tb testing.TB) []string {
	tb.Helper()
	content, err := os.ReadFile(filepath.Join(h.dir, "notes"))
	if err != nil && !os.IsNotExist(err) {
		tb.Fatalf("read the notes: got %v, want no error", err)
	}
	if len(content) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
}

// fixed creates the file fixed of the project, which entries of the tests
// look for.
func (w *world) fixed(h *hookRun) {
	w.tb.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, "fixed"), nil, 0o600); err != nil {
		w.tb.Fatalf("write the file fixed: got %v, want no error", err)
	}
}

// results describes the results of the entries in one line.
func (h *hookRun) results() string {
	var parts []string
	for _, result := range h.hooks.Results() {
		parts = append(parts, result.Entry+":"+string(result.Status))
	}
	return strings.Join(parts, " ")
}

// hookRun returns the hook entries of a configuration for one command.
func (w *world) hookRun(effective *config.Effective, command string, run int, events Reporter, secrets Secrets) *hookRun {
	w.tb.Helper()
	entries, err := hook.Entries(effective)
	if err != nil {
		w.tb.Fatalf("Entries: got %v, want the entries of the configuration", err)
	}
	h := &hookRun{dir: w.tb.TempDir()}
	value := func(name string) (secret.Value, bool) {
		if secrets, given := secrets.(*hookSecrets); given {
			return secrets.value(name)
		}
		return secret.Value{}, false
	}
	h.hooks = NewHooks(HookSetup{
		Entries: entries,
		Runner: hook.New(hook.Options{
			Directory: h.dir, Lookup: func(name string) (string, bool) { return os.LookupEnv(name) }, Environ: os.Environ, Secret: value,
			Emit: func(event output.Event) {
				if h.during != nil {
					h.during(event)
				}
				events.Emit(event)
			},
			Filter: func(out io.Writer) io.WriteCloser { return secret.NewFilter(out, new(secret.Set)) },
		}),
		Secrets:   secrets,
		Variables: hook.Variables{Command: command, Operation: operationOf(run), Project: "shop", Environment: config.DefaultEnvironment, StartedAt: time.Now()},
		Events:    events,
	})
	return h
}

// deployHooked runs one deployment with the hook entries of the world,
// as the command does: the operation, and then on-failure and finally.
func (w *world) deployHooked(ctx context.Context, run int, release planner.Release, change func(*Request, *hookRun)) (Result, *hookRun, *recorder) {
	w.tb.Helper()
	events := &recorder{}
	request := w.request(run, release, w.direct(), events)
	h := w.hookRun(w.effective, "deploy", run, events, nil)
	request.Hooks = h.hooks
	if change != nil {
		change(&request, h)
	}
	result := Deploy(ctx, request)
	w.locksFree(context.WithoutCancel(ctx))
	h.hooks.Close(ctx, result.Ending())
	return result, h, events
}

// warnings returns the warnings with a code of the hook entries.
func (r *recorder) hookWarnings() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var found []string
	for _, event := range r.events {
		if warned, is := event.(output.Warned); is && strings.HasPrefix(string(warned.Code), "hook.") {
			found = append(found, string(warned.Code)+": "+warned.Message)
		}
	}
	return found
}

// every is the configuration with an entry at every hook point of a
// deployment of an existing version but pre-switch.
func every() string {
	return hooked(
		`pre-deploy: [{run: "`+notes("RELEASE", "VERSION", "PREVIOUS_RELEASE", "PREVIOUS_VERSION", "SERVERS", "SERVICES", "IMAGE", "IMAGES", "IMAGE_DIGEST", "OUTCOME")+`"}]`,
		`pre-batch: [{run: "`+notes("BATCH_INDEX", "BATCH_COUNT", "BATCH_SERVERS", "BATCH_ADDRESSES", "BATCH_OUTCOME")+`"}]`,
		`post-batch: [{run: "`+notes("BATCH_INDEX", "BATCH_OUTCOME", "BATCH_SUCCEEDED", "BATCH_FAILED", "BATCH_UNKNOWN")+`"}]`,
		`post-deploy: [{run: "`+notes("OUTCOME", "BATCH_INDEX")+`"}]`,
		`on-failure: [{run: "`+notes("OUTCOME", "EXIT_CODE", "FAILED_PHASE", "BATCH_INDEX")+`"}]`,
		`finally: [{run: "`+notes("OUTCOME", "EXIT_CODE", "FAILED_PHASE", "BATCH_INDEX")+`"}]`,
	)
}

// The hook points of a deployment run in their order, those of a batch
// around each batch, with the values that the operation knows there. A
// deployment that changes nothing runs post-deploy and finally alone.
//
// Spec: HKS-001, HKS-004, HKS-007, HKS-013, HKS-016, HKS-017
func TestDeploy_HookPoints(t *testing.T) {
	t.Parallel()
	w := newWorld(t, every())
	result, h, _ := w.deployHooked(t.Context(), 1, w.one(), nil)
	if result.Class != exit.Success {
		t.Fatalf("result: got the class %d with %q, want 0", result.Class, codes(result))
	}
	digest := strings.TrimPrefix(imageOne, repositoryShop+"@")
	want := []string{
		"pre-deploy[1]|" + strings.Join([]string{releaseOne, versionOne, "", "", "web1,web2,web3", "web,worker", imageOne, imageOne, digest, ""}, "|"),
		"pre-batch[1]|1|2|web1,web2|203.0.113.11,203.0.113.12|",
		"post-batch[1]|1|succeeded|web1,web2||",
		"pre-batch[1]|2|2|web3|203.0.113.13|",
		"post-batch[1]|2|succeeded|web3||",
		"post-deploy[1]|succeeded|",
		"finally[1]|succeeded|0||",
	}
	if got := h.notes(t); !slices.Equal(got, want) {
		t.Errorf("entries that ran:\n got %q\nwant %q", got, want)
	}
	results := "pre-deploy[1]:succeeded pre-batch[1]:succeeded post-batch[1]:succeeded pre-batch[1]:succeeded post-batch[1]:succeeded post-deploy[1]:succeeded finally[1]:succeeded"
	if got := h.results(); got != results {
		t.Errorf("results: got %q, want %q", got, results)
	}
	if got := len(result.Hooks); got != 6 {
		t.Errorf("results of the operation: got %d, want the 6 of the hook points up to post-deploy", got)
	}

	result, h, _ = w.deployHooked(t.Context(), 2, w.one(), nil)
	if result.Outcome != output.OutcomeUnchanged {
		t.Fatalf("second deployment: got the outcome %s with %q, want unchanged", result.Outcome, codes(result))
	}
	if got, want := h.notes(t), []string{"post-deploy[1]|unchanged|", "finally[1]|unchanged|0||"}; !slices.Equal(got, want) {
		t.Errorf("entries of a deployment that changes nothing: got %q, want %q", got, want)
	}

	result, h, _ = w.deployHooked(t.Context(), 3, w.two(), nil)
	if result.Class != exit.Success {
		t.Fatalf("third deployment: got the class %d with %q, want 0", result.Class, codes(result))
	}
	if got := strings.Split(h.notes(t)[0], "|"); word(got[1]) != "two" || got[2] != versionTwo || got[3] != releaseOne || got[4] != versionOne {
		t.Errorf("pre-deploy of the second release: got %q, want it with the first as the previous release", got)
	}
}

// A rollback runs the hook points of a deployment without pre-switch,
// whose entries do not concern it, with the release that it returns to.
//
// Spec: HKS-004, HKS-007, REL-038
func TestRollback_HookPoints(t *testing.T) {
	t.Parallel()
	w := seeded(t, shop)
	effective, inv := w.configured(every() + `  pre-switch: [{run: "echo migrated >>notes"}]` + "\n")
	events := &recorder{}
	request := w.rollbackRequest(1, "", w.direct(), events)
	request.Plan.Effective, request.Plan.Inventory = effective, inv
	h := w.hookRun(effective, "rollback", 1, events, nil)
	request.Hooks = h.hooks
	result := Rollback(t.Context(), request)
	w.locksFree(t.Context())
	h.hooks.Close(t.Context(), result.Ending())
	if result.Class != exit.Success {
		t.Fatalf("result: got the class %d with %q, want 0", result.Class, codes(result))
	}
	if got, want := h.results(), "pre-deploy[1]:succeeded pre-batch[1]:succeeded post-batch[1]:succeeded pre-batch[1]:succeeded post-batch[1]:succeeded post-deploy[1]:succeeded finally[1]:succeeded"; got != want {
		t.Errorf("results: got %q, want %q", got, want)
	}
	first := strings.Split(h.notes(t)[0], "|")
	if len(first) != 11 || first[1] != releaseOne || first[2] != versionOne || word(first[3]) != "two" || first[4] != versionTwo || first[7] != imageOne {
		t.Errorf("pre-deploy: got %q, want the release that the rollback returns to, the current release and the image", first)
	}
}

// The effect of a failing entry at each hook point: the exit class, the
// outcome of the servers, what runs after it, and the one error that
// names the hook point, the entry and its exit status. The locks are free
// afterwards in every case.
//
// Spec: REL-028, HKS-011, HKS-012, HKS-013, HKS-016
func TestDeploy_FailingEntry(t *testing.T) {
	t.Parallel()
	const fails = `{name: broken, run: "exit 3"}, {name: later, run: "true"}`
	tests := []struct {
		name     string
		at       string
		class    exit.Class
		code     string
		outcomes string
		// results are those of the entries before finally.
		results string
		ending  string
		records string
	}{
		{
			name: "pre_deploy", at: "pre-deploy: [" + fails + "]", class: exit.Failed, code: "hook.failed/1",
			outcomes: "web1:not_started web2:not_started web3:not_started", results: "broken:failed later:not_run",
			ending: "failed|1|pre-deploy|",
		},
		{
			// Case REL-028-2.
			name: "first_pre_batch", at: "pre-batch: [" + fails + "]", class: exit.Failed, code: "hook.failed/1",
			outcomes: "web1:not_started web2:not_started web3:not_started", results: "broken:failed later:not_run",
			ending: "failed|1|pre-batch|1",
		},
		{
			name: "second_pre_batch", at: `pre-batch: [{name: broken, run: "test $STARSHIFT_BATCH_INDEX = 1"}]`, class: exit.Partial, code: "hook.failed/5",
			outcomes: "web1:succeeded web2:succeeded web3:not_started", results: "broken:succeeded broken:failed",
			ending: "partial|5|pre-batch|2",
		},
		{
			// Case REL-028-3.
			name: "first_post_batch", at: "post-batch: [" + fails + "]", class: exit.Partial, code: "hook.failed/5",
			outcomes: "web1:succeeded web2:succeeded web3:not_started", results: "broken:failed later:not_run",
			ending: "partial|5|post-batch|1",
		},
		{
			// Case REL-028-4.
			name: "last_post_batch", at: `post-batch: [{name: broken, run: "test $STARSHIFT_BATCH_INDEX = 1"}]`, class: exit.LiveWithFailures, code: "hook.failed/6",
			outcomes: "web1:succeeded web2:succeeded web3:succeeded", results: "broken:succeeded broken:failed",
			ending: "live_with_failures|6|post-batch|2",
		},
		{
			name: "post_deploy", at: "post-deploy: [" + fails + "]", class: exit.LiveWithFailures, code: "hook.failed/6",
			outcomes: "web1:succeeded web2:succeeded web3:succeeded", results: "broken:failed later:not_run",
			ending: "live_with_failures|6|post-deploy|",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, hooked(tt.at,
				`on-failure: [{name: alert, run: "`+notes("OUTCOME", "EXIT_CODE", "FAILED_PHASE", "BATCH_INDEX")+`"}]`,
				`finally: [{name: clean, run: "`+notes("OUTCOME")+`"}]`))
			result, h, _ := w.deployHooked(t.Context(), 1, w.one(), nil)
			if result.Class != tt.class || codes(result) != tt.code || outcomes(result) != tt.outcomes {
				t.Fatalf("result: got the class %d, %q and %q, want %d, %q and %q", result.Class, codes(result), outcomes(result), tt.class, tt.code, tt.outcomes)
			}
			failure := result.Errors[0]
			if !strings.Contains(failure.Message, "broken") || !strings.Contains(failure.Message, strings.Split(tt.at, ":")[0]) {
				t.Errorf("error: got %q, want the hook point and the entry", failure.Message)
			}
			if got, want := h.results(), tt.results+" alert:succeeded clean:succeeded"; got != want {
				t.Errorf("results: got %q, want %q", got, want)
			}
			if got, want := h.notes(t), []string{"alert|" + tt.ending, "clean|" + strings.Split(tt.ending, "|")[0]}; !slices.Equal(got, want) {
				t.Errorf("entries of on-failure and finally: got %q, want %q", got, want)
			}
			for _, server := range result.Servers {
				serves := w.serving(server.Name) != ""
				if want := server.Outcome == output.ServerSucceeded; serves != want {
					t.Errorf("containers of %s with the outcome %s: got %q", server.Name, server.Outcome, w.serving(server.Name))
				}
			}
			// The state of the release is apart from the results: a release
			// that is live is recorded as succeeded.
			if tt.class == exit.LiveWithFailures {
				if got := w.records(web1); !strings.Contains(got, "succeeded") {
					t.Errorf("records of %s: got %q, want the release recorded as succeeded", web1, got)
				}
			}
		})
	}
}

// The entries up to post-batch run while the locks are held, and those of
// post-deploy after they were released.
//
// Spec: HKS-004, HKS-012
func TestDeploy_LockDuringTheHookPoints(t *testing.T) {
	t.Parallel()
	w := newWorld(t, every())
	held := map[string]bool{}
	_, _, _ = w.deployHooked(t.Context(), 1, w.one(), func(_ *Request, h *hookRun) {
		h.during = func(event output.Event) {
			if started, is := event.(output.HookStarted); is {
				held[started.Point] = w.holder(t.Context(), web1) != ""
			}
		}
	})
	want := map[string]bool{"pre-deploy": true, "pre-batch": true, "post-batch": true, "post-deploy": false, "finally": false}
	if fmt.Sprint(held) != fmt.Sprint(want) {
		t.Errorf("lock of %s while an entry runs: got %v, want %v", web1, held, want)
	}
}

// After a batch in which a server failed, post-batch runs with the
// servers by their outcome, and the failure of an entry is a warning that
// leaves the error of the batch as the only one. Case REL-027-8.
//
// Spec: REL-027, HKS-012, HKS-017
func TestDeploy_PostBatchAfterAFailedBatch(t *testing.T) {
	t.Parallel()
	w := newWorld(t, hooked(
		`post-batch: [{name: back, run: "`+notes("BATCH_OUTCOME", "BATCH_SUCCEEDED", "BATCH_FAILED", "BATCH_UNKNOWN")+`; exit 4"}]`,
		`on-failure: [{name: alert, run: "`+notes("OUTCOME", "FAILED_PHASE", "BATCH_INDEX", "BATCH_FAILED")+`"}]`))
	w.servers[web2].AddImage(model.Image{Process: failing()}, imageOne)
	result, h, events := w.deployHooked(t.Context(), 1, w.one(), nil)
	if result.Class != exit.Partial || strings.Contains(codes(result), "hook.") || outcomes(result) != "web1:succeeded web2:failed web3:not_started" {
		t.Fatalf("result: got the class %d, %q and %q, want 5 with the error of web2 alone", result.Class, codes(result), outcomes(result))
	}
	if got, want := h.notes(t), []string{"back|failed|web1|web2|", "alert|partial|rollout|1|web2"}; !slices.Equal(got, want) {
		t.Errorf("entries that ran: got %q, want %q", got, want)
	}
	if got := events.hookWarnings(); len(got) != 1 || !strings.Contains(got[0], "back") || !strings.HasPrefix(got[0], "hook.failed: ") {
		t.Errorf("warnings: got %q, want one that names the entry", got)
	}
}

// A signal while an entry runs: the entry is cancelled, nothing further
// begins, the operation reports the signal and no failure of the entry,
// and on-failure and finally run with the outcome interrupted.
//
// Spec: HKS-013, HKS-014, CLI-032
func TestDeploy_StoppedDuringAnEntry(t *testing.T) {
	t.Parallel()
	for _, point := range []string{"pre-deploy", "pre-batch", "post-batch", "post-deploy"} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, hooked(point+`: [{name: slow, run: "echo ready; sleep 600"}, {name: later, run: "true"}]`,
				`on-failure: [{name: alert, run: "`+notes("OUTCOME", "EXIT_CODE")+`"}]`, `finally: [{name: clean, run: "`+notes("OUTCOME")+`"}]`))
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			result, h, _ := w.deployHooked(ctx, 1, w.one(), func(_ *Request, h *hookRun) {
				h.during = func(event output.Event) {
					if line, is := event.(output.HookOutput); is && line.Line == "ready" {
						cancel(&stop.EndError{Signal: stop.Interrupt})
					}
				}
			})
			if result.Class != exit.Interrupted || strings.Contains(codes(result), "hook.") || len(result.Errors) != 1 {
				t.Fatalf("result: got the class %d and %q, want 130 with the error of the signal alone", result.Class, codes(result))
			}
			if got, want := h.results(), "slow:cancelled later:not_run alert:succeeded clean:succeeded"; got != want {
				t.Errorf("results: got %q, want %q", got, want)
			}
			if got, want := h.notes(t), []string{"alert|interrupted|130", "clean|interrupted"}; !slices.Equal(got, want) {
				t.Errorf("entries after the signal: got %q, want %q", got, want)
			}
		})
	}
}

// The limits of on-failure and finally: an entry that runs when the limit
// of both is used up is timed out, and the entries after it do not run. A
// signal during on-failure does not keep finally from running. Nothing of
// this changes what the command decided.
//
// Spec: HKS-013, HKS-014
func TestHooks_CloseWithinItsLimits(t *testing.T) {
	t.Parallel()
	text := hooked(`on-failure: [{name: slow, run: "echo ready; sleep 600"}, {name: later, run: "true"}]`, `finally: [{name: clean, run: "`+notes("OUTCOME")+`"}]`)
	ending := Ending{Outcome: output.OutcomeFailed, Class: exit.Failed, FailedAt: "rollout"}
	tests := []struct {
		name    string
		change  func(h *Hooks, cancel context.CancelCauseFunc)
		signal  bool
		results string
		warning string
	}{
		{
			name:    "limit_of_both",
			change:  func(h *Hooks, _ context.CancelCauseFunc) { h.closing = hook.KillDelay() + 500*time.Millisecond },
			results: "slow:timed_out later:not_run clean:not_run", warning: "hook.timed_out",
		},
		{
			name: "limit_of_an_entry_after_a_signal",
			change: func(h *Hooks, cancel context.CancelCauseFunc) {
				h.stoppedEntry = 500 * time.Millisecond
				cancel(&stop.EndError{Signal: stop.Terminate})
			},
			results: "slow:timed_out later:not_run clean:succeeded", warning: "hook.timed_out",
		},
		{name: "signal_during_on_failure", signal: true, results: "slow:cancelled later:not_run clean:succeeded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, text)
			events := &recorder{}
			h := w.hookRun(w.effective, "deploy", 1, events, nil)
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			if tt.change != nil {
				tt.change(h.hooks, cancel)
			}
			if tt.signal {
				h.during = func(event output.Event) {
					if _, is := event.(output.HookOutput); is {
						cancel(&stop.EndError{Signal: stop.Interrupt})
					}
				}
			}
			h.hooks.Close(ctx, ending)
			if got := h.results(); got != tt.results {
				t.Errorf("results: got %q, want %q", got, tt.results)
			}
			warnings := events.hookWarnings()
			if (tt.warning == "") != (len(warnings) == 0) || (tt.warning != "" && !strings.HasPrefix(warnings[0], tt.warning)) {
				t.Errorf("warnings: got %q, want the code %q", warnings, tt.warning)
			}
			if reported := events.errorsOf(); len(reported) != 0 {
				t.Errorf("errors: got %v, want none", reported)
			}
		})
	}
}

// Neither on-failure nor finally runs when a confirmation was declined,
// and on-failure does not run after an outcome that is a success.
//
// Spec: HKS-013
func TestHooks_CloseByOutcome(t *testing.T) {
	t.Parallel()
	w := newWorld(t, hooked(`on-failure: [{name: alert, run: "true"}]`, `finally: [{name: clean, run: "true"}]`))
	for outcome, want := range map[output.Outcome]string{
		output.OutcomeSucceeded: "clean:succeeded",
		output.OutcomeUnchanged: "clean:succeeded",
		output.OutcomeDeclined:  "",
		output.OutcomeRefused:   "alert:succeeded clean:succeeded",
	} {
		h := w.hookRun(w.effective, "deploy", 1, &recorder{}, nil)
		h.hooks.Close(t.Context(), Ending{Outcome: outcome})
		if got := h.results(); got != want {
			t.Errorf("results after the outcome %s: got %q, want %q", outcome, got, want)
		}
	}
	// A command without hook entries has nothing to close.
	(*Hooks)(nil).Close(t.Context(), Ending{})
}

// hookSecrets resolves the secrets of a test and keeps what was asked.
type hookSecrets struct {
	values map[string]string
	asked  [][]string
	// silent makes a resolution last until its context ends, as a source
	// does that never answers.
	silent bool
}

func (s *hookSecrets) Resolve(ctx context.Context, names []string) []*exit.StructuredError {
	if s.silent {
		<-ctx.Done()
	}
	s.asked = append(s.asked, slices.Clone(names))
	var failures []*exit.StructuredError
	for _, name := range names {
		if _, known := s.values[name]; !known {
			failures = append(failures, &exit.StructuredError{Class: exit.Failed, Code: exit.SecretSourceMissing, Message: "the secret " + name + " could not be resolved"})
		}
	}
	return failures
}

func (s *hookSecrets) Value(name string) (engine.Secret, bool) { return s.value(name) }

// value returns the value of a secret for an entry.
func (s *hookSecrets) value(name string) (secret.Value, bool) {
	value, known := s.values[name]
	return secret.New([]byte(value)), known
}

// The secrets of the entries up to post-deploy are resolved in the
// preflight phase, in one call; those of on-failure and finally only when
// these hook points are about to run. A secret that cannot be resolved
// then is a warning that names the entry.
//
// Spec: HKS-008, HKS-013, SCT-013
func TestDeploy_SecretsOfTheEntries(t *testing.T) {
	t.Parallel()
	text := strings.Replace(hooked(
		`pre-deploy: [{name: first, run: "printf %s \"$early\" | wc -c >>notes", secrets: [early]}]`,
		`on-failure: [{name: alert, run: "true", secrets: [late]}]`,
		`finally: [{name: clean, run: "true"}]`), "services:\n", "secrets:\n  early: {environment: EARLY}\n  late: {environment: LATE}\nservices:\n", 1)

	w := newWorld(t, text)
	secrets := &hookSecrets{values: map[string]string{"early": "value-of-early"}}
	run := func(number int) (Result, *hookRun, *recorder) {
		events := &recorder{}
		request := w.request(number, w.one(), w.direct(), events)
		h := w.hookRun(w.effective, "deploy", number, events, secrets)
		request.Hooks, request.Secrets = h.hooks, secrets
		result := Deploy(t.Context(), request)
		h.hooks.Close(t.Context(), result.Ending())
		return result, h, events
	}
	result, h, _ := run(1)
	if result.Class != exit.Success || fmt.Sprint(secrets.asked) != "[[early]]" {
		t.Fatalf("result: got the class %d with %q and the resolved secrets %v, want 0 and the secret of pre-deploy alone", result.Class, codes(result), secrets.asked)
	}
	if got := h.notes(t); len(got) != 1 || strings.TrimSpace(got[0]) != "14" {
		t.Errorf("length of the secret in the entry: got %q, want 14", got)
	}

	// A value that cannot be an environment variable is refused before the
	// entry runs, and the secret of on-failure is not resolved.
	w = newWorld(t, text)
	secrets = &hookSecrets{values: map[string]string{"early": "one\x00two"}}
	result, h, events := run(1)
	if result.Class == exit.Success || !strings.HasPrefix(codes(result), "secret.not_deliverable/") || outcomes(result) != "web1:not_started web2:not_started web3:not_started" {
		t.Errorf("result: got the class %d with %q and %q, want secret.not_deliverable and no server started", result.Class, codes(result), outcomes(result))
	}
	if got, want := h.results(), "alert:failed clean:succeeded"; got != want {
		t.Errorf("results: got %q, want %q", got, want)
	}
	if got := events.hookWarnings(); len(got) != 1 || !strings.Contains(got[0], "alert") || !strings.Contains(got[0], "the secret late could not be resolved") {
		t.Errorf("warnings: got %q, want one that names the entry and the secret", got)
	}
}

// A secret source that never answers is ended at the limit of on-failure
// and finally, and the entries of both do not run (cases HKS-013-4 and
// HKS-014-3).
//
// Spec: HKS-013, HKS-014
func TestHooks_CloseWithASecretThatIsNeverResolved(t *testing.T) {
	t.Parallel()
	text := strings.Replace(hooked(`on-failure: [{name: alert, run: "true", secrets: [late]}]`, `finally: [{name: clean, run: "true"}]`),
		"services:\n", "secrets:\n  late: {environment: LATE}\nservices:\n", 1)
	w := newWorld(t, text)
	for _, name := range []string{"after_a_failure", "after_a_signal"} {
		t.Run(name, func(t *testing.T) {
			events := &recorder{}
			h := w.hookRun(w.effective, "deploy", 1, events, &hookSecrets{silent: true})
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			h.hooks.closing = hook.KillDelay() + 200*time.Millisecond
			if name == "after_a_signal" {
				h.hooks.closing, h.hooks.stopped = closingLimit, h.hooks.closing
				cancel(&stop.EndError{Signal: stop.Interrupt})
			}
			h.hooks.Close(ctx, Ending{Outcome: output.OutcomeFailed, Class: exit.Failed})
			if got, want := h.results(), "alert:not_run clean:not_run"; got != want {
				t.Errorf("results: got %q, want %q", got, want)
			}
			if got := events.hookWarnings(); len(got) != 2 || !strings.HasPrefix(got[0], "hook.timed_out: ") {
				t.Errorf("warnings: got %q, want one for each hook point that did not run", got)
			}
		})
	}
}

// A pre-batch entry that fails before the first batch ends the command
// with exit class 5 when the prepare phase created a stateful service
// before: the servers are then not as they were.
//
// Spec: HKS-012, CLI-029
func TestDeploy_FailingEntryAfterAStatefulServiceWasCreated(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, shopStateful+"hooks:\n  pre-batch: [{name: broken, run: \"exit 1\"}]\n")
	run := w.attempt(t.Context(), 1, versioned(versionOne), plain(), func(request *Request, reach fleet) {
		withDatabase(taggedOne)(request, reach)
		request.Hooks = w.hookRun(w.effective, "deploy", 1, request.Events, nil).hooks
	})
	if run.result.Class != exit.Partial || codes(run.result) != "hook.failed/5" || databaseResult(run.result) != "create:done" {
		t.Errorf("result: got the class %d, %q and db %q, want 5 with the error of the entry and db created", run.result.Class, codes(run.result), databaseResult(run.result))
	}
}

// A second operation that starts while a hook entry runs has its own
// operation identifier and shares no lock with the operation of the
// entry: at pre-switch it is refused and names that operation as the
// holder, and at post-deploy, where no lock is held, it takes the lock in
// the normal way.
//
// Spec: STA-014, HKS-012
func TestDeploy_OperationFromAnEntry(t *testing.T) {
	t.Parallel()
	w := newWorld(t, hooked(`pre-switch: [{name: migrate, run: "echo nested"}]`, `post-deploy: [{name: notify, run: "echo nested"}]`))
	nested := map[string]Result{}
	result, h, _ := w.deployHooked(t.Context(), 1, w.one(), func(_ *Request, h *hookRun) {
		h.during = func(event output.Event) {
			line, is := event.(output.HookOutput)
			if !is || line.Line != "nested" {
				return
			}
			events := &recorder{}
			request := w.request(2+len(nested), w.one(), w.direct(), events)
			request.Hooks = w.hookRun(w.effective, "deploy", 2+len(nested), events, nil).hooks
			nested[line.Entry] = Deploy(t.Context(), request)
		}
	})
	if result.Class != exit.Success || h.results() != "migrate:succeeded notify:succeeded" {
		t.Fatalf("result: got the class %d with %q and %q, want 0 and both entries succeeded", result.Class, codes(result), h.results())
	}
	inner := nested["migrate"]
	if inner.Class != exit.Refused || !strings.HasPrefix(codes(inner), "lock.held/4") {
		t.Errorf("operation during pre-switch: got the class %d with %q, want 4 with lock.held", inner.Class, codes(inner))
	}
	for _, refusal := range inner.Errors {
		if text := refusal.Message + " " + refusal.Cause; !strings.Contains(text, operationOf(1)) {
			t.Errorf("operation during pre-switch: got %q, want it to name the operation %s as the holder", text, operationOf(1))
		}
	}
	if after := nested["notify"]; after.Class != exit.Success || after.Outcome != output.OutcomeUnchanged {
		t.Errorf("operation during post-deploy: got the class %d, the outcome %s and %q, want an unchanged deployment", after.Class, after.Outcome, codes(after))
	}
}

// A declared secret that no consumer refers to is not resolved, so that
// its command does not run, and the entry of post-deploy runs once (case
// SEC-011-1).
//
// Spec: SEC-011, SCT-010, SCT-012
func TestDeploy_UnusedSecretIsNotResolved(t *testing.T) {
	t.Parallel()
	w := newWorld(t, strings.Replace(hooked(`post-deploy: [{name: notify, run: "echo ran >>notes", secrets: [used]}]`),
		"services:\n", "secrets:\n  used: {environment: USED}\n  unused: {command: \"exit 1\"}\nservices:\n", 1))
	events, secrets := &recorder{}, &hookSecrets{values: map[string]string{"used": "value"}}
	request := w.request(1, w.one(), w.direct(), events)
	h := w.hookRun(w.effective, "deploy", 1, events, secrets)
	request.Hooks, request.Secrets = h.hooks, secrets
	result := Deploy(t.Context(), request)
	h.hooks.Close(t.Context(), result.Ending())
	if result.Class != exit.Success || fmt.Sprint(secrets.asked) != "[[used]]" {
		t.Errorf("result: got the class %d with %q and the resolved secrets %v, want 0 and the secret of the entry alone", result.Class, codes(result), secrets.asked)
	}
	if got := h.notes(t); !slices.Equal(got, []string{"ran"}) {
		t.Errorf("entry of post-deploy: got %q, want one run", got)
	}
}
