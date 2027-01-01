package script

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// The positions of the values of a lock session.
const (
	sessionRoot = iota
	sessionOperation
	sessionInfo
	sessionLifetime
	sessionRepeat
	sessionStepWait
	sessionEndWait
	sessionHeed
	sessionLock
	sessionStep
	sessionHolder
	sessionEvict
	sessionFreeze
	sessionServerFreeze
	sessionCount
	sessionFirstDir
)

// Spec: HST-036
func TestSessionRequest_Values(t *testing.T) {
	request := SessionRequest{
		Root:             "/var/lib/starshift",
		Operation:        operation,
		Info:             []string{"kind=deploy", "operator=ana@laptop"},
		Lock:             Lock{File: "locks/shop/production/lock", StepFile: "locks/shop/production/step.lock", HolderFile: "projects/shop/production/holder"},
		EvictFile:        "projects/shop/production/evict",
		FreezeFile:       "projects/shop/production/freeze",
		ServerFreezeFile: "freeze",
		Dirs:             []string{"projects/shop/production", "projects/shop/production/releases"},
		Lifetime:         30 * time.Second,
		Repeat:           0,
		StepWait:         60 * time.Second,
		EndWait:          5 * time.Second,
	}
	want := []string{
		"/var/lib/starshift", operation, "kind=deploy\noperator=ana@laptop\n", "30", "0", "60", "5", "1",
		"locks/shop/production/lock", "locks/shop/production/step.lock", "projects/shop/production/holder",
		"projects/shop/production/evict", "projects/shop/production/freeze", "freeze",
		"2", "projects/shop/production", "projects/shop/production/releases",
	}
	got, err := request.values()
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("values: got %q and %v, want %q", got, err, want)
	}

	request.IgnoreFreeze = true
	request.Info = nil
	request.Dirs = nil
	got, err = request.values()
	if err != nil || got[sessionHeed] != "0" || got[sessionInfo] != "" || got[sessionCount] != "0" || len(got) != sessionFirstDir {
		t.Errorf("values of a lock command: got %q and %v, want no freeze heeded, no line and no directory", got, err)
	}

	tests := []struct {
		name   string
		change func(r *SessionRequest)
		want   string
	}{
		{name: "operation_too_short", change: func(r *SessionRequest) { r.Operation = operation[:31] }, want: "operation"},
		{name: "operation_empty", change: func(r *SessionRequest) { r.Operation = "" }, want: "operation"},
		{name: "info_with_a_line_feed", change: func(r *SessionRequest) { r.Info = []string{"kind=deploy\n" + otherOperation} }, want: "info"},
		{name: "info_too_long", change: func(r *SessionRequest) { r.Info = []string{strings.Repeat("a", 4096)} }, want: "info"},
		{name: "info_with_a_nul_byte", change: func(r *SessionRequest) { r.Info = []string{"kind=\x00"} }, want: "value"},
		{name: "lifetime_of_zero", change: func(r *SessionRequest) { r.Lifetime = 0 }, want: "seconds"},
		{name: "lifetime_below_a_second", change: func(r *SessionRequest) { r.Lifetime = 500 * time.Millisecond }, want: "seconds"},
		{name: "lifetime_with_a_fraction", change: func(r *SessionRequest) { r.Lifetime = 1500 * time.Millisecond }, want: "seconds"},
		{name: "lifetime_too_long", change: func(r *SessionRequest) { r.Lifetime = 10000 * time.Second }, want: "seconds"},
		{name: "repeat_below_zero", change: func(r *SessionRequest) { r.Repeat = -time.Second }, want: "seconds"},
		{name: "step_wait_of_zero", change: func(r *SessionRequest) { r.StepWait = 0 }, want: "seconds"},
		{name: "end_wait_of_zero", change: func(r *SessionRequest) { r.EndWait = 0 }, want: "seconds"},
		{name: "too_many_directories", change: func(r *SessionRequest) { r.Dirs = make([]string, 17) }, want: "directories"},
		{name: "path_with_a_nul_byte", change: func(r *SessionRequest) { r.EvictFile = "evict\x00" }, want: "value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			changed := request
			tt.change(&changed)
			_, err := StartSession(t.Context(), noStreamRunner{t}, changed)
			var value *ValueError
			if !errors.As(err, &value) || value.Name != tt.want {
				t.Errorf("StartSession: got %v, want a ValueError for %q", err, tt.want)
			}
			if err != nil && strings.ContainsAny(err.Error(), "\x00\n") {
				t.Errorf("got the message %q, want none that repeats the value", err)
			}
		})
	}
}

// noStreamRunner fails the test when a session is started.
type noStreamRunner struct{ t *testing.T }

func (r noStreamRunner) Start(context.Context, Script, []byte) (Stream, error) {
	r.t.Errorf("got a started session, want the request refused before")
	return nil, errors.New("not started")
}

