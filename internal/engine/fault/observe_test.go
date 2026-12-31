package fault

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// release returns a release record with a status.
func release(seq uint64, name, status string, run int) state.Release {
	record := state.Release{
		Format:       state.Format,
		Release:      name,
		Seq:          seq,
		Kind:         state.ReleaseDeploy,
		Status:       status,
		ManifestHash: "3f9a1c2b",
		Version:      "1.4.0",
		Scope:        state.Scope{All: true},
		Services:     map[string]state.ReleaseService{},
		Stateful:     map[string]state.ReleaseStateful{},
		Operation:    operationOf(run),
		Operator:     "ana@laptop",
		ToolVersion:  "1.0.0",
		Created:      time.Date(2026, time.December, 29, 14, 30, 15, 0, time.UTC).Add(time.Duration(run) * time.Hour),
	}
	if status != state.StatusPending {
		finished := record.Created.Add(time.Minute)
		record.Finished = &finished
	}
	if status == state.StatusFailed {
		reason := state.ReasonError
		record.Reason = &reason
	}
	return record
}

// serving sets up a world in which the service "web" runs its new
// release, as a run of the given operation left it.
func serving(ctx context.Context, t *testing.T, run int) *world {
	t.Helper()
	w := newWorld(t)
	// A world of a later run has made more containers before: its
	// identifiers, names and times differ.
	for range run {
		id, _ := w.container(ctx, "web", oldRelease, oldImage, oldHash, true)
		if err := w.server.ContainerRemove(ctx, id, engine.RemoveOptions{Force: true, Volumes: true}); err != nil {
			t.Fatalf("ContainerRemove: got %v, want no error", err)
		}
	}
	id, name := w.container(ctx, "web", newRelease, newImage, newHash, true)
	w.put(w.serviceFile("web"), encode(t, webRecord(state.WantedRunning, newRelease, id, name, false, run)))
	file, err := w.namespace.ReleaseFile(1, newRelease)
	if err != nil {
		t.Fatalf("ReleaseFile: got %v, want no error", err)
	}
	w.put(file, encode(t, release(1, newRelease, state.StatusSucceeded, run)))
	labels := map[string]string{labelProject: project, labelEnvironment: environment, labelOperation: operationOf(run)}
	if _, err := w.server.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-data", Labels: labels}); err != nil {
		t.Fatalf("VolumeCreate: got %v, want no error", err)
	}
	if _, err := w.server.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop-production-default", Labels: labels}); err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	// What a snapshot leaves out: the files of the locks and the audit
	// log.
	w.hold(run)
	w.put(state.AuditFile, []byte(`{"operation": "`+operationOf(run)+`"}`+"\n"))
	return w
}

// snapshot returns the snapshot of a world.
func snapshot(ctx context.Context, t *testing.T, w *world) []string {
	t.Helper()
	lines, err := Snapshot(ctx, w.server, w.server.Files())
	if err != nil {
		t.Fatalf("Snapshot: got %v, want no error", err)
	}
	return lines
}

// Two servers that different runs brought to the same state have the
// same snapshot: identifiers, names of containers, operations and times
// are new by design and are left out.
func TestSnapshot_NewByDesign(t *testing.T) {
	ctx := context.Background()
	first := snapshot(ctx, t, serving(ctx, t, 1))
	second := snapshot(ctx, t, serving(ctx, t, 2))
	if diff := Diff(first, second); len(diff) != 0 {
		t.Errorf("snapshots of two runs: got the difference\n%s\nwant none", strings.Join(diff, "\n"))
	}
	want := []string{
		"container of shop/production/web, current: image=" + newImage + " hash=" + newHash + " release=" + newRelease + " state=running",
		`file projects/shop/production/releases/1-` + newRelease + `.json: {"created":"new in every run","error":null,"finished":"new in every run","format":1,"kind":"deploy","manifest_hash":"3f9a1c2b","operation":"new in every run","operator":"ana@laptop","previous":null,"reason":null,"release":"` + newRelease + `","scope":"all","seq":1,"services":{},"stateful":{},"status":"succeeded","tool_version":"1.0.0","version":"1.4.0"}`,
		`file projects/shop/production/services/web.json: {"container":{"id":"new in every run","name":"new in every run"},"format":1,"operation":"new in every run","release":"` + newRelease + `","replacing":false,"service":"web","time":"new in every run","wanted":"running"}`,
		"network shop-production-default internal=false dev.starshift.environment=production dev.starshift.project=shop",
		"volume shop-production-data dev.starshift.environment=production dev.starshift.project=shop",
		"volume, anonymous",
	}
	if !slices.Equal(first, want) {
		t.Errorf("snapshot: got\n%s\nwant\n%s", strings.Join(first, "\n"), strings.Join(want, "\n"))
	}
}

