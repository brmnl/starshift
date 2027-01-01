package script

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/script/scripttest"
)

// The survey states what "server check" and "server setup" establish
// about a server beyond its facts: the account, the platform, the access
// to the socket of the engine, and that flock and sync have the options
// that the fixed scripts use.
//
// Spec: HST-044, HST-037, HST-046
func TestReadSurvey(t *testing.T) {
	scripttest.Require(t)
	local := LocalRunner{Path: os.Getenv("PATH")}
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	socket := filepath.Join(dir, "docker.sock")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatalf("listen on a socket of the test: got %v, want no error", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	t.Run("without_a_state_directory", func(t *testing.T) {
		survey, err := ReadSurvey(t.Context(), local, state, socket)
		if err != nil {
			t.Fatalf("ReadSurvey: got %v, want the survey", err)
		}
		if survey.EUID != os.Geteuid() {
			t.Errorf("effective user: got %d, want %d", survey.EUID, os.Geteuid())
		}
		if survey.OSType != "Linux" {
			t.Errorf("kernel: got %q, want Linux", survey.OSType)
		}
		wanted := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
		if wanted != "" && survey.Architecture != wanted {
			t.Errorf("architecture: got %q from the %s, want %q", survey.Architecture, survey.ArchSource, wanted)
		}
		if survey.ArchSource != ArchFromKernel && survey.ArchSource != ArchFromShell {
			t.Errorf("source of the architecture: got %q, want %q or %q", survey.ArchSource, ArchFromKernel, ArchFromShell)
		}
		if survey.CPUs < 1 || survey.MemoryKiB < 1 {
			t.Errorf("resources: got %d processors and %d KiB, want both", survey.CPUs, survey.MemoryKiB)
		}
		if !survey.Shell || !survey.FlockExit || !survey.SyncOperand {
			t.Errorf("shell and utilities: got sh %t, flock with -E %t and sync with an operand %t, want all three", survey.Shell, survey.FlockExit, survey.SyncOperand)
		}
		if !survey.StatFormat || !survey.DfColumn {
			t.Errorf("stat and df: got the format of stat %t and the column of df %t, want both", survey.StatFormat, survey.DfColumn)
		}
		if !survey.SocketAccess {
			t.Errorf("socket: got no access, want the access of the account that created it")
		}
		if survey.Locks {
			t.Errorf("lock files: got a directory of them, want none without a state directory")
		}
	})
	t.Run("with_a_state_directory", func(t *testing.T) {
		locks := filepath.Join(state, "locks")
		if err := os.MkdirAll(locks, 0o750); err != nil {
			t.Fatalf("create the state directory: got %v, want no error", err)
		}
		if err := os.Chmod(locks, 0o770|os.ModeSetgid); err != nil { //nolint:gosec // The mode is that of the state directory of a server, in a temporary directory of the test.
			t.Fatalf("set the mode of the directory of the lock files: got %v, want no error", err)
		}
		survey, err := ReadSurvey(t.Context(), local, state, socket)
		if err != nil {
			t.Fatalf("ReadSurvey: got %v, want the survey", err)
		}
		if !survey.Locks || !survey.LocksUsable || !survey.LocksSetgid || survey.LocksSticky {
			t.Errorf("lock files: got %+v, want a directory that the account uses, with the group passed on and without the sticky bit", survey)
		}
		if !survey.SyncOperand {
			t.Errorf("sync: got no operand, want one with the state directory as the directory that is flushed")
		}
	})
	t.Run("no_socket", func(t *testing.T) {
		survey, err := ReadSurvey(t.Context(), local, state, filepath.Join(dir, "absent.sock"))
		if err != nil || survey.SocketAccess {
			t.Errorf("ReadSurvey: got access %t and %v, want no access to a socket that does not exist", survey.SocketAccess, err)
		}
	})
	t.Run("only_the_stated_utilities", func(t *testing.T) {
		// Besides the shell the survey starts flock, sync, stat and df.
		survey, err := ReadSurvey(t.Context(), LocalRunner{Path: toolDir(t, "bash", "flock", "sync", "stat", "df")}, state, socket)
		if err != nil || !survey.FlockExit || !survey.SyncOperand || !survey.StatFormat || !survey.DfColumn {
			t.Errorf("ReadSurvey with the four utilities alone: got %+v and %v, want each with the options of the fixed scripts", survey, err)
		}
	})
	t.Run("a_stat_and_a_df_without_the_options_of_the_fixed_scripts", func(t *testing.T) {
		// A stat that does not know the format and a df that does not know
		// the column answer in another form, or fail.
		tests := []struct {
			name     string
			utility  string
			text     string
			wantStat bool
			wantDf   bool
		}{
			{"no_stat", "stat", "#!/bin/sh\nexit 127\n", false, true},
			{"a_stat_with_another_format", "stat", "#!/bin/sh\necho '  File: /'\n", false, true},
			{"no_df", "df", "#!/bin/sh\nexit 127\n", true, false},
			{"a_df_with_the_whole_table", "df", "#!/bin/sh\nprintf 'Filesystem 1K-blocks Used Available Use%% Mounted on\\noverlay 100 50 50 50%% /\\n'\n", true, false},
			{"a_df_with_another_heading", "df", "#!/bin/sh\nprintf 'Free\\n 4096\\n'\n", true, false},
			{"a_df_with_a_second_file_system", "df", "#!/bin/sh\nprintf 'Avail\\n 4096\\n 4096\\n'\n", true, false},
			{"a_df_with_a_number_of_text", "df", "#!/bin/sh\nprintf 'Avail\\n 4.0M\\n'\n", true, false},
		}
		for _, tt := range tests {
			survey, err := ReadSurvey(t.Context(), LocalRunner{Path: searchPath(standIn(t, tt.utility, tt.text))}, state, socket)
			if err != nil || survey.StatFormat != tt.wantStat || survey.DfColumn != tt.wantDf {
				t.Errorf("%s: got the format of stat %t, the column of df %t and %v, want %t and %t", tt.name, survey.StatFormat, survey.DfColumn, err, tt.wantStat, tt.wantDf)
			}
		}
	})
	t.Run("values_without_their_form", func(t *testing.T) {
		for _, values := range [][2]string{{"relative", socket}, {state + "/", socket}, {state, "relative"}} {
			_, err := ReadSurvey(t.Context(), local, values[0], values[1])
			var failed *FailedError
			if !errors.As(err, &failed) || failed.Stage != StageValues {
				t.Errorf("ReadSurvey(%q, %q): got %v, want a failure of the stage %s", values[0], values[1], err, StageValues)
			}
		}
		var value *ValueError
		if _, err := ReadSurvey(t.Context(), local, "", socket); !errors.As(err, &value) {
			t.Errorf("ReadSurvey without a state directory: got %v, want a *ValueError", err)
		}
	})
}

const surveyOfDebian = `euid 1000
account deploy
ostype Linux
arch x86_64 kernel
os debian 13
osname Debian GNU/Linux 13 (trixie)
cpus 4
memory 8141204
sh yes
dpkg yes
package ca-certificates 20250419
package docker-ce 5:29.8.2-1~debian.13~trixie
client yes
daemon yes
socketaccess yes
member yes
key yes
source yes
systemd yes
boot yes
flock yes
sync yes
stat yes
df yes
locks yes yes no
end
`

// Spec: HST-044
func TestParseSurvey(t *testing.T) {
	got, ok := parseSurvey(surveyOfDebian)
	want := Survey{
		EUID: 1000, Account: "deploy", OSType: "Linux", Architecture: "x86_64", ArchSource: ArchFromKernel,
		OSID: "debian", OSVersion: "13", OSName: "Debian GNU/Linux 13 (trixie)", CPUs: 4, MemoryKiB: 8141204,
		Shell: true, Dpkg: true, Packages: map[string]string{"ca-certificates": "20250419", "docker-ce": "5:29.8.2-1~debian.13~trixie"},
		DockerProgram: true, EngineProgram: true, SocketAccess: true, GroupMember: true, KeyStored: true, SourceWritten: true,
		Systemd: true, StartAtBoot: true, FlockExit: true, SyncOperand: true, StatFormat: true, DfColumn: true,
		Locks: true, LocksUsable: true, LocksSetgid: true,
	}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("parseSurvey: got %+v and %t, want %+v", got, ok, want)
	}
	// What a server does not state is a dash, and is empty in the survey.
	unstated := strings.NewReplacer("os debian 13", "os - -", "arch x86_64 kernel", "arch - shell", "account deploy", "account ").Replace(surveyOfDebian)
	got, ok = parseSurvey(unstated)
	if !ok || got.OSID != "" || got.OSVersion != "" || got.Architecture != "" || got.ArchSource != ArchFromShell || got.Account != "" {
		t.Errorf("parseSurvey of a server that states no platform: got %+v and %t, want empty values", got, ok)
	}
	refused := map[string]string{
		"no_end":            strings.TrimSuffix(surveyOfDebian, "end\n"),
		"a_line_twice":      strings.Replace(surveyOfDebian, "sh yes\n", "sh yes\nsh yes\n", 1),
		"a_line_missing":    strings.Replace(surveyOfDebian, "flock yes\n", "", 1),
		"no_line_of_stat":   strings.Replace(surveyOfDebian, "stat yes\n", "", 1),
		"no_line_of_df":     strings.Replace(surveyOfDebian, "df yes\n", "", 1),
		"an_unknown_line":   strings.Replace(surveyOfDebian, "sh yes\n", "sh yes\nother yes\n", 1),
		"a_flag_that_is_no": strings.Replace(surveyOfDebian, "sync yes", "sync perhaps", 1),
		"a_negative_user":   strings.Replace(surveyOfDebian, "euid 1000", "euid -1", 1),
		"an_unknown_source": strings.Replace(surveyOfDebian, "arch x86_64 kernel", "arch x86_64 guess", 1),
		"a_package_alone":   strings.Replace(surveyOfDebian, "package ca-certificates 20250419", "package ca-certificates", 1),
		"two_lock_words":    strings.Replace(surveyOfDebian, "locks yes yes no", "locks yes yes", 1),
		"a_long_value":      strings.Replace(surveyOfDebian, "osname Debian", "osname "+strings.Repeat("x", maxFact), 1),
		"memory_as_a_word":  strings.Replace(surveyOfDebian, "memory 8141204", "memory much", 1),
	}
	for name, text := range refused {
		if got, ok := parseSurvey(text); ok {
			t.Errorf("%s: got %+v, want the text refused", name, got)
		}
	}
}

