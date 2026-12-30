//go:build integration

package script

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/state"
)

// The tests of this file run single steps of the script, each against a
// container that the test prepared for it.

const (
	keyFile    = "/etc/apt/keyrings/docker.asc"
	sourceFile = "/etc/apt/sources.list.d/docker.sources"
)

// otherFingerprint has the form of a fingerprint and belongs to no key.
const otherFingerprint = "0123456789ABCDEF0123456789ABCDEF01234567"

// setupScriptKnowing returns the setup script as starshift would print it
// if it knew another fingerprint. To a script that knows the real one, the
// key that it downloads from download.docker.com never differs; this
// script stands for the case that it does.
func setupScriptKnowing(fingerprint string, steps ...SetupStep) Script {
	return Script{name: setupScriptName, text: setupText(NewSetupSteps(steps...), setupName, fingerprint)}
}

// failedDownloadText is a stand-in for curl whose download fails.
const failedDownloadText = `#!/bin/sh
# Stand-in of a test for a download that fails.
echo 'curl: (6) stand-in of a test: the host could not be resolved' >&2
exit 6
`

// slowDownloadText is a stand-in for curl whose download takes a while.
// It notes that the download began and what the temporary directory of
// the system holds at that moment.
const slowDownloadText = `#!/bin/sh
# Stand-in of a test for a download that takes a while.
ls -A /tmp >` + setupTestDir + `/temporary
: >` + setupTestDir + `/downloading
sleep 3
`

// signalText runs the saved script, sends it the signal TERM while its
// download runs, and prints its exit status.
const signalText = `sh ` + setupSavedScript + ` >` + setupTestDir + `/output 2>&1 &
script=$!
while [ ! -e ` + setupTestDir + `/downloading ]; do sleep 0.1; done
kill -TERM "$script"
wait "$script"
echo "$?"
`

