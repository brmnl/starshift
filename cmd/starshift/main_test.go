package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The test of this file runs the program as a process of its own and
// sends it real signals. The process is the test binary, which runs the
// main function when the variable mainVariable is set. Its OpenSSH client
// is the test binary as well, under the name of the client: a stand-in
// that reports a version and otherwise stays until it is ended. The test
// sends signals to the process that it started and to no other, and every
// folder of the process lies below the temporary directory of the test.

const (
	// mainVariable makes the test binary run the main function.
	mainVariable = "STARSHIFT_TEST_RUN_MAIN"
	// clientProgram is the name under which the OpenSSH client is looked
	// up.
	clientProgram = "ssh"
	// hangingFile is the named pipe through which a stand-in tells the
	// test that it runs, and alivePrefix begins the name of the file that
	// a stand-in keeps locked while it lives.
	hangingFile = "hanging"
	alivePrefix = "alive."
	// inheritedDescriptor is the number under which the process of the
	// test receives an open file from the test, as a terminal or a CI
	// system leaves one, and inheritedPrefix begins the name of the file
	// that a stand-in creates when it finds that descriptor open.
	inheritedDescriptor = 10
	inheritedPrefix     = "inherited."

	firstSignalText  = " received: stopping in an orderly way; a second signal ends starshift at once\n"
	secondSignalText = " received again: ending at once; the command changes no server; next: run the command again\n"

	// oneServer is a valid configuration with the one server web1.
	oneServer = `version: 1
project: myapp
image: registry.example.com/myapp/web
servers:
  web1:
    host: 192.0.2.11
    user: deploy
services:
  web:
    port: 8080
`
)

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == clientProgram {
		standIn()
		return
	}
	if os.Getenv(mainVariable) != "" {
		main()
		return
	}
	m.Run()
}

// The program names the system-wide known hosts files of the machine, the
// ones that the OpenSSH client reads when no configuration names others.
// The test only compares the names: it reads neither file, and the process
// of the other test of this file runs with the isolated profile, with
// which the files are no trust source.
//
// Spec: HST-010
func TestSystemKnownHosts(t *testing.T) {
	want := []string{"/etc/ssh/ssh_known_hosts", "/etc/ssh/ssh_known_hosts2"}
	if got := systemKnownHosts(); !slices.Equal(got, want) {
		t.Errorf("systemKnownHosts: got %q, want %q", got, want)
	}
}

// standIn acts as the OpenSSH client. It reports a version, and for every
// other start it stays until it is ended: it holds the lock of a file of
// its own for as long as it lives, and it tells the test that it runs.
func standIn() {
	directory := filepath.Dir(os.Args[0])
	// A file that was open when starshift was started is open in no
	// program that it starts (SEC-011).
	var inherited syscall.Stat_t
	if syscall.Fstat(inheritedDescriptor, &inherited) == nil {
		if err := os.WriteFile(filepath.Join(directory, inheritedPrefix+strconv.Itoa(os.Getpid())), nil, 0o600); err != nil { //nolint:gosec // The file lies in a temporary directory of the test.
			panic(err)
		}
	}
	if slices.Equal(os.Args[1:], []string{"-V"}) {
		if _, err := fmt.Fprint(os.Stderr, "OpenSSH_9.9p1, OpenSSL 3.0.13 30 Jan 2024\n"); err != nil {
			panic(err)
		}
		syscall.Exit(0)
	}
	alive, err := os.OpenFile(filepath.Join(directory, alivePrefix+strconv.Itoa(os.Getpid())), os.O_RDONLY|os.O_CREATE, 0o600) //nolint:gosec // The file lies in a temporary directory of the test.
	if err != nil {
		panic(err)
	}
	if err := syscall.Flock(int(alive.Fd()), syscall.LOCK_EX); err != nil {
		panic(err)
	}
	pipe, err := os.OpenFile(filepath.Join(directory, hangingFile), os.O_WRONLY, 0) //nolint:gosec // The pipe lies in a temporary directory of the test.
	if err != nil {
		panic(err)
	}
	if _, err := pipe.WriteString("running\n"); err != nil {
		panic(err)
	}
	if err := pipe.Close(); err != nil {
		panic(err)
	}
	time.Sleep(time.Minute)
}

