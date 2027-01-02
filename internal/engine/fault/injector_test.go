package fault

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// Every request of the engine interface is one boundary, and its class
// is that of docs/design/design.md, section 2, item 7: a request that
// changes the server, and a request that the daemon may carry out after
// its client is gone.
func TestInjector_Classes(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	injector := NewInjector(Interruption{})
	eng := injector.Engine(serverName, w.server)
	const none = "0000000000000000000000000000000000000000000000000000000000000000"

	// The answers do not matter here: every request names an object that
	// does not exist.
	requests := []struct {
		op      string
		changes bool
		late    bool
		send    func() error
	}{
		{"Info", false, false, func() error { _, err := eng.Info(ctx); return err }},
		{"ContainerList", false, false, func() error { _, err := eng.ContainerList(ctx, nil); return err }},
		{"ContainerInspect", false, false, func() error { _, err := eng.ContainerInspect(ctx, none); return err }},
		{"ContainerCreate", true, true, func() error { _, err := eng.ContainerCreate(ctx, engine.ContainerSpec{Name: "web"}); return err }},
		{"ContainerStart", true, true, func() error { return eng.ContainerStart(ctx, none) }},
		{"ContainerKill", true, true, func() error { return eng.ContainerKill(ctx, none, engine.SignalTerminate) }},
		{"ContainerUpdate", true, true, func() error { return eng.ContainerUpdate(ctx, none, engine.RestartNo) }},
		{"ContainerWait", false, false, func() error { _, err := eng.ContainerWait(ctx, none); return err }},
		{"ContainerRemove", true, true, func() error { return eng.ContainerRemove(ctx, none, engine.RemoveOptions{}) }},
		{"ContainerLogs", false, false, func() error { _, err := eng.ContainerLogs(ctx, none, 200); return err }},
		{"ContainerMemory", false, false, func() error { _, err := eng.ContainerMemory(ctx, none); return err }},
		{"ContainerFollow", false, false, func() error { return eng.ContainerFollow(ctx, none, engine.Streams{}) }},
		{"ContainerTail", false, false, func() error { return eng.ContainerTail(ctx, none, engine.LogSelection{}, engine.Streams{}) }},
		{"ContainerStatPath", false, false, func() error { _, err := eng.ContainerStatPath(ctx, none, "/run"); return err }},
		{"ContainerReadFile", false, false, func() error { _, _, err := eng.ContainerReadFile(ctx, none, "/etc/passwd", 1024); return err }},
		{"ContainerUpload", true, true, func() error { return eng.ContainerUpload(ctx, none, "/run", bytes.NewReader(nil)) }},
		{"ExecCreate", false, false, func() error { _, err := eng.ExecCreate(ctx, none, engine.ExecSpec{}); return err }},
		{"ExecStart", true, true, func() error { return eng.ExecStart(ctx, none, engine.Streams{}) }},
		{"ExecInspect", false, false, func() error { _, err := eng.ExecInspect(ctx, none); return err }},
		{"NetworkCreate", true, false, func() error { _, err := eng.NetworkCreate(ctx, engine.NetworkSpec{}); return err }},
		{"NetworkList", false, false, func() error { _, err := eng.NetworkList(ctx, nil); return err }},
		{"NetworkConnect", true, true, func() error { return eng.NetworkConnect(ctx, none, none) }},
		{"NetworkDisconnect", true, true, func() error { return eng.NetworkDisconnect(ctx, none, none) }},
		{"NetworkRemove", true, false, func() error { return eng.NetworkRemove(ctx, none) }},
		{"VolumeCreate", true, false, func() error { _, err := eng.VolumeCreate(ctx, engine.VolumeSpec{Name: "data"}); return err }},
		{"VolumeInspect", false, false, func() error { _, err := eng.VolumeInspect(ctx, "none"); return err }},
		{"VolumeList", false, false, func() error { _, err := eng.VolumeList(ctx, nil); return err }},
		{"VolumeSizes", false, false, func() error { _, err := eng.VolumeSizes(ctx); return err }},
		{"VolumeRemove", true, true, func() error { return eng.VolumeRemove(ctx, "none") }},
		{"ImagePull", true, false, func() error { return eng.ImagePull(ctx, "none", engine.RegistryAuth{}) }},
		// The question to a registry pulls nothing and changes nothing on
		// the server (F-912).
		{"ImageResolve", false, false, func() error { _, err := eng.ImageResolve(ctx, "none", engine.RegistryAuth{}); return err }},
		{"ImageInspect", false, false, func() error { _, err := eng.ImageInspect(ctx, "none"); return err }},
		{"ImageTag", true, false, func() error { return eng.ImageTag(ctx, "none", "starshift.invalid/shop-production/shop:1") }},
		{"ImageRemove", true, false, func() error { return eng.ImageRemove(ctx, "none") }},
	}
	// The table holds every request of the interface once, so that a new
	// request cannot be added without its class.
	methods := reflect.TypeFor[engine.Engine]()
	listed := map[string]int{}
	for _, request := range requests {
		listed[request.op]++
	}
	for i := range methods.NumMethod() {
		if name := methods.Method(i).Name; listed[name] != 1 {
			t.Errorf("requests of the table: got %d entries for the request %s of the interface, want one", listed[name], name)
		}
	}
	if len(requests) != methods.NumMethod() {
		t.Fatalf("requests of the table: got %d, want the %d of the interface", len(requests), methods.NumMethod())
	}
	for _, request := range requests {
		// The error is the answer of the model to a request for nothing.
		if err := request.send(); err != nil && errors.Is(err, ErrConnectionLost) {
			t.Fatalf("%s: got %v, want an answer of the server", request.op, err)
		}
	}
	calls := injector.Calls()
	if len(calls) != len(requests) || injector.Boundaries() != len(requests) {
		t.Fatalf("boundaries: got %d, want %d", len(calls), len(requests))
	}
	for index, request := range requests {
		call := calls[index]
		if call.Number != index+1 || call.Op != request.op || call.Server != serverName || call.Interface != EngineRequest || !call.Done {
			t.Errorf("call %d: got %+v, want the request %s to %s, carried out", index+1, call, request.op, serverName)
		}
		if call.Changes != request.changes || call.Late != request.late {
			t.Errorf("%s: got changes %t and late %t, want %t and %t", request.op, call.Changes, call.Late, request.changes, request.late)
		}
	}
}

