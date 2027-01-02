package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

// The tests of this file run install.sh of the repository with sh, and
// with dash and the sh of BusyBox where they are installed, against
// releaseServer on the loopback address, which serves fake releases whose
// binaries are small shell scripts. The script finds on the PATH only the
// programs that a test links or writes for it: uname, id, sysctl, cosign,
// gh and the package managers are fakes where a case needs them, and
// nothing of the machine, such as an installed gh, takes part.

// installTimeout bounds one run of the script; it only guards against a
// hang.
const installTimeout = time.Minute

// installTools are the programs of the machine that the script may use.
func installTools() []string {
	return []string{"cat", "chmod", "cp", "curl", "gzip", "id", "mkdir", "mktemp", "mv", "readlink", "rm", "sha256sum", "shasum", "tar", "uname"}
}

// installShell is a shell that runs the script: the program and the
// arguments before the script.
type installShell struct {
	name string
	argv []string
}

// installShells returns sh and, where they are installed, dash and the sh
// of BusyBox.
func installShells(t *testing.T) []installShell {
	t.Helper()
	var shells []installShell
	for _, s := range []struct {
		name, program string
		args          []string
	}{
		{name: "sh", program: "sh"},
		{name: "dash", program: "dash"},
		{name: "busybox", program: "busybox", args: []string{"sh"}},
	} {
		program, err := exec.LookPath(s.program)
		if err != nil {
			continue
		}
		shells = append(shells, installShell{name: s.name, argv: append([]string{program}, s.args...)})
	}
	if len(shells) == 0 {
		t.Skip("no sh is installed")
	}
	return shells
}

// fakeBinary returns a stand-in for the binary of starshift: a shell script
// that answers "version --short" with the version and names the platform
// otherwise.
func fakeBinary(version, platform string) []byte {
	return fmt.Appendf(nil, "#!/bin/sh\nif [ \"$1 $2\" = \"version --short\" ]; then\n\techo %s\n\texit 0\nfi\necho \"starshift %s %s\"\n", version, version, platform)
}

// fakeRelease returns the files of a release of the version with fake
// binaries, as the release pipeline publishes them.
func fakeRelease(t *testing.T, version string) fstest.MapFS {
	t.Helper()
	release := fstest.MapFS{}
	script := installScriptText(t)
	release[installScript] = &fstest.MapFile{Data: script}
	release[bundleFile] = &fstest.MapFile{Data: []byte("{}\n")}
	for _, p := range platforms() {
		archive, err := makeArchive(time.Unix(1_800_000_000, 0), []archiveFile{
			{name: binaryName, mode: 0o755, content: fakeBinary(version, p.goos+"_"+p.goarch)},
			{name: "LICENSE", mode: 0o644, content: []byte("licence\n")},
			{name: "NOTICE", mode: 0o644, content: []byte("notice\n")},
		})
		if err != nil {
			t.Fatalf("makeArchive: got error %v, want none", err)
		}
		release[p.archiveName(version)] = &fstest.MapFile{Data: archive}
	}
	release[checksumFile] = &fstest.MapFile{Data: fakeChecksums(release)}
	return release
}

// fakeChecksums returns checksums.txt for the files of a release.
func fakeChecksums(release fstest.MapFS) []byte {
	var names []string
	for name := range release {
		if name != checksumFile && name != bundleFile {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var b bytes.Buffer
	for _, name := range names {
		sum := sha256.Sum256(release[name].Data)
		fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(sum[:]), name)
	}
	return b.Bytes()
}

// installScriptText returns install.sh of the repository.
func installScriptText(t *testing.T) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "..", installScript))
	if err != nil {
		t.Fatalf("read install.sh: got error %v, want none", err)
	}
	return content
}

// installWorld is what one run of the script sees: a home folder with
// start-up files of shells, a temporary folder, a folder of fake programs
// and one of linked programs of the machine, and the server of releases.
type installWorld struct {
	t       *testing.T
	home    string
	tmp     string
	fakes   string
	tools   string
	log     string
	extra   []string
	env     []string
	base    string
	mu      sync.Mutex
	visited []string
}

// startupFiles are start-up files of shells that the script must not
// change (DST-045, CLI-039).
func startupFiles() map[string]string {
	return map[string]string{
		".profile":      "# profile\n",
		".bashrc":       "# bashrc\n",
		".zshrc":        "# zshrc\n",
		".config/fish/": "",
	}
}

func newInstallWorld(t *testing.T, server releaseServer, omit []string) *installWorld {
	t.Helper()
	w := &installWorld{
		t: t, home: t.TempDir(), tmp: t.TempDir(), fakes: t.TempDir(), tools: t.TempDir(), log: t.TempDir(),
	}
	for name, content := range startupFiles() {
		file := filepath.Join(w.home, name)
		if strings.HasSuffix(name, "/") {
			mkdir(t, file)
			continue
		}
		writeFile(t, file, content, 0o644)
	}
	for _, name := range installTools() {
		if slices.Contains(omit, name) {
			continue
		}
		program, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if err := os.Symlink(program, filepath.Join(w.tools, name)); err != nil {
			t.Fatalf("link %s: got error %v, want none", name, err)
		}
	}
	w.fake("uname", "case $1 in\n-s) printf '%s\\n' \"$FAKE_UNAME_S\" ;;\n-m) printf '%s\\n' \"$FAKE_UNAME_M\" ;;\n*) exit 1 ;;\nesac\n")
	w.env = []string{"FAKE_UNAME_S=Linux", "FAKE_UNAME_M=x86_64", "FAKE_LOG=" + w.log}
	server.requests = func(path string) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.visited = append(w.visited, path)
	}
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)
	w.base = httpServer.URL
	return w
}

