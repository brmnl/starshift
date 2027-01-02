//go:build integration

package script

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/testserver"
)

// The tests of the setup script run it on the distributions of Tier 1
// (DST-019), each in a container that the test starts on the Docker Engine
// of this machine. A container stands for a server on which an
// administrator runs the saved script as root. Every container carries a
// name that begins with "starshift-setup-" and is removed when its test
// ends.

const (
	setupContainerPrefix = "starshift-setup-"

	// setupTestDir holds what a test places in a container: the saved
	// script, stand-ins and notes of stand-ins.
	setupTestDir = "/opt/starshift-test"
	// setupSavedScript is the saved script in a container.
	setupSavedScript = setupTestDir + "/setup.sh"

	setupCommandTimeout = 2 * time.Minute
	setupInstallTimeout = 15 * time.Minute
	setupRemoveTimeout  = time.Minute
)

// setupImage is one distribution of Tier 1 as an image.
type setupImage struct {
	// name names the distribution in the names of the tests.
	name string
	// reference is the image with the digest of its index for all
	// platforms.
	reference string
	// id and codename are the distribution and its release name, as
	// /etc/os-release states them.
	id, codename string
}

// tierOneImages returns the images of the distributions of Tier 1
// (DST-019). The digests were read from the registry on 30 December 2026
// with "docker buildx imagetools inspect debian:13", and likewise for
// ubuntu:24.04 and ubuntu:26.04: the line "Digest" names the index of the
// tag for all platforms. To change a digest, read it in the same way.
func tierOneImages(t *testing.T) []setupImage {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatalf("the docker program: got %v, want it installed for the integration tests", err)
	}
	return []setupImage{
		{"debian-13", "debian:13@sha256:db311a288aef4e4e0a3c2c1de9a948150774c7a16ac449fc117c899faff8902c", "debian", "trixie"},
		{"ubuntu-24.04", "ubuntu:24.04@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09", "ubuntu", "noble"},
		{"ubuntu-26.04", "ubuntu:26.04@sha256:a8417def3fc37c2d8cf513fe69ef871d415a45a27847779fae461c5047710edd", "ubuntu", "resolute"},
	}
}

// outcome is what a program in a container left behind.
type outcome struct {
	status int
	stdout string
	stderr string
}

// String returns the outcome for a failure message.
func (o outcome) String() string {
	return fmt.Sprintf("status %d\nstandard output:\n%s\nstandard error:\n%s", o.status, o.stdout, o.stderr)
}

// lineWith returns the first line of the text that begins with the
// prefix, or the empty string.
func lineWith(text, prefix string) string {
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}

// dockerProgram runs the docker program of this machine with an argument
// list, an environment of its own and a deadline. No shell is involved.
// A program that ends with a status other than zero is no error.
func dockerProgram(ctx context.Context, timeout time.Duration, stdin []byte, args ...string) (outcome, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...) //nolint:gosec // The program is a fixed name. The arguments are constants, names that the tests generate and texts of the tests.
	for _, name := range []string{"PATH", "HOME", "XDG_RUNTIME_DIR", "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	out := outcome{stdout: stdout.String(), stderr: stderr.String()}
	var exited *exec.ExitError
	switch {
	case err == nil:
		return out, nil
	case errors.As(err, &exited) && exited.ExitCode() >= 0 && ctx.Err() == nil:
		out.status = exited.ExitCode()
		return out, nil
	default:
		return out, fmt.Errorf("docker %s: %w\n%s", args[0], err, out.stderr)
	}
}

// setupContainer is a container that stands for a server.
type setupContainer struct {
	t    *testing.T
	name string
}