// Step 2: the key that signs the packages of Docker.
//
// Spec: HST-047, SEC-025
func TestSetupIntegration_Key(t *testing.T) {
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			keyAndSource := []SetupStep{SetupKey, SetupSource}

			// HST-047, cases 7 and 9. The container has curl and gpg from the
			// package sources of the distribution, and the download is real.
			t.Run("with_gpg", func(t *testing.T) {
				t.Parallel()
				ctx := setupWithin(t, 30*time.Minute)
				c := startSetupContainer(ctx, t, image)
				c.upToDate(ctx)
				if out := c.exec(ctx, execOptions{env: []string{"DEBIAN_FRONTEND=noninteractive"}, timeout: setupInstallTimeout},
					"apt-get", "--yes", "--no-install-recommends", "install", "ca-certificates", "curl", "gpg"); out.status != 0 {
					t.Fatalf("install curl and gpg: got %s, want status 0", out)
				}
				t.Logf("%s: %s", image.name, lineWith(c.run(ctx, "gpg", "--version"), "gpg "))
				home := c.entries(ctx, "/root")

				// A downloaded key whose fingerprint differs.
				out := c.setup(ctx, setupScriptKnowing(otherFingerprint, keyAndSource...), asSavedFile, nil)
				t.Logf("%s: %s", image.name, lineWith(out.stderr, "refused:"))
				if want := "refused: step 2: the fingerprints differ. The key is not stored"; out.status != SetupStatusRefused || lineWith(out.stderr, "refused:") != want {
					t.Errorf("script that knows another fingerprint: got %s, want status %d and the line %q", out, SetupStatusRefused, want)
				}
				for _, want := range []string{
					"step 2: the key has the fingerprint " + DockerKeyFingerprint + "\n",
					"step 2: the expected fingerprint is " + otherFingerprint + "\n",
				} {
					if !strings.Contains(out.stdout, want) {
						t.Errorf("script that knows another fingerprint: got %q, want %q in it", out.stdout, want)
					}
				}
				if c.exists(ctx, keyFile) || c.exists(ctx, sourceFile) || strings.Contains(out.stdout, "step 3") {
					t.Errorf("after the refusal: got the key, the package source or a line of step 3, want none of them")
				}
				c.nothingLeftByStepTwo(ctx, home)

				// The key of Docker has the fingerprint that starshift knows.
				script := SetupScript(NewSetupSteps(keyAndSource...))
				out = c.setup(ctx, script, asSavedFile, nil)
				if out.status != 0 {
					t.Fatalf("script: got %s, want status 0", out)
				}
				for _, want := range []string{
					"step 2: downloading https://download.docker.com/linux/" + image.id + "/gpg\n",
					"step 2: the key has the fingerprint " + DockerKeyFingerprint + "\n",
					"step 2: the fingerprint equals the one that starshift knows\n",
					"step 2: stored the key as " + keyFile + "\n",
					"step 3: wrote " + sourceFile + " for " + image.id + " " + image.codename + " on " + architecture(t) + "\n",
				} {
					if !strings.Contains(out.stdout, want) {
						t.Errorf("script: got %q, want %q in it", out.stdout, want)
					}
				}
				if strings.Count(out.stdout, "the key has the fingerprint") != 1 {
					t.Errorf("script: got %q, want the fingerprint of one key", out.stdout)
				}
				if got := c.rights(ctx, keyFile); got != "root root 644 regular file" {
					t.Errorf("key: got %q, want a file of root with the mode 644", got)
				}
				c.nothingLeftByStepTwo(ctx, home)
				stored := c.run(ctx, "sha256sum", "--", keyFile, sourceFile)

				// A second run compares the stored key and rewrites nothing.
				out = c.setup(ctx, script, asInput, nil)
				if out.status != 0 || !strings.Contains(out.stdout, "step 2: the fingerprint equals the one that starshift knows\nstep 2: present: ") || !strings.Contains(out.stdout, "step 3: present: ") {
					t.Errorf("second run: got %s, want status 0 and both steps reported as present", out)
				}
				// A stored key with another fingerprint is refused and left.
				out = c.setup(ctx, setupScriptKnowing(otherFingerprint, keyAndSource...), asSavedFile, nil)
				t.Logf("%s: %s", image.name, lineWith(out.stderr, "refused:"))
				if want := "refused: step 2: the key in " + keyFile + " has another fingerprint than the one that starshift knows. It is left as it is"; out.status != SetupStatusRefused || lineWith(out.stderr, "refused:") != want {
					t.Errorf("stored key with another fingerprint: got %s, want status %d and the line %q", out, SetupStatusRefused, want)
				}
				if got := c.run(ctx, "sha256sum", "--", keyFile, sourceFile); got != stored {
					t.Errorf("key and package source: got %q, want them unchanged, %q", got, stored)
				}
				c.nothingLeftByStepTwo(ctx, home)
			})

			// HST-047, case 16.
			t.Run("download_fails", func(t *testing.T) {
				t.Parallel()
				ctx := setupWithin(t, 10*time.Minute)
				c := startSetupContainer(ctx, t, image)
				home := c.entries(ctx, "/root")
				c.write(ctx, "/usr/local/bin/curl", "0755", failedDownloadText)
				out := c.setup(ctx, SetupScript(NewSetupSteps(keyAndSource...)), asSavedFile, nil)
				if want := "failed: step 2: the key could not be downloaded"; out.status != SetupStatusFailed || lineWith(out.stderr, "failed:") != want {
					t.Errorf("script: got %s, want status %d and the line %q", out, SetupStatusFailed, want)
				}
				if c.exists(ctx, keyFile) || c.exists(ctx, sourceFile) {
					t.Errorf("after the failure: got the key or the package source, want neither")
				}
				c.nothingLeftByStepTwo(ctx, home)
			})

			// HST-047, case 16.
			t.Run("signal", func(t *testing.T) {
				t.Parallel()
				ctx := setupWithin(t, 10*time.Minute)
				c := startSetupContainer(ctx, t, image)
				home := c.entries(ctx, "/root")
				c.write(ctx, "/usr/local/bin/curl", "0755", slowDownloadText)
				c.write(ctx, setupSavedScript, "0644", SetupScript(NewSetupSteps(keyAndSource...)).Text())
				if status := strings.TrimSpace(c.sh(ctx, signalText)); status != "143" {
					t.Errorf("script after the signal TERM: got the status %s and the output %q, want 143", status, c.read(ctx, setupTestDir+"/output"))
				}
				if during := c.read(ctx, setupTestDir+"/temporary"); !strings.HasPrefix(during, "starshift-setup.") || strings.Count(during, "\n") != 1 {
					t.Errorf("temporary directory during the download: got the entries %q, want the one directory of the script", during)
				}
				if c.exists(ctx, keyFile) || c.exists(ctx, sourceFile) {
					t.Errorf("after the signal: got the key or the package source, want neither")
				}
				c.nothingLeftByStepTwo(ctx, home)
			})
		})
	}
}

// nothingLeftByStepTwo requires that step 2 left no temporary file, no
// file in the home directory of root and no process of gpg.
func (c *setupContainer) nothingLeftByStepTwo(ctx context.Context, home []string) {
	c.t.Helper()
	if got := c.entries(ctx, "/tmp"); len(got) != 0 {
		c.t.Errorf("temporary files: got %v, want none left", got)
	}
	if got := c.entries(ctx, "/root"); !slices.Equal(got, home) {
		c.t.Errorf("home directory of root: got %v, want %v", got, home)
	}
	if running := c.processes(ctx); strings.Contains(running, "gpg") || strings.Contains(running, "keyboxd") || strings.Contains(running, "dirmngr") {
		c.t.Errorf("processes: got %q, want no process of gpg left", running)
	}
}

