//go:build integration

package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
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
	"github.com/brmnl/starshift/internal/transport"
)

// The tests of this file run the command deploy against test servers,
// containers on the loopback address of the machine with an SSH server
// and a Docker Engine of their own, and against a registry of the test
// that the engines of the test servers reach with TLS. Every invocation
// uses the isolated profile, the key that was generated for its test
// server and folders of its test: no file of the account that runs the
// tests is read or written, and no agent is used.

// deployToken is the value of the secret of the project of the tests. It
// is long enough to be replaced in relayed output.
const deployToken = "token-of-the-integration-test-4f2a91c"

// deployProject is the project of the tests on a set of test servers.
type deployProject struct {
	registry *testserver.Registry
	servers  []*testserver.Server
	// known holds the lines of the project file of the host keys.
	known string
	// digestOne and digestTwo are the digests of the versions v1 and v2
	// of the project image.
	digestOne, digestTwo string
}

// startShop starts the project of the tests: two test servers, one with
// the minimum and one with the newest Docker Engine, which are not set
// up yet, and a registry that both engines reach with TLS and that holds
// two versions of the project image, which differ in a label, and the
// image of worker. When the test ends, it checks that no container,
// network, volume or image of the servers and of the registry is left on
// the machine.
func startShop(ctx context.Context, t *testing.T, settings ...testserver.Option) *deployProject {
	t.Helper()
	var servers []*testserver.Server
	var registry *testserver.Registry
	// This function is registered first and so runs last, after the test
	// servers and the registry have been removed.
	t.Cleanup(func() { //nolint:contextcheck // The check runs when the test has ended, with a time limit of its own.
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		var names []string
		for _, server := range servers {
			names = append(names, server.Name())
		}
		if registry != nil {
			names = append(names, registry.Name())
		}
		for _, name := range names {
			filter := "name=^" + name + "$"
			for kind, arguments := range map[string][]string{
				"container": {"container", "ls", "--all", "--filter", filter, "--format", "{{.Names}}"},
				"network":   {"network", "ls", "--filter", filter, "--format", "{{.Name}}"},
				"volume":    {"volume", "ls", "--filter", filter, "--format", "{{.Name}}"},
				"image":     {"image", "ls", "--filter", "reference=" + name, "--format", "{{.Repository}}"},
			} {
				found, err := dockerList(ctx, arguments...)
				if err != nil || found != "" {
					t.Errorf("%s of %s after the test: got %q and error %v, want none left", kind, name, found, err)
				}
			}
		}
		if !t.Failed() {
			t.Logf("no container, network, volume or image of %s is left", strings.Join(names, ", "))
		}
	})
	// An option of the caller belongs to the server with the same place.
	option := func(index int) []testserver.Option {
		if index < len(settings) {
			return settings[index : index+1]
		}
		return nil
	}
	first := testserver.Start(ctx, t, testserver.EngineMinimum, option(0)...)
	servers = append(servers, first)
	second := testserver.Start(ctx, t, testserver.EngineNewest, option(1)...)
	servers = append(servers, second)
	registry = testserver.StartRegistry(ctx, t, first, second)

	project := &deployProject{registry: registry, servers: servers}
	for index, server := range servers {
		keyType, encoded, _ := strings.Cut(server.HostKey, " ")
		key, err := transport.ParseHostKey(keyType, encoded)
		if err != nil {
			t.Fatalf("host key of the test server: got error %v, want a key", err)
		}
		project.known += knownHostsLine("["+server.Address+"]:"+strconv.Itoa(server.Port), key, "web"+strconv.Itoa(index+1))
	}
	// The images of the tests: two versions of the project image, which
	// differ in a label, and the image of worker.
	project.digestOne = registry.Publish(ctx, t, "shop/app", "v1", "LABEL build=1")
	project.digestTwo = registry.Publish(ctx, t, "shop/app", "v2", "LABEL build=2")
	registry.Publish(ctx, t, "shop/tool", "1", "LABEL tool=1")
	return project
}

// service is what a test changes of the service web of the project.
type deployShape struct {
	// mode is the value of the variable MODE of web, and command its
	// command. Empty means a process that runs.
	mode    string
	command string
	// stable is the running period of web. Empty means 2s.
	stable string
	// image is the reference of the image of worker. Empty means the tool
	// image of the registry. workerCommand is the command of worker, empty
	// for a process that runs, and workerToken gives worker the secret of
	// the project in its environment.
	image         string
	workerCommand string
	workerToken   bool
	// names are the servers of web, by their names. Empty means web1.
	names []string
	// more holds further top-level keys of the configuration, such as
	// tasks and hooks, as text. Empty means none.
	more string
}

