//go:build integration

package script

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests of the package rules run step 1 against a local package
// source of stand-in packages, so that each test decides what the
// transaction holds: the stand-ins carry the names "ca-certificates" and
// "curl", which step 1 installs, and their relations are those of the
// test. The package manager is the real one of each distribution.

// betweenText is a stand-in for another package operation that runs
// between the preview and the installation. It takes the place of
// apt-get on the search path of the script, runs the real program and,
// after a simulation, the program of the test.
const betweenText = `#!/bin/sh
/usr/bin/apt-get "$@"
status=$?
case " $* " in
*' --simulate '*) sh ` + setupTestDir + `/between >` + setupTestDir + `/between.log 2>&1 || exit 99 ;;
esac
exit "$status"
`

// lockText is a program for perl that holds the lock of the package
// manager on the file "$1", as the package manager takes it, creates the
// file "$2" and keeps the lock for "$3" seconds.
const lockText = `use Fcntl qw(F_SETLK F_WRLCK SEEK_SET);
open(my $file, "+>>", $ARGV[0]) or die "open: $!";
my $lock = pack("s s x4 q q i x4", F_WRLCK, SEEK_SET, 0, 0, 0);
fcntl($file, F_SETLK, $lock) or die "lock: $!";
open(my $ready, ">", $ARGV[1]) or die "note: $!";
close($ready);
sleep $ARGV[2];
`

// stepOne returns the script that holds step 1 only.
func stepOne() Script { return SetupScript(NewSetupSteps(SetupTools)) }

// aptVersion returns the first line of "apt-get --version".
func (c *setupContainer) aptVersion(ctx context.Context) string {
	c.t.Helper()
	line, _, _ := strings.Cut(c.run(ctx, "apt-get", "--version"), "\n")
	return line
}

