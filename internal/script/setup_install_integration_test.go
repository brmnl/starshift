//go:build integration

package script

import (
	"context"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/state"
)

// The tests of this file run the complete script against the package
// sources of the distribution and of Docker, as an administrator does on
// a fresh server. They download packages from the mirrors of the
// distribution and from download.docker.com.

// upgradesRefused is the start of the refusal of the preview.
const upgradesRefused = "the installation would change installed packages, which this script never requests."

// dockerPackages are the packages that step 4 names.
func dockerPackages() []string { return []string{"docker-ce", "docker-ce-cli", "containerd.io"} }

// planned returns the packages that the script announced before its
// installations, as "name=version" in ascending order.
func planned(output string) []string {
	var packages []string
	for line := range strings.SplitSeq(output, "\n") {
		if _, list, ok := strings.Cut(line, ": installing: "); ok && strings.HasPrefix(line, "step ") {
			packages = append(packages, strings.Fields(list)...)
		}
	}
	sort.Strings(packages)
	return packages
}

// upToDate brings the installed packages of the container to the versions
// of its package sources, as the administrator of a server does. The
// script never upgrades a package, so an image whose packages are older
// than those of the mirrors is refused by the preview until then.
func (c *setupContainer) upToDate(ctx context.Context) {
	c.t.Helper()
	options := execOptions{env: []string{"DEBIAN_FRONTEND=noninteractive"}, timeout: setupInstallTimeout}
	for _, args := range [][]string{{"update"}, {"--yes", "--with-new-pkgs", "upgrade"}} {
		if out := c.exec(ctx, options, "apt-get", args...); out.status != 0 {
			c.t.Fatalf("apt-get %s: got %s, want status 0", strings.Join(args, " "), out)
		}
	}
}

// engineVersion returns the version of the installed engine, read from
// its program without an engine that runs.
func (c *setupContainer) engineVersion(ctx context.Context) string {
	c.t.Helper()
	output := c.run(ctx, "dockerd", "--version")
	match := regexp.MustCompile(`^Docker version ([0-9]+\.[0-9]+\.[0-9]+),`).FindStringSubmatch(output)
	if match == nil {
		c.t.Fatalf("dockerd --version: got %q, want a version", output)
	}
	return match[1]
}

// processes returns the names of the processes of the container.
func (c *setupContainer) processes(ctx context.Context) string {
	c.t.Helper()
	return c.sh(ctx, `cat /proc/[0-9]*/comm 2>/dev/null || :`)
}

// architecture returns the architecture of the packages of this machine,
// which is that of its containers.
func architecture(t *testing.T) string {
	t.Helper()
	switch runtime.GOARCH {
	case "amd64", "arm64":
		return runtime.GOARCH
	}
	t.Fatalf("architecture: got %s, want amd64 or arm64", runtime.GOARCH)
	return ""
}