// A snapshot shows every difference that is not new by design.
func TestSnapshot_Differences(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name   string
		change func(t *testing.T, w *world)
		// want are the first words of the lines of the difference.
		want []string
	}{
		{"nothing", func(*testing.T, *world) {}, nil},
		{"a_leftover", func(_ *testing.T, w *world) {
			w.container(ctx, "web", newRelease, newImage, newHash, false)
		}, []string{"+ container of shop/production/web, leftover:", "+ volume, anonymous"}},
		{"a_container_of_another_definition", func(_ *testing.T, w *world) {
			id, name := w.container(ctx, "web", newRelease, newImage, oldHash, true)
			w.put(w.serviceFile("web"), encode(w.tb, webRecord(state.WantedRunning, newRelease, id, name, false, 1)))
		}, []string{"+ container of shop/production/web, current:", "+ container of shop/production/web, leftover:", "+ volume, anonymous", "- container of shop/production/web, current:"}},
		{"a_current_container_that_does_not_run", func(t *testing.T, w *world) {
			t.Helper()
			containers, err := w.server.ContainerList(ctx, nil)
			if err != nil || len(containers) != 1 {
				t.Fatalf("ContainerList: got %v and %v, want one container", containers, err)
			}
			if err := w.server.ContainerKill(ctx, containers[0].ID, engine.SignalKill); err != nil {
				t.Fatalf("ContainerKill: got %v, want no error", err)
			}
		}, []string{"+ container of shop/production/web, current:", "- container of shop/production/web, current:"}},
		{"the_mark", func(_ *testing.T, w *world) {
			w.put(w.serviceFile("web"), encode(w.tb, webRecord(state.WantedRunning, newRelease, "", "", true, 1)))
		}, []string{"+ container of shop/production/web, leftover:", "+ file projects/shop/production/services/web.json:", "- container of shop/production/web, current:", "- file projects/shop/production/services/web.json:"}},
		{"a_release_record_more", func(t *testing.T, w *world) {
			t.Helper()
			file, err := w.namespace.ReleaseFile(2, oldRelease)
			if err != nil {
				t.Fatalf("ReleaseFile: got %v, want no error", err)
			}
			w.put(file, encode(t, release(2, oldRelease, state.StatusFailed, 1)))
		}, []string{"+ file projects/shop/production/releases/2-"}},
		// A kept log tail is new by design: a run that clears a leftover
		// keeps one, and the run without an interruption does not.
		{"a_kept_log_tail", func(_ *testing.T, w *world) {
			w.put(w.namespace.LogsDir()+"/20261229T143015Z-web-4f1c2b3a5d6e.log", []byte("line\n"))
		}, nil},
		{"a_freeze", func(_ *testing.T, w *world) {
			w.put(w.namespace.Lock().FreezeFile, []byte(`{"format": 1, "reason": "migration", "time": "2026-12-29T09:00:00Z"}`))
		}, []string{`+ file projects/shop/production/freeze: {"format":1,"reason":"migration","time":"new in every run"}`}},
		{"a_file_that_is_no_json_value", func(_ *testing.T, w *world) {
			w.put(state.VersionFile, []byte("half"))
		}, []string{"+ file VERSION: sha256:"}},
		{"a_volume_less", func(t *testing.T, w *world) {
			t.Helper()
			if err := w.server.VolumeRemove(ctx, "shop-production-data"); err != nil {
				t.Fatalf("VolumeRemove: got %v, want no error", err)
			}
		}, []string{"- volume shop-production-data"}},
		{"a_container_of_no_service_and_a_task", func(t *testing.T, w *world) {
			t.Helper()
			if _, err := w.server.ContainerCreate(ctx, engine.ContainerSpec{Name: "starshift-ingress", Image: newImage}); err != nil {
				t.Fatalf("ContainerCreate: got %v, want no error", err)
			}
			spec := w.spec("web", newRelease, newImage, newHash, 1)
			spec.Labels[labelRun] = "0123456789ab"
			if _, err := w.server.ContainerCreate(ctx, spec); err != nil {
				t.Fatalf("ContainerCreate: got %v, want no error", err)
			}
		}, []string{"+ container of shop/production/web, task:", "+ container starshift-ingress, not of a service:", "+ volume, anonymous", "+ volume, anonymous"}},
	}
	reference := snapshot(ctx, t, serving(ctx, t, 1))
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			w := serving(ctx, t, 1)
			test.change(t, w)
			diff := Diff(reference, snapshot(ctx, t, w))
			if len(diff) != len(test.want) {
				t.Fatalf("difference: got\n%s\nwant %d lines that start with %q", strings.Join(diff, "\n"), len(test.want), test.want)
			}
			for index, line := range diff {
				if !strings.HasPrefix(line, test.want[index]) {
					t.Errorf("line %d of the difference: got %q, want one that starts with %q", index+1, line, test.want[index])
				}
			}
		})
	}
}

