package deploy

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// made is a secret value of a test. It is no credential.
type made string

func (m made) Reveal() []byte { return []byte(m) }
func (m made) IsZero() bool   { return m == "" }

// copying records the requests that a procedure sends about the files of
// a container, in their order, and the archives of the uploads. An upload
// fails with failUpload where that is set.
type copying struct {
	engine.Engine
	mu         sync.Mutex
	requests   []string
	uploads    map[string][]byte
	failUpload error
}

func (c *copying) note(request string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests = append(c.requests, request)
}

func (c *copying) ContainerCreate(ctx context.Context, spec engine.ContainerSpec) (string, error) {
	c.note("ContainerCreate")
	return c.Engine.ContainerCreate(ctx, spec)
}

func (c *copying) ContainerStart(ctx context.Context, id string) error {
	c.note("ContainerStart")
	return c.Engine.ContainerStart(ctx, id)
}

func (c *copying) ContainerStatPath(ctx context.Context, id, path string) (engine.PathStat, error) {
	c.note("ContainerStatPath " + path)
	return c.Engine.ContainerStatPath(ctx, id, path)
}

func (c *copying) ContainerReadFile(ctx context.Context, id, path string, limit int64) (engine.PathStat, []byte, error) {
	c.note("ContainerReadFile " + path)
	return c.Engine.ContainerReadFile(ctx, id, path, limit)
}

func (c *copying) ContainerUpload(ctx context.Context, id, path string, archive io.Reader) error {
	c.note("ContainerUpload " + path)
	content, err := io.ReadAll(archive)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.uploads == nil {
		c.uploads = map[string][]byte{}
	}
	c.uploads[path] = content
	c.mu.Unlock()
	if c.failUpload != nil {
		return c.failUpload
	}
	return c.Engine.ContainerUpload(ctx, id, path, bytes.NewReader(content))
}

// entry is one entry of an archive of an upload.
type entry struct {
	name     string
	mode     int64
	uid, gid int
	content  string
}

// entriesOf returns the entries of an archive.
func entriesOf(t *testing.T, archive []byte) []entry {
	t.Helper()
	var found []entry
	r := tar.NewReader(bytes.NewReader(archive))
	for {
		header, err := r.Next()
		if errors.Is(err, io.EOF) {
			return found
		}
		if err != nil {
			t.Fatalf("read the archive: got %v, want no error", err)
		}
		content, err := io.ReadAll(r)
		if err != nil {
			t.Fatalf("read the archive: got %v, want no error", err)
		}
		found = append(found, entry{name: header.Name, mode: header.Mode & 0o7777, uid: header.Uid, gid: header.Gid, content: string(content)})
	}
}

// The file system of the image of the tests of secret files: every path
// that it holds, so that a path that is missing does not exist.
func secretPaths() map[string]engine.PathStat {
	return map[string]engine.PathStat{
		"/etc":        {Name: "etc", Mode: fs.ModeDir | 0o755},
		"/etc/passwd": {Name: "passwd", Mode: 0o644},
		"/etc/group":  {Name: "group", Mode: 0o644},
		"/run":        {Name: "run", Mode: fs.ModeDir | 0o755},
	}
}

// secretImage adds an image of the tests of secret files with the given
// file system, user and volumes, and returns its reference.
func (w *world) secretImage(paths map[string]engine.PathStat, user string, volumes ...string) string {
	w.suffix++
	reference := fmt.Sprintf("registry.example.com/shop/secret@sha256:%064x", w.suffix)
	w.server.AddImage(model.Image{
		Process:  model.Process{Health: engine.HealthHealthy, HealthAfter: healthyAfter, Signals: map[string]model.Reaction{engine.SignalTerminate: {After: stopsAfter}}},
		Paths:    paths,
		Complete: true,
		Files: map[string]string{ //nolint:gosec // The files are a user database of a test, and hold no credential.
			"/etc/passwd": "root:x:0:0:root:/root:/bin/sh\n# a comment\napp:x:1000:1000::/home/app:/bin/sh\n",
			"/etc/group":  "root:x:0:\napp:x:1000:\nreaders:x:2000:app\n",
		},
		User:    user,
		Volumes: volumes,
	}, reference)
	return reference
}

