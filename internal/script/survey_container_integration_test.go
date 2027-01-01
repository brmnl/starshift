//go:build integration

package script

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// The survey on every distribution of Tier 1, in a container of the
// distribution as it is published: the platform by /etc/os-release, the
// architecture, and that flock accepts the option -E and sync takes an
// operand (F-962 to F-964). The container holds no Docker Engine, so the
// survey states none, and "server setup" would provide every step. A
// package source of Docker and its key, written by the test, are found.
//
// The same containers carry cases HST-037-9 and HST-037-10: stat and df
// answer in the forms of the fixed scripts on all three distributions,
// with GNU coreutils and with the core utilities that Ubuntu 26.04 ships
// in the place of some of them (F-971, F-972). The script of the facts
// states the owner, the group and the mode of a state directory, of its
// directory of the lock files and of a socket, and the script of the free
// space states the space of a file system of 4 MiB.
//
// Spec: HST-037, HST-044, HST-045, STA-003
func TestSurveyIntegration_TierOne(t *testing.T) {
	ctx := setupWithin(t, 20*time.Minute)
	versions := map[string]string{"debian-13": "13", "ubuntu-24.04": "24.04", "ubuntu-26.04": "26.04"}
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			// A file system in memory of 4 MiB, which needs no right of the
			// machine beyond that of starting a container.
			c := startSetupContainer(ctx, t, image, "--tmpfs", smallFileSystem+":size=4m")
			for _, utility := range []string{"bash", "flock", "sync", "stat", "df"} {
				t.Logf("%s: %s, %s", utility, firstLineOf(c.run(ctx, utility, "--version")), strings.TrimSpace(c.sh(ctx, `readlink -f -- "$(command -v -- "$1")"`, utility)))
			}
			kernelArch := strings.TrimSpace(c.sh(ctx, "cat /proc/sys/kernel/arch 2>/dev/null || echo absent"))
			t.Logf("/proc/sys/kernel/arch: %s; HOSTTYPE of bash: %s; uname -m: %s", kernelArch,
				strings.TrimSpace(c.run(ctx, "bash", "-c", "printf %s \"$HOSTTYPE\"")), strings.TrimSpace(c.run(ctx, "uname", "-m")))
			// What the two utilities do with what the survey gives them.
			t.Logf("flock -s -n -E 91 on /dev/null: status %s", strings.TrimSpace(c.sh(ctx, "flock -s -n -E 91 9 9</dev/null; echo $?")))
			t.Logf("sync of a path that does not exist: %s", strings.TrimSpace(c.sh(ctx, "sync -- /proc/self/starshift-absent 2>&1; echo status $?")))
			t.Logf("sync of a directory: status %s", strings.TrimSpace(c.sh(ctx, "sync -- /; echo $?")))

			runner := containerRunner{c: c}
			survey, err := ReadSurvey(ctx, runner, readTestRoot, EngineSocket)
			if err != nil {
				t.Fatalf("ReadSurvey: got %v, want the survey", err)
			}
			t.Logf("survey: %+v", survey)
			machine := strings.TrimSpace(c.run(ctx, "uname", "-m"))
			if survey.OSType != "Linux" || survey.Architecture != machine {
				t.Errorf("platform: got the kernel %q on %q, want Linux on %q", survey.OSType, survey.Architecture, machine)
			}
			if survey.OSID != image.id || survey.OSVersion != versions[image.name] || survey.OSName == "" {
				t.Errorf("distribution: got %q in the version %q with the name %q, want %q in the version %q", survey.OSID, survey.OSVersion, survey.OSName, image.id, versions[image.name])
			}
			if survey.EUID != 0 || survey.Account != "root" {
				t.Errorf("account: got %q with the user %d, want root", survey.Account, survey.EUID)
			}
			if !survey.Shell || !survey.FlockExit || !survey.SyncOperand {
				t.Errorf("shell and utilities: got sh %t, flock with -E %t and sync with an operand %t, want all three", survey.Shell, survey.FlockExit, survey.SyncOperand)
			}
			if !survey.StatFormat || !survey.DfColumn {
				t.Errorf("stat and df: got the format of stat %t and the column of df %t, want both", survey.StatFormat, survey.DfColumn)
			}
			if !survey.Dpkg || survey.DockerProgram || survey.EngineProgram || survey.SocketAccess || survey.GroupMember || survey.StartAtBoot || survey.Systemd {
				t.Errorf("engine: got %+v, want the package database read and no engine, no socket, no membership and no service", survey)
			}
			for _, name := range []string{"docker-ce", "docker.io", "containerd", "runc"} {
				if version, installed := survey.Packages[name]; installed {
					t.Errorf("package %s: got the version %q, want it absent from a published image", name, version)
				}
			}
			if survey.KeyStored || survey.SourceWritten || survey.Locks {
				t.Errorf("setup: got the key %t, the source %t and the lock files %t, want none on a fresh server", survey.KeyStored, survey.SourceWritten, survey.Locks)
			}
			// The installed packages are those that dpkg-query names.
			for _, name := range []string{"ca-certificates", "curl"} {
				status := c.exec(ctx, execOptions{}, "dpkg-query", "-W", "-f", "${Status} ${Version}", "--", name)
				version, installed := survey.Packages[name]
				want := strings.HasPrefix(status.stdout, "install ok installed ")
				if installed != want || (want && version != strings.TrimPrefix(status.stdout, "install ok installed ")) {
					t.Errorf("package %s: got %q and %t, want what dpkg-query states: %q", name, version, installed, status.stdout)
				}
			}

			// A source of Docker in a line that is no comment, the key and
			// the state directory with its lock files are found.
			c.write(ctx, "/etc/apt/keyrings/docker.asc", "0644", "key\n")
			c.write(ctx, "/etc/apt/sources.list.d/other.list", "0644", "# deb https://download.docker.com/linux/"+image.id+" "+image.codename+" stable\n")
			survey, err = ReadSurvey(ctx, runner, readTestRoot, EngineSocket)
			if err != nil || !survey.KeyStored || survey.SourceWritten {
				t.Errorf("ReadSurvey with the key and a source in a comment: got the key %t, the source %t and %v, want the key alone", survey.KeyStored, survey.SourceWritten, err)
			}
			c.write(ctx, "/etc/apt/sources.list.d/docker.sources", "0644", "Types: deb\nURIs: https://download.docker.com/linux/"+image.id+"\nSuites: "+image.codename+"\nComponents: stable\n")
			c.run(ctx, "install", "--directory", "--mode", "2770", "--", readTestRoot, readTestRoot+"/locks")
			survey, err = ReadSurvey(ctx, runner, readTestRoot, EngineSocket)
			if err != nil || !survey.SourceWritten || !survey.Locks || !survey.LocksUsable || !survey.LocksSetgid || survey.LocksSticky || !survey.SyncOperand {
				t.Errorf("ReadSurvey with a source and a state directory: got %+v and %v, want the source, the lock files with their rights and sync with an operand", survey, err)
			}
			// The grep of step 3 of the setup script finds the same source.
			found := c.sh(ctx, `grep -r -l -E --include='*.list' --include='*.sources' '^[^#]*download\.docker\.com/linux/' /etc/apt/sources.list /etc/apt/sources.list.d 2>/dev/null || :`)
			if strings.TrimSpace(found) != "/etc/apt/sources.list.d/docker.sources" {
				t.Errorf("sources that step 3 finds: got %q, want the one file that the survey found", found)
			}

			// The probe prints its one line in a session without a terminal.
			if euid, err := Probe(ctx, runner); err != nil || euid != 0 {
				t.Errorf("Probe: got %d and %v, want the user 0", euid, err)
			}

			t.Run("stat", func(t *testing.T) { statOnTierOne(ctx, t, c, runner) })
			t.Run("df", func(t *testing.T) { dfOnTierOne(ctx, t, c, runner) })
		})
	}
}