// raw sends an input to the shell of the fixture, closes it and returns
// what the shell wrote and how it ended. No process of the shell survives
// the call.
func (f *fixture) raw(text string, rest []byte) (string, Output) {
	f.t.Helper()
	stream, err := f.dir.Runner.(StreamRunner).Start(f.t.Context(), Script{name: LockSession().name, text: text}, rest)
	if err != nil {
		f.t.Fatalf("start the shell: got %v, want no error", err)
	}
	if err := stream.CloseInput(); err != nil {
		f.t.Fatalf("close the input: got %v, want no error", err)
	}
	written, err := io.ReadAll(stream)
	if err != nil {
		f.t.Fatalf("read the output: got %v, want no error", err)
	}
	out, err := stream.Wait()
	if err != nil {
		f.t.Fatalf("wait for the shell: got %v, want no error", err)
	}
	noSurvivor(f.t, stream.(*LocalStream).Pid())
	return string(written), out
}

// sendSession starts a session with the given values, without the checks
// that StartSession makes, ends its input after them and returns the
// outcome of its acquisition.
func (f *fixture) sendSession(request SessionRequest, values []string) error {
	f.t.Helper()
	framed, err := frame(values...)
	if err != nil {
		f.t.Fatalf("frame the values: got %v, want no error", err)
	}
	stream, err := f.dir.Runner.(StreamRunner).Start(f.t.Context(), LockSession(), framed)
	if err != nil {
		f.t.Fatalf("start the shell: got %v, want no error", err)
	}
	if err := stream.CloseInput(); err != nil {
		f.t.Fatalf("close the input: got %v, want no error", err)
	}
	s := newSession(stream, request)
	group := pidOf(f.t, s)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = s.Close(ctx) // the caller has the outcome; here the session only must end
		noSurvivor(f.t, group)
	}()
	return s.Acquire(within(f.t))
}