// surroundings holds the folders of one process of the test.
type surroundings struct {
	project, client, home, runtime, temporary string
}

// newSurroundings creates the folders of one process: a project with the
// configuration, the folder of the stand-in with its named pipe, and the
// folders that the variables HOME, XDG_RUNTIME_DIR and TMPDIR name.
func newSurroundings(t *testing.T) surroundings {
	t.Helper()
	s := surroundings{project: t.TempDir(), client: t.TempDir(), home: t.TempDir(), temporary: t.TempDir()}
	s.runtime = filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(s.runtime, 0o700); err != nil {
		t.Fatalf("create the runtime folder of the test: got error %v, want none", err)
	}
	if err := os.WriteFile(filepath.Join(s.project, "starshift.yaml"), []byte(oneServer), 0o600); err != nil {
		t.Fatalf("write the configuration: got error %v, want none", err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: got error %v, want none", err)
	}
	if err := os.Symlink(binary, filepath.Join(s.client, clientProgram)); err != nil {
		t.Fatalf("place the stand-in: got error %v, want none", err)
	}
	if err := syscall.Mkfifo(filepath.Join(s.client, hangingFile), 0o600); err != nil {
		t.Fatalf("create the named pipe of the stand-in: got error %v, want none", err)
	}
	return s
}

// leftovers returns what the process left on the machine: the runtime
// directories below the folders of the test.
func (s surroundings) leftovers(t *testing.T) []string {
	t.Helper()
	var left []string
	for _, folder := range []string{filepath.Join(s.runtime, "starshift"), s.temporary} {
		entries, err := os.ReadDir(folder)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("read %s: got error %v, want none", folder, err)
		}
		for _, entry := range entries {
			left = append(left, filepath.Join(folder, entry.Name()))
		}
	}
	return left
}

// standInsEnded reports whether every stand-in of the process has ended,
// and how many were started. A stand-in holds the lock of its file while
// it lives, so no signal is sent to find out.
func (s surroundings) standInsEnded(t *testing.T) (started int, ended bool) {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(s.client, alivePrefix+"*"))
	if err != nil {
		t.Fatalf("list the files of the stand-ins: got error %v, want none", err)
	}
	ended = true
	for _, name := range names {
		file, err := os.Open(name) //nolint:gosec // The file lies in a temporary directory of the test.
		if err != nil {
			t.Fatalf("open the file of a stand-in: got error %v, want none", err)
		}
		// A process that was killed gives the lock up when the system has
		// ended it, so the lock is waited for.
		taken := make(chan error, 1)
		go func() { taken <- syscall.Flock(int(file.Fd()), syscall.LOCK_EX) }()
		select {
		case err := <-taken:
			if err != nil {
				t.Errorf("lock of the file of a stand-in: got error %v, want the lock", err)
			}
		case <-time.After(30 * time.Second):
			ended = false
		}
		if err := file.Close(); err != nil {
			t.Errorf("close the file of a stand-in: got error %v, want none", err)
		}
	}
	return len(names), ended
}

// fullPipe returns a pipe that takes nothing more: a write to it stays
// until the pipe is read or closed.
func fullPipe(t *testing.T) (reader, writer *os.File) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create a pipe: got error %v, want none", err)
	}
	raw, err := writer.SyscallConn()
	if err != nil {
		t.Fatalf("reach the pipe: got error %v, want none", err)
	}
	chunk := bytes.Repeat([]byte{'.'}, 4096)
	for full := false; !full; {
		var writeErr error
		err := raw.Write(func(descriptor uintptr) bool {
			_, writeErr = syscall.Write(int(descriptor), chunk)
			return true
		})
		switch {
		case err != nil:
			t.Fatalf("fill the pipe: got error %v, want none", err)
		case errors.Is(writeErr, syscall.EAGAIN):
			full = true
		case writeErr != nil:
			t.Fatalf("fill the pipe: got error %v, want none", writeErr)
		}
	}
	return reader, writer
}

// watched keeps what a process writes to standard error and reports when
// a text has been written.
type watched struct {
	mu   sync.Mutex
	text strings.Builder
	want string
	seen chan struct{}
	once sync.Once
}

