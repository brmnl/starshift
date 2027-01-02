//go:build integration

package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/testserver"
)

// shopObjects describes what a test server holds of the project of the
// tests in one line: the containers with the labels of the project, the
// networks with them, and the files of its state, each kind in the order
// of the listing.
func shopObjects(ctx context.Context, t *testing.T, server *testserver.Server) string {
	t.Helper()
	containers := server.Docker(ctx, t, "container", "ls", "--all", "--filter", "label=dev.starshift.project=shop",
		"--format", `{{.Label "dev.starshift.service"}}:{{.State}}`)
	networks := server.Docker(ctx, t, "network", "ls", "--filter", "label=dev.starshift.project=shop", "--format", "network:{{.Name}}")
	// The directory of the project stays after a removal, and the
	// directory of the project and environment does not.
	files := server.Exec(ctx, t, "find", "/var/lib/starshift/projects/shop", "-type", "f", "-name", "*.json")
	var parts []string
	for _, listed := range []string{containers, networks, files} {
		lines := strings.Fields(listed)
		for index, line := range lines {
			lines[index] = strings.TrimPrefix(line, "/var/lib/starshift/projects/shop/default/")
		}
		parts = append(parts, lines...)
	}
	return strings.Join(parts, " ")
}

// removeAll runs the command remove against two test servers and a
// registry with TLS: the plan of a dry run as text and as a document, the refusal without a
// confirmation, the service scope, the project scope on both servers
// with the built binary as a process, a second run that finds nothing,
// and a deployment to the servers afterwards.
//
// Cases OPR-030-1, OPR-030-2, OPR-030-3, OPR-031-1, OPR-031-2, OPR-032-1,
// OPR-032-3, OPR-033-1, OPR-033-3, OPR-034-4 and OPR-039-2 as far as two
// test servers without routes show them.
//
// Spec: OPR-030, OPR-031, OPR-032, OPR-033, OPR-034, OPR-035, OPR-039, STA-006, STA-025, DAT-039, CLI-014, CLI-023, SVC-050, SVC-051, SVC-052
//
// TestIntegrationStatusLogsAndRemove runs it on its test servers after
// the cases of status and logs, which leave a deployment there; every
// expectation below is relative to what the servers hold when it begins.
func removeAll(t *testing.T, project *deployProject, packageDir string) {
	t.Helper()
	ctx := context.Background()
	first, second := project.servers[0], project.servers[1]
	shape := deployShape{names: []string{"web1", "web2"}}
	validators := schemaValidators(t)
	main := project.site(t, shape)

	invoke := func(t *testing.T, wantClass exit.Class, wantCode exit.Code, args ...string) result {
		t.Helper()
		in := invocation{args: args, clock: true}
		got := main.run(in)
		t.Logf("%s", main.transcript(in, got))
		if got.class != wantClass || codeOf(got.err) != string(wantCode) {
			t.Fatalf("%s: got the exit class %d and the code %q, want %d and %q", strings.Join(args, " "), got.class, codeOf(got.err), wantClass, wantCode)
		}
		if left := main.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
		if strings.Contains(got.stdout+got.stderr, deployToken) {
			t.Errorf("streams of the run: got the value of the secret in them, want it nowhere")
		}
		return got
	}
	// The servers hold the deployment that the cases of status and logs
	// made: web on both servers and worker on the first, with one release
	// record. The check below states it before anything is removed.

	// What does not belong to the scope of a removal, on the first server:
	// a container with the naming scheme and without the labels, which
	// uses the project image, a volume with the labels of the project, a
	// volume of nobody, and an anonymous volume of no container.
	image := project.registry.Address + "/shop/app@" + project.digestOne
	first.Docker(ctx, t, "container", "create", "--name", "shop-default-web-debug", image, "/usr/bin/sleep", "600")
	first.Docker(ctx, t, "volume", "create", "--label", "dev.starshift.project=shop", "--label", "dev.starshift.environment=default", "shop-default-uploads")
	first.Docker(ctx, t, "volume", "create", "unrelated-data")
	anonymous := strings.TrimSpace(first.Docker(ctx, t, "volume", "create"))
	bystanders := func(t *testing.T) {
		t.Helper()
		if got := strings.TrimSpace(first.Docker(ctx, t, "container", "ls", "--all", "--filter", "name=^shop-default-web-debug$", "--format", "{{.State}}")); got != "created" {
			t.Errorf("container without the labels: got the state %q, want it untouched", got)
		}
		volumes := strings.Fields(first.Docker(ctx, t, "volume", "ls", "--format", "{{.Name}}"))
		for _, name := range []string{"shop-default-uploads", "unrelated-data", anonymous} {
			found := false
			for _, volume := range volumes {
				found = found || volume == name
			}
			if !found {
				t.Errorf("volumes of the server: got %q, want %s among them", volumes, name)
			}
		}
	}
	whole := shopObjects(ctx, t, first)
	if !strings.Contains(whole, "web:running") || !strings.Contains(whole, "worker:running") || !strings.Contains(whole, "network:shop-default-default") || !strings.Contains(whole, "releases/1-") {
		t.Fatalf("what the first server holds after the deployment: got %q, want both services, the network and a release record", whole)
	}

	t.Run("dry_run", func(t *testing.T) {
		got := invoke(t, exit.Success, "", "remove", "--dry-run")
		for _, want := range []string{
			"Removal from the project shop, environment default, on 2 servers: web1, web2",
			"Scope: the project and environment",
			"(web, current container)", "(worker, service record)", "network shop-default-default", "image " + image, "(release record)",
			"volume shop-default-uploads: volume; removed by starshift volume remove",
			"container shop-default-web-debug (container without the labels of the project and environment): not managed by starshift",
			"image " + image + ": image in use by the container shop-default-web-debug",
			"the service web stops",
			"Dry run: nothing was changed.",
		} {
			if !strings.Contains(got.stdout, want) {
				t.Errorf("standard output: got no %q in\n%s", want, got.stdout)
			}
		}
		if strings.Contains(got.stdout, "unrelated-data") || strings.Contains(got.stdout, anonymous) {
			t.Errorf("standard output: got a volume of nobody in\n%s", got.stdout)
		}
		document := invoke(t, exit.Success, "", "remove", "--dry-run", "--output", "json")
		if kind := checkDocument(t, validators, document); kind != "remove/v1" {
			t.Errorf("document of the dry run: got the kind %q, want remove/v1", kind)
		}
		doc := decode(t, document.stdout)
		plan, _ := doc["plan"].(map[string]any)
		servers, _ := plan["servers"].([]any)
		if doc["dry_run"] != true || plan["scope"] != "project" || len(servers) != 2 {
			t.Errorf("document of the dry run: got %s, want a plan of the project scope for two servers", document.stdout)
		}
		if after := shopObjects(ctx, t, first); after != whole {
			t.Errorf("after the dry runs: got %q, want nothing changed: %q", after, whole)
		}
	})

	t.Run("without_a_confirmation", func(t *testing.T) {
		got := invoke(t, exit.Refused, exit.ConfirmationRequired, "remove")
		if !strings.Contains(got.stderr, "the service web stops") || !strings.Contains(got.stderr, "--yes") {
			t.Errorf("standard error: got no impact and no --yes in\n%s", got.stderr)
		}
		if after := shopObjects(ctx, t, first); after != whole {
			t.Errorf("after the refusal: got %q, want nothing changed: %q", after, whole)
		}
	})

	t.Run("service_scope", func(t *testing.T) {
		got := invoke(t, exit.Success, "", "remove", "--services", "worker", "--yes")
		for _, want := range []string{"web1: succeeded", "(worker, current container)", "(worker, service record)", "web2: unchanged", "nothing to remove", "remove: succeeded (exit class 0)"} {
			if !strings.Contains(got.stdout, want) {
				t.Errorf("standard output: got no %q in\n%s", want, got.stdout)
			}
		}
		after := shopObjects(ctx, t, first)
		want := strings.NewReplacer("worker:running ", "", " services/worker.json", "").Replace(whole)
		if strings.Contains(after, "worker") || !strings.Contains(after, "web:running") || len(strings.Fields(after)) != len(strings.Fields(want)) {
			t.Errorf("after the removal of worker: got %q, want %q", after, want)
		}
		bystanders(t)
	})

	t.Run("project_scope_as_a_process", func(t *testing.T) {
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
		within, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		var out, diagnostics strings.Builder
		started := exec.CommandContext(within, binary, "remove", "--ssh-profile", "isolated", "--yes", "--output", "json") //nolint:gosec // The program is the binary that the test built.
		started.Dir = work
		started.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + filepath.Join(folders, "home"),
			"XDG_RUNTIME_DIR=" + filepath.Join(folders, "run"),
			"XDG_STATE_HOME=" + filepath.Join(folders, "state"),
		}
		started.Stdout, started.Stderr = &out, &diagnostics
		err := started.Run()
		var ended *exec.ExitError
		if err != nil && !errors.As(err, &ended) {
			t.Fatalf("run the binary: got error %v, want a process that ends", err)
		}
		t.Logf("$ starshift remove --ssh-profile isolated --yes --output json\nexit status: %d\n--- standard error ---\n%s--- standard output ---\n%s", started.ProcessState.ExitCode(), diagnostics.String(), out.String())
		if status := started.ProcessState.ExitCode(); status != 0 {
			t.Fatalf("exit status of the process: got %d, want 0", status)
		}
		if kind := checkDocument(t, validators, result{stdout: out.String(), class: exit.Success}); kind != "remove/v1" {
			t.Errorf("document of the removal: got the kind %q, want remove/v1", kind)
		}
		doc := decode(t, out.String())
		servers, _ := doc["servers"].([]any)
		if doc["outcome"] != "succeeded" || len(servers) != 2 {
			t.Fatalf("document of the removal: got %s, want the outcome succeeded for two servers", out.String())
		}
		for _, entry := range servers {
			server, _ := entry.(map[string]any)
			removed, _ := server["removed"].([]any)
			remaining, _ := server["remaining"].([]any)
			if server["outcome"] != "succeeded" || len(removed) == 0 || len(remaining) != 0 {
				t.Errorf("server of the document: got %v, want it succeeded with objects removed and none remaining", server)
			}
		}
		if left, err := os.ReadDir(filepath.Join(folders, "run", "starshift")); err != nil || len(left) != 0 {
			t.Errorf("runtime directories of the process: got %d entries and error %v, want none left", len(left), err)
		}
		// Nothing of the project is left on either server: no container,
		// no network and no record.
		for index, server := range project.servers {
			if after := shopObjects(ctx, t, server); after != "" {
				t.Errorf("what server %d holds of the project after the removal: got %q, want nothing", index+1, after)
			}
			// Of the state of the project and environment only the lock
			// files stay, empty; the release of the lock wrote no holder
			// file (STA-006).
			listed := strings.Split(strings.TrimSpace(server.Exec(ctx, t, "find", "/var/lib/starshift/locks/shop", "/var/lib/starshift/projects/shop", "-printf", "%y %s %p\n")), "\n")
			var left []string
			for _, line := range listed {
				kind, rest, _ := strings.Cut(line, " ")
				size, path, _ := strings.Cut(rest, " ")
				if kind == "d" {
					size = "directory"
				}
				left = append(left, path+" "+size)
			}
			slices.Sort(left)
			want := []string{
				"/var/lib/starshift/locks/shop directory",
				"/var/lib/starshift/locks/shop/default directory",
				"/var/lib/starshift/locks/shop/default/lock 0",
				"/var/lib/starshift/locks/shop/default/step.lock 0",
				"/var/lib/starshift/projects/shop directory",
			}
			if !slices.Equal(left, want) {
				t.Errorf("state of the project on server %d after the removal: got %q, want %q", index+1, left, want)
			}
			entries := server.Exec(ctx, t, "grep", "-c", `"kind":"remove"`, "/var/lib/starshift/audit.jsonl")
			if want := "4"; strings.TrimSpace(entries) != want {
				t.Errorf("entries of remove in the audit log of server %d: got %q, want %s", index+1, strings.TrimSpace(entries), want)
			}
		}
		// The image stays on the first server, where a container that is
		// not in scope uses it, and is deleted on the second.
		digests := func(server *testserver.Server) string {
			return server.Docker(ctx, t, "image", "ls", "--digests", "--format", "{{.Repository}}@{{.Digest}}")
		}
		if !strings.Contains(digests(first), image) || strings.Contains(digests(second), image) {
			t.Errorf("project image after the removal: got %q on the first server and %q on the second, want it kept on the first and deleted on the second", digests(first), digests(second))
		}
		bystanders(t)
	})

	t.Run("second_run_finds_nothing", func(t *testing.T) {
		got := invoke(t, exit.Success, "", "remove", "--yes")
		for _, want := range []string{"web1: unchanged", "web2: unchanged", "nothing to remove", "remove: unchanged (exit class 0)"} {
			if !strings.Contains(got.stdout, want) {
				t.Errorf("standard output: got no %q in\n%s", want, got.stdout)
			}
		}
	})

	t.Run("deployment_after_the_removal", func(t *testing.T) {
		invoke(t, exit.Success, "", "deploy", "--version", "v1")
		after := shopObjects(ctx, t, second)
		if !strings.Contains(after, "web:running") || !strings.Contains(after, "network:shop-default-default") || !strings.Contains(after, "releases/1-") {
			t.Errorf("what the second server holds after the deployment: got %q, want the service, the network and the first release record of a new history", after)
		}
	})

	// The service worker is stopped on purpose on the first server: its
	// container stays with its log and does not start again with the
	// Docker daemon, a deployment leaves it stopped, and the same command
	// again finds nothing to do (SVC-051, SVC-052-6).
	t.Run("service_stop", func(t *testing.T) {
		got := invoke(t, exit.Success, "", "service", "stop", "worker")
		if !strings.Contains(got.stdout, "web1: service worker, release ") || !strings.Contains(got.stdout, ": stopped\n") || strings.Contains(got.stdout, "web2") {
			t.Errorf("standard output: got %q, want one line for web1 with the result stopped", got.stdout)
		}
		if held := shopObjects(ctx, t, first); !strings.Contains(held, "worker:exited") || !strings.Contains(held, "web:running") {
			t.Errorf("what the first server holds after the stop: got %q, want the container of worker stopped and kept, and web running", held)
		}
		invoke(t, exit.Success, "", "logs", "--services", "worker")
		invoke(t, exit.Success, "", "deploy", "--version", "v1")
		if held := shopObjects(ctx, t, first); !strings.Contains(held, "worker:exited") {
			t.Errorf("what the first server holds after a deployment: got %q, want worker stopped as before", held)
		}
		document := invoke(t, exit.Success, "", "service", "stop", "worker", "--output", "json")
		if kind := checkDocument(t, validators, document); kind != "operation/v1" {
			t.Errorf("document of the second stop: got the kind %q, want operation/v1", kind)
		}
		if doc := decode(t, document.stdout); doc["outcome"] != "unchanged" || doc["command"] != "service stop" {
			t.Errorf("document of the second stop: got %s, want the outcome unchanged", document.stdout)
		}
		if entries := strings.TrimSpace(first.Exec(ctx, t, "grep", "-c", `"kind":"service stop"`, "/var/lib/starshift/audit.jsonl")); entries != "4" {
			t.Errorf("entries of service stop in the audit log: got %q, want 4", entries)
		}
	})
}