// fake writes a fake program.
func (w *installWorld) fake(name, body string) {
	w.t.Helper()
	writeFile(w.t, filepath.Join(w.fakes, name), "#!/bin/sh\n"+body, 0o755)
}

// requests returns the paths that the server was asked for.
func (w *installWorld) requests() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.visited)
}

// installResult is the outcome of one run.
type installResult struct {
	code           int
	stdout, stderr string
}

func (r installResult) String() string {
	return fmt.Sprintf("exit status %d, standard output:\n%s\nstandard error:\n%s", r.code, r.stdout, r.stderr)
}

// run runs the script with the shell. The argument --base-url comes first
// unless args hold one.
func (w *installWorld) run(shell installShell, script string, args ...string) installResult {
	w.t.Helper()
	if !slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--base-url") }) {
		args = append([]string{"--base-url", w.base}, args...)
	}
	ctx, cancel := context.WithTimeout(w.t.Context(), installTimeout)
	defer cancel()
	argv := append(append(slices.Clone(shell.argv[1:]), script), args...)
	cmd := exec.CommandContext(ctx, shell.argv[0], argv...) //nolint:gosec // The shell and the script of the test.
	cmd.Dir = w.home
	path := strings.Join(append(append([]string{w.fakes}, w.extra...), w.tools), string(os.PathListSeparator))
	cmd.Env = append([]string{"HOME=" + w.home, "TMPDIR=" + w.tmp, "PATH=" + path, "LC_ALL=C"}, w.env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	result := installResult{stdout: stdout.String(), stderr: stderr.String()}
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		result.code = exit.ExitCode()
	default:
		w.t.Fatalf("run the script: got error %v, want an exit status", err)
	}
	if ctx.Err() != nil {
		w.t.Fatalf("the script did not end within %s: %s", installTimeout, result)
	}
	return result
}

// snapshot returns the files below a folder with their modes and the
// checksums of their content.
func snapshot(t *testing.T, dir string) []string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(dir, path)
		line := fmt.Sprintf("%s %s", name, info.Mode())
		if info.Mode().IsRegular() {
			content, err := os.ReadFile(path) //nolint:gosec // A file of the test.
			if err != nil {
				return err
			}
			sum := sha256.Sum256(content)
			line += " " + hex.EncodeToString(sum[:8])
		}
		lines = append(lines, line)
		return nil
	})
	if err != nil {
		t.Fatalf("read %s: got error %v, want none", dir, err)
	}
	return lines
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // A folder of the test.
		t.Fatalf("create %s: got error %v, want none", dir, err)
	}
}

func writeFile(t *testing.T, file, content string, mode os.FileMode) {
	t.Helper()
	mkdir(t, filepath.Dir(file))
	if err := os.WriteFile(file, []byte(content), mode); err != nil {
		t.Fatalf("write %s: got error %v, want none", file, err)
	}
	if err := os.Chmod(file, mode); err != nil {
		t.Fatalf("chmod %s: got error %v, want none", file, err)
	}
}

// fakeCosign and fakeGH record their arguments and the files of their
// working folder in the folder FAKE_LOG and end with the status that a
// variable names.
const (
	fakeCosign = "{ printf '%s\\n' \"$@\" *; } >\"$FAKE_LOG/cosign\"\nexit \"${FAKE_COSIGN_STATUS:-0}\"\n"
	fakeGH     = "if [ \"$1 $2\" = \"auth status\" ]; then exit \"${FAKE_GH_AUTH:-0}\"; fi\n{ printf '%s\\n' \"$@\" *; } >\"$FAKE_LOG/gh\"\nexit \"${FAKE_GH_STATUS:-0}\"\n"
)

// installCase is one case of TestInstallScript.
type installCase struct {
	name string
	// latest is the latest release of the server, 1.3.0 unless set;
	// "none" stands for a repository without a release.
	latest string
	// change changes the releases that the server holds.
	change func(t *testing.T, releases map[string]fstest.MapFS)
	// omit names programs of the machine that the script does not find.
	omit []string
	// setup prepares the world before the run.
	setup func(w *installWorld)
	args  []string
	code  int
	// installed is the platform and version of the binary that the run
	// leaves in folder, "" for none.
	installed, folder string
	// changesNothing states that the home folder is the same after the
	// run, and that no archive was requested.
	changesNothing bool
	stdout, stderr []string
	// notStdout and notStderr are texts that the output must not hold.
	notStdout, notStderr []string
	check                func(t *testing.T, w *installWorld, r installResult)
}