// A value outside its form makes the session end before it tries a lock,
// and nothing in the state directory changes.
//
// Spec: SEC-015, SEC-018, STA-002
func TestSession_RefusesValuesOutsideTheirForm(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	f.mkdir("real")
	if err := f.files.Symlink("real", "link"); err != nil {
		t.Fatalf("create a symbolic link: got %v, want no error", err)
	}
	if err := os.Symlink(f.root, f.root+"-link"); err != nil {
		t.Fatalf("create a symbolic link: got %v, want no error", err)
	}
	t.Cleanup(func() {
		if err := os.Remove(f.root + "-link"); err != nil {
			t.Errorf("remove the symbolic link: got %v, want no error", err)
		}
	})
	f.write("file", "content")

	tests := []struct {
		name     string
		position int
		value    string
		// stage is the stage of the FailedError; empty for a refused root.
		stage string
	}{
		{name: "root_relative", position: sessionRoot, value: "state"},
		{name: "root_empty", position: sessionRoot, value: ""},
		{name: "root_with_a_slash_at_the_end", position: sessionRoot, value: f.root + "/"},
		{name: "root_is_a_symbolic_link", position: sessionRoot, value: f.root + "-link"},
		{name: "root_is_a_file", position: sessionRoot, value: f.root + "/file"},
		{name: "root_is_missing", position: sessionRoot, value: f.root + "/missing"},

		{name: "operation_empty", position: sessionOperation, value: "", stage: StageValues},
		{name: "operation_in_upper_case", position: sessionOperation, value: strings.ToUpper(operation), stage: StageValues},
		{name: "operation_too_long", position: sessionOperation, value: operation + "0", stage: StageValues},
		{name: "operation_with_a_line_feed", position: sessionOperation, value: operation[:31] + "\n", stage: StageValues},
		{name: "info_without_a_line_feed_at_the_end", position: sessionInfo, value: "kind=deploy", stage: StageValues},
		{name: "info_too_long", position: sessionInfo, value: strings.Repeat("a", 4096) + "\n", stage: StageValues},

		{name: "lifetime_zero", position: sessionLifetime, value: "0", stage: StageValues},
		{name: "lifetime_empty", position: sessionLifetime, value: "", stage: StageValues},
		{name: "lifetime_with_a_leading_zero", position: sessionLifetime, value: "030", stage: StageValues},
		{name: "lifetime_with_a_fraction", position: sessionLifetime, value: "1.5", stage: StageValues},
		{name: "lifetime_with_five_digits", position: sessionLifetime, value: "10000", stage: StageValues},
		{name: "lifetime_negative", position: sessionLifetime, value: "-1", stage: StageValues},
		{name: "lifetime_with_a_command", position: sessionLifetime, value: "$(touch marker)", stage: StageValues},
		{name: "lifetime_with_an_expression", position: sessionLifetime, value: "a[$(touch marker)]", stage: StageValues},
		{name: "repeat_empty", position: sessionRepeat, value: "", stage: StageValues},
		{name: "repeat_with_two_zeros", position: sessionRepeat, value: "00", stage: StageValues},
		{name: "repeat_with_an_expression", position: sessionRepeat, value: "a[$(touch marker)]", stage: StageValues},
		{name: "step_wait_zero", position: sessionStepWait, value: "0", stage: StageValues},
		{name: "step_wait_with_an_option", position: sessionStepWait, value: "1 -u", stage: StageValues},
		{name: "end_wait_zero", position: sessionEndWait, value: "0", stage: StageValues},
		{name: "end_wait_with_a_fraction", position: sessionEndWait, value: "0.5", stage: StageValues},
		{name: "heed_empty", position: sessionHeed, value: "", stage: StageValues},
		{name: "heed_two", position: sessionHeed, value: "2", stage: StageValues},

		{name: "lock_file_absolute", position: sessionLock, value: "/etc/passwd", stage: StageValues},
		{name: "lock_file_empty", position: sessionLock, value: "", stage: StageValues},
		{name: "lock_file_outside_locks", position: sessionLock, value: "projects/shop/production/lock", stage: StageValues},
		{name: "lock_file_is_locks", position: sessionLock, value: "locks", stage: StageValues},
		{name: "lock_file_through_the_parent", position: sessionLock, value: "locks/../file", stage: StageValues},
		{name: "lock_file_hidden", position: sessionLock, value: "locks/shop/production/.lock", stage: StageValues},
		{name: "lock_file_in_another_directory", position: sessionLock, value: "locks/blog/production/lock", stage: StageValues},
		{name: "step_lock_is_the_lock_file", position: sessionStep, value: "locks/shop/production/lock", stage: StageValues},
		{name: "step_lock_absolute", position: sessionStep, value: "/dev/null", stage: StageValues},
		{name: "step_lock_empty", position: sessionStep, value: "", stage: StageValues},
		{name: "holder_file_absolute", position: sessionHolder, value: "/etc/passwd", stage: StageValues},
		{name: "holder_file_through_the_parent", position: sessionHolder, value: "../holder", stage: StageValues},
		{name: "holder_file_empty", position: sessionHolder, value: "", stage: StageValues},
		{name: "holder_file_below_locks", position: sessionHolder, value: "locks/shop/production/holder", stage: StageValues},
		{name: "holder_file_with_an_empty_component", position: sessionHolder, value: "projects//holder", stage: StageValues},
		{name: "eviction_file_absolute", position: sessionEvict, value: "/etc/passwd", stage: StageValues},
		{name: "eviction_file_empty", position: sessionEvict, value: "", stage: StageValues},
		{name: "eviction_file_below_locks", position: sessionEvict, value: "locks/evict", stage: StageValues},
		{name: "freeze_file_absolute", position: sessionFreeze, value: "/etc/passwd", stage: StageValues},
		{name: "freeze_file_below_locks", position: sessionFreeze, value: "locks/freeze", stage: StageValues},
		{name: "server_freeze_file_through_the_parent", position: sessionServerFreeze, value: "../freeze", stage: StageValues},

		{name: "count_empty", position: sessionCount, value: "", stage: StageValues},
		{name: "count_of_17", position: sessionCount, value: "17", stage: StageValues},
		{name: "count_negative", position: sessionCount, value: "-1", stage: StageValues},
		{name: "count_with_a_leading_zero", position: sessionCount, value: "06", stage: StageValues},
		{name: "count_above_the_directories", position: sessionCount, value: "7", stage: StageValues},
		{name: "directory_absolute", position: sessionFirstDir, value: "/tmp", stage: StageValues},
		{name: "directory_through_the_parent", position: sessionFirstDir, value: "projects/../..", stage: StageValues},
		{name: "directory_below_locks", position: sessionFirstDir, value: "locks/shop", stage: StageValues},
		{name: "directory_empty", position: sessionFirstDir, value: "", stage: StageValues},
	}
	before := f.snapshot()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := f.request(operation)
			values, err := request.values()
			if err != nil {
				t.Fatalf("values: got %v, want no error", err)
			}
			values[tt.position] = tt.value
			err = f.sendSession(request, values)

			var failed *FailedError
			var refused *RefusedError
			switch {
			case tt.stage != "":
				if !errors.As(err, &failed) || failed.Stage != tt.stage {
					t.Errorf("got %v, want a FailedError at the stage %q", err, tt.stage)
				}
			case !errors.As(err, &refused) || refused.Reason != RefusedRoot || refused.Path != f.root:
				t.Errorf("got %v, want a RefusedError for the state directory", err)
			}
			f.unchanged(before)
		})
	}
}