// The complete script on a fresh server of every distribution of Tier 1.
//
// Spec: HST-047, HST-049, SEC-025, STA-003
func TestSetupIntegration_FreshServer(t *testing.T) {
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			ctx := setupWithin(t, 45*time.Minute)
			c := startSetupContainer(ctx, t, image)
			t.Logf("%s: %s", image.name, c.aptVersion(ctx))
			// The account of step 5 exists on a server before the script runs.
			c.run(ctx, "useradd", "--", "deploy")
			script := SetupScript(AllSetupSteps())

			before := c.packages(ctx)
			history := c.history(ctx)
			etc := c.etcFiles(ctx)
			temporary := c.entries(ctx, "/tmp")
			home := c.entries(ctx, "/root")
			out := c.setup(ctx, script, asSavedFile, nil, "deploy")

			// An image whose packages are older than those of the mirrors: the
			// preview refuses, and nothing was installed (HST-047, case 5).
			if out.status == SetupStatusRefused {
				refusal := lineWith(out.stderr, "refused: step 1: ")
				t.Logf("%s, image as published: %s", image.name, refusal)
				if !strings.Contains(refusal, upgradesRefused+" To upgrade: ") || strings.Contains(refusal, "To upgrade: none") {
					t.Fatalf("script on the image as published: got %s, want it complete or the refusal of an upgrade in step 1", out)
				}
				if added, changed := packageChanges(before, c.packages(ctx)); len(added)+len(changed) != 0 || len(c.commandsSince(ctx, history)) != 0 {
					t.Errorf("packages after the refusal: got %v added and %v changed, want none", added, changed)
				}
				if c.exists(ctx, "/etc/apt/keyrings/docker.asc") || c.exists(ctx, "/etc/apt/sources.list.d/docker.sources") {
					t.Errorf("after the refusal in step 1: got the key or the source of a later step, want neither")
				}
				c.upToDate(ctx)
				before = c.packages(ctx)
				history = c.history(ctx)
				etc = c.etcFiles(ctx)
				out = c.setup(ctx, script, asSavedFile, nil, "deploy")
			} else {
				t.Logf("%s, image as published: the installation needs no upgrade of an installed package", image.name)
			}

			// No init system runs in a container, so the packages start no
			// service and no engine answers: the script installs everything,
			// reports the engine at step 4 and stops there.
			t.Run("installation", func(t *testing.T) {
				if want := "failed: step 4: Docker Engine does not answer on /var/run/docker.sock."; out.status != SetupStatusFailed || !strings.HasPrefix(lineWith(out.stderr, "failed:"), want) {
					t.Fatalf("script: got %s, want status %d and the line %q", out, SetupStatusFailed, want)
				}
				after := c.packages(ctx)
				added, changed := packageChanges(before, after)
				if len(changed) != 0 {
					t.Errorf("installed packages: got %v, want none removed and none with another version", changed)
				}
				if want := planned(out.stdout); !slices.Equal(added, want) || len(added) == 0 {
					t.Errorf("added packages: got %v, want those of the simulations, %v", added, want)
				}
				// Every command that changed a package carries the options of
				// the enforcement and names each package with its version.
				commands := c.commandsSince(ctx, history)
				if len(commands) != 2 {
					t.Errorf("commands of the package manager: got %q, want one for step 1 and one for step 4", commands)
				}
				for _, command := range commands {
					arguments, ok := strings.CutPrefix(command, "apt-get -o DPkg::Lock::Timeout=60 --no-install-recommends --no-remove --trivial-only install -- ")
					if !ok {
						t.Errorf("command of the package manager: got %q, want the options of the enforcement", command)
					}
					for _, argument := range strings.Fields(arguments) {
						if name, version, ok := strings.Cut(argument, "="); !ok || after[name] != version {
							t.Errorf("argument %q of the package manager: got the installed version %q, want the named one", argument, after[name])
						}
					}
				}

				// The packages of Docker, in the newest version of the
				// repository, without a hold and without a pin.
				engine := c.engineVersion(ctx)
				for _, name := range dockerPackages() {
					installed := after[name]
					newest := strings.TrimSpace(c.sh(ctx, `apt-cache madison -- "$1" | head -n 1 | cut -d '|' -f 2`, name))
					if installed == "" || installed != newest {
						t.Errorf("package %s: got the version %q, want the newest of the repository, %q", name, installed, newest)
					}
					t.Logf("%s: %s %s", image.name, name, installed)
				}
				if !regexp.MustCompile(`^(29\.(8\.([2-9]|[1-9][0-9])|(9|[1-9][0-9])\.[0-9]+)|[3-9][0-9]\.[0-9]+\.[0-9]+)$`).MatchString(engine) {
					t.Errorf("installed engine: got the version %s, want 29.8.2 or later", engine)
				}
				t.Logf("%s: the installed engine has the version %s", image.name, engine)
				if held := c.run(ctx, "apt-mark", "showhold"); strings.TrimSpace(held) != "" {
					t.Errorf("held packages: got %q, want none", held)
				}

				// No package that the packages of Docker only recommend.
				recommended := c.run(ctx, "dpkg-query", "-W", "-f", "${Recommends}, ", "docker-ce", "docker-ce-cli", "containerd.io")
				var left []string
				for _, alternatives := range strings.Split(recommended, ",") {
					for _, entry := range strings.Split(alternatives, "|") {
						name, _, _ := strings.Cut(strings.TrimSpace(entry), " ")
						if name == "" || before[name] != "" || slices.ContainsFunc(planned(out.stdout), func(p string) bool { return strings.HasPrefix(p, name+"=") }) {
							continue
						}
						left = append(left, name)
						if after[name] != "" {
							t.Errorf("recommended package %s: got it installed, want it left out", name)
						}
					}
				}
				if len(left) == 0 {
					t.Errorf("recommended packages: got none that was left out, want the packages of Docker to recommend some")
				}
				t.Logf("%s: recommended and not installed: %v", image.name, left)
				for _, name := range []string{"gpg", "gnupg", "gpgv"} {
					if after[name] != "" && before[name] == "" {
						t.Errorf("package %s: got it installed, want no package for display", name)
					}
				}

				// The key and the package source.
				if !strings.Contains(out.stdout, "step 2: gpg is not installed: the fingerprint of the key was not checked\nstep 2: the expected fingerprint is "+DockerKeyFingerprint+"\n") {
					t.Errorf("step 2 without gpg: got %q, want the statement that the fingerprint was not checked and the expected fingerprint", out.stdout)
				}
				if got := c.rights(ctx, "/etc/apt/keyrings/docker.asc"); got != "root root 644 regular file" {
					t.Errorf("key: got %q, want a file of root with the mode 644", got)
				}
				if key := c.read(ctx, "/etc/apt/keyrings/docker.asc"); !strings.HasPrefix(key, "-----BEGIN PGP PUBLIC KEY BLOCK-----\n") {
					t.Errorf("key: got a file that begins with %.40q, want a public key in text form", key)
				}
				t.Logf("%s: SHA-256 of the stored key: %s", image.name, strings.Fields(c.run(ctx, "sha256sum", "--", "/etc/apt/keyrings/docker.asc"))[0])
				wantSource := "Types: deb\nURIs: https://download.docker.com/linux/" + image.id + "\nSuites: " + image.codename +
					"\nComponents: stable\nArchitectures: " + architecture(t) + "\nSigned-By: /etc/apt/keyrings/docker.asc\n"
				if got := c.read(ctx, "/etc/apt/sources.list.d/docker.sources"); got != wantSource {
					t.Errorf("package source: got %q, want %q", got, wantSource)
				}
				if got := c.rights(ctx, "/etc/apt/sources.list.d/docker.sources"); got != "root root 644 regular file" {
					t.Errorf("package source: got %q, want a file of root with the mode 644", got)
				}

				// What the script never does (HST-049), and what a later step
				// would have done.
				for _, path := range []string{"/etc/docker/daemon.json", "/etc/systemd/system/docker.service.d", "/etc/apt/preferences", "/root/.docker", "/root/.gnupg", state.Dir} {
					if c.exists(ctx, path) {
						t.Errorf("%s: got it, want the script not to create it", path)
					}
				}
				if groups := c.run(ctx, "id", "-n", "-G", "--", "deploy"); strings.Contains(" "+strings.TrimSpace(groups)+" ", " docker ") {
					t.Errorf("groups of the account: got %q, want no membership before step 5 ran", groups)
				}
				if got := c.entries(ctx, "/tmp"); !slices.Equal(got, temporary) {
					t.Errorf("temporary files: got %v, want none left besides %v", got, temporary)
				}
				// Below /etc the script wrote the key and the package source.
				// Everything else that changed there was written by the package
				// manager for the packages; nothing of it is a setting that the
				// script never changes.
				written := fileChanges(etc, c.etcFiles(ctx))
				for _, want := range []string{"/etc/apt/keyrings/docker.asc", "/etc/apt/sources.list.d/docker.sources"} {
					if !slices.Contains(written, want) {
						t.Errorf("files below /etc: got no change of %s, want it written", want)
					}
				}
				areas := map[string]bool{}
				for _, path := range written {
					for _, protected := range []string{
						"/etc/passwd", "/etc/shadow", "/etc/sudoers", "/etc/ssh/", "/etc/sysctl", "/etc/security/", "/etc/pam.d/",
						"/etc/fstab", "/etc/hosts", "/etc/resolv.conf", "/etc/localtime", "/etc/timezone", "/etc/docker/",
						"/etc/apt/preferences", "/etc/apt/apt.conf", "/etc/apt/trusted", "/etc/apt/sources.list",
					} {
						if strings.HasPrefix(path, protected) && path != "/etc/apt/sources.list.d/docker.sources" {
							t.Errorf("%s: got it changed, want the script and the packages to leave it as it was", path)
						}
					}
					area, _, _ := strings.Cut(strings.TrimPrefix(path, "/etc/"), "/")
					areas[area] = true
				}
				var names []string
				for area := range areas {
					names = append(names, area)
				}
				sort.Strings(names)
				t.Logf("%s: %d files changed below /etc, in: %s", image.name, len(written), strings.Join(names, " "))
				if got := c.entries(ctx, "/root"); !slices.Equal(got, home) {
					t.Errorf("home directory of root: got %v, want %v", got, home)
				}
				if running := c.processes(ctx); strings.Contains(running, "dockerd") || strings.Contains(running, "containerd") {
					t.Errorf("processes: got %q, want no engine started by the script", running)
				}
			})
			if t.Failed() {
				return
			}

			// With a stand-in for an engine that answers, the remaining steps
			// run. The script arrives on the standard input of the shell of
			// Shell, as "server setup --apply" sends it, and the account is the
			// one that invoked sudo.
			t.Run("remaining_steps_with_a_stand-in_engine", func(t *testing.T) {
				packages := c.packages(ctx)
				c.standInSocketFor(ctx, "docker")
				c.standInEngine(ctx, c.soundEngine(ctx, c.engineVersion(ctx)))
				out := c.setup(ctx, script, asInput, []string{"SUDO_USER=deploy"})
				if out.status != 0 || !strings.HasSuffix(out.stdout, "done: every step of this script is complete\n") {
					t.Fatalf("script: got %s, want status 0 and the last line of a complete script", out)
				}
				for _, want := range []string{
					"step 1: present: ", "step 2: present: ", "step 3: present: ", "step 4: present: ",
					"step 4: the engine " + standInID + " answers with the version " + c.engineVersion(ctx) + "\n",
					`step 5: added the account "deploy" to the group "docker".`,
					"step 6: created /var/lib/starshift\n", "step 6: created /var/lib/starshift/locks\n",
					"step 7: wrote /var/lib/starshift/VERSION for the engine " + standInID + "\n",
				} {
					if !strings.Contains(out.stdout, want) {
						t.Errorf("output: got %q, want %q in it", out.stdout, want)
					}
				}
				if added, changed := packageChanges(packages, c.packages(ctx)); len(added)+len(changed) != 0 {
					t.Errorf("packages: got %v added and %v changed, want none", added, changed)
				}
				c.prepared(ctx, standInID, "deploy")
			})
			if t.Failed() {
				return
			}

			// A further run changes nothing and reports each step as present.
			t.Run("second_run", func(t *testing.T) {
				packages := c.packages(ctx)
				history := c.history(ctx)
				etc := c.etcFiles(ctx)
				directory := c.sh(ctx, `find "$1" -exec stat -c '%n %U %G %a %i %Y %s' -- {} +`, state.Dir)

				out := c.setup(ctx, script, asSavedFile, nil, "deploy")
				if out.status != 0 || out.stderr != "" {
					t.Fatalf("script: got %s, want status 0 and nothing on standard error", out)
				}
				for step := SetupTools; step <= SetupVersion; step++ {
					if want := "step " + strconv.Itoa(int(step)) + ": present: "; !strings.Contains(out.stdout, want) {
						t.Errorf("output: got %q, want step %d reported as present", out.stdout, step)
					}
				}
				if added, changed := packageChanges(packages, c.packages(ctx)); len(added)+len(changed) != 0 || len(c.commandsSince(ctx, history)) != 0 {
					t.Errorf("packages: got %v added and %v changed, want none", added, changed)
				}
				if changed := fileChanges(etc, c.etcFiles(ctx)); len(changed) != 0 {
					t.Errorf("files below /etc: got %v changed, want none", changed)
				}
				if got := c.sh(ctx, `find "$1" -exec stat -c '%n %U %G %a %i %Y %s' -- {} +`, state.Dir); got != directory {
					t.Errorf("state directory: got %q, want it unchanged, %q", got, directory)
				}
				if got := c.entries(ctx, "/tmp"); len(got) != 0 {
					t.Errorf("temporary files: got %v, want none left", got)
				}
			})
		})
	}
}

