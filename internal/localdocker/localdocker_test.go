package localdocker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/stop"
)

// testTimeout is the time that a query of a test has for its answer.
const testTimeout = 20 * time.Second

// asQueryError returns the QueryError that err is, and fails the test
// for every other error.
func asQueryError(t *testing.T, err error) *QueryError {
	t.Helper()
	var failure *QueryError
	if !errors.As(err, &failure) {
		t.Fatalf("got the error %v, want a QueryError", err)
	}
	return failure
}

// The queries only read. The list of the queries is the list of what the
// package can start: every argument list is a constant, begins with a
// command that changes nothing and names no value.
//
// Spec: OPR-023
// Spec: SEC-015
func TestQueries_OnlyRead(t *testing.T) {
	want := [][]string{
		{"info", "--format", "{{json .}}"},
		{"buildx", "ls", "--format", "{{json .}}"},
	}
	if got := Queries(); !reflect.DeepEqual(got, want) {
		t.Errorf("Queries: got %q, want %q", got, want)
	}
	// Words of commands that pull, build, create or remove.
	changing := []string{"build", "bake", "create", "rm", "prune", "pull", "push", "run", "start", "stop", "use", "load", "tag", "login", "--bootstrap"}
	for _, query := range Queries() {
		for _, argument := range query {
			if slices.Contains(changing, argument) {
				t.Errorf("query %q: got the word %q, want a query that only reads", query, argument)
			}
		}
	}
}