// The install script on every platform and path of DST-045, with each
// shell that is installed.
//
// Spec: DST-045, DST-010
func TestInstallScript(t *testing.T) {
	t.Parallel()
	const (
		latest   = "1.3.0"
		older    = "1.2.0"
		local    = ".local/bin"
		checked  = "only the checksum of starshift_1.3.0_linux_amd64.tar.gz against checksums.txt of the same release was checked"
		notPath  = "is not on the PATH. Add it, for example with the line export PATH="
		cosignID = "https://github.com/brmnl/starshift/.github/workflows/release.yml@refs/tags/v1.3.0"
	)
	owned := func(manager, body string) func(w *installWorld) {
		return func(w *installWorld) {
			bin := filepath.Join(w.home, "system", "bin")
			writeFile(w.t, filepath.Join(bin, "starshift"), string(fakeBinary("1.0.0", "linux_amd64")), 0o755)
			w.extra = append(w.extra, bin)
			w.fake(manager, strings.ReplaceAll(body, "FILE", filepath.Join(bin, "starshift")))
		}
	}
	installedOlder := func(w *installWorld) {
		writeFile(w.t, filepath.Join(w.home, local, "starshift"), string(fakeBinary(older, "linux_amd64")), 0o755)
	}
	tests := []installCase{
		{
			name: "fresh_latest", installed: "1.3.0 linux_amd64", folder: local,
			stdout: []string{"Downloading starshift 1.3.0 for linux/amd64", "Created the folder", "Installed starshift 1.3.0 as"},
			stderr: []string{checked, notPath},
			check: func(t *testing.T, w *installWorld, _ installResult) {
				t.Helper()
				for _, p := range w.requests() {
					if strings.HasSuffix(p, bundleFile) {
						t.Errorf("requests: got %s, want no signature bundle without cosign", p)
					}
				}
				info, err := os.Stat(filepath.Join(w.home, local))
				if err != nil || info.Mode().Perm() != 0o755 {
					t.Errorf("the folder %s: got %v, %v, want the mode 0755", local, info, err)
				}
			},
		},
		{
			name: "darwin_arm64", installed: "1.3.0 darwin_arm64", folder: local,
			setup: func(w *installWorld) { w.env = append(w.env, "FAKE_UNAME_S=Darwin", "FAKE_UNAME_M=arm64") },
		},
		{
			name: "linux_aarch64", installed: "1.3.0 linux_arm64", folder: local,
			setup: func(w *installWorld) { w.env = append(w.env, "FAKE_UNAME_M=aarch64") },
		},
		{
			name: "darwin_under_rosetta", installed: "1.3.0 darwin_arm64", folder: local,
			setup: func(w *installWorld) {
				w.env = append(w.env, "FAKE_UNAME_S=Darwin", "FAKE_UNAME_M=x86_64")
				w.fake("sysctl", "[ \"$1 $2\" = \"-n sysctl.proc_translated\" ] && echo 1\n")
			},
		},
		{
			name: "darwin_x86_64", code: 1, changesNothing: true,
			setup: func(w *installWorld) {
				w.env = append(w.env, "FAKE_UNAME_S=Darwin", "FAKE_UNAME_M=x86_64")
				w.fake("sysctl", "echo 0\n")
			},
			stderr: []string{"starshift has no release for Darwin on x86_64. The releases are for Linux on amd64 and arm64 and for macOS on arm64."},
		},
		{
			name: "freebsd", code: 1, changesNothing: true,
			setup:  func(w *installWorld) { w.env = append(w.env, "FAKE_UNAME_S=FreeBSD", "FAKE_UNAME_M=amd64") },
			stderr: []string{"starshift has no release for FreeBSD on amd64."},
		},
		{
			name: "linux_armv7l", code: 1, changesNothing: true,
			setup:  func(w *installWorld) { w.env = append(w.env, "FAKE_UNAME_M=armv7l") },
			stderr: []string{"starshift has no release for Linux on armv7l."},
		},
		{
			name: "pinned_version", args: []string{"--version", older}, installed: "1.2.0 linux_amd64", folder: local,
			check: func(t *testing.T, w *installWorld, _ installResult) {
				t.Helper()
				if slices.Contains(w.requests(), "/releases/latest") {
					t.Errorf("requests: got %q, want none for the latest release", w.requests())
				}
			},
		},
		{name: "pinned_version_with_v", args: []string{"--version=v1.2.0"}, installed: "1.2.0 linux_amd64", folder: local},
		{
			name: "pinned_prerelease", args: []string{"--version", "1.4.0-rc.1"}, code: 2, changesNothing: true,
			stderr: []string{"--version 1.4.0-rc.1 is a pre-release. This script installs stable releases only"},
		},
		{
			name: "pinned_malformed", args: []string{"--version", "1.02.0"}, code: 2, changesNothing: true,
			stderr: []string{"--version 1.02.0 is no version of a release, such as 1.4.2"},
		},
		{
			name: "latest_is_a_prerelease", latest: "1.4.0-rc.1", code: 1, changesNothing: true,
			stderr: []string{"the latest release is v1.4.0-rc.1, which is no stable version X.Y.Z. Nothing was installed."},
		},
		{
			name: "no_release", latest: "none", code: 1, changesNothing: true,
			stderr: []string{"/releases/latest leads to", "which is no release. Nothing was installed."},
		},
		{
			name: "unknown_version", args: []string{"--version", "9.9.9"}, code: 1, changesNothing: true,
			stderr: []string{"starshift_9.9.9_linux_amd64.tar.gz could not be downloaded from"},
		},
		{
			name: "changed_archive", code: 1, changesNothing: true,
			change: func(_ *testing.T, releases map[string]fstest.MapFS) {
				archive := releases[latest]["starshift_1.3.0_linux_amd64.tar.gz"]
				changed := slices.Clone(archive.Data)
				changed[len(changed)/2] ^= 1
				releases[latest]["starshift_1.3.0_linux_amd64.tar.gz"] = &fstest.MapFile{Data: changed}
			},
			stderr: []string{"starshift_1.3.0_linux_amd64.tar.gz has the SHA-256 checksum", "and checksums.txt of the release v1.3.0 states"},
		},
		{
			name: "binary_of_another_version", code: 1, changesNothing: true,
			change: func(t *testing.T, releases map[string]fstest.MapFS) {
				t.Helper()
				archive, err := makeArchive(time.Unix(1_800_000_000, 0), []archiveFile{
					{name: binaryName, mode: 0o755, content: fakeBinary("1.2.9", "linux_amd64")},
				})
				if err != nil {
					t.Fatalf("makeArchive: got error %v, want none", err)
				}
				releases[latest]["starshift_1.3.0_linux_amd64.tar.gz"] = &fstest.MapFile{Data: archive}
				releases[latest][checksumFile] = &fstest.MapFile{Data: fakeChecksums(releases[latest])}
			},
			stderr: []string{"the binary of starshift_1.3.0_linux_amd64.tar.gz reports the version '1.2.9', not 1.3.0. Nothing was installed."},
		},
		{
			name: "archive_not_listed", code: 1, changesNothing: true,
			change: func(_ *testing.T, releases map[string]fstest.MapFS) {
				var kept []string
				for line := range strings.Lines(string(releases[latest][checksumFile].Data)) {
					if !strings.Contains(line, "linux_amd64.tar.gz") {
						kept = append(kept, line)
					}
				}
				releases[latest][checksumFile] = &fstest.MapFile{Data: []byte(strings.Join(kept, ""))}
			},
			stderr: []string{"checksums.txt of the release v1.3.0 has no line for starshift_1.3.0_linux_amd64.tar.gz"},
		},
		{
			name: "cosign_verifies", installed: "1.3.0 linux_amd64", folder: local,
			setup:     func(w *installWorld) { w.fake("cosign", fakeCosign); w.fake("gh", fakeGH) },
			stdout:    []string{"Verified the signature of checksums.txt with cosign and the checksum of starshift_1.3.0_linux_amd64.tar.gz."},
			notStderr: []string{checked},
			check: func(t *testing.T, w *installWorld, _ installResult) {
				t.Helper()
				got := readLog(t, w, "cosign")
				want := []string{
					"verify-blob", "checksums.txt", "--bundle", "checksums.txt.sigstore.json",
					"--certificate-identity", cosignID,
					"--certificate-oidc-issuer", "https://token.actions.githubusercontent.com",
					// The files of the working folder.
					"checksums.txt", "checksums.txt.sigstore.json", "starshift_1.3.0_linux_amd64.tar.gz",
				}
				if !slices.Equal(got, want) {
					t.Errorf("cosign: got the arguments and files %q, want %q", got, want)
				}
				if _, err := os.Stat(filepath.Join(w.log, "gh")); err == nil {
					t.Errorf("gh: got a run, want none when cosign verified")
				}
			},
		},
		{
			name: "cosign_fails", code: 1, changesNothing: true,
			setup: func(w *installWorld) {
				w.fake("cosign", fakeCosign)
				w.env = append(w.env, "FAKE_COSIGN_STATUS=1")
			},
			stderr: []string{"cosign could not verify the signature of checksums.txt of the release v1.3.0. Nothing was installed."},
		},
		{
			name: "gh_verifies", installed: "1.3.0 linux_amd64", folder: local,
			setup:     func(w *installWorld) { w.fake("gh", fakeGH) },
			stdout:    []string{"Verified the checksum and the provenance of starshift_1.3.0_linux_amd64.tar.gz with gh."},
			notStderr: []string{checked},
			check: func(t *testing.T, w *installWorld, _ installResult) {
				t.Helper()
				got := readLog(t, w, "gh")
				want := []string{
					"attestation", "verify", "starshift_1.3.0_linux_amd64.tar.gz", "--repo", "brmnl/starshift",
					"--signer-workflow", "brmnl/starshift/.github/workflows/release.yml", "--source-ref", "refs/tags/v1.3.0",
					"checksums.txt", "starshift_1.3.0_linux_amd64.tar.gz",
				}
				if !slices.Equal(got, want) {
					t.Errorf("gh: got the arguments and files %q, want %q", got, want)
				}
			},
		},
		{
			name: "gh_fails", code: 1, changesNothing: true,
			setup: func(w *installWorld) {
				w.fake("gh", fakeGH)
				w.env = append(w.env, "FAKE_GH_STATUS=1")
			},
			stderr: []string{"gh could not verify the provenance of starshift_1.3.0_linux_amd64.tar.gz. Nothing was installed."},
		},
		{
			name: "gh_not_logged_in", installed: "1.3.0 linux_amd64", folder: local,
			setup: func(w *installWorld) {
				w.fake("gh", fakeGH)
				w.env = append(w.env, "FAKE_GH_AUTH=1")
			},
			stderr: []string{"gh is installed and not logged in, so it cannot verify the provenance of the archive.", checked},
		},
		{
			name: "prefix", installed: "1.3.0 linux_amd64", folder: "opt/bin",
			setup: func(w *installWorld) { w.extra = append(w.extra, filepath.Join(w.home, "opt", "bin")) },
			args:  []string{"--prefix", "PREFIX"}, notStderr: []string{notPath},
		},
		{
			name: "prefix_relative", args: []string{"--prefix", "opt"}, code: 2, changesNothing: true,
			stderr: []string{"--prefix opt is no absolute path"},
		},
		{
			name: "folder_on_the_path", installed: "1.3.0 linux_amd64", folder: local,
			setup:     func(w *installWorld) { w.extra = append(w.extra, filepath.Join(w.home, local)) },
			notStderr: []string{notPath},
		},
		{
			name: "update", installed: "1.3.0 linux_amd64", folder: local, setup: installedOlder,
			stdout: []string{"from 1.2.0 to 1.3.0."},
		},
		{
			name: "up_to_date", installed: "1.3.0 linux_amd64", folder: local, changesNothing: true,
			setup: func(w *installWorld) {
				writeFile(w.t, filepath.Join(w.home, local, "starshift"), string(fakeBinary(latest, "linux_amd64")), 0o755)
			},
			stdout: []string{"starshift 1.3.0 in", "is up to date. Nothing was changed."},
		},
		{
			name: "dpkg", code: 1, changesNothing: true,
			setup:  owned("dpkg", "[ \"$1 $2\" = \"-S FILE\" ]\n"),
			stderr: []string{"is installed by dpkg (version 1.0.0). This script changes nothing that a package manager installed.", "install it as root with: apt install ./starshift_1.3.0_amd64.deb"},
		},
		{
			name: "rpm", code: 1, changesNothing: true,
			setup:  owned("rpm", "[ \"$1 $2\" = \"-qf FILE\" ]\n"),
			stderr: []string{"is installed by rpm (version 1.0.0)", "dnf install ./starshift-1.3.0-1.x86_64.rpm"},
		},
		{
			name: "pacman", code: 1, changesNothing: true,
			setup:  owned("pacman", "[ \"$1 $2\" = \"-Qo FILE\" ]\n"),
			stderr: []string{"is installed by pacman (version 1.0.0)", "update the package starshift-bin of the Arch User Repository"},
		},
		{
			name: "homebrew", code: 1, changesNothing: true,
			setup: func(w *installWorld) {
				cellar := filepath.Join(w.home, "brew", "Cellar", "starshift", "1.0.0", "bin", "starshift")
				writeFile(w.t, cellar, string(fakeBinary("1.0.0", "darwin_arm64")), 0o755)
				bin := filepath.Join(w.home, "brew", "bin")
				mkdir(w.t, bin)
				if err := os.Symlink("../Cellar/starshift/1.0.0/bin/starshift", filepath.Join(bin, "starshift")); err != nil {
					w.t.Fatalf("link: got error %v, want none", err)
				}
				w.extra = append(w.extra, bin)
			},
			stderr: []string{"is installed by Homebrew (version 1.0.0)", "brew upgrade brmnl/tap/starshift"},
		},
		{
			name: "managed_and_up_to_date", changesNothing: true,
			setup: func(w *installWorld) {
				owned("dpkg", "[ \"$1 $2\" = \"-S FILE\" ]\n")(w)
				writeFile(w.t, filepath.Join(w.home, "system", "bin", "starshift"), string(fakeBinary(latest, "linux_amd64")), 0o755)
			},
			stdout: []string{"is installed by dpkg and up to date. Nothing was changed."},
		},
		{
			name: "another_starshift_first", installed: "1.3.0 linux_amd64", folder: local,
			setup: func(w *installWorld) {
				other := filepath.Join(w.home, "other")
				writeFile(w.t, filepath.Join(other, "starshift"), string(fakeBinary("1.0.0", "linux_amd64")), 0o755)
				w.fake("dpkg", "exit 1\n")
				w.extra = append(w.extra, other, filepath.Join(w.home, local))
			},
			stderr: []string{"/other/starshift before", "Remove the other one, or put"},
		},
		{
			name: "help", args: []string{"--help"}, changesNothing: true,
			stdout: []string{"Usage: sh install.sh [options]", "--version X.Y.Z", "--prefix DIR", "--quiet", "--base-url URL    For tests only"},
			check: func(t *testing.T, w *installWorld, _ installResult) {
				t.Helper()
				if got := w.requests(); len(got) != 0 {
					t.Errorf("requests: got %q, want none", got)
				}
			},
		},
		{name: "unknown_option", args: []string{"--yes"}, code: 2, changesNothing: true, stderr: []string{"unknown option or argument: --yes"}},
		{name: "option_without_value", args: []string{"--prefix"}, code: 2, changesNothing: true, stderr: []string{"--prefix needs a value"}},
		{
			name: "quiet", args: []string{"--quiet"}, installed: "1.3.0 linux_amd64", folder: local,
			check: func(t *testing.T, _ *installWorld, r installResult) {
				t.Helper()
				if r.stdout != "" {
					t.Errorf("standard output: got %q, want none with --quiet", r.stdout)
				}
			},
		},
		{
			name: "base_url_without_https", args: []string{"--base-url", "http://192.0.2.1:8080"}, code: 2, changesNothing: true,
			stderr: []string{"starts neither with https:// nor with http://127.0.0.1 or http://[::1]"},
		},
		{
			name: "base_url_with_user", args: []string{"--base-url", "http://127.0.0.1:1@192.0.2.1/"}, code: 2, changesNothing: true,
			stderr: []string{"holds a user name"},
		},
		{
			name: "program_missing", omit: []string{"curl", "gzip"}, code: 1, changesNothing: true,
			stderr: []string{"these programs are needed and missing: curl gzip. Nothing was installed."},
		},
	}
	shells := installShells(t)
	for _, tt := range tests {
		for _, shell := range shells {
			t.Run(tt.name+"/"+shell.name, func(t *testing.T) {
				t.Parallel()
				runInstallCase(t, tt, shell)
			})
		}
	}
}

