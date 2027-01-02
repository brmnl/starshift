//go:build hostsuite

package hostsuite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The services of the projects that the outage meets. None has a route, so
// each is ready when it has run for a second, or when its command check
// passes: the image of the application holds no program /none, so the
// check never passes with failing.
const (
	restartAlways = "services:\n  web:\n    restart: always\n    port: 8080\n    stop_timeout: 2s\n"
	stopFirst     = restartAlways + "    replacement: stop-first\n"
	passing       = "    health:\n      stable_period: 1s\n"
	failing       = "    health:\n      command: [/none]\n      interval: 1s\n      readiness_timeout: 3s\n"

	// vault receives one secret as a variable and one as a file, and has
	// the default restart policy.
	vault = "secrets:\n  password: {file: ./password}\n  token: {file: ./token}\n" + restartAlways + passing +
		"  vault:\n    port: 8080\n    stop_timeout: 2s\n    environment:\n      PASSWORD: {secret: password}\n    secrets: [token]\n" + passing

	// database is a stateful service that never becomes ready.
	database = "services:\n  db:\n    stateful: true\n    servers: [web1]\n    restart: always\n    image: " + registryAddress + "/shop/app:v1\n" +
		"    port: 8080\n    stop_timeout: 2s\n    volumes: [\"data:/data\"]\n" + failing
)

// The values of the secrets of vault. The sources return the new value of
// the variable before the outage.
const (
	oldPassword = "host-suite-old" //nolint:gosec // The value is an example that only the suite uses.
	newPassword = "host-suite-new"
	tokenValue  = "host-suite-token"
)

// container is what the engine states about a container.
type container struct {
	id, service, state, policy, version, started string
}

// listContainers prints a line for every container of a project, in any
// state: its identifier, its service, its state, its restart policy, the
// version of its release and its last start.
const listContainers = `set -eu
for id in $(docker container ls --all --quiet --no-trunc --filter "label=dev.starshift.project=$1"); do
  version=$(docker container inspect --format '{{range .Config.Env}}{{println .}}{{end}}' -- "$id" | sed -n 's/^STARSHIFT_VERSION=//p')
  docker container inspect --format "{{.Id}} {{index .Config.Labels \"dev.starshift.service\"}} {{.State.Status}} {{.HostConfig.RestartPolicy.Name}} ${version:--} {{.State.StartedAt}}" -- "$id"
done
`

// containers returns the containers of a project.
func (s *server) containers(ctx context.Context, t *testing.T, project string) []container {
	t.Helper()
	var found []container
	for text := range strings.Lines(s.script(ctx, t, listContainers, project)) {
		f := strings.Fields(text)
		if len(f) != 6 {
			t.Fatalf("container of the project %s: got %q, want six fields", project, text)
		}
		found = append(found, container{id: f[0], service: f[1], state: f[2], policy: f[3], version: f[4], started: f[5]})
	}
	return found
}

