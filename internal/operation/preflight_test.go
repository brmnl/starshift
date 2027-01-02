package operation

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/secret"
	"github.com/brmnl/starshift/internal/state"
)

// reported describes a server whose engine reports what the function
// changes, on web2 only.
func reported(change func(info *engine.Info)) shape {
	return shape{options: func(server string) model.Options {
		if server != web2 {
			return model.Options{}
		}
		return model.Options{Engine: change}
	}}
}

// untouchedByChecks is what a deployment that a check refused leaves:
// no record and no container on any server.
func (w *world) untouchedByChecks(t *testing.T) {
	t.Helper()
	for _, name := range w.names {
		if got := w.records(name); got != "" {
			t.Errorf("records of %s: got %q, want none", name, got)
		}
		if got := w.serving(name); got != "" {
			t.Errorf("containers of %s: got %q, want none", name, got)
		}
		if listed, err := w.servers[name].NetworkList(t.Context(), nil); err != nil || len(listed) != 0 {
			t.Errorf("networks of %s: got %v and %v, want none", name, listed, err)
		}
	}
}

// A server that does not meet a requirement of its engine, of the fixed
// scripts or of its state directory refuses the deployment when it is
// reached, with exit class 4 and the finding of the requirement, before a
// lock is taken and before anything on any server changed. A network of
// the project that has not its options, and a name that another object
// holds, refuse it in the preflight phase: the locks are released, and
// the audit log of every server holds the start and the end of the
// operation.
//
// Spec: HST-033, HST-032, HST-037, STA-002, REL-029, REL-024, OPR-023
func TestDeploy_ServerChecks(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		shape shape
		// spoil changes web2 before the run.
		spoil func(t *testing.T, server *model.Server)
		code  exit.Code
		names string
	}{
		{
			name: "engine_older_than_the_minimum",
			shape: shape{options: func(server string) model.Options {
				return model.Options{Version: map[bool]string{true: "29.8.1"}[server == web2]}
			}},
			code: exit.DockerVersion, names: "web2 runs Docker Engine 29.8.1, and 29.8.2 or later is needed",
		},
		{
			name:  "rootless_mode",
			shape: reported(func(info *engine.Info) { info.SecurityOptions = append(info.SecurityOptions, engine.SecurityRootless) }),
			code:  exit.DockerMode, names: "rootless mode",
		},
		{
			name:  "control_groups_version_1",
			shape: reported(func(info *engine.Info) { info.CgroupVersion = "1" }),
			code:  exit.DockerCgroup, names: "control groups version",
		},
		{
			name:  "seccomp_not_built_in",
			shape: reported(func(info *engine.Info) { info.SecurityOptions = []string{"name=seccomp,profile=unconfined"} }),
			code:  exit.DockerSecurity, names: "seccomp",
		},
		{
			name:  "swarm_mode",
			shape: reported(func(info *engine.Info) { info.Swarm = "active" }),
			code:  exit.DockerSwarm, names: "swarm",
		},
		{
			name:  "engine_of_another_machine",
			shape: reported(func(info *engine.Info) { info.Name = "another-machine" }),
			code:  exit.DockerLocal, names: "another-machine",
		},
		{
			name: "state_directory_of_another_engine",
			spoil: func(t *testing.T, server *model.Server) {
				t.Helper()
				other, err := state.Version{Format: state.Format, MinTool: "1.0", EngineID: "another-engine"}.Encode()
				if err != nil {
					t.Fatalf("encode the file VERSION: got %v, want no error", err)
				}
				server.Files().WriteFile(t, state.VersionFile, other)
			},
			code: exit.StateOtherEngine, names: "another-engine",
		},
		{
			name: "state_directory_that_server_setup_did_not_complete",
			spoil: func(t *testing.T, server *model.Server) {
				t.Helper()
				if err := os.Remove(filepath.Join(server.Files().Root(), state.VersionFile)); err != nil {
					t.Fatalf("remove the file VERSION: got %v, want no error", err)
				}
			},
			code: exit.StateDirectoryMissing, names: "starshift server setup",
		},
		{
			name: "state_directory_without_its_access_rights",
			spoil: func(t *testing.T, server *model.Server) {
				t.Helper()
				if err := os.Chmod(server.Files().Root(), 0o700); err != nil { //nolint:gosec // The test takes the access of the group from the state directory of a model server.
					t.Fatalf("change the mode of the state directory: got %v, want no error", err)
				}
			},
			code: exit.StateDirectoryUnusable, names: "2770",
		},
		{
			name: "network_name_held_by_another_object",
			spoil: func(t *testing.T, server *model.Server) {
				t.Helper()
				if _, err := server.NetworkCreate(t.Context(), engine.NetworkSpec{Name: "shop-default-default"}); err != nil {
					t.Fatalf("NetworkCreate: got %v, want no error", err)
				}
			},
			code: exit.NameCollision, names: "shop-default-default",
		},
		{
			name: "network_with_another_gateway_mode",
			spoil: func(t *testing.T, server *model.Server) {
				t.Helper()
				labels := map[string]string{deploy.LabelProject: "shop", deploy.LabelEnvironment: "default"}
				if _, err := server.NetworkCreate(t.Context(), engine.NetworkSpec{Name: "shop-default-default", Labels: labels, IPv4Prefix: 24, GatewayMode: "nat-unprotected"}); err != nil {
					t.Fatalf("NetworkCreate: got %v, want no error", err)
				}
			},
			code: exit.NetGatewayMode, names: "nat-unprotected",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorldOf(t, shop, tt.shape)
			if tt.spoil != nil {
				tt.spoil(t, w.servers[web2])
			}
			run := w.attempt(t.Context(), 1, w.one(), plain(), nil)
			// The networks are compared under the lock, in the preflight
			// phase. Every other check is made when the server is
			// reached: no lock was taken, and no audit log has an entry.
			want := expectation{
				outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Refused, outcome: output.OutcomeRefused, state: output.AfterUnchanged,
				errors: string(tt.code) + "/4@web2",
				audit:  map[string]string{web1: "", web2: ""},
			}
			phases, phase := "lock:failed", output.PhaseLock
			if tt.code == exit.NameCollision || tt.code == exit.NetGatewayMode {
				want.audit = map[string]string{
					web1: "start end:not_started:4:" + string(tt.code),
					web2: "start end:not_started:4:" + string(tt.code),
				}
				phases, phase = "lock:done preflight:failed finalise:done", output.PhasePreflight
			}
			w.check(t, run, want)
			failure := run.result.Errors[0]
			if !strings.Contains(failure.Message+failure.Cause+nextOf(failure), tt.names) || failure.Scope.Phase != string(phase) {
				t.Errorf("error: got %+v, want one of the phase %s that names %q", failure, phase, tt.names)
			}
			if got := run.events.phases(); got != phases {
				t.Errorf("phases: got %q, want %q", got, phases)
			}
			// Nothing of the project exists on any server, apart from the
			// network that a case created itself.
			for _, name := range w.names {
				if got := w.records(name) + w.serving(name); got != "" {
					t.Errorf("records and containers of %s: got %q, want none", name, got)
				}
			}
		})
	}
}

