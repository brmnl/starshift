package model

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// The answers of a creation: F-116 for a name in use, F-547 for a missing
// image, F-718 for the pattern of a name, F-722 for the host name.
func TestContainerCreate_Answers(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		spec engine.ContainerSpec
		want string
	}{
		{"new_name", engine.ContainerSpec{Name: "shop-production-web-b", Image: webImage}, wantOK},
		{"long_name", engine.ContainerSpec{Name: strings.Repeat("n", 300), Image: webImage}, wantOK},
		{"name_in_use", engine.ContainerSpec{Name: "shop-production-web-a", Image: webImage}, wantNameInUse},
		{"image_missing", engine.ContainerSpec{Name: "shop-production-web-b", Image: otherImage}, wantNoSuchImage},
		{"name_of_one_character", engine.ContainerSpec{Name: "w", Image: webImage}, wantResponse400},
		{"name_with_a_slash", engine.ContainerSpec{Name: "shop/web", Image: webImage}, wantResponse400},
		{"name_that_starts_with_a_dot", engine.ContainerSpec{Name: ".next", Image: webImage}, wantResponse400},
		{"trial_name", engine.ContainerSpec{Name: "shop-production-db.next", Image: webImage}, wantOK},
		{"host_name_of_64_bytes", engine.ContainerSpec{Name: "web-b", Image: webImage, Hostname: strings.Repeat("h", 64)}, wantOK},
		{"host_name_of_65_bytes", engine.ContainerSpec{Name: "web-b", Image: webImage, Hostname: strings.Repeat("h", 65)}, wantResponse400},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			s.AddImage(Image{}, webImage)
			create(ctx, t, s, engine.ContainerSpec{Name: "shop-production-web-a", Image: webImage}, Process{})
			before, err := s.ContainerList(ctx, nil)
			if err != nil {
				t.Fatalf("ContainerList: got %v, want no error", err)
			}
			id, err := s.ContainerCreate(ctx, test.spec)
			expect(t, "ContainerCreate", err, test.want)
			after, err := s.ContainerList(ctx, nil)
			if err != nil {
				t.Fatalf("ContainerList: got %v, want no error", err)
			}
			wantCount := len(before)
			if test.want == wantOK {
				wantCount++
				if len(id) != 64 {
					t.Errorf("identifier: got %q, want 64 characters", id)
				}
			}
			if len(after) != wantCount {
				t.Errorf("containers after the request: got %d, want %d", len(after), wantCount)
			}
		})
	}
}

// A container is created with its labels, its networks and their aliases
// (F-175, F-186), the stop signal of its image where it names none
// (F-521), and an anonymous volume for a volume path of the image that no
// mount covers (F-128, F-669). It is in the state created, and nothing
// starts it, whatever its restart policy (F-085).
func TestContainerCreate_Properties(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	s.AddImage(Image{Volumes: []string{"/var/lib/data", "/cache"}, StopSignal: "SIGQUIT"}, webImage)
	network, err := s.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop-production-ingress", Internal: true})
	if err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	if _, err := s.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-data"}); err != nil {
		t.Fatalf("VolumeCreate: got %v, want no error", err)
	}
	labels := map[string]string{"dev.starshift.project": "shop", "dev.starshift.service": "web"}
	id, err := s.ContainerCreate(ctx, engine.ContainerSpec{
		Name:          "shop-production-web-20261229-143015-3f9a1c2b-k7q2",
		Image:         webImage,
		Labels:        labels,
		RestartPolicy: engine.RestartAlways,
		StopTimeout:   30 * time.Second,
		Networks:      []engine.Attachment{{Network: "shop-production-ingress", Aliases: []string{"web-20261229-143015-3f9a1c2b-k7q2"}}},
		Mounts:        []engine.Mount{{Type: engine.MountVolume, Source: "shop-production-data", Target: "/var/lib/data"}},
		Ports:         []engine.Port{{HostPort: 8080, ContainerPort: 80, Protocol: "tcp"}},
	})
	if err != nil {
		t.Fatalf("ContainerCreate: got %v, want no error", err)
	}
	labels["dev.starshift.service"] = "changed after the request"

	s.Clock().Advance(time.Hour)
	c := inspect(ctx, t, s, id)
	if c.State != engine.StateCreated {
		t.Errorf("state after an hour: got %q, want %q", c.State, engine.StateCreated)
	}
	if !c.StartedAt.IsZero() || !c.FinishedAt.IsZero() {
		t.Errorf("start time and finish time: got %v and %v, want the zero time for both", c.StartedAt, c.FinishedAt)
	}
	if got := c.Labels["dev.starshift.service"]; got != "web" {
		t.Errorf("label: got %q, want %q", got, "web")
	}
	if c.StopSignal != "SIGQUIT" || c.StopTimeout != 30*time.Second || c.RestartPolicy != engine.RestartAlways {
		t.Errorf("stop signal, stop timeout, restart policy: got %q, %v, %q, want SIGQUIT, 30s, always", c.StopSignal, c.StopTimeout, c.RestartPolicy)
	}
	// The identifier of a network is stated once the container was
	// started (F-790).
	wantNetworks := []engine.Attachment{{Network: "shop-production-ingress", Aliases: []string{"web-20261229-143015-3f9a1c2b-k7q2"}}}
	if len(c.Networks) != 1 || c.Networks[0].Network != wantNetworks[0].Network || c.Networks[0].NetworkID != "" ||
		!slices.Equal(c.Networks[0].Aliases, wantNetworks[0].Aliases) {
		t.Errorf("networks: got %v, want %v", c.Networks, wantNetworks)
	}
	expect(t, "ContainerStart", s.ContainerStart(ctx, id), wantOK)
	if started := inspect(ctx, t, s, id); len(started.Networks) != 1 || started.Networks[0].NetworkID != network {
		t.Errorf("networks after the start: got %v, want the identifier %s of the network", started.Networks, network)
	}
	if len(c.Mounts) != 2 || c.Mounts[0].Source != "shop-production-data" || c.Mounts[1].Target != "/cache" {
		t.Fatalf("mounts: got %v, want the named volume and an anonymous volume at /cache", c.Mounts)
	}
	anonymous, err := s.VolumeInspect(ctx, c.Mounts[1].Source)
	if err != nil {
		t.Fatalf("VolumeInspect of the anonymous volume: got %v, want no error", err)
	}
	if _, ok := anonymous.Labels[anonymousLabel]; !ok {
		t.Errorf("labels of the anonymous volume: got %v, want %s", anonymous.Labels, anonymousLabel)
	}
}

