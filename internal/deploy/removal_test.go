package deploy

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script/scripttest"
)

// unremovable is an engine that refuses every removal of a container.
type unremovable struct {
	engine.Engine
}

func (unremovable) ContainerRemove(context.Context, string, engine.RemoveOptions) error {
	return &engine.ResponseError{Status: 500, Message: "the container cannot be removed now"}
}

// taskContainer creates a running task container of the service of the
// tests with the restart policy always, and returns it as a listing
// shows it.
func (w *world) taskContainer(t *testing.T) engine.ContainerSummary {
	t.Helper()
	ctx := t.Context()
	labels := map[string]string{LabelProject: project, LabelEnvironment: environment, LabelService: serviceName, LabelTask: "report", LabelRun: "0123456789ab"}
	id, err := w.server.ContainerCreate(ctx, engine.ContainerSpec{Name: "shop-production-worker-task-0123456789ab", Image: oldImage, Labels: labels, RestartPolicy: engine.RestartAlways, StopTimeout: stopTimeout})
	if err != nil {
		t.Fatalf("ContainerCreate: got %v, want no error", err)
	}
	if err := w.server.ContainerStart(ctx, id); err != nil {
		t.Fatalf("ContainerStart: got %v, want no error", err)
	}
	listed, err := w.server.ContainerList(ctx, map[string]string{LabelRun: "0123456789ab"})
	if err != nil || len(listed) != 1 {
		t.Fatalf("ContainerList: got %v and %v, want the task container", listed, err)
	}
	return listed[0]
}

// A task container that a removal clears gets its stop signal and its
// stop timeout, its last lines are kept, and it is removed. Before the
// stop its restart policy is set to "no": when the removal of the
// container is not confirmed, the container does not start again, also
// after a restart of the server.
//
// Case OPR-035-6.
//
// Spec: OPR-030, OPR-035, SVC-026
func TestClearTask(t *testing.T) {
	t.Parallel()
	scripttest.Require(t)
	t.Run("cleared", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		task := w.taskContainer(t)
		outcome, err := w.direct(1).ClearTask(t.Context(), w.namespace, task)
		if err != nil || !outcome.Changed || outcome.Cleared != 1 || len(outcome.KeptLogs) != 1 {
			t.Fatalf("ClearTask: got %+v and %v, want the container cleared with its kept log tail", outcome, err)
		}
		if _, err := w.server.ContainerInspect(t.Context(), task.ID); err == nil {
			t.Errorf("task container after the clearing: got it, want it removed")
		}
		if tails := w.tails(); len(tails) != 1 {
			t.Errorf("kept log tails: got %q, want one", tails)
		}
	})
	t.Run("removal_not_confirmed", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		task := w.taskContainer(t)
		server := w.direct(1)
		server.Engine = unremovable{Engine: w.server}
		_, err := server.ClearTask(t.Context(), w.namespace, task)
		var failure *exit.StructuredError
		if !errors.As(err, &failure) || failure.Code != exit.ContainerNotRemoved || failure.Class != exit.Partial {
			t.Fatalf("ClearTask: got %v, want the error of a removal that was not confirmed, with the class 5", err)
		}
		inspected := w.inspect(task.ID)
		if inspected.State == engine.StateRunning || inspected.RestartPolicy != engine.RestartNo {
			t.Errorf("task container: got the state %q and the restart policy %q, want a stopped container that the engine never starts again", inspected.State, inspected.RestartPolicy)
		}
	})
}

// The steps of a removal that belong to no service ask the lock before
// their request. A network and a file that do not exist count as
// removed, an image that the server does not hold as deleted, and an
// image that a container uses stays without an error.
//
// Spec: OPR-031, OPR-035, STA-008
func TestRemovalSteps(t *testing.T) {
	t.Parallel()
	scripttest.Require(t)
	w := newWorld(t)
	ctx := t.Context()
	serving(w)
	labels := map[string]string{LabelProject: project, LabelEnvironment: environment}
	id, err := w.server.NetworkCreate(ctx, engine.NetworkSpec{Name: DefaultNetwork(w.namespace), Labels: labels})
	if err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	network := engine.Network{ID: id, Name: DefaultNetwork(w.namespace)}
	server := w.direct(1)

	// Under the lock.
	for range 2 {
		if err := server.RemoveNetwork(ctx, network); err != nil {
			t.Errorf("RemoveNetwork: got %v, want no error, also for a network that is gone", err)
		}
	}
	if left, err := w.server.NetworkList(ctx, labels); err != nil || len(left) != 0 {
		t.Errorf("networks after the removal: got %v and %v, want none", left, err)
	}
	for reference, want := range map[string]bool{plainImage: true, oldImage: false, "registry.example.com/none@sha256:" + oldHash[2:]: true} {
		if gone, err := server.RemoveImage(ctx, reference); err != nil || gone != want {
			t.Errorf("RemoveImage(%s): got %t and %v, want %t and no error", reference, gone, err, want)
		}
	}
	if _, err := w.server.ImageInspect(ctx, oldImage); err != nil {
		t.Errorf("image that a container uses: got %v, want the image", err)
	}
	for range 2 {
		if err := server.RemoveState(ctx, w.file()); err != nil {
			t.Errorf("RemoveState: got %v, want no error, also for a file that is gone", err)
		}
	}
	if w.record() != nil {
		t.Errorf("record after its deletion: got it, want none")
	}

	// Without the lock nothing is sent.
	w.put("running", oldRelease, nil, false)
	id, err = w.server.NetworkCreate(ctx, engine.NetworkSpec{Name: DefaultNetwork(w.namespace), Labels: labels})
	if err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	if err := w.hold.Release(); err != nil {
		t.Fatalf("release the lock: got %v, want no error", err)
	}
	var stopped *UnknownError
	if err := server.RemoveNetwork(ctx, engine.Network{ID: id}); !errors.As(err, &stopped) || stopped.Changed {
		t.Errorf("RemoveNetwork without the lock: got %v, want an error that states that nothing was changed", err)
	}
	if _, err := server.RemoveImage(ctx, newImage); !errors.As(err, &stopped) || stopped.Changed {
		t.Errorf("RemoveImage without the lock: got %v, want an error that states that nothing was changed", err)
	}
	if err := server.RemoveState(ctx, w.file()); !errors.As(err, &stopped) || stopped.Changed {
		t.Errorf("RemoveState without the lock: got %v, want an error that states that nothing was changed", err)
	}
	if left, err := w.server.NetworkList(ctx, labels); err != nil || len(left) != 1 {
		t.Errorf("networks after the refused removal: got %v and %v, want the network", left, err)
	}
	if _, err := w.server.ImageInspect(ctx, newImage); err != nil {
		t.Errorf("image after the refused deletion: got %v, want the image", err)
	}
	if _, err := w.server.Files().ReadFile(ctx, w.file()); errors.Is(err, fs.ErrNotExist) {
		t.Errorf("record after the refused deletion: got none, want the record")
	}
}