// nextOf returns the next actions of an error in one line.
func nextOf(e *exit.StructuredError) string {
	var parts []string
	for _, next := range e.Next {
		parts = append(parts, next.Action+" "+next.Command)
	}
	return strings.Join(parts, "; ")
}

// identities is a record of engine identities in memory.
type identities struct {
	mu       sync.Mutex
	recorded map[string]string
	writes   int
}

func (i *identities) Identities(string) (map[string]string, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	held := map[string]string{}
	for name, id := range i.recorded {
		held[name] = id
	}
	return held, nil
}

func (i *identities) Record(_ context.Context, _ string, found map[string]string) ([]string, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	var names []string
	for name, id := range found {
		if _, known := i.recorded[name]; !known {
			i.recorded[name] = id
			names = append(names, name)
		}
	}
	i.writes++
	slices.Sort(names)
	return names, nil
}

// The first deployment records the engine identity of every server once
// its checks passed, and names it. A later run compares: a server whose
// engine reports another identity than the recorded one, and two servers
// that report one identity, refuse the operation before a lock is taken
// and before any other request.
//
// Spec: HST-034, HST-035
func TestDeploy_EngineIdentity(t *testing.T) {
	t.Parallel()
	t.Run("recorded_by_the_first_run_and_compared_by_the_next", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, shop)
		record := &identities{recorded: map[string]string{}}
		first := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) { request.Engines = record })
		if first.result.Class != exit.Success || len(record.recorded) != 3 || record.writes != 1 {
			t.Fatalf("first run: got the class %d with %s and the record %v after %d writes, want 0 and the identity of every server after one", first.result.Class, codes(first.result), record.recorded, record.writes)
		}
		named := 0
		for _, e := range first.events.events {
			if notice, is := e.(output.Notice); is && strings.Contains(notice.Text, "recorded the engine identity "+record.recorded[notice.Server]) {
				named++
			}
		}
		if named != 3 {
			t.Errorf("notices of the recorded identities: got %d, want one for each of the 3 servers", named)
		}
		second := w.attempt(t.Context(), 2, w.one(), plain(), func(request *Request, _ fleet) { request.Engines = record })
		if second.result.Class != exit.Success || record.writes != 1 {
			t.Errorf("second run: got the class %d and %d writes of the record, want 0 and no further write", second.result.Class, record.writes)
		}

		// The engine of web2 is another one than the recorded one.
		record.recorded[web2] = "an-identity-of-another-engine"
		third := w.attempt(t.Context(), 3, w.two(), plain(), func(request *Request, _ fleet) { request.Engines = record })
		w.check(t, third, expectation{
			outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Refused, outcome: output.OutcomeRefused, state: output.AfterUnchanged,
			errors:  "docker.identity/4@web2",
			records: map[string]string{web1: "1:one:succeeded", web2: "1:one:succeeded"},
		})
	})
	t.Run("two_servers_with_one_identity", func(t *testing.T) {
		t.Parallel()
		// web3 is reached through two jump servers, which the error names.
		direct := "  web3: {host: 203.0.113.13, user: deploy}\n"
		if strings.Count(shop, direct) != 1 {
			t.Fatalf("configuration: got no entry %q", direct)
		}
		behind := "  web3: {host: 203.0.113.13, user: deploy, jump: [\"ops@one.example.com:2200\", \"ops@two.example.com\"]}\n"
		w := newWorldOf(t, strings.Replace(shop, direct, behind, 1), shape{options: func(server string) model.Options {
			if server == web1 {
				return model.Options{}
			}
			return model.Options{Engine: func(info *engine.Info) { info.ID = "identity-of-a-machine-image" }}
		}})
		record := &identities{recorded: map[string]string{}}
		run := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) { request.Engines = record })
		w.check(t, run, expectation{
			outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Refused, outcome: output.OutcomeRefused, state: output.AfterUnchanged,
			errors: "docker.identity/4@web2",
			audit:  map[string]string{web1: "", web2: "", web3: ""},
		})
		if failure := run.result.Errors[0]; !strings.Contains(failure.Message, "web2 (203.0.113.12), web3 (203.0.113.13, through ops@one.example.com:2200, then ops@two.example.com)") || !strings.Contains(failure.Message, "machine image") {
			t.Errorf("error: got %q, want both servers with their addresses, the route of web3 and both causes", failure.Message)
		}
		if len(record.recorded) != 0 {
			t.Errorf("record: got %v, want no identity recorded", record.recorded)
		}
		// The engine was asked, and nothing else was sent to a server.
		for _, name := range w.names {
			if got := run.boundaries(name); got != "Info" {
				t.Errorf("boundaries of %s: got %q, want the one request to the engine", name, got)
			}
		}
	})
}

