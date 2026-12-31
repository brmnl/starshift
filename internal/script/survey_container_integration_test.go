//go:build integration

package script

import (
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
// Spec: HST-037, HST-044, HST-045
func TestSurveyIntegration_TierOne(t *testing.T) {
	ctx := setupWithin(t, 20*time.Minute)
	versions := map[string]string{"debian-13": "13", "ubuntu-24.04": "24.04", "ubuntu-26.04": "26.04"}
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			c := startSetupContainer(ctx, t, image)
			for _, utility := range []string{"bash", "flock", "sync"} {
				t.Logf("%s: %s", utility, firstLineOf(c.run(ctx, utility, "--version")))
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
		})
	}
}
