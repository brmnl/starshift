package operation

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
)

// The stateful service of the tests: its image by its tag, the two
// digests that the tag has one after the other, and its volume.
const (
	database       = "db"
	registryData   = "data.example.com"
	taggedDatabase = registryData + "/postgres:17"
	databaseOne    = registryData + "/postgres@sha256:5555555555555555555555555555555555555555555555555555555555555555"
	databaseTwo    = registryData + "/postgres@sha256:6666666666666666666666666666666666666666666666666666666666666666"
	databaseVolume = "shop-default-pgdata"
	databaseSecret = "a-password-of-the-test"
)

// shopStateful is the configuration shop with a secret and a stateful
// service on web1.
const shopStateful = `secrets:
  db_password: {environment: SHOP_DB_PASSWORD}
` + shop + `  db:
    stateful: true
    servers: [web1]
    image: "data.example.com/postgres:17"
    environment:
      POSTGRES_PASSWORD: {secret: db_password}
    volumes:
      - pgdata:/var/lib/postgresql/data
`

// statefulWorld returns a world with the stateful service, whose registry
// holds the images of the project and both images of the service. The tag
// of the service names the first.
func statefulWorld(tb testing.TB, text string) *world {
	tb.Helper()
	w := newWorldOf(tb, text, shape{registry: true})
	for _, name := range w.names {
		w.servers[name].Publish(model.Image{Process: healthy(), StartPeriod: true}, databaseTwo)
	}
	w.moved(databaseOne)
	return w
}

// moved makes the tag of the stateful service name an image.
func (w *world) moved(image string) {
	for _, name := range w.names {
		w.servers[name].Publish(model.Image{Process: healthy(), StartPeriod: true}, image, taggedDatabase)
	}
}

// withDatabase returns the change of a request that names the images of
// the project by a tag and that of the stateful service by its own.
func withDatabase(project string) func(*Request, fleet) {
	return func(request *Request, f fleet) {
		named(project)(request, f)
		request.Images = append(request.Images, Image{Services: []string{database}, Reference: taggedDatabase, Registry: registryData})
		request.Secrets = &vault{values: map[string]string{"db_password": databaseSecret}}
	}
}

// databaseContainer returns the container of the stateful service.
func (w *world) databaseContainer() engine.Container {
	w.tb.Helper()
	listed, err := w.servers[web1].ContainerList(w.tb.Context(), map[string]string{deploy.LabelService: database})
	if err != nil || len(listed) != 1 {
		w.tb.Fatalf("containers of db: got %d and %v, want one", len(listed), err)
	}
	inspected, err := w.servers[web1].ContainerInspect(w.tb.Context(), listed[0].ID)
	if err != nil {
		w.tb.Fatalf("ContainerInspect: got %v, want no error", err)
	}
	return inspected
}

// databaseRecord returns the record of the stateful service with its
// content, or nil.
func (w *world) databaseRecord() (*state.Stateful, string) {
	w.tb.Helper()
	file, err := w.namespace.StatefulFile(database)
	if err != nil {
		w.tb.Fatalf("StatefulFile: got %v, want no error", err)
	}
	content, err := os.ReadFile(filepath.Join(w.servers[web1].Files().Root(), file)) //nolint:gosec // a file of the state directory of the test
	if os.IsNotExist(err) {
		return nil, ""
	}
	if err != nil {
		w.tb.Fatalf("read the record of db: got %v, want no error", err)
	}
	record, err := state.DecodeStateful(file, content)
	if err != nil {
		w.tb.Fatalf("decode the record of db: got %v, want no error", err)
	}
	return &record, string(content)
}

// databaseResult describes the result of the stateful service in one
// line: its action, its outcome and what was not applied.
func databaseResult(result Result) string {
	for _, server := range result.Servers {
		for _, stateful := range server.Stateful {
			if server.Name == web1 && stateful.Name == database {
				return strings.TrimSpace(stateful.Action + ":" + string(stateful.Outcome) + " " + strings.Join(stateful.NotApplied, ","))
			}
		}
	}
	return ""
}

// summaryOf returns the outcomes of the stateful services that the
// command reported for its summary.
func summaryOf(events *recorder) []string {
	events.mu.Lock()
	defer events.mu.Unlock()
	var lines []string
	for _, e := range events.events {
		if finished, is := e.(output.StatefulFinished); is {
			lines = append(lines, finished.Service+" on "+finished.Server+": "+finished.Outcome)
		}
	}
	return lines
}