// A listing finds containers in every state by their labels and returns
// copies.
func TestContainerList(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	web := map[string]string{"dev.starshift.project": "shop", "dev.starshift.service": "web"}
	worker := map[string]string{"dev.starshift.project": "shop", "dev.starshift.service": "worker"}
	created := create(ctx, t, s, engine.ContainerSpec{Name: "web-a", Labels: web}, Process{})
	running := run(ctx, t, s, engine.ContainerSpec{Name: "web-b", Labels: web}, Process{})
	exited := run(ctx, t, s, engine.ContainerSpec{Name: "worker-a", Labels: worker}, Process{Exit: &Exit{Code: 3}})
	other := run(ctx, t, s, engine.ContainerSpec{Name: "unrelated"}, Process{})

	tests := []struct {
		name   string
		labels map[string]string
		want   []string
	}{
		{"every_container", nil, []string{created, running, exited, other}},
		{"one_label", map[string]string{"dev.starshift.project": "shop"}, []string{created, running, exited}},
		{"two_labels", web, []string{created, running}},
		{"other_value", map[string]string{"dev.starshift.service": "db"}, nil},
		{"missing_label", map[string]string{"dev.starshift.run": ""}, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			listed, err := s.ContainerList(ctx, test.labels)
			if err != nil {
				t.Fatalf("ContainerList: got %v, want no error", err)
			}
			var got []string
			for _, c := range listed {
				got = append(got, c.ID)
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("ContainerList(%v): got %v, want %v", test.labels, got, test.want)
			}
		})
	}

	listed, err := s.ContainerList(ctx, worker)
	if err != nil || len(listed) != 1 {
		t.Fatalf("ContainerList: got %v and %v, want one container", listed, err)
	}
	if listed[0].State != engine.StateExited {
		t.Errorf("state of the listed container: got %q, want %q", listed[0].State, engine.StateExited)
	}
	listed[0].Labels["dev.starshift.service"] = "changed"
	again, err := s.ContainerList(ctx, worker)
	if err != nil || len(again) != 1 {
		t.Errorf("ContainerList after a change of the answer: got %v and %v, want the container as before", again, err)
	}
}

// A start runs the process. Host ports are bound during the start
// (F-552), and a port in use leaves the container in the state created
// (F-558). A start of a container that was removed answers 404 (F-534).
func TestContainerStart(t *testing.T) {
	ctx := context.Background()
	port := engine.Port{HostPort: 5432, ContainerPort: 5432, Protocol: "tcp"}

	t.Run("runs", func(t *testing.T) {
		s := newServer(t)
		id := create(ctx, t, s, engine.ContainerSpec{Name: "web-a"}, Process{})
		s.Clock().Advance(time.Minute)
		expect(t, "ContainerStart", s.ContainerStart(ctx, id), wantOK)
		c := inspect(ctx, t, s, id)
		if c.State != engine.StateRunning || !c.StartedAt.Equal(s.Clock().Now()) {
			t.Errorf("state and start time: got %q and %v, want running and %v", c.State, c.StartedAt, s.Clock().Now())
		}
	})
	t.Run("port_of_a_running_container", func(t *testing.T) {
		s := newServer(t)
		run(ctx, t, s, engine.ContainerSpec{Name: "db-a", Ports: []engine.Port{port}}, Process{})
		id := create(ctx, t, s, engine.ContainerSpec{Name: "db-b", Ports: []engine.Port{port}}, Process{})
		expect(t, "ContainerStart", s.ContainerStart(ctx, id), wantResponse500)
		if got := stateOf(ctx, t, s, id); got != engine.StateCreated {
			t.Errorf("state after the failed start: got %q, want %q", got, engine.StateCreated)
		}
	})
	t.Run("port_of_a_container_that_has_exited", func(t *testing.T) {
		s := newServer(t)
		run(ctx, t, s, engine.ContainerSpec{Name: "db-a", Ports: []engine.Port{port}}, Process{Exit: &Exit{}})
		id := create(ctx, t, s, engine.ContainerSpec{Name: "db-b", Ports: []engine.Port{port}}, Process{})
		expect(t, "ContainerStart", s.ContainerStart(ctx, id), wantOK)
	})
	t.Run("port_of_another_program", func(t *testing.T) {
		s := newServer(t)
		s.BindPort(engine.Port{HostIP: "127.0.0.1", HostPort: 5432, Protocol: "tcp"})
		id := create(ctx, t, s, engine.ContainerSpec{Name: "db-b", Ports: []engine.Port{port}}, Process{})
		expect(t, "ContainerStart", s.ContainerStart(ctx, id), wantResponse500)
	})
	t.Run("removed_container", func(t *testing.T) {
		s := newServer(t)
		id := create(ctx, t, s, engine.ContainerSpec{Name: "web-a"}, Process{})
		expect(t, "ContainerRemove", s.ContainerRemove(ctx, id, engine.RemoveOptions{Force: true}), wantOK)
		expect(t, "ContainerStart", s.ContainerStart(ctx, id), wantNotFound)
	})
}

