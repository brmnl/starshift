//go:build integration

package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	operations "github.com/brmnl/starshift/internal/operation"
)

// rotatedToken is the value that the source of the secret of the project
// returns after the first release was deployed.
const rotatedToken = "rotated-token-of-the-integration-test-9d0e3b7"

// variablesOf returns the environment of a container of a test server,
// one variable in each line.
func variablesOf(ctx context.Context, t *testing.T, project *deployProject, index int, container string) string {
	t.Helper()
	return project.servers[index].Docker(ctx, t, "container", "inspect", "--format", "{{range .Config.Env}}{{println .}}{{end}}", strings.SplitN(container, "|", 2)[0])
}

// Cases REL-038-1 to REL-038-5, REL-039-1, REL-039-3 and REL-040-2 as
// far as servers without routes show them, REL-033 and REL-037 with a
// signal during a rollback and the run that completes it, and SCT-026
// with a secret that was rotated and with one that the configuration no
// longer gives to the service.
//
// Spec: REL-033, REL-034, REL-035, REL-038, REL-039, REL-040, SCT-013, SCT-026, SCT-028, IMG-042, CLI-014, CLI-023, CLI-032
func TestIntegrationRollback(t *testing.T) {
	ctx := context.Background()
	packageDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("read the current working directory: got error %v, want none", err)
	}
	project := startShop(ctx, t)
	first, second := project.servers[0], project.servers[1]
	first.SetUp(ctx, t)
	second.SetUp(ctx, t)
	releaseForm := regexp.MustCompile(`\b[0-9]{8}-[0-9]{6}-[0-9a-f]{8}\b`)
	validators := schemaValidators(t)
	both := []string{"web1", "web2"}

	// invoke runs a command on a site and checks what every run leaves on
	// the machine: no runtime directory, and no value of the secret of the
	// project in its streams.
	invoke := func(t *testing.T, s *site, wantClass exit.Class, wantCode exit.Code, in invocation) result {
		t.Helper()
		in.clock = true
		got := s.run(in)
		if got.class != wantClass || codeOf(got.err) != string(wantCode) {
			t.Errorf("%s: got the exit class %d and the code %q, want %d and %q\nstandard output: %s\nstandard error: %s", strings.Join(in.args, " "), got.class, codeOf(got.err), wantClass, wantCode, got.stdout, got.stderr)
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
	// serving states what each server serves: the containers of web and
	// of worker.
	serving := func() string {
		var parts []string
		for index, server := range project.servers {
			parts = append(parts, both[index]+": web "+strings.Join(containersOf(ctx, t, server, "web"), ",")+" worker "+strings.Join(containersOf(ctx, t, server, "worker"), ","))
		}
		return strings.Join(parts, "; ")
	}
	// releaseOf returns the release of the one running container of web
	// on a server.
	releaseOf := func(t *testing.T, index int) string {
		t.Helper()
		web := containersOf(ctx, t, project.servers[index], "web")
		if len(web) != 1 || !strings.Contains(web[0], "|running|") {
			t.Fatalf("containers of web on %s: got %v, want one that runs", both[index], web)
		}
		return web[0][strings.LastIndexByte(web[0], '|')+1:]
	}

	// Two releases on both servers: P with a readiness that takes six
	// seconds, so that a rollback to it can be interrupted, and Q.
	main := project.site(t, deployShape{names: both, stable: "6s"})
	deployed := invoke(t, main, exit.Success, "", invocation{args: []string{"deploy", "--version", "v1"}})
	releaseP := releaseForm.FindString(deployed.stdout)
	project.rewrite(t, main, deployShape{names: both, mode: "two"})
	deployed = invoke(t, main, exit.Success, "", invocation{args: []string{"deploy", "--version", "v2"}})
	releaseQ := releaseForm.FindString(deployed.stdout)
	if releaseP == "" || releaseQ == "" || releaseP == releaseQ || releaseOf(t, 0) != releaseQ || releaseOf(t, 1) != releaseQ {
		t.Fatalf("releases of the two deployments: got %q and %q, want two releases with the second one serving", releaseP, releaseQ)
	}
	// The source of the secret returns another value from here on.
	main.env["SHOP_TOKEN"] = rotatedToken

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
		// The command that the first run proposed completes the rollback,
		// and the containers hold the value that the source of the secret
		// returns now.
		again := invoke(t, main, exit.Success, "", invocation{args: []string{"rollback", releaseP, "--yes"}})
		if !strings.Contains(again.stdout, "succeeded") || releaseOf(t, 0) != releaseP || releaseOf(t, 1) != releaseP {
			t.Fatalf("second run: got %q with web1 on %s and web2 on %s, want both servers back on %s", again.stdout, releaseOf(t, 0), releaseOf(t, 1), releaseP)
		}
		for index, server := range project.servers {
			web := containersOf(ctx, t, server, "web")
			image := server.Docker(ctx, t, "container", "inspect", "--format", "{{.Config.Image}}", strings.SplitN(web[0], "|", 2)[0])
			if want := project.registry.Address + "/shop/app@" + project.digestOne; strings.TrimSpace(image) != want {
				t.Errorf("image of web on %s: got %q, want the image of the restored release, %q", both[index], strings.TrimSpace(image), want)
			}
			environment := variablesOf(ctx, t, project, index, web[0])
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
		// Without an identifier the target is now Q: the release that was
		// current before the rollback to P.
		got := invoke(t, main, exit.Success, "", invocation{args: []string{"rollback", "--yes", "--servers", "web1"}})
		if !strings.Contains(got.stderr, "Target: release "+releaseQ) || releaseOf(t, 0) != releaseQ || releaseOf(t, 1) != releaseP {
			t.Fatalf("rollback of web1: got web1 on %s and web2 on %s, want %s and %s\n%s", releaseOf(t, 0), releaseOf(t, 1), releaseQ, releaseP, got.stderr)
		}
		if !strings.Contains(got.stdout+got.stderr, "web2") {
			t.Errorf("output: got no statement about the server that was not targeted in\n%s\n%s", got.stdout, got.stderr)
		}
	})

	t.Run("previous_releases_that_differ", func(t *testing.T) {
		// web1 is on Q with the previous release P, and web2 on P with the
		// previous release Q.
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
		// With the identifier, web1 is brought back and web2 is unchanged.
		web2 := containersOf(ctx, t, second, "web")
		named := invoke(t, main, exit.Success, "", invocation{args: []string{"rollback", releaseP, "--yes", "--output", "json"}})
		doc := decode(t, named.stdout)
		outcomes := map[string]any{}
		listed, _ := doc["servers"].([]any)
		for _, entry := range listed {
			server, _ := entry.(map[string]any)
			outcomes[server["name"].(string)] = server["outcome"]
		}
		if outcomes["web1"] != "succeeded" || outcomes["web2"] != "unchanged" || releaseOf(t, 0) != releaseP || !slices.Equal(containersOf(ctx, t, second, "web"), web2) {
			t.Errorf("rollback to %s: got the outcomes %v, want web1 succeeded and web2 unchanged with its container untouched", releaseP, outcomes)
		}
	})

	t.Run("image_that_was_deleted_from_a_server", func(t *testing.T) {
		// Both servers serve P. The image of Q is deleted from web2 by
		// hand, and the registry still holds it.
		reference := project.registry.Address + "/shop/app@" + project.digestTwo
		second.Docker(ctx, t, "image", "rm", reference)
		got := invoke(t, main, exit.Success, "", invocation{args: []string{"rollback", releaseQ, "--yes"}})
		for _, want := range []string{"web2: pending: the server does not hold " + reference, "pull_image"} {
			if !strings.Contains(got.stderr, want) {
				t.Errorf("standard error: got no %q in\n%s", want, got.stderr)
			}
		}
		if releaseOf(t, 0) != releaseQ || releaseOf(t, 1) != releaseQ {
			t.Errorf("after the rollback: got web1 on %s and web2 on %s, want both on %s", releaseOf(t, 0), releaseOf(t, 1), releaseQ)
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
		// The configuration declares the secret and web no longer refers
		// to it: the record of P names it for web, and a record is data of
		// a server.
		before := serving()
		withdrawn := project.site(t, deployShape{names: both, mode: "two"})
		text := strings.Replace(project.configuration(deployShape{names: both, mode: "two"}), "      TOKEN: {secret: token}\n", "", 1)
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
		for name, content := range map[string]string{
			"starshift.yaml":         project.configuration(deployShape{names: both, mode: "two"}),
			".starshift/known_hosts": project.known,
		} {
			if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o600); err != nil {
				t.Fatalf("write the files of the project: got error %v, want none", err)
			}
		}
		within, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		var stdout, stderr strings.Builder
		process := exec.CommandContext(within, binary, "rollback", releaseP, "--ssh-profile", "isolated", "--yes") //nolint:gosec // The program is the binary that the test built.
		process.Dir = work
		process.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + filepath.Join(folders, "home"),
			"XDG_RUNTIME_DIR=" + filepath.Join(folders, "run"),
			"XDG_STATE_HOME=" + filepath.Join(folders, "state"),
			"SHOP_TOKEN=" + rotatedToken,
		}
		process.Stdout, process.Stderr = &stdout, &stderr
		err := process.Run()
		t.Logf("$ starshift rollback %s --ssh-profile isolated --yes\nexit status: %d\n--- standard error ---\n%s--- standard output ---\n%s", releaseP, process.ProcessState.ExitCode(), stderr.String(), stdout.String())
		if err != nil || !strings.Contains(stdout.String(), "succeeded") || strings.Contains(stdout.String()+stderr.String(), rotatedToken) {
			t.Errorf("process: got error %v, want the exit status 0, the outcome succeeded and no value of the secret in its streams", err)
		}
		logs, err := filepath.Glob(filepath.Join(folders, "state", "starshift", "logs", "*-rollback-*.jsonl"))
		if err != nil || len(logs) != 1 {
			t.Errorf("local log files of the process: got %v and error %v, want one below the state directory of the test", logs, err)
		}
		if left, err := os.ReadDir(filepath.Join(folders, "run", "starshift")); err != nil || len(left) != 0 {
			t.Errorf("runtime directories of the process: got %d entries and error %v, want none left", len(left), err)
		}
		if releaseOf(t, 0) != releaseP || releaseOf(t, 1) != releaseP {
			t.Errorf("after the process: got web1 on %s and web2 on %s, want both on %s", releaseOf(t, 0), releaseOf(t, 1), releaseP)
		}
	})
}