// credentials are the credentials of the registry of the tests, and
// asked the registries that an operation asked credentials for.
type credentials struct {
	mu    sync.Mutex
	asked []string
}

func (c *credentials) of(_ context.Context, registry string) (engine.RegistryAuth, []*exit.StructuredError) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, registry)
	if registry != "registry.example.com" {
		return engine.RegistryAuth{}, nil
	}
	return engine.RegistryAuth{Registry: registry, Username: secret.New([]byte("ci")), Password: secret.New([]byte("registry-password-of-the-test"))}, nil
}

// named returns the request of a deployment whose images the command
// names by a tag: the operation resolves them.
func named(reference string) func(*Request, fleet) {
	return func(request *Request, _ fleet) {
		request.Plan.Release.Images, request.Plan.Release.ManifestHash = nil, ""
		request.Images = []Image{{Services: []string{web, worker}, Reference: reference, Registry: "registry.example.com"}}
	}
}

// A deployment whose images the configuration names by a tag has the
// engine of one targeted server resolve the tag to its digest before a
// lock is taken, computes the manifest hash, and makes every server pull
// the image by that digest in the preflight phase, with the credentials
// of the registry in every request. A second run finds the images and
// contacts no registry for them.
//
// Spec: IMG-005, IMG-007, IMG-008, IMG-028, IMG-029, IMG-031, IMG-042, REL-001, SCT-022
func TestDeploy_ResolvesAndPullsItsImages(t *testing.T) {
	t.Parallel()
	w := newWorldOf(t, shop, shape{registry: true})
	access := &credentials{}
	change := func(request *Request, f fleet) {
		named(taggedOne)(request, f)
		request.Credentials = access.of
	}
	run := w.attempt(t.Context(), 1, w.one(), plain(), change)
	result := run.result
	if result.Class != exit.Success || !state.ValidRelease(result.Release) || result.Plan == nil || !strings.HasPrefix(result.Plan.ManifestHash, "sha256:") {
		t.Fatalf("result: got the class %d with %s, the release %q and the plan %v, want 0, a release and a manifest hash", result.Class, codes(result), result.Release, result.Plan)
	}
	// The first server resolved the tag, before its start entry, and
	// every server pulled the digest before its pending record.
	if got := run.boundaries(web1); !strings.HasPrefix(got, identifySteps+" ImageResolve "+auditSteps+" ") {
		t.Errorf("boundaries of %s: got %q, want the resolution after the request to the engine and before the start entry", web1, got)
	}
	for _, name := range w.names {
		got := run.boundaries(name)
		if !strings.Contains(got, " ImageInspect ImagePull ImageInspect state-mkdir ") || (name != web1 && strings.Contains(got, "ImageResolve")) {
			t.Errorf("boundaries of %s: got %q, want the look-up, the pull and the confirmation before the first change, and the resolution on %s alone", name, got, web1)
		}
		for _, request := range w.servers[name].Requests() {
			password := ""
			if request.Auth.Password != nil {
				password = string(request.Auth.Password.Reveal())
			}
			if request.Auth.Registry != "registry.example.com" || password != "registry-password-of-the-test" {
				t.Errorf("request %s of %s to the registry: got the credentials of %q, want those of the registry of the image", request.Op, name, request.Auth.Registry)
			}
			if request.Op == "ImagePull" && request.Reference != imageOne {
				t.Errorf("pull of %s: got the reference %q, want the digest %q", name, request.Reference, imageOne)
			}
		}
		if got := w.serving(name); !strings.HasPrefix(got, "web:") || !strings.Contains(got, ":running worker:") {
			t.Errorf("containers of %s: got %q, want both services running", name, got)
		}
	}
	// No event and no error holds the password.
	if text := fmt.Sprintf("%+v %+v", run.events.events, result.Errors); strings.Contains(text, "registry-password-of-the-test") {
		t.Errorf("events of the run: got the password of the registry in them, want it nowhere")
	}

	// The same tag again: the release is continued, and no server pulls.
	again := w.attempt(t.Context(), 2, w.one(), plain(), change)
	if again.result.Class != exit.Success || again.result.Release != result.Release || outcomes(again.result) != "web1:unchanged web2:unchanged web3:unchanged" {
		t.Errorf("second run: got the class %d, the release %q and %q, want 0, the release %q and every server unchanged", again.result.Class, again.result.Release, outcomes(again.result), result.Release)
	}
	if got := again.boundaries(web2); strings.Contains(got, "ImagePull") || strings.Contains(got, "ImageInspect") {
		t.Errorf("boundaries of %s in the second run: got %q, want no request for an image on a server without a change", web2, got)
	}
}