// The answers and effects of a kill request: 404 for an unknown
// container and 409 for one that does not run (F-672); the exit statuses
// 137 and 143 of a process that a signal ended (F-531); the reactions that
// a test scripts.
func TestContainerKill(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name      string
		process   Process
		start     bool
		signal    string
		want      string
		wantState engine.State
		wantCode  int
		// later is the state after ten more seconds.
		later engine.State
	}{
		{name: "created", signal: "SIGTERM", want: wantNotRunning, wantState: engine.StateCreated, later: engine.StateCreated},
		{name: "exited", process: Process{Exit: &Exit{Code: 2}}, start: true, signal: "SIGTERM", want: wantNotRunning, wantState: engine.StateExited, wantCode: 2, later: engine.StateExited},
		{name: "terminate_unhandled", start: true, signal: "SIGTERM", want: wantOK, wantState: engine.StateExited, wantCode: 143, later: engine.StateExited},
		{name: "kill", start: true, signal: "SIGKILL", want: wantOK, wantState: engine.StateExited, wantCode: 137, later: engine.StateExited},
		{name: "kill_of_a_process_that_ignores_terminate", process: Process{Signals: map[string]Reaction{"SIGTERM": {Ignore: true}}}, start: true, signal: "SIGKILL", want: wantOK, wantState: engine.StateExited, wantCode: 137, later: engine.StateExited},
		{name: "terminate_ignored", process: Process{Signals: map[string]Reaction{"SIGTERM": {Ignore: true}}}, start: true, signal: "SIGTERM", want: wantOK, wantState: engine.StateRunning, later: engine.StateRunning},
		{name: "terminate_handled_at_once", process: Process{Signals: map[string]Reaction{"SIGTERM": {Code: 0}}}, start: true, signal: "SIGTERM", want: wantOK, wantState: engine.StateExited, wantCode: 0, later: engine.StateExited},
		{name: "terminate_handled_after_a_time", process: Process{Signals: map[string]Reaction{"SIGTERM": {After: 5 * time.Second, Code: 7}}}, start: true, signal: "SIGTERM", want: wantOK, wantState: engine.StateRunning, later: engine.StateExited},
		{name: "other_signal_scripted", process: Process{Signals: map[string]Reaction{"SIGQUIT": {Code: 131}}}, start: true, signal: "SIGQUIT", want: wantOK, wantState: engine.StateExited, wantCode: 131, later: engine.StateExited},
		{name: "other_signal_without_a_script", start: true, signal: "SIGHUP", want: wantNotModelled, wantState: engine.StateRunning, later: engine.StateRunning},
		{name: "signal_without_its_prefix", start: true, signal: "TERM", want: wantNotModelled, wantState: engine.StateRunning, later: engine.StateRunning},
		{name: "kill_of_a_process_that_cannot_be_killed", process: Process{Unkillable: true}, start: true, signal: "SIGKILL", want: wantNotModelled, wantState: engine.StateRunning, later: engine.StateRunning},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			id := create(ctx, t, s, engine.ContainerSpec{Name: "web-a"}, test.process)
			if test.start {
				expect(t, "ContainerStart", s.ContainerStart(ctx, id), wantOK)
				s.Clock().Advance(time.Second)
			}
			expect(t, "ContainerKill", s.ContainerKill(ctx, id, test.signal), test.want)
			c := inspect(ctx, t, s, id)
			if c.State != test.wantState || c.ExitCode != test.wantCode {
				t.Errorf("state and exit status: got %q and %d, want %q and %d", c.State, c.ExitCode, test.wantState, test.wantCode)
			}
			s.Clock().Advance(10 * time.Second)
			if got := stateOf(ctx, t, s, id); got != test.later {
				t.Errorf("state ten seconds later: got %q, want %q", got, test.later)
			}
		})
	}
	t.Run("unknown", func(t *testing.T) {
		s := newServer(t)
		expect(t, "ContainerKill", s.ContainerKill(ctx, "4f1c", "SIGTERM"), wantNotFound)
	})
}