// Step 3: the package source.
//
// Spec: HST-047
func TestSetupIntegration_Source(t *testing.T) {
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			ctx := setupWithin(t, 10*time.Minute)
			c := startSetupContainer(ctx, t, image)
			script := SetupScript(NewSetupSteps(SetupSource))
			wantSource := "Types: deb\nURIs: https://download.docker.com/linux/" + image.id + "\nSuites: " + image.codename +
				"\nComponents: stable\nArchitectures: " + architecture(t) + "\nSigned-By: " + keyFile + "\n"

			// HST-047, case 15: a source of another form, written by somebody
			// else, is found and left byte for byte.
			t.Run("existing_source_is_never_rewritten", func(t *testing.T) {
				const other = "/etc/apt/sources.list.d/other.list"
				c.write(ctx, other, "0644", "deb [arch=amd64 signed-by=/usr/share/keyrings/other.gpg] https://download.docker.com/linux/"+image.id+" "+image.codename+" stable\n")
				before := c.run(ctx, "sha256sum", "--", other)
				out := c.setup(ctx, script, asSavedFile, nil)
				if want := "step 3: present: a package source for the repository of Docker exists in:\n" + other + "\n"; out.status != 0 || !strings.Contains(out.stdout, want) {
					t.Errorf("script: got %s, want status 0 and %q", out, want)
				}
				if got := c.run(ctx, "sha256sum", "--", other); got != before || c.exists(ctx, sourceFile) {
					t.Errorf("existing source: got %q and a new source: %t, want %q and no new source", got, c.exists(ctx, sourceFile), before)
				}
				c.run(ctx, "rm", "--", other)
			})

			t.Run("line_in_a_comment_is_no_source_and_the_key_is_required", func(t *testing.T) {
				c.write(ctx, "/etc/apt/sources.list.d/comment.list", "0644", "# deb https://download.docker.com/linux/"+image.id+" "+image.codename+" stable\n")
				out := c.setup(ctx, script, asSavedFile, nil)
				if want := "failed: step 3: the key " + keyFile + " is missing. Step 2 stores it"; out.status != SetupStatusFailed || lineWith(out.stderr, "failed:") != want {
					t.Errorf("script: got %s, want status %d and the line %q", out, SetupStatusFailed, want)
				}
				if c.exists(ctx, sourceFile) {
					t.Errorf("package source: got it, want none without the key")
				}
			})

			t.Run("source_for_the_platform_of_the_server", func(t *testing.T) {
				// A file stands in for the key: step 3 binds the source to the
				// path and does not read the key.
				c.write(ctx, keyFile, "0644", "stand-in of a test for the key\n")
				out := c.setup(ctx, script, asSavedFile, nil)
				if want := "step 3: wrote " + sourceFile + " for " + image.id + " " + image.codename + " on " + architecture(t) + "\n"; out.status != 0 || !strings.Contains(out.stdout, want) {
					t.Errorf("script: got %s, want status 0 and %q", out, want)
				}
				if got := c.read(ctx, sourceFile); got != wantSource {
					t.Errorf("package source: got %q, want %q", got, wantSource)
				}
				if got := c.rights(ctx, sourceFile); got != "root root 644 regular file" {
					t.Errorf("package source: got %q, want a file of root with the mode 644", got)
				}

				out = c.setup(ctx, script, asSavedFile, nil)
				if want := "step 3: present: a package source for the repository of Docker exists in:\n" + sourceFile + "\n"; out.status != 0 || !strings.Contains(out.stdout, want) {
					t.Errorf("second run: got %s, want status 0 and %q", out, want)
				}
			})

			t.Run("file_of_the_source_with_another_content", func(t *testing.T) {
				const content = "Types: deb\nURIs: https://packages.example.invalid/\nSuites: stable\nComponents: main\n"
				c.write(ctx, sourceFile, "0644", content)
				out := c.setup(ctx, script, asSavedFile, nil)
				if want := "failed: step 3: " + sourceFile + " exists and names no repository of Docker. An existing source is never rewritten"; out.status != SetupStatusFailed || lineWith(out.stderr, "failed:") != want {
					t.Errorf("script: got %s, want status %d and the line %q", out, SetupStatusFailed, want)
				}
				if got := c.read(ctx, sourceFile); got != content {
					t.Errorf("file of the source: got %q, want it unchanged", got)
				}
				c.run(ctx, "rm", "--", sourceFile)
			})

			// The distribution is determined on the server when the script
			// runs: the same script refuses on a platform outside Tier 1.
			t.Run("platform_outside_tier_1", func(t *testing.T) {
				c.write(ctx, "/etc/os-release", "0644", "PRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"\nVERSION_ID=\"12\"\nVERSION_CODENAME=bookworm\nID=debian\n")
				out := c.setup(ctx, script, asSavedFile, nil)
				t.Logf("%s: %s", image.name, lineWith(out.stderr, "refused:"))
				if want := `refused: step 3: this script installs Docker Engine on Debian 13, Ubuntu 24.04 and Ubuntu 26.04 only, and this server reports the distribution "debian" in the version "12". Install Docker Engine by the means of the platform`; out.status != SetupStatusRefused || lineWith(out.stderr, "refused:") != want {
					t.Errorf("script: got %s, want status %d and the line %q", out, SetupStatusRefused, want)
				}
				if c.exists(ctx, sourceFile) {
					t.Errorf("package source: got it, want none on a platform outside Tier 1")
				}
			})
		})
	}
}

// standInServer starts a container with the group of the Docker socket,
// the account "deploy", and stand-ins for the socket and for an engine
// that the script accepts.
func standInServer(ctx context.Context, t *testing.T, image setupImage) *setupContainer {
	t.Helper()
	c := startSetupContainer(ctx, t, image)
	c.run(ctx, "groupadd", "--", "docker")
	c.run(ctx, "useradd", "--", "deploy")
	c.standInSocketFor(ctx, "docker")
	c.standInEngine(ctx, c.soundEngine(ctx, "29.10.2"))
	return c
}

