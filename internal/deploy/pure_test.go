package deploy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// namespace returns the namespace of the tests.
func namespace(t *testing.T) state.Namespace {
	t.Helper()
	n, err := state.NewNamespace(project, environment)
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	return n
}

func TestSuffixFrom(t *testing.T) {
	tests := []struct {
		name   string
		random []byte
		want   string
	}{
		{name: "first_characters", random: []byte{0, 1, 2, 3}, want: "abcd"},
		{name: "digits", random: []byte{26, 27, 34, 35}, want: "0189"},
		{name: "second_round_of_the_alphabet", random: []byte{36, 37, 251, 250}, want: "ab98"},
		{name: "unfair_bytes_left_out", random: []byte{252, 0, 253, 1, 254, 2, 255, 3}, want: "abcd"},
		{name: "stops_after_four_characters", random: []byte{0, 0, 0, 0, 1, 1}, want: "aaaa"},
		{name: "too_few_usable_bytes", random: []byte{0, 255, 255, 1}, want: "ab"},
		{name: "no_bytes", random: nil, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := suffixFrom(tt.random); got != tt.want {
				t.Errorf("suffixFrom(%v): got %q, want %q", tt.random, got, tt.want)
			}
		})
	}
}

// Spec: SVC-012
func TestContainerName(t *testing.T) {
	long, err := state.NewNamespace(strings.Repeat("p", 32), strings.Repeat("e", 32))
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	tests := []struct {
		name   string
		target Target
		want   string
	}{
		{name: "example_of_the_design", target: Target{Namespace: namespace(t), Name: "worker"}, want: "shop-production-worker-20261229-143015-3f9a1c2b-k7q2"},
		{
			name:   "longest_names",
			target: Target{Namespace: long, Name: strings.Repeat("s", 32)},
			want:   strings.Repeat("p", 32) + "-" + strings.Repeat("e", 32) + "-" + strings.Repeat("s", 32) + "-20261229-143015-3f9a1c2b-k7q2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := containerName(tt.target, newRelease, "k7q2")
			if got != tt.want {
				t.Errorf("containerName: got %q, want %q", got, tt.want)
			}
			if len(got) > 128 {
				t.Errorf("length of the container name: got %d, want at most 128", len(got))
			}
		})
	}
}