// A reference that the registry does not hold is refused before a lock
// is taken, with exit class 4 and the repository and the tag in the
// message. An image that a server cannot pull is refused in the preflight
// phase, with one error for each failing server, and no service is
// touched.
//
// Spec: IMG-028, IMG-042, REL-029, REL-011
func TestDeploy_ImageThatIsNotHeld(t *testing.T) {
	t.Parallel()
	t.Run("tag_that_the_registry_does_not_hold", func(t *testing.T) {
		t.Parallel()
		w := newWorldOf(t, shop, shape{registry: true})
		run := w.attempt(t.Context(), 1, w.one(), plain(), named(repositoryShop+":0000000"))
		w.check(t, run, expectation{
			outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Refused, outcome: output.OutcomeRefused, state: output.AfterUnchanged,
			errors: "image.not_resolved/4@web1",
			audit:  map[string]string{web1: "", web2: "", web3: ""},
		})
		if failure := run.result.Errors[0]; !strings.Contains(failure.Message, repositoryShop) || !strings.Contains(failure.Message, "0000000") || !strings.Contains(failure.Observed, "no lock was taken") {
			t.Errorf("error: got %+v, want the repository, the tag and that no lock was taken", failure)
		}
		w.untouchedByChecks(t)
	})
	t.Run("digest_that_a_server_cannot_pull", func(t *testing.T) {
		t.Parallel()
		// The servers hold no image, and the registry of web2 and web3
		// holds none either.
		w := newWorldOf(t, shop, shape{options: func(string) model.Options { return model.Options{} }})
		for _, name := range w.names {
			if err := w.servers[name].ImageRemove(t.Context(), imageOne); err != nil {
				t.Fatalf("ImageRemove: got %v, want no error", err)
			}
		}
		w.servers[web1].Publish(model.Image{Process: healthy(), StartPeriod: true}, imageOne)
		run := w.attempt(t.Context(), 1, w.one(), plain(), nil)
		w.check(t, run, expectation{
			outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Refused, outcome: output.OutcomeRefused, state: output.AfterUnchanged,
			errors: "image.pull_failed/4@web2 image.pull_failed/4@web3",
			audit: map[string]string{
				web1: "start end:one:not_started:4:image.pull_failed",
				web2: "start end:one:not_started:4:image.pull_failed",
			},
		})
		for _, failure := range run.result.Errors {
			if !strings.Contains(failure.Message, imageOne) || failure.Cause == "" || failure.Scope.Phase != string(output.PhasePreflight) {
				t.Errorf("error: got %+v, want the image and the cause in the preflight phase", failure)
			}
		}
		// A failure on one server does not end the work on the others:
		// web1 pulled its image, and it stays.
		if _, err := w.servers[web1].ImageInspect(t.Context(), imageOne); err != nil {
			t.Errorf("image of %s after the refusal: got %v, want the image that was pulled", web1, err)
		}
		for _, name := range w.names {
			if got := w.records(name) + w.serving(name); got != "" {
				t.Errorf("records and containers of %s: got %q, want none", name, got)
			}
		}
	})
	t.Run("image_of_another_platform", func(t *testing.T) {
		t.Parallel()
		w := newWorldOf(t, shop, shape{options: func(string) model.Options { return model.Options{} }})
		for _, name := range w.names {
			if err := w.servers[name].ImageRemove(t.Context(), imageOne); err != nil {
				t.Fatalf("ImageRemove: got %v, want no error", err)
			}
			w.servers[name].AddImage(model.Image{Process: healthy(), Platform: "linux/arm64"}, imageOne)
		}
		run := w.attempt(t.Context(), 1, w.one(), plain(), nil)
		if run.result.Class != exit.Refused || !strings.HasPrefix(codes(run.result), "image.platform_mismatch/4@web1") {
			t.Fatalf("result: got the class %d with %s, want 4 and the platform of the image", run.result.Class, codes(run.result))
		}
		if failure := run.result.Errors[0]; !strings.Contains(failure.Message, "linux/arm64") || !strings.Contains(failure.Message, "linux/amd64") {
			t.Errorf("error: got %q, want the platform of the image and the declared platform of the server", failure.Message)
		}
	})
}

// shopSecret is a project in which web receives a secret in its
// environment on both of its servers, and worker, on web1 alone, none.
//
//nolint:gosec // The text names the sources of secrets and holds no value.
const shopSecret = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
  web2: {host: 203.0.113.12, user: deploy}
secrets:
  token: {environment: SHOP_TOKEN}
  unused: {environment: SHOP_UNUSED}
services:
  web:
    servers: [web1, web2]
    command: [bin/web]
    environment:
      MODE: live
      TOKEN: {secret: token}
  worker:
    servers: [web1]
    command: [bin/worker]
`

// workerSecret is a project with the one stop-first service worker on
// one server, which receives the secret token, and workerWithdrawn is the
// same without the environment of worker.
//
//nolint:gosec // The texts name the source of a secret and hold no value.
const (
	workerSecret = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
secrets:
  token: {environment: SHOP_TOKEN}
services:
  worker:
    servers: [web1]
    command: [bin/worker]
    replacement: stop-first
    environment:
      TOKEN: {secret: token}
`
	workerWithdrawn = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
secrets:
  token: {environment: SHOP_TOKEN}
services:
  worker:
    servers: [web1]
    command: [bin/worker]
    replacement: stop-first