func (w *watched) read(from io.Reader) {
	lines := bufio.NewReader(from)
	for {
		line, err := lines.ReadString('\n')
		w.mu.Lock()
		w.text.WriteString(line)
		found := strings.Contains(w.text.String(), w.want)
		w.mu.Unlock()
		if found {
			w.once.Do(func() { close(w.seen) })
		}
		if err != nil {
			return
		}
	}
}

func (w *watched) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.text.String()
}

// The program receives real signals. The first signal ends server trust
// in an orderly way: it states the signal, reports the result so far,
// removes the runtime directory, leaves no client process and ends with
// the status 130 after SIGINT and 143 after SIGTERM or SIGHUP. A second
// signal during the orderly stop ends the process at once, with the
// status of the first signal.
//
// Cases HST-011-2 and HST-042-3, for server trust, and case CLI-033-1 as
// far as server trust shows it.
//
// The process is started with one more open file than its standard
// streams, and no client that it starts holds that file (case SEC-011-8,
// for the OpenSSH client).
//
// Spec: SEC-011
// Spec: CLI-032
// Spec: CLI-033
// Spec: CLI-028
// Spec: HST-011
// Spec: HST-042
func TestSignals_ProcessThatReceivesRealSignals(t *testing.T) {
	tests := []struct {
		name string
		// first is sent when the client waits for a server, and second,
		// where one is given, during the orderly stop that follows.
		first, second syscall.Signal
		firstName     string
		secondName    string
		wantStatus    int
	}{
		{name: "interrupt", first: syscall.SIGINT, firstName: "SIGINT", wantStatus: 130},
		{name: "termination", first: syscall.SIGTERM, firstName: "SIGTERM", wantStatus: 143},
		{name: "hangup", first: syscall.SIGHUP, firstName: "SIGHUP", wantStatus: 143},
		{name: "two_interrupts", first: syscall.SIGINT, firstName: "SIGINT", second: syscall.SIGINT, secondName: "SIGINT", wantStatus: 130},
		{name: "interrupt_then_termination", first: syscall.SIGINT, firstName: "SIGINT", second: syscall.SIGTERM, secondName: "SIGTERM", wantStatus: 130},
		{name: "termination_then_interrupt", first: syscall.SIGTERM, firstName: "SIGTERM", second: syscall.SIGINT, secondName: "SIGINT", wantStatus: 143},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSurroundings(t)
			// A process that does not end is ended with the test.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			binary, err := os.Executable()
			if err != nil {
				t.Fatalf("find the test binary: got error %v, want none", err)
			}
			cmd := exec.CommandContext(ctx, binary, "server", "trust", "--accept-new") //nolint:gosec // The program is the test binary itself.
			cmd.Dir = s.project
			cmd.Env = []string{
				mainVariable + "=1", "PATH=" + s.client, "HOME=" + s.home, "USER=operator", "LOGNAME=operator",
				"XDG_RUNTIME_DIR=" + s.runtime, "TMPDIR=" + s.temporary, "STARSHIFT_SSH_PROFILE=isolated",
			}
			// With a second signal, standard output takes nothing: the
			// orderly stop cannot end before the second signal arrives.
			var stdout bytes.Buffer
			if tt.second == 0 {
				cmd.Stdout = &stdout
			} else {
				reader, writer := fullPipe(t)
				cmd.Stdout = writer
				defer func() {
					if err := errors.Join(writer.Close(), reader.Close()); err != nil {
						t.Errorf("close the pipe: got error %v, want none", err)
					}
				}()
			}
			// The process inherits an open file under the number
			// inheritedDescriptor: the entries before it stay closed.
			left, err := os.Open(os.DevNull)
			if err != nil {
				t.Fatalf("open the file that the process inherits: got error %v, want none", err)
			}
			defer func() { _ = left.Close() }()
			cmd.ExtraFiles = make([]*os.File, inheritedDescriptor-2)
			cmd.ExtraFiles[inheritedDescriptor-3] = left
			stderrPipe, err := cmd.StderrPipe()
			if err != nil {
				t.Fatalf("open standard error of the process: got error %v, want none", err)
			}
			stderr := &watched{want: tt.firstName + firstSignalText, seen: make(chan struct{})}
			// The pipe is opened for reading and writing, so that the open
			// does not wait for the stand-in.
			hanging, err := os.OpenFile(filepath.Join(s.client, hangingFile), os.O_RDWR, 0)
			if err != nil {
				t.Fatalf("open the named pipe of the stand-in: got error %v, want none", err)
			}
			defer func() { _ = hanging.Close() }()

			if err := cmd.Start(); err != nil {
				t.Fatalf("start the process: got error %v, want none", err)
			}
			var reading sync.WaitGroup
			reading.Go(func() { stderr.read(stderrPipe) })

			// The client waits for the server: the first signal.
			if n, err := hanging.Read(make([]byte, 1)); n != 1 {
				t.Fatalf("report of the stand-in: got error %v, want its line", err)
			}
			if err := cmd.Process.Signal(tt.first); err != nil {
				t.Fatalf("send %s to the process: got error %v, want none", tt.firstName, err)
			}
			if tt.second != 0 {
				// The process has stated the first signal and stops.
				<-stderr.seen
				if err := cmd.Process.Signal(tt.second); err != nil {
					t.Fatalf("send %s to the process: got error %v, want none", tt.secondName, err)
				}
			}
			reading.Wait()
			err = cmd.Wait()

			var ended *exec.ExitError
			if !errors.As(err, &ended) || ended.ExitCode() != tt.wantStatus {
				t.Errorf("end of the process: got %v, want the exit status %d\nstandard error: %s", err, tt.wantStatus, stderr)
			}
			if got := stderr.String(); !strings.Contains(got, tt.firstName+firstSignalText) {
				t.Errorf("standard error: got %q, want the line of the first signal", got)
			}
			if tt.second == 0 {
				for _, want := range []string{"Error: the command was interrupted by " + tt.firstName + " (interrupted.signal)\n", "the host keys of the server web1 were being read"} {
					if !strings.Contains(stderr.String(), want) {
						t.Errorf("standard error: got %q, want it to contain %q", stderr.String(), want)
					}
				}
				if want := "web1: not trusted (interrupted.signal)\n.starshift/known_hosts trusts 0 of 1 selected server.\n"; stdout.String() != want {
					t.Errorf("standard output: got %q, want %q", stdout.String(), want)
				}
			} else {
				// The command changes no server, so its line says that and
				// names neither status nor recover.
				if want := tt.secondName + secondSignalText; !strings.Contains(stderr.String(), want) {
					t.Errorf("standard error: got %q, want it to contain %q", stderr.String(), want)
				}
				for _, unwanted := range []string{"starshift status", "starshift recover", "can be incomplete"} {
					if strings.Contains(stderr.String(), unwanted) {
						t.Errorf("standard error: got %q, want it without %q", stderr.String(), unwanted)
					}
				}
				if strings.Contains(stderr.String(), "Error:") {
					t.Errorf("standard error: got %q, want no report after the end at once", stderr.String())
				}
			}

			// Nothing is left on the machine.
			if left := s.leftovers(t); len(left) != 0 {
				t.Errorf("after the process: got %q, want no runtime directory", left)
			}
			if started, ended := s.standInsEnded(t); started == 0 || !ended {
				t.Errorf("stand-ins of the process: got %d started and all ended: %t, want one or more, all ended", started, ended)
			}
			if holders, err := filepath.Glob(filepath.Join(s.client, inheritedPrefix+"*")); err != nil || len(holders) != 0 {
				t.Errorf("clients that hold the file which the process inherited: got %q and the error %v, want none", holders, err)
			}
			if _, err := os.Stat(filepath.Join(s.project, ".starshift", "known_hosts")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("project file: got the error %v, want no file: nothing was recorded", err)
			}
			if entries, err := os.ReadDir(s.home); err != nil || len(entries) != 0 {
				t.Errorf("home directory of the test: got %d entries and error %v, want nothing written", len(entries), err)
			}
		})
	}
}