// storedDatabase brings the servers of the world to the first version
// with the stateful service.
func (w *world) storedDatabase() {
	w.tb.Helper()
	run := w.attempt(w.tb.Context(), 1, planner.Release{Version: versionOne, Operator: operator, ToolVersion: toolVersion}, plain(), withDatabase(taggedOne))
	if run.result.Class != exit.Success {
		w.tb.Fatalf("deployment of the starting state: got the exit class %d with %s, want 0", run.result.Class, codes(run.result))
	}
}

// versioned returns a release whose images the operation resolves.
func versioned(version string) planner.Release {
	return planner.Release{Version: version, Operator: operator, ToolVersion: toolVersion}
}

// A first deployment creates the stateful service from the configuration
// in the prepare phase: its volume, its record and its container, which
// is ready before an application service on any server is touched. The
// container gets the value of its secret, and the record only the name.
// The plan, the summary and the result list the service. A deployment of
// the next version leaves it as it is, also when its tag has moved.
//
// Cases DAT-001-1, DAT-003-1, DAT-004-1, DAT-007-1, DAT-022-1 and
// REL-023-1.
//
// Spec: REL-023, REL-012, REL-035, DAT-001, DAT-003, DAT-004, DAT-007, DAT-008, DAT-022, SCT-016, IMG-029
func TestDeploy_CreatesAStatefulService(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, shopStateful)
	run := w.attempt(t.Context(), 1, versioned(versionOne), plain(), withDatabase(taggedOne))
	result := run.result
	if result.Class != exit.Success || result.StateAfter != output.AfterChanged {
		t.Fatalf("result: got the class %d, %s and %s, want 0 and changed", result.Class, result.StateAfter, codes(result))
	}
	if got := databaseResult(result); got != "create:done" {
		t.Errorf("result of db: got %q, want create:done", got)
	}
	if got := summaryOf(run.events); !slices.Equal(got, []string{"db on web1: created"}) {
		t.Errorf("summary: got %q, want one line for db", got)
	}
	if text := result.Plan.Text(); !strings.Contains(text, "volume "+databaseVolume+": new and empty") || !strings.Contains(text, "with new, empty storage") {
		t.Errorf("plan: got\n%s\nwant the new volume and the notice for empty storage", text)
	}

	// The service was ready in the prepare phase, before any server was
	// rolled out.
	ready, started := -1, -1
	for index, e := range run.events.events {
		switch e := e.(type) {
		case output.StatefulFinished:
			ready = index
			if e.Phase != output.PhasePrepare {
				t.Errorf("db: got its end in the phase %s, want %s", e.Phase, output.PhasePrepare)
			}
		case output.ServerStarted:
			if started < 0 {
				started = index
			}
		default:
		}
	}
	if ready < 0 || started < ready {
		t.Errorf("order: got db at the event %d and the first server at %d, want db first", ready, started)
	}

	container := w.databaseContainer()
	if container.Name != "shop-default-db" || container.Labels[deploy.LabelProject] != "shop" || container.Labels[deploy.LabelEnvironment] != "default" {
		t.Errorf("container of db: got the name %q and the labels %v, want its one name and the labels of the project", container.Name, container.Labels)
	}
	if got, _ := w.environmentOf(t, web1, database, "POSTGRES_PASSWORD"); got != databaseSecret {
		t.Errorf("variable POSTGRES_PASSWORD of db: got another value, want that of the secret")
	}
	record, content := w.databaseRecord()
	if record == nil || record.Current.Image != databaseOne || !strings.Contains(content, "db_password") || strings.Contains(content, databaseSecret) {
		t.Errorf("record of db: got %s, want the digest, the name of the secret and not its value", content)
	}
	volume, err := w.servers[web1].VolumeInspect(t.Context(), databaseVolume)
	if err != nil || volume.Labels[deploy.LabelProject] != "shop" || volume.Labels[deploy.LabelEnvironment] != "default" {
		t.Errorf("volume of db: got %+v and %v, want it with the labels of the project", volume, err)
	}

	w.moved(databaseTwo)
	run = w.attempt(t.Context(), 2, versioned(versionTwo), plain(), withDatabase(taggedTwo))
	if run.result.Class != exit.Success || databaseResult(run.result) != "none: image" {
		t.Errorf("next version: got the class %d with %s and db %q, want 0 and the image not applied", run.result.Class, codes(run.result), databaseResult(run.result))
	}
	if after := w.databaseContainer(); after.ID != container.ID || after.StartedAt != container.StartedAt {
		t.Errorf("container of db after the next version: got %s, want %s untouched", after.ID, container.ID)
	}
	if got := summaryOf(run.events); len(got) != 0 {
		t.Errorf("summary of the next version: got %q, want no line for a service that is left as it is", got)
	}
}