// smallFileSystem is the mount point of the file system of 4 MiB in a
// container of the survey.
const smallFileSystem = "/small"

// statOnTierOne runs stat in the forms of the fixed scripts, and the
// script of the facts, in a container whose state directory has the
// rights of STA-003, then another owner, another group and a mode that
// others may write.
func statOnTierOne(ctx context.Context, t *testing.T, c *setupContainer, runner Runner) {
	t.Helper()
	const socket = setupTestDir + "/engine.sock"
	locks := readTestRoot + "/locks"
	// What stat prints in the two forms, for a directory, for a symbolic
	// link, for a path that does not exist, and for numbers without a name.
	c.run(ctx, "ln", "-s", "state", setupTestDir+"/link")
	plain := func(args ...string) outcome {
		return c.exec(ctx, execOptions{}, "stat", args...)
	}
	for _, tt := range []struct {
		name string
		out  outcome
		want string
	}{
		{"a directory with the mode 2770", plain("-c", "%u %g %a %U %G", "--", readTestRoot), "0 0 2770 root root\n"},
		{"a symbolic link, not followed", plain("-c", "%u %g %a %U %G", "--", setupTestDir+"/link"), "0 0 777 root root\n"},
		{"a symbolic link, followed", plain("-L", "-c", "%u %g %a %U %G", "--", setupTestDir+"/link"), "0 0 2770 root root\n"},
	} {
		t.Logf("stat of %s: %q, status %d", tt.name, tt.out.stdout, tt.out.status)
		if tt.out.status != 0 || tt.out.stdout != tt.want || tt.out.stderr != "" {
			t.Errorf("stat of %s: got %s, want %q and status 0", tt.name, tt.out, tt.want)
		}
	}
	absent := plain("-c", "%u %g %a %U %G", "--", setupTestDir+"/absent")
	t.Logf("stat of a path that does not exist: status %d, %q", absent.status, absent.stderr)
	if absent.status == 0 || absent.stdout != "" {
		t.Errorf("stat of a path that does not exist: got %s, want a status other than zero and no output", absent)
	}
	// An account that may not search the directory above a path learns
	// nothing of the path, from stat and from df alike.
	c.run(ctx, "useradd", "--create-home", "--shell", "/bin/bash", "--", "visitor")
	c.run(ctx, "install", "--directory", "--mode", "0700", "--", setupTestDir+"/closed")
	c.run(ctx, "install", "--directory", "--mode", "0755", "--", setupTestDir+"/closed/within")
	for _, command := range [][]string{{"stat", "-c", "%u %g %a %U %G", "--"}, {"df", "-k", "--output=avail", "--"}} {
		closed := c.exec(ctx, execOptions{user: "visitor"}, command[0], append(command[1:], setupTestDir+"/closed/within")...)
		t.Logf("%s of a path below a directory that the account may not search: status %d, %q", command[0], closed.status, closed.stderr)
		if closed.status == 0 || closed.stdout != "" {
			t.Errorf("%s of a path below a directory that the account may not search: got %s, want a status other than zero and no output", command[0], closed)
		}
	}

	facts, err := ReadFacts(ctx, runner, readTestRoot, socket)
	set := Rights{Read: true, Mode: "2770", User: "root", Group: "root"}
	if err != nil || facts.StateRights != set || facts.LockRights != set || facts.SocketRights.Read || len(facts.MissingTools) != 0 {
		t.Errorf("ReadFacts of a state directory of root: got %+v and %v, want the rights %+v for both directories, no rights of a socket that does not exist, and no utility missing", facts, err, set)
	}

	// A socket with a group of its own, reached through a symbolic link as
	// /var/run/docker.sock may be. perl of the base system creates it.
	c.run(ctx, "groupadd", "--gid", "4242", "engine")
	c.run(ctx, "perl", "-MIO::Socket::UNIX", "-e", `IO::Socket::UNIX->new(Local => $ARGV[0], Listen => 1) or die "$!\n"`, setupTestDir+"/real.sock")
	c.run(ctx, "chgrp", "engine", setupTestDir+"/real.sock")
	c.run(ctx, "chmod", "0660", setupTestDir+"/real.sock")
	c.run(ctx, "ln", "-s", "real.sock", socket)
	// Another owner and another group, without names, and a mode that
	// others may write; the directory of the lock files with the group of
	// the socket and the sticky bit.
	c.run(ctx, "chown", "12345:54321", readTestRoot)
	c.run(ctx, "chmod", "2777", readTestRoot)
	c.run(ctx, "chgrp", "engine", locks)
	c.run(ctx, "chmod", "3770", locks)
	facts, err = ReadFacts(ctx, runner, readTestRoot, socket)
	t.Logf("facts of a state directory with other rights: %+v", facts)
	if want := (Rights{Read: true, UID: 12345, GID: 54321, Mode: "2777", User: "UNKNOWN", Group: "UNKNOWN"}); err != nil || facts.StateRights != want {
		t.Errorf("rights of the state directory: got %+v and %v, want %+v", facts.StateRights, err, want)
	}
	if want := (Rights{Read: true, GID: 4242, Mode: "3770", User: "root", Group: "engine"}); facts.LockRights != want {
		t.Errorf("rights of the directory of the lock files: got %+v, want %+v", facts.LockRights, want)
	}
	if want := (Rights{Read: true, GID: 4242, Mode: "660", User: "root", Group: "engine"}); facts.Socket != KindSocket || facts.SocketRights != want {
		t.Errorf("rights of the socket behind a symbolic link: got the kind %q and %+v, want a socket and %+v", facts.Socket, facts.SocketRights, want)
	}
	if facts.StateRights.Owner() != "number 12345" || facts.LockRights.OwningGroup() != "engine (4242)" {
		t.Errorf("names for a message: got %q and %q, want a number without a name and a name with its number", facts.StateRights.Owner(), facts.LockRights.OwningGroup())
	}
	// The rights of STA-003 again, with the group of the socket.
	c.run(ctx, "chown", "root:engine", readTestRoot, locks)
	c.run(ctx, "chmod", "2770", readTestRoot, locks)
	facts, err = ReadFacts(ctx, runner, readTestRoot, socket)
	if want := (Rights{Read: true, GID: 4242, Mode: "2770", User: "root", Group: "engine"}); err != nil || facts.StateRights != want || facts.LockRights != want {
		t.Errorf("rights of a state directory as server setup leaves it: got %+v, %+v and %v, want %+v for both", facts.StateRights, facts.LockRights, err, want)
	}
}