// recorder keeps the calls that an injector shows to an observer.
type recorder struct {
	seen []string
}

func (r *recorder) Before(_ context.Context, call Call) { r.seen = append(r.seen, "before "+call.Op) }

func (r *recorder) After(_ context.Context, call Call) {
	r.seen = append(r.seen, "after "+call.Op+" "+call.Labels[labelService])
}

// What each kind of interruption does at the second of three creations:
// which requests the server carries out, what the run receives, and what
// the observers see.
func TestInjector_Interruptions(t *testing.T) {
	const (
		answered = "answered"
		died     = "the process died"
		lost     = "the connection is lost"
		refused  = "refused: the lock is lost"
	)
	tests := []struct {
		kind Kind
		// received is what the run receives for each of the three
		// creations.
		received [3]string
		// created are the containers that exist after the run, and late
		// those that exist after the late request was carried out.
		created []string
		late    []string
		// boundaries is the number of boundaries of the run.
		boundaries int
		seen       []string
	}{
		{
			kind: None, received: [3]string{answered, answered, answered}, created: []string{"a", "b", "c"}, boundaries: 3,
			seen: []string{"before ContainerCreate", "after ContainerCreate a", "before ContainerCreate", "after ContainerCreate b", "before ContainerCreate", "after ContainerCreate c"},
		},
		{
			kind: DeathBefore, received: [3]string{answered, died, died}, created: []string{"a"}, boundaries: 2,
			seen: []string{"before ContainerCreate", "after ContainerCreate a"},
		},
		{
			kind: DeathAfter, received: [3]string{answered, died, died}, created: []string{"a", "b"}, boundaries: 2,
			seen: []string{"before ContainerCreate", "after ContainerCreate a", "before ContainerCreate", "after ContainerCreate b"},
		},
		{
			kind: LostBefore, received: [3]string{answered, lost, lost}, created: []string{"a"}, boundaries: 3,
			seen: []string{"before ContainerCreate", "after ContainerCreate a"},
		},
		{
			kind: LostAfter, received: [3]string{answered, lost, lost}, created: []string{"a", "b"}, boundaries: 3,
			seen: []string{"before ContainerCreate", "after ContainerCreate a", "before ContainerCreate", "after ContainerCreate b"},
		},
		{
			kind: Late, received: [3]string{answered, lost, lost}, created: []string{"a"}, late: []string{"a", "b"}, boundaries: 3,
			seen: []string{"before ContainerCreate", "after ContainerCreate a", "before ContainerCreate"},
		},
		{
			kind: LockLost, received: [3]string{answered, answered, refused}, created: []string{"a", "b"}, boundaries: 3,
			seen: []string{"before ContainerCreate", "after ContainerCreate a", "before ContainerCreate", "after ContainerCreate b"},
		},
	}
	for _, test := range tests {
		t.Run(test.kind.String(), func(t *testing.T) {
			w := newWorld(t)
			injector := NewInjector(Interruption{Kind: test.kind, At: 2})
			observer := &recorder{}
			injector.Observe(observer)
			var unlocked []string
			injector.OnLockLost(func(server string) { unlocked = append(unlocked, server) })
			hooked := 0
			injector.AfterBoundary(1, func() { hooked++ })
			base := context.Background()
			ctx, cancel := injector.Context(base)
			defer cancel()
			eng := injector.Engine(serverName, w.server)
			other := injector.Engine("web2", newWorld(t).server)

			for index, name := range []string{"a", "b", "c"} {
				spec := w.spec(name, newRelease, newImage, newHash, 1)
				id, err := eng.ContainerCreate(ctx, spec)
				var noAnswer *engine.NoAnswerError
				got := answered
				switch {
				case errors.Is(err, ErrLockLost):
					got = refused
				case errors.As(err, &noAnswer) && noAnswer.Request == "ContainerCreate" && errors.Is(err, ErrProcessDied):
					got = died
				case errors.As(err, &noAnswer) && noAnswer.Request == "ContainerCreate" && errors.Is(err, ErrConnectionLost):
					got = lost
				case err != nil || id == "":
					got = "another error: " + err.Error()
				}
				if got != test.received[index] {
					t.Errorf("creation %d: got %s, want %s", index+1, got, test.received[index])
				}
			}

			if got := servicesOf(base, t, w); !slices.Equal(got, test.created) {
				t.Errorf("containers on the server: got %v, want %v", got, test.created)
			}
			if got := injector.Boundaries(); got != test.boundaries {
				t.Errorf("boundaries: got %d, want %d", got, test.boundaries)
			}
			if got := injector.Fired(); got != (test.kind != None) {
				t.Errorf("Fired: got %t, want %t", got, test.kind != None)
			}
			if !slices.Equal(observer.seen, test.seen) {
				t.Errorf("calls that the observer saw: got %q, want %q", observer.seen, test.seen)
			}
			if hooked != 1 {
				t.Errorf("calls of the function after boundary 1: got %d, want 1", hooked)
			}

			// The death of the process ends the context of the run and
			// stops every server; a lost connection stops one server.
			dead := test.kind == DeathBefore || test.kind == DeathAfter
			if got := errors.Is(context.Cause(ctx), ErrProcessDied); got != dead {
				t.Errorf("context of the run has ended with ErrProcessDied: got %t, want %t", got, dead)
			}
			_, err := other.ContainerList(base, nil)
			if got := errors.Is(err, ErrProcessDied); got != dead || (!dead && err != nil) {
				t.Errorf("request to another server: got %v, want an error only after the death of the process", err)
			}

			// A request that is carried out late takes effect when it is
			// delivered, and its answer is kept with its call.
			delivered := injector.DeliverLate()
			if test.kind == Late {
				if len(delivered) != 1 || delivered[0].Number != 2 || !delivered[0].Done || len(delivered[0].Created) != 64 {
					t.Errorf("late requests: got %+v, want the second creation with its answer", delivered)
				}
				if got := servicesOf(base, t, w); !slices.Equal(got, test.late) {
					t.Errorf("containers after the late request: got %v, want %v", got, test.late)
				}
			} else if len(delivered) != 0 {
				t.Errorf("late requests: got %d, want none", len(delivered))
			}

			// After the loss of the lock a changing request is a breach
			// of invariant 1; a request that only reads is carried out.
			violations := injector.Violations()
			if test.kind == LockLost {
				if !slices.Equal(unlocked, []string{serverName}) {
					t.Errorf("servers whose lock was ended: got %v, want %v", unlocked, []string{serverName})
				}
				if len(violations) != 1 || violations[0].Invariant != 1 || violations[0].Boundary != 3 {
					t.Errorf("violations: got %v, want one of invariant 1 at boundary 3", violations)
				}
				if _, err := eng.ContainerList(base, nil); err != nil {
					t.Errorf("listing after the loss of the lock: got %v, want no error", err)
				}
			} else if len(violations) != 0 || len(unlocked) != 0 {
				t.Errorf("violations and ended locks: got %v and %v, want none", violations, unlocked)
			}
		})
	}
}

