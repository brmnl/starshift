//go:build integration

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/systrace"
	"github.com/brmnl/starshift/internal/testserver"
)

const (
	// The files of the recorders on a test server: every start of a
	// program that changes the user, and every remote command of the
	// account of the tests.
	elevationRecord = "/var/log/starshift-test-elevation"
	commandRecord   = "/var/log/starshift-test-commands"
	// argumentRecord holds the arguments of the processes of the server,
	// and samplingEnd ends their record.
	argumentRecord = "/var/log/starshift-test-arguments"
	samplingEnd    = "/var/log/starshift-test-arguments-end"

	// hostileValue holds shell syntax of every kind and a line break.
	hostileValue = "$(touch /tmp/marker-of-the-value); `touch /tmp/marker-of-the-value` \"x\" 'y'\nsecond line; touch /tmp/marker-of-the-value #"
	valueMarker  = "/tmp/marker-of-the-value"
	// servicePort is a port that a service listens on and that nothing
	// publishes.
	servicePort = "5432"

	// engineRelay is the remote command of an engine stream (HST-032). It
	// is written here a second time, so that a change of it shows.
	engineRelay = "env -u DOCKER_HOST -u DOCKER_CONTEXT -u DOCKER_TLS -u DOCKER_TLS_VERIFY -u DOCKER_CERT_PATH -u DOCKER_CONFIG -u DOCKER_API_VERSION " +
		"docker --host unix:///var/run/docker.sock system dial-stdio"
)

// installRecorders replaces the programs that change the user by one that
// records its start and fails, and makes the login shell of the account
// one that records each remote command and then runs it.
const installRecorders = `set -eu
for program in sudo su doas pkexec; do
  for folder in /usr/local/bin /usr/bin; do
    rm -f "$folder/$program"
    printf '#!/bin/bash\nprintf "%%s\\n" "$0 $*" >> %s\nexit 1\n' "$1" > "$folder/$program"
    chmod 0755 "$folder/$program"
  done
done
printf '#!/bin/bash\nprintf "%%s\\n" "$*" >> %s\nexec /bin/bash "$@"\n' "$2" > /usr/local/bin/recording-shell
chmod 0755 /usr/local/bin/recording-shell
: > "$1"; : > "$2"
chmod 0666 "$1" "$2"
usermod --shell /usr/local/bin/recording-shell deploy
`

// sampleArguments writes the arguments of every process of the server, each
// once, to the file of its first argument, until the file of its second
// argument exists.
const sampleArguments = `my ($record, $stop) = @ARGV; my %seen;
open my $out, ">", $record or die; $out->autoflush(1);
until (-e $stop) {
  for my $file (glob "/proc/[0-9]*/cmdline") {
    open my $in, "<", $file or next; local $/; my $line = <$in> // next; $line =~ tr/\0/ /;
    print $out "$line\n" unless $seen{$line}++;
  }
  select undef, undef, undef, 0.01;
}
print $out "END\n";`

// serverFacts returns what no command may change on a server: the
// configuration of the Docker daemon, of the SSH server and of sudo, the
// accounts and groups, the programs with the set-user-ID or set-group-ID
// bit, and the folders for temporary files and of the account.
func serverFacts(ctx context.Context, t *testing.T, server *testserver.Server) string {
	t.Helper()
	return server.Exec(ctx, t, "bash", "-c", `set -eu
find /etc/docker /etc/ssh /etc/sudoers /etc/sudoers.d /etc/passwd /etc/group /etc/shadow /etc/gshadow -type f -exec sha256sum {} + | sort -k 2
test -e /etc/docker/daemon.json && echo "daemon.json exists" || echo "no daemon.json"
find /usr /opt /home /var/lib/starshift -type f -perm /6000 -printf '%p %m\n' 2>/dev/null | grep -v '^/var/lib/starshift' | sort
find /var/lib/starshift -type f -perm /7111 -printf 'executable %p %m\n' 2>/dev/null | sort
find /tmp /var/tmp /home -printf '%p %m %s\n' | sort
`)
}