func runInstallCase(t *testing.T, tt installCase, shell installShell) {
	t.Helper()
	releases := map[string]fstest.MapFS{}
	for _, v := range []string{"1.2.0", "1.3.0", "1.4.0-rc.1"} {
		releases[v] = fakeRelease(t, v)
	}
	if tt.change != nil {
		tt.change(t, releases)
	}
	server := releaseServer{latest: "1.3.0", releases: map[string]fs.FS{}}
	switch tt.latest {
	case "":
	case "none":
		server.latest = ""
	default:
		server.latest = tt.latest
	}
	for v, files := range releases {
		server.releases[v] = files
	}
	w := newInstallWorld(t, server, tt.omit)
	if tt.setup != nil {
		tt.setup(w)
	}
	if shell.name == "busybox" {
		busyboxOrSkip(t, w, tt.omit)
	}
	args := slices.Clone(tt.args)
	for i, a := range args {
		if a == "PREFIX" {
			args[i] = filepath.Join(w.home, "opt")
		}
	}
	script := filepath.Join(t.TempDir(), installScript)
	writeFile(t, script, string(installScriptText(t)), 0o644)
	before := snapshot(t, w.home)
	var inode os.FileInfo
	if tt.folder != "" {
		inode, _ = os.Stat(filepath.Join(w.home, tt.folder, "starshift"))
	}

	r := w.run(shell, script, args...)

	if r.code != tt.code {
		t.Errorf("got %s\nwant the exit status %d", r, tt.code)
	}
	for _, s := range tt.stdout {
		if !strings.Contains(r.stdout, s) {
			t.Errorf("standard output: got\n%s\nwant it to hold %q", r.stdout, s)
		}
	}
	for _, s := range tt.stderr {
		if !strings.Contains(r.stderr, s) {
			t.Errorf("standard error: got\n%s\nwant it to hold %q", r.stderr, s)
		}
	}
	for _, s := range tt.notStdout {
		if strings.Contains(r.stdout, s) {
			t.Errorf("standard output: got\n%s\nwant it not to hold %q", r.stdout, s)
		}
	}
	for _, s := range tt.notStderr {
		if strings.Contains(r.stderr, s) {
			t.Errorf("standard error: got\n%s\nwant it not to hold %q", r.stderr, s)
		}
	}
	if tt.installed != "" {
		version, platform, _ := strings.Cut(tt.installed, " ")
		binary := filepath.Join(w.home, tt.folder, "starshift")
		content, err := os.ReadFile(binary) //nolint:gosec // A file of the test.
		if err != nil || !bytes.Equal(content, fakeBinary(version, platform)) {
			t.Errorf("%s: got %q, %v, want the binary of %s for %s unchanged", binary, content, err, version, platform)
		}
		if info, err := os.Stat(binary); err != nil || info.Mode().Perm() != 0o755 {
			t.Errorf("%s: got %v, %v, want the mode 0755", binary, info, err)
		}
		entries, _ := os.ReadDir(filepath.Dir(binary))
		for _, e := range entries {
			if e.Name() != "starshift" {
				t.Errorf("%s: got the file %s, want no file beside the binary", filepath.Dir(binary), e.Name())
			}
		}
		// A replaced binary is a new file that took the place of the old
		// one by a rename, not the old file written again.
		if after, err := os.Stat(binary); inode != nil && err == nil {
			if tt.changesNothing && !os.SameFile(inode, after) {
				t.Errorf("%s: got a new file, want the binary left as it was", binary)
			}
			if !tt.changesNothing && os.SameFile(inode, after) {
				t.Errorf("%s: got the old file written again, want a new file renamed into its place", binary)
			}
		}
	}
	if tt.changesNothing {
		if after := snapshot(t, w.home); !slices.Equal(after, before) {
			t.Errorf("the home folder: got\n%s\nwant it unchanged\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
		}
		for _, p := range w.requests() {
			if strings.HasSuffix(p, ".tar.gz") && tt.code == 0 {
				t.Errorf("requests: got %s, want no download when nothing changes", p)
			}
		}
	}
	// The start-up files of shells are the same in every case.
	for name, content := range startupFiles() {
		if strings.HasSuffix(name, "/") {
			continue
		}
		got, err := os.ReadFile(filepath.Join(w.home, name)) //nolint:gosec // A file of the test.
		if err != nil || string(got) != content {
			t.Errorf("%s: got %q, %v, want it unchanged", name, got, err)
		}
	}
	// The temporary folder is removed in every case.
	if entries, err := os.ReadDir(w.tmp); err != nil || len(entries) != 0 {
		t.Errorf("TMPDIR: got %v, %v, want it empty after the run", entries, err)
	}
	if tt.check != nil {
		tt.check(t, w, r)
	}
}

// busyboxOrSkip skips a case that the sh of BusyBox cannot run as the
// test means it: that shell starts its own applet in place of a program of
// the same name on the PATH where it has one, so a fake of such a name, a
// program left out that it holds, and a platform other than that of the
// machine are not seen by the script.
func busyboxOrSkip(t *testing.T, w *installWorld, omit []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), installTimeout)
	defer cancel()
	list, err := exec.CommandContext(ctx, "busybox", "--list").Output()
	if err != nil {
		t.Fatalf("busybox --list: got error %v, want the list of applets", err)
	}
	applets := strings.Fields(string(list))
	if runtime.GOOS+"/"+runtime.GOARCH != "linux/amd64" && slices.Contains(applets, "uname") {
		t.Skip("the uname of BusyBox names the platform of the machine, and the cases expect linux/amd64")
	}
	entries, err := os.ReadDir(w.fakes)
	if err != nil {
		t.Fatalf("read the fakes: got error %v, want none", err)
	}
	names := slices.Clone(omit)
	for _, e := range entries {
		if e.Name() != "uname" {
			names = append(names, e.Name())
		}
	}
	for _, name := range names {
		if slices.Contains(applets, name) {
			t.Skipf("BusyBox runs its applet %s in place of the program that the case sets", name)
		}
	}
	for _, v := range w.env {
		if strings.HasPrefix(v, "FAKE_UNAME_") && v != "FAKE_UNAME_S=Linux" && v != "FAKE_UNAME_M=x86_64" {
			t.Skip("the uname of BusyBox names the platform of the machine")
		}
	}
}