// Step 4: the verification of the engine. The packages of Docker are
// stand-ins from a local package source, and so is the engine.
//
// Spec: HST-047
func TestSetupIntegration_Engine(t *testing.T) {
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			ctx := setupWithin(t, 15*time.Minute)
			c := startSetupContainer(ctx, t, image)
			c.run(ctx, "groupadd", "--", "docker")
			var packages []standInPackage
			for _, name := range dockerPackages() {
				packages = append(packages, standInPackage{name: name, version: "29.10.2-1~test"})
			}
			c.localPackages(ctx, packages...)
			script := SetupScript(NewSetupSteps(SetupEngine, SetupDirectory, SetupVersion))

			// The service rule: an engine that is stopped is reported and
			// left as it is, and later steps do not run.
			t.Run("engine_that_does_not_answer", func(t *testing.T) {
				c.write(ctx, standInDocker, "0755", standInDockerText)
				out := c.setup(ctx, script, asSavedFile, nil)
				if want := "failed: step 4: Docker Engine does not answer on /var/run/docker.sock. This script neither starts nor enables the Docker service, and the engine is left as it is. Start the Docker service and run the script again"; out.status != SetupStatusFailed || lineWith(out.stderr, "failed:") != want {
					t.Fatalf("script: got %s, want status %d and the line %q", out, SetupStatusFailed, want)
				}
				installing := lineWith(out.stdout, "step 4: installing: ")
				for _, name := range dockerPackages() {
					if !strings.Contains(installing+" ", " "+name+"=29.10.2-1~test ") {
						t.Errorf("script: got the line %q, want the installation of %s", installing, name)
					}
				}
				if c.exists(ctx, standInArguments) || c.exists(ctx, state.Dir) {
					t.Errorf("after the failure: got a question to the docker program or the state directory, want neither")
				}
			})
			if t.Failed() {
				return
			}
			c.standInSocketFor(ctx, "docker")
			sound := c.soundEngine(ctx, "29.10.2")

			refused := []struct {
				name   string
				change func(*engineFacts)
				// want is the refusal after "refused: step 4: ".
				want string
			}{
				// HST-047, case 10.
				{"version_29.4.0", func(f *engineFacts) { f.ServerVersion = "29.4.0" }, `the engine is older than 29.8.2: it reports the version "29.4.0"`},
				{"version_29.8.1", func(f *engineFacts) { f.ServerVersion = "29.8.1" }, `the engine is older than 29.8.2: it reports the version "29.8.1"`},
				{"version_28.5.2", func(f *engineFacts) { f.ServerVersion = "28.5.2" }, `the engine is older than 29.8.2: it reports the version "28.5.2"`},
				{"version_before_the_release", func(f *engineFacts) { f.ServerVersion = "29.8.2-rc.1" }, `the engine is older than 29.8.2: it reports the version "29.8.2-rc.1"`},
				{"version_without_numbers", func(f *engineFacts) { f.ServerVersion = "dev" }, `the engine is older than 29.8.2: it reports the version "dev"`},
				{"rootless_mode", func(f *engineFacts) { f.SecurityOptions = append(f.SecurityOptions, "name=rootless") }, "the engine runs in rootless mode"},
				{"control_groups_version_1", func(f *engineFacts) { f.CgroupVersion = "1" }, `the engine lacks control groups version 2: it reports the version "1"`},
				{"no_seccomp", func(f *engineFacts) { f.SecurityOptions = []string{"name=apparmor", "name=cgroupns"} }, "the engine lacks built-in seccomp"},
				{"seccomp_with_another_profile", func(f *engineFacts) {
					f.SecurityOptions = []string{"name=seccomp,profile=unconfined", "name=cgroupns"}
				}, "the engine lacks built-in seccomp"},
				{"swarm_mode", func(f *engineFacts) { f.Swarm.LocalNodeState = "active" }, `the engine has Swarm mode active: it reports the state "active"`},
				// HST-047, case 18.
				{
					"engine_of_another_machine", func(f *engineFacts) { f.Name = "other-machine" },
					`the engine that answers on /var/run/docker.sock is not the engine of this server: it reports the host name "other-machine" and the kernel release "` + sound.KernelVersion + `", and the server has "` + sound.Name + `" and "` + sound.KernelVersion + `"`,
				},
				{
					"engine_on_another_kernel", func(f *engineFacts) { f.KernelVersion = "6.1.0-1-other" },
					`the engine that answers on /var/run/docker.sock is not the engine of this server: it reports the host name "` + sound.Name + `" and the kernel release "6.1.0-1-other", and the server has "` + sound.Name + `" and "` + sound.KernelVersion + `"`,
				},
			}
			for _, r := range refused {
				t.Run("refused_"+r.name, func(t *testing.T) {
					facts := sound
					facts.SecurityOptions = slices.Clone(sound.SecurityOptions)
					r.change(&facts)
					c.standInEngine(ctx, facts)
					out := c.setup(ctx, script, asSavedFile, nil)
					if want := "refused: step 4: " + r.want; out.status != SetupStatusRefused || lineWith(out.stderr, "refused:") != want {
						t.Errorf("script: got %s, want status %d and the line %q", out, SetupStatusRefused, want)
					}
					if c.exists(ctx, state.Dir) || strings.Contains(out.stdout, "step 6") {
						t.Errorf("after the refusal: got the state directory or a line of step 6, want no later step")
					}
				})
			}

			for _, version := range []string{"29.8.2", "29.8.10", "29.10.2", "29.10.2+build.5", "30.0.0", "100.0.0"} {
				t.Run("accepted_version_"+version, func(t *testing.T) {
					c.standInEngine(ctx, c.soundEngine(ctx, version))
					out := c.setup(ctx, SetupScript(NewSetupSteps(SetupEngine)), asSavedFile, nil)
					if want := "step 4: the engine " + standInID + " answers with the version " + version + "\n"; out.status != 0 || !strings.Contains(out.stdout, want) {
						t.Errorf("script: got %s, want status 0 and %q", out, want)
					}
				})
			}

			// HST-032: the script asks the engine on the socket of the
			// server, whatever the variables of the account select.
			t.Run("question_to_the_engine", func(t *testing.T) {
				c.standInEngine(ctx, sound)
				env := []string{
					"DOCKER_HOST=tcp://192.0.2.1:2375", "DOCKER_CONTEXT=elsewhere", "DOCKER_TLS=1", "DOCKER_TLS_VERIFY=1",
					"DOCKER_CERT_PATH=/nowhere", "DOCKER_CONFIG=/nowhere", "DOCKER_API_VERSION=1.24",
				}
				if out := c.setup(ctx, SetupScript(NewSetupSteps(SetupEngine)), asSavedFile, env); out.status != 0 {
					t.Fatalf("script: got %s, want status 0", out)
				}
				wantArguments := "5\n--host\nunix:///var/run/docker.sock\ninfo\n--format\n" + engineInfoFormat + "\n"
				if got := c.read(ctx, standInArguments); got != wantArguments {
					t.Errorf("arguments of the docker program: got %q, want %q", got, wantArguments)
				}
				if got := c.read(ctx, standInEnvironment); strings.Contains(got, "DOCKER_") {
					t.Errorf("environment of the docker program: got %q, want no variable that selects another engine", got)
				}
			})

			// The script reports a service that is not enabled and never
			// starts or enables one.
			t.Run("service_that_is_not_enabled", func(t *testing.T) {
				c.write(ctx, "/usr/local/bin/systemctl", "0755", "#!/bin/sh\n# Stand-in of a test for a service that is not enabled.\nprintf '%s\\n' \"$*\" >>"+setupTestDir+"/systemctl\nexit 1\n")
				out := c.setup(ctx, SetupScript(NewSetupSteps(SetupEngine)), asSavedFile, nil)
				if want := "step 4: note: the Docker service is not enabled to start when the server boots. It is left as it is\n"; out.status != 0 || !strings.Contains(out.stdout, want) {
					t.Errorf("script: got %s, want status 0 and %q", out, want)
				}
				if got := c.read(ctx, setupTestDir+"/systemctl"); got != "--quiet is-enabled docker.service\n" {
					t.Errorf("uses of systemctl: got %q, want the one question whether the service is enabled", got)
				}
				c.run(ctx, "rm", "--", "/usr/local/bin/systemctl")
			})
		})
	}
}