// startSetupContainer starts a container of the image, which does
// nothing by itself, and removes it when the test ends. The options are
// further options of "docker run".
func startSetupContainer(ctx context.Context, t *testing.T, image setupImage, options ...string) *setupContainer {
	t.Helper()
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatalf("random name: got %v, want no error", err)
	}
	c := &setupContainer{t: t, name: setupContainerPrefix + hex.EncodeToString(random)}

	// A start that fails can leave a container behind, so the removal is
	// registered first. The context of a test is cancelled before its
	// clean-up runs, so the removal has a deadline of its own.
	t.Cleanup(func() {
		out, err := dockerProgram(context.WithoutCancel(ctx), setupRemoveTimeout, nil, "container", "rm", "--force", "--volumes", "--", c.name)
		if err != nil || out.status != 0 {
			t.Errorf("remove the container %s: got %v and %s, want it removed", c.name, err, out)
		}
	})
	args := []string{"--detach", "--init", "--name", c.name, "--hostname", c.name}
	args = append(args, options...)
	args = append(args, "--", image.reference, "sleep", "86400")
	if _, err := testserver.Create(ctx, t, setupInstallTimeout, "run", args...); err != nil {
		t.Fatalf("start a container of %s: got %v, want it started", image.reference, err)
	}
	c.run(ctx, "mkdir", "-p", "--", setupTestDir)
	return c
}

// execOptions are the options of one program in a container.
type execOptions struct {
	// stdin is the standard input of the program.
	stdin []byte
	// env holds variables of the form NAME=value for the program.
	env []string
	// detach starts the program and does not wait for it.
	detach bool
	// timeout replaces setupCommandTimeout when it is not zero.
	timeout time.Duration
	// user is the account that runs the program, in the place of root.
	user string
}

// exec runs a program in the container, as root unless the options name
// another account, and returns its outcome.
func (c *setupContainer) exec(ctx context.Context, options execOptions, program string, args ...string) outcome {
	c.t.Helper()
	command := []string{"container", "exec"}
	if options.stdin != nil {
		command = append(command, "--interactive")
	}
	if options.user != "" {
		command = append(command, "--user", options.user)
	}
	if options.detach {
		command = append(command, "--detach")
	}
	for _, variable := range options.env {
		command = append(command, "--env", variable)
	}
	command = append(command, "--", c.name, program)
	command = append(command, args...)
	timeout := setupCommandTimeout
	if options.timeout != 0 {
		timeout = options.timeout
	}
	out, err := dockerProgram(ctx, timeout, options.stdin, command...)
	if err != nil {
		c.t.Fatalf("%s in the container: got %v, want it to run to its end", program, err)
	}
	return out
}

// run runs a program in the container that must succeed, and returns its
// standard output.
func (c *setupContainer) run(ctx context.Context, program string, args ...string) string {
	c.t.Helper()
	out := c.exec(ctx, execOptions{timeout: setupInstallTimeout}, program, args...)
	if out.status != 0 {
		c.t.Fatalf("%s %s in the container: got %s, want status 0", program, strings.Join(args, " "), out)
	}
	return out.stdout
}

// sh runs a constant text under the shell of the container, with
// arguments that the text reads as "$1" and so on. It must succeed.
func (c *setupContainer) sh(ctx context.Context, text string, args ...string) string {
	c.t.Helper()
	return c.run(ctx, "sh", append([]string{"-c", text, "sh"}, args...)...)
}

// write writes a file in the container, with the mode in octal form.
func (c *setupContainer) write(ctx context.Context, path, mode, content string) {
	c.t.Helper()
	out := c.exec(ctx, execOptions{stdin: []byte(content)}, "sh", "-c",
		`mkdir -p -- "$(dirname -- "$1")" && cat >"$1" && chmod -- "$2" "$1"`, "sh", path, mode)
	if out.status != 0 {
		c.t.Fatalf("write %s in the container: got %s, want status 0", path, out)
	}
}

// exists reports whether the path exists in the container, also as a
// symbolic link that leads nowhere.
func (c *setupContainer) exists(ctx context.Context, path string) bool {
	c.t.Helper()
	return c.exec(ctx, execOptions{}, "sh", "-c", `[ -e "$1" ] || [ -L "$1" ]`, "sh", path).status == 0
}

// read returns the content of a file in the container.
func (c *setupContainer) read(ctx context.Context, path string) string {
	c.t.Helper()
	return c.run(ctx, "cat", "--", path)
}

// rights returns the user, the group, the mode and the kind of a path in
// the container, as "root docker 2770 directory".
func (c *setupContainer) rights(ctx context.Context, path string) string {
	c.t.Helper()
	return strings.TrimSpace(c.run(ctx, "stat", "-c", "%U %G %a %F", "--", path))
}

// How a test runs the setup script.
const (
	// asSavedFile runs the saved script with sh, as an administrator does.
	asSavedFile = iota
	// asInput sends the script to the shell of Shell on standard input,
	// as "server setup --apply" does.
	asInput
)