// servicesOf returns the service labels of the containers of a world, in
// the order of their creation.
func servicesOf(ctx context.Context, t *testing.T, w *world) []string {
	t.Helper()
	containers, err := w.server.ContainerList(ctx, nil)
	if err != nil {
		t.Fatalf("ContainerList: got %v, want no error", err)
	}
	var services []string
	for _, c := range containers {
		services = append(services, c.Labels[labelService])
	}
	return services
}

// A fixed script is one boundary, with the path of the file that it
// changes. After an interruption it does not reach the server, and after
// the loss of the lock it runs and makes the check itself.
func TestInjector_Runner(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		kind Kind
		// first and second are what the two writes return, and want is
		// the content of the file afterwards.
		first  error
		second error
		want   string
	}{
		{kind: None, want: "second\n"},
		{kind: DeathBefore, first: ErrProcessDied, second: ErrProcessDied, want: ""},
		{kind: DeathAfter, first: ErrProcessDied, second: ErrProcessDied, want: "first\n"},
		{kind: LostBefore, first: ErrConnectionLost, second: ErrConnectionLost, want: ""},
		{kind: LostAfter, first: ErrConnectionLost, second: ErrConnectionLost, want: "first\n"},
		{kind: LockLost, second: errLockLost, want: "first\n"},
	}
	for _, test := range tests {
		t.Run(test.kind.String(), func(t *testing.T) {
			ctx := context.Background()
			w := newWorld(t)
			hold := w.hold(1)
			injector := NewInjector(Interruption{Kind: test.kind, At: 1})
			injector.OnLockLost(func(string) {
				if err := hold.Release(); err != nil {
					t.Errorf("Release: got %v, want no error", err)
				}
			})
			directory := w.directory(injector.Runner(serverName, w.server.Runner()), 1)
			file := w.serviceFile("web")

			first := directory.WriteFile(ctx, file, []byte("first\n"))
			if test.first == nil && first != nil || test.first != nil && !errors.Is(first, test.first) {
				t.Errorf("first write: got %v, want %v", first, test.first)
			}
			second := directory.WriteFile(ctx, file, []byte("second\n"))
			var lockLost *script.LockLostError
			switch {
			case errors.Is(test.second, errLockLost):
				if !errors.As(second, &lockLost) {
					t.Errorf("second write: got %v, want a LockLostError of the script itself", second)
				}
			case test.second == nil && second != nil, test.second != nil && !errors.Is(second, test.second):
				t.Errorf("second write: got %v, want %v", second, test.second)
			}

			content, err := w.server.Files().ReadFile(ctx, file)
			if test.want == "" {
				if err == nil {
					t.Errorf("file: got %q, want no file", content)
				}
			} else if string(content) != test.want {
				t.Errorf("file: got %q and %v, want %q", content, err, test.want)
			}
			calls := injector.Calls()
			if len(calls) == 0 {
				return
			}
			call := calls[0]
			if call.Interface != FixedScript || call.Op != "state-write" || call.Path != file || !call.Changes || call.Late {
				t.Errorf("call of the script: got %+v, want the script state-write for %s", call, file)
			}
			if len(injector.Violations()) != 0 {
				t.Errorf("violations: got %v, want none: a fixed script checks the lock itself", injector.Violations())
			}
		})
	}
}

