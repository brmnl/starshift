package operation

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
)

// twice deploys the first and then the second release of the tests on a
// world, each with the given secrets, and fails the test unless both
// succeed.
func (w *world) twice(t *testing.T, held Secrets) {
	t.Helper()
	for index, release := range []planner.Release{w.one(), w.two()} {
		attempt := w.attempt(t.Context(), index+1, release, plain(), func(request *Request, _ fleet) { request.Secrets = held })
		if attempt.result.Class != exit.Success {
			t.Fatalf("deployment of the version %s: got the class %d with %s, want 0", release.Version, attempt.result.Class, codes(attempt.result))
		}
	}
}

// A rollback creates its containers from the stored definitions and
// takes the names of their secrets from the records: the values are
// those that the sources return at the time of the rollback, so a
// secret that was rotated since reaches the restored containers with its
// new value. The secrets are resolved once, in the preflight phase.
//
// Cases REL-040-2 and REL-038-1 as far as servers without routes show
// them.
//
// Spec: SCT-026, SCT-013, REL-039, REL-040, REL-038
func TestRollback_DeliversTheSecretsOfTheRecord(t *testing.T) {
	t.Parallel()
	const first, rotated = "the-first-value-of-the-secret", "the-rotated-value-of-the-secret"
	w := newWorld(t, shopSecret)
	w.twice(t, &vault{values: map[string]string{"token": first}})
	for _, name := range w.names {
		if got, _ := w.environmentOf(t, name, web, "TOKEN"); got != first {
			t.Fatalf("variable TOKEN of web on %s before the rollback: got %q, want the first value", name, got)
		}
	}

	held := &vault{values: map[string]string{"token": rotated}}
	run := w.rollback(t.Context(), 3, "", plain(), func(request *RollbackRequest) {
		request.Secrets = held
		// The command gives no image: the operation reads what the servers
		// hold.
		request.Plan.Images = nil
	})
	if run.result.Class != exit.Success || word(run.result.Release) != "one" || outcomes(run.result) != "web1:succeeded web2:succeeded" {
		t.Fatalf("rollback: got the class %d, the release %q and %q with %s, want 0 and both servers back on the first release", run.result.Class, run.result.Release, outcomes(run.result), codes(run.result))
	}
	if len(held.asked) != 1 || !slices.Equal(held.asked[0], []string{"token"}) {
		t.Errorf("secrets that were resolved: got %v, want the one secret of the recorded definitions, once", held.asked)
	}
	for _, name := range w.names {
		if got, set := w.environmentOf(t, name, web, "TOKEN"); !set || got != rotated {
			t.Errorf("variable TOKEN of web on %s: got %q (%t), want the value of the time of the rollback", name, got, set)
		}
		if got := w.records(name); got != rolledBack {
			t.Errorf("records of %s: got %q, want %q", name, got, rolledBack)
		}
	}
	if _, set := w.environmentOf(t, web1, worker, "TOKEN"); set {
		t.Errorf("variable TOKEN of worker on %s: got it set, want a service whose record names no secret without it", web1)
	}
	// The plan names the secret and states its check; no event, no error
	// and no record holds a value.
	plans := run.events.plansOf()
	if len(plans) != 1 || !strings.Contains(plans[0], "pending: the configuration declares token") || !strings.Contains(plans[0], "passed: the engine, the account, the fixed scripts and the state directory") || !strings.Contains(plans[0], "passed: the server holds every image") {
		t.Errorf("plans: got %q, want one plan that states the checks of the secrets, of the servers and of the images", plans)
	}
	if text := fmt.Sprintf("%+v %+v", run.events.events, run.result.Errors); strings.Contains(text, first) || strings.Contains(text, rotated) {
		t.Errorf("events of the rollback: got a value of the secret in them, want it nowhere")
	}
}