// What shows that a run has not completed: a leftover, the mark, a
// release record that is pending and a state file that cannot be parsed.
func TestSettled(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name   string
		change func(t *testing.T, w *world)
		// want are the first words of the lines.
		want []string
	}{
		{"completed", func(*testing.T, *world) {}, nil},
		{"leftover", func(_ *testing.T, w *world) {
			w.container(ctx, "web", newRelease, newImage, newHash, true)
		}, []string{"leftover: the container shop-production-web-" + newRelease + "-a003 of shop/production/web, running"}},
		{"container_of_a_service_without_a_record", func(_ *testing.T, w *world) {
			w.container(ctx, "worker", newRelease, newImage, newHash, false)
		}, []string{"leftover: the container shop-production-worker-" + newRelease + "-a003 of shop/production/worker, created"}},
		{"record_that_names_a_container_that_is_gone", func(_ *testing.T, w *world) {
			w.put(w.serviceFile("web"), encode(w.tb, webRecord(state.WantedRunning, newRelease, "4f1c", "gone", false, 1)))
		}, []string{"leftover: the container"}},
		{"mark", func(_ *testing.T, w *world) {
			w.put(w.serviceFile("web"), encode(w.tb, webRecord(state.WantedRunning, newRelease, "", "", true, 1)))
		}, []string{"leftover: the container", "mark: shop/production/web is being replaced"}},
		{"mark_of_a_stateful_service", func(_ *testing.T, w *world) {
			w.put(w.dbFile(), encode(w.tb, dbRecord(oldImage, oldHash, "", "")))
		}, []string{"mark: shop/production/db is being replaced"}},
		{"pending_release_record", func(t *testing.T, w *world) {
			t.Helper()
			file, err := w.namespace.ReleaseFile(2, oldRelease)
			if err != nil {
				t.Fatalf("ReleaseFile: got %v, want no error", err)
			}
			w.put(file, encode(t, release(2, oldRelease, state.StatusPending, 1)))
		}, []string{"pending: the release record projects/shop/production/releases/2-" + oldRelease + ".json"}},
		{"release_record_under_another_name", func(t *testing.T, w *world) {
			t.Helper()
			file, err := w.namespace.ReleaseFile(3, oldRelease)
			if err != nil {
				t.Fatalf("ReleaseFile: got %v, want no error", err)
			}
			w.put(file, encode(t, release(2, oldRelease, state.StatusSucceeded, 1)))
		}, []string{"unreadable: projects/shop/production/releases/3-" + oldRelease + ".json: the name does not state"}},
		{"gate_that_cannot_be_parsed", func(_ *testing.T, w *world) {
			w.put(w.namespace.HooksDir()+"/"+newRelease+".json", []byte("{"))
		}, []string{"unreadable: gate"}},
		{"task_container", func(t *testing.T, w *world) {
			t.Helper()
			spec := w.spec("web", newRelease, newImage, newHash, 1)
			spec.Labels[labelRun] = "0123456789ab"
			if _, err := w.server.ContainerCreate(ctx, spec); err != nil {
				t.Fatalf("ContainerCreate: got %v, want no error", err)
			}
		}, nil},
		{"kept_log_tail", func(_ *testing.T, w *world) {
			w.put(w.namespace.LogsDir()+"/20261229T143015Z-web-4f1c2b3a5d6e.log", []byte("line\n"))
		}, nil},
		{"kept_log_tail_with_a_short_identifier", func(_ *testing.T, w *world) {
			w.put(w.namespace.LogsDir()+"/20261229T143015Z-web-4f1c.log", []byte("line\n"))
		}, []string{"unreadable: projects/shop/production/logs/20261229T143015Z-web-4f1c.log: the name is not that of a kept log tail"}},
		{"kept_log_tail_without_a_time", func(_ *testing.T, w *world) {
			w.put(w.namespace.LogsDir()+"/web-4f1c2b3a5d6e.log", []byte("line\n"))
		}, []string{"unreadable: projects/shop/production/logs/web-4f1c2b3a5d6e.log: the name is not that of a kept log tail"}},
		{"file_that_is_no_kept_log_tail", func(_ *testing.T, w *world) {
			w.put(w.namespace.LogsDir()+"/notes.txt", []byte("notes\n"))
		}, []string{"unreadable: projects/shop/production/logs/notes.txt: the name is not that of a kept log tail"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			w := serving(ctx, t, 1)
			test.change(t, w)
			open, err := Settled(ctx, w.server, w.server.Files())
			if err != nil {
				t.Fatalf("Settled: got %v, want no error", err)
			}
			if len(open) != len(test.want) {
				t.Fatalf("Settled: got %q, want %d lines that start with %q", open, len(test.want), test.want)
			}
			for index, line := range open {
				if !strings.HasPrefix(line, test.want[index]) {
					t.Errorf("line %d: got %q, want one that starts with %q", index+1, line, test.want[index])
				}
			}
		})
	}
}