// readLog returns the lines that a fake program wrote.
func readLog(t *testing.T, w *installWorld, name string) []string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(w.log, name)) //nolint:gosec // A file of the test.
	if err != nil {
		t.Fatalf("the record of %s: got error %v, want one", name, err)
	}
	return strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
}

// Running the script twice installs once and then changes nothing; so
// does a run with the installed version pinned.
//
// Spec: DST-045
func TestInstallScript_Twice(t *testing.T) {
	t.Parallel()
	for _, shell := range installShells(t) {
		t.Run(shell.name, func(t *testing.T) {
			t.Parallel()
			w := newInstallWorld(t, releaseServer{latest: "1.3.0", releases: map[string]fs.FS{"1.3.0": fakeRelease(t, "1.3.0")}}, nil)
			script := filepath.Join(t.TempDir(), installScript)
			writeFile(t, script, string(installScriptText(t)), 0o644)
			if r := w.run(shell, script); r.code != 0 {
				t.Fatalf("first run: got %s, want the exit status 0", r)
			}
			binary := filepath.Join(w.home, ".local", "bin", "starshift")
			first, err := os.Stat(binary)
			if err != nil {
				t.Fatalf("first run: got error %v, want the binary", err)
			}
			for _, args := range [][]string{nil, {"--version", "1.3.0"}} {
				r := w.run(shell, script, args...)
				if r.code != 0 || !strings.Contains(r.stdout, "is up to date. Nothing was changed.") {
					t.Errorf("run with %q: got %s, want the exit status 0 and the statement that it is up to date", args, r)
				}
				if again, err := os.Stat(binary); err != nil || !os.SameFile(first, again) || again.ModTime() != first.ModTime() {
					t.Errorf("run with %q: got %v, %v, want the binary left as it was", args, again, err)
				}
			}
		})
	}
}