// A path that is not what it must be is refused, and the lock is free
// afterwards.
//
// Spec: SEC-018, STA-002
func TestSession_RefusesPathsThatAreNotSafe(t *testing.T) {
	link := func(f *fixture, target, name string) {
		f.t.Helper()
		if err := f.files.Symlink(target, name); err != nil {
			f.t.Fatalf("create a symbolic link: got %v, want no error", err)
		}
	}
	tests := []struct {
		name    string
		prepare func(f *fixture)
		reason  string
		path    string
	}{
		{
			name:    "no_directory_of_the_lock_files",
			prepare: func(f *fixture) { removeAll(f, state.LocksDir) },
			reason:  RefusedSetup, path: "locks",
		},
		{
			name: "directory_of_the_lock_files_is_a_symbolic_link",
			prepare: func(f *fixture) {
				removeAll(f, state.LocksDir)
				f.mkdir("elsewhere")
				link(f, "elsewhere", state.LocksDir)
			},
			reason: RefusedSetup, path: "locks",
		},
		{
			name: "directory_of_the_lock_is_a_symbolic_link",
			prepare: func(f *fixture) {
				f.mkdir("elsewhere")
				link(f, "../elsewhere", "locks/shop")
			},
			reason: RefusedDirectory, path: "locks/shop/production",
		},
		{
			name:    "directory_of_the_lock_is_a_file",
			prepare: func(f *fixture) { f.write("locks/shop", "") },
			reason:  RefusedDirectory, path: "locks/shop/production",
		},
		{
			name: "lock_file_is_a_symbolic_link",
			prepare: func(f *fixture) {
				f.mkdir("locks/shop/production")
				f.write("locks/shop/production/other", "")
				link(f, "other", "locks/shop/production/lock")
			},
			reason: RefusedFile, path: "locks/shop/production/lock",
		},
		{
			name:    "step_lock_is_a_directory",
			prepare: func(f *fixture) { f.mkdir("locks/shop/production/step.lock") },
			reason:  RefusedFile, path: "locks/shop/production/step.lock",
		},
		{
			name: "directory_of_the_holder_file_is_a_symbolic_link",
			prepare: func(f *fixture) {
				f.mkdir("elsewhere")
				link(f, "elsewhere", "projects")
			},
			reason: RefusedDirectory, path: "projects/shop/production",
		},
		{
			name:    "holder_file_is_a_directory",
			prepare: func(f *fixture) { f.mkdir("projects/shop/production/holder") },
			reason:  RefusedFile, path: "projects/shop/production/holder",
		},
		{
			name: "holder_file_is_a_symbolic_link",
			prepare: func(f *fixture) {
				f.mkdir("projects/shop/production")
				f.write("target", "untouched")
				link(f, "../../../target", "projects/shop/production/holder")
			},
			reason: RefusedFile, path: "projects/shop/production/holder",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			tt.prepare(f)
			request := f.request(operation)
			err := f.start(request).Acquire(within(t))
			var refused *RefusedError
			if !errors.As(err, &refused) || refused.Reason != tt.reason || refused.Path != tt.path {
				t.Fatalf("Acquire: got %v, want a RefusedError for %q with the reason %q", err, tt.path, tt.reason)
			}
			if got, exists := f.read("target"); exists && got != "untouched" {
				t.Errorf("target of the symbolic link: got %q, want it untouched", got)
			}
			for found := range f.snapshot() {
				if strings.HasPrefix(found, "elsewhere/") {
					t.Errorf("got %q, want nothing created through a symbolic link", found)
				}
			}
			if info, err := f.files.Lstat(request.Lock.File); err == nil && info.Mode().IsRegular() && !f.free(request.Lock.File) {
				t.Errorf("got a held kernel lock after the refusal, want it free")
			}
		})
	}
}

// removeAll removes a file or directory of the fixture.
func removeAll(f *fixture, path string) {
	f.t.Helper()
	if err := f.files.RemoveAll(path); err != nil {
		f.t.Fatalf("remove %s: got %v, want no error", path, err)
	}
}

// Values that a shell would act on arrive in the holder file and in the
// names of the files as they were sent, and nothing else is created.
//
// Spec: SEC-015
func TestSession_HostileValues(t *testing.T) {
	t.Parallel()
	for name, value := range hostileValues() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			request := f.request(operation)
			request.Lock = Lock{File: "locks/" + value + "/lock", StepFile: "locks/" + value + "/step.lock", HolderFile: "projects/" + value + "/holder"}
			request.EvictFile = "projects/" + value + "/evict"
			request.FreezeFile = "projects/" + value + "/freeze"
			request.Dirs = []string{"projects/" + value}
			request.Info = nil
			for line := range strings.SplitSeq(value, "\n") {
				request.Info = append(request.Info, "operator="+line)
			}
			want := operation + "\n" + strings.Join(request.Info, "\n") + "\n"

			s := f.start(request)
			err := s.Acquire(within(t))
			var failed *FailedError
			switch {
			case err == nil:
				if got, _ := f.read(request.Lock.HolderFile); got != want {
					t.Errorf("holder file: got %q, want %q", got, want)
				}
				if err := s.Beat(within(t)); err != nil {
					t.Errorf("Beat: got %v, want an answer", err)
				}
				if err := s.Release(within(t)); err != nil {
					t.Errorf("Release: got %v, want no error", err)
				}
			case !utf8.ValidString(value) && errors.As(err, &failed) && failed.Stage != StageShell:
				t.Logf("a utility of this machine refused the name: %v", err)
			default:
				t.Errorf("Acquire: got %v, want the lock", err)
			}
			allowed := []string{
				"locks", "locks/" + value, request.Lock.File, request.Lock.StepFile,
				"projects", "projects/" + value, request.Lock.HolderFile,
			}
			for found := range f.snapshot() {
				if !slices.Contains(allowed, found) {
					t.Errorf("got the entry %q, want only the files of the lock", found)
				}
			}
		})
	}
}