// configuration returns the configuration of the project: web runs the
// project image, whose repository lies in the registry of the test and
// whose tag is the version, receives a secret in its environment and is
// replaced with overlap. worker runs an image that the configuration
// names by its tag and is replaced stop-first.
func (p *deployProject) configuration(shape deployShape) string {
	if shape.mode == "" {
		shape.mode = "one"
	}
	if shape.command == "" {
		shape.command = `[/usr/bin/sleep, "600"]`
	}
	if shape.stable == "" {
		shape.stable = "2s"
	}
	if shape.image == "" {
		shape.image = p.registry.Address + "/shop/tool:1"
	}
	if len(shape.names) == 0 {
		shape.names = []string{"web1"}
	}
	if shape.workerCommand == "" {
		shape.workerCommand = `[/usr/bin/sleep, "600"]`
	}
	token := ""
	if shape.workerToken {
		token = "      TOKEN: {secret: token}\n" //nolint:gosec // The text names the source of a secret and holds no value.
	}
	var b strings.Builder
	b.WriteString("version: 1\nproject: shop\nregistry:\n  server: " + p.registry.Address + "\nimage: shop/app\nservers:\n")
	for index, server := range p.servers {
		b.WriteString("  web" + strconv.Itoa(index+1) + ":\n    host: " + server.Address + "\n    user: " + server.Account + "\n    port: " + strconv.Itoa(server.Port) + "\n    platform: linux/" + runtime.GOARCH + "\n    identity:\n      file: " + server.IdentityFile + "\n")
	}
	b.WriteString("secrets:\n  token: {environment: SHOP_TOKEN}\nservices:\n  web:\n    servers: [" + strings.Join(shape.names, ", ") + "]\n    command: " + shape.command + "\n" +
		"    environment:\n      MODE: " + shape.mode + "\n      TOKEN: {secret: token}\n    init: true\n    stop_timeout: 2s\n    health:\n      stable_period: " + shape.stable + "\n      readiness_timeout: 30s\n" +
		"  worker:\n    image: " + shape.image + "\n    servers: [web1]\n    command: " + shape.workerCommand + "\n    environment:\n      MODE: " + shape.mode + "\n" + token +
		"    replacement: stop-first\n    needs: [web]\n    init: true\n    stop_timeout: 2s\n    health:\n      stable_period: 2s\n")
	b.WriteString(shape.more)
	return b.String()
}

// site returns a site whose project has the configuration and trusts the
// host keys of the test servers, with the search path of the machine and
// the secret of the project in its environment.
func (p *deployProject) site(t *testing.T, shape deployShape) *site {
	t.Helper()
	s := newSite(t, map[string]string{"starshift.yaml": p.configuration(shape), ".starshift/known_hosts": p.known}, nil)
	s.env["PATH"] = os.Getenv("PATH")
	s.env["STARSHIFT_SSH_PROFILE"] = "isolated"
	s.env["SHOP_TOKEN"] = deployToken
	return s
}

// rewrite replaces the configuration of the project of a site, and keeps
// everything else of it: the record of the engine identities and the log
// files.
func (p *deployProject) rewrite(t *testing.T, s *site, shape deployShape) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.project, "starshift.yaml"), []byte(p.configuration(shape)), 0o600); err != nil {
		t.Fatalf("write the configuration: got error %v, want none", err)
	}
}

// containersOf returns the containers of a service on a test server, one
// line for each with its identifier, its state and the release that
// created it, in ascending order.
func containersOf(ctx context.Context, t *testing.T, server *testserver.Server, service string) []string {
	t.Helper()
	listed := server.Docker(ctx, t, "container", "ls", "--all", "--no-trunc",
		"--filter", "label=dev.starshift.project=shop", "--filter", "label=dev.starshift.service="+service,
		"--format", `{{.ID}} {{.State}} {{.Label "dev.starshift.release"}}`)
	lines := strings.Fields(strings.ReplaceAll(strings.TrimSpace(listed), " ", "|"))
	slices.Sort(lines)
	return lines
}