`
)

// A deployment after the configuration stopped giving a secret to a
// stop-first service, whose newest release record names it, is not
// refused: the plan states that a failed replacement does not start the
// former definition again and names the secret, the secret is not
// resolved, and no container receives it. When the new container becomes
// ready, the deployment succeeds. When it fails, no container of the
// former definition is created, the service stays without a container,
// and the command ends with exit class 5 and states why.
//
// Cases REL-016-7, REL-016-8 and SCT-026-7.
//
// Spec: REL-016, SCT-026, SCT-010
func TestDeploy_FormerDefinitionWithheld(t *testing.T) {
	t.Parallel()
	const value = "the-value-of-the-first-release"
	tests := []struct {
		name string
		// fails makes the new container end before it is ready.
		fails   bool
		class   exit.Class
		errors  string
		serving string
	}{
		{name: "new_container_becomes_ready", class: exit.Success, serving: "worker:two:running"},
		{name: "new_container_fails", fails: true, class: exit.Partial, errors: "rollout.not_ready/5@web1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, workerSecret)
			first := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) {
				request.Secrets = &vault{values: map[string]string{"token": value}}
			})
			if first.result.Class != exit.Success {
				t.Fatalf("first deployment: got the class %d with %s, want 0", first.result.Class, codes(first.result))
			}
			if tt.fails {
				w.broken(web1, imageTwo)
			}
			effective, inv := w.configured(workerWithdrawn)
			held := &vault{values: map[string]string{"token": value}}
			run := w.attempt(t.Context(), 2, w.two(), plain(), func(request *Request, _ fleet) {
				request.Plan.Effective, request.Plan.Inventory = effective, inv
				request.Secrets = held
			})
			if run.result.Class != tt.class || codes(run.result) != tt.errors {
				t.Fatalf("second deployment: got the class %d with %q, want %d and %q", run.result.Class, codes(run.result), tt.class, tt.errors)
			}
			if len(held.asked) != 0 {
				t.Errorf("secrets that were resolved: got %v, want none", held.asked)
			}
			warned := false
			for _, e := range run.events.events {
				if notice, is := e.(output.Notice); is && strings.Contains(notice.Text, "worker on web1: a failed stop-first replacement does not start the former definition again, because it names the secret token") {
					warned = true
				}
			}
			if !warned {
				t.Errorf("events of the deployment: got no plan that names the secret token for worker on web1, want one")
			}
			if got := w.serving(web1); got != tt.serving {
				t.Errorf("containers of web1: got %q, want %q", got, tt.serving)
			}
			if !tt.fails {
				if _, set := w.environmentOf(t, web1, worker, "TOKEN"); set {
					t.Errorf("variable TOKEN of worker: got it set, want a container without the secret")
				}
				return
			}
			failure := run.result.Errors[0]
			if want := "the former definition was not started again, because it names the secret token, which the configuration no longer gives to the service on web1"; !strings.Contains(failure.Observed, want) {
				t.Errorf("error: got the observed state %q, want %q in it", failure.Observed, want)
			}
			if strings.Contains(fmt.Sprintf("%+v %+v", run.events.events, run.result.Errors), value) {
				t.Errorf("events of the deployment: got the value of the secret in them, want it nowhere")
			}
		})
	}
}

// The deployment of a stop-first service whose former definition is
// withheld, interrupted on its server at every durable write, the point
// of no return among them: the process dies, and a signal arrives. The
// run after an interrupted one creates the wanted container and
// converges, and no run resolves the withheld secret.
//
// Spec: REL-016, SCT-026, STA-020, STA-021
func TestScenario_FormerDefinitionWithheld(t *testing.T) {
	t.Parallel()
	const value = "the-value-of-the-first-release"
	s := scenarioIn(func(tb testing.TB) *world {
		tb.Helper()
		w := newWorld(tb, workerSecret)
		request := w.request(0, w.one(), w.direct(), &recorder{})
		request.Secrets = &vault{values: map[string]string{"token": value}}
		if result := Deploy(tb.Context(), request); result.Class != exit.Success {
			tb.Fatalf("first deployment: got the class %d with %s, want 0", result.Class, codes(result))
		}
		// Every run of the scenario deploys with the configuration that no
		// longer gives the secret to worker.
		w.effective, w.inventory = w.configured(workerWithdrawn)
		return w
	}, func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result {
		request := w.request(attempt, w.two(), reach, events)
		request.take = held.take
		// A secret that is asked for has no value: a run that resolved the
		// withheld secret would be refused.
		request.Secrets = &vault{}
		return Deploy(ctx, request)
	})
	result := run(t, s, part{kinds: []fault.Kind{fault.DeathAfter, fault.Signal}, only: func(call fault.Call) bool {
		return call.Server == web1 && call.Op == "state-write"
	}})
	if result.Cases == 0 && !full() {
		t.Errorf("interrupted runs: got none, want one at each durable write")
	}
}

// vault resolves the secrets of a test from a map and records what it
// was asked for.
type vault struct {
	mu     sync.Mutex
	values map[string]string
	asked  [][]string
}

func (v *vault) Resolve(_ context.Context, names []string) []*exit.StructuredError {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.asked = append(v.asked, slices.Clone(names))
	var failures []*exit.StructuredError
	for _, name := range names {
		if _, held := v.values[name]; !held {
			failures = append(failures, &exit.StructuredError{
				Class: exit.Refused, Code: exit.SecretSourceMissing, Message: "the secret " + name + " cannot be resolved",
				Cause: "the environment variable of the secret is not set", Observed: "no value was read",
				Next: []exit.Action{{Action: "set the variable"}},
			})
		}
	}
	return failures
}

func (v *vault) Value(name string) (engine.Secret, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	value, held := v.values[name]
	if !held {
		return nil, false
	}
	return secret.New([]byte(value)), true
}

// environmentOf returns the value of a variable of the container of a
// service on a server, and whether the container has the variable.
func (w *world) environmentOf(t *testing.T, server, service, variable string) (string, bool) {
	t.Helper()
	listed, err := w.servers[server].ContainerList(t.Context(), map[string]string{deploy.LabelService: service})
	if err != nil || len(listed) != 1 {
		t.Fatalf("container of %s on %s: got %d and %v, want one", service, server, len(listed), err)
	}
	inspected, err := w.servers[server].ContainerInspect(t.Context(), listed[0].ID)
	if err != nil {
		t.Fatalf("ContainerInspect: got %v, want no error", err)
	}
	for _, held := range inspected.Environment {
		if held.Name != variable {
			continue
		}
		if held.IsSecret() {
			return string(held.Secret.Reveal()), true
		}
		return held.Value, true
	}
	return "", false
}

// The secrets of the containers are resolved once, in the preflight
// phase, and each reaches the containers of the services that the
// configuration gives it to, as an environment variable. A secret that
// nothing on a targeted server refers to is not resolved. No event, no
// error and no release record holds a value.
//
// Spec: SCT-010, SCT-011, SCT-013, SCT-016, SCT-026, SCT-027, REL-004
func TestDeploy_DeliversSecrets(t *testing.T) {
	t.Parallel()
	const value = "a-secret-value-of-the-test"
	w := newWorld(t, shopSecret)
	held := &vault{values: map[string]string{"token": value}}
	run := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) { request.Secrets = held })
	if run.result.Class != exit.Success {
		t.Fatalf("result: got the class %d with %s, want 0", run.result.Class, codes(run.result))
	}
	if len(held.asked) != 1 || !slices.Equal(held.asked[0], []string{"token"}) {
		t.Errorf("secrets that were resolved: got %v, want the one secret of the containers, once", held.asked)
	}
	for _, name := range []string{web1, web2} {
		if got, set := w.environmentOf(t, name, web, "TOKEN"); !set || got != value {
			t.Errorf("variable TOKEN of web on %s: got %q (%t), want the value of the secret", name, got, set)
		}
		if got, _ := w.environmentOf(t, name, web, "MODE"); got != "live" {
			t.Errorf("variable MODE of web on %s: got %q, want live", name, got)
		}
	}
	if _, set := w.environmentOf(t, web1, worker, "TOKEN"); set {
		t.Errorf("variable TOKEN of worker on %s: got it set, want a service that does not refer to the secret without it", web1)
	}
	// The value is in no event, in no error and in no file of a state
	// directory.
	if text := fmt.Sprintf("%+v %+v", run.events.events, run.result.Errors); strings.Contains(text, value) {
		t.Errorf("events of the run: got the value of the secret in them, want it nowhere")
	}
	for _, name := range []string{web1, web2} {
		root := w.servers[name].Files().Root()
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			content, err := os.ReadFile(path) //nolint:gosec // a file of the state directory of the test
			if err == nil && strings.Contains(string(content), value) {
				t.Errorf("file %s of the state directory of %s: got the value of the secret in it, want only its name", path, name)
			}
			return err
		})
		if err != nil {
			t.Errorf("walk the state directory of %s: got %v, want no error", name, err)
		}
	}

	t.Run("secret_that_cannot_be_resolved", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, shopSecret)
		run := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) { request.Secrets = &vault{} })
		w.check(t, run, expectation{
			outcomes: "web1:not_started web2:not_started", class: exit.Refused, outcome: output.OutcomeRefused, state: output.AfterUnchanged,
			errors: "secret.source_missing/4",
			audit:  map[string]string{web1: "start end:one:not_started:4:secret.source_missing"},
		})
		for _, name := range w.names {
			if got := w.records(name) + w.serving(name); got != "" {
				t.Errorf("records and containers of %s: got %q, want none", name, got)
			}
		}
	})
	t.Run("value_that_no_environment_variable_holds", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, shopSecret)
		run := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) {
			request.Secrets = &vault{values: map[string]string{"token": "a value with a NUL byte \x00 in it"}} //nolint:gosec // The value is an example of a test, and no credential.
		})
		if run.result.Class != exit.Refused || codes(run.result) != "secret.not_deliverable/4" {
			t.Errorf("result: got the class %d with %s, want 4 and secret.not_deliverable", run.result.Class, codes(run.result))
		}
		if failure := run.result.Errors[0]; !strings.Contains(failure.Message, "token") || !strings.Contains(nextOf(failure), "as a file") || strings.Contains(fmt.Sprintf("%+v", failure), "NUL byte \x00") {
			t.Errorf("error: got %+v, want the name of the secret, the suggestion of a file and no value", failure)
		}
	})
}

// A secret in the list secrets of a service reaches its container as a
// file, copied in before the container starts, and no other container
// receives it. It is resolved once in the preflight phase, with the
// secrets of the environment. A value that no environment variable can
// hold is delivered as a file, and refused where the same secret is also
// a variable. The release record names the file with its target and its
// mode, and holds no value.
//
// Spec: SCT-010, SCT-011, SCT-013, SCT-016, SCT-017, SCT-018, SCT-023
func TestDeploy_DeliversSecretFiles(t *testing.T) {
	t.Parallel()
	const bundle = "a binary value \x00 of the test \xff with a NUL byte"
	filed := strings.Replace(shopSecret, "      TOKEN: {secret: token}\n", "      TOKEN: {secret: token}\n    secrets:\n      - unused\n      - source: token\n        target: token.txt\n        mode: \"0440\"\n", 1)
	w := newWorld(t, filed)
	held := &vault{values: map[string]string{"token": "a-token-of-the-test", "unused": bundle}}
	run := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) { request.Secrets = held })
	if run.result.Class != exit.Success {
		t.Fatalf("result: got the class %d with %s, want 0", run.result.Class, codes(run.result))
	}
	if len(held.asked) != 1 || !slices.Equal(held.asked[0], []string{"token", "unused"}) {
		t.Errorf("secrets that were resolved: got %v, want both secrets of web, once", held.asked)
	}
	for _, name := range []string{web1, web2} {
		listed, err := w.servers[name].ContainerList(t.Context(), map[string]string{deploy.LabelService: web})
		if err != nil || len(listed) != 1 {
			t.Fatalf("container of web on %s: got %d and %v, want one", name, len(listed), err)
		}
		uploads := w.servers[name].Uploads(listed[0].ID)
		if len(uploads) != 1 || uploads[0].Path != "/run" {
			t.Fatalf("uploads into web on %s: got %+v, want one archive into /run", name, uploads)
		}
		files := map[string]string{}
		r := tar.NewReader(bytes.NewReader(uploads[0].Archive))
		for {
			header, err := r.Next()
			if err != nil {
				break
			}
			content, _ := io.ReadAll(r)
			files[header.Name] = fmt.Sprintf("%o %s", header.Mode, content)
		}
		want := map[string]string{ //nolint:gosec // The values are examples of a test, and no credential.
			"secrets/":          "550 ",
			"secrets/unused":    "400 " + bundle,
			"secrets/token.txt": "440 a-token-of-the-test",
		}
		if !maps.Equal(files, want) {
			t.Errorf("archive of web on %s:\n got %q\nwant %q", name, files, want)
		}
	}
	listed, err := w.servers[web1].ContainerList(t.Context(), map[string]string{deploy.LabelService: worker})
	if err != nil || len(listed) != 1 || len(w.servers[web1].Uploads(listed[0].ID)) != 0 {
		t.Errorf("worker on %s: got %d containers and %v, want one without a secret file", web1, len(listed), err)
	}
	// The record names the files and holds no value.
	root := w.servers[web1].Files().Root()
	named := false
	walked := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path) //nolint:gosec // a file of the state directory of the test
		if err != nil {
			return err
		}
		if strings.Contains(string(content), "a-token-of-the-test") || strings.Contains(string(content), "binary value") {
			t.Errorf("file %s of the state directory: got a value of a secret in it, want only names", path)
		}
		named = named || (strings.Contains(string(content), "secret_files") && strings.Contains(string(content), "/run/secrets/token.txt"))
		return nil
	})
	if walked != nil || !named {
		t.Errorf("state directory of %s: got the error %v and the file named in a record: %t, want the record to name it", web1, walked, named)
	}
	if text := fmt.Sprintf("%+v %+v", run.events.events, run.result.Errors); strings.Contains(text, "a-token-of-the-test") || strings.Contains(text, "binary value") {
		t.Errorf("events of the run: got a value of a secret in them, want it nowhere")
	}

	t.Run("binary_value_in_the_environment", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, filed)
		run := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) {
			request.Secrets = &vault{values: map[string]string{"token": bundle, "unused": bundle}}
		})
		if run.result.Class != exit.Refused || codes(run.result) != "secret.not_deliverable/4" || !strings.Contains(run.result.Errors[0].Message, "token") {
			t.Errorf("result: got the class %d with %s, want 4 and secret.not_deliverable for token alone", run.result.Class, codes(run.result))
		}
	})
}

// The definition that a failed stop-first replacement returns to comes
// from the newest release record of the server, which is data of the
// server. A secret that it names is delivered only where the
// configuration gives that secret to the same service on the same server.
// A deployment whose configuration no longer gives it goes ahead, the
// former definition is withheld, and the secret is not resolved for it
// (decision D-342). Where the configuration still gives it, the
// deployment proceeds and resolves it once.
//
// Spec: SCT-026, SCT-013, REL-016
func TestDeploy_SecretOfTheDefinitionToReturnTo(t *testing.T) {
	t.Parallel()
	// The worker is replaced stop first and receives the secret token
	// with the first release.
	given := strings.Replace(shopSecret, "    command: [bin/worker]\n", "    command: [bin/worker]\n    replacement: stop-first\n    environment:\n      TOKEN: {secret: token}\n", 1)
	tests := []struct {
		name string
		// text is the configuration of the second deployment.
		text   string
		class  exit.Class
		errors string
		asked  int
	}{
		{
			// The service web still receives the secret, so it is resolved
			// once, for web alone.
			name:  "no_longer_given_to_the_service",
			text:  strings.Replace(given, "    environment:\n      TOKEN: {secret: token}\n", "    environment:\n      LEVEL: debug\n", 1),
			class: exit.Success,
			asked: 1,
		},
		{
			name:  "still_given_to_the_service",
			text:  strings.Replace(given, "      TOKEN: {secret: token}\n  worker", "      TOKEN: {secret: token}\n      LEVEL: debug\n  worker", 1),
			class: exit.Success,
			asked: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, given)
			first := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) {
				request.Secrets = &vault{values: map[string]string{"token": "the-first-value-of-the-secret"}}
			})
			if first.result.Class != exit.Success {
				t.Fatalf("first deployment: got the class %d with %s, want 0", first.result.Class, codes(first.result))
			}
			before := map[string]string{}
			for _, name := range w.names {
				before[name] = w.identities(name) + " | " + w.records(name)
			}
			effective, inv := w.configured(tt.text)
			held := &vault{values: map[string]string{"token": "the-second-value-of-the-secret"}}
			second := w.attempt(t.Context(), 2, w.two(), plain(), func(request *Request, _ fleet) {
				request.Plan.Effective, request.Plan.Inventory = effective, inv
				request.Secrets = held
			})
			if second.result.Class != tt.class || codes(second.result) != tt.errors {
				t.Fatalf("second deployment: got the class %d with %q, want %d and %q", second.result.Class, codes(second.result), tt.class, tt.errors)
			}
			if len(held.asked) != tt.asked {
				t.Errorf("secrets that were resolved: got %v, want %d requests", held.asked, tt.asked)
			}
			if tt.class == exit.Success {
				return
			}
			failure := second.result.Errors[0]
			if !strings.Contains(failure.Message, "token") || failure.Scope.Service != worker || failure.Scope.Phase != string(output.PhasePreflight) {
				t.Errorf("error: got %+v, want the secret, the service worker and the preflight phase", failure)
			}
			for _, name := range w.names {
				if got := w.identities(name); got != strings.SplitN(before[name], " | ", 2)[0] {
					t.Errorf("containers of %s after the refusal: got %q, want them unchanged", name, got)
				}
			}
		})
	}
}

// The first deployment creates the default network of the project on
// every server, after the pending record, with the labels of the project
// and the options of the specification. A later deployment creates none.
// A creation that the engine refuses ends the deployment with exit class
// 1: no service was touched, and the next run creates the network.
//
// Spec: NET-001, NET-002, NET-003, NET-026, REL-029
func TestDeploy_Networks(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	run := w.attempt(t.Context(), 1, w.one(), plain(), nil)
	if run.result.Class != exit.Success {
		t.Fatalf("first deployment: got the class %d with %s, want 0", run.result.Class, codes(run.result))
	}
	identifiers := map[string]string{}
	for _, name := range w.names {
		listed, err := w.servers[name].NetworkList(t.Context(), nil)
		if err != nil || len(listed) != 1 {
			t.Fatalf("networks of %s: got %v and %v, want the default network alone", name, listed, err)
		}
		network := listed[0]
		if network.Name != "shop-default-default" || network.Internal || network.Driver != "bridge" || network.GatewayModeIPv4 != engine.GatewayNAT || network.GatewayModeIPv6 != engine.GatewayNAT ||
			network.Labels[deploy.LabelProject] != "shop" || network.Labels[deploy.LabelEnvironment] != "default" || network.Labels[deploy.LabelOperation] != operationOf(1) || network.Labels[deploy.LabelHash] == "" {
			t.Errorf("network of %s: got %+v, want the default network of the project with its labels, not internal, with the gateway mode nat", name, network)
		}
		if network.IPv6 != kernelIPv6() || !slices.ContainsFunc(network.Subnets, func(subnet string) bool { return strings.HasSuffix(subnet, "/24") }) {
			t.Errorf("subnets of the network of %s: got %v with IPv6 %t, want a /24 and IPv6 exactly on a machine with IPv6", name, network.Subnets, network.IPv6)
		}
		identifiers[name] = network.ID
	}
	second := w.attempt(t.Context(), 2, w.two(), plain(), nil)
	if second.result.Class != exit.Success {
		t.Fatalf("second deployment: got the class %d with %s, want 0", second.result.Class, codes(second.result))
	}
	for _, name := range w.names {
		if got := second.boundaries(name); strings.Contains(got, "NetworkCreate") {
			t.Errorf("boundaries of %s in the second deployment: got %q, want no creation of a network", name, got)
		}
		listed, err := w.servers[name].NetworkList(t.Context(), nil)
		if err != nil || len(listed) != 1 || listed[0].ID != identifiers[name] {
			t.Errorf("networks of %s after the second deployment: got %v and %v, want the network of the first one unchanged", name, listed, err)
		}
	}

	t.Run("creation_that_the_engine_refuses", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, shop)
		run := w.attempt(t.Context(), 1, w.one(), plain(), func(_ *Request, reach fleet) {
			link := reach.links[web2]
			link.Engine = noNetwork{Engine: link.Engine}
			reach.links[web2] = link
		})
		w.check(t, run, expectation{
			outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Failed, outcome: output.OutcomeFailed, state: output.AfterUnchanged,
			errors: "network.create_failed/1@web2",
			records: map[string]string{
				web1: "1:one:failed/not_started", web2: "1:one:failed/not_started", web3: "1:one:failed/not_started",
			},
		})
		for _, name := range w.names {
			if got := w.serving(name); got != "" {
				t.Errorf("containers of %s: got %q, want none", name, got)
			}
		}
		// Running the deployment again is safe: it uses the networks
		// that exist and creates the missing one.
		again := w.attempt(t.Context(), 2, w.one(), plain(), nil)
		if again.result.Class != exit.Success || outcomes(again.result) != "web1:succeeded web2:succeeded web3:succeeded" {
			t.Errorf("second run: got the class %d and %q with %s, want 0 and every server succeeded", again.result.Class, outcomes(again.result), codes(again.result))
		}
		if got := again.boundaries(web1); strings.Contains(got, "NetworkCreate") {
			t.Errorf("boundaries of %s in the second run: got %q, want the network of the first run used again", web1, got)
		}
	})
}

// noNetwork is an engine whose address pools are exhausted: it refuses
// the creation of every network.
type noNetwork struct {
	engine.Engine
}

func (noNetwork) NetworkCreate(context.Context, engine.NetworkSpec) (string, error) {
	return "", &engine.ResponseError{Status: 403, Message: "all predefined address pools have been fully subnetted"}
}

// The boundaries of one server in a first deployment that resolves and
// pulls its image, by their number on that server.
const (
	atPull          = 13 // the pull of the image by its digest
	atNetworkCreate = 20 // the creation of the default network
)

// The first deployment to servers that hold no image, interrupted on
// web2 at the two requests that change a server before its first
// container: the pull of the image and the creation of the network. The
// answer of each is lost with the connection, and the process dies after
// each. Running the deployment again converges: a pull is repeated, and a
// network that exists is used.
//
// Spec: IMG-042, NET-002, REL-024, REL-032, REL-037, STA-020, STA-021
func TestScenario_FirstDeploymentThatPulls(t *testing.T) {
	t.Parallel()
	setup := func(tb testing.TB) *world {
		tb.Helper()
		return newWorldOf(tb, shop, shape{registry: true})
	}
	s := scenarioIn(setup, func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result {
		request := w.request(attempt, w.one(), reach, events)
		request.take = held.take
		named(taggedOne)(&request, reach)
		return Deploy(ctx, request)
	})
	result := run(t, s, part{kinds: []fault.Kind{fault.DeathAfter, fault.LostAfter, fault.LostBefore}, only: on(web2, atPull, atNetworkCreate)})
	fields := strings.Fields(boundariesOf(result.Calls, web2))
	if len(fields) < atNetworkCreate || fields[atPull-1] != "ImagePull" || fields[atNetworkCreate-1] != "NetworkCreate" {
		t.Errorf("boundaries of %s in the run without an interruption: got %q, want the pull at %d and the creation of the network at %d", web2, fields, atPull, atNetworkCreate)
	}
}