// only returns the one container of a service, in any state.
func (s *server) only(ctx context.Context, t *testing.T, project, service string) container {
	t.Helper()
	var found []container
	for _, c := range s.containers(ctx, t, project) {
		if c.service == service {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		t.Fatalf("containers of %s in the project %s: got %+v, want one", service, project, found)
	}
	return found[0]
}

// ran checks that a container runs, that it is the one from before the
// outage, and that it was started again since.
func (s *server) ran(ctx context.Context, t *testing.T, project string, before container) {
	t.Helper()
	got := s.only(ctx, t, project, before.service)
	if got.id != before.id || got.state != "running" || got.started == before.started {
		t.Errorf("container of %s in the project %s: got %+v, want %s running with a later start than %s", before.service, project, got, before.id, before.started)
	}
}

// interruptServer ends every container of the server and brings its engine
// back. This is the one place that says what the outage is: a restart of
// the Docker service, which the cases name in place of a reboot on a
// hosted runner (DST-019). A virtual machine can be rebooted here instead:
// the stages around it need only that the engine answers again, and that
// the suite can log in.
func (s *server) interruptServer(ctx context.Context, t *testing.T) {
	t.Helper()
	const restart = `set -eu
state() { printf '%s: kernel started %s, docker.service has the process %s\n' "$1" "$(cat /proc/sys/kernel/random/boot_id)" "$(systemctl show --property MainPID --value docker.service)"; }
state before
systemctl restart docker.service
timeout 60 docker info --format 'the engine answers: {{.ServerVersion}}'
state after
`
	t.Logf("restart of the Docker service, not a reboot:\n%s", s.script(ctx, t, restart))
}

// waitRunning waits until the containers run.
func (s *server) waitRunning(ctx context.Context, t *testing.T, containers ...container) {
	t.Helper()
	const wait = `for _ in $(seq 120); do
  running=yes
  for id in "$@"; do
    [[ $(docker container inspect --format '{{.State.Status}}' -- "$id") == running ]] || running=no
  done
  [[ $running == no ]] || exit 0
  sleep 0.5
done
docker container ls --all --no-trunc >&2
exit 1
`
	var ids []string
	for _, c := range containers {
		ids = append(ids, c.id)
	}
	s.script(ctx, t, wait, ids...)
}

// secretsOf returns the value of the variable PASSWORD of the process of a
// container, and the SHA-256 digest of its secret file token.
func (s *server) secretsOf(ctx context.Context, t *testing.T, id string) (password, digest string) {
	t.Helper()
	const read = `set -eu
pid=$(docker container inspect --format '{{.State.Pid}}' -- "$1")
tr '\0' '\n' < "/proc/$pid/environ" | sed -n 's/^PASSWORD=//p'
sha256sum < "/proc/$pid/root/run/secrets/token" | cut -d ' ' -f 1
`
	password, digest, _ = strings.Cut(s.script(ctx, t, read, id), "\n")
	return password, digest
}

// wantOldSecrets checks that a container holds the values with which it
// was created.
func (s *server) wantOldSecrets(ctx context.Context, t *testing.T, id string) {
	t.Helper()
	sum := sha256.Sum256([]byte(tokenValue))
	if password, digest := s.secretsOf(ctx, t, id); password != oldPassword || digest != hex.EncodeToString(sum[:]) {
		t.Errorf("secrets of the container: got PASSWORD=%q and a file with the digest %s, want %q and %x", password, digest, oldPassword, sum)
	}
}

// outage ends every container of the server at once and checks what runs
// afterwards, without a command of starshift in between. Several projects
// are brought into the state that a case names, side by side, and one
// outage serves them all.
//
// It holds these cases, whose text names a reboot of the server and the
// restart of the Docker service in its place: SVC-025-1, SVC-025-3,
// SVC-025-5, SVC-028-2, SVC-029-3, DAT-007-5 and SCT-021-1; SCT-025-2
// without "service restart"; and DST-019-6 without a service that was
// stopped on purpose. docs/plans/0002-implementation-and-tests.md names
// what the other parts and SVC-025-6 and DAT-017-3 need.
func outage(ctx context.Context, t *testing.T, s *server, shop *project) {
	t.Helper()
	overlap := shop.sibling(t, "overlap", restartAlways+passing)
	interrupted := shop.sibling(t, "interrupted", restartAlways+passing)
	replaced := shop.sibling(t, "replaced", stopFirst+passing)
	kept := shop.sibling(t, "kept", vault)
	store := shop.sibling(t, "store", database)

	// What is known from before the outage.
	var overlapWeb, interruptedOld, interruptedNew, replacedWeb, keptWeb, keptVault container

	proceed(t, t.Run("arrange", func(t *testing.T) {
		t.Run("failed_overlapping_replacement", func(t *testing.T) {
			t.Parallel()
			overlap.starshift(ctx, t, 0, "deploy", "--version", "v1", "--yes")
			overlapWeb = s.only(ctx, t, "overlap", "web")
			overlap.declare(t, "overlap", restartAlways+failing)
			overlap.starshift(ctx, t, 1, "deploy", "--version", "v2", "--yes")
			if got := s.only(ctx, t, "overlap", "web"); got != overlapWeb || got.state != "running" || got.policy != "always" {
				t.Errorf("container after the failed deployment: got %+v, want %+v untouched, running, with the restart policy always", got, overlapWeb)
			}
		})
		t.Run("interrupted_overlapping_replacement", func(t *testing.T) {
			t.Parallel()
			interrupted.starshift(ctx, t, 0, "deploy", "--version", "v1", "--yes")
			interruptedOld = s.only(ctx, t, "interrupted", "web")
			interruptedNew = interrupted.endBeforeRemoval(ctx, t, interruptedOld)
		})
		t.Run("failed_stop_first_replacement", func(t *testing.T) {
			t.Parallel()
			replaced.starshift(ctx, t, 0, "deploy", "--version", "v1", "--yes")
			first := s.only(ctx, t, "replaced", "web")
			replaced.declare(t, "replaced", stopFirst+failing)
			replaced.starshift(ctx, t, 1, "deploy", "--version", "v2", "--yes")
			replacedWeb = s.only(ctx, t, "replaced", "web")
			if replacedWeb.id == first.id || replacedWeb.version != "v1" || replacedWeb.policy != "always" || replacedWeb.state != "running" {
				t.Errorf("container after the failed replacement: got %+v, want a new container of v1 in place of %s, running, with the restart policy always", replacedWeb, first.id)
			}
		})
		t.Run("container_stopped_by_a_person_and_secrets", func(t *testing.T) {
			t.Parallel()
			kept.file(t, "password", oldPassword)
			kept.file(t, "token", tokenValue)
			kept.starshift(ctx, t, 0, "deploy", "--version", "v1", "--yes")
			s.root(ctx, t, "docker", "container", "stop", "--", s.only(ctx, t, "kept", "web").id)
			if keptWeb = s.only(ctx, t, "kept", "web"); keptWeb.state != "exited" || keptWeb.policy != "always" {
				t.Errorf("container that a person stopped: got %+v, want it exited with the restart policy always", keptWeb)
			}

			// The source returns a new value from here on. A restart by the
			// restart policy leaves the old one in the container.
			kept.file(t, "password", newPassword)
			before := s.only(ctx, t, "kept", "vault")
			s.wantOldSecrets(ctx, t, before.id)
			const kill = `set -eu
kill -KILL "$(docker container inspect --format '{{.State.Pid}}' -- "$1")"
for _ in $(seq 120); do
  [[ $(docker container inspect --format '{{.RestartCount}} {{.State.Status}}' -- "$1") != '1 running' ]] || exit 0
  sleep 0.5
done
docker container inspect -- "$1" >&2
exit 1
`
			s.script(ctx, t, kill, before.id)
			s.ran(ctx, t, "kept", before)
			s.wantOldSecrets(ctx, t, before.id)
			keptVault = s.only(ctx, t, "kept", "vault")
			// The sources hold nothing any more when the server starts the
			// container again.
			for _, name := range []string{"password", "token"} {
				if err := os.Remove(filepath.Join(kept.folders, "project", name)); err != nil {
					t.Errorf("remove the source of a secret: %v", err)
				}
			}
		})
		t.Run("failed_creation_of_a_stateful_service", func(t *testing.T) {
			t.Parallel()
			store.starshift(ctx, t, 1, "deploy", "--version", "v1", "--yes")
			if got := s.containers(ctx, t, "store"); len(got) != 0 {
				t.Errorf("containers after the failed creation: got %+v, want none", got)
			}
		})
	}))
	shopWeb := s.only(ctx, t, "shop", "web")
	ingress := container{id: s.root(ctx, t, "docker", "container", "inspect", "--format", "{{.Id}}", "starshift-ingress")}

	// The registry does not run during the outage and after it. Its own
	// restart policy would start it again.
	const stopRegistry = `set -eu
docker container update --restart no -- "$1" > /dev/null
docker container stop -- "$1" > /dev/null
`
	s.script(ctx, t, stopRegistry, registryContainer)
	t.Cleanup(func() { //nolint:contextcheck // The registry is started again when the test has ended, with a time limit of its own.
		const startRegistry = `set -eu
docker container update --restart always -- "$1" > /dev/null
docker container start -- "$1" > /dev/null
for _ in $(seq 60); do
  if curl --silent --fail --cacert "/root/$1/registry.crt" --output /dev/null "https://$2/v2/"; then exit 0; fi
  sleep 1
done
exit 1
`
		if stdout, stderr, err := s.try(context.Background(), commandTimeout, "bash", "-c", startRegistry, "bash", registryContainer, registryAddress); err != nil {
			t.Errorf("start the registry again: %v\n%s%s", err, stdout, stderr)
		}
	})

	s.interruptServer(ctx, t)
	s.waitRunning(ctx, t, ingress, shopWeb, overlapWeb, interruptedNew, replacedWeb, keptWeb, keptVault)

	t.Run("DST-019-6_and_SVC-028-2", func(t *testing.T) {
		s.ran(ctx, t, "shop", shopWeb)
		if shopWeb.policy != "unless-stopped" {
			t.Errorf("restart policy of web: got %q, want the default unless-stopped", shopWeb.policy)
		}
		// The ingress answers when its process listens, which is later
		// than the start of its container.
		var status int
		var release string
		var err error
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
			if status, release, err = s.request(ctx); err == nil && status == http.StatusOK {
				break
			}
		}
		if err != nil || status != http.StatusOK || release != "v2" {
			t.Errorf("request after the outage: got the status %d, the release %q and error %v, want 200 from the version v2", status, release, err)
		}
		shop.withoutDrift(ctx, t)
	})
	t.Run("SVC-025-1", func(t *testing.T) { s.ran(ctx, t, "overlap", overlapWeb) })
	t.Run("SVC-025-3", func(t *testing.T) {
		states := map[string]string{}
		for _, c := range s.containers(ctx, t, "interrupted") {
			states[c.id] = c.state
		}
		if len(states) != 2 || states[interruptedOld.id] != "exited" || states[interruptedNew.id] != "running" {
			t.Errorf("containers of web: got %v, want the old one %s exited and the new one %s running", states, interruptedOld.id, interruptedNew.id)
		}
	})
	t.Run("SVC-025-5", func(t *testing.T) { s.ran(ctx, t, "replaced", replacedWeb) })
	t.Run("SVC-029-3", func(t *testing.T) { s.ran(ctx, t, "kept", keptWeb) })
	t.Run("DAT-007-5", func(t *testing.T) {
		if got := s.containers(ctx, t, "store"); len(got) != 0 {
			t.Errorf("containers of the project store: got %+v, want none", got)
		}
	})
	t.Run("SCT-021-1_and_SCT-025-2", func(t *testing.T) {
		if got := s.root(ctx, t, "docker", "container", "inspect", "--format", "{{.State.Status}}", registryContainer); got != "exited" {
			t.Errorf("state of the registry: got %q, want exited, so that no image can be pulled", got)
		}
		s.ran(ctx, t, "kept", keptVault)
		s.wantOldSecrets(ctx, t, keptVault.id)
	})
}