// The secret files of a definition are copied into the new container
// after its creation and before its first start: one archive for each
// deepest existing directory, with the directories that are missing. A
// file has the exact bytes of the value, its mode and the user and group
// that the container runs as, resolved against the user database of the
// image. A created /run/secrets belongs to that user with the mode 0500,
// with read and search access for a class to which a file in it grants
// read access, and another created directory belongs to root with the
// mode 0755.
//
// Cases SCT-017-1 and SCT-018-1 against the model server.
//
// Spec: SCT-017, SCT-018
func TestDeploy_SecretFiles(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	const key, bundle = "made-up-signing-key\nsecond line\n", "made\x00up\xffbundle"
	tests := []struct {
		name string
		// user is the user of the image, and given the user of the
		// definition.
		user, given string
		uid, gid    int
		// reads are the files of the user database that are read.
		reads []string
	}{
		{name: "user_of_the_image", user: "app", uid: 1000, gid: 1000, reads: []string{"/etc/passwd"}},
		{name: "user_of_the_definition_with_a_group", user: "app", given: "app:readers", uid: 1000, gid: 2000, reads: []string{"/etc/passwd", "/etc/group"}},
		{name: "numbers", given: "1234:5678", uid: 1234, gid: 5678},
		{name: "number_without_an_account", given: "4321", uid: 4321, gid: 0, reads: []string{"/etc/passwd"}},
		{name: "root", uid: 0, gid: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			former := w.container(oldDefinition(), true)
			w.put(state.WantedRunning, oldRelease, former, false)
			service := w.wanted(StartFirst)
			service.Definition.Image = w.secretImage(secretPaths(), tt.user)
			service.Definition.User = tt.given
			service.Definition.Files = []File{
				{Secret: "signing_key", Path: "/etc/myapp/signing.pem", Mode: 0o440, Value: made(key)},
				{Secret: "api_key", Path: "/run/secrets/api_key", Mode: 0o400, Value: made("made-up-api-key")},
				{Secret: "client_bundle", Path: "/run/secrets/client.p12", Mode: 0o404, Value: made(bundle)},
			}
			server := w.direct(1)
			recorded := &copying{Engine: w.server}
			server.Engine = recorded
			out, err := server.Deploy(t.Context(), service)
			if err != nil || out.Result != state.ResultDone {
				t.Fatalf("Deploy: got %+v and %v, want the service replaced", out, err)
			}
			// The files are copied after the creation and before the
			// start, and the user database only where a name needs it.
			create, start := slices.Index(recorded.requests, "ContainerCreate"), slices.Index(recorded.requests, "ContainerStart")
			uploads := []int{slices.Index(recorded.requests, "ContainerUpload /etc"), slices.Index(recorded.requests, "ContainerUpload /run")}
			for _, at := range uploads {
				if at < create || at > start {
					t.Errorf("requests: got %q, want both uploads between the creation and the start", recorded.requests)
				}
			}
			var reads []string
			for _, request := range recorded.requests {
				if file, found := strings.CutPrefix(request, "ContainerReadFile "); found {
					reads = append(reads, file)
				}
			}
			if !slices.Equal(reads, tt.reads) {
				t.Errorf("files of the user database that were read: got %q, want %q", reads, tt.reads)
			}

			etc := entriesOf(t, recorded.uploads["/etc"])
			wantEtc := []entry{
				{name: "myapp/", mode: 0o755},
				{name: "myapp/signing.pem", mode: 0o440, uid: tt.uid, gid: tt.gid, content: key},
			}
			if !slices.Equal(etc, wantEtc) {
				t.Errorf("archive of /etc:\n got %+v\nwant %+v", etc, wantEtc)
			}
			run := entriesOf(t, recorded.uploads["/run"])
			wantRun := []entry{
				{name: "secrets/", mode: 0o505, uid: tt.uid, gid: tt.gid},
				{name: "secrets/api_key", mode: 0o400, uid: tt.uid, gid: tt.gid, content: "made-up-api-key"},
				{name: "secrets/client.p12", mode: 0o404, uid: tt.uid, gid: tt.gid, content: bundle},
			}
			if !slices.Equal(run, wantRun) {
				t.Errorf("archive of /run:\n got %+v\nwant %+v", run, wantRun)
			}
			listed := w.containers()
			if len(listed) != 1 || listed[0].ID == former.ID || w.inspect(listed[0].ID).State != engine.StateRunning {
				t.Errorf("containers of the service: got %+v, want the new container alone, running", listed)
			}
		})
	}
}