// A session whose text or values arrive cut takes no lock and changes
// nothing, at whatever byte the input ends.
//
// Spec: HST-036
func TestSession_CutInput(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	request := f.request(operation)
	values, err := request.values()
	if err != nil {
		t.Fatalf("values: got %v, want no error", err)
	}
	framed, err := frame(values...)
	if err != nil {
		t.Fatalf("frame the values: got %v, want no error", err)
	}
	text := LockSession().text
	input := text + string(framed)
	before := f.snapshot()

	// Every cut in the values and in the last lines of the text, and a
	// sample of the cuts in the rest of the text.
	var cuts []int
	for cut := 0; cut < len(text)-200; cut += 53 {
		cuts = append(cuts, cut)
	}
	for cut := len(text) - 200; cut < len(input); cut++ {
		cuts = append(cuts, cut)
	}
	var group sync.WaitGroup
	for part := range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			for i := part; i < len(cuts); i += 8 {
				cut := cuts[i]
				sent, rest := input[:min(cut, len(text))], ""
				if cut > len(text) {
					rest = input[len(text):cut]
				}
				written, out := f.raw(sent, []byte(rest))
				if strings.Contains(written, "acquired") || out.Status == 0 && cut >= len(text) {
					t.Errorf("cut at byte %d of %d: got %q and status %d, want no lock and a failure", cut, len(input), written, out.Status)
				}
			}
		}()
	}
	group.Wait()
	f.unchanged(before)

	// The whole input takes the lock, and the end of the input ends the
	// session.
	written, out := f.raw(text, framed)
	if written != "starshift acquired\nstarshift ended input\n" || out.Status != 0 {
		t.Errorf("whole input: got %q and status %d, want the lock and the end of the session", written, out.Status)
	}
}

// fakeStream is a shell that has written its whole output and ended with
// a status.
type fakeStream struct {
	output io.Reader
	status int
	stderr string
	err    error

	mu     sync.Mutex
	input  bytes.Buffer
	killed bool
}

func (s *fakeStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.input.Write(p)
}
func (s *fakeStream) Read(p []byte) (int, error) { return s.output.Read(p) }
func (s *fakeStream) CloseInput() error          { return nil }

func (s *fakeStream) Kill() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.killed = true
	return nil
}

func (s *fakeStream) Wait() (Output, error) {
	return Output{Status: s.status, Stderr: []byte(s.stderr)}, s.err
}

func (s *fakeStream) wasKilled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.killed
}

func (s *fakeStream) sent() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.input.String()
}