// changedSite returns a site of the project of the tests whose
// configuration text a function changes.
func (p *deployProject) changedSite(t *testing.T, change func(text string) string) *site {
	t.Helper()
	s := p.site(t, deployShape{})
	text := p.configuration(deployShape{})
	changed := change(text)
	if changed == text {
		t.Fatalf("configuration of the test: got no change, want one")
	}
	if err := os.WriteFile(filepath.Join(s.project, "starshift.yaml"), []byte(changed), 0o600); err != nil {
		t.Fatalf("write the configuration: got error %v, want none", err)
	}
	return s
}

// containerOf returns the identifier of the one container of a service of
// a project and environment on a test server.
func containerOf(ctx context.Context, t *testing.T, server *testserver.Server, project, environment, service string) string {
	t.Helper()
	found := strings.Fields(server.Docker(ctx, t, "container", "ls", "--no-trunc", "--quiet",
		"--filter", "label=dev.starshift.project="+project, "--filter", "label=dev.starshift.environment="+environment,
		"--filter", "label=dev.starshift.service="+service))
	if len(found) != 1 {
		t.Fatalf("containers of %s in %s, %s: got %v, want one", service, project, environment, found)
	}
	return found[0]
}

// The properties of SEC-027 that need a server, over one life of a
// project: what starshift does on a server and on the operator machine is
// recorded while it deploys. The ingress, tasks and a built image are not
// part of it.
//
// Cases SEC-015-1, SEC-015-2 (the scripts are compared by the tests of the
// package script) and SEC-015-3, SEC-024-2, SEC-026-1 and SEC-026-4, NET-008-1 to NET-008-3 and NET-016-1, and of
// SEC-008-1, SEC-008-2 and SEC-020-1 the part of the commands that run here.
//
// Spec: SEC-027, SEC-008, SEC-015, SEC-020, SEC-024, SEC-025, SEC-026, NET-008, NET-016
func TestIntegrationSecurityProperties(t *testing.T) {
	ctx := t.Context()
	packageDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("read the current working directory: got error %v, want none", err)
	}
	project := startShop(ctx, t)
	server := project.servers[0]
	server.SetUp(ctx, t)
	server.Exec(ctx, t, "bash", "-c", installRecorders, "_", elevationRecord, commandRecord)
	// The recorder records: without this an empty record would show
	// nothing.
	server.Exec(ctx, t, "bash", "-c", `runuser -u deploy -- sudo control; test "$(cat "$1")" = "/usr/local/bin/sudo control" -o "$(cat "$1")" = "/usr/bin/sudo control"; : > "$1"`, "_", elevationRecord)
	before := serverFacts(ctx, t, server)

	hostile := func(text string) string {
		return strings.Replace(text, "      MODE: one\n", "      MODE: one\n      HOSTILE: "+strconv.Quote(strings.ReplaceAll(hostileValue, "$", "$$"))+"\n", 1)
	}
	main := project.changedSite(t, hostile)

	t.Run("deployment_under_a_trace", func(t *testing.T) {
		binary := filepath.Join(t.TempDir(), "starshift")
		build := exec.CommandContext(ctx, "go", "build", "-o", binary, "github.com/brmnl/starshift/cmd/starshift") //nolint:gosec // The program and its arguments are constants and a path of the test.
		build.Dir = packageDir
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build the binary: got error %v, want none\n%s", err, out)
		}
		within, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(within, binary, "deploy", "--version", "v1", "--yes") //nolint:gosec // The program is the binary that the test built.
		cmd.Dir = main.project
		for _, name := range slices.Sorted(maps.Keys(main.env)) {
			cmd.Env = append(cmd.Env, name+"="+main.env[name])
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		server.Exec(ctx, t, "bash", "-c", `perl -MIO::Handle -e "$1" "$2" "$3" </dev/null >/dev/null 2>&1 &`, "_", sampleArguments, argumentRecord, samplingEnd)
		events, status, err := systrace.Run(cmd)
		if err != nil || status != 0 {
			t.Fatalf("deploy: got the status %d and error %v, want 0 and none\n%s%s", status, err, stdout.String(), stderr.String())
		}
		checkTraceOfDeploy(t, project, binary, events)

		// The arguments of every process that a sample met. The relay and
		// the shell of the fixed scripts live long enough to be met.
		arguments := server.Exec(ctx, t, "bash", "-c", `touch "$2"; for i in {1..100}; do grep -qx END "$1" && break; sleep 0.1; done; cat "$1"`, "_", argumentRecord, samplingEnd)
		for _, want := range []string{"system dial-stdio", script.RemoteCommand, "END"} {
			if !strings.Contains(arguments, want) {
				t.Errorf("arguments of the processes of the server: got none with %q, want the record to show the sessions of the deployment", want)
			}
		}
		if strings.Contains(arguments, deployToken) {
			t.Errorf("arguments of the processes of the server: got the value of the secret in them, want it in none")
		}
	})

	t.Run("value_with_shell_syntax_arrives_unchanged", func(t *testing.T) {
		web := containerOf(ctx, t, server, "shop", "default", "web")
		got := server.Docker(ctx, t, "container", "inspect", "--format", `{{range .Config.Env}}{{printf "%q\n" .}}{{end}}`, web)
		if want := strconv.Quote("HOSTILE=" + hostileValue); !slices.Contains(strings.Split(got, "\n"), want) {
			t.Errorf("environment of the container: got no %s", want)
		}
		if _, err := os.Lstat(valueMarker); err == nil {
			t.Errorf("operator machine: got the file %s, want none", valueMarker)
		}
	})

	t.Run("values_of_secrets_in_no_file", func(t *testing.T) {
		digest := sha256.Sum256([]byte(deployToken))
		for name, text := range map[string]string{
			"value": deployToken, "base64": base64.StdEncoding.EncodeToString([]byte(deployToken)),
			"digest": hex.EncodeToString(digest[:]), "digest_base64": base64.StdEncoding.EncodeToString(digest[:]),
		} {
			// Docker keeps the environment of a container below its own
			// folders, which are not searched.
			found := server.Exec(ctx, t, "bash", "-c",
				`grep --recursive --files-with-matches --fixed-strings --devices=skip -- "$1" /var/lib/starshift /etc /home /root /tmp /var/tmp /var/log 2>/dev/null || true`, "_", text)
			if strings.TrimSpace(found) != "" {
				t.Errorf("files of the server with the secret (%s): got %q, want none", name, strings.Fields(found))
			}
			for _, folder := range []string{main.project, main.home, main.runtime, main.temporary} {
				checkFolder(t, folder, name, text)
			}
		}
		if !strings.Contains(server.Exec(ctx, t, "ls", state.Dir), "projects") {
			t.Errorf("state directory: got no folder of the projects, want the files that were searched")
		}
	})

	t.Run("projects_are_separated", func(t *testing.T) {
		deploy := func(s *site, arguments ...string) result {
			return s.run(invocation{args: append([]string{"deploy", "--version", "v1"}, arguments...), clock: true})
		}
		// A site makes its project the working directory, so each is
		// created when the one before it is no longer used.
		other := project.changedSite(t, func(text string) string {
			return strings.Replace(text, "project: shop\n", "project: shop-live\n", 1)
		})
		if got := deploy(other); got.class != exit.Success { //nolint:contextcheck // An invocation has a context of its own.
			t.Fatalf("deploy of the project shop-live: got the class %d, want 0\n%s", got.class, got.stderr)
		}
		staging := project.changedSite(t, func(text string) string {
			return text + "environments:\n  staging: {}\n  live-default: {}\n"
		})
		if got := deploy(staging, "--environment", "staging"); got.class != exit.Success { //nolint:contextcheck // An invocation has a context of its own.
			t.Fatalf("deploy of the environment staging: got the class %d, want 0\n%s", got.class, got.stderr)
		}
		checkSeparation(ctx, t, server)

		// The project shop with the environment live-default needs the
		// names that the project shop-live with the environment default
		// holds.
		const network = "shop-live-default-default"
		objects := func() string {
			return server.Docker(ctx, t, "container", "ls", "--all", "--no-trunc", "--format", "{{.ID}} {{.Names}}") +
				server.Docker(ctx, t, "network", "ls", "--no-trunc", "--format", "{{.ID}} {{.Name}}") +
				server.Docker(ctx, t, "network", "inspect", "--format", "{{json .Labels}}", network)
		}
		held := objects()
		got := deploy(staging, "--environment", "live-default") //nolint:contextcheck // An invocation has a context of its own.
		if got.class != exit.Refused || codeOf(got.err) != string(exit.NameCollision) {
			t.Errorf("deploy with a name that another project holds: got the class %d and the code %q, want 4 and %s", got.class, codeOf(got.err), exit.NameCollision)
		}
		for _, want := range []string{network, "the project shop-live, environment default", "the project shop, environment live-default"} {
			if !strings.Contains(got.stderr, want) {
				t.Errorf("message: got no %q in\n%s", want, got.stderr)
			}
		}
		if after := objects(); after != held {
			t.Errorf("objects of the server after the refusal:\n got %s\nwant %s", after, held)
		}
	})

	// The commands that only read, and the removal of an environment, are
	// recorded as the deployments were.
	t.Run("further_commands", func(t *testing.T) {
		staging := project.changedSite(t, func(text string) string {
			return text + "environments:\n  staging: {}\n"
		})
		for _, command := range [][]string{{"server", "check"}, {"lock", "status"}, {"releases"}, {"status"}, {"logs", "--services", "web"}, {"remove", "--yes"}} {
			got := staging.run(invocation{args: append(slices.Clone(command), "--servers", "web1", "--environment", "staging"), clock: true}) //nolint:contextcheck // An invocation has a context of its own.
			if got.class != exit.Success {
				t.Errorf("%v: got the class %d, want 0\n%s%s", command, got.class, got.stdout, got.stderr)
			}
		}
		left := server.Docker(ctx, t, "container", "ls", "--all", "--quiet", "--filter", "label=dev.starshift.project=shop", "--filter", "label=dev.starshift.environment=staging")
		if strings.TrimSpace(left) != "" {
			t.Errorf("containers of the environment after its removal: got %q, want none", left)
		}
		containerOf(ctx, t, server, "shop", "default", "web")
	})

	t.Run("remote_commands_are_fixed", func(t *testing.T) {
		recorded := strings.Split(strings.TrimSpace(server.Exec(ctx, t, "sort", "--unique", commandRecord)), "\n")
		want := []string{"-c " + script.RemoteCommand, "-c " + engineRelay}
		slices.Sort(want)
		slices.Sort(recorded)
		if !slices.Equal(recorded, want) {
			t.Errorf("remote commands: got %q, want each of %q and no other", recorded, want)
		}
	})

	t.Run("server_is_otherwise_unchanged", func(t *testing.T) {
		if started := server.Exec(ctx, t, "cat", elevationRecord); started != "" {
			t.Errorf("programs that change the user: got the starts %q, want none", started)
		}
		if after := serverFacts(ctx, t, server); after != before {
			t.Errorf("configuration, accounts, privileged programs and temporary files of the server:\n got %s\nwant %s", after, before)
		}
	})
}