// A wait returns at once for a container that does not run, also for one
// that was never started (F-530). For a container that runs it returns
// the exit status when the process has ended. When its deadline passes
// first, only the observation ends (F-512). No wait takes real time.
func TestContainerWait(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		process Process
		start   bool
		signal  string
		timeout time.Duration
		want    string
		code    int
		// passed is the time on the clock that the wait took.
		passed    time.Duration
		wantState engine.State
	}{
		{name: "created", want: wantOK, wantState: engine.StateCreated},
		{name: "exited", process: Process{Exit: &Exit{Code: 4}}, start: true, want: wantOK, code: 4, wantState: engine.StateExited},
		{name: "ends_by_itself", process: Process{Exit: &Exit{After: 40 * time.Second, Code: 5}}, start: true, want: wantOK, code: 5, passed: 40 * time.Second, wantState: engine.StateExited},
		{name: "ends_after_its_stop_signal", process: Process{Signals: map[string]Reaction{"SIGTERM": {After: 3 * time.Second}}}, start: true, signal: "SIGTERM", timeout: 30 * time.Second, want: wantOK, passed: 3 * time.Second, wantState: engine.StateExited},
		{name: "ends_at_the_deadline", process: Process{Signals: map[string]Reaction{"SIGTERM": {After: 30 * time.Second, Code: 1}}}, start: true, signal: "SIGTERM", timeout: 30 * time.Second, want: wantOK, code: 1, passed: 30 * time.Second, wantState: engine.StateExited},
		{name: "ends_after_the_deadline", process: Process{Signals: map[string]Reaction{"SIGTERM": {After: 45 * time.Second}}}, start: true, signal: "SIGTERM", timeout: 30 * time.Second, want: wantNoAnswer, passed: 30 * time.Second, wantState: engine.StateRunning},
		{name: "ignores_its_stop_signal", process: Process{Signals: map[string]Reaction{"SIGTERM": {Ignore: true}}}, start: true, signal: "SIGTERM", timeout: 30 * time.Second, want: wantNoAnswer, passed: 30 * time.Second, wantState: engine.StateRunning},
		{name: "never_ends_and_no_deadline", start: true, want: wantOtherFailure, wantState: engine.StateRunning},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			id := create(ctx, t, s, engine.ContainerSpec{Name: "web-a"}, test.process)
			if test.start {
				expect(t, "ContainerStart", s.ContainerStart(ctx, id), wantOK)
			}
			if test.signal != "" {
				expect(t, "ContainerKill", s.ContainerKill(ctx, id, test.signal), wantOK)
			}
			waitCtx := ctx
			if test.timeout != 0 {
				var cancel context.CancelFunc
				waitCtx, cancel = s.Clock().WithTimeout(ctx, test.timeout)
				defer cancel()
			}
			before := s.Clock().Now()
			began := time.Now()
			code, err := s.ContainerWait(waitCtx, id)
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("real time of the wait: got %v, want none", took)
			}
			expect(t, "ContainerWait", err, test.want)
			if test.want == wantNoAnswer && !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("ContainerWait: got %v, want an error that wraps context.DeadlineExceeded", err)
			}
			if test.want == wantOtherFailure && !errors.Is(err, ErrNoEnd) {
				t.Errorf("ContainerWait: got %v, want ErrNoEnd", err)
			}
			if code != test.code {
				t.Errorf("exit status: got %d, want %d", code, test.code)
			}
			if got := s.Clock().Now().Sub(before); got != test.passed {
				t.Errorf("time on the clock: got %v, want %v", got, test.passed)
			}
			if got := stateOf(ctx, t, s, id); got != test.wantState {
				t.Errorf("state after the wait: got %q, want %q", got, test.wantState)
			}
		})
	}
}