func TestSameImage(t *testing.T) {
	const digest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	tests := []struct {
		name string
		a, b string
		want bool
	}{
		{name: "same_reference", a: "registry.example.com/shop/web@" + digest, b: "registry.example.com/shop/web@" + digest, want: true},
		{name: "same_digest_from_another_registry", a: "registry.example.com/shop/web@" + digest, b: "127.0.0.1:5000/shop/web@" + digest, want: true},
		{name: "other_digest", a: oldImage, b: newImage, want: false},
		{name: "one_without_a_digest", a: "registry.example.com/shop/web:1.4.0", b: "registry.example.com/shop/web@" + digest, want: false},
		{name: "same_tag", a: "registry.example.com/shop/web:1.4.0", b: "registry.example.com/shop/web:1.4.0", want: true},
		{name: "other_tag", a: "registry.example.com/shop/web:1.4.0", b: "registry.example.com/shop/web:1.4.1", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sameImage(tt.a, tt.b); got != tt.want {
				t.Errorf("sameImage(%q, %q): got %t, want %t", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

// Spec: DAT-028
func TestSameStorage(t *testing.T) {
	volume := func(name string) engine.Mount { return engine.Mount{Type: engine.MountVolume, Source: name} }
	bind := func(source string) engine.Mount { return engine.Mount{Type: engine.MountBind, Source: source} }
	tests := []struct {
		name string
		a, b engine.Mount
		want bool
	}{
		{name: "same_volume", a: volume("shop-production-uploads"), b: volume("shop-production-uploads"), want: true},
		{name: "other_volume", a: volume("shop-production-uploads"), b: volume("shop-production-cache"), want: false},
		{name: "same_bind_source", a: bind("/srv/data"), b: bind("/srv/data"), want: true},
		{name: "bind_source_inside_the_other", a: bind("/srv/data/reports"), b: bind("/srv/data"), want: true},
		{name: "bind_source_around_the_other", a: bind("/srv/data"), b: bind("/srv/data/reports"), want: true},
		{name: "trailing_slash", a: bind("/srv/data/"), b: bind("/srv/data"), want: true},
		{name: "path_with_dots", a: bind("/srv/data/../data/reports"), b: bind("/srv/data"), want: true},
		{name: "root_contains_every_path", a: bind("/"), b: bind("/srv/data"), want: true},
		{name: "sibling_with_the_same_beginning", a: bind("/srv/data"), b: bind("/srv/database"), want: false},
		{name: "other_bind_source", a: bind("/srv/data"), b: bind("/var/log"), want: false},
		{name: "volume_and_bind_of_the_same_text", a: volume("/srv/data"), b: bind("/srv/data"), want: false},
		{name: "tmpfs", a: engine.Mount{Type: engine.MountTmpfs}, b: engine.Mount{Type: engine.MountTmpfs}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sameStorage(tt.a, tt.b); got != tt.want {
				t.Errorf("sameStorage(%+v, %+v): got %t, want %t", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

func TestService_Validate(t *testing.T) {
	valid := func() Service {
		former := oldDefinition()
		return Service{Target: Target{Namespace: namespace(t), Name: serviceName}, Mode: StartFirst, Definition: newDefinition(), Former: &former}
	}
	tests := []struct {
		name   string
		change func(s *Service)
		// want is the field that the error names, or empty for a valid
		// input.
		want string
	}{
		{name: "valid", change: func(*Service) {}},
		{name: "valid_stop_first", change: func(s *Service) { s.Mode = StopFirst }},
		{name: "valid_without_a_former_definition", change: func(s *Service) { s.Former = nil }},
		{name: "valid_running_period", change: func(s *Service) {
			s.Definition.Readiness = Readiness{Check: CheckRunning, Timeout: 30 * time.Second, StablePeriod: 10 * time.Second}
		}},
		{name: "namespace_without_names", change: func(s *Service) { s.Namespace = state.Namespace{} }, want: "namespace"},
		{name: "service_name_with_a_dot", change: func(s *Service) { s.Name = "worker.next" }, want: "service"},
		{name: "service_name_that_leaves_the_directory", change: func(s *Service) { s.Name = "../worker" }, want: "service"},
		{name: "no_mode", change: func(s *Service) { s.Mode = "" }, want: "mode"},
		{name: "mode_of_the_configuration", change: func(s *Service) { s.Mode = "overlap" }, want: "mode"},
		{name: "release_without_its_form", change: func(s *Service) { s.Definition.Release = "v1" }, want: "definition"},
		{name: "no_image", change: func(s *Service) { s.Definition.Image = "" }, want: "definition"},
		{name: "no_definition_hash", change: func(s *Service) { s.Definition.Hash = "" }, want: "definition"},
		{name: "no_restart_policy", change: func(s *Service) { s.Definition.RestartPolicy = "" }, want: "definition"},
		{name: "no_stop_timeout", change: func(s *Service) { s.Definition.StopTimeout = 0 }, want: "definition"},
		{name: "no_readiness_timeout", change: func(s *Service) { s.Definition.Readiness.Timeout = 0 }, want: "definition"},
		{name: "no_readiness_check", change: func(s *Service) { s.Definition.Readiness.Check = 0 }, want: "definition"},
		{name: "running_period_without_a_period", change: func(s *Service) {
			s.Definition.Readiness = Readiness{Check: CheckRunning, Timeout: 30 * time.Second}
		}, want: "definition"},
		{name: "running_period_as_long_as_the_timeout", change: func(s *Service) {
			s.Definition.Readiness = Readiness{Check: CheckRunning, Timeout: 30 * time.Second, StablePeriod: 30 * time.Second}
		}, want: "definition"},
		{name: "label_of_the_reserved_namespace", change: func(s *Service) {
			s.Definition.Labels = map[string]string{"dev.starshift.release": "custom"}
		}, want: "definition"},
		{name: "former_definition_without_an_image", change: func(s *Service) { s.Former.Image = "" }, want: "former definition"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := valid()
			tt.change(&s)
			err := s.validate()
			var refused *InputError
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("validate: got %v, want no error", err)
			case tt.want != "" && (!errors.As(err, &refused) || refused.Field != tt.want):
				t.Errorf("validate: got %v, want an InputError for the field %q", err, tt.want)
			}
		})
	}
}

// Spec: SVC-013, SVC-014, SVC-026, SVC-028, REL-007
func TestDefinition_Spec(t *testing.T) {
	target := Target{Namespace: namespace(t), Name: serviceName}
	base := newDefinition()
	base.Command = []string{"worker", "--queue", "mail"}
	base.StopSignal = "SIGQUIT"
	base.StopTimeout = 2 * time.Minute
	base.Labels = map[string]string{"com.example.team": "storefront", "prometheus.scrape": "true"}
	base.Networks = []engine.Attachment{{Network: "shop-production-default", Aliases: []string{serviceName}}}
	base.Mounts = []Mount{{Mount: engine.Mount{Type: engine.MountVolume, Source: "shop-production-uploads", Target: "/uploads"}, Shared: true}}
	base.Ports = []engine.Port{{HostPort: 5000, ContainerPort: 5000, Protocol: "tcp"}}

	t.Run("properties", func(t *testing.T) {
		spec := base.spec(target, "shop-production-worker-20261229-143015-3f9a1c2b-k7q2", operationOf(7))
		wantLabels := map[string]string{
			"com.example.team":          "storefront",
			"prometheus.scrape":         "true",
			"dev.starshift.project":     project,
			"dev.starshift.environment": environment,
			"dev.starshift.service":     serviceName,
			"dev.starshift.release":     newRelease,
			"dev.starshift.config-hash": newHash,
			"dev.starshift.operation":   operationOf(7),
		}
		if !maps.Equal(spec.Labels, wantLabels) {
			t.Errorf("labels: got %v, want %v", spec.Labels, wantLabels)
		}
		for name, value := range spec.Labels {
			if value == "" {
				t.Errorf("label %s: got an empty value, want a label that does not apply to be absent", name)
			}
		}
		checks := []struct {
			name      string
			got, want any
		}{
			{"name", spec.Name, "shop-production-worker-20261229-143015-3f9a1c2b-k7q2"},
			{"image", spec.Image, newImage},
			{"host name", spec.Hostname, serviceName},
			{"restart policy", spec.RestartPolicy, engine.RestartUnlessStopped},
			{"stop signal", spec.StopSignal, "SIGQUIT"},
			{"stop timeout", spec.StopTimeout, 2 * time.Minute},
			{"command", strings.Join(spec.Command, " "), "worker --queue mail"},
			{"networks", len(spec.Networks), 1},
			{"mounts", len(spec.Mounts), 1},
			{"mount source", spec.Mounts[0].Source, "shop-production-uploads"},
			{"ports", len(spec.Ports), 1},
		}
		for _, check := range checks {
			if check.got != check.want {
				t.Errorf("%s: got %v, want %v", check.name, check.got, check.want)
			}
		}
	})
	t.Run("explicit_host_name", func(t *testing.T) {
		d := base
		d.Hostname = "main-node"
		if got := d.spec(target, "name", operationOf(7)).Hostname; got != "main-node" {
			t.Errorf("host name: got %q, want %q", got, "main-node")
		}
	})
	t.Run("two_releases_have_the_same_host_name_and_other_labels", func(t *testing.T) {
		former, next := oldDefinition().spec(target, "a", operationOf(1)), newDefinition().spec(target, "b", operationOf(2))
		if former.Hostname != next.Hostname {
			t.Errorf("host names of two releases: got %q and %q, want the same", former.Hostname, next.Hostname)
		}
		if former.Labels[LabelRelease] != oldRelease || next.Labels[LabelRelease] != newRelease {
			t.Errorf("release labels: got %q and %q, want %q and %q", former.Labels[LabelRelease], next.Labels[LabelRelease], oldRelease, newRelease)
		}
	})
	t.Run("the_definition_is_not_changed", func(t *testing.T) {
		spec := base.spec(target, "name", operationOf(7))
		spec.Labels["com.example.team"] = "other"
		spec.Command[0] = "other"
		if base.Labels["com.example.team"] != "storefront" || base.Command[0] != "worker" {
			t.Errorf("definition after a change of the specification: got labels %v and command %v, want them unchanged", base.Labels, base.Command)
		}
	})
}

// Spec: REL-019, REL-020
func TestService_Unchanged(t *testing.T) {
	current := func(change func(c *engine.ContainerSummary)) *engine.ContainerSummary {
		c := engine.ContainerSummary{
			ID:     "c1",
			Image:  newImage,
			State:  engine.StateRunning,
			Labels: map[string]string{LabelHash: newHash, LabelRelease: newRelease},
		}
		change(&c)
		return &c
	}
	record := func(change func(r *state.Service)) *state.Service {
		r := state.Service{Wanted: state.WantedRunning, Release: newRelease, Container: &state.Container{ID: "c1", Name: "n1"}}
		change(&r)
		return &r
	}
	same := func(*engine.ContainerSummary) {}
	kept := func(*state.Service) {}
	tests := []struct {
		name     string
		record   *state.Service
		current  *engine.ContainerSummary
		recreate bool
		want     bool
	}{
		{name: "runs_with_the_wanted_definition", record: record(kept), current: current(same), want: true},
		{name: "image_from_another_registry", record: record(kept), current: current(func(c *engine.ContainerSummary) {
			c.Image = "127.0.0.1:5000/shop/worker@sha256:2222222222222222222222222222222222222222222222222222222222222222"
		}), want: true},
		{name: "container_of_an_earlier_release_with_the_same_definition", record: record(kept), current: current(func(c *engine.ContainerSummary) {
			c.Labels[LabelRelease] = oldRelease
		}), want: true},
		{name: "recreate_and_a_container_of_an_earlier_release", record: record(kept), current: current(func(c *engine.ContainerSummary) {
			c.Labels[LabelRelease] = oldRelease
		}), recreate: true, want: false},
		{name: "recreate_and_a_container_of_the_wanted_release", record: record(kept), current: current(same), recreate: true, want: true},
		{name: "no_record", record: nil, current: nil, want: false},
		{name: "no_current_container", record: record(func(r *state.Service) { r.Container = nil }), current: nil, want: false},
		{name: "mark", record: record(func(r *state.Service) { r.Container, r.Replacing = nil, true }), current: nil, want: false},
		{name: "wanted_removed", record: record(func(r *state.Service) { r.Wanted = state.WantedRemoved }), current: current(same), want: false},
		{name: "other_definition_hash", record: record(kept), current: current(func(c *engine.ContainerSummary) { c.Labels[LabelHash] = oldHash }), want: false},
		{name: "other_image", record: record(kept), current: current(func(c *engine.ContainerSummary) { c.Image = oldImage }), want: false},
		{name: "exited", record: record(kept), current: current(func(c *engine.ContainerSummary) { c.State = engine.StateExited }), want: false},
		{name: "restarting", record: record(kept), current: current(func(c *engine.ContainerSummary) { c.State = engine.StateRestarting }), want: false},
		{name: "created", record: record(kept), current: current(func(c *engine.ContainerSummary) { c.State = engine.StateCreated }), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := Service{Definition: newDefinition(), Recreate: tt.recreate}
			obs := &observation{record: tt.record, current: tt.current}
			if got := service.unchanged(obs); got != tt.want {
				t.Errorf("unchanged: got %t, want %t", got, tt.want)
			}
		})
	}
}

// Spec: HST-041
func TestLostServer(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "no_error", err: nil, want: false},
		{name: "connection_lost", err: &engine.NoAnswerError{Request: "ContainerCreate", Err: errors.New("the connection is lost")}, want: true},
		{name: "context_cancelled", err: &engine.NoAnswerError{Request: "ContainerCreate", Err: context.Canceled}, want: true},
		{name: "deadline_of_the_request", err: &engine.NoAnswerError{Request: "ContainerWait", Err: context.DeadlineExceeded}, want: false},
		{name: "not_found", err: &engine.NotFoundError{Kind: engine.KindContainer, ID: "c1"}, want: false},
		{name: "conflict", err: &engine.ConflictError{Reason: engine.ConflictNotRunning}, want: false},
		{name: "error_of_the_engine", err: &engine.ResponseError{Status: 500, Message: "could not kill container"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := lostServer(tt.err); got != tt.want {
				t.Errorf("lostServer(%v): got %t, want %t", tt.err, got, tt.want)
			}
		})
	}
}

// Spec: STA-012
func TestNothingChanged(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "lock_lost_in_the_script", err: &script.LockLostError{Reason: script.LostHolder}, want: true},
		{name: "step_lock_not_obtained", err: &script.StepLockBusyError{}, want: true},
		{name: "path_refused", err: &script.RefusedError{Path: "projects", Reason: script.RefusedDirectory}, want: true},
		{name: "lock_lost_before_the_script", err: &lock.LostError{Server: serverName}, want: true},
		{name: "no_lock", err: &lock.NotLockedError{Server: serverName}, want: true},
		{name: "path_that_no_lock_covers", err: &lock.NotCoveredError{Server: serverName, Path: "ingress/live.caddy"}, want: true},
		{name: "wrapped", err: fmt.Errorf("write the record: %w", &script.LockLostError{Reason: script.LostFree}), want: true},
		{name: "flush_failed", err: &script.FailedError{Script: "state-write", Stage: script.StageFlush}, want: false},
		{name: "script_did_not_end", err: context.DeadlineExceeded, want: false},
		{name: "connection_lost", err: errors.New("the connection is lost"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := nothingChanged(tt.err); got != tt.want {
				t.Errorf("nothingChanged(%v): got %t, want %t", tt.err, got, tt.want)
			}
		})
	}
}

func TestErrors_Messages(t *testing.T) {
	cause := errors.New("the lock of the test is lost")
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "unknown_before_a_change",
			err:  &UnknownError{Server: "jobs1", Service: "worker", Step: stepCreate, Cause: cause},
			want: "the work on worker of jobs1 stopped at the step create_container, and no further change is made; nothing was changed before: the lock of the test is lost",
		},
		{
			name: "unknown_after_a_change",
			err:  &UnknownError{Server: "jobs1", Service: "worker", Step: stepRemove, Changed: true, Cause: cause},
			want: "the work on worker of jobs1 stopped at the step remove_container, and no further change is made; the server was changed before: the lock of the test is lost",
		},
		{
			name: "missing_record",
			err:  &MissingRecordError{Server: "jobs1", Service: "worker", File: "projects/shop/production/services/worker.json", Containers: 2},
			want: `the record "projects/shop/production/services/worker.json" of worker is missing on jobs1 while 2 containers of the service exist; nothing was changed`,
		},
		{
			name: "input",
			err:  &InputError{Field: "mode", Problem: "the replacement mode is neither start-first nor stop-first"},
			want: "deploy: mode: the replacement mode is neither start-first nor stop-first",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.want {
				t.Errorf("Error: got %q, want %q", got, tt.want)
			}
		})
	}
	unknown := &UnknownError{Cause: cause}
	if !errors.Is(unknown, cause) {
		t.Errorf("errors.Is(unknown, cause): got false, want the cause to be found")
	}
}