// A server with the package "containerd" of the distribution, which
// conflicts with the packages of Docker (HST-047, case 6): step 4 previews
// the removal and refuses before anything of it is installed, and the
// package of the distribution stays.
//
// Spec: HST-047, HST-049
func TestSetupIntegration_ConflictingPackage(t *testing.T) {
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			ctx := setupWithin(t, 45*time.Minute)
			c := startSetupContainer(ctx, t, image)
			c.upToDate(ctx)
			if out := c.exec(ctx, execOptions{env: []string{"DEBIAN_FRONTEND=noninteractive"}, timeout: setupInstallTimeout},
				"apt-get", "--yes", "--no-install-recommends", "install", "containerd"); out.status != 0 {
				t.Fatalf("install containerd of the distribution: got %s, want status 0", out)
			}
			before := c.packages(ctx)
			history := c.history(ctx)

			out := c.setup(ctx, SetupScript(AllSetupSteps()), asSavedFile, nil, "nobody")
			refusal := lineWith(out.stderr, "refused: step 4: ")
			t.Logf("%s: containerd %s of the distribution: %s", image.name, before["containerd"], refusal)
			list, found := strings.CutPrefix(refusal, "refused: step 4: "+upgradesRefused+" To upgrade: none. To remove: ")
			list, ended := strings.CutSuffix(list, ". Nothing was installed")
			if out.status != SetupStatusRefused || !found || !ended || !slices.Contains(strings.Fields(list), "containerd") {
				t.Fatalf("script: got %s, want status %d and the refusal of step 4 with containerd among the packages to remove", out, SetupStatusRefused)
			}

			after := c.packages(ctx)
			added, changed := packageChanges(before, after)
			if len(changed) != 0 || after["containerd"] != before["containerd"] {
				t.Errorf("installed packages: got %v, want none removed and none with another version", changed)
			}
			for _, name := range dockerPackages() {
				if after[name] != "" {
					t.Errorf("package %s: got it installed in the version %s, want nothing of step 4 installed", name, after[name])
				}
			}
			// Step 4 changed nothing: what was added is what step 1 named.
			if want := planned(out.stdout); !slices.Equal(added, want) || len(c.commandsSince(ctx, history)) != 1 {
				t.Errorf("added packages: got %v, want those that step 1 announced, %v, by one command", added, want)
			}
			if !c.exists(ctx, "/etc/apt/keyrings/docker.asc") || !c.exists(ctx, "/etc/apt/sources.list.d/docker.sources") {
				t.Errorf("results of the steps 2 and 3: got none, want them to remain")
			}
			if c.exists(ctx, state.Dir) {
				t.Errorf("state directory: got it, want no later step after the refusal")
			}
		})
	}
}