// endBeforeRemoval deploys the version v2 over the container old and ends
// starshift with SIGKILL after it has stopped that container and before
// the request that removes it reaches the server. It returns the new
// container. The stand-in of the SSH client holds the request back, so the
// point does not depend on time.
func (p *project) endBeforeRemoval(ctx context.Context, t *testing.T, old container) container {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	folder := filepath.Join(p.folders, "client")
	client, err := exec.LookPath(clientProgram)
	if err != nil {
		t.Fatalf("OpenSSH client: %v", err)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatalf("program of the test: %v", err)
	}
	if err := errors.Join(os.Mkdir(folder, 0o700), os.Symlink(program, filepath.Join(folder, clientProgram)),
		os.WriteFile(filepath.Join(folder, realFile), []byte(client), 0o600),
		os.WriteFile(filepath.Join(folder, removalFile), []byte(old.id), 0o600)); err != nil {
		t.Fatalf("stand-in of the OpenSSH client: %v", err)
	}

	process := p.command(ctx, folder, "deploy", "--version", "v2", "--yes")
	var out strings.Builder
	process.Stdout, process.Stderr = &out, &out
	process.WaitDelay = 10 * time.Second
	if err := process.Start(); err != nil {
		t.Fatalf("start the deployment: %v", err)
	}
	ended := make(chan error, 1)
	go func() { ended <- process.Wait() }()
	for {
		request, err := os.ReadFile(filepath.Join(folder, heldFile)) //nolint:gosec // The path lies in a temporary directory of the test.
		if err == nil && len(request) > 0 {
			t.Logf("held back: %s", request)
			break
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("request that was held back: %v", err)
		}
		select {
		case err := <-ended:
			t.Fatalf("deployment: it ended with %v before it removed the container %s\n%s", err, old.id, out.String())
		case <-time.After(100 * time.Millisecond):
		}
	}
	if err := process.Process.Kill(); err != nil {
		t.Errorf("end the deployment: %v", err)
	}
	err = <-ended
	t.Logf("deployment that was ended: %v\n%s", err, out.String())

	var after, next container
	all := p.server.containers(ctx, t, "interrupted")
	for _, c := range all {
		if c.id == old.id {
			after = c
		} else {
			next = c
		}
	}
	if len(all) != 2 || after.state != "exited" || next.state != "running" || next.version != "v2" || next.policy != "always" {
		t.Fatalf("containers after the interruption: got %+v, want the old one exited and a new one of v2 running with the restart policy always", all)
	}
	return next
}