// Spec: HST-047, HST-049
func TestSetupIntegration_PackageRules(t *testing.T) {
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			// The stand-ins for the two packages of step 1.
			certificates := standInPackage{name: "ca-certificates", version: "1"}
			curl := func(depends, recommends, conflict string) standInPackage {
				return standInPackage{name: "curl", version: "1", depends: depends, recommends: recommends, conflict: conflict}
			}

			// HST-047, cases 20 and 22, and the open point of the plan: a
			// transaction that needs one package more than the script names.
			t.Run("dependency_is_previewed_and_named", func(t *testing.T) {
				t.Parallel()
				ctx := setupWithin(t, 10*time.Minute)
				c := startSetupContainer(ctx, t, image)
				c.localPackages(ctx, certificates, curl("starshift-lib", "starshift-recommended", ""),
					standInPackage{name: "starshift-lib", version: "1"}, standInPackage{name: "starshift-recommended", version: "1"})
				before := c.packages(ctx)
				history := c.history(ctx)

				out := c.setup(ctx, stepOne(), asSavedFile, nil)
				if out.status != 0 {
					t.Fatalf("script: got %s, want status 0", out)
				}
				added, changed := packageChanges(before, c.packages(ctx))
				if want := []string{"ca-certificates=1", "curl=1", "starshift-lib=1"}; !slices.Equal(added, want) || len(changed) != 0 {
					t.Errorf("packages: got %v added and %v changed, want %v added, without the recommended package, and none changed", added, changed, want)
				}
				if want := "step 1: installing: ca-certificates=1 starshift-lib=1 curl=1"; !strings.Contains(out.stdout, want+"\n") {
					t.Errorf("output: got %q, want the line %q", out.stdout, want)
				}
				// The log of the package manager shows the one command that
				// changed something.
				commands := c.commandsSince(ctx, history)
				if want := []string{"apt-get -o DPkg::Lock::Timeout=60 --no-install-recommends --no-remove --trivial-only install -- ca-certificates=1 starshift-lib=1 curl=1"}; !slices.Equal(commands, want) {
					t.Errorf("log of the package manager: got the commands %q, want %q", commands, want)
				}
				t.Logf("%s, %s: %q", image.name, c.aptVersion(ctx), commands)
				// A consequence of the enforcement: the dependency is named
				// on the command line, so the package manager does not mark
				// it as installed automatically.
				if marked := strings.Fields(c.run(ctx, "apt-mark", "showauto")); slices.Contains(marked, "starshift-lib") {
					t.Errorf("packages marked as installed automatically: got %v, want the named dependency not among them", marked)
				}
			})

			// HST-047, case 5, and HST-049, case 4.
			t.Run("upgrade_is_refused", func(t *testing.T) {
				t.Parallel()
				ctx := setupWithin(t, 10*time.Minute)
				c := startSetupContainer(ctx, t, image)
				c.installSpare(ctx, standInPackage{name: "starshift-base", version: "1"})
				c.localPackages(ctx, certificates, curl("starshift-base (>= 2)", "", ""), standInPackage{name: "starshift-base", version: "2"})
				c.refusedByThePreview(ctx, "refused: step 1: the installation would change installed packages, which this script never requests. To upgrade: starshift-base. To remove: none. Nothing was installed",
					"step 1: the installation would upgrade: starshift-base")
			})

			// HST-047, case 6.
			t.Run("removal_is_refused", func(t *testing.T) {
				t.Parallel()
				ctx := setupWithin(t, 10*time.Minute)
				c := startSetupContainer(ctx, t, image)
				c.installSpare(ctx, standInPackage{name: "starshift-old", version: "1"})
				c.localPackages(ctx, certificates, curl("", "", "starshift-old"))
				c.refusedByThePreview(ctx, "refused: step 1: the installation would change installed packages, which this script never requests. To upgrade: none. To remove: starshift-old. Nothing was installed",
					"step 1: the installation would remove: starshift-old")
			})

			// HST-047, cases 13 and 19: the server changes between the preview
			// and the installation, and the options of the installation abort.
			between := []struct {
				name string
				// installed is installed before the script runs.
				installed []standInPackage
				source    []standInPackage
				// operation is what the stand-in for another package operation
				// does after the simulation.
				operation string
				// message is what the package manager says when it aborts.
				message string
				// again and againLine are the status and a line of the script
				// when it is run again afterwards.
				again     int
				againLine string
			}{
				{
					name:      "one_more_package_is_needed",
					installed: []standInPackage{{name: "starshift-lib", version: "1"}},
					source:    []standInPackage{certificates, curl("starshift-lib", "", ""), {name: "starshift-lib", version: "1"}},
					operation: "dpkg --remove starshift-lib\n",
					message:   "E: Trivial Only specified but this is not a trivial operation.",
					again:     0,
					againLine: "step 1: installing: ca-certificates=1 starshift-lib=1 curl=1\n",
				},
				{
					name:      "an_upgrade_is_needed",
					installed: []standInPackage{{name: "starshift-base", version: "2"}},
					source:    []standInPackage{certificates, curl("starshift-base (>= 2)", "", ""), {name: "starshift-base", version: "2"}},
					operation: "dpkg --install " + localSpare + "/starshift-base_1_all.deb\n",
					message:   "E: Trivial Only specified but this is not a trivial operation.",
					again:     SetupStatusRefused,
					againLine: "To upgrade: starshift-base. To remove: none. Nothing was installed\n",
				},
				{
					name:      "a_removal_is_needed",
					source:    []standInPackage{certificates, curl("", "", "starshift-old")},
					operation: "dpkg --install " + localSpare + "/starshift-old_1_all.deb\n",
					message:   "E: Packages need to be removed but remove is disabled.",
					again:     SetupStatusRefused,
					againLine: "To upgrade: none. To remove: starshift-old. Nothing was installed\n",
				},
			}
			for _, b := range between {
				t.Run("between_preview_and_installation_"+b.name, func(t *testing.T) {
					t.Parallel()
					ctx := setupWithin(t, 10*time.Minute)
					c := startSetupContainer(ctx, t, image)
					for _, p := range b.installed {
						c.installSpare(ctx, p)
					}
					// What the other package operation installs lies ready.
					c.build(ctx, localSpare, standInPackage{name: "starshift-base", version: "1"})
					c.build(ctx, localSpare, standInPackage{name: "starshift-old", version: "1"})
					c.localPackages(ctx, b.source...)
					c.write(ctx, setupTestDir+"/between", "0644", b.operation)
					c.write(ctx, "/usr/local/sbin/apt-get", "0755", betweenText)

					out := c.setup(ctx, stepOne(), asSavedFile, nil)
					t.Logf("%s, %s: %s", image.name, c.aptVersion(ctx), lineWith(out.stderr, "E: "))
					if out.status != SetupStatusFailed || !strings.Contains(out.stderr, b.message+"\n") {
						t.Errorf("script: got %s, want status %d and the message %q of the package manager", out, SetupStatusFailed, b.message)
					}
					if want := "failed: step 1: the package manager did not complete the installation."; !strings.Contains(out.stderr, want) {
						t.Errorf("script: got %q on standard error, want a line that begins with %q", out.stderr, want)
					}
					if !strings.Contains(out.stdout, "step 1: installing: ") {
						t.Errorf("script: got %q, want the installation attempted after the preview", out.stdout)
					}
					after := c.packages(ctx)
					for _, name := range []string{"ca-certificates", "curl"} {
						if version, installed := after[name]; installed {
							t.Errorf("package %s: got it installed in the version %s, want nothing installed after the abort", name, version)
						}
					}
					if log := c.read(ctx, setupTestDir+"/between.log"); strings.Contains(log, "error") {
						t.Errorf("stand-in for the other package operation: got %q, want it to succeed", log)
					}

					// The script is run again and previews the server as it is
					// now: it refuses what it would have to change, and it
					// names the package that it has to add.
					c.run(ctx, "rm", "--", "/usr/local/sbin/apt-get")
					out = c.setup(ctx, stepOne(), asSavedFile, nil)
					if out.status != b.again || !strings.Contains(out.stdout+out.stderr, b.againLine) {
						t.Errorf("second run: got %s, want status %d and %q", out, b.again, b.againLine)
					}
				})
			}

			// HST-049, case 3: a package of step 1 that is installed in an
			// older version is not named, and so it is not upgraded.
			t.Run("installed_package_is_not_upgraded", func(t *testing.T) {
				t.Parallel()
				ctx := setupWithin(t, 10*time.Minute)
				c := startSetupContainer(ctx, t, image)
				c.installSpare(ctx, standInPackage{name: "ca-certificates", version: "0.9"})
				c.localPackages(ctx, certificates, curl("", "", ""))
				before := c.packages(ctx)
				history := c.history(ctx)
				out := c.setup(ctx, stepOne(), asSavedFile, nil)
				added, changed := packageChanges(before, c.packages(ctx))
				if want := []string{"curl=1"}; out.status != 0 || !slices.Equal(added, want) || len(changed) != 0 {
					t.Errorf("script: got %s, %v added and %v changed, want status 0, %v added and none changed", out, added, changed, want)
				}
				if commands, want := c.commandsSince(ctx, history), []string{"apt-get -o DPkg::Lock::Timeout=60 --no-install-recommends --no-remove --trivial-only install -- curl=1"}; !slices.Equal(commands, want) {
					t.Errorf("log of the package manager: got the commands %q, want %q", commands, want)
				}
			})

			// The options that the enforcement relies on, with the package
			// manager of the distribution and without the script. The lines
			// that the test logs settle the facts F-641 to F-646 of
			// docs/design/assumptions.md for the version of the distribution.
			t.Run("options_of_the_package_manager", func(t *testing.T) {
				t.Parallel()
				ctx := setupWithin(t, 10*time.Minute)
				c := startSetupContainer(ctx, t, image)
				c.localPackages(ctx, certificates, curl("starshift-lib", "starshift-recommended", "starshift-old"),
					standInPackage{name: "starshift-lib", version: "1"}, standInPackage{name: "starshift-recommended", version: "1"})
				version := c.aptVersion(ctx)
				apt := func(args ...string) outcome {
					return c.exec(ctx, execOptions{env: []string{"LC_ALL=C", "DEBIAN_FRONTEND=noninteractive"}}, "apt-get", args...)
				}
				// aborts requires that the command changes nothing and ends
				// with the message.
				aborts := func(message string, args ...string) {
					t.Helper()
					before := c.packages(ctx)
					out := apt(args...)
					t.Logf("%s: apt-get %s: status %d, %s", version, strings.Join(args, " "), out.status, lineWith(out.stderr, "E: "))
					if out.status != 100 || !strings.Contains(out.stderr, message+"\n") {
						t.Errorf("apt-get %s: got %s, want status 100 and the message %q", strings.Join(args, " "), out, message)
					}
					if added, changed := packageChanges(before, c.packages(ctx)); len(added)+len(changed) != 0 {
						t.Errorf("apt-get %s: got %v added and %v changed, want none", strings.Join(args, " "), added, changed)
					}
				}
				const notTrivial = "E: Trivial Only specified but this is not a trivial operation."
				const removeDisabled = "E: Packages need to be removed but remove is disabled."
				if out := apt("update"); out.status != 0 {
					t.Fatalf("apt-get update: got %s, want status 0", out)
				}

				// --no-install-recommends leaves the recommended package out
				// of the transaction.
				with := apt("--simulate", "install", "curl", "ca-certificates")
				without := apt("--simulate", "--no-install-recommends", "install", "curl", "ca-certificates")
				if !strings.Contains(with.stdout, "Inst starshift-recommended ") || strings.Contains(without.stdout, "starshift-recommended (") || !strings.Contains(without.stdout, "Inst starshift-lib ") {
					t.Errorf("--no-install-recommends: got %q without it and %q with it, want the recommended package only without the option, and the dependency in both", with.stdout, without.stdout)
				}
				t.Logf("%s: --no-install-recommends leaves the recommended package out of the simulated transaction", version)

				// --trivial-only aborts when the transaction holds a package
				// that the command does not name: a dependency or a recommended
				// package. --yes does not change that.
				aborts(notTrivial, "--no-install-recommends", "--trivial-only", "install", "curl=1", "ca-certificates=1")
				aborts(notTrivial, "--yes", "--no-install-recommends", "--trivial-only", "install", "curl=1", "ca-certificates=1")
				aborts(notTrivial, "--trivial-only", "install", "curl=1", "ca-certificates=1", "starshift-lib=1")

				// A removal: --no-remove aborts also with --yes, and
				// --trivial-only aborts by itself.
				c.installSpare(ctx, standInPackage{name: "starshift-old", version: "1"})
				aborts(removeDisabled, "--yes", "--no-install-recommends", "--no-remove", "install", "curl=1", "ca-certificates=1", "starshift-lib=1")
				aborts(removeDisabled, "--no-install-recommends", "--no-remove", "--trivial-only", "install", "curl=1", "ca-certificates=1", "starshift-lib=1")
				aborts(notTrivial, "--no-install-recommends", "--trivial-only", "install", "curl=1", "ca-certificates=1", "starshift-lib=1")
				c.run(ctx, "dpkg", "--remove", "starshift-old")

				// The comparison behind --trivial-only counts packages (F-646):
				// a named package that needs no action and one package that is
				// not named give equal counts.
				if out := apt("--no-install-recommends", "--trivial-only", "install", "ca-certificates=1"); out.status != 0 {
					t.Fatalf("apt-get install ca-certificates=1: got %s, want status 0", out)
				}
				// So the options do not abort here, and the package that was not
				// named is installed. The script names only packages that the
				// simulation showed as to be installed; this case arises for it
				// only when the server changes after the preview, which is the
				// limit that the package rules state.
				before := c.packages(ctx)
				out := apt("--no-install-recommends", "--no-remove", "--trivial-only", "install", "curl=1", "ca-certificates=1")
				added, changed := packageChanges(before, c.packages(ctx))
				t.Logf("%s: apt-get --no-install-recommends --no-remove --trivial-only install curl=1 ca-certificates=1, with ca-certificates=1 installed and starshift-lib needed: status %d, installed %v", version, out.status, added)
				if want := []string{"curl=1", "starshift-lib=1"}; out.status != 0 || !slices.Equal(added, want) || len(changed) != 0 {
					t.Errorf("a named package that needs no action and one package that is not named: got %s and %v added, want status 0 and %v added, as the fact F-646 states; if the package manager aborts now, the fact has changed", out, added, want)
				}
			})

			// The lock of the package lists is another lock than the one that
			// an installation takes, and the package manager does not wait
			// for it (F-751): the script tries the refresh again for 60
			// seconds. HST-047, case 24, first half.
			t.Run("lock_of_the_package_lists", func(t *testing.T) {
				t.Parallel()
				ctx := setupWithin(t, 10*time.Minute)
				c := startSetupContainer(ctx, t, image)
				c.localPackages(ctx, certificates, curl("", "", ""))
				before := c.packages(ctx)
				c.holdLock(ctx, "/var/lib/apt/lists/lock")

				start := time.Now()
				out := c.setup(ctx, SetupScript(NewSetupSteps(SetupTools, SetupDirectory)), asSavedFile, nil)
				waited := time.Since(start)
				t.Logf("%s, %s: waited %s: %s", image.name, c.aptVersion(ctx), waited.Round(time.Second), lineWith(out.stderr, "E: "))
				if want := "failed: step 1: the package lists could not be refreshed: another process held their lock for 60 seconds"; out.status != SetupStatusFailed || lineWith(out.stderr, "failed:") != want {
					t.Errorf("script: got %s, want status %d and the line %q", out, SetupStatusFailed, want)
				}
				if waited < 60*time.Second || waited > 150*time.Second {
					t.Errorf("wait for the lock: got %s, want 60 seconds and the time of the attempts", waited.Round(time.Second))
				}
				if added, changed := packageChanges(before, c.packages(ctx)); len(added)+len(changed) != 0 || c.exists(ctx, "/var/lib/starshift") {
					t.Errorf("after the failure: got %v added, %v changed or the state directory, want nothing changed and no later step", added, changed)
				}
			})

			// HST-047, case 24, second half: a refresh by another process
			// that ends within the wait does not fail the script, as on a
			// new server that refreshes its lists right after its start.
			t.Run("lock_of_the_package_lists_that_is_given_up", func(t *testing.T) {
				t.Parallel()
				ctx := setupWithin(t, 10*time.Minute)
				c := startSetupContainer(ctx, t, image)
				c.localPackages(ctx, certificates, curl("", "", ""))
				c.holdLockFor(ctx, "/var/lib/apt/lists/lock", 10*time.Second)

				out := c.setup(ctx, stepOne(), asSavedFile, nil)
				if out.status != 0 || !strings.Contains(out.stdout, "step 1: another process holds the lock of the package lists; trying again\n") {
					t.Errorf("script: got %s, want status 0 after one or more further attempts of the refresh", out)
				}
				if !strings.Contains(out.stdout, "step 1: ca-certificates and curl are installed\n") {
					t.Errorf("script: got %s, want step 1 complete", out)
				}
			})

			// HST-047, case 3.
			t.Run("lock_wait", func(t *testing.T) {
				t.Parallel()
				ctx := setupWithin(t, 10*time.Minute)
				c := startSetupContainer(ctx, t, image)
				c.localPackages(ctx, certificates, curl("", "", ""))
				before := c.packages(ctx)
				c.holdLock(ctx, "/var/lib/dpkg/lock-frontend")

				start := time.Now()
				out := c.setup(ctx, SetupScript(NewSetupSteps(SetupTools, SetupDirectory)), asSavedFile, nil)
				waited := time.Since(start)
				t.Logf("%s, %s: waited %s: %s", image.name, c.aptVersion(ctx), waited.Round(time.Second), lineWith(out.stderr, "E: "))
				if want := "failed: step 1: the package manager did not complete the installation."; out.status != SetupStatusFailed || !strings.HasPrefix(lineWith(out.stderr, "failed:"), want) {
					t.Errorf("script: got %s, want status %d and a line that begins with %q", out, SetupStatusFailed, want)
				}
				// The refresh of the lists and the simulation do not take this
				// lock; the installation waits for it.
				if !strings.Contains(out.stdout, "step 1: installing: ") {
					t.Errorf("script: got %q, want the wait at the installation", out.stdout)
				}
				if waited < 55*time.Second || waited > 90*time.Second {
					t.Errorf("wait for the lock: got %s, want 60 seconds", waited.Round(time.Second))
				}
				if strings.Contains(out.stdout+out.stderr, "step 6") || c.exists(ctx, "/var/lib/starshift") {
					t.Errorf("script: got %s, want no later step after the failure", out)
				}
				if added, changed := packageChanges(before, c.packages(ctx)); len(added)+len(changed) != 0 {
					t.Errorf("packages: got %v added and %v changed, want none", added, changed)
				}
			})
		})
	}
}