func TestSystemClock(t *testing.T) {
	clock := SystemClock{}
	t.Run("sleep", func(t *testing.T) {
		begin := clock.Now()
		if err := clock.Sleep(t.Context(), 5*time.Millisecond); err != nil {
			t.Errorf("Sleep: got %v, want no error", err)
		}
		if elapsed := clock.Now().Sub(begin); elapsed < 5*time.Millisecond {
			t.Errorf("time of the sleep: got %s, want 5ms or more", elapsed)
		}
	})
	t.Run("sleep_ends_with_the_deadline", func(t *testing.T) {
		ctx, cancel := clock.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		if err := clock.Sleep(ctx, time.Minute); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Sleep: got %v, want context.DeadlineExceeded", err)
		}
	})
	t.Run("sleep_ends_with_the_context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := clock.Sleep(ctx, time.Minute); !errors.Is(err, context.Canceled) {
			t.Errorf("Sleep: got %v, want context.Canceled", err)
		}
	})
}

// suffixPattern is the form of the name of a container of the service of
// the tests in a release.
func suffixPattern(release string) *regexp.Regexp {
	return regexp.MustCompile("^" + regexp.QuoteMeta(project+"-"+environment+"-"+serviceName+"-"+release) + "-[a-z0-9]{4}$")
}