// A destination that the check refuses, and a copy that fails, leave the
// new container unstarted and remove it, and the service has failed as
// for a failed replacement: the former container serves on. The message
// names the service, the secret and the destination, and the cause the
// link with its target or the mount. No value is in the error.
//
// Cases SCT-019-1, SCT-019-2 and SCT-019-4 against the model server.
//
// Spec: SCT-019, SCT-018
func TestDeploy_SecretFileRefused(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	const value = "made-up-value-of-the-refused-secret"
	linked := secretPaths()
	linked["/etc/myapp"] = engine.PathStat{Name: "myapp", Mode: fs.ModeSymlink | 0o777, LinkTarget: "/data"}
	folder := secretPaths()
	folder["/etc/myapp"] = engine.PathStat{Name: "myapp", Mode: fs.ModeDir | 0o755}
	folder["/etc/myapp/signing.pem"] = engine.PathStat{Name: "signing.pem", Mode: fs.ModeDir | 0o755}
	tests := []struct {
		name     string
		paths    map[string]engine.PathStat
		user     string
		volumes  []string
		target   string
		upload   error
		cause    string
		uploaded bool
	}{
		{name: "symbolic_link_into_a_volume", paths: linked, volumes: []string{"/data"}, target: "/etc/myapp/signing.pem", cause: "/etc/myapp is a symbolic link to /data"},
		{name: "volume_that_the_image_declares", paths: secretPaths(), volumes: []string{"/run/secrets"}, target: "/run/secrets/api_key", cause: "the destination lies in the volume at /run/secrets"},
		{name: "directory_at_the_destination", paths: folder, target: "/etc/myapp/signing.pem", cause: "/etc/myapp/signing.pem is a directory"},
		{name: "user_that_the_image_does_not_hold", paths: secretPaths(), user: "nobody", target: "/run/secrets/api_key", cause: `the user "nobody"`},
		{name: "copy_that_fails", paths: secretPaths(), target: "/run/secrets/api_key", upload: &engine.ResponseError{Status: 500, Message: "no space left on device"}, cause: "no space left on device", uploaded: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			former := w.container(oldDefinition(), true)
			w.put(state.WantedRunning, oldRelease, former, false)
			before := w.inspect(former.ID)
			service := w.wanted(StartFirst)
			service.Definition.Image = w.secretImage(tt.paths, tt.user, tt.volumes...)
			service.Definition.Files = []File{{Secret: "the_secret", Path: tt.target, Mode: 0o400, Value: made(value)}}
			server := w.direct(1)
			recorded := &copying{Engine: w.server, failUpload: tt.upload}
			server.Engine = recorded
			out, err := server.Deploy(t.Context(), service)
			reported := structured(t, err)
			if reported.Class != exit.Failed || reported.Code != exit.RolloutCreateFailed {
				t.Fatalf("error: got class %d and code %s, want class 1 and %s", reported.Class, reported.Code, exit.RolloutCreateFailed)
			}
			if !strings.Contains(reported.Message, "the_secret") || !strings.Contains(reported.Message, serviceName) || !strings.Contains(reported.Cause, tt.cause) {
				t.Errorf("error: got the message %q and the cause %q, want the secret, the service and %q", reported.Message, reported.Cause, tt.cause)
			}
			if tt.user == "" && !strings.Contains(reported.Message, tt.target) {
				t.Errorf("message: got %q, want the destination %s", reported.Message, tt.target)
			}
			if text := fmt.Sprintf("%+v", reported); strings.Contains(text, value) {
				t.Errorf("error: got the value of the secret in it, want only its name")
			}
			if slices.Contains(recorded.requests, "ContainerStart") {
				t.Errorf("requests: got %q, want no start", recorded.requests)
			}
			if _, got := recorded.uploads[pathOf(tt.target)]; got != tt.uploaded {
				t.Errorf("uploads: got %v, want an upload: %t", recorded.requests, tt.uploaded)
			}
			if out.Result != state.ResultFailed || out.Current == nil || out.Current.ID != former.ID {
				t.Errorf("outcome: got result %q and current container %+v, want failed and the former container", out.Result, out.Current)
			}
			listed := w.containers()
			if len(listed) != 1 || listed[0].ID != former.ID {
				t.Fatalf("containers of the service: got %+v, want the former one only", listed)
			}
			if after := w.inspect(former.ID); after.State != engine.StateRunning || !after.StartedAt.Equal(before.StartedAt) {
				t.Errorf("former container: got state %s, want it untouched and running", after.State)
			}
		})
	}
}