// holdLock starts a process that holds a lock of the package manager for
// longer than any wait of the script, and returns when the lock is held.
func (c *setupContainer) holdLock(ctx context.Context, file string) {
	c.t.Helper()
	c.holdLockFor(ctx, file, 5*time.Minute)
}

// holdLockFor starts a process that holds a lock of the package manager
// for the given time and then gives it up, and returns when the lock is
// held.
func (c *setupContainer) holdLockFor(ctx context.Context, file string, held time.Duration) {
	c.t.Helper()
	c.exec(ctx, execOptions{detach: true}, "perl", "-e", lockText, file, setupTestDir+"/locked", strconv.Itoa(int(held/time.Second)))
	deadline := time.Now().Add(20 * time.Second)
	for !c.exists(ctx, setupTestDir+"/locked") {
		if time.Now().After(deadline) {
			c.t.Fatalf("holder of the lock %s: got no lock after 20 seconds, want the lock held", file)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// refusedByThePreview runs step 1 and requires the refusal of the preview
// with its line and the list of the packages, before anything is
// installed.
func (c *setupContainer) refusedByThePreview(ctx context.Context, refusal, list string) {
	c.t.Helper()
	before := c.packages(ctx)
	history := c.history(ctx)
	out := c.setup(ctx, SetupScript(NewSetupSteps(SetupTools, SetupDirectory)), asSavedFile, nil)
	c.t.Logf("%s: %s", c.aptVersion(ctx), lineWith(out.stderr, "refused:"))
	if out.status != SetupStatusRefused || lineWith(out.stderr, "refused:") != refusal {
		c.t.Errorf("script: got %s, want status %d and the line %q", out, SetupStatusRefused, refusal)
	}
	if !strings.Contains(out.stdout, list+"\n") {
		c.t.Errorf("script: got %q, want the line %q", out.stdout, list)
	}
	if strings.Contains(out.stdout, "step 1: installing") || strings.Contains(out.stdout+out.stderr, "step 6") {
		c.t.Errorf("script: got %s, want the refusal before any installation and before a later step", out)
	}
	if added, changed := packageChanges(before, c.packages(ctx)); len(added)+len(changed) != 0 {
		c.t.Errorf("packages: got %v added and %v changed, want none", added, changed)
	}
	if commands := c.commandsSince(ctx, history); len(commands) != 0 {
		c.t.Errorf("log of the package manager: got the commands %q, want no command that changed something", commands)
	}
	if c.exists(ctx, "/var/lib/starshift") {
		c.t.Errorf("state directory: got it, want no later step after the refusal")
	}
}