// A registry that cannot be reached does not fail the deployment of a
// stateful service that its server holds: the service keeps the image of
// its record, and a warning names both. A service that the server lacks
// needs the image, and the deployment is refused before a lock is taken.
//
// Cases DAT-003-3, IMG-029-5 and IMG-029-9.
//
// Spec: DAT-003, DAT-008, IMG-029
func TestDeploy_StatefulServiceWithoutItsRegistry(t *testing.T) {
	t.Parallel()
	t.Run("service_that_exists", func(t *testing.T) {
		t.Parallel()
		w := statefulWorld(t, shopStateful)
		w.storedDatabase()
		before := w.databaseContainer()
		w.servers[web1].RefuseRegistry(registryData)
		run := w.attempt(t.Context(), 2, versioned(versionTwo), plain(), withDatabase(taggedTwo))
		if run.result.Class != exit.Success || databaseResult(run.result) != "none:" {
			t.Errorf("result: got the class %d with %s and db %q, want 0 and db left as it is", run.result.Class, codes(run.result), databaseResult(run.result))
		}
		if !run.events.warned(warningImageNotChecked, web1) {
			t.Errorf("warnings: got none with the code %s, want one for db", warningImageNotChecked)
		}
		if text := run.result.Plan.Text(); !strings.Contains(text, databaseOne) {
			t.Errorf("plan: got\n%s\nwant the recorded image %s", text, databaseOne)
		}
		if after := w.databaseContainer(); after.ID != before.ID {
			t.Errorf("container of db: got %s, want %s untouched", after.ID, before.ID)
		}
	})
	// A container whose record is gone or cannot be read is a service that
	// the server holds as well, also when the image lacks its platform.
	for _, tt := range []struct {
		name     string
		content  string
		platform bool
		warning  bool
	}{
		{name: "container_without_a_record", warning: true},
		{name: "container_with_an_unreadable_record", content: "{", warning: true},
		{name: "container_without_a_record_and_an_image_of_another_platform", platform: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := statefulWorld(t, shopStateful)
			w.storedDatabase()
			before := w.databaseContainer()
			file, err := w.namespace.StatefulFile(database)
			if err != nil {
				t.Fatalf("StatefulFile: got %v, want no error", err)
			}
			if tt.content == "" {
				err = os.Remove(filepath.Join(w.servers[web1].Files().Root(), file))
			} else {
				err = os.WriteFile(filepath.Join(w.servers[web1].Files().Root(), file), []byte(tt.content), 0o600)
			}
			if err != nil {
				t.Fatalf("change the record of db: got %v, want no error", err)
			}
			if tt.platform {
				w.servers[web1].PublishIndex(model.Image{Process: healthy(), Platform: "linux/arm64"}, databaseTwo, taggedDatabase)
			} else {
				w.servers[web1].RefuseRegistry(registryData)
			}
			// The monitor holds that every record can be read, so the run is
			// made without it.
			reach, events := w.direct(), &recorder{}
			request := w.request(2, versioned(versionTwo), reach, events)
			withDatabase(taggedTwo)(&request, reach)
			result := Deploy(t.Context(), request)
			if result.Class != exit.Success || databaseResult(result) != "none:" {
				t.Errorf("result: got the class %d with %s and db %q, want 0 and db left as it is", result.Class, codes(result), databaseResult(result))
			}
			if events.warned(warningImageNotChecked, web1) != tt.warning {
				t.Errorf("warnings: got one with the code %s: %t, want %t", warningImageNotChecked, !tt.warning, tt.warning)
			}
			if after := w.databaseContainer(); after.ID != before.ID || after.StartedAt != before.StartedAt {
				t.Errorf("container of db: got %s, want %s untouched", after.ID, before.ID)
			}
		})
	}
	t.Run("service_that_is_missing", func(t *testing.T) {
		t.Parallel()
		w := statefulWorld(t, shopStateful)
		w.servers[web1].RefuseRegistry(registryData)
		run := w.attempt(t.Context(), 1, versioned(versionOne), plain(), withDatabase(taggedOne))
		if run.result.Class != exit.Refused || !strings.HasPrefix(codes(run.result), "image.not_resolved/4") {
			t.Errorf("result: got the class %d with %s, want 4 and image.not_resolved", run.result.Class, codes(run.result))
		}
		w.untouchedByChecks(t)
	})
}