// As root the script installs into /usr/local/bin. The test runs it with
// a fake id and expects the refusal for a folder that it cannot write, so
// it never writes there; it is skipped where the folder can be written.
//
// Spec: DST-045
func TestInstallScript_Root(t *testing.T) {
	t.Parallel()
	if err := writable("/usr/local/bin"); err == nil {
		t.Skip("/usr/local/bin can be written by the account of the test")
	}
	shell := installShells(t)[0]
	w := newInstallWorld(t, releaseServer{latest: "1.3.0", releases: map[string]fs.FS{"1.3.0": fakeRelease(t, "1.3.0")}}, []string{"id"})
	w.fake("id", "[ \"$1\" = -u ] && echo 0\n")
	script := filepath.Join(t.TempDir(), installScript)
	writeFile(t, script, string(installScriptText(t)), 0o644)
	r := w.run(shell, script)
	if r.code != 1 || !strings.Contains(r.stderr, "the folder /usr/local/bin cannot be written by this account") {
		t.Errorf("got %s, want the exit status 1 and the refusal for /usr/local/bin", r)
	}
}

// writable returns nil when the account can create a file in dir.
func writable(dir string) error {
	f, err := os.CreateTemp(dir, ".starshift-test-*")
	if err != nil {
		return err
	}
	name := f.Name()
	return errors.Join(f.Close(), os.Remove(name))
}

