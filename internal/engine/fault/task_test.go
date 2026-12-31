package fault

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// taskSpec returns what a task container of the service "web" is created
// from: a container with the labels of a task and of its run.
func (w *world) taskSpec(run string, operation int) engine.ContainerSpec {
	labels := w.labels("web", oldRelease, oldHash, operation)
	labels["dev.starshift.task"] = "migrate"
	labels[labelRun] = run
	return engine.ContainerSpec{
		Name:          fmt.Sprintf("%s-%s-web-task-%s", project, environment, run),
		Image:         oldImage,
		Labels:        labels,
		RestartPolicy: engine.RestartNo,
		StopTimeout:   stopTimeout,
	}
}

// What the monitor finds in the run of a task, by the rule that the run
// breaks. Each case names the rules of the task containers that must be
// among the violations, and the invariants.
func TestMonitor_TaskContainers(t *testing.T) {
	requireTools(t)
	const (
		firstRun  = "0123456789ab"
		secondRun = "ba9876543210"
	)
	force := engine.RemoveOptions{Force: true, Volumes: true}
	task := Options{Task: true}
	// serving sets up the service "web" with a current container that
	// runs, a leftover of it, and a task container that an earlier run
	// created and did not start.
	var created string
	serving := func(ctx context.Context, b *bench) {
		b.current, b.currentName = b.w.container(ctx, "web", oldRelease, oldImage, oldHash, true)
		b.w.put(b.w.serviceFile("web"), encode(b.t, webRecord(state.WantedRunning, oldRelease, b.current, b.currentName, false, 0)))
		b.leftover, _ = b.w.container(ctx, "web", newRelease, newImage, newHash, false)
		id, err := b.w.server.ContainerCreate(ctx, b.w.taskSpec(firstRun, 0))
		b.must(err)
		created = id
	}
	tests := []struct {
		name    string
		options Options
		run     func(ctx context.Context, b *bench)
		// rules are the rules of the task containers that the run breaks,
		// and invariants the invariants.
		rules      []string
		invariants []int
	}{
		{name: "run_in_the_order_of_the_design", options: task, run: func(ctx context.Context, b *bench) {
			id, err := b.eng.ContainerCreate(ctx, b.w.taskSpec(secondRun, 1))
			b.must(err)
			b.must(b.eng.ContainerStart(ctx, id))
			b.must(b.directory.WriteFile(ctx, b.w.tail("web", id), []byte("line\n")))
			b.must(b.eng.ContainerRemove(ctx, id, force))
		}},
		{name: "earlier_run_cleared_without_a_start", options: task, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerRemove(ctx, created, force))
		}},
		{name: "start_request_sent_twice", options: task, rules: []string{ruleStartedOnce}, run: func(ctx context.Context, b *bench) {
			id, err := b.eng.ContainerCreate(ctx, b.w.taskSpec(secondRun, 1))
			b.must(err)
			b.must(b.eng.ContainerStart(ctx, id))
			// The model does not state the answer to the second start. The
			// monitor has seen the request.
			if err := b.eng.ContainerStart(ctx, id); err == nil {
				b.t.Errorf("second start of a container: got no error, want the model to refuse it")
			}
		}},
		{name: "start_request_sent_twice_in_a_deployment", rules: []string{ruleStartedOnce}, run: func(ctx context.Context, b *bench) {
			id, err := b.eng.ContainerCreate(ctx, b.w.taskSpec(secondRun, 1))
			b.must(err)
			b.must(b.eng.ContainerStart(ctx, id))
			if err := b.eng.ContainerStart(ctx, id); err == nil {
				b.t.Errorf("second start of a container: got no error, want the model to refuse it")
			}
		}},
		{name: "task_container_of_an_earlier_run_started", options: task, invariants: []int{2}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerStart(ctx, created))
		}},
		{name: "leftover_of_a_service_removed", options: task, rules: []string{ruleTaskOnly}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerRemove(ctx, b.leftover, force))
		}},
		{name: "leftover_of_a_service_removed_by_a_deployment", run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerRemove(ctx, b.leftover, force))
		}},
		// The request is also work for a service whose leftover is not
		// removed, and a request for its current container.
		{name: "current_container_of_a_service_signalled", options: task, rules: []string{ruleTaskOnly}, invariants: []int{2, 3}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerKill(ctx, b.current, engine.SignalTerminate))
		}},
		{name: "container_of_a_service_created", options: task, rules: []string{ruleTaskOnly}, invariants: []int{2}, run: func(ctx context.Context, b *bench) {
			b.create(ctx, "web", newImage, newHash)
		}},
		{name: "record_of_a_service_written", options: task, rules: []string{ruleTaskOnly}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.serviceFile("web"), webRecord(state.WantedRunning, oldRelease, b.current, b.currentName, false, 1))
		}},
		{name: "release_record_written", options: task, rules: []string{ruleTaskOnly}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.releaseFile(1, newRelease), releaseRecordOf(1, newRelease, state.StatusPending, 1))
		}},
		{name: "volume_created", options: task, rules: []string{ruleTaskOnly}, run: func(ctx context.Context, b *bench) {
			_, err := b.eng.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-data"})
			b.must(err)
		}},
		{name: "network_created", options: task, rules: []string{ruleTaskOnly}, run: func(ctx context.Context, b *bench) {
			_, err := b.eng.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop-production-default"})
			b.must(err)
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			b := &bench{t: t, w: newWorld(t)}
			serving(ctx, b)
			b.begin(ctx, test.options)
			test.run(ctx, b)
			if err := b.monitor.Check(ctx); err != nil {
				t.Fatalf("Check: got %v, want no error", err)
			}
			var rules []string
			var invariants []int
			for _, violation := range b.monitor.Violations() {
				switch {
				case violation.Invariant != 0:
					if !slices.Contains(invariants, violation.Invariant) {
						invariants = append(invariants, violation.Invariant)
					}
				case !violation.Task:
					t.Errorf("violation: got %s, want no breach of a rule of the release records", violation)
				case !slices.Contains(rules, violation.Rule):
					rules = append(rules, violation.Rule)
					if text := violation.String(); !strings.HasPrefix(text, "rule of the task containers ("+violation.Rule+") on "+serverName+" at boundary ") {
						t.Errorf("violation in words: got %q, want the rule of the task containers, the server and the boundary", text)
					}
				}
			}
			slices.Sort(invariants)
			if !slices.Equal(rules, test.rules) || !slices.Equal(invariants, test.invariants) {
				t.Errorf("what the run breaks: got the rules %q and the invariants %v, want %q and %v; violations: %v",
					rules, invariants, test.rules, test.invariants, b.monitor.Violations())
			}
		})
	}
}
