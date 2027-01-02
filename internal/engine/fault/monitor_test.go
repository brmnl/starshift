package fault

import (
	"context"
	"slices"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// bench is a world with one run under a monitor: the run of the
// operation 1, which holds the lock.
type bench struct {
	t         *testing.T
	w         *world
	injector  *Injector
	monitor   *Monitor
	eng       engine.Engine
	directory script.Directory

	// current is the container that the record of the service "web"
	// names, and leftover another container of that service.
	current     string
	currentName string
	leftover    string
}

// begin starts the run: the monitor observes the server as the test has
// set it up.
func (b *bench) begin(ctx context.Context, options Options) {
	b.t.Helper()
	b.w.hold(1)
	monitor, err := NewMonitor(ctx, serverName, b.w.server, b.w.server.Files(), options)
	if err != nil {
		b.t.Fatalf("NewMonitor: got %v, want no error", err)
	}
	b.monitor = monitor
	b.injector = NewInjector(Interruption{})
	b.injector.Observe(monitor)
	b.eng = b.injector.Engine(serverName, b.w.server)
	b.directory = b.w.directory(b.injector.Runner(serverName, b.w.server.Runner()), 1)
}

// must fails the test for an error of a step that the case does not
// expect.
func (b *bench) must(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatalf("step of the run: got %v, want no error", err)
	}
}

// create creates a container of a service through the run and returns
// its identifier and its name.
func (b *bench) create(ctx context.Context, name, image, hash string) (id, containerName string) {
	b.t.Helper()
	spec := b.w.spec(name, newRelease, image, hash, 1)
	id, err := b.eng.ContainerCreate(ctx, spec)
	b.must(err)
	return id, spec.Name
}

// write writes a record through the run, with a fixed script.
func (b *bench) write(ctx context.Context, file string, record encoder) {
	b.t.Helper()
	b.must(b.directory.WriteFile(ctx, file, encode(b.t, record)))
}

// web returns the record of the service "web", wanted running, with the
// given container, or with the mark when it names none.
func web(id, name string) state.Service {
	return webRecord(state.WantedRunning, newRelease, id, name, id == "", 1)
}