// The last line of a session and its exit status must agree; anything
// else is a failure of the session.
//
// Spec: HST-036, SEC-017
func TestSession_Interpret(t *testing.T) {
	request := SessionRequest{
		Root:             "/var/lib/starshift",
		Lock:             Lock{File: "locks/shop/production/lock", StepFile: "locks/shop/production/step.lock", HolderFile: "projects/shop/production/holder"},
		FreezeFile:       "projects/shop/production/freeze",
		ServerFreezeFile: "freeze",
	}
	long := strings.Repeat("a", maxReport)
	tests := []struct {
		name   string
		output string
		status int
		err    error
		// want is "acquired", "held", "frozen", "frozen-server", "busy",
		// "ended REASON", "stale REASON", "refused REASON PATH" or the
		// stage of a FailedError.
		want   string
		killed bool
	}{
		{name: "acquired", output: "starshift acquired\n", want: "acquired"},
		{name: "acquired_with_a_word", output: "starshift acquired now\n", status: 0, want: StageShell},
		{name: "held", output: "starshift held 3\nabc", status: 86, want: "held"},
		{name: "held_with_an_empty_holder_file", output: "starshift held 0\n", status: 86, want: "held"},
		{name: "held_with_the_longest_report", output: "starshift held 65536\n" + long, status: 86, want: "held"},
		{name: "held_with_another_status", output: "starshift held 3\nabc", status: 0, want: StageShell},
		{name: "held_with_a_report_that_is_too_long", output: "starshift held 65537\n" + long + "a", status: 86, want: StageShell, killed: true},
		{name: "held_with_a_report_that_ends_early", output: "starshift held 5\nabc", status: 86, want: StageShell, killed: true},
		{name: "held_with_a_size_that_is_no_number", output: "starshift held x\n", status: 86, want: StageShell, killed: true},
		{name: "held_with_a_negative_size", output: "starshift held -1\n", status: 86, want: StageShell, killed: true},
		{name: "held_without_a_size", output: "starshift held\n", status: 86, want: StageShell},
		{name: "frozen", output: "starshift frozen 1 2\n{}", status: 87, want: "frozen"},
		{name: "frozen_server", output: "starshift frozen 2 0\n", status: 87, want: "frozen-server"},
		{name: "frozen_by_a_third_file", output: "starshift frozen 3 0\n", status: 87, want: StageShell},
		{name: "frozen_with_another_status", output: "starshift frozen 1 0\n", status: 86, want: StageShell},
		{name: "step_lock_busy", output: "starshift step-lock-busy\n", status: 81, want: "busy"},
		{name: "step_lock_busy_with_a_number", output: "starshift step-lock-busy 1\n", status: 81, want: StageShell},
		{name: "ended", output: "starshift ended input\n", status: 0, want: "ended input"},
		{name: "ended_released", output: "starshift ended released\n", status: 0, want: "ended released"},
		{name: "ended_for_an_unknown_reason", output: "starshift ended tired\n", status: 0, want: StageShell},
		{name: "ended_with_the_status_of_a_stale_end", output: "starshift ended input\n", status: 88, want: StageShell},
		{name: "stale", output: "starshift stale expired\n", status: 88, want: "stale expired"},
		{name: "refused_root", output: "starshift refused root\n", status: 82, want: "refused root /var/lib/starshift"},
		{name: "refused_setup", output: "starshift refused setup\n", status: 82, want: "refused setup locks"},
		{name: "refused_directory_of_the_lock", output: "starshift refused directory lock\n", status: 82, want: "refused directory locks/shop/production"},
		{name: "refused_directory_of_the_holder_file", output: "starshift refused directory holder\n", status: 82, want: "refused directory projects/shop/production"},
		{name: "refused_lock_file", output: "starshift refused file lock\n", status: 82, want: "refused file locks/shop/production/lock"},
		{name: "refused_step_lock", output: "starshift refused file step\n", status: 82, want: "refused file locks/shop/production/step.lock"},
		{name: "refused_holder_file", output: "starshift refused file holder\n", status: 82, want: "refused file projects/shop/production/holder"},
		{name: "refused_another_file", output: "starshift refused file other\n", status: 82, want: StageShell},
		{name: "refused_with_the_reason_of_a_change", output: "starshift refused locks\n", status: 82, want: StageShell},
		{name: "malformed", output: "starshift malformed\n", status: 83, want: StageValues},
		{name: "failed_flush", output: "starshift failed flush\n", status: 84, want: StageFlush},
		{name: "failed_flock", output: "starshift failed flock\n", status: 84, want: StageLock},
		{name: "failed_at_a_stage_of_no_session", output: "starshift failed remove\n", status: 84, want: StageShell},
		{name: "failed_with_another_status", output: "starshift failed flush\n", status: 1, want: StageShell},
		{name: "no_output", output: "", status: 127, want: StageShell},
		{name: "no_output_and_status_0", output: "", status: 0, want: StageShell},
		{name: "line_without_the_word", output: "acquired\n", status: 0, want: StageShell, killed: true},
		{name: "line_without_a_line_feed", output: "starshift acquired", status: 0, want: StageShell, killed: true},
		{name: "line_that_is_too_long", output: "starshift " + strings.Repeat("a", 300) + "\n", status: 0, want: StageShell, killed: true},
		{name: "last_line_and_a_shell_that_a_signal_ended", output: "starshift held 0\n", status: 86, err: errors.New("signal: killed"), want: StageShell},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := &fakeStream{output: strings.NewReader(tt.output), status: tt.status, stderr: "diagnostics\x1b[31m\n", err: tt.err}
			s := newSession(stream, request)
			err := s.Acquire(within(t))

			var held *HeldError
			var frozen *FrozenError
			var busy *StepLockBusyError
			var ended *SessionEndedError
			var refused *RefusedError
			var failed *FailedError
			got := "no known error"
			switch {
			case err == nil:
				got = "acquired"
			case errors.As(err, &held):
				got = "held"
				if want := strings.SplitN(tt.output, "\n", 2)[1]; string(held.Holder) != want || held.Lock != request.Lock {
					t.Errorf("got a report of %d bytes for the lock %v, want the %d bytes after the line", len(held.Holder), held.Lock, len(want))
				}
			case errors.As(err, &frozen) && frozen.ServerWide && frozen.File == "freeze":
				got = "frozen-server"
			case errors.As(err, &frozen) && frozen.File == request.FreezeFile:
				got = "frozen"
			case errors.As(err, &busy):
				got = "busy"
			case errors.As(err, &ended) && ended.Stale:
				got = "stale " + ended.Reason
			case errors.As(err, &ended):
				got = "ended " + ended.Reason
			case errors.As(err, &refused):
				got = "refused " + refused.Reason + " " + refused.Path
			case errors.As(err, &failed):
				got = failed.Stage
				if failed.Status != tt.status || failed.Script != "lock-session" || failed.Stderr != "diagnostics\x1b[31m\n" {
					t.Errorf("got the status %d, the script %q and %q, want the status, the name and the diagnostics of the session", failed.Status, failed.Script, failed.Stderr)
				}
			}
			if got != tt.want {
				t.Errorf("got %s (%v), want %s", got, err, tt.want)
			}
			if err != nil && strings.ContainsAny(err.Error(), "\x1b\n") {
				t.Errorf("got the message %q, want no control character in it", err)
			}
			// The session has ended in every case but the first, and ending
			// it once more states the same.
			if tt.want != "acquired" {
				if again := s.Close(within(t)); !errors.Is(again, err) {
					t.Errorf("Close after the end: got %v, want the same error, %v", again, err)
				}
			}
			<-s.finished
			if stream.wasKilled() != tt.killed {
				t.Errorf("killed: got %t, want %t", stream.wasKilled(), tt.killed)
			}
		})
	}

	t.Run("freeze_file_that_the_request_does_not_name", func(t *testing.T) {
		stream := &fakeStream{output: strings.NewReader("starshift frozen 1 0\n"), status: 87}
		var failed *FailedError
		if err := newSession(stream, SessionRequest{ServerFreezeFile: "freeze"}).Acquire(within(t)); !errors.As(err, &failed) {
			t.Errorf("got %v, want a FailedError", err)
		}
	})
}