// A stateful service whose container is gone is created again from its
// record: with the recorded digest, which the server pulls, without the
// changed configuration, and on the volume that exists.
//
// Case DAT-007-7.
//
// Spec: DAT-003, DAT-007, IMG-042, SCT-026
func TestDeploy_StatefulServiceFromItsRecord(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, shopStateful)
	w.storedDatabase()
	server := w.servers[web1]
	if err := server.ContainerRemove(t.Context(), w.databaseContainer().ID, engine.RemoveOptions{Force: true}); err != nil {
		t.Fatalf("ContainerRemove: got %v, want no error", err)
	}
	if err := server.ImageRemove(t.Context(), databaseOne); err != nil {
		t.Fatalf("ImageRemove: got %v, want no error", err)
	}
	w.moved(databaseTwo)
	w.effective, w.inventory = w.configured(shopStateful + "    command: [postgres, -c, fsync=on]\n")

	run := w.attempt(t.Context(), 2, versioned(versionOne), plain(), withDatabase(taggedOne))
	if run.result.Class != exit.Success || databaseResult(run.result) != "create_from_record:done definition,image" {
		t.Fatalf("result: got the class %d with %s and db %q, want 0 and db created from its record with both changes not applied", run.result.Class, codes(run.result), databaseResult(run.result))
	}
	if got := summaryOf(run.events); !slices.Equal(got, []string{"db on web1: created again from its record"}) {
		t.Errorf("summary: got %q, want one line for db", got)
	}
	if record, _ := w.databaseRecord(); record == nil || record.Current.Image != databaseOne {
		t.Errorf("record of db: got %+v, want the digest %s", record, databaseOne)
	}
	if got, _ := w.environmentOf(t, web1, database, "POSTGRES_PASSWORD"); got != databaseSecret {
		t.Errorf("variable POSTGRES_PASSWORD of db: got another value, want that of the secret")
	}
}

// A record may name a secret that the configuration no longer gives to
// the service: nothing is created from it.
//
// Spec: SCT-026, DAT-007
func TestDeploy_StatefulServiceWhoseSecretIsNotGiven(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, shopStateful)
	w.storedDatabase()
	if err := w.servers[web1].ContainerRemove(t.Context(), w.databaseContainer().ID, engine.RemoveOptions{Force: true}); err != nil {
		t.Fatalf("ContainerRemove: got %v, want no error", err)
	}
	w.effective, w.inventory = w.configured(strings.Replace(shopStateful, "{secret: db_password}", "changeme", 1))
	run := w.attempt(t.Context(), 2, versioned(versionTwo), plain(), withDatabase(taggedTwo))
	if run.result.Class != exit.Refused || codes(run.result) != "secret.not_given/4@web1" {
		t.Errorf("result: got the class %d with %s, want 4 and secret.not_given", run.result.Class, codes(run.result))
	}
	if got := w.records(web1); strings.Contains(got, "2:") {
		t.Errorf("records of web1: got %q, want no record of the refused deployment", got)
	}
}