// Info reads the version of the program and of Buildx, whether the
// engine answers, and the image store, from the output as the program
// prints it.
//
// Spec: OPR-024
func TestClient_Info(t *testing.T) {
	plugin := "/usr/libexec/docker/cli-plugins/docker-buildx"
	tests := []struct {
		name  string
		reply reply
		want  Info
	}{
		{
			name:  "engine_with_the_containerd_image_store",
			reply: reply{Stdout: testdata(t, "info.json")},
			want: Info{
				ClientVersion: "29.1.3",
				Buildx:        Buildx{Installed: true, Path: plugin, Stated: "0.30.1", Version: Version{Major: 0, Minor: 30, Patch: 1}, Known: true},
				Engine:        Engine{Answers: true, Version: "29.1.3", StorageDriver: "overlayfs", Store: StoreContainerd},
			},
		},
		{
			// The program prints its own description, writes the reason to
			// standard error and ends with the exit status 1.
			name: "engine_that_does_not_answer",
			reply: reply{
				Stdout: testdata(t, "info-engine-does-not-answer.json"),
				Stderr: "failed to connect to the docker API at unix:///var/run/docker.sock; check if the path is correct and if the daemon is running: dial unix /var/run/docker.sock: connect: no such file or directory\n",
				Status: 1,
			},
			want: Info{
				ClientVersion: "29.1.3",
				Buildx:        Buildx{Installed: true, Path: plugin, Stated: "0.30.1", Version: Version{Major: 0, Minor: 30, Patch: 1}, Known: true},
				Engine:        Engine{Problem: `"failed to connect to the docker API at unix:///var/run/docker.sock; check if the path is correct and if the daemon is running: dial unix /var/run/docker.sock: connect: no such file or directory"`},
			},
		},
		{
			name:  "engine_that_reports_its_error_in_the_object",
			reply: reply{Stdout: `{"ServerErrors":["Cannot connect to the Docker daemon at unix:///var/run/docker.sock.\nIs the docker daemon running?"],"ClientInfo":{"Version":"27.5.1","Plugins":[]}}`},
			want:  Info{ClientVersion: "27.5.1", Engine: Engine{Problem: `"Cannot connect to the Docker daemon at unix:///var/run/docker.sock."`}},
		},
		{
			name: "engine_with_the_classic_image_store",
			reply: reply{Stdout: `{"ServerVersion":"29.10.2","Driver":"overlay2","DriverStatus":[["Backing Filesystem","extfs"],["Supports d_type","true"]],` +
				`"ClientInfo":{"Version":"29.10.2","Plugins":[{"Name":"compose","Version":"v2.40.3"},{"Name":"buildx","Version":"v0.39.1","Path":"` + plugin + `"}]}}`},
			want: Info{
				ClientVersion: "29.10.2",
				Buildx:        Buildx{Installed: true, Path: plugin, Stated: "v0.39.1", Version: Version{Major: 0, Minor: 39, Patch: 1}, Known: true},
				Engine:        Engine{Answers: true, Version: "29.10.2", StorageDriver: "overlay2", Store: StoreClassic},
			},
		},
		{
			name:  "no_buildx",
			reply: reply{Stdout: `{"ServerVersion":"29.10.2","Driver":"overlayfs","DriverStatus":[["driver-type","io.containerd.snapshotter.v1"]],"ClientInfo":{"Version":"29.10.2","Plugins":[{"Name":"compose","Version":"v2.40.3"}]}}`},
			want:  Info{ClientVersion: "29.10.2", Engine: Engine{Answers: true, Version: "29.10.2", StorageDriver: "overlayfs", Store: StoreContainerd}},
		},
		{
			name: "buildx_that_cannot_be_used",
			reply: reply{Stdout: `{"ServerVersion":"29.10.2","Driver":"overlayfs","DriverStatus":[["driver-type","io.containerd.snapshotter.v1"]],` +
				`"ClientInfo":{"Version":"29.10.2","Plugins":[{"Name":"buildx","Path":"` + plugin + `","Err":"failed to fetch metadata: fork/exec: exec format error"}]}}`},
			want: Info{
				ClientVersion: "29.10.2",
				Buildx:        Buildx{Installed: true, Path: plugin, Problem: `"failed to fetch metadata: fork/exec: exec format error"`},
				Engine:        Engine{Answers: true, Version: "29.10.2", StorageDriver: "overlayfs", Store: StoreContainerd},
			},
		},
		{
			name:  "version_of_buildx_that_names_no_numbers",
			reply: reply{Stdout: `{"ServerVersion":"29.10.2","ClientInfo":{"Version":"29.10.2","Plugins":[{"Name":"buildx","Version":"dev\u001b[31m"}]}}`},
			want: Info{
				ClientVersion: "29.10.2",
				Buildx:        Buildx{Installed: true, Stated: "dev?[31m"},
				Engine:        Engine{Answers: true, Version: "29.10.2", Store: StoreClassic},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, map[string]reply{infoKey(): tt.reply}, testTimeout)
			got, err := f.client.Info(context.Background())
			if err != nil {
				t.Fatalf("Info: got error %v, want none", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Info:\n got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

// A query whose answer cannot be obtained is a QueryError that names the
// query and the reason: output that is not understood, a program that
// fails without output, more output than the limit, a program that a
// signal ended, and a program that never answers.
//
// Spec: OPR-024
func TestClient_Info_NoAnswer(t *testing.T) {
	tests := []struct {
		name    string
		reply   reply
		timeout time.Duration
		want    string
	}{
		{name: "text", reply: reply{Stdout: "Client: Docker Engine - Community\n Version: 29.10.2\n"}, want: `the output was not understood: it begins with "Client: Docker Engine - Community\n Version: 29.10.2"`},
		{name: "object_without_the_program", reply: reply{Stdout: `{"ServerVersion":"29.10.2"}`}, want: `the output was not understood: it begins with "{\"ServerVersion\":\"29.10.2\"}"`},
		{name: "list", reply: reply{Stdout: `[]`}, want: `the output was not understood: it begins with "[]"`},
		{name: "no_output", reply: reply{}, want: `the output was not understood: it begins with ""`},
		{name: "failure_without_output", reply: reply{Stderr: "\nunknown flag: --format\nSee 'docker info --help'.\n", Status: 125}, want: `the program failed: "unknown flag: --format"`},
		{name: "more_output_than_the_limit", reply: reply{Stdout: strings.Repeat(" ", 1<<16), Repeat: 16}, want: "more than 1048576 bytes of output"},
		{name: "ended_by_a_signal", reply: reply{Signal: true}, want: `the program did not run to its end: "signal: killed"`},
		{name: "never_answers", reply: reply{Hang: true}, timeout: 300 * time.Millisecond, want: "no answer within 300ms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			timeout := tt.timeout
			if timeout == 0 {
				timeout = testTimeout
			}
			f := newFake(t, map[string]reply{infoKey(): tt.reply}, timeout)
			began := time.Now()
			_, err := f.client.Info(context.Background())
			failure := asQueryError(t, err)
			if failure.Query != "docker info --format {{json .}}" || failure.Reason != tt.want {
				t.Errorf("Info: got the query %q and the reason %q, want docker info --format {{json .}} and %q", failure.Query, failure.Reason, tt.want)
			}
			if failure.Error() != failure.Query+": "+failure.Reason {
				t.Errorf("Error: got %q, want the query and the reason", failure.Error())
			}
			if took := time.Since(began); took > testTimeout {
				t.Errorf("Info: got an answer after %s, want the limit of the query to end it", took)
			}
		})
	}
}

// Builders reads the builders with their drivers and platforms, and the
// one that Buildx selects by default.
//
// Spec: OPR-024
func TestClient_Builders(t *testing.T) {
	tests := []struct {
		name  string
		reply reply
		want  []Builder
	}{
		{
			// Buildx prints the object of a builder again for its node.
			name:  "default_builder",
			reply: reply{Stdout: testdata(t, "builders.jsonl")},
			want: []Builder{{
				Name: "default", Driver: "docker", Current: true,
				Nodes: []Node{{Name: "default", Status: "running", Platforms: []string{"linux/amd64", "linux/amd64/v2", "linux/amd64/v3"}}},
			}},
		},
		{
			name:  "engine_that_does_not_answer",
			reply: reply{Stdout: testdata(t, "builders-engine-does-not-answer.jsonl")},
			want: []Builder{{
				Name: "default", Current: true,
				Problem: `"Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?"`,
				Nodes:   []Node{{}},
			}},
		},
		{
			name: "several_builders",
			reply: reply{Stdout: `{"Name":"default","Driver":"docker","Current":false,"Nodes":[{"Name":"default","Status":"running","Platforms":["linux/amd64"]}]}` + "\n" +
				`{"Name":"cross","Driver":"docker-container","Current":true,"Nodes":[` +
				`{"Name":"cross0","Status":"running","Platforms":["linux/arm64*","linux/amd64"]},` +
				`{"Name":"cross1","Status":"running","Platforms":["linux/amd64","linux/riscv64"]},` +
				`{"Name":"cross2","Status":"inactive"},` +
				`{"Name":"cross3","Err":"failed to find driver \"remote\"\nmore"}]}` + "\n"},
			want: []Builder{
				{Name: "default", Driver: "docker", Nodes: []Node{{Name: "default", Status: "running", Platforms: []string{"linux/amd64"}}}},
				{
					Name: "cross", Driver: "docker-container", Current: true,
					Nodes: []Node{
						{Name: "cross0", Status: "running", Platforms: []string{"linux/arm64", "linux/amd64"}},
						{Name: "cross1", Status: "running", Platforms: []string{"linux/amd64", "linux/riscv64"}},
						{Name: "cross2", Status: "inactive"},
						{Name: "cross3", Problem: `"failed to find driver \"remote\""`},
					},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, map[string]reply{buildersKey(): tt.reply}, testTimeout)
			got, err := f.client.Builders(context.Background())
			if err != nil {
				t.Fatalf("Builders: got error %v, want none", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Builders:\n got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestBuilder_PlatformsAndFault(t *testing.T) {
	builder := Builder{Name: "cross", Nodes: []Node{
		{Name: "cross0", Platforms: []string{"linux/arm64", "linux/amd64"}},
		{Name: "cross1", Platforms: []string{"linux/amd64", "linux/riscv64"}},
		{Name: "cross2", Problem: `"no route"`},
	}}
	if got, want := builder.Platforms(), []string{"linux/arm64", "linux/amd64", "linux/riscv64"}; !slices.Equal(got, want) {
		t.Errorf("Platforms: got %q, want %q", got, want)
	}
	if got := builder.Fault(); got != `"no route"` {
		t.Errorf("Fault: got %q, want the problem of the node", got)
	}
	builder.Problem = `"no driver"`
	if got := builder.Fault(); got != `"no driver"` {
		t.Errorf("Fault: got %q, want the problem of the builder first", got)
	}
	if got := (Builder{Name: "idle", Nodes: []Node{{Name: "idle0", Status: "inactive"}}}); len(got.Platforms()) != 0 || got.Fault() != "" {
		t.Errorf("builder that does not run: got the platforms %q and the fault %q, want neither", got.Platforms(), got.Fault())
	}
}

// Spec: OPR-024
func TestClient_Builders_NoAnswer(t *testing.T) {
	tests := []struct {
		name    string
		reply   reply
		timeout time.Duration
		want    string
	}{
		{name: "no_builder", reply: reply{}, want: `the output was not understood: it begins with ""`},
		{name: "table", reply: reply{Stdout: "NAME/NODE DRIVER/ENDPOINT STATUS\ndefault* docker\n"}, want: `the output was not understood: it begins with "NAME/NODE DRIVER/ENDPOINT STATUS\ndefault* docker"`},
		{name: "builder_without_a_name", reply: reply{Stdout: `{"Driver":"docker"}`}, want: `the output was not understood: it begins with "{\"Driver\":\"docker\"}"`},
		{name: "platforms_in_another_form", reply: reply{Stdout: `{"Name":"default","Nodes":[{"Platforms":[{"os":"linux"}]}]}`}, want: `the output was not understood: it begins with "{\"Name\":\"default\",\"Nodes\":[{\"Platforms\":[{\"os\":\"linux\"}]}]}"`},
		{name: "failure", reply: reply{Stderr: "docker: unknown command: docker buildx\n\nRun 'docker --help' for more information\n", Status: 1}, want: `the program failed: "docker: unknown command: docker buildx"`},
		{name: "failure_without_a_message", reply: reply{Status: 1}, want: "the program failed"},
		{name: "never_answers", reply: reply{Hang: true}, timeout: 300 * time.Millisecond, want: "no answer within 300ms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			timeout := tt.timeout
			if timeout == 0 {
				timeout = testTimeout
			}
			f := newFake(t, map[string]reply{buildersKey(): tt.reply}, timeout)
			_, err := f.client.Builders(context.Background())
			failure := asQueryError(t, err)
			if failure.Query != "docker buildx ls --format {{json .}}" || failure.Reason != tt.want {
				t.Errorf("Builders: got the query %q and the reason %q, want docker buildx ls --format {{json .}} and %q", failure.Query, failure.Reason, tt.want)
			}
		})
	}
}

// Every start of the program has exactly the argument list of its query,
// and the environment holds the search path with its absolute entries,
// the home directory and the variables that select the configuration of
// Docker, the engine and the builder. Nothing else of the environment of
// starshift reaches the program.
//
// Spec: SEC-015
// Spec: SEC-014
func TestClient_StartsAndEnvironment(t *testing.T) {
	f := newFake(t, map[string]reply{
		infoKey():     {Stdout: testdata(t, "info.json")},
		buildersKey(): {Stdout: testdata(t, "builders.jsonl")},
	}, 0)
	home, config := t.TempDir(), t.TempDir()
	f.client = New(NewEnvironment(environmentOf(map[string]string{
		"PATH":              "relative" + string(os.PathListSeparator) + string(os.PathListSeparator) + f.folder + string(os.PathListSeparator) + ".",
		"HOME":              home,
		"DOCKER_CONFIG":     config,
		"DOCKER_CONTEXT":    "desktop",
		"DOCKER_HOST":       "unix:///run/user/1000/docker.sock",
		"DOCKER_TLS_VERIFY": "1",
		"DOCKER_CERT_PATH":  "/certificates",
		"BUILDX_BUILDER":    "cross",
		"BUILDX_CONFIG":     "/buildx",
		// None of these reaches the program.
		"SSH_AUTH_SOCK":       "/run/agent.socket",
		"STARSHIFT_VERSION":   "1.2.3",
		"DATABASE_URL":        "value-of-a-variable",
		"DOCKER_AUTH_CONFIG":  `{"auths":{}}`,
		"BUILDX_EXPERIMENTAL": "1",
		"USER":                "operator",
		"XDG_RUNTIME_DIR":     "/run/user/1000",
	})), 0)
	if f.client.timeout != DefaultTimeout {
		t.Errorf("timeout: got %s, want the default %s for a timeout of zero", f.client.timeout, DefaultTimeout)
	}
	if _, err := f.client.Info(context.Background()); err != nil {
		t.Fatalf("Info: got error %v, want none", err)
	}
	if _, err := f.client.Builders(context.Background()); err != nil {
		t.Fatalf("Builders: got error %v, want none", err)
	}
	wantEnv := []string{
		"PATH=" + f.folder,
		"HOME=" + home,
		"DOCKER_CONFIG=" + config,
		"DOCKER_CONTEXT=desktop",
		"DOCKER_HOST=unix:///run/user/1000/docker.sock",
		"DOCKER_TLS_VERIFY=1",
		"DOCKER_CERT_PATH=/certificates",
		"BUILDX_BUILDER=cross",
		"BUILDX_CONFIG=/buildx",
	}
	want := []started{
		{Args: []string{"info", "--format", "{{json .}}"}, Env: wantEnv},
		{Args: []string{"buildx", "ls", "--format", "{{json .}}"}, Env: wantEnv},
	}
	if got := f.starts(); !reflect.DeepEqual(got, want) {
		t.Errorf("starts of the program:\n got %+v\nwant %+v", got, want)
	}
}

// The environment of the program is never nil, also where no variable
// is set: a nil environment would pass on the environment of starshift.
func TestEnvironment_Process(t *testing.T) {
	if got := NewEnvironment(environmentOf(nil)).process(); got == nil || len(got) != 0 {
		t.Errorf("process: got %#v, want an empty environment that is not nil", got)
	}
}

// The program is looked up in the absolute entries of the search path
// alone, in their order. A program in the current directory is never
// found through a relative or an empty entry, and nothing is started.
//
// Case SEC-014-1 and case SEC-014-2, for the docker program.
//
// Spec: SEC-014
func TestClient_SearchPath(t *testing.T) {
	separator := string(os.PathListSeparator)
	first, second, empty := t.TempDir(), t.TempDir(), t.TempDir()
	place := func(folder string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(folder, Program)
		if err := os.WriteFile(path, []byte("#!/bin/false\n"), mode); err != nil {
			t.Fatalf("write %s: got error %v, want none", path, err)
		}
		return path
	}
	inFirst, inSecond := place(first, 0o755), place(second, 0o755)
	notExecutable, directory := t.TempDir(), t.TempDir()
	place(notExecutable, 0o644)
	if err := os.Mkdir(filepath.Join(directory, Program), 0o755); err != nil { //nolint:gosec // A folder of the test in its temporary directory.
		t.Fatalf("create a directory with the name of the program: got error %v, want none", err)
	}
	// The current directory holds a program with the name.
	current := t.TempDir()
	place(current, 0o755)
	t.Chdir(current)

	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "first_entry", path: first + separator + second, want: inFirst},
		{name: "order_of_the_entries", path: second + separator + first, want: inSecond},
		{name: "entry_without_the_program", path: empty + separator + second, want: inSecond},
		{name: "file_that_is_not_executable", path: notExecutable + separator + second, want: inSecond},
		{name: "directory_with_the_name", path: directory + separator + second, want: inSecond},
		{name: "entry_that_does_not_exist", path: filepath.Join(empty, "missing") + separator + first, want: inFirst},
		{name: "relative_entry_before_an_absolute_one", path: "." + separator + first, want: inFirst},
		{name: "empty_entry_before_an_absolute_one", path: separator + first, want: inFirst},
		{name: "relative_entries_only", path: "." + separator + "bin" + separator},
		{name: "empty_path"},
		{name: "no_entry_with_the_program", path: empty},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := New(NewEnvironment(environmentOf(map[string]string{"PATH": tt.path})), testTimeout)
			got, found := client.Path()
			if got != tt.want || found != (tt.want != "") {
				t.Errorf("Path: got %q and %t, want %q", got, found, tt.want)
			}
			if tt.want != "" {
				return
			}
			if _, err := client.Info(context.Background()); !errors.Is(err, ErrNotFound) {
				t.Errorf("Info: got the error %v, want ErrNotFound", err)
			}
			if _, err := client.Builders(context.Background()); !errors.Is(err, ErrNotFound) {
				t.Errorf("Builders: got the error %v, want ErrNotFound", err)
			}
		})
	}
}

// A program that cannot be started is a QueryError, with the reason.
func TestClient_ProgramThatCannotBeStarted(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, Program), []byte("no program\n"), 0o755); err != nil { //nolint:gosec // The file is a program of the test in its temporary directory.
		t.Fatalf("write the file: got error %v, want none", err)
	}
	client := New(NewEnvironment(environmentOf(map[string]string{"PATH": folder})), testTimeout)
	_, err := client.Info(context.Background())
	if failure := asQueryError(t, err); !strings.HasPrefix(failure.Reason, "the program could not be started: ") {
		t.Errorf("Info: got the reason %q, want that the program could not be started", failure.Reason)
	}
}

// A query that the caller ends returns the reason of its context, and
// the program is ended.
//
// Spec: CLI-032
func TestClient_EndedByTheCaller(t *testing.T) {
	f := newFake(t, map[string]reply{infoKey(): {Hang: true}}, testTimeout)
	ctx, end := context.WithCancelCause(context.Background())
	defer end(nil)
	reason := &stop.EndError{Signal: stop.Interrupt}
	timer := time.AfterFunc(300*time.Millisecond, func() { end(reason) })
	defer timer.Stop()
	_, err := f.client.Info(ctx)
	var got *stop.EndError
	if !errors.As(err, &got) || got != reason {
		t.Errorf("Info: got the error %v, want one that wraps the reason of the context", err)
	}
	var failure *QueryError
	if errors.As(err, &failure) {
		t.Errorf("Info: got a QueryError, want the error of a query that the caller ended")
	}
}

// An invocation that ends at once ends the program, although nothing
// ended the context of the query, and starts no program afterwards.
//
// Spec: CLI-032
func TestClient_InvocationEndedAtOnce(t *testing.T) {
	f := newFake(t, map[string]reply{infoKey(): {Hang: true}}, testTimeout)
	ctx, control := stop.NewContext(context.Background())
	done := make(chan error, 1)
	began := time.Now()
	go func() {
		_, err := f.client.Info(ctx)
		done <- err
	}()
	// The stand-in records its start before it stays.
	for deadline := time.Now().Add(testTimeout); len(f.starts()) == 0; {
		if time.Now().After(deadline) {
			t.Fatalf("start of the stand-in: got none within %s", testTimeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
	control.EndAtOnce()
	select {
	case err := <-done:
		failure := asQueryError(t, err)
		if !strings.Contains(failure.Reason, "signal: killed") {
			t.Errorf("Info: got the reason %q, want that a signal ended the program", failure.Reason)
		}
	case <-time.After(testTimeout):
		t.Fatalf("Info: got no return within %s of the end of the invocation", testTimeout)
	}
	if took := time.Since(began); took >= testTimeout {
		t.Errorf("Info: got a return after %s, want the end of the invocation to end the program before the limit of the query", took)
	}
	if _, err := f.client.Builders(ctx); !errors.Is(err, stop.ErrEnded) {
		t.Errorf("Builders after the end: got the error %v, want stop.ErrEnded", err)
	}
	if starts := f.starts(); len(starts) != 1 {
		t.Errorf("starts of the program: got %d, want the one before the end of the invocation", len(starts))
	}
}

func TestParseVersion(t *testing.T) {
	tests := []struct {
		text string
		want Version
		ok   bool
	}{
		{text: "0.30.1", want: Version{Major: 0, Minor: 30, Patch: 1}, ok: true},
		{text: "v0.39.1", want: Version{Major: 0, Minor: 39, Patch: 1}, ok: true},
		{text: " v0.31.0\n", want: Version{Major: 0, Minor: 31, Patch: 0}, ok: true},
		{text: "v0.39.1-desktop.1", want: Version{Major: 0, Minor: 39, Patch: 1}, ok: true},
		{text: "0.30.1+ds1-0ubuntu1", want: Version{Major: 0, Minor: 30, Patch: 1}, ok: true},
		{text: "1.2.3~rc1", want: Version{Major: 1, Minor: 2, Patch: 3}, ok: true},
		{text: "12.0.123456", want: Version{Major: 12, Minor: 0, Patch: 123456}, ok: true},
		{text: ""},
		{text: "dev"},
		{text: "v"},
		{text: "0.31"},
		{text: "0.31."},
		{text: "0.31.x"},
		{text: "0..1"},
		{text: "0.31.0.1"},
		{text: "0.31.0rc1"},
		{text: "0.31.0 beta"},
		{text: "-0.31.0"},
		{text: "vv0.31.0"},
		{text: "0.31.1234567"},
		{text: "github.com/docker/buildx 0.30.1"},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			got, ok := parseVersion(tt.text)
			if got != tt.want || ok != tt.ok {
				t.Errorf("parseVersion(%q): got %v and %t, want %v and %t", tt.text, got, ok, tt.want, tt.ok)
			}
		})
	}
}

// The minimum version of Buildx is the one of the requirement.
//
// Spec: OPR-024
func TestVersion_AtLeast(t *testing.T) {
	if got := MinimumBuildx().String(); got != "0.31.0" {
		t.Errorf("MinimumBuildx: got %s, want 0.31.0", got)
	}
	tests := []struct {
		version Version
		want    bool
	}{
		{version: Version{Major: 0, Minor: 31, Patch: 0}, want: true},
		{version: Version{Major: 0, Minor: 31, Patch: 1}, want: true},
		{version: Version{Major: 0, Minor: 39, Patch: 0}, want: true},
		{version: Version{Major: 1, Minor: 0, Patch: 0}, want: true},
		{version: Version{Major: 0, Minor: 30, Patch: 9}, want: false},
		{version: Version{Major: 0, Minor: 9, Patch: 40}, want: false},
	}
	for _, tt := range tests {
		if got := tt.version.AtLeast(MinimumBuildx()); got != tt.want {
			t.Errorf("%s at least %s: got %t, want %t", tt.version, MinimumBuildx(), got, tt.want)
		}
	}
	if !(Version{Major: 0, Minor: 30, Patch: 2}).AtLeast(Version{Major: 0, Minor: 30, Patch: 1}) || (Version{Major: 0, Minor: 30, Patch: 0}).AtLeast(Version{Major: 0, Minor: 30, Patch: 1}) {
		t.Errorf("AtLeast: got a wrong order of two versions that differ in their last number")
	}
}

// A text of the program is shown shortened and without control
// characters.
func TestShownAndWord(t *testing.T) {
	long := strings.Repeat("a", 300)
	if got := shown(long); got != `"`+strings.Repeat("a", 200)+`..."` {
		t.Errorf("shown: got %q, want the first 200 bytes and the mark of a cut", got)
	}
	if got := shown("  red\x1b[31m\ttext\n"); got != `"red\x1b[31m\ttext"` {
		t.Errorf("shown: got %s, want the control characters escaped", got)
	}
	if got := word(" de\x00fault\x1b\xff\n"); got != "de?fault??" {
		t.Errorf("word: got %q, want every character that cannot be printed replaced", got)
	}
	if got := word(long); len(got) != 200 {
		t.Errorf("word: got %d bytes, want 200", len(got))
	}
	if got := firstLine("\n  \n second\nthird\n"); got != `"second"` {
		t.Errorf("firstLine: got %s, want the first line that is not empty", got)
	}
	if got := firstLine(" \n"); got != "" {
		t.Errorf("firstLine: got %q, want nothing for a text without a line", got)
	}
}
