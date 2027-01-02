//go:build integration

package script

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// "server setup --apply" starts the shell of the fixed scripts as root
// with RootCommand, after a probe under the same command line that
// changes nothing (docs/spec/02-servers-and-ssh.md, HST-048). The test of
// this file runs that command line on the distributions of Tier 1
// (DST-019), as an account that is not root, under the login shell of the
// account, as the SSH service of a server starts a remote command. The
// images hold no sudo; the test installs the package of the distribution
// inside the container. sudo never runs outside a container.

// rootAccount is the account of the test in a container.
const rootAccount = "deploy"

// rootRule is the file that holds the rule of sudo for the account.
const rootRule = "/etc/sudoers.d/" + rootAccount

// accountRunner runs a fixed script in a container as rootAccount: the
// login shell of the account receives RootCommand as its command, and the
// script follows on standard input.
type accountRunner struct {
	c *setupContainer
}

func (r accountRunner) Run(ctx context.Context, s Script, values []byte) (Output, error) {
	input, err := io.ReadAll(s.Input(values))
	if err != nil {
		return Output{}, err
	}
	out := r.c.exec(ctx, execOptions{stdin: input, user: rootAccount}, "bash", "-c", RootCommand)
	return Output{Status: out.status, Stdout: []byte(out.stdout), Stderr: []byte(out.stderr)}, nil
}

// listing returns the files of the container outside the directory of the
// test, each with its time of change, its size, its mode and its owner,
// so that a test finds what a program wrote. A directory has no size in
// it: on btrfs the size depends on the entries of the layer of the
// container, so that of / changes when /run is first written, although
// nothing in / changed.
func (c *setupContainer) listing(ctx context.Context) map[string]string {
	c.t.Helper()
	found := map[string]string{}
	listed := c.sh(ctx, `find / -xdev -path "$1" -prune -o -type d -printf '%p\t%T@ directory %m %u %g\n' -o -printf '%p\t%T@ %s %m %u %g\n'`, setupTestDir)
	for line := range strings.SplitSeq(listed, "\n") {
		if path, rest, ok := strings.Cut(line, "\t"); ok {
			found[path] = rest
		}
	}
	return found
}