// checkTraceOfDeploy checks what a deployment from a registry asked of the
// kernel of the operator machine: it starts the OpenSSH client and no other
// program of its own, starshift itself opens no connection outside the
// machine, and the client connects to the servers of the inventory alone.
func checkTraceOfDeploy(t *testing.T, project *deployProject, binary string, events []systrace.Event) {
	t.Helper()
	client, err := exec.LookPath("ssh")
	if err != nil {
		t.Fatalf("find the OpenSSH client: got error %v, want none", err)
	}
	var servers []string
	for _, server := range project.servers {
		family := "inet "
		if strings.Contains(server.Address, ":") {
			family = "inet6 "
		}
		servers = append(servers, family+net.JoinHostPort(server.Address, strconv.Itoa(server.Port)))
	}
	reached := false
	for _, event := range events {
		switch event.Kind {
		case systrace.Start:
			if event.Name != client {
				t.Errorf("program started: got %s, want only %s", event, client)
			}
		case systrace.Connect:
			if strings.HasPrefix(event.Name, "unix ") {
				continue
			}
			if event.Program == binary {
				t.Errorf("connection of starshift itself: got %s, want none outside the machine", event)
				continue
			}
			if slices.Contains(servers, event.Name) {
				reached = true
				continue
			}
			// A lookup of a name asks a name server, and the client may
			// test an address with the port 0.
			_, address, _ := strings.Cut(event.Name, " ")
			if at, err := netip.ParseAddrPort(address); err != nil || (at.Port() != 53 && at.Port() != 0) {
				t.Errorf("connection: got %s, want only the servers %q", event, servers)
			}
		}
	}
	if !reached {
		t.Errorf("connections: got none to %q, want the trace to show the sessions of the deployment", servers)
	}
}

