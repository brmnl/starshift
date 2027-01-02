package operation

import (
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
)

// ledger is a second stateful service, on web2.
const ledger = "ledger"

// declares makes the image of the stateful service declare volume paths
// on every server.
func (w *world) declares(paths ...string) {
	for _, name := range w.names {
		w.servers[name].Publish(model.Image{Process: healthy(), StartPeriod: true, Volumes: paths}, databaseOne, taggedDatabase)
	}
}

// holdsDeclared makes the engine of web1 hold the image of the stateful
// service with the given volume paths, as the image that is there.
func (w *world) holdsDeclared(paths ...string) {
	w.servers[web1].AddImage(model.Image{Process: healthy(), StartPeriod: true, Volumes: paths}, databaseOne)
}

// containersOn returns the number of containers of the project on a server.
func (w *world) containersOn(server string) int {
	w.tb.Helper()
	listed, err := w.servers[server].ContainerList(w.tb.Context(), map[string]string{deploy.LabelProject: "shop"})
	if err != nil {
		w.tb.Fatalf("ContainerList: got %v, want no error", err)
	}
	return len(listed)
}

// The image of a stateful service that declares a volume path which no
// entry under volumes covers exactly refuses the deployment before
// anything is created. Every server and every path is named.
//
// Case DAT-030-1.
//
// Spec: DAT-030
func TestDeploy_StatefulVolumePathNotCovered(t *testing.T) {
	t.Parallel()
	const entry = "      - pgdata:/var/lib/postgresql/data\n"
	tests := []struct {
		name, volumes string
		declared      []string
		want          []string
	}{
		{"mount_above_the_path", "      - pgdata:/var/lib/postgresql\n", []string{"/var/lib/postgresql/data"}, []string{"/var/lib/postgresql/data"}},
		{"mount_below_the_path", "      - pgdata:/var/lib/postgresql/data/base\n", []string{"/var/lib/postgresql/data"}, []string{"/var/lib/postgresql/data"}},
		{"further_paths", entry, []string{"/var/lib/postgresql/data", "/wal", "/archive/"}, []string{"/wal", "/archive"}},
		{"file_system_in_memory", entry + "    tmpfs: [/wal]\n", []string{"/wal"}, []string{"/wal"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			text := strings.Replace(shopStateful, entry, tt.volumes, 1)
			// A second stateful service with the same image and volumes on
			// another server.
			at := strings.Index(text, "  db:\n")
			w := statefulWorld(t, text+strings.NewReplacer("  db:\n", "  "+ledger+":\n", "[web1]", "[web2]", "pgdata:", "ledger:").Replace(text[at:]))
			w.declares(tt.declared...)
			run := w.attempt(t.Context(), 1, versioned(versionOne), plain(), func(request *Request, f fleet) {
				withDatabase(taggedOne)(request, f)
				request.Images[len(request.Images)-1].Services = []string{database, ledger}
			})
			errs := run.events.errorsOf()
			if run.result.Class != exit.Refused || len(errs) != 2 {
				t.Fatalf("deployment: got the class %d with %s, want 4 with one error for each service", run.result.Class, codes(run.result))
			}
			var on []string
			for _, failure := range errs {
				on = append(on, failure.Scope.Service+" on "+failure.Scope.Server)
				if failure.Code != exit.VolumePathNotCovered || failure.Scope.Phase != "preflight" {
					t.Errorf("error: got %s of %+v, want %s in the preflight phase", failure.Code, failure.Scope, exit.VolumePathNotCovered)
				}
				if want := `"` + strings.Join(tt.want, `", "`) + `"`; !strings.HasSuffix(failure.Message, ": "+want) || !strings.Contains(failure.Cause, databaseOne) {
					t.Errorf("error: got %q and the cause %q, want exactly the paths %s and the image", failure.Message, failure.Cause, want)
				}
				if len(failure.Next) != 1 || !strings.Contains(failure.Next[0].Action, ":"+tt.want[0]) {
					t.Errorf("next actions: got %+v, want the entry to write under volumes", failure.Next)
				}
			}
			slices.Sort(on)
			if !slices.Equal(on, []string{database + " on " + web1, ledger + " on " + web2}) {
				t.Errorf("services of the errors: got %q, want both", on)
			}
			for _, name := range w.names {
				if volumes, containers := w.volumes(name), w.containersOn(name); volumes != "" || containers != 0 {
					t.Errorf("%s: got the volumes %q and %d containers, want none", name, volumes, containers)
				}
			}
			if record, _ := w.databaseRecord(); record != nil {
				t.Errorf("record of db: got %+v, want none", record)
			}
		})
	}
}