// The state, the exit status and the start time of a container that has
// exited stay readable (F-121). The health is starting until the check
// gives its result (F-123).
func TestContainerInspect_StateAndHealth(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		process Process
		after   time.Duration
		want    engine.Health
	}{
		{"no_health_check", Process{}, time.Minute, engine.HealthNone},
		{"before_the_first_result", Process{Health: engine.HealthHealthy, HealthAfter: 5 * time.Second}, 4 * time.Second, engine.HealthStarting},
		{"healthy", Process{Health: engine.HealthHealthy, HealthAfter: 5 * time.Second}, 5 * time.Second, engine.HealthHealthy},
		{"unhealthy", Process{Health: engine.HealthUnhealthy, HealthAfter: 90 * time.Second}, 2 * time.Minute, engine.HealthUnhealthy},
		{"never_leaves_starting", Process{Health: engine.HealthStarting}, time.Hour, engine.HealthStarting},
		{"exited_before_the_first_result", Process{Health: engine.HealthHealthy, HealthAfter: 5 * time.Second, Exit: &Exit{After: time.Second, Code: 1}}, time.Minute, engine.HealthStarting},
		{"exited_while_healthy", Process{Health: engine.HealthHealthy, HealthAfter: 5 * time.Second, Exit: &Exit{After: 10 * time.Second, Code: 1}}, time.Minute, engine.HealthHealthy},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			started := s.Clock().Now()
			id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a"}, test.process)
			s.Clock().Advance(test.after)
			c := inspect(ctx, t, s, id)
			if c.Health != test.want {
				t.Errorf("health after %v: got %q, want %q", test.after, c.Health, test.want)
			}
			if !c.StartedAt.Equal(started) {
				t.Errorf("start time: got %v, want %v", c.StartedAt, started)
			}
			if exit := test.process.Exit; exit != nil && (c.State != engine.StateExited || c.ExitCode != exit.Code) {
				t.Errorf("state and exit status: got %q and %d, want exited and %d", c.State, c.ExitCode, exit.Code)
			}
			// F-121: an exited container states when its process ended, and
			// a container whose process runs states no such time.
			switch exit := test.process.Exit; {
			case exit != nil && !c.FinishedAt.Equal(started.Add(exit.After)):
				t.Errorf("finish time: got %v, want %v", c.FinishedAt, started.Add(exit.After))
			case exit == nil && !c.FinishedAt.IsZero():
				t.Errorf("finish time of a container that runs: got %v, want the zero time", c.FinishedAt)
			}
		})
	}
}

// A container keeps what it was created with, and an inspection returns
// it: what it runs and its environment (F-147), its host name, its init
// process (F-099), its health check (F-125), its resources (F-135, F-136),
// its security settings (F-138, F-140), its logging configuration (F-131)
// and its file systems in memory (F-129). The inspected value shares
// nothing with the request.
func TestContainerInspect_Definition(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	s.AddImage(Image{}, webImage)
	spec := engine.ContainerSpec{
		Name:        "shop-production-worker-a",
		Image:       webImage,
		Entrypoint:  []string{"/bin/wrapper"},
		Command:     []string{"bin/worker", "--queue", "a b"},
		WorkingDir:  "/app",
		Environment: []engine.Variable{{Name: "QUEUES", Value: "default"}, {Name: "PRICE_FORMAT", Value: "$%.2f"}},
		User:        "1000:1000",
		Hostname:    "worker",
		Init:        true,
		HealthCheck: engine.HealthCheck{
			Command: []string{"pg_isready", "-U", "app"}, Interval: 30 * time.Second, Timeout: 5 * time.Second,
			Retries: 3, StartPeriod: 30 * time.Second, StartInterval: time.Second,
		},
		RestartPolicy: engine.RestartUnlessStopped,
		StopSignal:    "SIGQUIT",
		StopTimeout:   2 * time.Minute,
		Resources:     engine.Resources{Memory: 536870912, NanoCPUs: 1500000000, PidsLimit: 4096},
		Security: engine.Security{
			NoNewPrivileges: true, CapDrop: []string{"ALL"}, CapAdd: []string{"CHOWN"}, ReadOnly: true, PIDMode: engine.PIDModeHost,
			Sysctls: map[string]string{"net.ipv4.ip_unprivileged_port_start": "0"},
		},
		Logging: engine.Logging{Driver: "local", Options: map[string]string{"max-size": "20m", "max-file": "5", "compress": "true"}},
		Mounts:  []engine.Mount{{Type: engine.MountTmpfs, Target: "/tmp", Size: 1 << 20}},
	}
	id, err := s.ContainerCreate(ctx, spec)
	if err != nil {
		t.Fatalf("ContainerCreate: got %v, want no error", err)
	}
	want := engine.Container{
		Entrypoint: spec.Entrypoint, Command: spec.Command, WorkingDir: spec.WorkingDir, Environment: spec.Environment, User: spec.User,
		Hostname: spec.Hostname, Init: spec.Init, HealthCheck: spec.HealthCheck, Resources: spec.Resources, Security: spec.Security,
		Logging: spec.Logging,
	}
	got := inspect(ctx, t, s, id)
	kept := engine.Container{
		Entrypoint: got.Entrypoint, Command: got.Command, WorkingDir: got.WorkingDir, Environment: got.Environment, User: got.User,
		Hostname: got.Hostname, Init: got.Init, HealthCheck: got.HealthCheck, Resources: got.Resources, Security: got.Security,
		Logging: got.Logging,
	}
	if !reflect.DeepEqual(kept, want) {
		t.Errorf("inspected definition:\ngot  %+v\nwant %+v", kept, want)
	}
	if !slices.Equal(got.Mounts, spec.Mounts) {
		t.Errorf("mounts: got %+v, want %+v", got.Mounts, spec.Mounts)
	}

	// A change of the request or of an inspected value does not reach the
	// container.
	spec.Command[0] = "changed"
	spec.Environment[0].Value = "changed"
	spec.Security.CapDrop[0] = "changed"
	spec.Logging.Options["max-size"] = "changed"
	got.Entrypoint[0] = "changed"
	got.HealthCheck.Command[0] = "changed"
	got.Logging.Options["max-file"] = "changed"
	again := inspect(ctx, t, s, id)
	for what, text := range map[string]string{
		"command":     again.Command[0],
		"environment": again.Environment[0].Value,
		"cap_drop":    again.Security.CapDrop[0],
		"max-size":    again.Logging.Options["max-size"],
		"entrypoint":  again.Entrypoint[0],
		"health":      again.HealthCheck.Command[0],
		"max-file":    again.Logging.Options["max-file"],
	} {
		if text == "changed" {
			t.Errorf("%s after a change outside the model: got the changed value, want the value of the creation", what)
		}
	}
}

