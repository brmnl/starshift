//go:build hostsuite

package hostsuite

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// webHost is the host name of the route of the project, and releaseHeader
// the header with which its application names the version of its release.
const (
	webHost       = "shop.test"
	releaseHeader = "X-Switchtest-Release"
)

const (
	stateDir = "/var/lib/starshift"
	// preparedRights are the owner, the group and the mode of the state
	// directory, of its directory of the lock files and of its file
	// VERSION (STA-003).
	preparedRights = "root docker 2770\nroot docker 2770\nroot docker 660"
)

// recordScript prints what the server holds, for the log of the run. It
// changes nothing but the loaded modules of the kernel. A command that
// fails is reported with its status and does not end the script.
const recordScript = `exec 2>&1 </dev/null
show() {
  printf -- '--> %s\n' "$*"
  timeout 60 "$@" || printf '(exit status %s)\n' "$?"
}
show cat /etc/os-release
show uname -a
show systemctl --version
show bash --version
show sync --version
show mv --version
show sudo -V
show sshd -V
show sshd -T
show ls -l /etc/ssh/sshd_config.d
show ss -l -t -n -p
show systemctl cat ssh.socket
show aa-status
show ufw status verbose
show nft list ruleset
show sysctl net.ipv4.ip_forward net.ipv6.conf.all.forwarding net.ipv4.tcp_migrate_req
show modprobe sch_netem
show grep -w sch_netem /proc/modules
show bash -c 'test -c /dev/kvm && exec 3<>/dev/kvm && echo "root opens the device /dev/kvm"'
show bash -c 'command -v qemu-system-x86_64 qemu-system-aarch64 qemu-img'
show df -h -T / /var/lib
show dpkg-query -W -f '${Package} ${Version} ${db:Status-Status}\n' 'docker*' 'containerd*' runc ufw apparmor openssh-server
exit 0
`

// failureScript prints the logs of the services after a failure.
const failureScript = `exec 2>&1 </dev/null
journalctl --no-pager --lines 120 --unit docker.service
journalctl --no-pager --lines 60 --unit ssh.service --unit ssh.socket
docker container ls --all
exit 0
`