// While a deployment runs, the limit of the process for the size of a
// core file is 0, the soft and the hard limit: the system writes no core
// file that could hold a secret value. The test reads the limits of the
// process from the system while its OpenSSH client waits for the server,
// and then ends the process.
//
// Case SCT-030-5.
//
// Spec: SCT-030
func TestCoreDumps_ProcessOfADeployment(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limits of another process are read from /proc, which Linux provides")
	}
	s := newSurroundings(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	binary, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: got error %v, want none", err)
	}
	cmd := exec.CommandContext(ctx, binary, "deploy", "--version", "1.0.0", "--yes") //nolint:gosec // The program is the test binary itself.
	cmd.Dir = s.project
	cmd.Env = []string{
		mainVariable + "=1", "PATH=" + s.client, "HOME=" + s.home, "USER=operator", "LOGNAME=operator",
		"XDG_RUNTIME_DIR=" + s.runtime, "TMPDIR=" + s.temporary, "STARSHIFT_SSH_PROFILE=isolated",
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// The pipe is opened for reading and writing, so that the open does
	// not wait for the stand-in.
	hanging, err := os.OpenFile(filepath.Join(s.client, hangingFile), os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open the named pipe of the stand-in: got error %v, want none", err)
	}
	defer func() { _ = hanging.Close() }()
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the process: got error %v, want none", err)
	}
	// The client waits for the server, so the deployment runs.
	if n, err := hanging.Read(make([]byte, 1)); n != 1 {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("report of the stand-in: got error %v, want its line\nstandard error: %s", err, stderr.String())
	}
	limits, readErr := os.ReadFile(filepath.Join("/proc", strconv.Itoa(cmd.Process.Pid), "limits"))
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Errorf("send SIGTERM to the process: got error %v, want none", err)
	}
	var ended *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &ended) || ended.ExitCode() != 143 {
		t.Errorf("end of the process: got %v, want the exit status 143\nstandard error: %s", err, stderr.String())
	}
	if readErr != nil {
		t.Fatalf("read the limits of the process: got error %v, want none", readErr)
	}
	var core []string
	for line := range strings.Lines(string(limits)) {
		if rest, found := strings.CutPrefix(line, "Max core file size"); found {
			core = strings.Fields(rest)
		}
	}
	if len(core) < 2 || core[0] != "0" || core[1] != "0" {
		t.Errorf("limit of the size of a core file: got %q, want 0 soft and 0 hard\nlimits: %s", core, limits)
	}
	if started, ended := s.standInsEnded(t); started == 0 || !ended {
		t.Errorf("stand-ins of the process: got %d started and all ended: %t, want one or more, all ended", started, ended)
	}
	if left := s.leftovers(t); len(left) != 0 {
		t.Errorf("after the process: got %q, want no runtime directory", left)
	}
}