// dfOnTierOne runs df in the form of the fixed scripts, and the script of
// the free space, for a file system of 4 MiB.
func dfOnTierOne(ctx context.Context, t *testing.T, c *setupContainer, runner Runner) {
	t.Helper()
	empty := c.exec(ctx, execOptions{}, "df", "-k", "--output=avail", "--", smallFileSystem)
	t.Logf("df of an empty file system of 4 MiB: %q, status %d", empty.stdout, empty.status)
	if empty.status != 0 || empty.stdout != "Avail\n 4096\n" || empty.stderr != "" {
		t.Errorf("df of an empty file system of 4 MiB: got %s, want the heading Avail and the line \" 4096\"", empty)
	}
	absent := c.exec(ctx, execOptions{}, "df", "-k", "--output=avail", "--", smallFileSystem+"/absent")
	t.Logf("df of a path that does not exist: status %d, %q", absent.status, absent.stderr)
	if absent.status == 0 || absent.stdout != "" {
		t.Errorf("df of a path that does not exist: got %s, want a status other than zero and no output", absent)
	}
	// Variables of the environment that change the unit of df without -k
	// change nothing with it.
	sized := c.exec(ctx, execOptions{env: []string{"BLOCK_SIZE=1M", "DF_BLOCK_SIZE=1M", "POSIXLY_CORRECT=1"}}, "df", "-k", "--output=avail", "--", smallFileSystem)
	if sized.stdout != empty.stdout {
		t.Errorf("df with variables that name another unit: got %q, want %q", sized.stdout, empty.stdout)
	}

	free, err := ReadSpace(ctx, runner, smallFileSystem)
	if err != nil || free != 4096 {
		t.Errorf("ReadSpace of an empty file system of 4 MiB: got %d and %v, want 4096", free, err)
	}
	// A file of 1 MiB leaves 3 MiB, and a directory below the mount point
	// states the space of the file system that holds it.
	c.run(ctx, "mkdir", "-p", "--", smallFileSystem+"/data/deep")
	c.sh(ctx, `head -c 1048576 /dev/zero >"$1"`, smallFileSystem+"/data/file")
	free, err = ReadSpace(ctx, runner, smallFileSystem+"/data/deep")
	if err != nil || free != 3072 {
		t.Errorf("ReadSpace below the mount point, with 1 MiB written: got %d and %v, want 3072", free, err)
	}
	// The file system of the root directory, on which other programs of
	// the machine write: a number, and more than the small file system has.
	if root, err := ReadSpace(ctx, runner, "/"); err != nil || root <= 4096 {
		t.Errorf("ReadSpace of the root directory: got %d and %v, want more than 4096", root, err)
	}
	var failed *FailedError
	if _, err := ReadSpace(ctx, runner, smallFileSystem+"/absent"); !errors.As(err, &failed) || failed.Stage != StageSpace {
		t.Errorf("ReadSpace of a path that does not exist: got %v, want a failure of the stage %s", err, StageSpace)
	}
	// A full file system has no free space, which is a number as well.
	filled := c.exec(ctx, execOptions{}, "sh", "-c", `head -c 8388608 /dev/zero >"$1"`, "sh", smallFileSystem+"/fill")
	if filled.status == 0 {
		t.Fatalf("fill the file system of 4 MiB with 8 MiB: got status 0, want the write refused")
	}
	if free, err = ReadSpace(ctx, runner, smallFileSystem); err != nil || free != 0 {
		t.Errorf("ReadSpace of a full file system: got %d and %v, want 0", free, err)
	}
}