// The host suite. Its stages run in this order on one server, and each
// needs the result of the one before it: a stage that fails ends the run.
//
// The server holds no Docker Engine and no state directory at first.
// server check finds it not ready, server setup prints the script of the
// steps, an account that sudo does not let become root changes nothing,
// and server setup --apply, run by an account that may become root without
// a password, installs the engine from the repository of Docker. After that
// the server is ready and inside Tier 1: systemd starts the engine when the
// server boots, the engine uses the systemd driver of the control groups,
// and AppArmor is active (cases DST-019-5, HST-043-2, HST-048-3, HST-048-8 and, for
// the account without a rule, HST-048-18). Two versions are then deployed
// through the ingress, whose containers AppArmor confines. The Docker
// service is restarted (DST-019-6, and the cases that outage names). At the
// end a network file system takes the place of the state directory (STA-002-2).
//
// Spec: DST-019, HST-043, HST-044, HST-045, HST-046, HST-047, HST-048, STA-002, STA-003
// Spec: SVC-025, SVC-028, SVC-029, DAT-007, SCT-021, SCT-025
// Spec: HST-049, NET-032, NET-033, ING-005, ING-010
func TestHostSuite(t *testing.T) {
	where, err := readSettings(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	s := newServer(ctx, t, where)
	t.Cleanup(func() {
		if t.Failed() {
			stdout, stderr, err := s.try(context.Background(), commandTimeout, "bash", "-c", failureScript)
			t.Logf("logs of the server (error %v):\n%s%s", err, stdout, stderr)
		}
	})
	shop := newProject(t, s, administrator)
	proceed(t, t.Run("record", func(t *testing.T) {
		t.Logf("image of the runner: %s %s", os.Getenv("ImageOS"), os.Getenv("ImageVersion"))
		if directory := os.Getenv("XDG_RUNTIME_DIR"); directory != "" {
			info, err := os.Stat(directory) //nolint:gosec // The folder is the one of the session of the step, which is only looked at.
			t.Logf("XDG_RUNTIME_DIR of the step: %s, error %v", directory, err)
			if err == nil {
				t.Logf("its mode: %s", info.Mode())
			}
		}
		t.Log(s.script(ctx, t, recordScript))
	}))

	proceed(t, t.Run("fresh_server", func(t *testing.T) {
		for _, path := range []string{"/usr/bin/docker", "/usr/bin/dockerd", "/usr/bin/containerd", "/var/run/docker.sock", "/var/lib/docker", "/etc/docker", stateDir} {
			if s.present(ctx, t, path) {
				t.Errorf("%s on the server: got it present, want a server without Docker Engine and without a state directory", path)
			}
		}
	}))

	proceed(t, t.Run("check_without_engine", func(t *testing.T) {
		shop.trust(ctx, t)
		stdout, _ := shop.starshift(ctx, t, 7, "server", "check")
		wantItems(t, stdout, map[string]string{
			"platform.os": "pass", "platform.architecture": "pass", "platform.tools": "pass", "ssh.sessions": "pass", "docker.engine": "fail",
			// The items that depend on the engine are skipped (HST-043-2).
			"docker.security": "skipped", "docker.start_at_boot": "skipped", "state.directory": "skipped",
		})
	}))

	proceed(t, t.Run("setup_prints_the_script", func(t *testing.T) {
		stdout, _ := shop.starshift(ctx, t, 7, "server", "setup", "--grant-docker-access")
		// Step 1 is left out where its two packages are installed (HST-047).
		for step := 2; step <= 7; step++ {
			if want := fmt.Sprintf("step_%d() {", step); !strings.Contains(stdout, want) {
				t.Errorf("script: got no %q, want the steps 2 to 7 for a fresh server", want)
			}
		}
		if s.present(ctx, t, stateDir) || s.present(ctx, t, "/usr/bin/docker") {
			t.Errorf("server after the printed script: got a state directory or an engine, want nothing changed")
		}
	}))

	proceed(t, t.Run("apply_by_an_account_without_rights", func(t *testing.T) {
		guest := newProject(t, s, visitor)
		guest.trust(ctx, t)
		_, stderr := guest.starshift(ctx, t, 4, "server", "setup", "--apply", "--yes")
		if want := "(setup.root_unavailable)"; !strings.Contains(stderr, want) {
			t.Errorf("standard error: got no %q, want the refusal for an account that cannot become root", want)
		}
		if s.present(ctx, t, stateDir) || s.present(ctx, t, "/usr/bin/docker") || s.present(ctx, t, "/etc/apt/keyrings/docker.asc") {
			t.Errorf("server after the refusal: got a state directory, an engine or the key of its packages, want nothing changed")
		}
	}))

	// Case HST-049-2: the front end is active before the engine exists.
	var fresh firewall
	proceed(t, t.Run("firewall_front_end", func(t *testing.T) {
		t.Logf("front end of the firewall:\n%s", s.script(ctx, t, enableFrontEnd))
		fresh = s.firewall(ctx, t)
	}))

	proceed(t, t.Run("apply_installs_the_engine", func(t *testing.T) {
		shop.starshift(ctx, t, 0, "server", "setup", "--apply", "--yes", "--grant-docker-access")
		for _, unit := range []string{"docker.service", "containerd.service"} {
			if got := s.root(ctx, t, "systemctl", "is-active", unit); got != "active" {
				t.Errorf("%s: got %q, want it active", unit, got)
			}
			if got := s.root(ctx, t, "systemctl", "is-enabled", unit); got != "enabled" {
				t.Errorf("%s: got %q, want it enabled for the start of the server", unit, got)
			}
		}
		if got := s.root(ctx, t, "stat", "-c", "%U %G %a", "--", stateDir, stateDir+"/locks", stateDir+"/VERSION"); got != preparedRights {
			t.Errorf("rights of the state directory, its lock files and its file VERSION: got %q, want %q", got, preparedRights)
		}
		if groups := strings.Fields(s.root(ctx, t, "id", "-nG", administrator)); !strings.Contains(" "+strings.Join(groups, " ")+" ", " docker ") {
			t.Errorf("groups of %s: got %v, want the group of the Docker socket among them", administrator, groups)
		}
		t.Logf("engine: %s", s.root(ctx, t, "docker", "version"))
		s.wantKept(ctx, t, fresh)
	}))

	var checked string
	proceed(t, t.Run("check_of_the_prepared_server", func(t *testing.T) {
		stdout, _ := shop.starshift(ctx, t, 0, "server", "check")
		wantItems(t, stdout, map[string]string{
			"platform.os": "pass", "docker.engine": "pass", "docker.version": "pass", "docker.cgroup": "pass",
			"docker.start_at_boot": "pass", "docker.package": "pass", "state.directory": "pass",
		})
		checked = stdout
		again, _ := shop.starshift(ctx, t, 0, "server", "setup", "--apply", "--yes")
		if want := "nothing needs to change"; !strings.Contains(again, want) {
			t.Errorf("a second server setup --apply: got %q, want %q", again, want)
		}
	}))

	// The engine of the repository names AppArmor among its security options.
	// No later stage needs the item, so a failure here hides none of them.
	t.Run("security_item_of_the_prepared_server", func(t *testing.T) {
		t.Logf("security options of the engine: %s", s.root(ctx, t, "docker", "info", "--format", "{{json .SecurityOptions}}"))
		wantItems(t, checked, map[string]string{"docker.security": "pass"})
		if _, details := item(checked, "docker.security"); !strings.Contains(details, "AppArmor active") {
			t.Errorf("item docker.security: got %q, want the statement that AppArmor is active", details)
		}
	})

	proceed(t, t.Run("deployment_through_the_ingress", func(t *testing.T) {
		t.Logf("interface closed for new connections to containers: %s", s.script(ctx, t, confineUplink, "add"))
		s.startRegistry(ctx, t)
		s.publishApplication(ctx, t)
		shop.configure(t, s.publish(ctx, t, localIngress, "starshift-ingress", "line-1"))
		// Case NET-033-1: the rules are read before the first deployment,
		// which creates the networks and the ingress, and after it.
		before := s.firewall(ctx, t)
		for _, version := range []string{"v1", "v2"} {
			shop.starshift(ctx, t, 0, "deploy", "--version", version, "--yes")
			if status, release, err := s.request(ctx); err != nil || status != http.StatusOK || release != version {
				t.Errorf("request for %s: got the status %d, the release %q and error %v, want 200 from the version %s", webHost, status, release, err, version)
			}
		}
		shop.withoutDrift(ctx, t)
		s.wantKept(ctx, t, before)
	}))

	proceed(t, t.Run("ingress_on_every_address_behind_a_firewall", func(t *testing.T) { publicIngress(ctx, t, s) }))

	// AppArmor confines the containers that starshift creates: each has the
	// default profile of Docker, and the kernel enforces it for the process.
	proceed(t, t.Run("apparmor", func(t *testing.T) {
		const confinement = `set -eu
for id in $(docker container ls --quiet --filter label=dev.starshift.project=shop; docker container ls --quiet --filter name=^starshift-ingress$); do
  docker container inspect --format '{{.Name}} {{.AppArmorProfile}}' -- "$id"
  cat -- "/proc/$(docker container inspect --format '{{.State.Pid}}' -- "$id")/attr/current"
done
`
		got := s.script(ctx, t, confinement)
		t.Logf("confinement of the containers:\n%s", got)
		lines := strings.Split(got, "\n")
		if len(lines) != 4 {
			t.Fatalf("containers: got %q, want the ingress and one container of web, two lines for each", lines)
		}
		for index := 0; index < len(lines); index += 2 {
			if !strings.HasSuffix(lines[index], " docker-default") || strings.TrimSpace(lines[index+1]) != "docker-default (enforce)" {
				t.Errorf("container: got %q and %q, want the profile docker-default, enforced", lines[index], lines[index+1])
			}
		}
	}))

	proceed(t, t.Run("outage", func(t *testing.T) {
		outage(ctx, t, s, shop)
		s.wantKept(ctx, t, fresh)
		s.script(ctx, t, confineUplink, "check")
	}))

	proceed(t, t.Run("firewall_backend_nftables", func(t *testing.T) { otherBackend(ctx, t, s, shop) }))

	proceed(t, t.Run("state_directory_on_a_network_file_system", func(t *testing.T) { networkFileSystem(ctx, t, s, shop) }))
}

// proceed ends the run after a stage that failed.
func proceed(t *testing.T, passed bool) {
	t.Helper()
	if !passed {
		t.Fatal("the stages after the one that failed need its result: the run ends")
	}
}

// wantItems checks the results of items of the text of "server check".
func wantItems(t *testing.T, text string, want map[string]string) {
	t.Helper()
	for id, result := range want {
		if got, details := item(text, id); got != result {
			t.Errorf("item %s: got the result %q, want %q\n%s", id, got, result, details)
		}
	}
}

// line returns the first line of a text that begins with start.
func line(text, start string) string {
	for found := range strings.Lines(text) {
		if strings.HasPrefix(found, start) {
			return found
		}
	}
	return ""
}

// withoutDrift checks that status shows the service web of the project shop
// running and without drift. This version does not read the state of the
// ingress: status names it unknown and ends with exit class 5, and no other
// error than status.unobserved is accepted.
func (p *project) withoutDrift(ctx context.Context, t *testing.T) {
	t.Helper()
	stdout, stderr := p.starshift(ctx, t, 5, "status")
	if strings.Count(stderr, "Error: ") != strings.Count(stderr, "(status.unobserved)") {
		t.Errorf("status: got %q, want no error but status.unobserved", stderr)
	}
	if row := strings.Fields(line(stdout, "web1    web ")); len(row) != 9 || row[3] != "running" || row[8] != "none" {
		t.Errorf("status of web: got %v, want it running and without drift", row)
	}
}

// request sends one request for the host name of the route to the ingress
// and returns the status and the version that the application named.
func (s *server) request(ctx context.Context) (status int, release string, err error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.web()+"/", nil)
	if err != nil {
		return 0, "", err
	}
	request.Host = webHost
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	response, err := client.Do(request)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = response.Body.Close() }()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		return response.StatusCode, "", err
	}
	return response.StatusCode, response.Header.Get(releaseHeader), nil
}