// An entry point that is an empty list removes the entry point of the
// image, and one that is nil leaves it: an inspection tells the two
// apart.
func TestContainerInspect_Entrypoint(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	s.AddImage(Image{}, webImage)
	removed := inspect(ctx, t, s, create(ctx, t, s, engine.ContainerSpec{Name: "web-a", Image: webImage, Entrypoint: []string{}}, Process{}))
	if removed.Entrypoint == nil || len(removed.Entrypoint) != 0 {
		t.Errorf("entry point of a creation with an empty list: got %#v, want an empty list that is not nil", removed.Entrypoint)
	}
	untouched := inspect(ctx, t, s, create(ctx, t, s, engine.ContainerSpec{Name: "web-b", Image: webImage}, Process{}))
	if untouched.Entrypoint != nil {
		t.Errorf("entry point of a creation without one: got %#v, want nil", untouched.Entrypoint)
	}
}

// The health check that a container is created with decides whether it
// has one: turned off, it has none whatever its image does (F-125); with
// a command of its own it has one also on an image without a health
// check, and its state is starting until a check passes (F-123).
func TestContainerInspect_HealthCheckOfTheContainer(t *testing.T) {
	ctx := context.Background()
	command := engine.HealthCheck{Command: []string{"true"}}
	tests := []struct {
		name    string
		check   engine.HealthCheck
		process Process
		want    engine.Health
	}{
		{"turned_off_on_an_image_with_a_check", engine.HealthCheck{Disable: true}, Process{Health: engine.HealthHealthy}, engine.HealthNone},
		{"turned_off_on_an_image_without_a_check", engine.HealthCheck{Disable: true}, Process{}, engine.HealthNone},
		{"command_on_an_image_without_a_check", command, Process{}, engine.HealthStarting},
		{"command_with_a_scripted_result", command, Process{Health: engine.HealthHealthy, HealthAfter: 5 * time.Second}, engine.HealthHealthy},
		{"timing_only_on_an_image_without_a_check", engine.HealthCheck{Interval: time.Second}, Process{}, engine.HealthNone},
		{"timing_only_on_an_image_with_a_check", engine.HealthCheck{StartPeriod: time.Minute}, Process{Health: engine.HealthHealthy}, engine.HealthHealthy},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a", HealthCheck: test.check}, test.process)
			s.Clock().Advance(time.Minute)
			if got := inspect(ctx, t, s, id).Health; got != test.want {
				t.Errorf("health: got %q, want %q", got, test.want)
			}
		})
	}
}

// The answers of a removal: 404 for an unknown container and 409 without
// force for one that runs (F-656); with force one request kills and
// removes (F-658), and a later start finds nothing (F-534). When the
// process cannot be killed, the answer is 500 and the container stays
// (F-658).
func TestContainerRemove_Answers(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		process Process
		start   bool
		force   bool
		want    string
		gone    bool
	}{
		{name: "created", want: wantOK, gone: true},
		{name: "exited", process: Process{Exit: &Exit{}}, start: true, want: wantOK, gone: true},
		{name: "running_without_force", start: true, want: wantRunning},
		{name: "running_with_force", start: true, force: true, want: wantOK, gone: true},
		{name: "ignores_its_stop_signal_with_force", process: Process{Signals: map[string]Reaction{"SIGTERM": {Ignore: true}}}, start: true, force: true, want: wantOK, gone: true},
		{name: "cannot_be_killed", process: Process{Unkillable: true}, start: true, force: true, want: wantResponse500},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			id := create(ctx, t, s, engine.ContainerSpec{Name: "web-a"}, test.process)
			if test.start {
				expect(t, "ContainerStart", s.ContainerStart(ctx, id), wantOK)
			}
			expect(t, "ContainerRemove", s.ContainerRemove(ctx, id, engine.RemoveOptions{Force: test.force}), test.want)
			if got := !exists(ctx, t, s, id); got != test.gone {
				t.Errorf("container is gone: got %t, want %t", got, test.gone)
			}
			if test.gone {
				expect(t, "ContainerRemove again", s.ContainerRemove(ctx, id, engine.RemoveOptions{Force: true}), wantNotFound)
				expect(t, "ContainerKill afterwards", s.ContainerKill(ctx, id, "SIGTERM"), wantNotFound)
				_, err := s.ContainerCreate(ctx, engine.ContainerSpec{Name: "web-a", Image: inspectImage(t, s)})
				expect(t, "ContainerCreate under the freed name", err, wantOK)
			}
		})
	}
}

// inspectImage returns a reference of an image that the server holds.
func inspectImage(t *testing.T, s *Server) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for reference := range s.images {
		return reference
	}
	t.Fatal("images of the server: got none, want one")
	return ""
}