// sessionOf returns the request of the lock session of a run for the lock
// of the project and environment.
func sessionOf(w *world, run int) script.SessionRequest {
	lock := w.namespace.Lock()
	return script.SessionRequest{
		Root:             w.server.Files().Root(),
		Operation:        operationOf(run),
		Lock:             script.Lock{File: lock.File, StepFile: lock.StepFile, HolderFile: lock.HolderFile},
		EvictFile:        lock.EvictFile,
		FreezeFile:       lock.FreezeFile,
		ServerFreezeFile: state.ServerLock().FreezeFile,
		Dirs:             w.namespace.Dirs(),
		Lifetime:         30 * time.Second,
		StepWait:         5 * time.Second,
		EndWait:          5 * time.Second,
	}
}

// onlyRuns is a runner that starts no lock session.
type onlyRuns struct{}

func (onlyRuns) Run(context.Context, script.Script, []byte) (script.Output, error) {
	return script.Output{}, nil
}

// A lock session is started through the runner of the injector and is no
// step boundary. After the death of the process and after the loss of the
// connection no session is started.
func TestInjector_Session(t *testing.T) {
	scripttest.Require(t)
	ctx := context.Background()

	t.Run("started", func(t *testing.T) {
		w := newWorld(t)
		injector := NewInjector(Interruption{})
		runner := injector.Runner(serverName, w.server.Runner())
		session, err := script.StartSession(ctx, runner, sessionOf(w, 1))
		if err != nil {
			t.Fatalf("StartSession: got %v, want no error", err)
		}
		if err := session.Acquire(ctx); err != nil {
			t.Fatalf("Acquire: got %v, want no error", err)
		}
		if err := w.directory(runner, 1).WriteFile(ctx, w.serviceFile("web"), []byte("first\n")); err != nil {
			t.Errorf("WriteFile under the lock of the session: got %v, want no error", err)
		}
		if err := session.Release(ctx); err != nil {
			t.Errorf("Release: got %v, want no error", err)
		}
		if got := injector.Boundaries(); got != 1 {
			t.Errorf("boundaries: got %d, want 1, the write", got)
		}
	})

	tests := []struct {
		kind Kind
		want error
	}{
		{DeathBefore, ErrProcessDied},
		{DeathAfter, ErrProcessDied},
		{LostBefore, ErrConnectionLost},
		{LostAfter, ErrConnectionLost},
	}
	for _, test := range tests {
		t.Run(test.kind.String(), func(t *testing.T) {
			w := newWorld(t)
			w.hold(1)
			injector := NewInjector(Interruption{Kind: test.kind, At: 1})
			runner := injector.Runner(serverName, w.server.Runner())
			if err := w.directory(runner, 1).WriteFile(ctx, w.serviceFile("web"), []byte("first\n")); !errors.Is(err, test.want) {
				t.Fatalf("WriteFile at the boundary of the interruption: got %v, want %v", err, test.want)
			}
			if _, err := script.StartSession(ctx, runner, sessionOf(w, 2)); !errors.Is(err, test.want) {
				t.Errorf("StartSession after the interruption: got %v, want %v", err, test.want)
			}
			// The connection to another server is lost only by the death
			// of the process.
			other := injector.Runner("web2", onlyRuns{})
			_, err := other.Run(ctx, script.LockSession(), nil)
			if dead := errors.Is(test.want, ErrProcessDied); errors.Is(err, ErrProcessDied) != dead || (!dead && err != nil) {
				t.Errorf("script on another server: got %v, want an error only after the death of the process", err)
			}
		})
	}

	t.Run("runner_without_sessions", func(t *testing.T) {
		w := newWorld(t)
		runner := NewInjector(Interruption{}).Runner(serverName, onlyRuns{})
		if _, err := script.StartSession(ctx, runner, sessionOf(w, 1)); !errors.Is(err, ErrNoSessions) {
			t.Errorf("StartSession: got %v, want ErrNoSessions", err)
		}
		// A script that is none of those that change a file has no path.
		if _, err := runner.Run(ctx, script.LockSession(), []byte("a\x00b\x00c\x00d\x00")); err != nil {
			t.Errorf("Run: got %v, want no error", err)
		}
		calls := runner.injector.Calls()
		if len(calls) != 1 || calls[0].Op != "lock-session" || calls[0].Path != "" {
			t.Errorf("calls: got %+v, want one call of the script lock-session without a path", calls)
		}
	})
}