// A record is data of a server. A secret that a record names is
// delivered only where the configuration on the operator machine gives
// it to the same service on the same server: every other record refuses
// the rollback before a secret is resolved and before a service is
// touched. A secret that cannot be resolved refuses it as well.
//
// Spec: SCT-026, SCT-013, REL-039
func TestRollback_SecretThatIsNotDelivered(t *testing.T) {
	t.Parallel()
	// notGiven declares the secret and gives it to worker in the place of
	// web; notDeclared does not declare it.
	notGiven := strings.Replace(strings.Replace(shopSecret, "      TOKEN: {secret: token}\n", "", 1), "    command: [bin/worker]\n", "    command: [bin/worker]\n    environment:\n      TOKEN: {secret: token}\n", 1)
	notDeclared := strings.Replace(strings.Replace(shopSecret, "      TOKEN: {secret: token}\n", "", 1), "  token: {environment: SHOP_TOKEN}\n", "", 1)
	const value = "a-value-of-the-test"
	tests := []struct {
		name string
		text string
		// resolves states that the source of the secret returns a value.
		resolves bool
		errors   string
		asked    int
	}{
		{name: "given_to_another_service", text: notGiven, resolves: true, errors: "secret.not_given/4@web1 secret.not_given/4@web2"},
		{name: "not_declared", text: notDeclared, resolves: true, errors: "rollback.secret_not_declared/4@web1 rollback.secret_not_declared/4@web2"},
		{name: "not_resolved", text: shopSecret, errors: "secret.source_missing/4", asked: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shopSecret)
			w.twice(t, &vault{values: map[string]string{"token": "the-first-value-of-the-secret"}})
			before := map[string]string{}
			for _, name := range w.names {
				before[name] = w.identities(name) + " | " + w.records(name)
			}
			effective, inv := w.configured(tt.text)
			held := &vault{}
			if tt.resolves {
				held.values = map[string]string{"token": value}
			}
			run := w.rollback(t.Context(), 3, "", plain(), func(request *RollbackRequest) {
				request.Plan.Effective, request.Plan.Inventory = effective, inv
				request.Secrets = held
			})
			if run.result.Class != exit.Refused || run.result.Outcome != output.OutcomeRefused || run.result.StateAfter != output.AfterUnchanged || codes(run.result) != tt.errors {
				t.Fatalf("rollback: got the class %d, the outcome %s and %q, want 4, refused and %q", run.result.Class, run.result.Outcome, codes(run.result), tt.errors)
			}
			if len(held.asked) != tt.asked {
				t.Errorf("secrets that were resolved: got %v, want %d requests", held.asked, tt.asked)
			}
			for _, failure := range run.result.Errors {
				if !strings.Contains(failure.Message, "token") || failure.Scope.Phase != string(output.PhasePreflight) {
					t.Errorf("error: got %+v, want the name of the secret in the preflight phase", failure)
				}
			}
			for _, name := range w.names {
				if got := w.identities(name) + " | " + w.records(name); got != before[name] {
					t.Errorf("%s after the refusal:\n got %q\nwant nothing changed, %q", name, got, before[name])
				}
			}
		})
	}
}

// An image of the record that a server no longer holds is pulled by its
// digest in the preflight phase, and the rollback proceeds: the plan
// states the check as pending for that server. An image that a server
// does not hold and cannot pull refuses the rollback with exit class 4
// before a service on any server is touched.
//
// Cases REL-039-1, REL-039-2 and REL-039-5.
//
// Spec: REL-039, IMG-042, REL-029
func TestRollback_ImageThatAServerDoesNotHold(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		published bool
		class     exit.Class
		errors    string
	}{
		{name: "registry_holds_it", published: true, class: exit.Success},
		{name: "registry_does_not_hold_it", class: exit.Refused, errors: "image.pull_failed/4@web2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := seeded(t, shop)
			// The image of the first release was deleted from web2 by hand.
			if err := w.servers[web2].ImageRemove(t.Context(), imageOne); err != nil {
				t.Fatalf("ImageRemove: got %v, want no error", err)
			}
			if tt.published {
				w.servers[web2].Publish(model.Image{Process: healthy(), StartPeriod: true}, imageOne)
			}
			before := map[string]string{}
			for _, name := range w.names {
				before[name] = w.identities(name) + " | " + w.records(name)
			}
			run := w.rollback(t.Context(), 1, releaseOne, plain(), func(request *RollbackRequest) { request.Plan.Images = nil })
			if run.result.Class != tt.class || codes(run.result) != tt.errors {
				t.Fatalf("rollback: got the class %d and %q, want %d and %q", run.result.Class, codes(run.result), tt.class, tt.errors)
			}
			plans := run.events.plansOf()
			if len(plans) != 1 || !strings.Contains(plans[0], "web1, web3: passed: the server holds every image") || !strings.Contains(plans[0], "web2: pending: the server does not hold "+imageOne) {
				t.Errorf("plans: got %q, want the check of the images passed on web1 and web3 and pending on web2", plans)
			}
			pulled := strings.Contains(run.boundaries(web2), "ImagePull")
			if !pulled || strings.Contains(run.boundaries(web1), "ImagePull") {
				t.Errorf("pulls: got one on web2: %t, and the boundaries of web1 %q, want web2 alone to pull", pulled, run.boundaries(web1))
			}
			if tt.class == exit.Success {
				for _, name := range w.names {
					if got := w.records(name); got != rolledBack {
						t.Errorf("records of %s: got %q, want %q", name, got, rolledBack)
					}
				}
				return
			}
			failure := run.result.Errors[0]
			if !strings.Contains(failure.Message, imageOne) || failure.Scope.Phase != string(output.PhasePreflight) || !strings.Contains(failure.Observed, "no service was touched") {
				t.Errorf("error: got %+v, want the image, the preflight phase and that no service was touched", failure)
			}
			for _, name := range w.names {
				if got := w.identities(name) + " | " + w.records(name); got != before[name] {
					t.Errorf("%s after the refusal:\n got %q\nwant nothing changed, %q", name, got, before[name])
				}
			}
		})
	}
}