// checkFolder checks that no file below a folder holds a text, and that
// what starshift created below the home folder is open to its owner alone.
func checkFolder(t *testing.T, folder, name, text string) {
	t.Helper()
	err := filepath.WalkDir(folder, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if strings.Contains(path, "/starshift/") && info.Mode().Perm()&0o077 != 0 {
			t.Errorf("mode of %s: got %v, want no right of the group and of others", path, info.Mode())
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		content, err := os.ReadFile(path) //nolint:gosec // A file below a folder of the test.
		if err == nil && bytes.Contains(content, []byte(text)) {
			t.Errorf("file %s: got the secret (%s) in it, want it in no file", path, name)
		}
		return err
	})
	if err != nil {
		t.Errorf("read the files below %s: got error %v, want none", folder, err)
	}
}

// checkSeparation checks the connections between the containers of two
// projects and of two environments of one project, each of which runs the
// service web, and that nothing is published.
func checkSeparation(ctx context.Context, t *testing.T, server *testserver.Server) {
	t.Helper()
	pairs := [][2]string{{"shop", "default"}, {"shop-live", "default"}, {"shop", "staging"}}
	address := map[[2]string]string{}
	container := map[[2]string]string{}
	for _, pair := range pairs {
		container[pair] = containerOf(ctx, t, server, pair[0], pair[1], "web")
		address[pair] = strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", container[pair]))
		process := strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", "{{.State.Pid}}", container[pair]))
		// A program in the network of the container listens on a port
		// that the configuration does not publish.
		server.Exec(ctx, t, "bash", "-c", `nsenter --target "$1" --net perl -MIO::Socket::INET -e '
my $s = IO::Socket::INET->new(LocalPort => shift, Listen => 9, ReuseAddr => 1) or die "listen: $!";
exit 0 if fork; close STDIN; close STDOUT; close STDERR; alarm 300; while (my $c = $s->accept) { close $c }' "$2"`, "_", process, servicePort)
		if published := strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", "{{json .HostConfig.PortBindings}}", container[pair])); published != "{}" && published != "null" {
			t.Errorf("published ports of web in %v: got %s, want none", pair, published)
		}
	}
	connect := func(to string) string {
		return "timeout 3 bash -c \"exec 3<>/dev/tcp/" + to + "/" + servicePort + "\""
	}
	for _, from := range pairs {
		for _, to := range pairs {
			if output, succeeded := inNetworkOf(ctx, t, server, container[from], connect(address[to])); succeeded != (from == to) {
				t.Errorf("connection from %v to the container of %v: got it %t, want %t\n%s", from, to, succeeded, from == to, output)
			}
		}
		// The name web is that of the own service, whatever other projects
		// run.
		output, _ := inNetworkOf(ctx, t, server, container[from], "getent ahostsv4 web")
		if first, _, _ := strings.Cut(output, " "); first != address[from] {
			t.Errorf("address of the name web in %v: got %q, want %s alone", from, output, address[from])
		}
	}
	// The port is closed on the addresses of the server itself.
	open := server.Exec(ctx, t, "bash", "-c", `for address in 127.0.0.1 $(hostname --all-ip-addresses); do
  case $address in *:*) continue ;; esac
  timeout 3 bash -c "exec 3<>/dev/tcp/$address/$1" 2>/dev/null && echo "$address"
done
true`, "_", servicePort)
	if strings.TrimSpace(open) != "" {
		t.Errorf("port %s of the server: got it open on %q, want it closed on every address", servicePort, strings.Fields(open))
	}
}