// What the monitor finds in a run, by the number of the invariant. Each
// case sets up a server, makes the requests of a run, and names the
// invariants that the run breaks.
func TestMonitor(t *testing.T) {
	scripttest.Require(t)
	force := engine.RemoveOptions{Force: true, Volumes: true}
	// running sets up the service "web" with a current container that
	// runs, and wanted sets what its record wants.
	running := func(wanted string) func(context.Context, *bench) {
		return func(ctx context.Context, b *bench) {
			b.current, b.currentName = b.w.container(ctx, "web", oldRelease, oldImage, oldHash, true)
			b.w.put(b.w.serviceFile("web"), encode(b.t, webRecord(wanted, oldRelease, b.current, b.currentName, false, 0)))
		}
	}
	// withLeftover adds a container of the new release that an earlier
	// run created and did not start.
	withLeftover := func(ctx context.Context, b *bench) {
		running(state.WantedRunning)(ctx, b)
		b.leftover, _ = b.w.container(ctx, "web", newRelease, newImage, newHash, false)
	}
	// database sets up the stateful service "db" with a record that
	// authorises the old definition and names no container.
	database := func(_ context.Context, b *bench) {
		b.w.put(b.w.dbFile(), encode(b.t, dbRecord(oldImage, oldHash, "", "")))
	}

	// updating sets up the stateful service "db" with a record that shows
	// an open update: no container, the mark, and the update.
	updating := func(_ context.Context, b *bench) {
		record := dbRecord(oldImage, oldHash, "", "")
		record.Updating = true
		b.w.put(b.w.dbFile(), encode(b.t, record))
	}
	// open returns the record of "db" with an open update.
	open := func(image, hash string) state.Stateful {
		record := dbRecord(image, hash, "", "")
		record.Updating = true
		return record
	}

	// released sets up release records of the starting state, each with
	// its sequence number, its release and its status.
	type recorded struct {
		seq     uint64
		release string
		status  string
	}
	released := func(records ...recorded) func(context.Context, *bench) {
		return func(_ context.Context, b *bench) {
			for _, r := range records {
				b.w.put(b.w.releaseFile(r.seq, r.release), encode(b.t, releaseRecordOf(r.seq, r.release, r.status, 0)))
			}
		}
	}
	// both sets up two parts of a starting state.
	both := func(first, second func(context.Context, *bench)) func(context.Context, *bench) {
		return func(ctx context.Context, b *bench) {
			first(ctx, b)
			second(ctx, b)
		}
	}
	// record writes a release record through the run.
	record := func(ctx context.Context, b *bench, seq uint64, release, status string) {
		b.write(ctx, b.w.releaseFile(seq, release), releaseRecordOf(seq, release, status, 1))
	}
	deployment := Options{Release: true}

	tests := []struct {
		name    string
		setup   func(ctx context.Context, b *bench)
		options Options
		run     func(ctx context.Context, b *bench)
		want    []int
	}{
		// The rules of the release records have the number 0.
		{name: "release_record_written_and_closed", setup: func(context.Context, *bench) {}, run: func(ctx context.Context, b *bench) {
			record(ctx, b, 1, newRelease, state.StatusPending)
			record(ctx, b, 1, newRelease, state.StatusSucceeded)
		}},
		{name: "pending_record_of_another_release_closed_first", setup: released(recorded{1, oldRelease, state.StatusPending}), run: func(ctx context.Context, b *bench) {
			record(ctx, b, 1, oldRelease, state.StatusFailed)
			record(ctx, b, 2, newRelease, state.StatusPending)
		}},
		{name: "second_pending_record", setup: released(recorded{1, oldRelease, state.StatusPending}), want: []int{0}, run: func(ctx context.Context, b *bench) {
			record(ctx, b, 2, newRelease, state.StatusPending)
		}},
		{name: "second_pending_record_closed_at_once", setup: released(recorded{1, oldRelease, state.StatusPending}), want: []int{0}, run: func(ctx context.Context, b *bench) {
			record(ctx, b, 2, newRelease, state.StatusPending)
			record(ctx, b, 2, newRelease, state.StatusSucceeded)
		}},
		{name: "two_pending_records_beside_the_run", setup: func(context.Context, *bench) {}, want: []int{0}, run: func(ctx context.Context, b *bench) {
			released(recorded{1, oldRelease, state.StatusPending}, recorded{2, newRelease, state.StatusPending})(ctx, b)
		}},
		{name: "final_record_written_with_another_content", setup: released(recorded{1, oldRelease, state.StatusSucceeded}), want: []int{0}, run: func(ctx context.Context, b *bench) {
			record(ctx, b, 1, oldRelease, state.StatusFailed)
		}},
		{name: "record_closed_twice", setup: func(context.Context, *bench) {}, want: []int{0}, run: func(ctx context.Context, b *bench) {
			record(ctx, b, 1, newRelease, state.StatusPending)
			record(ctx, b, 1, newRelease, state.StatusFailed)
			record(ctx, b, 1, newRelease, state.StatusSucceeded)
		}},
		{name: "sequence_number_of_another_record", setup: released(recorded{1, thirdRelease, state.StatusSucceeded}, recorded{2, oldRelease, state.StatusSucceeded}), want: []int{0}, run: func(ctx context.Context, b *bench) {
			record(ctx, b, 2, newRelease, state.StatusPending)
		}},
		{name: "sequence_number_of_a_deleted_record", setup: released(recorded{1, oldRelease, state.StatusSucceeded}, recorded{2, thirdRelease, state.StatusFailed}), want: []int{0}, run: func(ctx context.Context, b *bench) {
			b.must(b.directory.RemoveFile(ctx, b.w.releaseFile(2, thirdRelease)))
			record(ctx, b, 2, newRelease, state.StatusPending)
		}},
		{name: "sequence_number_of_a_record_that_cannot_be_read", setup: func(_ context.Context, b *bench) {
			b.w.put(b.w.releaseFile(7, oldRelease), []byte(`{"format": 1, "rel`))
		}, want: []int{0, 9}, run: func(ctx context.Context, b *bench) {
			record(ctx, b, 3, newRelease, state.StatusPending)
		}},
		{name: "old_record_deleted", setup: both(running(state.WantedRunning), released(recorded{1, thirdRelease, state.StatusSucceeded}, recorded{2, oldRelease, state.StatusSucceeded})), run: func(ctx context.Context, b *bench) {
			b.must(b.directory.RemoveFile(ctx, b.w.releaseFile(1, thirdRelease)))
		}},
		{name: "pending_record_deleted", setup: released(recorded{1, newRelease, state.StatusPending}), want: []int{0}, run: func(ctx context.Context, b *bench) {
			b.must(b.directory.RemoveFile(ctx, b.w.releaseFile(1, newRelease)))
		}},
		{name: "record_deleted_that_cannot_be_read", setup: func(_ context.Context, b *bench) {
			b.w.put(b.w.releaseFile(1, oldRelease), []byte(`{"format": 1, "rel`))
		}, want: []int{0}, run: func(ctx context.Context, b *bench) {
			b.must(b.directory.RemoveFile(ctx, b.w.releaseFile(1, oldRelease)))
		}},
		{name: "record_deleted_of_the_release_of_a_container", setup: both(running(state.WantedRunning), released(recorded{1, oldRelease, state.StatusSucceeded})), want: []int{0}, run: func(ctx context.Context, b *bench) {
			b.must(b.directory.RemoveFile(ctx, b.w.releaseFile(1, oldRelease)))
		}},
		{name: "record_deleted_of_the_release_of_a_service_without_a_container", setup: func(ctx context.Context, b *bench) {
			b.w.put(b.w.serviceFile("web"), encode(b.t, webRecord(state.WantedStopped, thirdRelease, "", "", false, 0)))
			released(recorded{1, thirdRelease, state.StatusSucceeded})(ctx, b)
		}, want: []int{0}, run: func(ctx context.Context, b *bench) {
			b.must(b.directory.RemoveFile(ctx, b.w.releaseFile(1, thirdRelease)))
		}},
		{name: "deployment_in_the_order_of_the_design", setup: running(state.WantedRunning), options: deployment, run: func(ctx context.Context, b *bench) {
			record(ctx, b, 1, newRelease, state.StatusPending)
			id, name := b.create(ctx, "web", newImage, newHash)
			b.must(b.eng.ContainerStart(ctx, id))
			b.write(ctx, b.w.serviceFile("web"), web(id, name))
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
			record(ctx, b, 1, newRelease, state.StatusSucceeded)
		}},
		{name: "creation_before_the_pending_record", setup: running(state.WantedRunning), options: deployment, want: []int{0}, run: func(ctx context.Context, b *bench) {
			id, name := b.create(ctx, "web", newImage, newHash)
			record(ctx, b, 1, newRelease, state.StatusPending)
			b.must(b.eng.ContainerStart(ctx, id))
			b.write(ctx, b.w.serviceFile("web"), web(id, name))
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
			record(ctx, b, 1, newRelease, state.StatusSucceeded)
		}},
		{name: "removal_of_a_leftover_before_the_pending_record", setup: withLeftover, options: deployment, want: []int{0}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerRemove(ctx, b.leftover, force))
			record(ctx, b, 1, newRelease, state.StatusPending)
		}},
		{name: "record_of_a_service_before_the_pending_record", setup: running(state.WantedRunning), options: deployment, want: []int{0}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.serviceFile("web"), webRecord(state.WantedRunning, newRelease, b.current, b.currentName, false, 1))
			record(ctx, b, 1, newRelease, state.StatusPending)
		}},
		{name: "retirement_after_the_record_was_closed", setup: running(state.WantedRunning), options: deployment, want: []int{0}, run: func(ctx context.Context, b *bench) {
			record(ctx, b, 1, newRelease, state.StatusPending)
			id, name := b.create(ctx, "web", newImage, newHash)
			b.must(b.eng.ContainerStart(ctx, id))
			b.write(ctx, b.w.serviceFile("web"), web(id, name))
			record(ctx, b, 1, newRelease, state.StatusSucceeded)
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
		}},
		{name: "change_without_a_record_in_another_command", setup: withLeftover, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerRemove(ctx, b.leftover, force))
		}},
		{name: "reads_of_the_state_directory", setup: both(running(state.WantedRunning), released(recorded{1, oldRelease, state.StatusSucceeded})), options: deployment, run: func(ctx context.Context, b *bench) {
			reader := script.Reader{Runner: b.injector.Runner(serverName, b.w.server.Runner()), Root: b.w.server.Files().Root()}
			_, err := reader.ReadFile(ctx, b.w.serviceFile("web"))
			b.must(err)
			_, err = reader.ReadFile(ctx, b.w.releaseFile(1, oldRelease))
			b.must(err)
			_, err = reader.ReadDir(ctx, b.w.namespace.ReleasesDir())
			b.must(err)
			for _, call := range b.injector.Calls() {
				if call.Changes || call.Path == "" {
					b.t.Errorf("call of a reading script: got %+v, want a call that changes nothing and names its path", call)
				}
			}
		}},

		{name: "replacement_in_the_order_of_the_design", setup: running(state.WantedRunning), run: func(ctx context.Context, b *bench) {
			id, name := b.create(ctx, "web", newImage, newHash)
			b.must(b.eng.ContainerStart(ctx, id))
			b.write(ctx, b.w.serviceFile("web"), web(id, name))
			b.must(b.eng.ContainerUpdate(ctx, b.current, engine.RestartNo))
			b.must(b.eng.ContainerKill(ctx, b.current, engine.SignalTerminate))
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
		}},
		{name: "stop_first_in_the_order_of_the_design", setup: running(state.WantedRunning), run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.serviceFile("web"), web("", ""))
			b.must(b.eng.ContainerUpdate(ctx, b.current, engine.RestartNo))
			b.must(b.eng.ContainerKill(ctx, b.current, engine.SignalTerminate))
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
			id, name := b.create(ctx, "web", newImage, newHash)
			b.must(b.eng.ContainerStart(ctx, id))
			b.write(ctx, b.w.serviceFile("web"), web(id, name))
		}},

		{name: "start_of_a_container_of_an_earlier_run", setup: withLeftover, want: []int{2}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerStart(ctx, b.leftover))
		}},
		{name: "creation_before_the_leftover_is_removed", setup: withLeftover, want: []int{2}, run: func(ctx context.Context, b *bench) {
			b.create(ctx, "web", newImage, newHash)
		}},
		{name: "creation_after_the_leftover_is_removed", setup: withLeftover, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerRemove(ctx, b.leftover, force))
			b.create(ctx, "web", newImage, newHash)
		}},
		{name: "creation_after_the_leftover_was_found_gone", setup: withLeftover, run: func(ctx context.Context, b *bench) {
			b.must(b.w.server.ContainerRemove(ctx, b.leftover, force))
			if err := b.eng.ContainerRemove(ctx, b.leftover, force); err == nil {
				b.t.Fatal("removal of a container that is gone: got no error, want a NotFoundError")
			}
			b.create(ctx, "web", newImage, newHash)
		}},
		{name: "creation_after_a_late_request_removed_the_leftover", setup: withLeftover, run: func(ctx context.Context, b *bench) {
			// An earlier run sent the removal, and the daemon carries it
			// out while this run is under way.
			b.must(b.w.server.ContainerRemove(ctx, b.leftover, force))
			b.monitor.CarriedOut(ctx, Call{Server: serverName, Interface: EngineRequest, Op: "ContainerRemove", Container: b.leftover})
			b.create(ctx, "web", newImage, newHash)
		}},
		{name: "removal_of_a_leftover_that_a_late_request_removed", setup: func(ctx context.Context, b *bench) {
			withLeftover(ctx, b)
			// A second leftover, which runs. The field current names it from
			// here on.
			b.current, _ = b.w.container(ctx, "web", newRelease, newImage, newHash, true)
		}, run: func(ctx context.Context, b *bench) {
			// The run listed both leftovers, and a late request removes
			// the first before the run does. The requests of the run for
			// it are answered with 404 and are no work before the second
			// leftover is removed.
			b.must(b.w.server.ContainerRemove(ctx, b.leftover, force))
			b.monitor.CarriedOut(ctx, Call{Server: serverName, Interface: EngineRequest, Op: "ContainerRemove", Container: b.leftover})
			if err := b.eng.ContainerRemove(ctx, b.leftover, force); err == nil {
				b.t.Fatal("removal of a container that is gone: got no error, want a NotFoundError")
			}
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
			b.create(ctx, "web", newImage, newHash)
		}},
		{name: "creation_after_a_late_request_that_removed_nothing", setup: withLeftover, want: []int{2}, run: func(ctx context.Context, b *bench) {
			refused := &engine.ConflictError{Reason: engine.ConflictRemovalInProgress, Message: "removal in progress"}
			b.monitor.CarriedOut(ctx, Call{Server: serverName, Interface: EngineRequest, Op: "ContainerRemove", Container: b.leftover, Err: refused})
			b.monitor.CarriedOut(ctx, Call{Server: serverName, Interface: EngineRequest, Op: "ContainerKill", Container: b.leftover})
			b.monitor.CarriedOut(ctx, Call{Server: "web2", Interface: EngineRequest, Op: "ContainerRemove", Container: b.leftover})
			b.create(ctx, "web", newImage, newHash)
		}},
		{name: "start_of_a_container_that_a_late_request_created", setup: running(state.WantedRunning), want: []int{2}, run: func(ctx context.Context, b *bench) {
			id, err := b.w.server.ContainerCreate(ctx, b.w.spec("web", newRelease, newImage, newHash, 0))
			b.must(err)
			b.monitor.CarriedOut(ctx, Call{Server: serverName, Interface: EngineRequest, Op: "ContainerCreate", Created: id})
			b.must(b.eng.ContainerStart(ctx, id))
		}},
		{name: "creation_for_another_service_beside_a_leftover", setup: withLeftover, run: func(ctx context.Context, b *bench) {
			b.create(ctx, "worker", newImage, newHash)
		}},
		{name: "request_to_the_current_container_before_the_leftover_is_removed", setup: withLeftover, want: []int{2, 3}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerKill(ctx, b.current, engine.SignalTerminate))
		}},

		{name: "signal_to_the_current_container", setup: running(state.WantedRunning), want: []int{3}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerKill(ctx, b.current, engine.SignalTerminate))
		}},
		{name: "policy_update_of_the_current_container", setup: running(state.WantedRunning), want: []int{3}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerUpdate(ctx, b.current, engine.RestartNo))
		}},
		{name: "removal_of_the_current_container", setup: running(state.WantedRunning), want: []int{3}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
		}},
		{name: "retirement_before_the_record_names_the_successor", setup: running(state.WantedRunning), want: []int{3}, run: func(ctx context.Context, b *bench) {
			id, name := b.create(ctx, "web", newImage, newHash)
			b.must(b.eng.ContainerStart(ctx, id))
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
			b.write(ctx, b.w.serviceFile("web"), web(id, name))
		}},
		{name: "reading_requests_to_the_current_container", setup: running(state.WantedRunning), run: func(ctx context.Context, b *bench) {
			_, err := b.eng.ContainerInspect(ctx, b.current)
			b.must(err)
			_, err = b.eng.ContainerLogs(ctx, b.current, 200)
			b.must(err)
		}},
		{name: "stop_of_a_service_that_is_wanted_stopped", setup: running(state.WantedStopped), run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerUpdate(ctx, b.current, engine.RestartNo))
			b.must(b.eng.ContainerKill(ctx, b.current, engine.SignalTerminate))
		}},
		{name: "removal_of_the_kept_container_while_it_is_current", setup: running(state.WantedStopped), want: []int{3}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
		}},
		{name: "request_of_another_server", setup: running(state.WantedRunning), run: func(ctx context.Context, b *bench) {
			b.must(b.injector.Engine("web2", b.w.server).ContainerKill(ctx, b.current, engine.SignalTerminate))
		}},
		{name: "task_container_beside_a_leftover", setup: func(ctx context.Context, b *bench) {
			withLeftover(ctx, b)
			spec := b.w.spec("web", newRelease, newImage, newHash, 0)
			spec.Labels[labelRun] = "0123456789ab"
			id, err := b.w.server.ContainerCreate(ctx, spec)
			b.must(err)
			b.must(b.w.server.ContainerStart(ctx, id))
			b.current = id
		}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerKill(ctx, b.current, engine.SignalTerminate))
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
		}},

		{name: "record_names_a_container_of_an_earlier_run", setup: withLeftover, want: []int{5}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.serviceFile("web"), web(b.leftover, "adopted"))
		}},
		{name: "two_promotions_in_one_run", setup: running(state.WantedRunning), want: []int{5}, run: func(ctx context.Context, b *bench) {
			first, firstName := b.create(ctx, "web", newImage, newHash)
			b.write(ctx, b.w.serviceFile("web"), web(first, firstName))
			second, secondName := b.create(ctx, "web", newImage, newHash)
			b.write(ctx, b.w.serviceFile("web"), web(second, secondName))
		}},
		{name: "current_container_taken_out_after_the_promotion", setup: running(state.WantedRunning), want: []int{5}, run: func(ctx context.Context, b *bench) {
			id, name := b.create(ctx, "web", newImage, newHash)
			b.write(ctx, b.w.serviceFile("web"), web(id, name))
			b.write(ctx, b.w.serviceFile("web"), web("", ""))
		}},
		{name: "record_written_again_without_a_change_of_the_container", setup: running(state.WantedRunning), run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.serviceFile("web"), web(b.current, b.currentName))
			b.write(ctx, b.w.serviceFile("web"), web(b.current, b.currentName))
		}},
		{name: "record_deleted_after_the_removal", setup: running(state.WantedRunning), run: func(ctx context.Context, b *bench) {
			removed := webRecord(state.WantedRemoved, newRelease, "", "", false, 1)
			b.write(ctx, b.w.serviceFile("web"), removed)
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
			b.must(b.directory.RemoveFile(ctx, b.w.serviceFile("web")))
		}},

		{name: "stateful_container_from_the_definition_of_the_record", setup: database, run: func(ctx context.Context, b *bench) {
			id, name := b.create(ctx, "db", oldImage, oldHash)
			b.must(b.eng.ContainerStart(ctx, id))
			b.write(ctx, b.w.dbFile(), dbRecord(oldImage, oldHash, id, name))
		}},
		{name: "stateful_container_from_another_definition", setup: database, want: []int{7}, run: func(ctx context.Context, b *bench) {
			id, _ := b.create(ctx, "db", newImage, newHash)
			b.must(b.eng.ContainerStart(ctx, id))
		}},
		{name: "stateful_container_from_another_image", setup: database, want: []int{7}, run: func(ctx context.Context, b *bench) {
			id, _ := b.create(ctx, "db", newImage, oldHash)
			b.must(b.eng.ContainerStart(ctx, id))
		}},
		{name: "trial_container_of_an_update_is_not_started", setup: database, run: func(ctx context.Context, b *bench) {
			id, _ := b.create(ctx, "db", newImage, newHash)
			b.must(b.eng.ContainerRemove(ctx, id, force))
		}},
		{name: "stateful_definition_changes_without_an_update", setup: database, want: []int{7}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.dbFile(), dbRecord(newImage, newHash, "", ""))
		}},
		{name: "stateful_definition_changes_in_an_update", setup: database, options: Options{StatefulUpdate: true}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.dbFile(), dbRecord(newImage, newHash, "", ""))
		}},
		{name: "first_record_of_a_stateful_service", setup: func(context.Context, *bench) {}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.dbFile(), dbRecord(newImage, newHash, "", ""))
		}},
		{name: "update_opened_without_an_update", setup: database, want: []int{7}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.dbFile(), open(oldImage, oldHash))
		}},
		{name: "update_opened_in_an_update", setup: database, options: Options{StatefulUpdate: true}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.dbFile(), open(newImage, newHash))
		}},
		{name: "first_record_with_an_open_update", setup: func(context.Context, *bench) {}, want: []int{7}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.dbFile(), open(newImage, newHash))
		}},
		{name: "record_with_an_open_update_written_again", setup: updating, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.dbFile(), open(oldImage, oldHash))
		}},
		{name: "open_update_closed_without_an_update", setup: updating, want: []int{7}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.dbFile(), dbRecord(oldImage, oldHash, "", ""))
		}},
		{name: "creation_while_an_update_is_open", setup: updating, want: []int{7}, run: func(ctx context.Context, b *bench) {
			id, _ := b.create(ctx, "db", oldImage, oldHash)
			b.must(b.eng.ContainerRemove(ctx, id, force))
		}},
		{name: "open_update_closed_by_service_start", setup: updating, options: Options{ServiceStart: true}, run: func(ctx context.Context, b *bench) {
			id, name := b.create(ctx, "db", oldImage, oldHash)
			b.must(b.eng.ContainerStart(ctx, id))
			b.write(ctx, b.w.dbFile(), dbRecord(oldImage, oldHash, id, name))
		}},
		{name: "record_with_an_open_update_deleted", setup: updating, run: func(ctx context.Context, b *bench) {
			b.must(b.directory.RemoveFile(ctx, b.w.dbFile()))
		}},
		{name: "gate_beside_the_record_of_a_stateful_service", setup: database, run: func(ctx context.Context, b *bench) {
			gate := state.Gate{Format: state.Format, Subject: newHash, Servers: []string{serverName}, Entries: []state.GateEntry{}}
			file, err := b.w.namespace.UpdateGateFile("db")
			b.must(err)
			b.write(ctx, file, gate)
		}},

		{name: "creation_for_a_service_that_is_wanted_stopped", setup: running(state.WantedStopped), want: []int{7}, run: func(ctx context.Context, b *bench) {
			b.create(ctx, "web", newImage, newHash)
		}},
		{name: "running_written_over_stopped", setup: running(state.WantedStopped), want: []int{7}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.serviceFile("web"), web(b.current, b.currentName))
		}},
		{name: "running_written_over_stopped_by_service_start", setup: running(state.WantedStopped), options: Options{ServiceStart: true}, run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.serviceFile("web"), web(b.current, b.currentName))
			id, name := b.create(ctx, "web", newImage, newHash)
			b.must(b.eng.ContainerStart(ctx, id))
			b.write(ctx, b.w.serviceFile("web"), web(id, name))
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
		}},

		{name: "volume_deleted_by_a_request", setup: func(ctx context.Context, b *bench) {
			_, err := b.w.server.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-data"})
			b.must(err)
		}, want: []int{8}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.VolumeRemove(ctx, "shop-production-data"))
		}},
		{name: "volume_deleted_by_volume_remove", setup: func(ctx context.Context, b *bench) {
			_, err := b.w.server.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-data"})
			b.must(err)
		}, options: Options{VolumeRemove: true, Confirmed: []string{"shop-production-data"}}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.VolumeRemove(ctx, "shop-production-data"))
		}},
		{name: "volume_deleted_by_volume_remove_without_its_name", setup: func(ctx context.Context, b *bench) {
			_, err := b.w.server.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-data"})
			b.must(err)
		}, want: []int{8}, options: Options{VolumeRemove: true, Confirmed: []string{"shop-production-cache"}}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.VolumeRemove(ctx, "shop-production-data"))
		}},
		{name: "another_volume_deleted_beside_volume_remove", setup: func(ctx context.Context, b *bench) {
			_, err := b.w.server.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-data"})
			b.must(err)
		}, want: []int{8}, options: Options{VolumeRemove: true, Confirmed: []string{"shop-production-cache"}}, run: func(ctx context.Context, b *bench) {
			b.must(b.w.server.VolumeRemove(ctx, "shop-production-data"))
		}},
		{name: "volume_deleted_beside_the_run", setup: func(ctx context.Context, b *bench) {
			_, err := b.w.server.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-data"})
			b.must(err)
		}, want: []int{8}, run: func(ctx context.Context, b *bench) {
			b.must(b.w.server.VolumeRemove(ctx, "shop-production-data"))
		}},
		{name: "anonymous_volume_left_without_its_container", setup: withLeftover, want: []int{8}, run: func(ctx context.Context, b *bench) {
			b.must(b.eng.ContainerRemove(ctx, b.leftover, engine.RemoveOptions{Force: true}))
		}},
		{name: "anonymous_volume_that_was_left_before_the_run", setup: func(ctx context.Context, b *bench) {
			withLeftover(ctx, b)
			b.must(b.w.server.ContainerRemove(ctx, b.leftover, engine.RemoveOptions{Force: true}))
		}, run: func(context.Context, *bench) {}},

		{name: "record_that_is_half_written", setup: running(state.WantedRunning), want: []int{9}, run: func(_ context.Context, b *bench) {
			b.w.put(b.w.serviceFile("web"), []byte(`{"format": 1, "service": "we`))
		}},
		{name: "record_that_a_script_wrote_and_that_cannot_be_parsed", setup: running(state.WantedRunning), want: []int{9}, run: func(ctx context.Context, b *bench) {
			b.must(b.directory.WriteFile(ctx, b.w.serviceFile("web"), []byte("{}\n")))
		}},
		{name: "record_under_the_name_of_another_service", setup: running(state.WantedRunning), want: []int{9}, run: func(_ context.Context, b *bench) {
			b.w.put(b.w.serviceFile("api"), encode(b.t, web(b.current, b.currentName)))
		}},
		{name: "file_that_is_no_record", setup: running(state.WantedRunning), want: []int{9}, run: func(_ context.Context, b *bench) {
			b.w.put(b.w.namespace.ServicesDir()+"/notes.txt", []byte("notes\n"))
		}},
		{name: "version_file_that_cannot_be_parsed", setup: running(state.WantedRunning), want: []int{9}, run: func(_ context.Context, b *bench) {
			b.w.put(state.VersionFile, []byte("1\n"))
		}},
		{name: "version_file", setup: running(state.WantedRunning), run: func(_ context.Context, b *bench) {
			b.w.put(state.VersionFile, encode(b.t, state.Version{Format: state.Format, MinTool: state.MinTool, EngineID: "engine"}))
		}},
		{name: "temporary_file_of_an_interrupted_script", setup: running(state.WantedRunning), run: func(_ context.Context, b *bench) {
			b.w.put(b.w.namespace.ServicesDir()+"/.web.json.tmp", []byte(`{"format": 1, "service": "we`))
		}},

		{name: "kept_log_tail_of_a_leftover", setup: withLeftover, run: func(ctx context.Context, b *bench) {
			b.must(b.directory.WriteFile(ctx, b.w.tail("web", b.leftover), []byte("line\n")))
			b.must(b.eng.ContainerRemove(ctx, b.leftover, force))
		}},
		{name: "kept_log_tail_of_a_container_that_the_run_created", setup: running(state.WantedRunning), run: func(ctx context.Context, b *bench) {
			id, _ := b.create(ctx, "worker", newImage, newHash)
			b.must(b.directory.WriteFile(ctx, b.w.tail("worker", id), []byte("line\n")))
			b.must(b.eng.ContainerRemove(ctx, id, force))
		}},
		{name: "kept_log_tail_of_a_service_that_the_run_removed", setup: running(state.WantedRunning), run: func(ctx context.Context, b *bench) {
			b.write(ctx, b.w.serviceFile("web"), webRecord(state.WantedRemoved, oldRelease, "", "", false, 1))
			b.must(b.directory.WriteFile(ctx, b.w.tail("web", b.current), []byte("line\n")))
			b.must(b.eng.ContainerRemove(ctx, b.current, force))
			b.must(b.directory.RemoveFile(ctx, b.w.serviceFile("web")))
		}},
		{name: "kept_log_tail_under_the_name_of_another_service", setup: withLeftover, want: []int{9}, run: func(ctx context.Context, b *bench) {
			b.must(b.directory.WriteFile(ctx, b.w.tail("api", b.leftover), []byte("line\n")))
			b.must(b.eng.ContainerRemove(ctx, b.leftover, force))
		}},
		{name: "kept_log_tail_of_another_service_from_before_the_run", setup: func(ctx context.Context, b *bench) {
			running(state.WantedRunning)(ctx, b)
			b.w.put(b.w.tail("api", b.current), []byte("line\n"))
		}, run: func(context.Context, *bench) {}},
		{name: "kept_log_tail_under_a_name_without_its_form", setup: withLeftover, want: []int{9}, run: func(ctx context.Context, b *bench) {
			b.must(b.directory.WriteFile(ctx, b.w.namespace.LogsDir()+"/web.log", []byte("line\n")))
			b.must(b.eng.ContainerRemove(ctx, b.leftover, force))
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			b := &bench{t: t, w: newWorld(t)}
			test.setup(ctx, b)
			b.begin(ctx, test.options)
			test.run(ctx, b)
			if err := b.monitor.Check(ctx); err != nil {
				t.Fatalf("Check: got %v, want no error", err)
			}
			var got []int
			violations := b.monitor.Violations()
			for _, violation := range violations {
				if !slices.Contains(got, violation.Invariant) {
					got = append(got, violation.Invariant)
				}
				if violation.Server != serverName || violation.Message == "" {
					t.Errorf("violation: got %+v, want the server and a message", violation)
				}
				if (violation.Invariant == 0) != (violation.Rule != "") {
					t.Errorf("violation: got %+v, want a rule for the number 0 and for no other", violation)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, test.want) {
				t.Errorf("invariants that the run breaks: got %v, want %v; violations: %v", got, test.want, violations)
			}
		})
	}
}