// A heartbeat is answered by the line with its number; the answer to an
// earlier heartbeat is passed over.
//
// Spec: STA-012
func TestSession_Beat(t *testing.T) {
	tests := []struct {
		name   string
		output string
		// want is the result of each heartbeat: "answered", the reason of
		// the end, or the stage of a FailedError.
		want []string
	}{
		{name: "answers", output: "starshift alive 1\nstarshift alive 2\n", want: []string{"answered", "answered"}},
		{name: "late_answer_first", output: "starshift alive 0\nstarshift alive 1\n", want: []string{"answered"}},
		{name: "evicted", output: "starshift alive 1\nstarshift ended evicted\n", want: []string{"answered", EndEvicted, EndEvicted}},
		{name: "expired", output: "starshift ended expired\n", want: []string{EndExpired}},
		{name: "answer_with_two_numbers", output: "starshift alive 1 1\n", want: []string{StageShell}},
		{name: "output_ends", output: "", want: []string{StageShell, StageShell}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := &fakeStream{output: strings.NewReader(tt.output)}
			s := newSession(stream, SessionRequest{})
			for i, want := range tt.want {
				err := s.Beat(within(t))
				var ended *SessionEndedError
				var failed *FailedError
				got := "answered"
				switch {
				case errors.As(err, &ended):
					got = ended.Reason
				case errors.As(err, &failed):
					got = failed.Stage
				case err != nil:
					got = err.Error()
				}
				if got != want {
					t.Errorf("heartbeat %d: got %s, want %s", i+1, got, want)
				}
			}
			if sent := stream.sent(); !strings.HasPrefix(sent, "beat 1\n") {
				t.Errorf("sent %q, want the heartbeats numbered from 1", sent)
			}
		})
	}

	t.Run("no_answer_in_time", func(t *testing.T) {
		reader, writer := io.Pipe()
		stream := &fakeStream{output: reader}
		s := newSession(stream, SessionRequest{})
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		if err := s.Beat(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Beat: got %v, want the error of the passed deadline", err)
		}
		// A session that does not end is killed when the time to end it
		// has passed. The output of the stand-in ends when it is killed.
		killed := make(chan struct{})
		go func() {
			defer close(killed)
			for !stream.wasKilled() {
				time.Sleep(time.Millisecond)
			}
			_ = writer.Close() // the pipe of a test
		}()
		ctx, cancel = context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		if err := s.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Close: got %v, want the error of the passed deadline", err)
		}
		<-killed
	})
}