// The folder that the server exports to itself.
const exported = "/srv/host-suite-nfs"

// loadNetworkFileSystem loads the modules of a network file system server
// and of its client, and prints why where the kernel does not.
const loadNetworkFileSystem = `if modprobe nfsd && modprobe nfs; then echo loaded; else echo "not loaded"; fi 2>&1
grep -w -e nfsd -e nfs4 /proc/filesystems || :
`

// mountNetworkFileSystem exports a copy of the state directory to the
// loopback address of the server and mounts it in the place of the state
// directory, which stays below the mount as it is. The copy has the same
// content and access rights, so that only the file system differs.
const mountNetworkFileSystem = `set -eu
export DEBIAN_FRONTEND=noninteractive
apt-get -o DPkg::Lock::Timeout=60 update >/dev/null
apt-get -o DPkg::Lock::Timeout=60 install --yes --no-install-recommends nfs-kernel-server
install -d -m 0755 -- /etc/exports.d
cp -a -- "$2" "$1"
printf '%s 127.0.0.1(rw,sync,no_subtree_check,no_root_squash)\n' "$1" > /etc/exports.d/host-suite.exports
systemctl restart nfs-server.service
exportfs -ra
exportfs -v
mount -t nfs4 -- "127.0.0.1:$1" "$2"
stat -f -c 'file system of the state directory: %T' -- "$2"
`