// startEngineText starts the engine that the packages installed, as the
// init system of a server does. Control groups version 2: the engine
// creates the groups of its containers below the root group of the
// container, which must hold no process and delegate its controllers, so
// every process moves to a group of its own first.
const startEngineText = `set -eu
[ -f /sys/fs/cgroup/cgroup.controllers ] || { echo 'control groups version 2 are needed' >&2; exit 1; }
mkdir -p /sys/fs/cgroup/init
for process in $(cat /sys/fs/cgroup/cgroup.procs); do
	echo "$process" >/sys/fs/cgroup/init/cgroup.procs 2>/dev/null || :
done
for controller in $(cat /sys/fs/cgroup/cgroup.controllers); do
	echo "+$controller" >/sys/fs/cgroup/cgroup.subtree_control
done
exec dockerd >` + setupTestDir + `/engine.log 2>&1
`

// The complete script with a real engine. An engine inside a container
// needs a privileged container, with a control group namespace and a
// volume for its data: no other test of the script is privileged. What
// only an engine that runs can show is shown here: that the script reads
// the facts of a real engine, accepts the engine that it installed, and
// completes the state directory for its identity. The test starts the
// engine in the place of the init system, which a container lacks.
//
// Spec: HST-047, STA-003
func TestSetupIntegration_RealEngine(t *testing.T) {
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			ctx := setupWithin(t, 45*time.Minute)
			c := startSetupContainer(ctx, t, image, "--privileged", "--cgroupns", "private", "--mount", "type=volume,dst=/var/lib/docker")
			c.run(ctx, "useradd", "--", "deploy")
			// The refusal of an upgrade on an image as published is the subject
			// of TestSetupIntegration_FreshServer.
			c.upToDate(ctx)
			script := SetupScript(AllSetupSteps())

			out := c.setup(ctx, script, asSavedFile, nil, "deploy")
			if want := "failed: step 4: Docker Engine does not answer on /var/run/docker.sock."; out.status != SetupStatusFailed || !strings.HasPrefix(lineWith(out.stderr, "failed:"), want) {
				t.Fatalf("script before the engine runs: got %s, want status %d and the line %q", out, SetupStatusFailed, want)
			}

			c.exec(ctx, execOptions{detach: true}, "sh", "-c", startEngineText)
			engine := []string{"--host", "unix://" + dockerSocket}
			deadline := time.Now().Add(90 * time.Second)
			for c.exec(ctx, execOptions{}, "docker", append(engine, "version", "--format", "{{.Server.Version}}")...).status != 0 {
				if time.Now().After(deadline) {
					t.Fatalf("engine of the container: got no answer after 90 seconds, want it to run; its log:\n%s", c.exec(ctx, execOptions{}, "cat", "--", setupTestDir+"/engine.log").stdout)
				}
				time.Sleep(500 * time.Millisecond)
			}
			facts := c.run(ctx, "docker", append(engine, "info", "--format", engineInfoFormat)...)
			t.Logf("%s: the engine answers the question of the script with:\n%s", image.name, facts)
			id := strings.TrimSpace(c.run(ctx, "docker", append(engine, "info", "--format", "{{.ID}}")...))
			version := c.engineVersion(ctx)
			// The account cannot use the engine before step 5.
			asAccount := []string{"-u", "deploy", "--", "docker", "--host", "unix://" + dockerSocket, "version", "--format", "{{.Server.Version}}"}
			if out := c.exec(ctx, execOptions{}, "runuser", asAccount...); out.status == 0 {
				t.Errorf("engine as the account before step 5: got %s, want no access", out)
			}

			out = c.setup(ctx, script, asInput, []string{"SUDO_USER=deploy"})
			if out.status != 0 {
				t.Fatalf("script with the engine: got %s, want status 0", out)
			}
			for _, want := range []string{
				"step 4: present: docker-ce, docker-ce-cli and containerd.io are installed\n",
				"step 4: the engine " + id + " answers with the version " + version + "\n",
				`step 5: added the account "deploy" to the group "docker".`,
				"step 7: wrote /var/lib/starshift/VERSION for the engine " + id + "\n",
				"done: every step of this script is complete\n",
			} {
				if !strings.Contains(out.stdout, want) {
					t.Errorf("script with the engine: got %q, want %q in it", out.stdout, want)
				}
			}
			c.prepared(ctx, id, "deploy")
			if got := c.rights(ctx, standInSocket); got != "root docker 660 socket" {
				t.Errorf("socket of the engine: got %q, want a socket of root and the group docker", got)
			}
			// A new session of the account has the membership and reaches the
			// engine.
			if out := c.exec(ctx, execOptions{}, "runuser", asAccount...); out.status != 0 || strings.TrimSpace(out.stdout) != version {
				t.Errorf("engine as the account after step 5: got %s, want the version %s", out, version)
			}
			t.Logf("%s: Docker Engine %s with the identity %s: the script completed the state directory", image.name, version, id)

			out = c.setup(ctx, script, asSavedFile, nil, "deploy")
			if out.status != 0 || out.stderr != "" || strings.Count(out.stdout, ": present: ") != 7 {
				t.Errorf("second run with the engine: got %s, want status 0 and seven steps reported as present", out)
			}
		})
	}
}