func FuzzParseSurvey(f *testing.F) {
	f.Add(surveyOfDebian)
	f.Add("end\n")
	f.Add("euid 0\naccount root\nlocks yes no no\nend\n")
	f.Fuzz(func(t *testing.T, text string) {
		survey, ok := parseSurvey(text)
		if !ok {
			return
		}
		if survey.EUID < 0 || survey.CPUs < 0 || survey.MemoryKiB < 0 {
			t.Errorf("parseSurvey(%q): got the negative number of %+v", text, survey)
		}
		if survey.ArchSource != ArchFromKernel && survey.ArchSource != ArchFromShell {
			t.Errorf("parseSurvey(%q): got the source %q of the architecture", text, survey.ArchSource)
		}
	})
}

// The probe prints its one line and ends when its input ends. A session
// that prints anything else, on either stream, or nothing, is reported
// with the first bytes of what it printed.
//
// Spec: HST-044, HST-048
func TestProbe(t *testing.T) {
	scripttest.Require(t)
	euid, err := Probe(t.Context(), LocalRunner{Path: os.Getenv("PATH")})
	if err != nil || euid != os.Geteuid() {
		t.Errorf("Probe: got %d and %v, want the effective user %d", euid, err, os.Geteuid())
	}
	tests := []struct {
		name string
		out  Output
		want string
	}{
		{"text_of_a_start-up_file", Output{Stdout: []byte("Welcome\nstarshift probe 1000\n")}, `standard output began with "Welcome?starshift probe 1000?"`},
		{"text_on_standard_error", Output{Stdout: []byte("starshift probe 1000\n"), Stderr: []byte("stdin: is not a tty\n")}, `standard error began with "stdin: is not a tty?"`},
		{"a_password_is_required", Output{Status: 1, Stderr: []byte("sudo: a password is required\n")}, `status 1`},
		{"nothing", Output{Status: 127}, "it printed nothing"},
		{"a_status_with_the_line", Output{Status: 3, Stdout: []byte("starshift probe 0\n")}, "status 3"},
		{"bytes_that_are_no_text", Output{Stdout: []byte("\x1b[31m\x00" + strings.Repeat("a", 300))}, `"?[31m?` + strings.Repeat("a", maxShown-6) + `"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Probe(t.Context(), probeRunner{out: tt.out})
			var output *OutputError
			if !errors.As(err, &output) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Probe: got %v, want an *OutputError that states %q", err, tt.want)
			}
		})
	}
	if _, err := Probe(t.Context(), probeRunner{err: context.DeadlineExceeded}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Probe of a session that did not end: got %v, want the error of the runner", err)
	}
}

// The answer of the probe under the command line of the shell as root
// tells why the shell did not start: no sudo, a password that is needed,
// or an account that no rule permits. The lines are those that sudo and
// its implementation in Rust printed in the containers of
// TestRootIntegration_TierOne (F-967 to F-969).
//
// Spec: HST-046, HST-048
func TestRootRefusal(t *testing.T) {
	tests := []struct {
		name string
		out  Output
		want string
	}{
		{"no_sudo", Output{Status: 127, Stderr: []byte("bash: line 1: sudo: command not found\n")}, RootNotInstalled},
		{"no_sudo_and_another_shell", Output{Status: 127, Stderr: []byte("sh: 1: sudo: not found\n")}, RootNotInstalled},
		{"a_password_is_required", Output{Status: 1, Stderr: []byte("sudo: a password is required\n")}, RootPasswordNeeded},
		{"interactive_authentication", Output{Status: 1, Stderr: []byte("sudo: interactive authentication is required\n")}, RootPasswordNeeded},
		{"no_rule_for_the_account", Output{Status: 1, Stderr: []byte("sudo: I'm sorry deploy. I'm afraid I can't do that\n")}, RootNotPermitted},
		{"another_line_of_sudo", Output{Status: 1, Stderr: []byte("sudo: unable to resolve host web1\n")}, RootOther},
		{"a_line_before_the_line_of_sudo", Output{Status: 1, Stderr: []byte("Welcome\nsudo: a password is required\n")}, RootOther},
		{"the_line_with_the_status_zero", Output{Status: 0, Stderr: []byte("sudo: a password is required\n")}, RootOther},
		{"the_line_with_output", Output{Status: 1, Stdout: []byte("Welcome\n"), Stderr: []byte("sudo: a password is required\n")}, RootOther},
		{"nothing", Output{Status: 1}, RootOther},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Probe(t.Context(), probeRunner{out: tt.out})
			var output *OutputError
			if !errors.As(err, &output) {
				t.Fatalf("Probe: got %v, want an *OutputError", err)
			}
			if got := RootRefusal(output); got != tt.want {
				t.Errorf("RootRefusal: got %q, want %q", got, tt.want)
			}
		})
	}
}

// probeRunner answers every script with one output or one error.
type probeRunner struct {
	out Output
	err error
}

func (r probeRunner) Run(context.Context, Script, []byte) (Output, error) { return r.out, r.err }

// Spec: HST-044
func TestParseProbe(t *testing.T) {
	tests := []struct {
		line string
		euid int
		ok   bool
	}{
		{"starshift probe 0\n", 0, true},
		{"starshift probe 1000\n", 1000, true},
		{"starshift probe 1000", 0, false},
		{"starshift probe \n", 0, false},
		{"starshift probe -1\n", 0, false},
		{"starshift probe 1 2\n", 0, false},
		{"starshift probe 12345678901\n", 0, false},
		{"hello\nstarshift probe 0\n", 0, false},
		{"", 0, false},
	}
	for _, tt := range tests {
		if euid, ok := ParseProbe(tt.line); euid != tt.euid || ok != tt.ok {
			t.Errorf("ParseProbe(%q): got %d and %t, want %d and %t", tt.line, euid, ok, tt.euid, tt.ok)
		}
	}
}

func FuzzParseProbe(f *testing.F) {
	f.Add("starshift probe 0\n")
	f.Add("starshift probe 1000\n")
	f.Add("starshift probe x\n")
	f.Fuzz(func(t *testing.T, line string) {
		if euid, ok := ParseProbe(line); ok && euid < 0 {
			t.Errorf("ParseProbe(%q): got the negative user %d", line, euid)
		}
	})
}

// The command line of the shell as root is the shell of the fixed scripts
// under sudo, which never asks for a password.
//
// Spec: HST-036, HST-048
func TestRootCommand(t *testing.T) {
	if got := strings.Join(RootShell(), " "); got != RootCommand {
		t.Errorf("RootCommand: got %q, want the words of RootShell %q", RootCommand, got)
	}
	if want := "sudo -n " + RemoteCommand; RootCommand != want {
		t.Errorf("RootCommand: got %q, want %q", RootCommand, want)
	}
}