// The readiness check of a restored container follows from what its
// image declares on the server, which no record holds: an image with a
// health check that has no start period gives the container a start
// period equal to its readiness timeout, with a start interval of one
// second, as in a deployment.
//
// Spec: SVC-015, SVC-018, REL-040
func TestRollback_ReadinessCheckOfTheImage(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	for _, name := range w.names {
		for _, image := range []string{imageOne, imageTwo} {
			if err := w.servers[name].ImageRemove(t.Context(), image); err != nil {
				t.Fatalf("ImageRemove: got %v, want no error", err)
			}
			// The health check of these images has no start period.
			w.servers[name].AddImage(model.Image{Process: healthy()}, image)
		}
	}
	w.seed(0, w.one())
	w.seed(90, w.two())
	run := w.rollback(t.Context(), 1, "", plain(), func(request *RollbackRequest) { request.Plan.Images = nil })
	if run.result.Class != exit.Success {
		t.Fatalf("rollback: got the class %d with %s, want 0", run.result.Class, codes(run.result))
	}
	for _, name := range w.names {
		listed, err := w.servers[name].ContainerList(t.Context(), map[string]string{deploy.LabelService: web})
		if err != nil || len(listed) != 1 {
			t.Fatalf("container of web on %s: got %d and %v, want one", name, len(listed), err)
		}
		inspected, err := w.servers[name].ContainerInspect(t.Context(), listed[0].ID)
		if err != nil {
			t.Fatalf("ContainerInspect: got %v, want no error", err)
		}
		if got := inspected.HealthCheck; got.Disable || got.StartPeriod != 30*time.Second || got.StartInterval != time.Second {
			t.Errorf("health check of the restored container of web on %s: got %+v, want the check of the image with a start period of 30s and a start interval of 1s", name, got)
		}
	}
}

// A signal that arrives while a rollback reads the records of a server
// and looks its images up ends the rollback as a signal does: with the
// exit class of the signal and one error that states it, and with nothing
// changed on any server. The reads that were sent are completed, and no
// server counts as one that could not be observed.
//
// Spec: REL-033, REL-038, CLI-032
func TestRollback_SignalWhileItReadsTheServers(t *testing.T) {
	t.Parallel()
	// The boundaries of a server under the lock, before the comparison of
	// its services: the list of the records, the two records and the
	// lookup of the image.
	for boundary := 6; boundary <= 9; boundary++ {
		t.Run(fmt.Sprint(boundary), func(t *testing.T) {
			t.Parallel()
			w := seeded(t, shop)
			before := map[string]string{}
			for _, name := range w.names {
				before[name] = w.identities(name) + " | " + w.records(name)
			}
			run := w.rollback(t.Context(), 1, "", at(fault.Signal, web1, boundary), func(request *RollbackRequest) { request.Plan.Images = nil })
			if run.result.Class != exit.Interrupted || codes(run.result) != "interrupted.signal/130" || run.result.StateAfter != output.AfterUnchanged {
				t.Fatalf("rollback with a signal at the boundary %d of %s (%s): got the class %d, %q and the state %s, want 130, interrupted.signal and unchanged",
					boundary, web1, strings.Fields(run.boundaries(web1))[boundary-1], run.result.Class, codes(run.result), run.result.StateAfter)
			}
			for _, name := range w.names {
				if got := w.identities(name) + " | " + w.records(name); got != before[name] {
					t.Errorf("%s after the signal:\n got %q\nwant nothing changed, %q", name, got, before[name])
				}
			}
		})
	}
}