// Step 5: the membership in the group of the Docker socket.
//
// Spec: HST-005, HST-047, HST-049
func TestSetupIntegration_Account(t *testing.T) {
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			ctx := setupWithin(t, 10*time.Minute)
			c := standInServer(ctx, t, image)
			c.run(ctx, "useradd", "--", "ops")
			script := SetupScript(NewSetupSteps(SetupAccess))
			groups := func(account string) string {
				return strings.TrimSpace(c.run(ctx, "id", "-n", "-G", "--", account))
			}
			accounts := c.run(ctx, "sha256sum", "--", "/etc/passwd")

			refused := []struct {
				name string
				env  []string
				args []string
				// want is the last line on standard error, with its status.
				want   string
				status int
			}{
				// HST-047, case 12.
				{"directly_as_root_without_an_argument", nil, nil, "refused: step 5: no account is given. Run the script through sudo as the account, or as root with the account as the first argument", SetupStatusRefused},
				{"through_sudo_as_root_without_an_argument", []string{"SUDO_USER=root"}, nil, "refused: step 5: no account is given. Run the script through sudo as the account, or as root with the account as the first argument", SetupStatusRefused},
				{"root_as_the_argument", nil, []string{"root"}, "refused: step 5: the account root is given. It needs no membership, and this step is never for root", SetupStatusRefused},
				{"argument_that_is_no_account_name", nil, []string{"deploy;id"}, "refused: step 5: the account that is given is no account name", SetupStatusRefused},
				{"argument_that_begins_with_a_hyphen", nil, []string{"-G"}, "refused: step 5: the account that is given is no account name", SetupStatusRefused},
				{"account_that_does_not_exist", nil, []string{"nobody-here"}, `failed: step 5: the account "nobody-here" does not exist on the server. This script creates no account`, SetupStatusFailed},
			}
			for _, r := range refused {
				t.Run(r.name, func(t *testing.T) {
					out := c.setup(ctx, script, asSavedFile, r.env, r.args...)
					if got := strings.TrimSpace(out.stderr); out.status != r.status || got != r.want {
						t.Errorf("script: got %s, want status %d and the line %q", out, r.status, r.want)
					}
					if got := groups("deploy") + ", " + groups("ops"); got != "deploy, ops" {
						t.Errorf("groups of the accounts: got %q, want no membership changed", got)
					}
				})
			}

			// HST-047, case 21: the account that invoked sudo.
			t.Run("account_that_invoked_sudo", func(t *testing.T) {
				out := c.setup(ctx, script, asInput, []string{"SUDO_USER=deploy"})
				if want := `step 5: added the account "deploy" to the group "docker". This grants access equivalent to root. It takes effect at the next login of the account` + "\n"; out.status != 0 || !strings.Contains(out.stdout, want) {
					t.Errorf("script: got %s, want status 0 and %q", out, want)
				}
				if got := groups("deploy") + ", " + groups("ops"); got != "deploy docker, ops" {
					t.Errorf("groups of the accounts: got %q, want deploy in the group docker and ops unchanged", got)
				}
				out = c.setup(ctx, script, asInput, []string{"SUDO_USER=deploy"})
				if want := `step 5: present: the account "deploy" is a member of the group "docker"` + "\n"; out.status != 0 || !strings.Contains(out.stdout, want) {
					t.Errorf("second run: got %s, want status 0 and %q", out, want)
				}
			})
			t.Run("account_as_the_first_argument", func(t *testing.T) {
				out := c.setup(ctx, script, asSavedFile, nil, "ops")
				if want := `step 5: added the account "ops" to the group "docker".`; out.status != 0 || !strings.Contains(out.stdout, want) {
					t.Errorf("script: got %s, want status 0 and %q", out, want)
				}
				if got := groups("ops"); got != "ops docker" {
					t.Errorf("groups of the account: got %q, want the group docker added", got)
				}
			})
			if got := c.run(ctx, "sha256sum", "--", "/etc/passwd"); got != accounts {
				t.Errorf("accounts of the server: got %q, want them unchanged, %q", got, accounts)
			}

			// The script is for root: run by another account, it changes
			// nothing and says so.
			t.Run("run_by_an_account_that_is_not_root", func(t *testing.T) {
				c.run(ctx, "useradd", "--", "guest")
				c.write(ctx, setupSavedScript, "0644", SetupScript(AllSetupSteps()).Text())
				out := c.exec(ctx, execOptions{}, "runuser", "-u", "guest", "--", "sh", setupSavedScript)
				if want := "failed: start: this script must be run as root"; out.status != SetupStatusFailed || strings.TrimSpace(out.stderr) != want || out.stdout != "" {
					t.Errorf("script: got %s, want status %d and the line %q", out, SetupStatusFailed, want)
				}
				if c.exists(ctx, state.Dir) || c.exists(ctx, keyFile) || groups("guest") != "guest" {
					t.Errorf("after the run: got the state directory, the key or a membership, want nothing changed")
				}
			})
		})
	}
}

