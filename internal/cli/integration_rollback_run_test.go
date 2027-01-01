//go:build integration

package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	operations "github.com/brmnl/starshift/internal/operation"
	runner "github.com/brmnl/starshift/internal/remote"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/testserver"
)

// rotatedToken is the value that the source of the secret of the project
// returns after the first release was deployed.
const rotatedToken = "rotated-token-of-the-integration-test-9d0e3b7"

// runTasks is the key tasks of the project of the tests: one task that
// is based on web and prints its arguments.
const runTasks = "tasks:\n  report:\n    service: web\n    command: [/usr/bin/sh, -c, 'echo report \"$@\"', report]\n    timeout: 1m\n"

// taskContainersOf returns the task containers of the project on a test
// server, one line for each with its run identifier, its task and its
// state.
func taskContainersOf(ctx context.Context, t *testing.T, server *testserver.Server) []string {
	t.Helper()
	listed := server.Docker(ctx, t, "container", "ls", "--all",
		"--filter", "label=dev.starshift.project=shop", "--filter", "label=dev.starshift.run",
		"--format", `{{.Label "dev.starshift.run"}} {{.Label "dev.starshift.task"}} {{.State}}`)
	return strings.Fields(strings.ReplaceAll(strings.TrimSpace(listed), " ", "|"))
}

