//go:build integration

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	runner "github.com/brmnl/starshift/internal/remote"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/testserver"
)

// firstWrite is a standard output that tells a test about its first
// write and keeps what is written.
type firstWrite struct {
	mu      sync.Mutex
	buffer  bytes.Buffer
	once    sync.Once
	written chan struct{}
}

func (f *firstWrite) Write(p []byte) (int, error) {
	f.once.Do(func() { close(f.written) })
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buffer.Write(p)
}

func (f *firstWrite) String() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buffer.String()
}

// byHand creates a container on a test server with a standard Docker
// command, as a person does, and removes it when the test ends. It
// returns the identifier.
func byHand(ctx context.Context, t *testing.T, server *testserver.Server, arguments ...string) string {
	t.Helper()
	id := strings.TrimSpace(server.Docker(ctx, t, arguments...))
	t.Cleanup(func() { //nolint:contextcheck // The removal runs when the test has ended.
		server.Docker(context.Background(), t, "container", "rm", "--force", "--volumes", id)
	})
	return id
}

// The commands status and logs against two test servers and a registry
// with TLS, on one deployment. One set of test servers serves both
// commands, so that the essential integration tests stay short.
//
// status: cases OPR-001-1, OPR-001-4, OPR-003-2, OPR-003-4, OPR-004-1,
// OPR-004-3, OPR-005-1, OPR-006-3, OPR-007-1, OPR-008-2, OPR-010-2,
// OPR-012-1, OPR-013-1, OPR-013-2, OPR-014-1 and OPR-014-3. The codes that
// only a server with an engine reports: "status.problems".
//
// logs: cases OPR-016-1 to OPR-016-5, OPR-017-2, OPR-018-1 to OPR-018-3,
// OPR-019-1, OPR-019-2, OPR-019-4, OPR-020-1 and OPR-021-3, and the end of
// a followed log by a signal, by a stopped container and by a lost
// connection. The codes that only a server with an engine reports:
// "logs.no_container", "logs.connection_lost" and "usage.follow_limit".
//
// Spec: OPR-001, OPR-002, OPR-003, OPR-004, OPR-005, OPR-006, OPR-007, OPR-008, OPR-010, OPR-012, OPR-013, OPR-014
// Spec: OPR-016, OPR-017, OPR-018, OPR-019, OPR-020, OPR-021, CLI-007, CLI-009, CLI-032
func TestIntegrationStatusAndLogs(t *testing.T) {
	ctx := context.Background()
	packageDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("read the current working directory: got error %v, want none", err)
	}
	project := startShop(ctx, t)
	first, second := project.servers[0], project.servers[1]
	first.SetUp(ctx, t)
	second.SetUp(ctx, t)
	validators := schemaValidators(t)
	// web writes one line to each of its output streams and then runs.
	shape := deployShape{names: []string{"web1", "web2"}, command: `[/usr/bin/sh, -c, "echo web-started; echo web-warning >&2; exec /usr/bin/sleep 600"]`}
	main := project.site(t, shape)
	releaseForm := regexp.MustCompile(`\b[0-9]{8}-[0-9]{6}-[0-9a-f]{8}\b`)

	// invoke runs a command on a site and checks what every run leaves on
	// the machine: no runtime directory, and no value of the secret of the
	// project in its streams.
	invoke := func(t *testing.T, s *site, wantClass exit.Class, wantCode exit.Code, in invocation) result {
		t.Helper()
		in.clock = true
		got := s.run(in)
		if got.class != wantClass || codeOf(got.err) != string(wantCode) {
			t.Errorf("%s: got the exit status %d and the code %q, want %d and %q\nstandard output: %s\nstandard error: %s", strings.Join(in.args, " "), got.class, codeOf(got.err), wantClass, wantCode, got.stdout, got.stderr)
		}
		if left := s.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
		if strings.Contains(got.stdout+got.stderr, deployToken) {
			t.Errorf("streams of the run: got the value of the secret in them, want it nowhere")
		}
		return got
	}
	// held returns everything that the servers hold of the project, so
	// that a test shows that a command changed nothing.
	held := func() string {
		var all []string
		for _, server := range project.servers {
			all = append(all, server.Docker(ctx, t, "container", "ls", "--all", "--no-trunc", "--filter", "label=dev.starshift.project=shop", "--format", "{{.ID}} {{.State}}"))
			all = append(all, server.Exec(ctx, t, "find", "/var/lib/starshift/projects", "-type", "f", "-newer", "/var/lib/starshift/VERSION", "-printf", "%p %T@\n"))
		}
		return strings.Join(all, "\n")
	}

	t.Run("nothing_deployed", func(t *testing.T) {
		// Case OPR-003-4.
		got := invoke(t, main, exit.Success, "", invocation{args: []string{"status"}})
		for _, want := range []string{"web1    web      application  not deployed", "web2    web      application  not deployed", "Releases: none", "not installed"} {
			if !strings.Contains(got.stdout, want) {
				t.Errorf("status before a deployment: got %q, want %q in it", got.stdout, want)
			}
		}
	})

	deployed := invoke(t, main, exit.Success, "", invocation{args: []string{"deploy", "--version", "v1"}})
	release := releaseForm.FindString(deployed.stdout)
	if release == "" || !strings.Contains(deployed.stdout, "succeeded") {
		t.Fatalf("deployment of the first release: got %q, want its identifier and the outcome succeeded", deployed.stdout)
	}
	before := held()

	t.Run("status_of_a_deployment", func(t *testing.T) {
		// Cases OPR-001-1, OPR-003-2, OPR-006-3 and OPR-007-1.
		got := invoke(t, main, exit.Success, "", invocation{args: []string{"status"}})
		t.Logf("$ starshift status\nexit status: %d\n%s%s", got.class, got.stderr, got.stdout)
		rows := regexp.MustCompile(`(?m)^(web[12]) +(web|worker) +application +running +`+release+` +running +- +0 +none$`).FindAllStringSubmatch(got.stdout, -1)
		var order []string
		for _, row := range rows {
			order = append(order, row[1]+"/"+row[2])
		}
		if !slices.Equal(order, []string{"web1/web", "web1/worker", "web2/web"}) || !strings.Contains(got.stdout, "Releases: uniform\n  "+release+": web1, web2\n") {
			t.Errorf("status: got the rows %q in\n%s\nwant web and worker on web1 and web on web2, running, and the release on both servers", order, got.stdout)
		}
		if strings.Contains(got.stdout, "Problem:") {
			t.Errorf("status: got a problem in %q, want none", got.stdout)
		}

		// Case OPR-008-2: the document, with every member.
		asJSON := invoke(t, main, exit.Success, "", invocation{args: []string{"status", "--output", "json"}})
		if problems := validators["status/v1"].Validate([]byte(asJSON.stdout)); len(problems) != 0 {
			t.Fatalf("document of status: got %q, want it valid against its schema\n%s", problems, asJSON.stdout)
		}
		var doc statusDocumentRead
		if err := json.Unmarshal([]byte(asJSON.stdout), &doc); err != nil {
			t.Fatalf("decode the document: got error %v, want none", err)
		}
		if len(doc.Servers) != 2 || len(doc.Problems) != 0 || doc.Releases.State != "uniform" {
			t.Fatalf("document of status: got %d servers, %d problems and the state %q, want 2, none and uniform", len(doc.Servers), len(doc.Problems), doc.Releases.State)
		}
		server := doc.Servers[0]
		if server.Reachability != "reachable" || server.EngineVersion != testserver.EngineMinimum || server.Lock.State != "free" || server.Ingress.State != "not installed" || server.Release.Current != release || server.Drift.State != "none" {
			t.Errorf("server web1: got %+v, want it reachable with its engine version, a free lock, no ingress, the release and no drift", server)
		}
		web := server.Services[0]
		if web.Name != "web" || web.State != "running" || web.Health != "running" || web.Route.State != "none" || web.Image != project.digestOne || web.Version != "v1" || len(web.Containers) != 1 {
			t.Fatalf("service web on web1: got %+v, want it running without a health check and without a route, with the digest of its image and its version", web)
		}
		if c := web.Containers[0]; c.Role != "current" || c.State != "running" || c.Release != release || c.StartedAt == "" || c.RestartCount != 0 {
			t.Errorf("container of web: got %+v, want the current container of the release, running and never restarted", c)
		}

		// Case OPR-014-1.
		listed := invoke(t, main, exit.Success, "", invocation{args: []string{"status", "--containers", "--output", "json"}})
		if problems := validators["containers/v1"].Validate([]byte(listed.stdout)); len(problems) != 0 {
			t.Errorf("document of the containers: got %q, want it valid against its schema\n%s", problems, listed.stdout)
		}
		if strings.Count(listed.stdout, `"role": "current"`) != 3 || strings.Count(listed.stdout, `"image": "`+project.digestOne+`"`) != 2 {
			t.Errorf("list of containers: got %s\nwant three current containers, two of them of the project image", listed.stdout)
		}
		if after := held(); after != before {
			t.Errorf("servers after status:\n got %q\nwant %q", after, before)
		}
	})

	image := project.registry.Address + "/shop/app@" + project.digestOne
	labels := []string{"--label", "dev.starshift.project=shop", "--label", "dev.starshift.environment=default"}
	t.Run("containers_that_no_record_names", func(t *testing.T) {
		// Cases OPR-010-2, OPR-013-2 and OPR-014-3.
		scratch := byHand(ctx, t, first, slices.Concat([]string{"container", "create", "--name", "scratch-by-hand", "--label", "dev.starshift.service=scratch"}, labels, []string{image, "/usr/bin/sleep", "600"})...)
		unmanaged := byHand(ctx, t, first, "container", "create", "--name", "shop-default-web-test", image, "/usr/bin/sleep", "600")
		got := invoke(t, main, exit.ProblemsFound, "status.problems", invocation{args: []string{"status", "--servers", "web1"}})
		if !strings.Contains(got.stdout, "Drift: web1: unexpected_container: scratch-by-hand") || !strings.Contains(got.stdout, "Problem: web1: drift: unexpected_container") || strings.Contains(got.stdout, "shop-default-web-test") {
			t.Errorf("status: got %q, want the container scratch-by-hand as drift and as a problem, and nothing about the container without labels", got.stdout)
		}
		listed := invoke(t, main, exit.Success, "", invocation{args: []string{"status", "--servers", "web1", "--containers", "--all"}})
		managed, others, found := strings.Cut(listed.stdout, "Not managed by starshift\n")
		if !found || !strings.Contains(others, "shop-default-web-test") || strings.Contains(managed, "shop-default-web-test") || !regexp.MustCompile(`scratch-by-hand +scratch +- +unaccounted +created`).MatchString(managed) {
			t.Errorf("list of all containers: got %q, want the container without labels in the section of its own and scratch-by-hand as unaccounted", listed.stdout)
		}
		for _, id := range []string{scratch, unmanaged} {
			if state := strings.TrimSpace(first.Docker(ctx, t, "container", "inspect", "--format", "{{.State.Status}}", id)); state != "created" {
				t.Errorf("container %s after status: got the state %q, want it as it was created", id, state)
			}
		}
	})

	lineForm := regexp.MustCompile(`^(web[12])/web/` + release + ` \| [0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:]{8}\.[0-9]{9}Z web-(started|warning)$`)
	t.Run("logs_of_a_service", func(t *testing.T) {
		// Cases OPR-016-1 and OPR-018-1.
		got := invoke(t, main, exit.Success, "", invocation{args: []string{"logs", "--services", "web"}})
		t.Logf("$ starshift logs --services web\nexit status: %d\n%s%s", got.class, got.stderr, got.stdout)
		var servers []string
		for line := range strings.Lines(got.stdout) {
			match := lineForm.FindStringSubmatch(strings.TrimSuffix(line, "\n"))
			if match == nil {
				t.Errorf("line %q: got no server, service, release and timestamp before the text, want them", line)
				continue
			}
			servers = append(servers, match[1])
		}
		if !slices.Equal(servers, []string{"web1", "web1", "web2", "web2"}) {
			t.Errorf("lines: got them of %q, want the two lines of web1 before the two of web2", servers)
		}
		// Case OPR-018-2.
		plain := invoke(t, main, exit.Success, "", invocation{args: []string{"logs", "--services", "web", "--servers", "web1", "--no-timestamps"}})
		if lines := strings.Split(strings.TrimSpace(plain.stdout), "\n"); len(lines) != 2 || !slices.Contains(lines, "web1/web/"+release+" | web-started") || !slices.Contains(lines, "web1/web/"+release+" | web-warning") {
			t.Errorf("lines without timestamps: got %q, want the two lines with their attribution alone", plain.stdout)
		}
		// Case OPR-018-3: worker writes nothing.
		all := invoke(t, main, exit.Success, "", invocation{args: []string{"logs", "--servers", "web1"}})
		if strings.Count(all.stdout, "\n") != 2 || !regexp.MustCompile(`The container shop-default-worker-\S+ on web1 has no line in the selected range\.`).MatchString(all.stderr) {
			t.Errorf("logs of every service: got %q and %q, want the lines of web and a notice for worker", all.stdout, all.stderr)
		}
		// Case OPR-017-2, and a range that holds no line.
		last := invoke(t, main, exit.Success, "", invocation{args: []string{"logs", "--services", "web", "--since", "1h", "--tail", "1"}})
		if strings.Count(last.stdout, "\n") != 2 {
			t.Errorf("last line of each container: got %q, want one line of each of the two containers", last.stdout)
		}
		early := invoke(t, main, exit.Success, "", invocation{args: []string{"logs", "--services", "web", "--until", "2001-01-01T00:00:00Z", "--tail", "5"}})
		if early.stdout != "" || strings.Count(early.stderr, "has no line in the selected range") != 2 {
			t.Errorf("range before the log: got %q and %q, want no line and a notice for each container", early.stdout, early.stderr)
		}
		// Case OPR-016-3.
		none := invoke(t, main, exit.Failed, "logs.no_container", invocation{args: []string{"logs", "--release", "20010101-000000-0a0b0c0d"}})
		if none.stdout != "" || !strings.Contains(none.stderr, "the logs of removed containers are not available") {
			t.Errorf("release without a container: got %q and %q, want the message about removed containers", none.stdout, none.stderr)
		}
		// Case OPR-021-3.
		if strings.Contains(logsOf(t, main), "web-started") {
			t.Errorf("local log files: got a retrieved line in them, want none")
		}
		if after := held(); after != before {
			t.Errorf("servers after logs:\n got %q\nwant %q", after, before)
		}
	})

	t.Run("followed_logs", func(t *testing.T) {
		// Cases OPR-019-1 and OPR-019-4: the limit of --timeout ends the
		// command with the exit class 0.
		got := invoke(t, main, exit.Success, "", invocation{args: []string{"logs", "--services", "web", "--follow", "--timeout", "4s"}})
		for _, server := range []string{"web1", "web2"} {
			if !strings.Contains(got.stdout, server+"/web/"+release+" | ") {
				t.Errorf("followed logs: got %q, want lines of %s", got.stdout, server)
			}
		}
		// A signal ends the command with its class.
		interrupted := main.run(invocation{
			args: []string{"logs", "--services", "web", "--follow"}, clock: true,
			signals: &signalPlan{at: whenResultWritten, send: []os.Signal{syscall.SIGINT}},
		})
		if interrupted.class != exit.Interrupted || codeOf(interrupted.err) != string(exit.InterruptedSignal) || !strings.Contains(interrupted.stdout, "web-") {
			t.Errorf("followed logs with a signal: got the exit class %d, the code %q and %q, want 130, interrupted.signal and the lines before it\n%s", interrupted.class, codeOf(interrupted.err), interrupted.stdout, interrupted.stderr)
		}
		// Case OPR-017-4: no earlier line.
		quiet := invoke(t, main, exit.Success, "", invocation{args: []string{"logs", "--services", "web", "--follow", "--tail", "0", "--timeout", "2s"}})
		if quiet.stdout != "" {
			t.Errorf("followed logs without an earlier line: got %q, want no line", quiet.stdout)
		}
	})

	t.Run("leftovers_and_the_limit_of_followed_containers", func(t *testing.T) {
		// Four further containers of web on web1, as runs that died leave
		// them: leftovers. One of them has a log driver that cannot be
		// read.
		for index, driver := range []string{"json-file", "json-file", "json-file", "none"} {
			arguments := slices.Concat([]string{"container", "run", "--detach", "--name", "left-" + string(rune('a'+index)), "--log-driver", driver, "--label", "dev.starshift.service=web", "--label", "dev.starshift.release=" + release}, labels,
				[]string{image, "/usr/bin/sh", "-c", "echo left-over; exec /usr/bin/sleep 600"})
			byHand(ctx, t, first, arguments...)
		}
		// Case OPR-004-3.
		got := invoke(t, main, exit.ProblemsFound, "status.problems", invocation{args: []string{"status", "--servers", "web1", "--services", "web"}})
		if !regexp.MustCompile(`(?m)^web1 +web +application +running +`+release+` +running +- +4 +none$`).MatchString(got.stdout) || !strings.Contains(got.stdout, "Problem: web1: web: leftover: 4 leftovers") {
			t.Errorf("status with leftovers: got %q, want web running with 4 leftovers and the problem", got.stdout)
		}
		// Case OPR-019-2.
		refused := invoke(t, main, exit.Usage, "usage.follow_limit", invocation{args: []string{"logs", "--services", "web", "--servers", "web1", "--follow"}})
		if refused.stdout != "" || !strings.Contains(refused.stderr, "at most 4 containers of one server are followed") {
			t.Errorf("more containers than are followed: got %q and %q, want nothing followed and the limit named", refused.stdout, refused.stderr)
		}
		// Case OPR-020-1: the containers of one service and release are
		// named by their containers, and the one that cannot be read is
		// named in a notice.
		read := invoke(t, main, exit.Success, "", invocation{args: []string{"logs", "--services", "web", "--servers", "web1", "--no-timestamps"}})
		if strings.Count(read.stdout, "web1/left-") != 3 || !strings.Contains(read.stdout, "web1/left-a/"+release+" | left-over\n") ||
			!strings.Contains(read.stderr, "The log of the container left-d on web1 cannot be read: the Docker Engine does not read its log driver, none.") {
			t.Errorf("logs with a driver that cannot be read: got %q and %q, want the lines of three leftovers and the notice for left-d", read.stdout, read.stderr)
		}
	})

	t.Run("container_that_was_stopped", func(t *testing.T) {
		// Cases OPR-004-1, OPR-012-1, OPR-013-1 and OPR-016-2.
		id, _, _ := strings.Cut(containersOf(ctx, t, second, "web")[0], "|")
		second.Docker(ctx, t, "container", "stop", "--time", "2", id)
		for range 2 {
			got := invoke(t, main, exit.ProblemsFound, "status.problems", invocation{args: []string{"status", "--servers", "web2"}})
			for _, want := range []string{"down", "container_not_running", "expected running, observed exited", "starshift logs --services web", "starshift service start web"} {
				if !strings.Contains(got.stdout, want) {
					t.Errorf("status of a stopped container: got %q, want %q in it", got.stdout, want)
				}
			}
		}
		if state := strings.TrimSpace(second.Docker(ctx, t, "container", "inspect", "--format", "{{.State.Status}}", id)); state != "exited" {
			t.Errorf("container after status: got the state %q, want it still exited", state)
		}
		read := invoke(t, main, exit.Success, "", invocation{args: []string{"logs", "--services", "web", "--servers", "web2"}})
		if strings.Count(read.stdout, "web2/web/"+release+" | ") != 2 {
			t.Errorf("logs of a stopped container: got %q, want its two lines", read.stdout)
		}
		// A followed container that has stopped ends the command with 0.
		followed := invoke(t, main, exit.Success, "", invocation{args: []string{"logs", "--services", "web", "--servers", "web2", "--follow", "--timeout", "1m"}})
		if !regexp.MustCompile(`The container \S+ on web2 has stopped`).MatchString(followed.stderr) {
			t.Errorf("followed container that has stopped: got %q, want the notice of its end", followed.stderr)
		}
		second.Docker(ctx, t, "container", "start", id)
	})

	t.Run("lock_held_by_another_operation", func(t *testing.T) {
		// Case OPR-001-2: the command completes without waiting, and shows
		// the lock as held with the operation of its holder.
		holder := project.site(t, shape)
		ts := &trustedServer{server: first}
		scripts, err := runner.New(ts.dial(t, holder)) //nolint:contextcheck // The connection has a time limit of its own.
		if err != nil {
			t.Fatalf("New: got error %v, want the runner of the fixed scripts", err)
		}
		namespace, err := state.NewNamespace("shop", "default")
		if err != nil {
			t.Fatalf("NewNamespace: got error %v, want none", err)
		}
		operation, err := lock.NewOperation()
		if err != nil {
			t.Fatalf("NewOperation: got error %v, want an identifier", err)
		}
		set, err := lock.Take(ctx, lock.Request{
			Operation: operation, Namespace: namespace, Kind: "deploy", Operator: "another@machine", Started: time.Now(), ToolVersion: "1.4.2",
		}, []lock.Server{{Name: "web1", Account: first.Account, Runner: scripts}})
		if err != nil {
			t.Fatalf("Take: got error %v, want the lock of the other operation", err)
		}
		got := invoke(t, main, exit.Success, "", invocation{args: []string{"status", "--servers", "web1"}})
		if !regexp.MustCompile(`(?m)^web1 +yes +held +none +none +not installed$`).MatchString(got.stdout) || !strings.Contains(got.stdout, "Lock of web1: held by the operation "+operation+" (deploy, another@machine)") {
			t.Errorf("status while a lock is held: got %q, want the lock as held with the operation %s of its holder", got.stdout, operation)
		}
		if err := set.Release(ctx); err != nil {
			t.Errorf("Release: got error %v, want none", err)
		}
	})

	t.Run("lost_connection", func(t *testing.T) {
		// The sessions of the connection to web1 are ended on the server
		// while the log of web is followed there.
		stdout := &firstWrite{written: make(chan struct{})}
		done := make(chan result, 1)
		go func() { //nolint:contextcheck // An invocation has a context of its own, as the main function gives it one.
			done <- main.runTo(invocation{args: []string{"logs", "--services", "web", "--servers", "web1", "--follow", "--timeout", "2m"}, clock: true}, stdout)
		}()
		select {
		case <-stdout.written:
		case got := <-done:
			t.Fatalf("followed logs: got the end of the command before a line, want a line first\n%s\n%s", got.stdout, got.stderr)
		case <-time.After(2 * time.Minute):
			t.Fatalf("followed logs: got no line within 2m, want one")
		}
		// The listener of the SSH server is its first process; every other
		// process of the SSH server serves a connection.
		first.Exec(ctx, t, "bash", "-c", `listener=; for p in /proc/[0-9]*; do read -r n <"$p/comm" 2>/dev/null || continue; case $n in sshd|sshd-session|sshd-auth) if [[ -z $listener && $n == sshd ]]; then listener=${p#/proc/}; else kill -KILL "${p#/proc/}"; fi ;; esac; done`)
		var got result
		select {
		case got = <-done:
		case <-time.After(2 * time.Minute):
			t.Fatalf("followed logs after the connection was lost: got no end within 2m, want one")
		}
		if got.class != exit.Failed || codeOf(got.err) != "logs.connection_lost" || !strings.Contains(got.stderr, "The connection to web1 was lost while the container") || !strings.Contains(got.stderr, "the last line received was stamped") {
			t.Errorf("followed logs after the connection was lost: got the exit class %d, the code %q and %q, want 1, logs.connection_lost and the notice with the time of the last line", got.class, codeOf(got.err), got.stderr)
		}
		if left := main.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
	})

	t.Run("service_that_is_no_longer_declared", func(t *testing.T) {
		// Cases OPR-001-4 and OPR-016-5: worker leaves the configuration,
		// and its record and its container stay on web1.
		configuration := project.configuration(shape)
		without, _, found := strings.Cut(configuration, "  worker:\n")
		if !found {
			t.Fatalf("configuration of the project: got no service worker in it, want one")
		}
		other := newSite(t, map[string]string{"starshift.yaml": without, ".starshift/known_hosts": project.known}, nil)
		other.env["PATH"], other.env["STARSHIFT_SSH_PROFILE"], other.env["SHOP_TOKEN"] = os.Getenv("PATH"), "isolated", deployToken
		got := invoke(t, other, exit.Success, "", invocation{args: []string{"status", "--servers", "web1", "--services", "worker"}})
		if !regexp.MustCompile(`(?m)^web1 +worker \(not declared\) +application +running`).MatchString(got.stdout) || strings.Contains(got.stdout, "web1    web ") ||
			!strings.Contains(got.stderr, "The service worker is not in the configuration") {
			t.Errorf("status of a service that is not declared: got %q and %q, want worker alone, marked as not declared", got.stdout, got.stderr)
		}
		read := invoke(t, other, exit.Success, "", invocation{args: []string{"logs", "--servers", "web1", "--services", "worker"}})
		if !strings.Contains(read.stderr, "The service worker is not in the configuration") || !strings.Contains(read.stderr, "has no line in the selected range") {
			t.Errorf("logs of a service that is not declared: got %q, want the notice that it is not in the configuration", read.stderr)
		}
		// A name that neither the configuration nor a record knows is a
		// usage error, after the servers were read.
		invoke(t, other, exit.Usage, "usage.unknown_target", invocation{args: []string{"status", "--servers", "web1", "--services", "nosuch"}})
		invoke(t, other, exit.Usage, "usage.unknown_target", invocation{args: []string{"logs", "--servers", "web1", "--services", "nosuch"}})
	})

	t.Run("server_that_cannot_be_reached", func(t *testing.T) {
		// Cases OPR-005-1 and OPR-016-4.
		second.Pause(ctx, t)
		defer second.Resume(ctx, t)
		// The pauses between the attempts to connect return at once, so
		// that each attempt takes its connection timeout and no more.
		unreached := func(wantClass exit.Class, args ...string) result { //nolint:contextcheck // An invocation has a context of its own, as the main function gives it one.
			got := main.run(invocation{args: args})
			if got.class != wantClass || codeOf(got.err) != "ssh.timeout" {
				t.Errorf("%s: got the exit status %d and the code %q, want %d and ssh.timeout\nstandard output: %s\nstandard error: %s", strings.Join(args, " "), got.class, codeOf(got.err), wantClass, got.stdout, got.stderr)
			}
			return got
		}
		got := unreached(exit.Partial, "status", "--connect-timeout", "1s")
		if !regexp.MustCompile(`(?m)^web2 +web +application +unknown +unknown +unknown +unknown +unknown +unknown$`).MatchString(got.stdout) ||
			!regexp.MustCompile(`(?m)^web1 +web +application +running`).MatchString(got.stdout) || !strings.Contains(got.stdout, "Releases: unknown\n  "+release+": web1\n") || !strings.Contains(got.stdout, "Server web2 is unreachable: ") {
			t.Errorf("status with a server that cannot be reached: got %q, want web1 in full, every value of web2 unknown, and the reason", got.stdout)
		}
		read := unreached(exit.Failed, "logs", "--services", "web", "--connect-timeout", "1s")
		if strings.Count(read.stdout, "web1/web/"+release+" | ") != 2 || strings.Contains(read.stdout, "web2/") || !strings.Contains(read.stderr, "web2") {
			t.Errorf("logs with a server that cannot be reached: got %q and %q, want the lines of web1 and web2 named on standard error", read.stdout, read.stderr)
		}
	})

	t.Run("binary_as_a_process", func(t *testing.T) {
		binary := filepath.Join(t.TempDir(), "starshift")
		build := exec.CommandContext(ctx, "go", "build", "-o", binary, "github.com/brmnl/starshift/cmd/starshift") //nolint:gosec // The program and its arguments are constants and a path of the test.
		build.Dir = packageDir
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build the binary: got error %v, want none\n%s", err, out)
		}
		folders := t.TempDir()
		for _, name := range []string{"home", "run", "state", "project/.starshift"} {
			if err := os.MkdirAll(filepath.Join(folders, name), 0o700); err != nil {
				t.Fatalf("create the folders of the process: got error %v, want none", err)
			}
		}
		work := filepath.Join(folders, "project")
		for name, content := range map[string]string{"starshift.yaml": project.configuration(shape), ".starshift/known_hosts": project.known} {
			if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o600); err != nil {
				t.Fatalf("write the files of the project: got error %v, want none", err)
			}
		}
		process := func(args ...string) (string, int) {
			within, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			var out, diagnostics strings.Builder
			started := exec.CommandContext(within, binary, args...) //nolint:gosec // The program is the binary that the test built.
			started.Dir = work
			started.Env = []string{
				"PATH=" + os.Getenv("PATH"), "HOME=" + filepath.Join(folders, "home"), "XDG_RUNTIME_DIR=" + filepath.Join(folders, "run"),
				"XDG_STATE_HOME=" + filepath.Join(folders, "state"), "STARSHIFT_SSH_PROFILE=isolated",
			}
			started.Stdout, started.Stderr = &out, &diagnostics
			err := started.Run()
			var ended *exec.ExitError
			if err != nil && !errors.As(err, &ended) {
				t.Fatalf("run the binary: got error %v, want a process that ends", err)
			}
			t.Logf("$ starshift %s\nexit status: %d\n--- standard error ---\n%s--- standard output ---\n%s", strings.Join(args, " "), started.ProcessState.ExitCode(), diagnostics.String(), out.String())
			if left, err := os.ReadDir(filepath.Join(folders, "run", "starshift")); err != nil || len(left) != 0 {
				t.Errorf("runtime directories of the process: got %d entries and error %v, want none left", len(left), err)
			}
			return out.String(), started.ProcessState.ExitCode()
		}
		// The process resolves no secret: its environment holds no value
		// for the secret of the project (cases OPR-001-6 and OPR-016-10, as
		// far as a secret of a service goes).
		stdout, status := process("status")
		if status != 0 || !strings.Contains(stdout, "Releases: uniform") {
			t.Errorf("status as a process: got the exit status %d and %q, want 0 and the releases", status, stdout)
		}
		stdout, status = process("logs", "--services", "web", "--tail", "1", "--no-timestamps")
		if status != 0 || strings.Count(stdout, "/web/"+release+" | web-") != 2 {
			t.Errorf("logs as a process: got the exit status %d and %q, want 0 and one line of each container", status, stdout)
		}
	})
}

// statusDocumentRead holds the members of the document of status that the
// test reads.
type statusDocumentRead struct {
	Releases struct {
		State string `json:"state"`
	} `json:"releases"`
	Problems []json.RawMessage `json:"problems"`
	Servers  []struct {
		Reachability  string `json:"reachability"`
		EngineVersion string `json:"engine_version"`
		Release       struct {
			Current string `json:"current"`
		} `json:"release"`
		Lock struct {
			State string `json:"state"`
		} `json:"lock"`
		Ingress struct {
			State string `json:"state"`
		} `json:"ingress"`
		Drift struct {
			State string `json:"state"`
		} `json:"drift"`
		Services []struct {
			Name    string `json:"name"`
			State   string `json:"state"`
			Health  string `json:"health"`
			Image   string `json:"image"`
			Version string `json:"version"`
			Route   struct {
				State string `json:"state"`
			} `json:"route"`
			Containers []struct {
				Role         string `json:"role"`
				State        string `json:"state"`
				Release      string `json:"release"`
				StartedAt    string `json:"started_at"`
				RestartCount int    `json:"restart_count"`
			} `json:"containers"`
		} `json:"services"`
	} `json:"servers"`
}