// pathOf returns the directory into which the file of a target of the
// tests is extracted: the deepest directory of the image of the tests
// that exists on its path.
func pathOf(target string) string {
	if strings.HasPrefix(target, "/run/") {
		return "/run"
	}
	return "/etc"
}

// secretFilesImage is the image of the scenario of secret files, whose
// file system the model knows completely.
const secretFilesImage = "registry.example.com/shop/secret@sha256:5555555555555555555555555555555555555555555555555555555555555555"

// servingWithSecretFiles is the state before a replacement, as serving
// is, on a server that holds the image of the scenario of secret files.
func servingWithSecretFiles(w *world) {
	w.server.AddImage(model.Image{
		Process:  model.Process{Health: engine.HealthHealthy, HealthAfter: healthyAfter, Signals: map[string]model.Reaction{engine.SignalTerminate: {After: stopsAfter}}},
		Paths:    secretPaths(),
		Complete: true,
		Files:    map[string]string{"/etc/passwd": "app:x:1000:1000::/home/app:/bin/sh\n"}, //nolint:gosec // The file is a user database of a test, and holds no credential.
		User:     "app",
	}, secretFilesImage)
	serving(w)
}

// deployWithSecretFiles is the procedure Deploy for the new release with
// two secret files, replaced with overlap.
func deployWithSecretFiles(ctx context.Context, w *world, s *Server) (Outcome, error) {
	service := w.wanted(StartFirst)
	service.Definition.Image = secretFilesImage
	service.Definition.Files = []File{
		{Secret: "api_key", Path: "/run/secrets/api_key", Mode: 0o400, Value: made("made-up-api-key")},
		{Secret: "signing_key", Path: "/etc/myapp/signing.pem", Mode: 0o440, Value: made("made-up-signing-key")},
	}
	return s.Deploy(ctx, service)
}

// A replacement with secret files, interrupted at every step boundary:
// after the creation, during the check of the destinations and the read
// of the user database, between the uploads and before the start. The
// next run clears a container that was created and never started, or
// started without its files, as a leftover, creates a new one with the
// values it has itself and delivers its files before the start, and the
// final state is that of a run without an interruption.
//
// Case SCT-019-5 against the model server.
//
// Spec: SCT-019, SCT-018, REL-015, REL-032, STA-020
func TestScenario_SecretFiles(t *testing.T) {
	const want = "ContainerList state-read ContainerCreate ContainerInspect ContainerReadFile " +
		"ContainerStatPath ContainerStatPath ContainerStatPath ContainerStatPath ContainerUpload ContainerUpload " +
		"ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write " +
		"ContainerInspect ContainerUpdate ContainerKill ContainerWait ContainerRemove"
	if got := explore(t, scenario(servingWithSecretFiles, deployWithSecretFiles), nil); got != want {
		t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, want)
	}
}

// A user or group number has digits only and is at most 2^32 - 1.
//
// Spec: SCT-018
func TestNumber(t *testing.T) {
	for text, want := range map[string]bool{"0": true, "1000": true, "4294967295": true, "4294967296": false, "9999999999": false, "": false, "-1": false, "1a": false, "12345678901": false} {
		if _, ok := number(text); ok != want {
			t.Errorf("number(%q): got %v, want %v", text, ok, want)
		}
	}
}