// The commands run and rollback against two test servers and a registry
// with TLS. One set of test servers serves both commands, so that the
// essential integration tests stay short: the cases of run come first,
// on the first release, and those of rollback follow on two releases.
//
// run: cases TSK-005-1, TSK-006-1, TSK-010-1, TSK-011-1, TSK-012-1,
// TSK-013-1 and TSK-017-1 as far as two test servers show them, TSK-007
// with a run on both servers, TSK-008 with a release that no server
// keeps, TSK-009 with a lock that another invocation holds, TSK-029-1 as
// far as it concerns run, and SCT-016 and SCT-028 with the secret of the
// base service in the container and replaced in its output.
//
// rollback: cases REL-038-1 to REL-038-5, REL-039-1, REL-039-3 and
// REL-040-2 as far as servers without routes show them, REL-033 and
// REL-037 with a signal during a rollback and the run that completes it,
// and SCT-026 with a secret that was rotated and with one that the
// configuration no longer gives to the service.
//
// Spec: TSK-002, TSK-003, TSK-004, TSK-005, TSK-006, TSK-007, TSK-008, TSK-009, TSK-010, TSK-011, TSK-012, TSK-013, TSK-017, TSK-029, TSK-030
// Spec: REL-033, REL-034, REL-035, REL-038, REL-039, REL-040, IMG-042, SCT-013, SCT-016, SCT-026, SCT-028
// Spec: STA-009, STA-025, CLI-009, CLI-014, CLI-023, CLI-025, CLI-028, CLI-032
func TestIntegrationRollbackAndRun(t *testing.T) {
	ctx := context.Background()
	packageDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("read the current working directory: got error %v, want none", err)
	}
	project := startShop(ctx, t)
	first, second := project.servers[0], project.servers[1]
	first.SetUp(ctx, t)
	second.SetUp(ctx, t)
	both := []string{"web1", "web2"}
	// The first release has a readiness that takes four seconds, so that
	// a rollback to it can be interrupted.
	shape := deployShape{names: both, stable: "4s", more: runTasks}
	// The schema files are read before a site makes its project the
	// working directory.
	validators := schemaValidators(t)
	main := project.site(t, shape)
	finalLine := regexp.MustCompile(`run ([0-9a-f]{12}) on (web[12]): ([a-z ]+[a-z0-9])`)
	releaseForm := regexp.MustCompile(`\b[0-9]{8}-[0-9]{6}-[0-9a-f]{8}\b`)

	// invoke runs a command on a site and checks what every run leaves on
	// the machine: no runtime directory, and no value of the secret of the
	// project in its streams.
	invoke := func(t *testing.T, s *site, wantClass exit.Class, wantCode exit.Code, in invocation) result {
		t.Helper()
		in.clock = true
		got := s.run(in)
		code := ""
		var reported *exit.StructuredError
		if errors.As(got.err, &reported) {
			code = string(reported.Code)
		}
		if got.class != wantClass || code != string(wantCode) {
			t.Errorf("%s: got the exit status %d and the code %q, want %d and %q\nstandard output: %s\nstandard error: %s", strings.Join(in.args, " "), got.class, code, wantClass, wantCode, got.stdout, got.stderr)
		}
		if left := s.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
		for _, value := range []string{deployToken, rotatedToken} {
			if strings.Contains(got.stdout+got.stderr, value) {
				t.Errorf("streams of the run: got a value of the secret in them, want it nowhere\nstandard output: %s\nstandard error: %s", got.stdout, got.stderr)
			}
		}
		return got
	}
	// The binary of the cases that run it as a process is built once.
	binary := filepath.Join(t.TempDir(), "starshift")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, "github.com/brmnl/starshift/cmd/starshift") //nolint:gosec // The program and its arguments are constants and a path of the test.
	build.Dir = packageDir
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the binary: got error %v, want none\n%s", err, out)
	}
	// process runs the binary in a project of its own with the given
	// configuration and value of the secret, and returns its streams, its
	// exit status and the folders of its account.
	process := func(t *testing.T, configuration, token string, args ...string) (stdout, stderr string, status int, folders string) {
		t.Helper()
		folders = t.TempDir()
		for _, name := range []string{"home", "run", "state", "project/.starshift"} {
			if err := os.MkdirAll(filepath.Join(folders, name), 0o700); err != nil {
				t.Fatalf("create the folders of the process: got error %v, want none", err)
			}
		}
		work := filepath.Join(folders, "project")
		for name, content := range map[string]string{"starshift.yaml": configuration, ".starshift/known_hosts": project.known} {
			if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o600); err != nil {
				t.Fatalf("write the files of the project: got error %v, want none", err)
			}
		}
		within, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		var out, diagnostics strings.Builder
		started := exec.CommandContext(within, binary, args...) //nolint:gosec // The program is the binary that the test built.
		started.Dir = work
		started.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + filepath.Join(folders, "home"),
			"XDG_RUNTIME_DIR=" + filepath.Join(folders, "run"),
			"XDG_STATE_HOME=" + filepath.Join(folders, "state"),
			"SHOP_TOKEN=" + token,
		}
		started.Stdout, started.Stderr = &out, &diagnostics
		err := started.Run()
		var ended *exec.ExitError
		if err != nil && !errors.As(err, &ended) {
			t.Fatalf("run the binary: got error %v, want a process that ends", err)
		}
		t.Logf("$ starshift %s\nexit status: %d\n--- standard error ---\n%s--- standard output ---\n%s", strings.Join(args, " "), started.ProcessState.ExitCode(), diagnostics.String(), out.String())
		if strings.Contains(out.String()+diagnostics.String(), token) {
			t.Errorf("streams of the process: got the value of the secret in them, want it nowhere")
		}
		if left, err := os.ReadDir(filepath.Join(folders, "run", "starshift")); err != nil || len(left) != 0 {
			t.Errorf("runtime directories of the process: got %d entries and error %v, want none left", len(left), err)
		}
		return out.String(), diagnostics.String(), started.ProcessState.ExitCode(), folders
	}

	deployed := invoke(t, main, exit.Success, "", invocation{args: []string{"deploy", "--version", "v1"}})
	releaseP := releaseForm.FindString(deployed.stdout)
	if releaseP == "" || !strings.Contains(deployed.stdout, "succeeded") {
		t.Fatalf("deployment of the first release: got %q, want its identifier and the outcome succeeded", deployed.stdout)
	}

	t.Run("run", func(t *testing.T) {
		// services states the running containers of web on both servers. A
		// task container carries the label of its base service as well,
		// and a kept one has exited.
		services := func() string {
			var running []string
			for _, server := range project.servers {
				for _, container := range containersOf(ctx, t, server, "web") {
					if strings.Contains(container, "|running|") {
						running = append(running, container)
					}
				}
			}
			return strings.Join(running, ",")
		}
		serving := services()

		t.Run("command_that_exits_with_0", func(t *testing.T) {
			got := invoke(t, main, exit.Success, "", invocation{args: []string{"run", "web", "--", "/usr/bin/sh", "-c", "echo out-of-the-$MODE; echo err-of-the-$MODE >&2; echo mode=$MODE token=$TOKEN"}})
			// Standard output holds the standard output of the command and
			// nothing else, with the value of the secret replaced.
			if want := "out-of-the-one\nmode=one token=[redacted]\n"; got.stdout != want {
				t.Errorf("standard output: got %q, want %q", got.stdout, want)
			}
			image := project.registry.Address + "/shop/app@" + project.digestOne
			for _, want := range []string{"err-of-the-one\n", "ad hoc command based on web on web1", "image:   " + image, "secret:  token", "time limit: 10m", "start_task", "release_lock"} {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error: got no %q in\n%s", want, got.stderr)
				}
			}
			line := finalLine.FindStringSubmatch(got.stderr)
			if line == nil || line[2] != "web1" || line[3] != "exited with status 0 after" && !strings.HasPrefix(line[3], "exited with status 0") {
				t.Errorf("final line: got %q in\n%s\nwant the run identifier, the server web1 and the outcome exited with status 0", line, got.stderr)
			}
			// The container is removed after the status 0, no service was
			// touched, and web2 holds no container of the run.
			if left, other := taskContainersOf(ctx, t, first), taskContainersOf(ctx, t, second); len(left) != 0 || len(other) != 0 || services() != serving {
				t.Errorf("after the run: got the task containers %v and %v, want none, and the services untouched", left, other)
			}
			// The audit log of the server has the two entries of the run, and
			// the local log file holds neither the output of the command nor
			// the secret.
			entries := first.Exec(ctx, t, "grep", "-c", `"kind":"run"`, state.Dir+"/"+state.AuditFile)
			if strings.TrimSpace(entries) != "2" || line == nil || !strings.Contains(first.Exec(ctx, t, "cat", state.Dir+"/"+state.AuditFile), `"run":"`+line[1]+`"`) {
				t.Errorf("audit log of web1: got %s entries of the kind run, want the start and the end entry with the run identifier", strings.TrimSpace(entries))
			}
			if logs := logsOf(t, main); logs == "" || strings.Contains(logs, "out-of-the-one") || strings.Contains(logs, deployToken) {
				t.Errorf("local log files: got %d bytes with the output of the command: %t, want log files without it and without the secret", len(logs), strings.Contains(logs, "out-of-the-one"))
			}
		})

		t.Run("command_that_exits_with_another_status", func(t *testing.T) {
			got := invoke(t, main, 7, "", invocation{args: []string{"run", "web", "--", "/usr/bin/sh", "-c", "echo before-the-end; exit 7"}})
			if got.stdout != "before-the-end\n" || !strings.Contains(got.stderr, "exited with status 7") || strings.Contains(got.stderr, "Error") {
				t.Errorf("output: got %q and %q, want the output of the command, the final line and no error of starshift", got.stdout, got.stderr)
			}
			// The container is kept: its exit status stays readable.
			kept := taskContainersOf(ctx, t, first)
			if len(kept) != 1 || !strings.HasSuffix(kept[0], "|-|exited") {
				t.Errorf("task containers of web1: got %v, want the one of the run, which has exited", kept)
			}
			status := first.Docker(ctx, t, "container", "ls", "--all", "--filter", "label=dev.starshift.run", "--format", "{{.Status}}")
			if !strings.Contains(status, "Exited (7)") {
				t.Errorf("state of the kept container: got %q, want the exit status 7", strings.TrimSpace(status))
			}
			// With JSON output the document is alone on standard output.
			doc := invoke(t, main, 7, "", invocation{args: []string{"run", "web", "--output", "json", "--", "/usr/bin/sh", "-c", "echo before-the-end; exit 7"}})
			if identifier := checkDocument(t, validators, doc); identifier != string(operations.SchemaOperation) {
				t.Errorf("document: got the schema %s, want %s", identifier, operations.SchemaOperation)
			}
			decoded := decode(t, doc.stdout)
			runs, _ := decoded["runs"].([]any)
			if decoded["command"] != "run" || decoded["outcome"] != "exited" || decoded["exit_class"] != float64(7) || decoded["state_after"] != "unchanged" || len(runs) != 1 || !strings.Contains(doc.stderr, "before-the-end\n") {
				t.Fatalf("document: got %v and the standard error %q, want the outcome exited with the exit status 7, one run, and the output of the command on standard error", decoded, doc.stderr)
			}
			entry, _ := runs[0].(map[string]any)
			if entry["server"] != "web1" || entry["service"] != "web" || entry["task"] != nil || entry["outcome"] != "exited" || entry["exit_status"] != float64(7) || entry["image"] != project.registry.Address+"/shop/app@"+project.digestOne {
				t.Errorf("run of the document: got %v, want the ad hoc command on web1 with the exit status 7 and the image by its digest", entry)
			}
		})

		t.Run("no_hook_point_runs", func(t *testing.T) {
			// The configuration declares entries at on-failure and finally,
			// which would each create a file on the operator machine.
			marker := filepath.Join(t.TempDir(), "hook-ran")
			hooked := project.site(t, deployShape{names: both, more: runTasks + "hooks:\n  on-failure:\n    - {run: \"touch " + marker + "\"}\n  finally:\n    - {run: \"touch " + marker + "\"}\n"})
			got := invoke(t, hooked, 3, "", invocation{args: []string{"run", "web", "--", "/usr/bin/sh", "-c", "exit 3"}})
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) || !strings.Contains(got.stderr, "exited with status 3") {
				t.Errorf("after the run: got the file of the hook entries with the error %v, want no hook entry run and the exit status of the command", err)
			}
			if left := taskContainersOf(ctx, t, first); len(left) == 0 {
				t.Errorf("task containers of web1: got none, want the container of the run kept after the status 3")
			}
		})

		t.Run("named_task_with_arguments", func(t *testing.T) {
			got := invoke(t, main, exit.Success, "", invocation{args: []string{"run", "report", "--keep", "--", "for", "two words"}})
			if got.stdout != "report for two words\n" || !strings.Contains(got.stderr, "task report based on web on web1") || !strings.Contains(got.stderr, "time limit: 1m") {
				t.Errorf("output: got %q and %q, want the arguments at the end of the command of the task, each as one argument", got.stdout, got.stderr)
			}
			kept := taskContainersOf(ctx, t, first)
			if len(kept) != 4 || !strings.Contains(strings.Join(kept, " "), "|report|exited") {
				t.Errorf("task containers of web1: got %v, want the container of the task kept beside the three earlier ones", kept)
			}
		})

		t.Run("time_limit", func(t *testing.T) {
			got := invoke(t, main, exit.Failed, exit.TaskTimedOut, invocation{args: []string{"run", "web", "--timeout", "3s", "--", "/usr/bin/sh", "-c", "echo waiting; exec /usr/bin/sleep 120"}})
			if got.stdout != "waiting\n" || !strings.Contains(got.stderr, "timed out") || !strings.Contains(got.stderr, "time limit: 3s") {
				t.Errorf("output: got %q and %q, want the output of the command and the outcome timed out", got.stdout, got.stderr)
			}
			// The container is removed, and the last lines of its log are
			// kept in the state directory of the server.
			if left := taskContainersOf(ctx, t, first); len(left) != 4 {
				t.Errorf("task containers of web1: got %v, want the container of the run removed", left)
			}
			tails := first.Exec(ctx, t, "grep", "-rl", "waiting", state.Dir+"/projects/shop/default/logs")
			if strings.TrimSpace(tails) == "" {
				t.Errorf("kept log tails of web1: got none with the output of the task, want the tail of the stopped container")
			}
		})

		t.Run("signal_while_the_task_runs", func(t *testing.T) {
			ready := make(chan struct{})
			watched := make(chan struct{})
			go func() {
				defer close(watched)
				defer close(ready)
				deadline := time.Now().Add(2 * time.Minute)
				for time.Now().Before(deadline) {
					if strings.Contains(strings.Join(taskContainersOf(ctx, t, first), " "), "|running") {
						return
					}
					time.Sleep(200 * time.Millisecond)
				}
			}()
			got := main.run(invocation{ //nolint:contextcheck // An invocation has a context of its own, as the main function gives it one.
				args: []string{"run", "web", "--", "/usr/bin/sleep", "120"}, clock: true,
				signals: &signalPlan{at: whenReady, send: []os.Signal{syscall.SIGINT}, ready: ready},
			})
			<-watched
			if got.class != exit.Interrupted || codeOf(got.err) != string(exit.InterruptedSignal) {
				t.Fatalf("run with a signal: got the exit status %d and the code %q, want 130 and interrupted.signal\n%s\n%s", got.class, codeOf(got.err), got.stdout, got.stderr)
			}
			if !strings.Contains(got.stderr, "cancelled") {
				t.Errorf("standard error: got %q, want the outcome cancelled", got.stderr)
			}
			if left := taskContainersOf(ctx, t, first); len(left) != 4 || strings.Contains(strings.Join(left, " "), "running") {
				t.Errorf("task containers of web1 after the signal: got %v, want the container of the run stopped and removed", left)
			}
		})

		t.Run("several_servers", func(t *testing.T) {
			got := invoke(t, main, exit.Success, "", invocation{args: []string{"run", "web", "--servers", "web1,web2", "--", "/usr/bin/sh", "-c", "echo from-$STARSHIFT_SERVER"}})
			lines := strings.Split(strings.TrimSpace(got.stdout), "\n")
			if len(lines) != 2 || !strings.Contains(got.stdout, "web1: from-web1\n") || !strings.Contains(got.stdout, "web2: from-web2\n") {
				t.Errorf("standard output: got %q, want one line of each server, with its name before it", got.stdout)
			}
			found := finalLine.FindAllStringSubmatch(got.stderr, -1)
			if len(found) != 2 || found[0][1] != found[1][1] || found[0][2] == found[1][2] {
				t.Errorf("final lines: got %q, want one for each server with the same run identifier", found)
			}
			// A server on which the base service does not run is no server of
			// the run.
			refused := invoke(t, main, exit.Usage, exit.UsageUnknownTarget, invocation{args: []string{"run", "worker", "--servers", "web2", "--", "/usr/bin/true"}})
			if !strings.Contains(refused.stderr, "web2") || !strings.Contains(refused.stderr, "web1") {
				t.Errorf("standard error: got %q, want the server and the servers of the base service", refused.stderr)
			}
		})

		t.Run("refused_before_a_container_is_created", func(t *testing.T) {
			before := taskContainersOf(ctx, t, first)
			got := invoke(t, main, exit.Refused, exit.TaskImageUnknown, invocation{args: []string{"run", "web", "--release", "20200101-000000-00000000", "--", "/usr/bin/true"}})
			if !strings.Contains(got.stderr, "20200101-000000-00000000") || got.stdout != "" {
				t.Errorf("output: got %q and %q, want the release that the server does not keep", got.stdout, got.stderr)
			}
			// A lock that another invocation holds refuses the run.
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
				t.Fatalf("Take: got error %v, want the lock of the other invocation", err)
			}
			held := invoke(t, main, exit.Refused, exit.LockHeld, invocation{args: []string{"run", "web", "--", "/usr/bin/true"}})
			if !strings.Contains(held.stderr, "another@machine") {
				t.Errorf("standard error: got %q, want the holder of the lock", held.stderr)
			}
			if err := set.Release(ctx); err != nil {
				t.Errorf("Release: got error %v, want none", err)
			}
			if after := taskContainersOf(ctx, t, first); len(after) != len(before) || services() != serving {
				t.Errorf("after the refusals: got the task containers %v, want no new one and the services untouched", after)
			}
		})

		t.Run("command_that_the_image_does_not_hold", func(t *testing.T) {
			// The services of the project run under an init process, which
			// the Engine starts in the place of the command: the container
			// starts, and the init process ends with the status 127 when
			// it finds no such program (F-987). The run reports what it
			// observed: a command that exited.
			got := invoke(t, main, 127, "", invocation{args: []string{"run", "web", "--", "/no/such/program"}})
			if !strings.Contains(got.stderr, "exited with status 127") {
				t.Errorf("standard error: got %q, want the final line with the exit status 127", got.stderr)
			}
		})

		t.Run("binary_as_a_process", func(t *testing.T) {
			stdout, _, status, folders := process(t, project.configuration(shape), deployToken,
				"run", "web", "--ssh-profile", "isolated", "--", "/usr/bin/sh", "-c", "echo hello from $STARSHIFT_SERVICE on $STARSHIFT_SERVER; echo token=$TOKEN; exit 4")
			if status != 4 || stdout != "hello from web on web1\ntoken=[redacted]\n" {
				t.Errorf("process: got the exit status %d and the standard output %q, want the exit status 4 of the command and its output", status, stdout)
			}
			logs, err := filepath.Glob(filepath.Join(folders, "state", "starshift", "logs", "*-run-*.jsonl"))
			if err != nil || len(logs) != 1 {
				t.Errorf("local log files of the process: got %v and error %v, want one below the state directory of the test", logs, err)
			}
		})

		// The kept task containers are removed, so that the cases of
		// rollback count the containers of the services alone.
		for _, server := range project.servers {
			server.Docker(ctx, t, "container", "prune", "--force", "--filter", "label=dev.starshift.run")
		}
	})

	// The second release, and from here on another value of the secret.
	project.rewrite(t, main, deployShape{names: both, mode: "two", more: runTasks})
	deployed = invoke(t, main, exit.Success, "", invocation{args: []string{"deploy", "--version", "v2"}})
	releaseQ := releaseForm.FindString(deployed.stdout)
	main.env["SHOP_TOKEN"] = rotatedToken

	t.Run("rollback", func(t *testing.T) {
		// serving states what each server serves: the containers of web
		// and of worker.
		serving := func() string {
			var parts []string
			for index, server := range project.servers {
				parts = append(parts, both[index]+": web "+strings.Join(containersOf(ctx, t, server, "web"), ",")+" worker "+strings.Join(containersOf(ctx, t, server, "worker"), ","))
			}
			return strings.Join(parts, "; ")
		}
		// releaseOf returns the release of the one running container of
		// web on a server.
		releaseOf := func(t *testing.T, index int) string {
			t.Helper()
			web := containersOf(ctx, t, project.servers[index], "web")
			if len(web) != 1 || !strings.Contains(web[0], "|running|") {
				t.Fatalf("containers of web on %s: got %v, want one that runs", both[index], web)
			}
			return web[0][strings.LastIndexByte(web[0], '|')+1:]
		}
		if releaseQ == "" || releaseP == releaseQ || releaseOf(t, 0) != releaseQ || releaseOf(t, 1) != releaseQ {
			t.Fatalf("releases of the two deployments: got %q and %q, want two releases with the second one serving", releaseP, releaseQ)
		}

		t.Run("without_a_confirmation", func(t *testing.T) {
			before := serving()
			got := invoke(t, main, exit.Refused, exit.ConfirmationRequired, invocation{args: []string{"rollback"}})
			for _, want := range []string{"Target: release " + releaseP, "starshift rollback " + releaseP, "Not rolled back: data in volumes", "--yes"} {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error: got no %q in\n%s", want, got.stderr)
				}
			}
			if after := serving(); after != before {
				t.Errorf("containers after the refusal: got %q, want them untouched, %q", after, before)
			}
		})

		t.Run("signal_during_the_rollback_and_a_run_that_completes", func(t *testing.T) {
			before := serving()
			ready := make(chan struct{})
			watched := make(chan struct{})
			go func() {
				defer close(watched)
				defer close(ready)
				deadline := time.Now().Add(2 * time.Minute)
				for time.Now().Before(deadline) {
					if len(containersOf(ctx, t, first, "web")) == 2 {
						return
					}
					time.Sleep(200 * time.Millisecond)
				}
			}()
			got := main.run(invocation{ //nolint:contextcheck // An invocation has a context of its own, as the main function gives it one.
				args: []string{"rollback", "--yes"}, clock: true,
				signals: &signalPlan{at: whenReady, send: []os.Signal{syscall.SIGINT}, ready: ready},
			})
			<-watched
			if got.class != exit.Interrupted || codeOf(got.err) != string(exit.InterruptedSignal) {
				t.Fatalf("rollback with a signal: got the exit class %d and the code %q, want 130 and interrupted.signal\n%s\n%s", got.class, codeOf(got.err), got.stdout, got.stderr)
			}
			if after := serving(); after != before {
				t.Errorf("containers after the signal: got %q, want the new containers removed and the current ones untouched, %q", after, before)
			}
			if !strings.Contains(got.stderr+got.stdout, "starshift rollback "+releaseP) {
				t.Errorf("output: got no proposal of the rollback with its identifier in\n%s\n%s", got.stdout, got.stderr)
			}
			// The command that the first run proposed completes the
			// rollback, and the containers hold the value that the source
			// of the secret returns now.
			again := invoke(t, main, exit.Success, "", invocation{args: []string{"rollback", releaseP, "--yes"}})
			if !strings.Contains(again.stdout, "succeeded") || releaseOf(t, 0) != releaseP || releaseOf(t, 1) != releaseP {
				t.Fatalf("second run: got %q with web1 on %s and web2 on %s, want both servers back on %s", again.stdout, releaseOf(t, 0), releaseOf(t, 1), releaseP)
			}
			for index, server := range project.servers {
				web := containersOf(ctx, t, server, "web")
				identifier := strings.SplitN(web[0], "|", 2)[0]
				image := server.Docker(ctx, t, "container", "inspect", "--format", "{{.Config.Image}}", identifier)
				if want := project.registry.Address + "/shop/app@" + project.digestOne; strings.TrimSpace(image) != want {
					t.Errorf("image of web on %s: got %q, want the image of the restored release, %q", both[index], strings.TrimSpace(image), want)
				}
				environment := server.Docker(ctx, t, "container", "inspect", "--format", "{{range .Config.Env}}{{println .}}{{end}}", identifier)
				for _, want := range []string{"TOKEN=" + rotatedToken, "MODE=one", "STARSHIFT_RELEASE=" + releaseP, "STARSHIFT_VERSION=v1"} {
					if !strings.Contains(environment, want+"\n") {
						t.Errorf("environment of web on %s: got no %q, want the stored definition with the value of the secret of this moment", both[index], strings.ReplaceAll(want, rotatedToken, "<the rotated secret>"))
					}
				}
			}
			if worker := containersOf(ctx, t, first, "worker"); len(worker) != 1 || !strings.HasSuffix(worker[0], "|running|"+releaseP) {
				t.Errorf("containers of worker on web1: got %v, want one running container of %s", worker, releaseP)
			}
			// Each server has a new record of the kind rollback with the
			// identifier of the restored release.
			listed := invoke(t, main, exit.Success, "", invocation{args: []string{"releases", releaseP}})
			if strings.Count(listed.stdout, "rollback") < 2 || !strings.Contains(listed.stdout, "succeeded") {
				t.Errorf("releases %s: got %q, want a record of the kind rollback on each server", releaseP, listed.stdout)
			}
			if logs := logsOf(t, main); logs == "" || strings.Contains(logs, rotatedToken) || strings.Contains(logs, deployToken) {
				t.Errorf("local log files: got %d bytes with a value of the secret: %t, want log files without it", len(logs), strings.Contains(logs, rotatedToken) || strings.Contains(logs, deployToken))
			}
		})

		t.Run("same_release_again", func(t *testing.T) {
			before := serving()
			got := invoke(t, main, exit.Success, "", invocation{args: []string{"rollback", releaseP, "--yes", "--output", "json"}})
			if identifier := checkDocument(t, validators, got); identifier != string(operations.SchemaOperation) {
				t.Errorf("document: got the schema %s, want %s", identifier, operations.SchemaOperation)
			}
			doc := decode(t, got.stdout)
			if doc["command"] != "rollback" || doc["outcome"] != "unchanged" || doc["state_after"] != "unchanged" || doc["release"] != releaseP || doc["exit_class"] != float64(0) {
				t.Errorf("document: got %v, want a rollback to %s that changed nothing", doc, releaseP)
			}
			if after := serving(); after != before {
				t.Errorf("containers: got %q, want them untouched, %q", after, before)
			}
		})

		t.Run("previous_release_is_relative", func(t *testing.T) {
			// Without an identifier the target is now Q: the release that
			// was current before the rollback to P.
			got := invoke(t, main, exit.Success, "", invocation{args: []string{"rollback", "--yes", "--servers", "web1"}})
			if !strings.Contains(got.stderr, "Target: release "+releaseQ) || releaseOf(t, 0) != releaseQ || releaseOf(t, 1) != releaseP {
				t.Fatalf("rollback of web1: got web1 on %s and web2 on %s, want %s and %s\n%s", releaseOf(t, 0), releaseOf(t, 1), releaseQ, releaseP, got.stderr)
			}
			if !strings.Contains(got.stdout+got.stderr, "web2") {
				t.Errorf("output: got no statement about the server that was not targeted in\n%s\n%s", got.stdout, got.stderr)
			}
		})

		t.Run("previous_releases_that_differ", func(t *testing.T) {
			// web1 is on Q with the previous release P, and web2 on P with
			// the previous release Q.
			before := serving()
			got := invoke(t, main, exit.Refused, exit.RollbackPreviousReleasesDiffer, invocation{args: []string{"rollback", "--yes"}})
			for _, want := range []string{"web1: " + releaseP, "web2: " + releaseQ, "starshift rollback <release>"} {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error: got no %q in\n%s", want, got.stderr)
				}
			}
			if after := serving(); after != before {
				t.Errorf("containers after the refusal: got %q, want them untouched, %q", after, before)
			}
		})

		t.Run("binary_as_a_process_with_an_image_that_was_deleted", func(t *testing.T) {
			// web1 serves Q and web2 serves P. The image of Q is deleted
			// from web2 by hand, and the registry still holds it: with the
			// identifier of Q, web1 is unchanged, and web2 pulls the image
			// and is brought to Q.
			reference := project.registry.Address + "/shop/app@" + project.digestTwo
			second.Docker(ctx, t, "image", "rm", reference)
			web1 := containersOf(ctx, t, first, "web")
			stdout, stderr, status, folders := process(t, project.configuration(deployShape{names: both, mode: "two", more: runTasks}), rotatedToken,
				"rollback", releaseQ, "--ssh-profile", "isolated", "--yes")
			if status != 0 || !strings.Contains(stdout, "succeeded") || !strings.Contains(stdout, "unchanged") {
				t.Errorf("process: got the exit status %d and %q, want 0 with web2 succeeded and web1 unchanged", status, stdout)
			}
			for _, want := range []string{"web2: pending: the server does not hold " + reference, "pull_image", "web1: passed: the server holds every image"} {
				if !strings.Contains(stderr, want) {
					t.Errorf("standard error: got no %q in\n%s", want, stderr)
				}
			}
			if releaseOf(t, 1) != releaseQ || strings.Join(containersOf(ctx, t, first, "web"), ",") != strings.Join(web1, ",") {
				t.Errorf("after the rollback: got web2 on %s, want it on %s and the container of web1 untouched", releaseOf(t, 1), releaseQ)
			}
			logs, err := filepath.Glob(filepath.Join(folders, "state", "starshift", "logs", "*-rollback-*.jsonl"))
			if err != nil || len(logs) != 1 {
				t.Errorf("local log files of the process: got %v and error %v, want one below the state directory of the test", logs, err)
			}
		})

		t.Run("release_that_no_server_records", func(t *testing.T) {
			before := serving()
			got := invoke(t, main, exit.Refused, exit.RollbackRecordMissing, invocation{args: []string{"rollback", "20200101-000000-00000000", "--yes"}})
			for _, want := range []string{"web1", "web2", "20200101-000000-00000000", "The rollback is refused: a check failed."} {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error: got no %q in\n%s", want, got.stderr)
				}
			}
			if after := serving(); after != before {
				t.Errorf("containers after the refusal: got %q, want them untouched, %q", after, before)
			}
		})

		t.Run("secret_that_the_configuration_no_longer_gives", func(t *testing.T) {
			// The configuration declares the secret and web no longer
			// refers to it: the record of P names it for web, and a record
			// is data of a server.
			before := serving()
			withdrawn := project.site(t, deployShape{names: both, mode: "two", more: runTasks})
			text := strings.Replace(project.configuration(deployShape{names: both, mode: "two", more: runTasks}), "      TOKEN: {secret: token}\n", "", 1)
			if err := os.WriteFile(filepath.Join(withdrawn.project, "starshift.yaml"), []byte(text), 0o600); err != nil {
				t.Fatalf("write the configuration: got error %v, want none", err)
			}
			got := invoke(t, withdrawn, exit.Refused, exit.SecretNotGiven, invocation{args: []string{"rollback", releaseP, "--yes"}})
			for _, want := range []string{"names the secret token for the service web", "web1", "web2"} {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error: got no %q in\n%s", want, got.stderr)
				}
			}
			if after := serving(); after != before {
				t.Errorf("containers after the refusal: got %q, want them untouched, %q", after, before)
			}
		})
	})
}