// Over HTTPS the script installs, and a redirect to an address of plain
// HTTP is not followed. curl takes the certificate authority of the test
// server from CURL_CA_BUNDLE.
//
// Spec: DST-045
func TestInstallScript_HTTPS(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the certificate authority of the test is given to curl through CURL_CA_BUNDLE, which the curl of Linux reads (F-1146)")
	}
	plain := httptest.NewServer(releaseServer{latest: "1.3.0", releases: map[string]fs.FS{"1.3.0": fakeRelease(t, "1.3.0")}})
	t.Cleanup(plain.Close)
	tests := []struct {
		name    string
		handler http.Handler
		code    int
		stderr  string
	}{
		{name: "https", handler: releaseServer{latest: "1.3.0", releases: map[string]fs.FS{"1.3.0": fakeRelease(t, "1.3.0")}}},
		{
			name: "redirect_to_http",
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, plain.URL+r.URL.Path, http.StatusFound) //nolint:gosec // The redirect to the plain server of the test is the case.
			}),
			code: 1, stderr: "the latest release could not be found at",
		},
	}
	shell := installShells(t)[0]
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewTLSServer(tt.handler)
			t.Cleanup(server.Close)
			w := newInstallWorld(t, releaseServer{}, nil)
			ca := filepath.Join(t.TempDir(), "ca.pem")
			writeFile(t, ca, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})), 0o644)
			w.env = append(w.env, "CURL_CA_BUNDLE="+ca)
			script := filepath.Join(t.TempDir(), installScript)
			writeFile(t, script, string(installScriptText(t)), 0o644)
			r := w.run(shell, script, "--base-url", server.URL)
			if r.code != tt.code || !strings.Contains(r.stderr, tt.stderr) {
				t.Errorf("got %s, want the exit status %d and %q", r, tt.code, tt.stderr)
			}
			_, err := os.Stat(filepath.Join(w.home, ".local", "bin", "starshift"))
			if installed := err == nil; installed != (tt.code == 0) {
				t.Errorf("the binary: got error %v, want it installed only when the run succeeds", err)
			}
		})
	}
}