// The program runs with its standard output on /dev/full, the device to
// which every write fails as it does on a full disk. It ends with the exit
// status 1 and states the failure on standard error, in both forms, also
// where a command writes its result only once at its end.
//
// Case CLI-028-7.
//
// Spec: CLI-028
func TestFullStandardOutput(t *testing.T) {
	const device = "/dev/full"
	if _, err := os.Stat(device); err != nil {
		t.Skipf("the machine has no device %s", device)
	}
	for _, args := range [][]string{
		{"version"}, {"version", "--output", "json"}, {"--help"}, {"config", "show"}, {"config", "validate", "--output", "json"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			s := newSurroundings(t)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			binary, err := os.Executable()
			if err != nil {
				t.Fatalf("find the test binary: got error %v, want none", err)
			}
			full, err := os.OpenFile(device, os.O_WRONLY, 0)
			if err != nil {
				t.Fatalf("open %s: got error %v, want none", device, err)
			}
			defer func() { _ = full.Close() }()
			cmd := exec.CommandContext(ctx, binary, args...) //nolint:gosec // The program is the test binary itself.
			cmd.Dir = s.project
			cmd.Env = []string{
				mainVariable + "=1", "PATH=" + s.client, "HOME=" + s.home, "USER=operator", "LOGNAME=operator",
				"XDG_RUNTIME_DIR=" + s.runtime, "TMPDIR=" + s.temporary,
			}
			var stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = full, &stderr
			err = cmd.Run()
			var ended *exec.ExitError
			if !errors.As(err, &ended) || ended.ExitCode() != 1 {
				t.Errorf("end of the process: got %v, want the exit status 1", err)
			}
			if got := stderr.String(); strings.Count(got, "(output.not_written)") != 1 || !strings.Contains(got, "no space left on device") {
				t.Errorf("standard error: got %q, want the error of the result once, with its cause", got)
			}
		})
	}
}