// A removal with volumes removes the anonymous volumes of the container
// only: a named volume stays, and so does an anonymous volume that another
// container references (F-654). Without the option every volume stays.
func TestContainerRemove_Volumes(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		volumes bool
		shared  bool
		want    []string
	}{
		{"with_volumes", true, false, []string{"shop-production-data"}},
		{"without_volumes", false, false, []string{"shop-production-data", "anonymous"}},
		{"anonymous_volume_in_use_elsewhere", true, true, []string{"shop-production-data", "anonymous"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			s.AddImage(Image{Volumes: []string{"/cache"}}, webImage)
			if _, err := s.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-data"}); err != nil {
				t.Fatalf("VolumeCreate: got %v, want no error", err)
			}
			id := create(ctx, t, s, engine.ContainerSpec{
				Name:   "db-a",
				Image:  webImage,
				Mounts: []engine.Mount{{Type: engine.MountVolume, Source: "shop-production-data", Target: "/var/lib/data"}},
			}, Process{})
			anonymous := inspect(ctx, t, s, id).Mounts[1].Source
			if test.shared {
				create(ctx, t, s, engine.ContainerSpec{
					Name:   "db-b",
					Image:  webImage,
					Mounts: []engine.Mount{{Type: engine.MountVolume, Source: anonymous, Target: "/cache"}},
				}, Process{})
			}
			expect(t, "ContainerRemove", s.ContainerRemove(ctx, id, engine.RemoveOptions{Force: true, Volumes: test.volumes}), wantOK)
			volumes, err := s.VolumeList(ctx, nil)
			if err != nil {
				t.Fatalf("VolumeList: got %v, want no error", err)
			}
			var got []string
			for _, v := range volumes {
				if v.Name == anonymous {
					got = append(got, "anonymous")
				} else {
					got = append(got, v.Name)
				}
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("volumes after the removal: got %v, want %v", got, test.want)
			}
		})
	}
}

// The log of a container is readable while it runs and after it has
// stopped (F-673), with the timestamps of the engine. A logging driver
// that cannot be read answers 501 (F-674).
func TestContainerLogs(t *testing.T) {
	ctx := context.Background()
	process := Process{Output: []string{"listening on :8080", "ready"}, Exit: &Exit{After: time.Minute, Code: 1}}
	tests := []struct {
		name    string
		options Options
		after   time.Duration
		tail    int
		want    string
		lines   []string
	}{
		{name: "running", tail: 200, want: wantOK, lines: []string{"listening on :8080", "ready"}},
		{name: "stopped", after: 2 * time.Minute, tail: 200, want: wantOK, lines: []string{"listening on :8080", "ready"}},
		{name: "tail_of_one_line", tail: 1, want: wantOK, lines: []string{"ready"}},
		{name: "tail_of_no_line", tail: 0, want: wantNotModelled},
		{name: "driver_that_cannot_be_read", options: Options{UnreadableLogs: true}, tail: 200, want: wantResponse501},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := New(t, NewClock(), test.options)
			id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a"}, process)
			s.Clock().Advance(test.after)
			log, err := s.ContainerLogs(ctx, id, test.tail)
			expect(t, "ContainerLogs", err, test.want)
			var got []string
			for _, line := range strings.Split(strings.TrimSuffix(string(log), "\n"), "\n") {
				if line == "" {
					continue
				}
				stamp, text, ok := strings.Cut(line, " ")
				if _, err := time.Parse(time.RFC3339Nano, stamp); !ok || err != nil {
					t.Errorf("line %q: got no timestamp of the engine, want one", line)
				}
				got = append(got, text)
			}
			if !slices.Equal(got, test.lines) {
				t.Errorf("lines: got %q, want %q", got, test.lines)
			}
		})
	}
}