// prepared requires the state directory of a prepared server: the access
// rights of STA-003, the directory of the lock files, and the file
// VERSION for the engine, written last. With an account it requires the
// membership of step 5.
func (c *setupContainer) prepared(ctx context.Context, engineID, account string) {
	c.t.Helper()
	for path, want := range map[string]string{
		state.Dir:                           "root docker 2770 directory",
		state.Dir + "/" + state.LocksDir:    "root docker 2770 directory",
		state.Dir + "/" + state.VersionFile: "root docker 660 regular file",
	} {
		if got := c.rights(ctx, path); got != want {
			c.t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
	if got, want := c.entries(ctx, state.Dir), []string{state.VersionFile, state.LocksDir}; !slices.Equal(got, want) {
		c.t.Errorf("state directory: got the entries %v, want %v", got, want)
	}
	want, err := state.Version{Format: state.Format, MinTool: state.MinTool, EngineID: engineID}.Encode()
	if err != nil {
		c.t.Fatalf("encode the file VERSION: got %v, want no error", err)
	}
	content := c.read(ctx, state.Dir+"/"+state.VersionFile)
	if content != string(want) {
		c.t.Errorf("file VERSION: got %q, want %q", content, want)
	}
	if decoded, err := state.DecodeVersion(state.VersionFile, []byte(content)); err != nil || decoded.EngineID != engineID {
		c.t.Errorf("file VERSION: got the engine %q and %v, want %q and no error", decoded.EngineID, err, engineID)
	}
	if account != "" {
		if groups := c.run(ctx, "id", "-n", "-G", "--", account); !strings.Contains(" "+strings.TrimSpace(groups)+" ", " docker ") {
			c.t.Errorf("groups of the account %s: got %q, want the group docker among them", account, groups)
		}
	}
}