// Cases HST-048-1, HST-048-5 and HST-048-15, as far as they concern sudo:
// what RootCommand answers an account that sudo does not know, an account
// whose password sudo needs, and an account that may become root without
// a password, on every distribution of Tier 1 (F-967 to F-970).
//
// Spec: HST-036, HST-046, HST-048
func TestRootIntegration_TierOne(t *testing.T) {
	ctx := setupWithin(t, 20*time.Minute)
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			c := startSetupContainer(ctx, t, image)
			c.run(ctx, "useradd", "--create-home", "--shell", "/bin/bash", "--password", "*", "--", rootAccount)
			runner := accountRunner{c: c}
			// probe runs the probe under the command line of the shell as
			// root, which must not start the shell, and returns the status
			// of the session.
			probe := func(t *testing.T, want string) int {
				t.Helper()
				euid, err := Probe(ctx, runner)
				var printed *OutputError
				if !errors.As(err, &printed) {
					t.Fatalf("Probe: got the user %d and %v, want an *OutputError", euid, err)
				}
				t.Logf("status %d, standard output %q, standard error %q: read as %q", printed.Status, printed.Stdout, printed.Stderr, RootRefusal(printed))
				if got := RootRefusal(printed); got != want {
					t.Errorf("RootRefusal: got %q, want %q", got, want)
				}
				return printed.Status
			}

			t.Run("not_installed", func(t *testing.T) {
				if found := c.exec(ctx, execOptions{}, "sh", "-c", "command -v sudo"); found.status == 0 {
					t.Fatalf("the image holds sudo as %s, want an image without it", strings.TrimSpace(found.stdout))
				}
				if status := probe(t, RootNotInstalled); status != 127 {
					t.Errorf("status: got %d, want 127, the status of a shell that does not find a program", status)
				}
			})

			installed := c.exec(ctx, execOptions{env: []string{"DEBIAN_FRONTEND=noninteractive"}, timeout: setupInstallTimeout}, "sh", "-c",
				"apt-get update >/dev/null && apt-get install --yes --no-install-recommends sudo")
			if installed.status != 0 {
				t.Fatalf("install the package sudo: got %s, want status 0", installed)
			}
			t.Logf("package: %s", strings.TrimSpace(c.run(ctx, "dpkg-query", "-W", "-f", "${Package} ${Version}", "--", "sudo")))
			t.Logf("sudo --version: %s", firstLineOf(c.run(ctx, "sudo", "--version")))
			t.Logf("sudo is %s", strings.TrimSpace(c.sh(ctx, `readlink -f -- "$(command -v sudo)"`)))
			t.Logf("visudo --check: %s", strings.TrimSpace(c.run(ctx, "visudo", "--check")))

			t.Run("no_rule_names_the_account", func(t *testing.T) {
				before := c.listing(ctx)
				if status := probe(t, RootPasswordNeeded); status != 1 {
					t.Errorf("status: got %d, want 1", status)
				}
				// The probe did not run. What differs afterwards is the record
				// that sudo keeps of the refusal, below /run/sudo.
				changed := fileChanges(before, c.listing(ctx))
				t.Logf("files that changed with a refused probe: %v", changed)
				for _, path := range changed {
					if path != "/run" && !strings.HasPrefix(path, "/run/sudo") {
						t.Errorf("file %s: got a change with a refused probe, want none outside /run/sudo", path)
					}
				}
			})
			// sudo does not tell these two from an account without a rule.
			t.Run("a_rule_that_needs_a_password", func(t *testing.T) {
				c.write(ctx, rootRule, "0440", rootAccount+" ALL=(root) ALL\n")
				c.run(ctx, "visudo", "--check")
				if status := probe(t, RootPasswordNeeded); status != 1 {
					t.Errorf("status: got %d, want 1", status)
				}
			})
			t.Run("a_rule_for_another_command", func(t *testing.T) {
				c.write(ctx, rootRule, "0440", rootAccount+" ALL=(root) NOPASSWD: /usr/bin/true\n")
				c.run(ctx, "visudo", "--check")
				if status := probe(t, RootPasswordNeeded); status != 1 {
					t.Errorf("status: got %d, want 1", status)
				}
			})
			t.Run("a_rule_without_a_password", func(t *testing.T) {
				c.write(ctx, rootRule, "0440", rootAccount+" ALL=(root) NOPASSWD: ALL\n")
				c.run(ctx, "visudo", "--check")
				before := c.listing(ctx)
				euid, err := Probe(ctx, runner)
				if err != nil || euid != 0 {
					t.Fatalf("Probe: got the user %d and %v, want the user 0 and nothing but the line of the probe", euid, err)
				}
				// The probe changes nothing: what differs afterwards is what
				// sudo itself wrote.
				if changed := fileChanges(before, c.listing(ctx)); len(changed) != 0 {
					t.Errorf("files that changed with the probe as root: got %v, want none", changed)
				}

				// What the setup script reads of its start through sudo: the
				// user, the account that invoked sudo, and a search path that
				// holds the programs of an administrator.
				out := c.exec(ctx, execOptions{stdin: []byte("printf '%s\\n' \"$(id -u)\" \"${SUDO_USER:-}\" \"$PATH\" \"${HOME:-}\"\n"), user: rootAccount}, "bash", "-c", RootCommand)
				lines := strings.Split(strings.TrimSuffix(out.stdout, "\n"), "\n")
				t.Logf("as root through sudo: %s", out)
				if out.status != 0 || out.stderr != "" || len(lines) != 4 || lines[0] != "0" || lines[1] != rootAccount || lines[3] != "/root" ||
					!strings.HasPrefix(lines[2], "/usr/local/sbin:") || !strings.Contains(":"+lines[2]+":", ":/usr/sbin:") || !strings.Contains(":"+lines[2]+":", ":/sbin:") {
					t.Errorf("shell under sudo: got %s, want the user 0, SUDO_USER %s, the home directory of root and a search path that begins with /usr/local/sbin and holds /usr/sbin and /sbin", out, rootAccount)
				}

				// The survey as root names root, with every fixed script as
				// its input: the standard input reaches the shell unchanged.
				survey, err := ReadSurvey(ctx, runner, readTestRoot, EngineSocket)
				if err != nil || survey.EUID != 0 || survey.Account != "root" {
					t.Errorf("ReadSurvey through sudo: got the user %d, the account %q and %v, want root", survey.EUID, survey.Account, err)
				}
			})
			t.Run("a_rule_for_the_one_command_line", func(t *testing.T) {
				// The command line of RootCommand is constant, so a rule can
				// name it alone.
				shell := strings.TrimSpace(c.sh(ctx, "command -v bash"))
				c.write(ctx, rootRule, "0440", rootAccount+" ALL=(root) NOPASSWD: "+shell+" --noprofile --norc -s\n")
				c.run(ctx, "visudo", "--check")
				euid, err := Probe(ctx, runner)
				t.Logf("rule for %s --noprofile --norc -s alone: the user %d and %v", shell, euid, err)
				if err != nil || euid != 0 {
					t.Errorf("Probe with a rule for the one command line: got the user %d and %v, want the user 0", euid, err)
				}
				other := c.exec(ctx, execOptions{user: rootAccount}, "bash", "-c", "sudo -n id -u")
				t.Logf("another command under that rule: %s", other)
				if other.status == 0 {
					t.Errorf("another command under the rule for the one command line: got status 0, want a refusal")
				}
			})
			t.Run("the_implementation_in_rust", func(t *testing.T) {
				// Where the distribution offers the package sudo-rs and that
				// package makes its program the sudo of the search path, the
				// same cases are run with it.
				installed := c.exec(ctx, execOptions{env: []string{"DEBIAN_FRONTEND=noninteractive"}, timeout: setupInstallTimeout}, "sh", "-c",
					"apt-get install --yes --no-install-recommends sudo-rs")
				if installed.status != 0 {
					t.Logf("the package sudo-rs was not installed: %s", lineWith(installed.stderr, "E: "))
					return
				}
				t.Logf("package: %s", strings.TrimSpace(c.run(ctx, "dpkg-query", "-W", "-f", "${Package} ${Version}", "--", "sudo-rs")))
				version := firstLineOf(c.run(ctx, "sudo", "--version"))
				t.Logf("sudo --version: %s; sudo is %s", version, strings.TrimSpace(c.sh(ctx, `readlink -f -- "$(command -v sudo)"`)))
				if !strings.Contains(version, "sudo-rs") {
					t.Logf("the sudo of the search path is not that of the package sudo-rs: nothing further is run")
					return
				}
				// This implementation states an account that no rule names
				// apart from a password that is needed.
				c.run(ctx, "rm", "--", rootRule)
				for _, tt := range []struct{ rule, want string }{
					{"", RootNotPermitted},
					{rootAccount + " ALL=(root) NOPASSWD: /usr/bin/true\n", RootNotPermitted},
					{rootAccount + " ALL=(root) ALL\n", RootPasswordNeeded},
				} {
					if tt.rule != "" {
						c.write(ctx, rootRule, "0440", tt.rule)
					}
					if status := probe(t, tt.want); status != 1 {
						t.Errorf("status with the rule %q: got %d, want 1", tt.rule, status)
					}
				}
				c.write(ctx, rootRule, "0440", rootAccount+" ALL=(root) NOPASSWD: ALL\n")
				before := c.listing(ctx)
				euid, err := Probe(ctx, runner)
				if err != nil || euid != 0 {
					t.Errorf("Probe: got the user %d and %v, want the user 0 and nothing but the line of the probe", euid, err)
				}
				if changed := fileChanges(before, c.listing(ctx)); len(changed) != 0 {
					t.Errorf("files that changed with the probe as root: got %v, want none", changed)
				}
				out := c.exec(ctx, execOptions{stdin: []byte("printf '%s\\n' \"$(id -u)\" \"${SUDO_USER:-}\" \"$PATH\" \"${HOME:-}\"\n"), user: rootAccount}, "bash", "-c", RootCommand)
				t.Logf("as root through sudo: %s", out)
				if lines := strings.Split(out.stdout, "\n"); out.status != 0 || len(lines) < 2 || lines[0] != "0" || lines[1] != rootAccount {
					t.Errorf("shell under sudo: got %s, want the user 0 and SUDO_USER %s", out, rootAccount)
				}
			})
		})
	}
}