// A download of the script that was cut off runs nothing: it makes no
// request and creates no file, at whatever line it ends before the last.
//
// Spec: DST-045
func TestInstallScript_CutOff(t *testing.T) {
	t.Parallel()
	text := string(installScriptText(t))
	last := strings.LastIndex(strings.TrimSuffix(text, "\n"), "\n")
	if !strings.HasPrefix(text[last+1:], "main \"$@\"") {
		t.Fatalf("install.sh: got the last line %q, want the call of main", text[last+1:])
	}
	shell := installShells(t)[0]
	w := newInstallWorld(t, releaseServer{latest: "1.3.0", releases: map[string]fs.FS{"1.3.0": fakeRelease(t, "1.3.0")}}, nil)
	before := snapshot(t, w.home)
	dir := t.TempDir()
	const steps = 40
	for i := 1; i <= steps; i++ {
		end := last * i / steps
		script := filepath.Join(dir, fmt.Sprintf("cut-%d.sh", i))
		writeFile(t, script, text[:end], 0o644)
		w.run(shell, script)
	}
	if got := w.requests(); len(got) != 0 {
		t.Errorf("requests: got %q, want none from a script that was cut off", got)
	}
	if after := snapshot(t, w.home); !slices.Equal(after, before) {
		t.Errorf("the home folder: got\n%s\nwant it unchanged\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
}

// ShellCheck finds nothing in the script, where it is installed. The job
// "workflows" of CI runs it as well (DST-045).
//
// Spec: DST-045
func TestInstallScript_ShellCheck(t *testing.T) {
	t.Parallel()
	program, err := exec.LookPath("shellcheck")
	if err != nil {
		t.Skip("shellcheck is not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), installTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, program, "--", filepath.Join("..", "..", "..", installScript)).CombinedOutput() //nolint:gosec // The script of the repository.
	if err != nil {
		t.Errorf("shellcheck: got %v and\n%s\nwant no finding", err, output)
	}
}