// A stateful service that does not become ready ends the deployment
// before an application service on any server is touched: the previous
// release keeps running everywhere, and the error names both commands
// that create the service.
//
// Case DAT-007-3.
//
// Spec: REL-023, DAT-007, CLI-029
func TestDeploy_StatefulServiceThatFails(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, shopStateful)
	for _, name := range w.names {
		w.servers[name].Publish(model.Image{Process: failing()}, databaseOne, taggedDatabase)
	}
	run := w.attempt(t.Context(), 1, versioned(versionOne), plain(), withDatabase(taggedOne))
	if run.result.Class != exit.Failed || run.result.StateAfter != output.AfterUnchanged || outcomes(run.result) != "web1:failed web2:not_started web3:not_started" {
		t.Fatalf("result: got the class %d, %s, %s and %s, want 1, unchanged and web1 failed", run.result.Class, run.result.StateAfter, outcomes(run.result), codes(run.result))
	}
	if got := databaseResult(run.result); got != "create:failed" {
		t.Errorf("result of db: got %q, want create:failed", got)
	}
	for _, name := range w.names {
		if got := w.serving(name); got != "" {
			t.Errorf("containers of %s: got %q, want none", name, got)
		}
	}
	failure := run.result.Errors[0]
	if next := nextOf(failure); !strings.Contains(next, "starshift service start db") || !strings.Contains(next, "starshift service update db") {
		t.Errorf("next actions: got %q, want both commands that create db", next)
	}
	if failure.Scope.Phase != string(output.PhasePrepare) {
		t.Errorf("phase of the error: got %q, want %s", failure.Scope.Phase, output.PhasePrepare)
	}
}

// A stateful service that was created stays when a later step fails: the
// command ends with exit class 5 although no application service was
// made current, and the result lists the service.
//
// Spec: CLI-029, CLI-023, REL-035
func TestDeploy_FailureAfterAStatefulServiceWasCreated(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, shopStateful)
	for _, name := range w.names {
		w.servers[name].Publish(model.Image{Process: failing()}, imageOne, taggedOne)
	}
	run := w.attempt(t.Context(), 1, versioned(versionOne), plain(), withDatabase(taggedOne))
	if run.result.Class != exit.Partial || run.result.StateAfter != output.AfterPartial || outcomes(run.result) != "web1:failed web2:failed web3:not_started" {
		t.Errorf("result: got the class %d, %s and %s, want 5, partial and the servers failed", run.result.Class, run.result.StateAfter, outcomes(run.result))
	}
	if got := databaseResult(run.result); got != "create:done" {
		t.Errorf("result of db: got %q, want create:done", got)
	}
	if got := w.databaseContainer().State; got != engine.StateRunning {
		t.Errorf("container of db: got %s, want it running", got)
	}
}

// A configuration that makes an application service a stateful one is
// refused in the preflight phase, and its container is not touched.
//
// Case DAT-008-2 and DAT-008-3.
//
// Spec: DAT-008
func TestDeploy_ServiceThatBecomesStateful(t *testing.T) {
	t.Parallel()
	application := shop + "  db:\n    servers: [web1]\n    image: \"data.example.com/postgres:17\"\n"
	w := statefulWorld(t, application)
	w.storedDatabase()
	before := w.databaseContainer()
	w.effective, w.inventory = w.configured(application + "    stateful: true\n")
	run := w.attempt(t.Context(), 2, versioned(versionTwo), plain(), withDatabase(taggedTwo))
	if run.result.Class != exit.Refused || codes(run.result) != "service.kind_changed/4@web1" {
		t.Errorf("result: got the class %d with %s, want 4 and service.kind_changed", run.result.Class, codes(run.result))
	}
	if after := w.databaseContainer(); after.ID != before.ID {
		t.Errorf("container of db: got %s, want %s untouched", after.ID, before.ID)
	}
}

// The first deployment of a configuration with a stateful service,
// interrupted on the server of the service at the start of its container
// and after it was made current: running the deployment again completes
// it.
//
// Cases DAT-007-6 and DAT-008-5.
//
// Spec: DAT-007, DAT-008, REL-023, REL-037, STA-012, STA-020
func TestScenario_StatefulService(t *testing.T) {
	t.Parallel()
	s := scenarioIn(func(tb testing.TB) *world {
		tb.Helper()
		return statefulWorld(tb, shopStateful)
	}, func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result {
		request := w.request(attempt, versioned(versionOne), reach, events)
		request.take = held.take
		withDatabase(taggedOne)(&request, reach)
		return Deploy(ctx, request)
	})
	// The first container that web1 starts is that of db.
	run(t, s, part{kinds: []fault.Kind{fault.DeathBefore, fault.DeathAfter, fault.Signal}, only: firstOf(web1, "ContainerStart")})
}

// firstOf accepts the first boundary of an operation on a server.
func firstOf(server, op string) func(fault.Call) bool {
	at := 0
	return func(call fault.Call) bool {
		if call.Server != server || call.Op != op {
			return false
		}
		if at == 0 || call.Local < at {
			at = call.Local
		}
		return call.Local == at
	}
}
