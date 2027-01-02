package operation

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
)

// webOnly is shop without the service worker and without batches, and
// shopDisabled is the same with the service worker disabled.
const webOnly = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
  web2: {host: 203.0.113.12, user: deploy}
  web3: {host: 203.0.113.13, user: deploy}
services:
  web:
    servers: [web1, web2, web3]
    command: [bin/web]
`

const shopDisabled = webOnly + `  worker:
    servers: [web1, web2, web3]
    command: [bin/worker]
    enabled: false
`

// configured returns the effective configuration and the inventory of a
// configuration text.
func configured(t *testing.T, text string) (*config.Effective, *inventory.Inventory) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte(text), 0o600); err != nil {
		t.Fatalf("write the configuration: %v", err)
	}
	cfg, err := config.Load(context.Background(), config.Options{Dir: dir, ToolVersion: toolVersion})
	if err != nil {
		t.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	effective, err := cfg.Resolve(config.DefaultEnvironment, nil)
	if err != nil {
		t.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	inv, err := inventory.New(effective)
	if err != nil {
		t.Fatalf("inventory.New: got error %v, want an inventory", err)
	}
	return effective, inv
}

// removalWorld returns a world whose servers hold the first release of
// the tests.
func removalWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, shop)
	w.seed(0, w.one())
	return w
}

// shopLabels returns the labels of a container of the project of the
// tests, with further labels as pairs.
func shopLabels(pairs ...string) map[string]string {
	labels := map[string]string{deploy.LabelProject: "shop", deploy.LabelEnvironment: config.DefaultEnvironment}
	for i := 0; i+1 < len(pairs); i += 2 {
		labels[pairs[i]] = pairs[i+1]
	}
	return labels
}

// container creates a container on a server and starts it when running
// is set.
func (w *world) container(server string, spec engine.ContainerSpec, running bool) string {
	w.tb.Helper()
	ctx := w.tb.Context()
	if spec.Image == "" {
		spec.Image = imageOne
	}
	id, err := w.servers[server].ContainerCreate(ctx, spec)
	if err != nil {
		w.tb.Fatalf("ContainerCreate(%s): got %v, want no error", spec.Name, err)
	}
	if running {
		if err := w.servers[server].ContainerStart(ctx, id); err != nil {
			w.tb.Fatalf("ContainerStart(%s): got %v, want no error", spec.Name, err)
		}
	}
	return id
}

// stateLeft describes in one line what the state directory of a server
// holds of the project shop: every file and directory below the
// directories of its locks and of its state, in ascending order, with the
// content of a file that is not empty.
func (w *world) stateLeft(server string) string {
	w.tb.Helper()
	root := w.servers[server].Files().Root()
	var found []string
	for _, top := range []string{"locks/shop", "projects/shop"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			relative, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			if entry.IsDir() && relative != "projects/shop" {
				return nil
			}
			item := filepath.ToSlash(relative)
			if !entry.IsDir() {
				content, err := os.ReadFile(path) //nolint:gosec // a file of the state directory of the test
				if err != nil {
					return err
				}
				if len(content) > 0 {
					item += "=" + strconv.Quote(string(content))
				}
			}
			found = append(found, item)
			return nil
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			w.tb.Fatalf("list %s of %s: got %v, want no error", top, server, err)
		}
	}
	slices.Sort(found)
	return strings.Join(found, " ")
}

// stateOf returns the state of a container of a server, or the empty
// text for one that does not exist.
func (w *world) stateOf(server, id string) engine.State {
	w.tb.Helper()
	inspected, err := w.servers[server].ContainerInspect(w.tb.Context(), id)
	if err != nil {
		return ""
	}
	return inspected.State
}

// A removal in the project scope removes, on every targeted server, the
// containers of every application service, their records, the network of
// the project and environment, the images that only its release records
// name, and its state, the release records last. It writes its two
// entries into the audit log of each server and leaves no lock. An image
// that no release record names is not touched.
//
// Case OPR-030-1.
//
// Spec: OPR-030, OPR-031, OPR-033, OPR-035, STA-006, STA-025, CLI-014
func TestRemove_ProjectScope(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.deployed()
	result, events := w.removeOnce(1, nil)
	if got, want := outcomes(result.Result), "web1:succeeded web2:succeeded web3:succeeded"; got != want || result.Class != exit.Success || result.Outcome != output.OutcomeSucceeded {
		t.Fatalf("removal: got %q with the exit class %d, the outcome %s and %v, want %q, 0 and succeeded", got, result.Class, result.Outcome, events.errorsOf(), want)
	}
	for _, name := range w.names {
		if got := w.holds(name); got != "image:two" {
			t.Errorf("what %s holds after the removal: got %q, want only the image that no release record names", name, got)
		}
		if got, want := w.entries(name, 1), "start end:succeeded:0"; got != want {
			t.Errorf("audit entries of %s: got %q, want %q", name, got, want)
		}
		if got, want := objects(result.Done[name]), "container:worker state:worker container:web state:web network image state directory"; got != want || len(result.Remaining[name]) != 0 {
			t.Errorf("objects of %s: got %q deleted and %q remaining, want %q and none", name, got, objects(result.Remaining[name]), want)
		}
		// Of the state of the project and environment only the directory
		// of the lock files stays, with the two empty lock files: the
		// release of the lock wrote no holder file (STA-006).
		if got := w.stateLeft(name); got != "locks/shop/default/lock locks/shop/default/step.lock projects/shop" {
			t.Errorf("state of the project on %s after the removal: got %q, want the two lock files and the directory of the project alone", name, got)
		}
	}
	if got, want := events.phases(), "lock:done preflight:done rollout:done finalise:done"; got != want {
		t.Errorf("phases: got %q, want %q", got, want)
	}
	// With --yes the impact is printed and carried out without a question
	// (case OPR-033-3).
	if len(events.questions) != 1 || !events.questions[0].Preset || !strings.Contains(strings.Join(events.questions[0].Impact, "\n"), "the service web stops") {
		t.Errorf("confirmation: got %+v, want the impact with the answer given in advance", events.questions)
	}
	if got, want := events.questions[0].Question, "Remove this from the project shop, environment default, on 3 servers?"; got != want {
		t.Errorf("question: got %q, want %q", got, want)
	}

	// The same command again finds nothing to remove (case OPR-030-3): it
	// takes no lock and writes no audit entry.
	again, events := w.removeOnce(2, nil)
	if got, want := outcomes(again.Result), "web1:unchanged web2:unchanged web3:unchanged"; got != want || again.Class != exit.Success || again.Outcome != output.OutcomeUnchanged {
		t.Errorf("second removal: got %q with the exit class %d and the outcome %s, want %q, 0 and unchanged", got, again.Class, again.Outcome, want)
	}
	if got := w.entries(web1, 2); got != "" || events.phases() != "" || len(events.questions) != 0 {
		t.Errorf("second removal: got the audit entries %q, the phases %q and %d questions, want none", got, events.phases(), len(events.questions))
	}
	// The plan kept the directory of the lock files, and not the
	// directory of the state.
	planned, _ := result.Removal.Server(web1)
	if text := strings.Join(planned.Lines(), "\n"); !strings.Contains(text, "directory locks/shop/default (directory of the lock files, with its two empty lock files): no command deletes the files of a lock") ||
		!strings.Contains(text, "    directory projects/shop/default (directory of the state") {
		t.Errorf("plan of %s: got %q, want the directory of the state removed and the directory of the lock files kept", web1, text)
	}

	// A deployment after the removal takes the lock as on a server where
	// the project never was: its session creates the directory of the
	// state and writes its holder file, and its release empties it.
	deployed, events := w.deployOnce(3, w.two())
	if deployed.Class != exit.Success {
		t.Fatalf("deployment after the removal: got the exit class %d with %v, want 0", deployed.Class, events.errorsOf())
	}
	if got := strings.Fields(w.stateLeft(web1)); !slices.Contains(got, "projects/shop/default/holder") {
		t.Errorf("state of the project on %s after the deployment: got %q, want an empty holder file", web1, got)
	}
}

// A removal in the service scope removes the containers and the record
// of the named service and nothing else: the other service still runs,
// and the network, the images and the release records are unchanged.
//
// Case OPR-030-2.
//
// Spec: OPR-030, OPR-031, OPR-035
func TestRemove_ServiceScope(t *testing.T) {
	t.Parallel()
	w := removalWorld(t)
	before := w.holds(web1)
	result, events := w.removeOnce(1, func(request *RemoveRequest) { request.Services = []string{worker} })
	if got, want := outcomes(result.Result), "web1:succeeded web2:succeeded web3:succeeded"; got != want || result.Class != exit.Success {
		t.Fatalf("removal: got %q with the exit class %d and %v, want %q and 0", got, result.Class, events.errorsOf(), want)
	}
	want := strings.NewReplacer(" file:services/worker.json", "", " worker:one:running", "").Replace(before)
	for _, name := range w.names {
		if got := w.holds(name); got != want {
			t.Errorf("what %s holds after the removal:\n got %q\nwant %q", name, got, want)
		}
	}
	if !result.Removal.ServiceScope || len(result.Removal.Services) != 1 || result.Removal.Services[0].Name != worker {
		t.Errorf("plan: got the scope %+v, want the service scope with worker", result.Removal.Services)
	}
}

// With --dry-run the command computes the plan, asks no question, takes
// no lock, writes no audit entry and changes nothing.
//
// Cases OPR-032-1 and OPR-032-3.
//
// Spec: OPR-032, OPR-034
func TestRemove_DryRun(t *testing.T) {
	t.Parallel()
	w := removalWorld(t)
	if _, err := w.servers[web1].VolumeCreate(t.Context(), engine.VolumeSpec{Name: "shop-default-uploads", Labels: shopLabels()}); err != nil {
		t.Fatalf("VolumeCreate: got %v, want no error", err)
	}
	before := w.holds(web1)
	result, events := w.removeOnce(1, func(request *RemoveRequest) { request.DryRun, request.Yes = true, false })
	if result.Class != exit.Success || !result.DryRun || result.Removal == nil || len(events.questions) != 0 || events.phases() != "" {
		t.Fatalf("dry run: got the exit class %d, %d questions and the phases %q with %v, want 0 and a plan without a question and without a lock", result.Class, len(events.questions), events.phases(), events.errorsOf())
	}
	if got := w.holds(web1); got != before || w.entries(web1, 1) != "" {
		t.Errorf("what %s holds after the dry run: got %q and the audit entries %q, want %q and none", web1, got, w.entries(web1, 1), before)
	}
	text := result.Removal.Text()
	for _, part := range []string{
		"container shop-default-web-", "network shop-default-default", "image " + imageOne, "(release record)",
		"volume shop-default-uploads: volume; removed by starshift volume remove", "the service web stops",
	} {
		if !strings.Contains(text, part) {
			t.Errorf("plan: got %q, want %q in it", text, part)
		}
	}
	if len(result.Done) != 0 || len(result.Remaining) != 0 {
		t.Errorf("dry run: got %v deleted and %v remaining, want neither", result.Done, result.Remaining)
	}
}

// Without a confirmation nothing is changed: without a terminal and
// without --yes the command names --yes, and an answer other than y or
// yes declines. Both end with exit class 4 before a lock is taken. The
// answer y confirms.
//
// Cases OPR-033-1 and OPR-033-2.
//
// Spec: OPR-033, CLI-014
func TestRemove_Confirmation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		interactive bool
		answer      string
		class       exit.Class
		outcome     output.Outcome
		code        exit.Code
	}{
		{name: "no_terminal", class: exit.Refused, outcome: output.OutcomeRefused, code: exit.ConfirmationRequired},
		{name: "declined", interactive: true, answer: "n\n", class: exit.Refused, outcome: output.OutcomeDeclined, code: exit.ConfirmationDeclined},
		{name: "empty_answer", interactive: true, answer: "\n", class: exit.Refused, outcome: output.OutcomeDeclined, code: exit.ConfirmationDeclined},
		{name: "confirmed", interactive: true, answer: "YES\n", class: exit.Success, outcome: output.OutcomeSucceeded},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			w := removalWorld(t)
			before := w.holds(web1)
			events := &recorder{interactive: test.interactive}
			request := w.removeRequest(1, w.direct(), events)
			request.Yes, request.Answers = false, strings.NewReader(test.answer)
			result := Remove(t.Context(), request)
			w.consistentRemoval(result)
			code := exit.Code("")
			if len(result.Errors) > 0 {
				code = result.Errors[0].Code
			}
			if result.Class != test.class || result.Outcome != test.outcome || code != test.code {
				t.Fatalf("removal: got the exit class %d, the outcome %s and the code %q, want %d, %s and %q", result.Class, result.Outcome, code, test.class, test.outcome, test.code)
			}
			if len(events.questions) != 1 || events.questions[0].Preset {
				t.Errorf("confirmation: got %+v, want one question that is not answered in advance", events.questions)
			}
			if test.class == exit.Success {
				if got := w.holds(web1); got != "image:two" {
					t.Errorf("what %s holds after the confirmed removal: got %q, want only the image that no record names", web1, got)
				}
				return
			}
			if got := w.holds(web1); got != before || events.phases() != "" {
				t.Errorf("after the removal that was not confirmed: got %q and the phases %q, want %q and no lock", got, events.phases(), before)
			}
			if test.code == exit.ConfirmationRequired && !strings.Contains(result.Errors[0].Next[0].Action, "--yes") {
				t.Errorf("error: got the next action %q, want one that names --yes", result.Errors[0].Next[0].Action)
			}
		})
	}
}

// meanwhile is a reporter that changes a server while the question of a
// confirmation waits: between the plan that is shown and the lock.
type meanwhile struct {
	*recorder
	during func()
}

func (m *meanwhile) Confirm(ctx context.Context, c output.Confirmation, stdin io.Reader) (output.Answer, error) {
	m.during()
	return m.recorder.Confirm(ctx, c, stdin)
}

// The plan is computed again under the lock. When it would delete an
// object that the confirmed plan did not contain, the command releases
// its locks, changes nothing and reports the difference with exit class
// 4. With --yes the plan of the lock is carried out.
//
// Cases OPR-032-2 and OPR-032-4.
//
// Spec: OPR-032, CLI-014
func TestRemove_PlanThatGrewAfterTheConfirmation(t *testing.T) {
	t.Parallel()
	for _, yes := range []bool{false, true} {
		name := "confirmed_by_an_answer"
		if yes {
			name = "confirmed_in_advance"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := removalWorld(t)
			before := w.holds(web2)
			var leftover string
			events := &meanwhile{recorder: &recorder{interactive: true}, during: func() {
				// A deployment that died meanwhile left a new container of
				// web on web2.
				leftover = w.container(web2, engine.ContainerSpec{
					Name:   "shop-default-web-" + releaseTwo + "-late",
					Labels: shopLabels(deploy.LabelService, web, deploy.LabelRelease, releaseTwo, deploy.LabelOperation, operationOf(7)),
				}, true)
			}}
			request := w.removeRequest(1, w.direct(), events)
			request.Yes, request.Answers = yes, strings.NewReader("y\n")
			result := Remove(t.Context(), request)
			w.consistentRemoval(result)
			w.locksFree(t.Context())
			if yes {
				if result.Class != exit.Success || w.stateOf(web2, leftover) != "" || w.holds(web2) != "image:two" {
					t.Errorf("removal with --yes: got the exit class %d with %s and %q on %s, want 0 and the leftover removed with the rest", result.Class, codes(result.Result), w.holds(web2), web2)
				}
				return
			}
			if got, want := codes(result.Result), "plan.not_confirmed/4"; got != want || result.Class != exit.Refused {
				t.Fatalf("removal: got %q with the exit class %d, want %q and 4", got, result.Class, want)
			}
			if !strings.Contains(result.Errors[0].Message, "shop-default-web-"+releaseTwo+"-late (web, leftover) on "+web2) {
				t.Errorf("error: got %q, want the leftover of %s as the difference", result.Errors[0].Message, web2)
			}
			if w.stateOf(web2, leftover) != engine.StateRunning || w.holds(web1) != before {
				t.Errorf("after the refusal: got the leftover in the state %q and %q on %s, want it running and nothing removed", w.stateOf(web2, leftover), w.holds(web1), web1)
			}
			if got, want := w.entries(web2, 1), "start end:not_started:4:plan.not_confirmed"; got != want {
				t.Errorf("audit entries of %s: got %q, want %q", web2, got, want)
			}
		})
	}
}

// A targeted server that cannot be reached, and a lock that another
// operation holds, refuse the removal on every server with exit class 4.
// The other servers can be removed from by naming them with --servers.
//
// Cases OPR-035-1 and OPR-035-2.
//
// Spec: OPR-035, OPR-027, STA-009
func TestRemove_ServerThatCannotBeTaken(t *testing.T) {
	t.Parallel()
	t.Run("unreachable", func(t *testing.T) {
		t.Parallel()
		w := removalWorld(t)
		before := w.holds(web1)
		down := func(request *RemoveRequest) {
			reach := w.direct()
			reach.down[web3] = context.DeadlineExceeded
			request.Reach = reach
		}
		result, _ := w.removeOnce(1, down)
		if got, want := codes(result.Result), "server.unreachable/4@web3"; got != want || result.Class != exit.Refused || outcomes(result.Result) != "web1:not_started web2:not_started web3:not_started" {
			t.Fatalf("removal: got %q with the exit class %d and %q, want %q, 4 and no server started", got, result.Class, outcomes(result.Result), want)
		}
		if got := w.holds(web1); got != before {
			t.Errorf("what %s holds: got %q, want %q", web1, got, before)
		}
		if next := result.Errors[0].Next; !strings.Contains(next[len(next)-1].Action, "limit the removal to the other servers with --servers") {
			t.Errorf("error: got the next actions %+v, want one that names --servers", next)
		}
		// The other servers are named.
		events := &recorder{}
		request := w.removeRequest(2, w.direct(), events)
		down(&request)
		request.Servers = w.inventory.Servers[:2]
		limited := Remove(t.Context(), request)
		if got, want := outcomes(limited.Result), "web1:succeeded web2:succeeded"; got != want || limited.Class != exit.Success {
			t.Fatalf("removal from the other servers: got %q with the exit class %d and %v, want %q and 0", got, limited.Class, events.errorsOf(), want)
		}
		if w.holds(web1) != "image:two" || w.holds(web3) != before {
			t.Errorf("after the removal from the other servers: got %q on %s and %q on %s, want the project gone from the first and whole on the second", w.holds(web1), web1, w.holds(web3), web3)
		}
	})
	t.Run("lock_held", func(t *testing.T) {
		t.Parallel()
		w := removalWorld(t)
		before := w.holds(web1)
		w.busy = map[string]bool{web2: true}
		hold := w.servers[web2].Files().Hold(t, w.namespace.Lock(), operationOf(9))
		result, _ := w.removeOnce(1, nil)
		if got, want := codes(result.Result), "lock.held/4@web2"; got != want || result.Class != exit.Refused {
			t.Fatalf("removal: got %q with the exit class %d, want %q and 4", got, result.Class, want)
		}
		if got := w.holds(web1); got != before || w.entries(web1, 1) != "" {
			t.Errorf("what %s holds: got %q and the audit entries %q, want %q and none", web1, got, w.entries(web1, 1), before)
		}
		if err := hold.Release(); err != nil {
			t.Fatalf("release the lock of the other operation: got %v, want no error", err)
		}
		w.busy = nil
	})
}

// refusing is the engine of a server that refuses to remove a network
// while refuse is set.
type refusing struct {
	engine.Engine
	refuse bool
}

func (r *refusing) NetworkRemove(ctx context.Context, id string) error {
	if r.refuse {
		return &engine.ResponseError{Status: 500, Message: "the network cannot be removed now"}
	}
	return r.Engine.NetworkRemove(ctx, id)
}

// When a step fails on a server, the command stops, does not start the
// next server, reports what was removed and what remains, and ends with
// exit class 5. The same command again observes what is left and
// completes the removal.
//
// Cases OPR-035-3 and OPR-035-4.
//
// Spec: OPR-035, OPR-029, STA-025
func TestRemove_StepThatFails(t *testing.T) {
	t.Parallel()
	w := removalWorld(t)
	before := w.holds(web2)
	reach := w.direct()
	faulty := &refusing{Engine: w.servers[web1], refuse: true}
	link := reach.links[web1]
	link.Engine = faulty
	reach.links[web1] = link
	result, _ := w.removeOnce(1, func(request *RemoveRequest) { request.Reach = reach })
	if got, want := outcomes(result.Result), "web1:partial web2:not_started web3:not_started"; got != want || result.Class != exit.Partial {
		t.Fatalf("removal: got %q with the exit class %d and %s, want %q and 5", got, result.Class, codes(result.Result), want)
	}
	if got, want := codes(result.Result), "remove.step_failed/5@web1"; got != want {
		t.Errorf("errors: got %q, want %q", got, want)
	}
	if got, want := objects(result.Done[web1]), "container:worker state:worker container:web state:web"; got != want {
		t.Errorf("deleted on %s: got %q, want %q", web1, got, want)
	}
	if got, want := objects(result.Remaining[web1]), "network image state directory"; got != want {
		t.Errorf("remaining on %s: got %q, want %q", web1, got, want)
	}
	if got := w.holds(web2); got != before {
		t.Errorf("what %s holds: got %q, want it untouched: %q", web2, got, before)
	}
	if got, want := w.entries(web1, 1), "start end:partial:5:remove.step_failed"; got != want {
		t.Errorf("audit entries of %s: got %q, want %q", web1, got, want)
	}
	if got, want := w.entries(web2, 1), "start end:not_started:5:remove.step_failed"; got != want {
		t.Errorf("audit entries of %s: got %q, want %q", web2, got, want)
	}

	// The cause is fixed, and the same command completes the removal.
	faulty.refuse = false
	again, events := w.removeOnce(2, func(request *RemoveRequest) { request.Reach = reach })
	if got, want := outcomes(again.Result), "web1:succeeded web2:succeeded web3:succeeded"; got != want || again.Class != exit.Success {
		t.Fatalf("second removal: got %q with the exit class %d and %v, want %q and 0", got, again.Class, events.errorsOf(), want)
	}
	for _, name := range w.names {
		if got := w.holds(name); got != "image:two" {
			t.Errorf("what %s holds after the second removal: got %q, want only the image that no record names", name, got)
		}
	}
}

// What a removal never deletes: everything of another project, a
// container that has the naming scheme without the labels, a volume, an
// image that a container of another project uses, and a network to which
// a container outside the scope is attached. The plan lists each as kept
// with its reason.
//
// Cases OPR-030-4, OPR-031-1, OPR-031-2, OPR-031-3 and OPR-034-4 as far as
// one server shows them.
//
// Spec: OPR-030, OPR-031, OPR-034, OPR-039, DAT-039, SEC-023
func TestRemove_WhatStays(t *testing.T) {
	t.Parallel()
	w := removalWorld(t)
	ctx := t.Context()
	server := w.servers[web1]
	networks, err := server.NetworkList(ctx, shopLabels())
	if err != nil || len(networks) != 1 {
		t.Fatalf("network of the project: got %v and %v, want one", networks, err)
	}
	other := map[string]string{deploy.LabelProject: "other", deploy.LabelEnvironment: config.DefaultEnvironment, deploy.LabelService: "api"}
	otherNetwork, err := server.NetworkCreate(ctx, engine.NetworkSpec{Name: "other-default-default", Labels: other})
	if err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	for _, name := range []string{"other-default-data", "shop-default-uploads"} {
		labels := other
		if strings.HasPrefix(name, "shop") {
			labels = shopLabels()
		}
		if _, err := server.VolumeCreate(ctx, engine.VolumeSpec{Name: name, Labels: labels}); err != nil {
			t.Fatalf("VolumeCreate(%s): got %v, want no error", name, err)
		}
	}
	// A container of another project uses the image of the release and is
	// attached to the network of the project of the tests by hand.
	api := w.container(web1, engine.ContainerSpec{Name: "other-default-api", Labels: other, Networks: []engine.Attachment{{Network: "other-default-default", NetworkID: otherNetwork}, {Network: networks[0].Name, NetworkID: networks[0].ID}}}, true)
	debug := w.container(web1, engine.ContainerSpec{Name: "shop-default-web-debug"}, true)
	record := state.Service{Format: state.Format, Service: "api", Wanted: state.WantedRunning, Release: releaseOne, Operation: operationOf(0)}
	content, err := record.Encode()
	if err != nil {
		t.Fatalf("encode the record of the other project: got %v, want no error", err)
	}
	const otherFile = "projects/other/default/services/api.json"
	server.Files().WriteFile(t, otherFile, content)

	result, events := w.removeOnce(1, nil)
	if got, want := outcomes(result.Result), "web1:succeeded web2:succeeded web3:succeeded"; got != want || result.Class != exit.Success {
		t.Fatalf("removal: got %q with the exit class %d and %v, want %q and 0", got, result.Class, events.errorsOf(), want)
	}
	if got, want := w.holds(web1), "image:one image:two network:shop-default-default"; got != want {
		t.Errorf("what %s holds of the project after the removal: got %q, want %q", web1, got, want)
	}
	if w.stateOf(web1, api) != engine.StateRunning || w.stateOf(web1, debug) != engine.StateRunning {
		t.Errorf("containers that are not in scope: got the states %q and %q, want both running", w.stateOf(web1, api), w.stateOf(web1, debug))
	}
	for _, name := range []string{"other-default-data", "shop-default-uploads"} {
		if _, err := server.VolumeInspect(ctx, name); err != nil {
			t.Errorf("volume %s after the removal: got %v, want the volume", name, err)
		}
	}
	if left, err := server.NetworkList(ctx, other); err != nil || len(left) != 1 {
		t.Errorf("network of the other project: got %v and %v, want it", left, err)
	}
	if _, err := server.Files().ReadFile(ctx, otherFile); err != nil {
		t.Errorf("record of the other project: got %v, want the file", err)
	}
	planned, _ := result.Removal.Server(web1)
	kept := strings.Join(planned.Lines(), "\n")
	for _, part := range []string{
		"container shop-default-web-debug (container without the labels of the project and environment): not managed by starshift",
		"volume shop-default-uploads: volume; removed by starshift volume remove",
		"network shop-default-default: the container other-default-api is attached to it",
		"image " + imageOne + ": image in use by the container other-default-api",
	} {
		if !strings.Contains(kept, part) {
			t.Errorf("plan of %s: got %q, want %q in it", web1, kept, part)
		}
	}
	if strings.Contains(kept, "other-default-data") {
		t.Errorf("plan of %s: got the volume of the other project in %q, want nothing of another project", web1, kept)
	}
}

// A volume that carries the labels of the project and environment and that
// the configuration declares as external by its Docker name is kept as an
// external volume, and no command is named that deletes it.
//
// Case OPR-034-9.
//
// Spec: DAT-023, OPR-034
func TestRemove_ExternalVolumeWithLabels(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop+"    volumes:\n      - jobs:/jobs\n      - {source: "+pgdataVolume+", target: /data, external: true}\n")
	w.volume(web1, jobsVolume, createdBy(7))
	w.volume(web1, pgdataVolume, createdBy(7))
	result, _ := w.removeOnce(1, func(request *RemoveRequest) { request.DryRun = true })
	planned, _ := result.Removal.Server(web1)
	var kept []string
	for _, line := range planned.Lines() {
		if strings.Contains(line, "volume "+jobsVolume) || strings.Contains(line, pgdataVolume) {
			kept = append(kept, strings.TrimSpace(line))
		}
	}
	got := strings.Join(kept, "\n")
	if len(kept) != 2 || !strings.Contains(got, jobsVolume+": volume; removed by starshift volume remove") || !strings.HasSuffix(got, pgdataVolume+": external volume") {
		t.Errorf("plan of %s: got the volumes\n%s\nwant jobs with its command, and pgdata once, as external and without a command", web1, got)
	}
}

// Task containers are cleared with the scope: one that has exited, and
// one that runs, which gets its stop signal first. A log tail that the
// removal keeps of a container goes with the state.
//
// Spec: OPR-030, OPR-035, SVC-026
func TestRemove_TaskContainers(t *testing.T) {
	t.Parallel()
	w := removalWorld(t)
	labels := shopLabels(deploy.LabelService, web, deploy.LabelTask, "report", deploy.LabelRun, "0123456789ab")
	running := w.container(web1, engine.ContainerSpec{Name: "shop-default-web-task-0123456789ab", Labels: labels, RestartPolicy: engine.RestartNo}, true)
	created := w.container(web1, engine.ContainerSpec{Name: "shop-default-web-task-ba9876543210", Labels: shopLabels(deploy.LabelService, web, deploy.LabelTask, "-", deploy.LabelRun, "ba9876543210")}, false)
	result, events := w.removeOnce(1, nil)
	if result.Class != exit.Success {
		t.Fatalf("removal: got the exit class %d with %v, want 0", result.Class, events.errorsOf())
	}
	if w.stateOf(web1, running) != "" || w.stateOf(web1, created) != "" || w.holds(web1) != "image:two" {
		t.Errorf("after the removal: got the task containers in the states %q and %q and %q on %s, want nothing of the project", w.stateOf(web1, running), w.stateOf(web1, created), w.holds(web1), web1)
	}
	if got := objects(result.Done[web1]); strings.Count(got, "container:web") != 3 {
		t.Errorf("deleted on %s: got %q, want the container of web and its two task containers", web1, got)
	}
}

// A name that --services gives can be that of a service which is no
// longer declared, or which is disabled, and which a record on a targeted
// server names: the plan marks it. A name that neither the configuration
// nor a record knows is a usage error, reported after the servers were
// read, and nothing is removed.
//
// Cases OPR-030-6 and CLI-007 as far as remove shows them.
//
// Spec: OPR-030, CLI-007
func TestRemove_NamesOfTheRecords(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		configuration string
		services      []string
		class         exit.Class
		code          string
		mark          string
	}{
		{name: "not_declared", configuration: webOnly, services: []string{worker}, mark: "not in the configuration"},
		{name: "disabled", configuration: shopDisabled, services: []string{worker}, mark: "disabled in the configuration"},
		{name: "unknown", configuration: webOnly, services: []string{"nosuch"}, class: exit.Usage, code: "usage.unknown_target/2"},
		{name: "all_selects_the_enabled_services", configuration: webOnly, services: []string{"all"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			w := removalWorld(t)
			before := w.holds(web1)
			effective, inv := configured(t, test.configuration)
			result, _ := w.removeOnce(1, func(request *RemoveRequest) {
				request.Effective, request.Inventory, request.Services = effective, inv, test.services
			})
			if got := codes(result.Result); got != test.code || result.Class != test.class {
				t.Fatalf("removal: got %q with the exit class %d, want %q and %d", got, result.Class, test.code, test.class)
			}
			switch {
			case test.class != exit.Success:
				if got := w.holds(web1); got != before {
					t.Errorf("what %s holds after the usage error: got %q, want %q", web1, got, before)
				}
			case test.mark != "":
				if got := w.holds(web1); strings.Contains(got, "worker") || !strings.Contains(got, "web:one:running") {
					t.Errorf("what %s holds: got %q, want worker removed and web running", web1, got)
				}
				if text := result.Removal.Text(); !strings.Contains(text, "worker ("+test.mark+")") || !strings.Contains(text, "current container, "+test.mark) {
					t.Errorf("plan: got %q, want worker marked as %q", text, test.mark)
				}
			default:
				// The word all selects the enabled services of the
				// configuration: the recorded service worker stays.
				if got := w.holds(web1); !strings.Contains(got, "worker:one:running") || strings.Contains(got, "web:one") {
					t.Errorf("what %s holds: got %q, want web removed and worker running", web1, got)
				}
			}
		})
	}
}

// statefulRecord writes the record of a stateful service db with a
// running container on web1, as a later version of starshift leaves
// it.
func (w *world) statefulRecord() string {
	w.tb.Helper()
	id := w.container(web1, engine.ContainerSpec{Name: "shop-default-db", Labels: shopLabels(deploy.LabelService, "db")}, true)
	record := state.Stateful{
		Format: state.Format, Service: "db", Wanted: state.WantedRunning,
		Current:   state.Definition{Image: imageOne, DefinitionHash: "1:" + strings.Repeat("0", 64), Operation: operationOf(0), Operator: operator, Time: time.Date(2026, time.December, 29, 14, 0, 0, 0, time.UTC)},
		Container: &state.Container{ID: id, Name: "shop-default-db"},
	}
	content, err := record.Encode()
	if err != nil {
		w.tb.Fatalf("encode the record of the stateful service: got %v, want no error", err)
	}
	file, err := w.namespace.StatefulFile("db")
	if err != nil {
		w.tb.Fatalf("StatefulFile: got %v, want no error", err)
	}
	w.servers[web1].Files().WriteFile(w.tb, file, content)
	return id
}

// A removal in the project scope leaves a stateful service that the
// command does not name: its container and its record stay, and with
// them the network, the release records and the images, and the result
// says that the project and environment are still present on the server.
// The word all with --services does not select the service, and --stateful
// with the name of an application service is a usage error, whether the
// configuration or a record states what the service is.
//
// Cases OPR-034-1, OPR-030-8, OPR-030-11 and DAT-039-4.
//
// Spec: OPR-030, OPR-034, STA-006, DAT-039
func TestRemove_StatefulService(t *testing.T) {
	t.Parallel()
	t.Run("not_named", func(t *testing.T) {
		t.Parallel()
		w := removalWorld(t)
		db := w.statefulRecord()
		result, events := w.removeOnce(1, nil)
		if result.Class != exit.Success {
			t.Fatalf("removal: got the exit class %d with %v, want 0", result.Class, events.errorsOf())
		}
		want := "db::running file:releases/1-" + releaseOne + ".json file:stateful/db.json image:one image:two network:shop-default-default"
		if got := w.holds(web1); got != want || w.stateOf(web1, db) != engine.StateRunning {
			t.Errorf("what %s holds:\n got %q\nwant %q", web1, got, want)
		}
		if got := w.holds(web2); got != "image:two" {
			t.Errorf("what %s holds, which has no stateful service: got %q, want only the image that no record names", web2, got)
		}
		planned, _ := result.Removal.Server(web1)
		if !planned.Present || !strings.Contains(strings.Join(planned.Lines(), "\n"), "service db (stateful service with its container, its record and its networks): stateful service not named; removed by starshift remove --stateful db") {
			t.Errorf("plan of %s: got %q, want the stateful service as kept and the project as still present", web1, planned.Lines())
		}
		if detail := result.Servers[0].Detail; !strings.Contains(detail, "still present") {
			t.Errorf("detail of %s: got %q, want the statement that the project and environment are still present", web1, detail)
		}
	})
	t.Run("all_services", func(t *testing.T) {
		t.Parallel()
		w := removalWorld(t)
		db := w.statefulRecord()
		result, events := w.removeOnce(1, func(request *RemoveRequest) { request.Services = []string{"all"} })
		if got := w.holds(web1); result.Class != exit.Success || w.stateOf(web1, db) != engine.StateRunning || !strings.Contains(got, "file:stateful/db.json") || strings.Contains(got, web+":") {
			t.Errorf("removal of all services: got the exit class %d with %v and %q, want web removed and db running with its record", result.Class, events.errorsOf(), got)
		}
	})
	for name, configuration := range map[string]string{"application_service": shop, "application_service_not_declared": webOnly} {
		t.Run(name+"_named_with_stateful", func(t *testing.T) {
			t.Parallel()
			w := removalWorld(t)
			before := w.holds(web1)
			effective, inv := configured(t, configuration)
			result, _ := w.removeOnce(1, func(request *RemoveRequest) {
				request.Effective, request.Inventory, request.Stateful = effective, inv, []string{worker}
			})
			if got, want := codes(result.Result), "usage.invalid_value/2"; got != want || result.Class != exit.Usage || w.holds(web1) != before {
				t.Errorf("removal: got %q with the exit class %d, want %q and 2 with nothing removed", got, result.Class, want)
			}
		})
	}
}

// While a hook entry of the project and environment has an unknown
// outcome on a server, the removal is refused on every server with exit
// class 4, and the error names the entry and both forms of recover.
// Routes are withdrawn by a part that this version does not hold: a
// service whose release record names routes refuses the removal.
//
// Case OPR-030-7.
//
// Spec: OPR-030, HKS-015
func TestRemove_Refusals(t *testing.T) {
	t.Parallel()
	t.Run("hook_entry_with_unknown_outcome", func(t *testing.T) {
		t.Parallel()
		w := removalWorld(t)
		before := w.holds(web2)
		gate := state.Gate{Format: state.Format, Subject: releaseOne, Servers: []string{web1}, Entries: []state.GateEntry{
			{Name: "migrate", Where: web1, State: state.EntryStarted, Operation: operationOf(0), Time: time.Date(2026, time.December, 29, 14, 0, 0, 0, time.UTC)},
		}}
		content, err := gate.Encode()
		if err != nil {
			t.Fatalf("encode the gate: got %v, want no error", err)
		}
		file, err := w.namespace.ReleaseGateFile(releaseOne)
		if err != nil {
			t.Fatalf("ReleaseGateFile: got %v, want no error", err)
		}
		w.servers[web1].Files().WriteFile(t, file, content)
		result, _ := w.removeOnce(1, nil)
		if got, want := codes(result.Result), "hook.outcome_unknown/4@web1"; got != want || result.Class != exit.Refused {
			t.Fatalf("removal: got %q with the exit class %d, want %q and 4", got, result.Class, want)
		}
		failure := result.Errors[0]
		if !strings.Contains(failure.Cause, "the pre-switch entry migrate") || failure.Next[0].Command != "starshift recover --hooks completed" || failure.Next[1].Command != "starshift recover --hooks rerun" {
			t.Errorf("error: got the cause %q and the next actions %+v, want the entry and both forms of recover", failure.Cause, failure.Next)
		}
		if got := w.holds(web2); got != before {
			t.Errorf("what %s holds after the refusal: got %q, want %q", web2, got, before)
		}
	})
	t.Run("routes", func(t *testing.T) {
		t.Parallel()
		w := removalWorld(t)
		before := w.holds(web1)
		file, err := w.namespace.ReleaseFile(1, releaseOne)
		if err != nil {
			t.Fatalf("ReleaseFile: got %v, want no error", err)
		}
		data, err := w.servers[web1].Files().ReadFile(t.Context(), file)
		if err != nil {
			t.Fatalf("read the release record: got %v, want no error", err)
		}
		record, err := state.DecodeRelease(file, data)
		if err != nil {
			t.Fatalf("decode the release record: got %v, want no error", err)
		}
		routed := record.Services[web]
		routed.Routes = []byte(`[{"host":"example.com"}]`)
		record.Services[web] = routed
		content, err := record.Encode()
		if err != nil {
			t.Fatalf("encode the release record: got %v, want no error", err)
		}
		w.servers[web1].Files().WriteFile(t, file, content)
		result, _ := w.removeOnce(1, nil)
		if got, want := codes(result.Result), "remove.not_built/4"; got != want || !strings.Contains(result.Errors[0].Cause, "the service web on "+web1+" has routes") {
			t.Fatalf("removal: got %q with the cause %q, want %q for the routes of web", got, result.Errors[0].Cause, want)
		}
		if got := w.holds(web1); got != before {
			t.Errorf("what %s holds after the refusal: got %q, want %q", web1, got, before)
		}
		// A removal of the other service alone does not concern the routes.
		scoped, events := w.removeOnce(2, func(request *RemoveRequest) { request.Services = []string{worker} })
		if scoped.Class != exit.Success {
			t.Errorf("removal of worker alone: got the exit class %d with %v, want 0", scoped.Class, events.errorsOf())
		}
	})
}

// A plan that deletes nothing ends the command with exit class 0: it asks
// no question, also without --yes and without a terminal, takes no lock
// and writes no audit entry.
//
// Cases OPR-030-3 and OPR-032-5.
//
// Spec: OPR-030, OPR-032, OPR-033
func TestRemove_NothingToRemove(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	events := &recorder{}
	request := w.removeRequest(1, w.direct(), events)
	request.Yes = false
	result := Remove(t.Context(), request)
	w.consistentRemoval(result)
	if got, want := outcomes(result.Result), "web1:unchanged web2:unchanged web3:unchanged"; got != want || result.Class != exit.Success || result.Outcome != output.OutcomeUnchanged {
		t.Fatalf("removal: got %q with the exit class %d and the outcome %s, want %q, 0 and unchanged", got, result.Class, result.Outcome, want)
	}
	if len(events.questions) != 0 || events.phases() != "" || w.entries(web1, 1) != "" {
		t.Errorf("removal of nothing: got %d questions, the phases %q and the audit entries %q, want none", len(events.questions), events.phases(), w.entries(web1, 1))
	}
	if result.Removal == nil || !result.Removal.Empty() || !strings.Contains(strings.Join(result.Lines(), "\n"), "nothing to remove") {
		t.Errorf("result: got the lines %q, want a plan that removes nothing and says so", result.Lines())
	}
}

// On a server without the containerd image store a removal deletes no
// image: the plan lists each image of the release records as kept with
// that reason, and everything else is removed.
//
// Case OPR-031-4.
//
// Spec: OPR-031
func TestRemove_ServerWithoutTheContainerdImageStore(t *testing.T) {
	t.Parallel()
	w := newWorldOf(t, shop, shape{options: func(string) model.Options { return model.Options{ClassicImageStore: true} }})
	w.seed(0, w.one())
	result, events := w.removeOnce(1, nil)
	if result.Class != exit.Success {
		t.Fatalf("removal: got the exit class %d with %v, want 0", result.Class, events.errorsOf())
	}
	if got, want := w.holds(web1), "image:one image:two"; got != want {
		t.Errorf("what %s holds after the removal: got %q, want %q", web1, got, want)
	}
	planned, _ := result.Removal.Server(web1)
	if text := strings.Join(planned.Lines(), "\n"); !strings.Contains(text, "image "+imageOne+": the engine does not report the containerd image store, and no image is deleted there") {
		t.Errorf("plan of %s: got %q, want the image as kept because of the image store", web1, text)
	}
}

// An interruption of a removal on the first server: a signal ends the
// command with the class of the signal and begins nothing further, a lost
// connection and a lost lock leave the server unknown where it was
// changed, and a server that does not answer before the lock refuses the
// command with nothing changed. In every case no further server is
// started, no lock stays held, and the same command again completes the
// removal.
//
// Spec: OPR-035, OPR-027, STA-011, STA-012, CLI-032
func TestRemove_Interrupted(t *testing.T) {
	t.Parallel()
	before := len(strings.Fields(removalBefore + " " + removalEntry + " " + removalObserve))
	tests := []struct {
		name         string
		interruption fault.Interruption
		outcomes     string
		class        exit.Class
		errors       string
		audit        string
	}{
		{
			name: "signal_after_a_container_was_removed", interruption: at(fault.Signal, web1, before+8),
			outcomes: "web1:partial web2:not_started web3:not_started", class: exit.Interrupted, errors: "interrupted.signal/130",
			audit: "start end:partial:130:interrupted.signal",
		},
		{
			name: "connection_lost_at_the_removal_of_the_network", interruption: at(fault.LostAfter, web1, before+19),
			outcomes: "web1:unknown web2:not_started web3:not_started", class: exit.Partial, errors: "server.lost/5@web1",
			audit: "start",
		},
		{
			name: "lock_lost_after_a_service_was_recorded_as_removed", interruption: at(fault.LockLost, web1, before+3),
			outcomes: "web1:unknown web2:not_started web3:not_started", class: exit.Partial, errors: "lock.lost/5@web1",
			// The audit log has a lock of its own: the end entry is
			// appended also without the lock of the project.
			audit: "start end:unknown:5:lock.lost",
		},
		{
			name: "connection_lost_before_the_lock", interruption: at(fault.LostBefore, web1, 4),
			outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Refused, errors: "server.lost/4@web1",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			w := removalWorld(t)
			whole := w.holds(web2)
			result, _ := w.removeThrough(t.Context(), 1, test.interruption, nil)
			if got := outcomes(result.Result); got != test.outcomes || result.Class != test.class {
				t.Errorf("removal: got %q with the exit class %d, want %q and %d", got, result.Class, test.outcomes, test.class)
			}
			if got := codes(result.Result); got != test.errors {
				t.Errorf("errors: got %q, want %q", got, test.errors)
			}
			if got := w.entries(web1, 1); got != test.audit {
				t.Errorf("audit entries of %s: got %q, want %q", web1, got, test.audit)
			}
			if got := w.holds(web2); got != whole {
				t.Errorf("what %s holds after the interrupted removal: got %q, want it untouched: %q", web2, got, whole)
			}
			again, events := w.removeOnce(2, nil)
			if got, want := outcomes(again.Result), "web1:succeeded web2:succeeded web3:succeeded"; got != want || again.Class != exit.Success {
				t.Fatalf("second removal: got %q with the exit class %d and %v, want %q and 0", got, again.Class, events.errorsOf(), want)
			}
			for _, name := range w.names {
				if got := w.holds(name); got != "image:two" {
					t.Errorf("what %s holds after the second removal: got %q, want only the image that no record names", name, got)
				}
			}
		})
	}
}

// A removal, a clean-up, or a recovery of hook entries, that is complete on
// every targeted server and whose end entry cannot be appended to the audit log of one ends with the
// exit class 6, and the error says that nothing is to be repeated (case
// STA-025-11).
//
// Spec: STA-024, STA-025, CLI-029, OPR-035, OPR-036
func TestRemoveAndPrune_EndEntryNotAppended(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, result Result, complete string) {
		t.Helper()
		if got, want := codes(result), "audit.end_failed/6@web1"; got != want || result.Class != exit.LiveWithFailures || result.Outcome != output.OutcomeLiveWithFailures {
			t.Fatalf("result: got %q with the exit class %d and the outcome %q, want %q, 6 and live_with_failures", got, result.Class, result.Outcome, want)
		}
		if failure := result.Errors[0]; !strings.Contains(failure.Observed, complete) || !strings.Contains(failure.Next[0].Action, "nothing is to be repeated") {
			t.Errorf("error: got %+v, want it to state %q and that nothing is to be repeated", failure, complete)
		}
	}
	// broken returns the events of a run. When the finalise phase begins,
	// a directory takes the place of the audit log of web1.
	broken := func(w *world) Reporter {
		return &atFinalise{recorder: &recorder{}, do: func() {
			log := filepath.Join(w.servers[web1].Files().Root(), state.AuditFile)
			if err := os.Remove(log); err != nil {
				t.Errorf("remove the audit log: got %v, want no error", err)
			}
			if err := os.Mkdir(log, 0o750); err != nil {
				t.Errorf("create a directory in the place of the audit log: got %v, want no error", err)
			}
		}}
	}
	t.Run("remove", func(t *testing.T) {
		t.Parallel()
		w := removalWorld(t)
		result, _ := w.removeOnce(1, func(request *RemoveRequest) { request.Events = broken(w) })
		check(t, result.Result, "the removal is complete on every targeted server")
	})
	t.Run("prune", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, shop)
		w.seedPast(8)
		result, _ := w.pruneOnce(1, func(request *PruneRequest, _ fleet) { request.Events = broken(w) })
		check(t, result.Result, "the clean-up is complete on every targeted server")
	})
	t.Run("recover", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, migrating())
		w.putGate(web1, "migrate:started:1")
		result := w.recover(t.Context(), 2, audit.HooksCompleted, func(request *RecoverRequest) { request.Events = broken(w) })
		check(t, result.Result, "the outcome of every hook entry is recorded on every targeted server")
	})
}

// atFinalise records the events of a run, and does something when the
// finalise phase begins.
type atFinalise struct {
	*recorder
	do func()
}

func (a *atFinalise) Emit(e output.Event) {
	if begun, is := e.(output.PhaseStarted); is && begun.Phase == output.PhaseFinalise {
		a.do()
	}
	a.recorder.Emit(e)
}

// A lock that was not released in an orderly way gives a complete removal
// the exit class 6, and is a warning after a removal that did not succeed.
//
// Spec: STA-011, CLI-029
func TestRemove_LockNotReleased(t *testing.T) {
	t.Parallel()
	failure := &lock.ReleaseError{Server: web2, Cause: io.ErrUnexpectedEOF}
	for _, class := range []exit.Class{exit.Success, exit.Partial} {
		events := &recorder{}
		d := &deployment{remove: &RemoveRequest{}, request: Request{Events: events}}
		d.notReleased(web2, failure, class)
		if class != exit.Success {
			if len(d.errors) != 0 || !events.warned(warningLockRelease, web2) {
				t.Errorf("after the exit class %d: got the errors %v, want a warning alone", class, d.errors)
			}
			continue
		}
		if len(d.errors) != 1 || d.errors[0].Class != exit.LiveWithFailures || d.errors[0].Code != exit.LockReleaseFailed || !strings.Contains(d.errors[0].Observed, "the removal is complete on every targeted server") {
			t.Errorf("after a complete removal: got %v, want one error lock.release_failed of the class 6 that says so", d.errors)
		}
	}
}