// The names of the kinds and of an interruption are those of the
// subtests.
func TestInterruption_String(t *testing.T) {
	tests := []struct {
		interruption Interruption
		want         string
	}{
		{Interruption{}, "none"},
		{Interruption{Kind: DeathBefore, At: 1}, "death_before/1"},
		{Interruption{Kind: DeathAfter, At: 2}, "death_after/2"},
		{Interruption{Kind: LostBefore, At: 3}, "lost_before/3"},
		{Interruption{Kind: LostAfter, At: 4}, "lost_after/4"},
		{Interruption{Kind: Late, At: 5}, "late/5"},
		{Interruption{Kind: LockLost, At: 6}, "lock_lost/6"},
		{Interruption{Kind: Kind(99), At: 7}, "kind_99/7"},
	}
	for _, test := range tests {
		if got := test.interruption.String(); got != test.want {
			t.Errorf("String: got %q, want %q", got, test.want)
		}
	}
	if got := len(Kinds()); got != 6 {
		t.Errorf("Kinds: got %d kinds, want 6", got)
	}
	violation := Violation{Invariant: 3, Server: "web1", Boundary: 7, Message: "found"}
	if got, want := violation.String(), "invariant 3 on web1 at boundary 7: found"; got != want {
		t.Errorf("String: got %q, want %q", got, want)
	}
	violation.Boundary = 0
	if got, want := violation.String(), "invariant 3 on web1 after the run: found"; got != want {
		t.Errorf("String: got %q, want %q", got, want)
	}
}