// fileSystemText is a stand-in for the program stat on a server whose
// /var/lib lies on the file system that a file of the test names. Every
// other question goes to the real program.
const fileSystemText = `#!/bin/sh
# Stand-in of a test for the file system of the state directory.
case " $* " in
*' -f '*) cat ` + setupTestDir + `/file-system ;;
*) exec /usr/bin/stat "$@" ;;
esac
`

// Steps 6 and 7: the state directory.
//
// Spec: HST-047, STA-002, STA-003
func TestSetupIntegration_StateDirectory(t *testing.T) {
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			ctx := setupWithin(t, 15*time.Minute)
			c := standInServer(ctx, t, image)
			both := SetupScript(NewSetupSteps(SetupDirectory, SetupVersion))
			versionFile := state.Dir + "/" + state.VersionFile
			t.Logf("%s: the file system of /var/lib in the container is %q", image.name, strings.TrimSpace(c.run(ctx, "stat", "-f", "-c", "%T", "--", "/var/lib")))

			refusals := []struct {
				name string
				// prepare and restore are texts for the shell of the container.
				prepare, restore string
				want             string
				// absent is a path that must not exist afterwards.
				absent string
			}{
				// HST-047, case 14.
				{
					"path_is_a_symbolic_link", `mkdir /srv/elsewhere && ln -s /srv/elsewhere /var/lib/starshift`, `rm /var/lib/starshift && rmdir /srv/elsewhere`,
					"refused: step 6: /var/lib/starshift is a symbolic link", "/srv/elsewhere/locks",
				},
				{
					"path_is_a_symbolic_link_that_leads_nowhere", `ln -s /srv/nowhere /var/lib/starshift`, `rm /var/lib/starshift`,
					"refused: step 6: /var/lib/starshift is a symbolic link", "/srv/nowhere",
				},
				{
					"path_is_a_file", `: >/var/lib/starshift`, `rm /var/lib/starshift`,
					"refused: step 6: /var/lib/starshift exists and is no directory", "/var/lib/starshift/locks",
				},
				{
					"var_lib_is_a_symbolic_link", `mv /var/lib /var/lib.moved && ln -s lib.moved /var/lib`, `rm /var/lib && mv /var/lib.moved /var/lib`,
					"refused: step 6: /var/lib is a symbolic link", "/var/lib.moved/starshift",
				},
				{
					"directory_of_the_lock_files_is_a_symbolic_link", `mkdir /var/lib/starshift /srv/elsewhere && ln -s /srv/elsewhere /var/lib/starshift/locks`, `rm -r /var/lib/starshift && rmdir /srv/elsewhere`,
					"refused: step 6: /var/lib/starshift/locks is a symbolic link", versionFile,
				},
			}
			for _, r := range refusals {
				t.Run("refused_"+r.name, func(t *testing.T) {
					c.sh(ctx, r.prepare)
					out := c.setup(ctx, both, asSavedFile, nil)
					t.Logf("%s: %s", image.name, lineWith(out.stderr, "refused:"))
					if out.status != SetupStatusRefused || strings.TrimSpace(out.stderr) != r.want {
						t.Errorf("script: got %s, want status %d and the line %q", out, SetupStatusRefused, r.want)
					}
					if c.exists(ctx, r.absent) || strings.Contains(out.stdout, "step 7") {
						t.Errorf("after the refusal: got %s or a line of step 7, want nothing written and no later step", r.absent)
					}
					c.sh(ctx, r.restore)
				})
			}

			// HST-047, case 11, with a stand-in: no container of these tests
			// has a network file system.
			for _, fileSystem := range []string{"nfs", "cifs", "smb2", "ceph", "fuseblk", "v9fs", "lustre"} {
				t.Run("refused_file_system_"+fileSystem, func(t *testing.T) {
					c.write(ctx, setupTestDir+"/file-system", "0644", fileSystem+"\n")
					c.write(ctx, "/usr/local/bin/stat", "0755", fileSystemText)
					out := c.setup(ctx, both, asSavedFile, nil)
					c.run(ctx, "rm", "--", "/usr/local/bin/stat")
					want := `refused: step 6: the file system that holds /var/lib/starshift is "` + fileSystem + `": a network file system or a file system in user space. The state directory needs a local file system`
					if out.status != SetupStatusRefused || strings.TrimSpace(out.stderr) != want {
						t.Errorf("script: got %s, want status %d and the line %q", out, SetupStatusRefused, want)
					}
					if c.exists(ctx, state.Dir) {
						t.Errorf("state directory: got it, want none on a file system that is refused")
					}
				})
			}

			// HST-047, case 17: step 6 without step 7 leaves a state directory
			// that is not complete, and the next run completes it.
			t.Run("created_and_completed", func(t *testing.T) {
				out := c.setup(ctx, SetupScript(NewSetupSteps(SetupDirectory)), asSavedFile, nil)
				if out.status != 0 || c.exists(ctx, versionFile) {
					t.Fatalf("step 6 alone: got %s and the file VERSION: %t, want status 0 and no file VERSION", out, c.exists(ctx, versionFile))
				}
				directories := c.sh(ctx, `stat -c '%n %U %G %a %i %Y' -- "$1" "$1/locks"`, state.Dir)

				out = c.setup(ctx, both, asInput, nil)
				if want := "step 6: present: /var/lib/starshift exists with its access rights\nstep 7: wrote " + versionFile + " for the engine " + standInID + "\n"; out.status != 0 || !strings.Contains(out.stdout, want) {
					t.Errorf("script: got %s, want status 0 and %q", out, want)
				}
				c.prepared(ctx, standInID, "")
				if got := c.sh(ctx, `stat -c '%n %U %G %a %i %Y' -- "$1" "$1/locks"`, state.Dir); strings.Split(got, "\n")[1] != strings.Split(directories, "\n")[1] {
					t.Errorf("directory of the lock files: got %q, want it unchanged, %q", got, directories)
				}

				before := c.sh(ctx, `find "$1" -exec stat -c '%n %U %G %a %i %Y %s' -- {} +`, state.Dir)
				out = c.setup(ctx, both, asSavedFile, nil)
				if want := "step 6: present: /var/lib/starshift exists with its access rights\nstep 7: present: the state directory is set up for the engine " + standInID + "\n"; out.status != 0 || !strings.Contains(out.stdout, want) || out.stderr != "" {
					t.Errorf("second run: got %s, want status 0 and %q", out, want)
				}
				if got := c.sh(ctx, `find "$1" -exec stat -c '%n %U %G %a %i %Y %s' -- {} +`, state.Dir); got != before {
					t.Errorf("state directory after the second run: got %q, want it unchanged, %q", got, before)
				}
			})
			if t.Failed() {
				return
			}

			// The file mode mask of the account that runs the script does not
			// decide the access rights (STA-003).
			t.Run("access_rights_with_a_narrow_file_mode_mask", func(t *testing.T) {
				c.run(ctx, "rm", "-r", "--", state.Dir)
				c.write(ctx, setupSavedScript, "0644", both.Text())
				if out := c.exec(ctx, execOptions{}, "sh", "-c", `umask 0077 && exec sh "$1"`, "sh", setupSavedScript); out.status != 0 {
					t.Fatalf("script: got %s, want status 0", out)
				}
				c.prepared(ctx, standInID, "")
			})

			// HST-044, case 2, seen from the script: a state directory with
			// other access rights receives those of STA-003.
			t.Run("other_access_rights_are_corrected", func(t *testing.T) {
				c.run(ctx, "chmod", "--", "0755", state.Dir)
				c.run(ctx, "chown", "--", "deploy:deploy", state.Dir+"/"+state.LocksDir)
				out := c.setup(ctx, both, asSavedFile, nil)
				for _, want := range []string{
					"step 6: set the access rights of /var/lib/starshift to root, docker and 2770. They were: root docker 2755\n",
					"step 6: set the access rights of /var/lib/starshift/locks to root, docker and 2770. They were: deploy deploy 2770\n",
					"step 7: present: ",
				} {
					if out.status != 0 || !strings.Contains(out.stdout, want) {
						t.Errorf("script: got %s, want status 0 and %q", out, want)
					}
				}
				c.prepared(ctx, standInID, "")
			})

			// A state directory that was set up for another engine is set up
			// for the engine that answers.
			t.Run("state_directory_of_another_engine", func(t *testing.T) {
				const other = "7TRN:IPZB:QYBB:VPBQ:UMPP:KARE:6ZNR:XE6T:7EWV:PKF4:ZOJD:TPYS"
				content, err := state.Version{Format: state.Format, MinTool: state.MinTool, EngineID: other}.Encode()
				if err != nil {
					t.Fatalf("encode the file VERSION: got %v, want no error", err)
				}
				c.write(ctx, versionFile, "0660", string(content))
				out := c.setup(ctx, both, asSavedFile, nil)
				if want := "step 7: the state directory was set up for the engine " + other + ". It is now set up for the engine that answers\nstep 7: wrote " + versionFile + " for the engine " + standInID + "\n"; out.status != 0 || !strings.Contains(out.stdout, want) {
					t.Errorf("script: got %s, want status 0 and %q", out, want)
				}
				c.prepared(ctx, standInID, "")
			})

			// A file VERSION that the script does not write, such as one of a
			// later format, is left as it is.
			for name, content := range map[string]string{
				"later_format":      "{\n  \"format\": 2,\n  \"min_tool\": \"2.0\",\n  \"engine_id\": \"" + standInID + "\"\n}\n",
				"further_member":    "{\n  \"format\": 1,\n  \"min_tool\": \"1.0\",\n  \"engine_id\": \"" + standInID + "\",\n  \"note\": \"x\"\n}\n",
				"no_json":           "not the content of the file\n",
				"empty":             "",
				"identity_in_quote": "{\n  \"format\": 1,\n  \"min_tool\": \"1.0\",\n  \"engine_id\": \"a\\\"b\"\n}\n",
			} {
				t.Run("file_VERSION_with_another_content_"+name, func(t *testing.T) {
					c.write(ctx, versionFile, "0660", content)
					out := c.setup(ctx, both, asSavedFile, nil)
					if want := "refused: step 7: " + versionFile + " has a content that this script does not write. It is left as it is"; out.status != SetupStatusRefused || strings.TrimSpace(out.stderr) != want {
						t.Errorf("script: got %s, want status %d and the line %q", out, SetupStatusRefused, want)
					}
					if got := c.read(ctx, versionFile); got != content {
						t.Errorf("file VERSION: got %q, want it unchanged, %q", got, content)
					}
				})
			}

			t.Run("step_7_without_the_state_directory", func(t *testing.T) {
				c.run(ctx, "rm", "-r", "--", state.Dir)
				out := c.setup(ctx, SetupScript(NewSetupSteps(SetupVersion)), asSavedFile, nil)
				if want := "failed: step 7: the state directory /var/lib/starshift is missing. Step 6 creates it"; out.status != SetupStatusFailed || strings.TrimSpace(out.stderr) != want {
					t.Errorf("script: got %s, want status %d and the line %q", out, SetupStatusFailed, want)
				}
				if c.exists(ctx, state.Dir) {
					t.Errorf("state directory: got it, want step 7 not to create it")
				}
			})

			// The state directory is completed for the engine of the server
			// only (HST-032).
			t.Run("step_7_with_the_engine_of_another_machine", func(t *testing.T) {
				facts := c.soundEngine(ctx, "29.10.2")
				facts.Name = "other-machine"
				c.standInEngine(ctx, facts)
				out := c.setup(ctx, both, asSavedFile, nil)
				if want := "refused: step 7: the engine that answers on /var/run/docker.sock is not the engine of this server: "; out.status != SetupStatusRefused || !strings.HasPrefix(strings.TrimSpace(out.stderr), want) {
					t.Errorf("script: got %s, want status %d and a line that begins with %q", out, SetupStatusRefused, want)
				}
				if c.exists(ctx, versionFile) {
					t.Errorf("file VERSION: got it, want none for the engine of another machine")
				}
			})
		})
	}
}