// setup runs a setup script in the container as root and returns its
// outcome.
func (c *setupContainer) setup(ctx context.Context, s Script, how int, env []string, args ...string) outcome {
	c.t.Helper()
	options := execOptions{env: env, timeout: setupInstallTimeout}
	if how == asInput {
		options.stdin = []byte(s.Text())
		shell := Shell()
		return c.exec(ctx, options, shell[0], shell[1:]...)
	}
	c.write(ctx, setupSavedScript, "0644", s.Text())
	return c.exec(ctx, options, "sh", append([]string{setupSavedScript}, args...)...)
}

// packages returns the installed packages of the container with their
// versions.
func (c *setupContainer) packages(ctx context.Context) map[string]string {
	c.t.Helper()
	installed := map[string]string{}
	listing := c.run(ctx, "dpkg-query", "-W", "-f", "${Package} ${Version} ${db:Status-Abbrev}\n")
	for line := range strings.SplitSeq(listing, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[2] == "ii" {
			installed[fields[0]] = fields[1]
		}
	}
	if len(installed) == 0 {
		c.t.Fatalf("installed packages: got none, want the packages of the image")
	}
	return installed
}

// packageChanges compares two lists of installed packages. It returns the
// packages that were added as "name=version", and those that were removed
// or have another version, each in ascending order.
func packageChanges(before, after map[string]string) (added, changed []string) {
	for name, version := range after {
		if _, was := before[name]; !was {
			added = append(added, name+"="+version)
		}
	}
	for name, version := range before {
		switch now, is := after[name]; {
		case !is:
			changed = append(changed, name+" was removed")
		case now != version:
			changed = append(changed, name+" changed from "+version+" to "+now)
		}
	}
	sort.Strings(added)
	sort.Strings(changed)
	return added, changed
}

// historyLog is the log in which the package manager notes every command
// that changed a package.
const historyLog = "/var/log/apt/history.log"

// history returns the log of the package manager. An image may carry the
// log of its own build.
func (c *setupContainer) history(ctx context.Context) string {
	c.t.Helper()
	if !c.exists(ctx, historyLog) {
		return ""
	}
	return c.read(ctx, historyLog)
}

// commandsSince returns the command lines that the package manager noted
// after the log had the given content.
func (c *setupContainer) commandsSince(ctx context.Context, before string) []string {
	c.t.Helper()
	now := c.history(ctx)
	if !strings.HasPrefix(now, before) {
		c.t.Fatalf("log of the package manager: got a log that does not continue the earlier one, want it appended to")
	}
	var commands []string
	for line := range strings.SplitSeq(now[len(before):], "\n") {
		if command, ok := strings.CutPrefix(line, "Commandline: "); ok {
			commands = append(commands, command)
		}
	}
	return commands
}

// etcFiles returns the files and symbolic links below /etc of the
// container, each with the digest of its content or with its target.
func (c *setupContainer) etcFiles(ctx context.Context) map[string]string {
	c.t.Helper()
	found := map[string]string{}
	listing := c.sh(ctx, `find /etc -xdev -type f -exec sha256sum -- {} + && find /etc -xdev -type l -printf 'link:%l  %p\n'`)
	for line := range strings.SplitSeq(listing, "\n") {
		if content, path, ok := strings.Cut(line, "  "); ok {
			found[path] = content
		}
	}
	return found
}

// fileChanges returns the paths that were added, removed or changed
// between two results of files, in ascending order.
func fileChanges(before, after map[string]string) []string {
	var changed []string
	for path, content := range after {
		if was, existed := before[path]; !existed || was != content {
			changed = append(changed, path)
		}
	}
	for path := range before {
		if _, exists := after[path]; !exists {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}

// entries returns the names in a directory of the container, in
// ascending order.
func (c *setupContainer) entries(ctx context.Context, directory string) []string {
	c.t.Helper()
	names := strings.Fields(c.run(ctx, "ls", "-A", "--", directory))
	sort.Strings(names)
	return names
}

// setupWithin returns a context that ends after the limit and with the
// test.
func setupWithin(t *testing.T, limit time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	t.Cleanup(cancel)
	return ctx
}