// A stateful service whose entries cover every volume path of its image is
// created, without an anonymous volume.
//
// Case DAT-030-2.
//
// Spec: DAT-030
func TestDeploy_StatefulVolumePathCovered(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, shopStateful)
	w.declares("/var/lib/postgresql/data")
	w.storedDatabase()
	if got := w.volumes(web1); got != databaseVolume {
		t.Errorf("volumes: got %q, want %s alone", got, databaseVolume)
	}
}

// A stateful service that runs with an uncovered path is left as it is:
// no image is about to become its image. Once its container is gone, the
// definition of the record is checked, whatever the configuration states.
//
// Spec: DAT-030
func TestDeploy_StatefulVolumePathOfARecord(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, shopStateful+"      - wal:/wal\n")
	w.storedDatabase()
	w.declares("/var/lib/postgresql/data", "/wal", "/archive")
	w.holdsDeclared("/var/lib/postgresql/data", "/wal", "/archive")
	again := w.attempt(t.Context(), 2, versioned(versionOne), plain(), withDatabase(taggedOne))
	if again.result.Class != exit.Success {
		t.Fatalf("deployment beside the running service: got the class %d with %s, want 0", again.result.Class, codes(again.result))
	}
	if err := w.servers[web1].ContainerRemove(t.Context(), w.databaseContainer().ID, engine.RemoveOptions{Force: true}); err != nil {
		t.Fatalf("ContainerRemove: got %v, want no error", err)
	}
	_, before := w.databaseRecord()
	run := w.attempt(t.Context(), 3, versioned(versionOne), plain(), withDatabase(taggedOne))
	errs := run.events.errorsOf()
	if run.result.Class != exit.Refused || len(errs) != 1 || errs[0].Code != exit.VolumePathNotCovered {
		t.Fatalf("deployment after the loss of the container: got the class %d with %s, want 4 with %s", run.result.Class, codes(run.result), exit.VolumePathNotCovered)
	}
	if !strings.HasSuffix(errs[0].Message, `: "/archive"`) || !strings.Contains(errs[0].Cause, "the record of the service") {
		t.Errorf("error: got %q and the cause %q, want /archive alone and the record", errs[0].Message, errs[0].Cause)
	}
	if next := errs[0].Next; len(next) != 2 || next[0].Command != "starshift remove --servers web1 --services db" {
		t.Errorf("next actions: got %+v, want the removal of the record first", next)
	}
	if _, after := w.databaseRecord(); after != before {
		t.Errorf("record of db: got %s, want it unchanged", after)
	}
}

// An image that was not read on the server is an error and never one
// without volume paths.
//
// Spec: DAT-030
func TestUncoveredPaths_ImageThatWasNotRead(t *testing.T) {
	t.Parallel()
	d, comparison := &deployment{}, deploy.StatefulComparison{Image: databaseOne, Targets: []string{"/data"}}
	if paths, err := d.uncoveredPaths(&site{images: map[string]engine.Image{}}, comparison); err == nil {
		t.Errorf("image that was not read: got the paths %q and no error, want an error", paths)
	}
	read := map[string]engine.Image{databaseOne: {Volumes: []string{"/data", "/wal"}}}
	if paths, err := d.uncoveredPaths(&site{images: read}, comparison); err != nil || !slices.Equal(paths, []string{"/wal"}) {
		t.Errorf("image that was read: got %q and the error %v, want /wal", paths, err)
	}
}