// A started shell has the environment and the working directory of a
// script that runs to its end, stays open for lines, and ends with its
// process group when it is killed or its context ends.
//
// Spec: HST-036
func TestLocalRunner_Start(t *testing.T) {
	scripttest.Require(t)
	runner := LocalRunner{Path: os.Getenv("PATH")}
	echo := testScript("\tlocal value line\n\tread_value value\n\tpwd\n\tenv\n\tprintf 'value %s\\n' \"$value\"\n" +
		"\twhile IFS= read -r line; do printf 'line %s\\n' \"$line\"; done\n\techo diagnostics >&2\n\texit 3")

	t.Run("lines_go_in_and_come_back", func(t *testing.T) {
		t.Setenv("STARSHIFT_CANARY", "canary")
		stream, err := runner.Start(t.Context(), echo, []byte("the value\x00"))
		if err != nil {
			t.Fatalf("Start: got %v, want no error", err)
		}
		group := stream.(*LocalStream).Pid()
		for _, line := range []string{"first\n", "second\n"} {
			if _, err := io.WriteString(stream, line); err != nil {
				t.Fatalf("write a line: got %v, want no error", err)
			}
		}
		for range 2 {
			if err := stream.CloseInput(); err != nil {
				t.Errorf("CloseInput: got %v, want no error, also when it is called again", err)
			}
		}
		written, err := io.ReadAll(stream)
		if err != nil {
			t.Fatalf("read the output: got %v, want no error", err)
		}
		out, err := stream.Wait()
		if err != nil || out.Status != 3 || string(out.Stderr) != "diagnostics\n" || len(out.Stdout) != 0 {
			t.Errorf("Wait: got status %d, %q, %q and %v, want status 3 and the diagnostics", out.Status, out.Stdout, out.Stderr, err)
		}
		lines := strings.Split(strings.TrimSuffix(string(written), "\n"), "\n")
		if lines[0] != "/" {
			t.Errorf("working directory: got %q, want %q", lines[0], "/")
		}
		if got := lines[len(lines)-3:]; !slices.Equal(got, []string{"value the value", "line first", "line second"}) {
			t.Errorf("got %q, want the value and the two lines", got)
		}
		allowed := map[string]bool{"PATH": true, "LC_ALL": true, "PWD": true, "OLDPWD": true, "SHLVL": true, "_": true}
		for _, line := range lines[1 : len(lines)-3] {
			if name, _, _ := strings.Cut(line, "="); !allowed[name] {
				t.Errorf("got the variable %q in the environment, want only the search path and the locale", name)
			}
		}
		if err := stream.Kill(); err != nil {
			t.Errorf("Kill after the end: got %v, want no error", err)
		}
		noSurvivor(t, group)
	})

	// The shell waits for a child, which is a process of its group and
	// waits for a line that never comes. The child is given the input of
	// the shell, which stays open: without job control a shell starts a
	// command that ends with "&" with an empty input, on which the child
	// would read the end at once, and the shell would end by itself with
	// the status 0 before it is killed.
	waiting := testScript("\tflock -x /dev/null bash -c 'echo started; read -r line' <&0 &\n\twait\n\texit 0")
	started := func(t *testing.T, stream Stream) {
		t.Helper()
		line := make([]byte, len("started\n"))
		if _, err := io.ReadFull(stream, line); err != nil {
			t.Fatalf("read the output: got %v, want the line of the child", err)
		}
	}
	t.Run("kill", func(t *testing.T) {
		stream, err := runner.Start(t.Context(), waiting, nil)
		if err != nil {
			t.Fatalf("Start: got %v, want no error", err)
		}
		group := stream.(*LocalStream).Pid()
		started(t, stream)
		for range 2 {
			if err := stream.Kill(); err != nil {
				t.Errorf("Kill: got %v, want no error, also when it is called again", err)
			}
		}
		if rest, err := io.ReadAll(stream); err != nil || len(rest) != 0 {
			t.Errorf("read after the kill: got %q and %v, want the end of the output", rest, err)
		}
		if _, err := stream.Wait(); err == nil {
			t.Errorf("Wait: got no error, want an error for a shell that a signal ended")
		}
		noSurvivor(t, group)
	})
	t.Run("context_ends", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stream, err := runner.Start(ctx, waiting, nil)
		if err != nil {
			t.Fatalf("Start: got %v, want no error", err)
		}
		group := stream.(*LocalStream).Pid()
		started(t, stream)
		cancel()
		if rest, err := io.ReadAll(stream); err != nil || len(rest) != 0 {
			t.Errorf("read after the end of the context: got %q and %v, want the end of the output", rest, err)
		}
		if _, err := stream.Wait(); err == nil {
			t.Errorf("Wait: got no error, want an error for a shell that was killed")
		}
		noSurvivor(t, group)
	})
	t.Run("shell_not_found", func(t *testing.T) {
		_, err := LocalRunner{Path: t.TempDir()}.Start(t.Context(), echo, nil)
		if !errors.Is(err, exec.ErrNotFound) {
			t.Errorf("Start: got %v, want the error of a program that is not found", err)
		}
	})
}