// The mark of a stateful service with an open update is no sign of a run
// that has not completed, for a command that leaves such a service as it
// is. For a command that continues the update it is one, and the mark of
// a creation is one for every command.
func TestSettledAfter_OpenUpdate(t *testing.T) {
	ctx := context.Background()
	const mark = "mark: shop/production/db is being replaced"
	tests := []struct {
		name     string
		updating bool
		options  Options
		want     []string
	}{
		{name: "open_update_after_a_deployment", updating: true, options: Options{Release: true}},
		{name: "open_update_after_a_command_without_options", updating: true},
		{name: "open_update_after_an_update", updating: true, options: Options{StatefulUpdate: true}, want: []string{mark}},
		{name: "open_update_after_service_start", updating: true, options: Options{ServiceStart: true}, want: []string{mark}},
		{name: "mark_of_a_creation_after_a_deployment", options: Options{Release: true}, want: []string{mark}},
		{name: "mark_of_a_creation_after_a_command_without_options", want: []string{mark}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			w := serving(ctx, t, 1)
			record := dbRecord(oldImage, oldHash, "", "")
			record.Updating = test.updating
			w.put(w.dbFile(), encode(t, record))
			open, err := SettledAfter(ctx, w.server, w.server.Files(), test.options)
			if err != nil {
				t.Fatalf("SettledAfter: got %v, want no error", err)
			}
			if !slices.Equal(open, test.want) {
				t.Errorf("SettledAfter: got %q, want %q", open, test.want)
			}
			// Settled leaves nothing out.
			strict, err := Settled(ctx, w.server, w.server.Files())
			if err != nil {
				t.Fatalf("Settled: got %v, want no error", err)
			}
			if !slices.Equal(strict, []string{mark}) {
				t.Errorf("Settled: got %q, want %q", strict, []string{mark})
			}
		})
	}
}

// The difference of two snapshots counts equal lines.
func TestDiff(t *testing.T) {
	tests := []struct {
		name      string
		want, got []string
		diff      []string
	}{
		{"equal", []string{"a", "b"}, []string{"a", "b"}, nil},
		{"both_empty", nil, nil, nil},
		{"one_more", []string{"a"}, []string{"a", "b"}, []string{"+ b"}},
		{"one_less", []string{"a", "b"}, []string{"a"}, []string{"- b"}},
		{"another", []string{"a", "b"}, []string{"a", "c"}, []string{"+ c", "- b"}},
		{"one_of_two_equal_lines_more", []string{"a"}, []string{"a", "a"}, []string{"+ a"}},
		{"one_of_two_equal_lines_less", []string{"a", "a"}, []string{"a"}, []string{"- a"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := Diff(test.want, test.got); !slices.Equal(got, test.diff) {
				t.Errorf("Diff(%q, %q): got %q, want %q", test.want, test.got, got, test.diff)
			}
		})
	}
}