// inNetworkOf runs a command of a test server in the network namespace of
// a container, with the name servers of the container, and returns its
// output and whether it succeeded.
func inNetworkOf(ctx context.Context, t *testing.T, server *testserver.Server, container, command string) (output string, succeeded bool) {
	t.Helper()
	process := strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", "{{.State.Pid}}", container))
	const within = `nsenter --target "$1" --net unshare --mount bash -c '
mount --bind "/proc/$1/root/etc/resolv.conf" /etc/resolv.conf && eval "$2"' _ "$1" "$2" 2>&1 && echo SUCCEEDED || echo FAILED`
	output = server.Exec(ctx, t, "bash", "-c", within, "_", process, command)
	text, succeeded := strings.CutSuffix(strings.TrimSpace(output), "SUCCEEDED")
	return strings.TrimSpace(text), succeeded
}

// logsOf returns the content of every local log file of a site.
func logsOf(t *testing.T, s *site) string {
	t.Helper()
	var all strings.Builder
	err := filepath.WalkDir(s.home, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path) //nolint:gosec // a file below the home directory of the test
		all.Write(content)
		return err
	})
	if err != nil {
		t.Fatalf("read the files of the home directory of the test: got error %v, want none", err)
	}
	return all.String()
}

// Cases REL-024-1, REL-019, REL-020, REL-021, REL-030, REL-033 and
// REL-037, NET-002-1 and NET-002-2 as far as one server shows them,
// IMG-028 and IMG-042 with a registry, SCT-016 and SCT-027 with a secret
// in the environment of a container, STA-009 with a lock that another
// invocation holds, and CLI-023 with the JSON document of the command.
//
// Spec: HKS-004, HKS-008, HKS-012, HKS-016, HKS-023
// Spec: REL-011, REL-012, REL-013, REL-015, REL-016, REL-019, REL-020, REL-021, REL-024, REL-029, REL-030, REL-033, REL-034, REL-035, REL-037, REL-042
// Spec: IMG-005, IMG-007, IMG-008, IMG-028, IMG-042, NET-001, NET-002, HST-033, HST-034, SCT-013, SCT-016, SCT-026, SCT-027, SCT-028, STA-009, CLI-020, CLI-023, CLI-032, OPR-028
func TestIntegrationDeploy(t *testing.T) {
	ctx := context.Background()
	// The directory of the package, from which the binary of the last
	// case is built: a site makes its project the working directory.
	packageDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("read the current working directory: got error %v, want none", err)
	}
	project := startShop(ctx, t)
	servers, registry := project.servers, project.registry
	first, second := servers[0], servers[1]
	digestOne, digestTwo := project.digestOne, project.digestTwo
	validators := schemaValidators(t)
	releaseForm := regexp.MustCompile(`\b[0-9]{8}-[0-9]{6}-[0-9a-f]{8}\b`)

	// deploy runs the command on a site and checks what every run leaves
	// on the machine: no runtime directory, and the secret of the project
	// in none of its streams.
	deploy := func(t *testing.T, s *site, wantClass exit.Class, wantCode exit.Code, options ...string) result {
		t.Helper()
		got := s.run(invocation{args: slices.Concat([]string{"deploy"}, options), clock: true})
		if got.class != wantClass || codeOf(got.err) != string(wantCode) {
			t.Errorf("deploy: got the exit class %d and the code %q, want %d and %q\nstandard output: %s\nstandard error: %s", got.class, codeOf(got.err), wantClass, wantCode, got.stdout, got.stderr)
		}
		if left := s.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
		if strings.Contains(got.stdout+got.stderr, deployToken) {
			t.Errorf("streams of the run: got the value of the secret in them, want it nowhere\nstandard output: %s\nstandard error: %s", got.stdout, got.stderr)
		}
		return got
	}

	t.Run("server_that_is_not_set_up", func(t *testing.T) {
		s := project.site(t, deployShape{})
		got := s.run(invocation{args: []string{"deploy", "--version", "v1"}, clock: true}) //nolint:contextcheck // An invocation has a context of its own.
		if got.class != exit.Refused || !strings.Contains(got.stderr, "server setup") {
			t.Errorf("deploy to a server without a state directory: got the class %d and %q, want 4 and the command that sets the server up", got.class, got.stderr)
		}
		if found := containersOf(ctx, t, first, "web"); len(found) != 0 {
			t.Errorf("containers of web: got %v, want none", found)
		}
	})

	first.SetUp(ctx, t)
	second.SetUp(ctx, t)
	main := project.site(t, deployShape{})
	var releaseOne string
	var webOne, workerOne []string

	t.Run("first_deployment", func(t *testing.T) {
		got := deploy(t, main, exit.Success, "", "--version", "v1")
		releaseOne = releaseForm.FindString(got.stdout)
		if releaseOne == "" || !strings.Contains(got.stdout, "succeeded") || !strings.Contains(got.stdout, "web1") {
			t.Errorf("summary: got %q, want the release, the server and its outcome succeeded", got.stdout)
		}
		for _, want := range []string{"lock: started", "preflight: started", "prepare: started", "rollout: started", "finalise: done", "pull_image", "create_network", "web     create (overlap)", "worker  create (stop-first)"} {
			if !strings.Contains(got.stderr, want) {
				t.Errorf("progress: got no %q in\n%s", want, got.stderr)
			}
		}
		webOne, workerOne = containersOf(ctx, t, first, "web"), containersOf(ctx, t, first, "worker")
		if len(webOne) != 1 || len(workerOne) != 1 || !strings.HasSuffix(webOne[0], "|running|"+releaseOne) || !strings.HasSuffix(workerOne[0], "|running|"+releaseOne) {
			t.Errorf("containers: got web %v and worker %v, want one running container of each with the release %s", webOne, workerOne, releaseOne)
		}
		// The image was pulled by its digest, and the container was
		// created from that reference.
		image := first.Docker(ctx, t, "container", "inspect", "--format", "{{.Config.Image}}", strings.SplitN(webOne[0], "|", 2)[0])
		if want := registry.Address + "/shop/app@" + digestOne; strings.TrimSpace(image) != want {
			t.Errorf("image of the container of web: got %q, want %q", strings.TrimSpace(image), want)
		}
		// The secret reached the container, and nothing else holds it.
		environment := first.Docker(ctx, t, "container", "inspect", "--format", "{{range .Config.Env}}{{println .}}{{end}}", strings.SplitN(webOne[0], "|", 2)[0])
		for _, want := range []string{"TOKEN=" + deployToken, "MODE=one", "STARSHIFT_RELEASE=" + releaseOne, "STARSHIFT_VERSION=v1", "STARSHIFT_SERVER=web1"} {
			if !strings.Contains(environment, want+"\n") {
				t.Errorf("environment of the container of web: got no %q in %q", strings.ReplaceAll(want, deployToken, "<the secret>"), strings.ReplaceAll(environment, deployToken, "<the secret>"))
			}
		}
		if logs := logsOf(t, main); logs == "" || strings.Contains(logs, deployToken) {
			t.Errorf("local log file: got %d bytes with the value of the secret: %t, want a log file without it", len(logs), strings.Contains(logs, deployToken))
		}
		if files := first.Exec(ctx, t, "find", state.Dir, "-type", "f", "-exec", "grep", "-l", "--", deployToken, "{}", ";"); strings.TrimSpace(files) != "" {
			t.Errorf("state directory of the server: got the value of the secret in %q, want it in no file", files)
		}
		// The network of the project, with its labels and its options.
		network := first.Docker(ctx, t, "network", "inspect", "--format",
			`{{.Driver}} {{.Internal}} {{index .Labels "dev.starshift.project"}} {{index .Labels "dev.starshift.environment"}} {{index .Options "com.docker.network.bridge.gateway_mode_ipv4"}} {{range .IPAM.Config}}{{.Subnet}} {{end}}`,
			"shop-default-default")
		if !strings.HasPrefix(network, "bridge false shop default nat ") || !strings.Contains(network, "/24 ") {
			t.Errorf("network of the project: got %q, want a bridge network that is not internal, with the labels of the project, the gateway mode nat and a /24 subnet", network)
		}
		// The engine identity of the server is recorded in the project.
		recorded, err := os.ReadFile(filepath.Join(main.project, ".starshift", "engines"))
		if err != nil || !strings.HasPrefix(string(recorded), "default web1 ") {
			t.Errorf("record of the engine identities: got %q and error %v, want the identity of web1 in the environment default", recorded, err)
		}
		// The record of the release, as the command releases shows it.
		listed := main.run(invocation{args: []string{"releases"}, clock: true}) //nolint:contextcheck // An invocation has a context of its own.
		if listed.class != exit.Success || !strings.Contains(listed.stdout, releaseOne) || !strings.Contains(listed.stdout, "current on 1 of 2 servers") || !strings.Contains(listed.stdout, "web1: current release "+releaseOne) {
			t.Errorf("releases: got the class %d and %q, want the release current on web1, the one server of the two that the deployment targeted", listed.class, listed.stdout)
		}
	})

	t.Run("same_version_again", func(t *testing.T) {
		got := deploy(t, main, exit.Success, "", "--version", "v1")
		if !strings.Contains(got.stdout, "unchanged") || !strings.Contains(got.stderr, "Nothing needs to change.") {
			t.Errorf("output: got %q and %q, want a deployment that states that nothing needed to change", got.stdout, got.stderr)
		}
		if web, worker := containersOf(ctx, t, first, "web"), containersOf(ctx, t, first, "worker"); !slices.Equal(web, webOne) || !slices.Equal(worker, workerOne) {
			t.Errorf("containers: got web %v and worker %v, want the containers of the first deployment untouched, %v and %v", web, worker, webOne, workerOne)
		}
		doc := decode(t, deploy(t, main, exit.Success, "", "--version", "v1", "--output", "json").stdout)
		if doc["schema"] != string(operations.SchemaOperation) || doc["outcome"] != "unchanged" || doc["state_after"] != "unchanged" || doc["release"] != releaseOne || doc["exit_class"] != float64(0) {
			t.Errorf("document: got %v, want the kind operation, the outcome unchanged and the release %s", doc, releaseOne)
		}
	})

	var releaseTwo string
	var webTwo []string
	t.Run("changed_definition_and_image", func(t *testing.T) {
		project.rewrite(t, main, deployShape{mode: "two"})
		got := deploy(t, main, exit.Success, "", "--version", "v2", "--output", "json")
		if identifier := checkDocument(t, validators, got); identifier != string(operations.SchemaOperation) {
			t.Errorf("document: got the schema %s, want %s", identifier, operations.SchemaOperation)
		}
		doc := decode(t, got.stdout)
		releaseTwo, _ = doc["release"].(string)
		if releaseTwo == "" || releaseTwo == releaseOne || doc["outcome"] != "succeeded" || doc["state_after"] != "changed" || doc["version"] != "v2" {
			t.Errorf("document: got %v, want a new release of the version v2 that succeeded", doc)
		}
		// web was replaced with overlap and worker stop-first: one
		// container of each is left, created by the new release.
		webTwo = containersOf(ctx, t, first, "web")
		worker := containersOf(ctx, t, first, "worker")
		if len(webTwo) != 1 || len(worker) != 1 || !strings.HasSuffix(webTwo[0], "|running|"+releaseTwo) || !strings.HasSuffix(worker[0], "|running|"+releaseTwo) || slices.Equal(webTwo, webOne) {
			t.Errorf("containers: got web %v and worker %v, want one new running container of each with the release %s", webTwo, worker, releaseTwo)
		}
		image := first.Docker(ctx, t, "container", "inspect", "--format", "{{.Config.Image}}", strings.SplitN(webTwo[0], "|", 2)[0])
		if want := registry.Address + "/shop/app@" + digestTwo; strings.TrimSpace(image) != want {
			t.Errorf("image of the new container of web: got %q, want %q", strings.TrimSpace(image), want)
		}
	})

	t.Run("container_that_never_becomes_ready", func(t *testing.T) {
		// The new container of web prints two lines, among them the
		// secret, and ends.
		project.rewrite(t, main, deployShape{mode: "three", command: `[/usr/bin/sh, -c, "echo output-of-the-failing-container; echo token=$TOKEN; exit 3"]`})
		got := deploy(t, main, exit.Failed, exit.RolloutNotReady, "--version", "v2")
		if web := containersOf(ctx, t, first, "web"); !slices.Equal(web, webTwo) {
			t.Errorf("containers of web: got %v, want the current container untouched and the new one removed, %v", web, webTwo)
		}
		for _, want := range []string{"output-of-the-failing-container", "token=[redacted]", "did not become ready", "failed"} {
			if !strings.Contains(got.stderr+got.stdout, want) {
				t.Errorf("output: got no %q in\n%s\n%s", want, got.stdout, got.stderr)
			}
		}
		if logs := logsOf(t, main); strings.Contains(logs, deployToken) || !strings.Contains(logs, "output-of-the-failing-container") {
			t.Errorf("local log files: got the secret in them: %t, and the output of the container: %t, want the output without the secret", strings.Contains(logs, deployToken), strings.Contains(logs, "output-of-the-failing-container"))
		}
		// The kept log tail lies in the state directory of the server.
		if tails := first.Exec(ctx, t, "find", state.Dir+"/projects/shop/default/logs", "-name", "*.log"); strings.TrimSpace(tails) == "" {
			t.Errorf("kept log tails of the server: got none, want the tail of the container that failed")
		}
		// The release with the definition that works is deployed again.
		project.rewrite(t, main, deployShape{mode: "two"})
		deploy(t, main, exit.Success, "", "--version", "v2")
	})

	t.Run("hook_entries", func(t *testing.T) {
		// Every hook point of a deployment of an existing version runs on
		// this machine. The entry of post-deploy fails: the release stays
		// live, and the exit class is 6 (cases HKS-004-2, HKS-008-1 and
		// HKS-012-3).
		const note = `"echo \"$STARSHIFT_HOOK $STARSHIFT_OUTCOME\" >>notes"`
		project.rewrite(t, main, deployShape{mode: "hooked", more: "hooks:\n" +
			"  pre-deploy: [" + note + "]\n  pre-batch: [" + note + "]\n  post-batch: [" + note + "]\n" +
			"  post-deploy:\n    - " + note + "\n    - {name: notify, run: 'env >environment; echo \"token=$token\"; exit 2', secrets: [token]}\n" +
			"  on-failure: [" + note + "]\n  finally: [" + note + "]\n"})
		got := deploy(t, main, exit.LiveWithFailures, exit.HookFailed, "--version", "v2", "--output", "json")
		checkDocument(t, validators, got)
		doc := decode(t, got.stdout)
		var statuses []string
		entries, _ := doc["hooks"].([]any)
		for _, entry := range entries {
			result, _ := entry.(map[string]any)
			statuses = append(statuses, fmt.Sprint(result["entry"], ":", result["status"]))
		}
		if want := []string{"pre-deploy[1]:succeeded", "pre-batch[1]:succeeded", "post-batch[1]:succeeded", "post-deploy[1]:succeeded", "notify:failed", "on-failure[1]:succeeded", "finally[1]:succeeded"}; !slices.Equal(statuses, want) || doc["outcome"] != "live_with_failures" {
			t.Errorf("document: got the outcome %v and the entries %q, want live_with_failures and %q", doc["outcome"], statuses, want)
		}
		notes, err := os.ReadFile(filepath.Join(main.project, "notes"))
		if want := "pre-deploy \npre-batch \npost-batch \npost-deploy succeeded\non-failure live_with_failures\nfinally live_with_failures\n"; err != nil || string(notes) != want {
			t.Errorf("entries that ran: got %q and error %v, want %q", notes, err, want)
		}
		environment, err := os.ReadFile(filepath.Join(main.project, "environment"))
		if err != nil || !strings.Contains(string(environment), "token="+deployToken+"\n") || strings.Contains(string(environment), "SHOP_TOKEN=") {
			t.Errorf("environment of the entry notify: got error %v, want the secret under its name and not the variable of its source", err)
		}
		if logs := logsOf(t, main); strings.Contains(logs, deployToken) || !strings.Contains(logs, "token=[redacted]") {
			t.Errorf("local log files: want the output of the entry without the value of the secret")
		}
		listed := main.run(invocation{args: []string{"releases"}, clock: true}) //nolint:contextcheck // An invocation has a context of its own.
		if release, _ := doc["release"].(string); release == "" || !strings.Contains(listed.stdout, "web1: current release "+release) {
			t.Errorf("releases: got %q, want the release %q current on web1", listed.stdout, release)
		}
		webTwo = containersOf(ctx, t, first, "web")
		if len(webTwo) != 1 {
			t.Errorf("containers of web: got %v, want one", webTwo)
		}
	})

	// Cases REL-016-7, REL-016-8 and SCT-026-7: the configuration no longer
	// gives the secret to worker, whose newest release record names it.
	t.Run("stop_first_service_whose_former_definition_is_withheld", func(t *testing.T) {
		project.rewrite(t, main, deployShape{mode: "four", workerToken: true})
		deploy(t, main, exit.Success, "", "--version", "v2")
		project.rewrite(t, main, deployShape{mode: "five", workerCommand: `[/usr/bin/sh, -c, "exit 3"]`})
		got := deploy(t, main, exit.Partial, exit.RolloutNotReady, "--version", "v2")
		t.Logf("%s", main.transcript(invocation{args: []string{"deploy", "--version", "v2"}}, got))
		for _, want := range []string{
			"worker on web1: a failed stop-first replacement does not start the former definition again, because it names the secret token",
			"the former definition was not started again, because it names the secret token, which the configuration no longer gives to the service on web1",
		} {
			if !strings.Contains(got.stdout+got.stderr, want) {
				t.Errorf("output: got no %q in\n%s\n%s", want, got.stdout, got.stderr)
			}
		}
		if worker := containersOf(ctx, t, first, "worker"); len(worker) != 0 {
			t.Errorf("containers of worker: got %v, want none", worker)
		}
		// A definition that runs is deployed again, without the secret.
		project.rewrite(t, main, deployShape{mode: "two"})
		deploy(t, main, exit.Success, "", "--version", "v2")
		if worker := containersOf(ctx, t, first, "worker"); len(worker) != 1 || !strings.Contains(worker[0], "|running|") {
			t.Errorf("containers of worker: got %v, want one that runs", worker)
		}
		// The definitions of web changed with the modes: the cases that
		// follow compare with its container of now.
		webTwo = containersOf(ctx, t, first, "web")
	})

	t.Run("lock_held_by_another_invocation", func(t *testing.T) {
		holder := project.site(t, deployShape{mode: "two"})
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
		project.rewrite(t, main, deployShape{mode: "four"})
		got := deploy(t, main, exit.Refused, exit.LockHeld, "--version", "v2")
		if !strings.Contains(got.stderr, "another@machine") {
			t.Errorf("standard error: got %q, want the holder of the lock", got.stderr)
		}
		if web := containersOf(ctx, t, first, "web"); !slices.Equal(web, webTwo) {
			t.Errorf("containers of web: got %v, want them untouched, %v", web, webTwo)
		}
		if err := set.Release(ctx); err != nil {
			t.Errorf("Release: got error %v, want none", err)
		}
		project.rewrite(t, main, deployShape{mode: "hooked"})
	})

	t.Run("signal_during_the_rollout_and_a_run_that_completes", func(t *testing.T) {
		// The new container of web needs 12 s to count as ready. The
		// signal arrives while it is waited for.
		project.rewrite(t, main, deployShape{mode: "five", stable: "12s"})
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
			args: []string{"deploy", "--version", "v2"}, clock: true,
			signals: &signalPlan{at: whenReady, send: []os.Signal{syscall.SIGINT}, ready: ready},
		})
		<-watched
		if got.class != exit.Interrupted || codeOf(got.err) != string(exit.InterruptedSignal) {
			t.Fatalf("deploy with a signal: got the exit class %d and the code %q, want 130 and interrupted.signal\n%s\n%s", got.class, codeOf(got.err), got.stdout, got.stderr)
		}
		if !strings.Contains(got.stderr, "SIGINT received: stopping in an orderly way") {
			t.Errorf("standard error: got %q, want the line of the signal", got.stderr)
		}
		if web := containersOf(ctx, t, first, "web"); !slices.Equal(web, webTwo) {
			t.Errorf("containers of web after the signal: got %v, want the new container removed and the current one untouched, %v", web, webTwo)
		}
		// The same command again completes the release.
		again := deploy(t, main, exit.Success, "", "--version", "v2")
		web := containersOf(ctx, t, first, "web")
		if len(web) != 1 || slices.Equal(web, webTwo) || !strings.Contains(web[0], "|running|") || !strings.Contains(again.stdout, "succeeded") {
			t.Errorf("second run: got the containers %v and %q, want one new running container of web and the outcome succeeded", web, again.stdout)
		}
		webTwo = web
	})

	t.Run("image_that_the_registry_does_not_hold", func(t *testing.T) {
		// A tag that no repository holds is found before a lock is taken.
		got := deploy(t, main, exit.Refused, exit.ImageNotResolved, "--version", "v9")
		if !strings.Contains(got.stderr, registry.Address+"/shop/app") || !strings.Contains(got.stderr, "v9") {
			t.Errorf("standard error: got %q, want the repository and the version", got.stderr)
		}
		// A digest that the registry does not hold is found when the
		// server pulls it, before a service is touched.
		absent := project.site(t, deployShape{mode: "five", stable: "12s", image: registry.Address + "/shop/tool@sha256:" + strings.Repeat("0", 64)})
		got = deploy(t, absent, exit.Refused, exit.ImagePullFailed, "--version", "v2")
		if !strings.Contains(got.stderr, "/shop/tool@sha256:"+strings.Repeat("0", 64)) || !strings.Contains(got.stderr, "web1") {
			t.Errorf("standard error: got %q, want the image and the server", got.stderr)
		}
		if web := containersOf(ctx, t, first, "web"); !slices.Equal(web, webTwo) {
			t.Errorf("containers of web: got %v, want them untouched, %v", web, webTwo)
		}
	})

	t.Run("two_servers_in_one_invocation", func(t *testing.T) {
		both := project.site(t, deployShape{mode: "six", names: []string{"web1", "web2"}})
		got := deploy(t, both, exit.Success, "", "--version", "v2", "--output", "json")
		doc := decode(t, got.stdout)
		listed, _ := doc["servers"].([]any)
		if len(listed) != 2 {
			t.Fatalf("servers of the document: got %v, want web1 and web2", doc["servers"])
		}
		for _, entry := range listed {
			server, _ := entry.(map[string]any)
			if server["outcome"] != "succeeded" || server["release"] != doc["release"] {
				t.Errorf("server of the document: got %v, want the outcome succeeded and the release of the run", server)
			}
		}
		release, _ := doc["release"].(string)
		for index, server := range servers {
			web := containersOf(ctx, t, server, "web")
			if len(web) != 1 || !strings.HasSuffix(web[0], "|running|"+release) {
				t.Errorf("containers of web on web%d: got %v, want one running container of the release %s", index+1, web, release)
			}
		}
		// worker is placed on web1 alone.
		if worker := containersOf(ctx, t, second, "worker"); len(worker) != 0 {
			t.Errorf("containers of worker on web2: got %v, want none", worker)
		}
		recorded, err := os.ReadFile(filepath.Join(both.project, ".starshift", "engines"))
		if err != nil || strings.Count(string(recorded), "\n") != 2 {
			t.Errorf("record of the engine identities: got %q and error %v, want the identities of both servers", recorded, err)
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
			"starshift.yaml":         project.configuration(deployShape{mode: "seven", names: []string{"web1", "web2"}}),
			".starshift/known_hosts": project.known,
		} {
			if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o600); err != nil {
				t.Fatalf("write the files of the project: got error %v, want none", err)
			}
		}
		within, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		var stdout, stderr strings.Builder
		process := exec.CommandContext(within, binary, "deploy", "--version", "v2", "--ssh-profile", "isolated", "--yes") //nolint:gosec // The program is the binary that the test built.
		process.Dir = work
		process.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + filepath.Join(folders, "home"),
			"XDG_RUNTIME_DIR=" + filepath.Join(folders, "run"),
			"XDG_STATE_HOME=" + filepath.Join(folders, "state"),
			"SHOP_TOKEN=" + deployToken,
		}
		process.Stdout, process.Stderr = &stdout, &stderr
		err := process.Run()
		t.Logf("$ starshift deploy --version v2 --ssh-profile isolated --yes\nexit status: %d\n--- standard error ---\n%s--- standard output ---\n%s", process.ProcessState.ExitCode(), stderr.String(), stdout.String())
		if err != nil || !strings.Contains(stdout.String(), "succeeded") || strings.Contains(stdout.String()+stderr.String(), deployToken) {
			t.Errorf("process: got error %v, want the exit status 0, the outcome succeeded and no value of the secret in its streams", err)
		}
		logs, err := filepath.Glob(filepath.Join(folders, "state", "starshift", "logs", "*-deploy-*.jsonl"))
		if err != nil || len(logs) != 1 {
			t.Errorf("local log files of the process: got %v and error %v, want one below the state directory of the test", logs, err)
		}
		// The folder of starshift below XDG_RUNTIME_DIR stays, and holds
		// the runtime directory of no invocation.
		if left, err := os.ReadDir(filepath.Join(folders, "run", "starshift")); err != nil || len(left) != 0 {
			t.Errorf("runtime directories of the process: got %d entries and error %v, want none left", len(left), err)
		}
		if web := containersOf(ctx, t, second, "web"); len(web) != 1 || !strings.Contains(web[0], "|running|") {
			t.Errorf("containers of web on web2 after the process: got %v, want one running container", web)
		}
	})
}