// A followed log is copied from its beginning, without the timestamps of
// the engine, and the request returns when the container does not run:
// at once for a container that has stopped (F-673), and at the end of the
// process for one that runs (F-985). When its deadline passes first, only
// the copy ends, and the container runs on (F-986). A logging driver that
// cannot be read answers 501 (F-674). No request takes real time.
func TestContainerFollow(t *testing.T) {
	ctx := context.Background()
	lines := []string{"listening on :8080", "ready"}
	tests := []struct {
		name    string
		options Options
		process Process
		after   time.Duration
		timeout time.Duration
		want    string
		// passed is the time on the clock that the request took.
		passed    time.Duration
		wantState engine.State
	}{
		{name: "ends_by_itself", process: Process{Output: lines, Exit: &Exit{After: time.Minute, Code: 3}}, want: wantOK, passed: time.Minute, wantState: engine.StateExited},
		{name: "stopped", process: Process{Output: lines, Exit: &Exit{After: time.Minute, Code: 3}}, after: 2 * time.Minute, want: wantOK, wantState: engine.StateExited},
		{name: "deadline_passes_first", process: Process{Output: lines, Exit: &Exit{After: time.Minute}}, timeout: 10 * time.Second, want: wantNoAnswer, passed: 10 * time.Second, wantState: engine.StateRunning},
		{name: "never_ends_and_no_deadline", process: Process{Output: lines}, want: wantOtherFailure, wantState: engine.StateRunning},
		{name: "driver_that_cannot_be_read", options: Options{UnreadableLogs: true}, process: Process{Output: lines}, want: wantResponse501, wantState: engine.StateRunning},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := New(t, NewClock(), test.options)
			id := run(ctx, t, s, engine.ContainerSpec{Name: "task-a"}, test.process)
			s.Clock().Advance(test.after)
			followCtx := ctx
			if test.timeout != 0 {
				var cancel context.CancelFunc
				followCtx, cancel = s.Clock().WithTimeout(ctx, test.timeout)
				defer cancel()
			}
			before := s.Clock().Now()
			began := time.Now()
			var stdout, stderr strings.Builder
			err := s.ContainerFollow(followCtx, id, engine.Streams{Stdout: &stdout, Stderr: &stderr})
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("real time of the request: got %v, want none", took)
			}
			expect(t, "ContainerFollow", err, test.want)
			if test.want == wantNoAnswer && !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("ContainerFollow: got %v, want an error that wraps context.DeadlineExceeded", err)
			}
			if test.want == wantOtherFailure && !errors.Is(err, ErrNoEnd) {
				t.Errorf("ContainerFollow: got %v, want ErrNoEnd", err)
			}
			if want := strings.Join(lines, "\n") + "\n"; test.want != wantResponse501 && (stdout.String() != want || stderr.Len() != 0) {
				t.Errorf("copied log: got %q and %q, want %q on the standard output and nothing else", stdout.String(), stderr.String(), want)
			}
			if got := s.Clock().Now().Sub(before); got != test.passed {
				t.Errorf("time on the clock: got %v, want %v", got, test.passed)
			}
			if got := stateOf(ctx, t, s, id); got != test.wantState {
				t.Errorf("state of the container: got %q, want %q", got, test.wantState)
			}
		})
	}
	t.Run("stream_that_fails", func(t *testing.T) {
		s := newServer(t)
		id := run(ctx, t, s, engine.ContainerSpec{Name: "task-a"}, Process{Output: lines, Exit: &Exit{After: time.Minute}})
		failed := errors.New("the stream of the test takes nothing")
		err := s.ContainerFollow(ctx, id, engine.Streams{Stdout: writerFunc(func([]byte) (int, error) { return 0, failed })})
		if !errors.Is(err, failed) {
			t.Errorf("ContainerFollow to a stream that fails: got %v, want the error of the stream", err)
		}
	})
}

// writerFunc is a function as a writer.
type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// A path is described as the image scripts it: a symbolic link as the
// link itself (F-076, F-077). An archive is accepted for a directory,
// also before the first start (F-069) and after the container stopped
// (F-070); another file refuses it (F-075).
func TestContainerStatPathAndUpload(t *testing.T) {
	ctx := context.Background()
	paths := map[string]engine.PathStat{
		"/run/secrets": {Name: "secrets", Mode: fs.ModeDir | 0o755},
		"/etc/app":     {Name: "app", Mode: fs.ModeSymlink | 0o777, LinkTarget: "/data/app"},
		"/etc/passwd":  {Name: "passwd", Mode: 0o644},
	}
	tests := []struct {
		name  string
		start bool
		path  string
		stat  string
		link  string
		put   string
	}{
		{name: "directory_before_the_first_start", path: "/run/secrets", stat: wantOK, put: wantOK},
		{name: "directory_after_the_exit", start: true, path: "/run/secrets", stat: wantOK, put: wantOK},
		{name: "symbolic_link", path: "/etc/app", stat: wantOK, link: "/data/app", put: wantResponse400},
		{name: "regular_file", path: "/etc/passwd", stat: wantOK, put: wantResponse400},
		{name: "path_without_a_script", path: "/srv", stat: wantNotModelled, put: wantNotModelled},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			s.AddImage(Image{Paths: paths, Process: Process{Exit: &Exit{}}}, webImage)
			id := create(ctx, t, s, engine.ContainerSpec{Name: "web-a", Image: webImage}, Process{})
			if test.start {
				expect(t, "ContainerStart", s.ContainerStart(ctx, id), wantOK)
			}
			stat, err := s.ContainerStatPath(ctx, id, test.path)
			expect(t, "ContainerStatPath", err, test.stat)
			if stat.LinkTarget != test.link || (test.link != "") != (stat.Mode&fs.ModeSymlink != 0) {
				t.Errorf("link target and mode: got %q and %v, want %q", stat.LinkTarget, stat.Mode, test.link)
			}
			archive := []byte("tar archive")
			expect(t, "ContainerUpload", s.ContainerUpload(ctx, id, test.path, bytes.NewReader(archive)), test.put)
			uploads := s.Uploads(id)
			if test.put != wantOK {
				if len(uploads) != 0 {
					t.Errorf("uploads: got %d, want none", len(uploads))
				}
				return
			}
			if len(uploads) != 1 || uploads[0].Path != test.path || !bytes.Equal(uploads[0].Archive, archive) {
				t.Errorf("uploads: got %v, want the archive at %s", uploads, test.path)
			}
		})
	}
}