// listFiles prints every file of a folder with its rights, its size and
// the time of its last change.
const listFiles = `find "$1" -printf '%p %M %U %G %s %T@\n' | sort`

// networkFileSystem is the trial of a real network file system. Where the
// kernel does not load the modules, it reports that and is skipped.
func networkFileSystem(ctx context.Context, t *testing.T, s *server, shop *project) {
	t.Helper()
	loaded := s.script(ctx, t, loadNetworkFileSystem)
	t.Logf("modules of the network file system:\n%s", loaded)
	if !strings.HasPrefix(loaded, "loaded") {
		t.Skip("NOT TESTED: the kernel of the server does not load the modules of a network file system")
	}
	t.Cleanup(func() { //nolint:contextcheck // The mount is removed when the test has ended, with a time limit of its own.
		if stdout, stderr, err := s.try(context.Background(), commandTimeout, "bash", "-c", `if mountpoint -q -- "$1"; then umount -- "$1"; fi`, "bash", stateDir); err != nil {
			t.Errorf("unmount the network file system: %v\n%s%s", err, stdout, stderr)
		}
	})
	stdout, stderr, err := s.try(ctx, loadTimeout, "bash", "-c", mountNetworkFileSystem, "bash", exported, stateDir)
	t.Logf("network file system:\n%s%s", stdout, stderr)
	if err != nil {
		t.Fatalf("mount a network file system: got error %v, want none", err)
	}

	files := func() string { return s.root(ctx, t, "bash", "-c", listFiles, "bash", exported) }
	before := files()

	// Case STA-002-2.
	const named = "lies on the file system nfs4, which is no local file system"
	checked, _ := shop.starshift(ctx, t, 7, "server", "check")
	wantItems(t, checked, map[string]string{"state.directory": "fail"})
	if _, details := item(checked, "state.directory"); !strings.Contains(details, named) {
		t.Errorf("item state.directory: got %q, want it to contain %q", details, named)
	}
	if _, refused := shop.starshift(ctx, t, 4, "deploy", "--version", "v1", "--yes"); !strings.Contains(refused, named) {
		t.Errorf("standard error of deploy: got no %q, want the refusal to name the file system", named)
	}
	_, refused := shop.starshift(ctx, t, 1, "server", "setup", "--apply", "--yes")
	if want := "refused: step 6"; !strings.Contains(refused, want) {
		t.Errorf("standard error of server setup --apply: got no %q, want the refusal of the setup script", want)
	}
	if after := files(); after != before {
		t.Errorf("files on the network file system: got\n%s\nwant them unchanged\n%s", after, before)
	}
	if status, release, err := s.request(ctx); err != nil || status != http.StatusOK || release != "v2" {
		t.Errorf("request after the refused deployment: got the status %d, the release %q and error %v, want 200 from the version v2", status, release, err)
	}
}
