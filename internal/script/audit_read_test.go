package script

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// readers is a runner for the script that reads: the local runner, which
// remembers the shell of every script that it started. When the test
// ends, it fails the test if a process of one of them survives.
type readers struct {
	LocalRunner

	mu     sync.Mutex
	shells []int
}

func newReaders(t *testing.T, path string) *readers {
	t.Helper()
	scripttest.Require(t)
	r := &readers{LocalRunner: LocalRunner{Path: path}}
	t.Cleanup(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, group := range r.shells {
			noSurvivor(t, group)
		}
	})
	return r
}

func (r *readers) Start(ctx context.Context, s Script, values []byte) (Stream, error) {
	stream, err := r.LocalRunner.Start(ctx, s, values)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.shells = append(r.shells, stream.(*LocalStream).Pid())
	return stream, nil
}

// readAudit runs the script that reads with the given values, without the
// checks that Read makes before it starts a script.
func (f *fixture) readAudit(values ...string) (AuditContent, error) {
	f.t.Helper()
	framed, err := frame(values...)
	if err != nil {
		f.t.Fatalf("frame the values: got %v, want no error", err)
	}
	return (AuditLog{Root: f.root}).read(f.t.Context(), newReaders(f.t, os.Getenv("PATH")), framed)
}

// A reader receives the two files as they are, the earlier generation
// first, and changes nothing: it creates no file, not even the lock file,
// and leaves the audit lock free.
//
// Spec: STA-001, STA-026
func TestAuditLog_Read(t *testing.T) {
	first, second := filler(700), string(auditLine(t, state.EventStart, operation))
	tests := []struct {
		name string
		// prepare writes the files of the case; the lock file exists unless
		// noLockFile is set.
		prepare         func(f *fixture)
		noLockFile      bool
		earlier, latest string
	}{
		{name: "no_audit_log", prepare: func(*fixture) {}},
		{name: "no_audit_log_and_no_lock_file", prepare: func(*fixture) {}, noLockFile: true},
		{name: "only_the_audit_log", prepare: func(f *fixture) { f.write(state.AuditFile, second) }, latest: second},
		{
			name: "both_files", earlier: first, latest: second,
			prepare: func(f *fixture) {
				f.write(state.EarlierAuditFile, first)
				f.write(state.AuditFile, second)
			},
		},
		{name: "only_the_earlier_generation", prepare: func(f *fixture) { f.write(state.EarlierAuditFile, first) }, earlier: first},
		{
			name: "empty_files",
			prepare: func(f *fixture) {
				f.write(state.EarlierAuditFile, "")
				f.write(state.AuditFile, "")
			},
		},
		{
			name: "no_lock_file", noLockFile: true, earlier: first, latest: second,
			prepare: func(f *fixture) {
				f.write(state.EarlierAuditFile, first)
				f.write(state.AuditFile, second)
			},
		},
		{
			name: "no_directory_of_the_lock_files", noLockFile: true, latest: second,
			prepare: func(f *fixture) {
				f.removeLocksDir()
				f.write(state.AuditFile, second)
			},
		},
		{
			// Every byte value, NUL included, and no line feed at the end.
			name: "bytes_that_are_no_text", earlier: allBytes(3000), latest: "\x00\xff{",
			prepare: func(f *fixture) {
				f.write(state.EarlierAuditFile, allBytes(3000))
				f.write(state.AuditFile, "\x00\xff{")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := bareFixture(t)
			if !tt.noLockFile {
				f.write(state.AuditLockFile, "")
			}
			tt.prepare(f)
			before := f.snapshot()

			content, err := (AuditLog{Root: f.root}).Read(t.Context(), newReaders(t, os.Getenv("PATH")))
			if err != nil {
				t.Fatalf("Read: got %v, want no error", err)
			}
			if string(content.Earlier) != tt.earlier || string(content.Current) != tt.latest {
				t.Errorf("Read: got %q and %q, want %q and %q", content.Earlier, content.Current, tt.earlier, tt.latest)
			}
			f.unchanged(before)
			if !tt.noLockFile && !f.free(state.AuditLockFile) {
				t.Errorf("got an audit lock that is still held, want it free after the script")
			}
		})
	}
}

// Of a file that is larger than a reader takes, the reader receives the
// first bytes up to that bound.
func TestAuditLog_Read_LargeFile(t *testing.T) {
	f := bareFixture(t)
	large := filler(MaxAuditRead + 1000)
	f.write(state.AuditFile, large)
	f.write(state.EarlierAuditFile, filler(MaxAuditFile+MaxAuditLine))
	content, err := (AuditLog{Root: f.root}).Read(t.Context(), newReaders(t, os.Getenv("PATH")))
	if err != nil {
		t.Fatalf("Read: got %v, want no error", err)
	}
	if string(content.Current) != large[:MaxAuditRead] {
		t.Errorf("audit log: got %d bytes, want the first %d", len(content.Current), MaxAuditRead)
	}
	if string(content.Earlier) != filler(MaxAuditFile+MaxAuditLine) {
		t.Errorf("earlier generation: got %d bytes, want all %d", len(content.Earlier), MaxAuditFile+MaxAuditLine)
	}
}

// Spec: SEC-018, STA-002
func TestAuditLog_Read_RefusesPathsThatAreNotSafe(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(f *fixture)
		path    string
	}{
		{
			name: "audit_log_is_a_symbolic_link", path: state.AuditFile,
			prepare: func(f *fixture) {
				f.write(state.VersionFile, "{\"format\": 1}\n")
				if err := f.files.Symlink(state.VersionFile, state.AuditFile); err != nil {
					f.t.Fatalf("create a symbolic link: got %v, want no error", err)
				}
			},
		},
		{name: "audit_log_is_a_directory", prepare: func(f *fixture) { f.mkdir(state.AuditFile) }, path: state.AuditFile},
		{
			name: "earlier_generation_is_a_symbolic_link", path: state.EarlierAuditFile,
			prepare: func(f *fixture) {
				if err := f.files.Symlink("/etc/hostname", state.EarlierAuditFile); err != nil {
					f.t.Fatalf("create a symbolic link: got %v, want no error", err)
				}
			},
		},
		{name: "earlier_generation_is_a_directory", prepare: func(f *fixture) { f.mkdir(state.EarlierAuditFile) }, path: state.EarlierAuditFile},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := bareFixture(t)
			f.write(state.AuditLockFile, "")
			tt.prepare(f)
			before := f.snapshot()
			content, err := (AuditLog{Root: f.root}).Read(t.Context(), newReaders(t, os.Getenv("PATH")))
			var refused *RefusedError
			if !errors.As(err, &refused) || refused.Path != tt.path || refused.Reason != RefusedFile {
				t.Errorf("Read: got %v, want a RefusedError for %q", err, tt.path)
			}
			if len(content.Earlier)+len(content.Current) != 0 {
				t.Errorf("Read: got %d bytes with the error, want none", len(content.Earlier)+len(content.Current))
			}
			f.unchanged(before)
		})
	}

	t.Run("no_state_directory", func(t *testing.T) {
		f := bareFixture(t)
		log := AuditLog{Root: f.root + "/missing"}
		_, err := log.Read(t.Context(), newReaders(t, os.Getenv("PATH")))
		var refused *RefusedError
		if !errors.As(err, &refused) || refused.Path != log.Root || refused.Reason != RefusedRoot {
			t.Errorf("Read: got %v, want a RefusedError for the state directory", err)
		}
	})
}

// A file that the account may not read or write ends the script with the
// stage of the failure, and nothing is changed.
func TestAuditScripts_FilesThatMayNotBeUsed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the superuser reads and writes every file")
	}
	tests := []struct {
		name string
		file string
		mode os.FileMode
		// appending and reading are the stages at which the two scripts
		// fail; empty for a script that succeeds.
		appending, reading string
	}{
		{name: "lock_file_may_not_be_read", file: state.AuditLockFile, mode: 0o200, appending: StageOpen, reading: StageOpen},
		{name: "audit_log_may_not_be_read", file: state.AuditFile, mode: 0o200, appending: StageRead, reading: StageOpen},
		{name: "audit_log_may_not_be_written", file: state.AuditFile, mode: 0o400, appending: StageAppend},
		{name: "earlier_generation_may_not_be_read", file: state.EarlierAuditFile, mode: 0o200, reading: StageOpen},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := bareFixture(t)
			f.write(state.AuditLockFile, "")
			f.write(state.AuditFile, filler(300))
			f.write(state.EarlierAuditFile, filler(300))
			if err := f.files.Chmod(tt.file, tt.mode); err != nil {
				t.Fatalf("change the mode of %s: got %v, want no error", tt.file, err)
			}
			log := AuditLog{Root: f.root}
			var failed *FailedError

			_, err := log.Read(t.Context(), newReaders(t, os.Getenv("PATH")))
			if got := describeAudit(err); tt.reading == "" && err != nil || tt.reading != "" && got != "failed "+tt.reading {
				t.Errorf("Read: got %v, want a FailedError at the stage %q", err, tt.reading)
			}
			if errors.As(err, &failed) && failed.Stderr == "" {
				t.Errorf("Read: got no diagnostics of the shell, want them kept")
			}

			err = log.Append(t.Context(), fixedClock(t), auditLine(t, state.EventStart, operation))
			if got := describeAudit(err); tt.appending == "" && err != nil || tt.appending != "" && got != "failed "+tt.appending {
				t.Errorf("Append: got %v, want a FailedError at the stage %q", err, tt.appending)
			}
			if tt.appending != "" {
				if err := f.files.Chmod(tt.file, 0o600); err != nil {
					t.Fatalf("change the mode of %s: got %v, want no error", tt.file, err)
				}
				if got, _ := f.read(state.AuditFile); got != filler(300) {
					t.Errorf("audit log: got %d bytes, want it unchanged", len(got))
				}
			}
		})
	}
}

// A reader waits for an append that holds the audit lock, and gives up
// after its wait. Another reader does not keep it waiting.
func TestAuditLog_Read_LockHeld(t *testing.T) {
	t.Parallel()
	content := string(auditLine(t, state.EventStart, operation))

	t.Run("exclusively_for_the_whole_wait", func(t *testing.T) {
		t.Parallel()
		f := bareFixture(t)
		f.write(state.AuditLockFile, "")
		f.write(state.AuditFile, content)
		f.hold(state.AuditLockFile, syscall.LOCK_EX)
		start := time.Now()
		_, err := (AuditLog{Root: f.root, wait: time.Second}).Read(t.Context(), newReaders(t, os.Getenv("PATH")))
		var busy *AuditLockBusyError
		if !errors.As(err, &busy) || busy.File != state.AuditLockFile {
			t.Errorf("Read: got %v, want an AuditLockBusyError", err)
		}
		if waited := time.Since(start); waited < 900*time.Millisecond || waited > 15*time.Second {
			t.Errorf("waited %s, want about 1 second", waited)
		}
	})
	t.Run("in_shared_mode", func(t *testing.T) {
		t.Parallel()
		f := bareFixture(t)
		f.write(state.AuditLockFile, "")
		f.write(state.AuditFile, content)
		f.hold(state.AuditLockFile, syscall.LOCK_SH)
		start := time.Now()
		got, err := (AuditLog{Root: f.root, wait: 20 * time.Second}).Read(t.Context(), newReaders(t, os.Getenv("PATH")))
		if err != nil || string(got.Current) != content {
			t.Errorf("Read: got %q and %v, want the audit log and no error", got.Current, err)
		}
		if waited := time.Since(start); waited > 10*time.Second {
			t.Errorf("waited %s, want no wait for another reader", waited)
		}
	})
}

// gated is a runner whose streams give nothing to their reader before the
// gate is opened: a reader on a slow connection.
type gated struct {
	*readers
	gate chan struct{}
}

type gatedStream struct {
	Stream
	gate chan struct{}
}

func (g gated) Start(ctx context.Context, s Script, values []byte) (Stream, error) {
	stream, err := g.readers.Start(ctx, s, values)
	if err != nil {
		return nil, err
	}
	return gatedStream{Stream: stream, gate: g.gate}, nil
}

func (s gatedStream) Read(p []byte) (int, error) {
	<-s.gate
	return s.Stream.Read(p)
}

// A reader holds the audit lock only while it opens the files. While it
// prints, an operation appends its entry, also one that changes the file,
// and the reader still receives the two files as they were when it
// opened them.
//
// Spec: STA-026
func TestAuditLog_Read_DoesNotKeepAnAppendWaiting(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	f.write(state.AuditLockFile, "")
	earlier, current := filler(MaxAuditFile), filler(MaxAuditFile+MaxAuditLine)
	f.write(state.EarlierAuditFile, earlier)
	f.write(state.AuditFile, current)

	// The stand-in of head leaves a mark and runs the real program: with
	// the mark, the script has reached its printing.
	realHead, err := exec.LookPath("head")
	if err != nil {
		t.Fatalf("find head: got %v, want no error", err)
	}
	marking := standIn(t, "head", "#!/bin/sh\n: >\"${0%/*}/reached\"\nexec "+realHead+" \"$@\"\n")
	slow := gated{readers: newReaders(t, searchPath(marking)), gate: make(chan struct{})}
	type result struct {
		content AuditContent
		err     error
	}
	done := make(chan result, 1)
	go func() {
		content, err := (AuditLog{Root: f.root}).Read(t.Context(), slow)
		done <- result{content: content, err: err}
	}()
	await(t, "reader that prints", func() bool {
		_, err := os.Stat(marking + "/reached")
		return err == nil
	})

	// The files are larger than a pipe holds, so the script still prints.
	if !f.free(state.AuditLockFile) {
		t.Errorf("got an audit lock that is held while the reader prints, want it free")
	}
	line := auditLine(t, state.EventStart, operation)
	if err := (AuditLog{Root: f.root, wait: 2 * time.Second}).Append(t.Context(), fixedClock(t), line); err != nil {
		t.Errorf("Append while the reader prints: got %v, want no error", err)
	}
	if got, _ := f.read(state.EarlierAuditFile); got != current {
		t.Errorf("earlier generation after the append: got %d bytes, want the previous file of %d bytes", len(got), len(current))
	}

	close(slow.gate)
	got := <-done
	if got.err != nil {
		t.Fatalf("Read: got %v, want no error", got.err)
	}
	if string(got.content.Earlier) != earlier || string(got.content.Current) != current {
		t.Errorf("Read: got %d and %d bytes, want the files as they were when the reader opened them, %d and %d bytes",
			len(got.content.Earlier), len(got.content.Current), len(earlier), len(current))
	}
}

// A reader whose context ends is ended with its script, and returns the
// error of the context.
func TestAuditLog_Read_Cancelled(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	f.write(state.AuditLockFile, "")
	stopped := blockAt(t, "flock")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := (AuditLog{Root: f.root}).Read(ctx, newReaders(t, stopped.runner.Path))
		done <- err
	}()
	stopped.wait()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Read: got %v, want the error of the cancelled context", err)
	}
}

// A script of the audit log has the deadline of a fixed script, and the
// deadline of its caller where that is shorter. The error names the
// script.
//
// Spec: HST-038
func TestAuditLog_Deadline(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	f.write(state.AuditLockFile, "")
	f.write(state.AuditFile, filler(300))
	before := f.snapshot()
	stopped := blockAt(t, "flock")
	log := AuditLog{Root: f.root}

	calls := map[string]func(ctx context.Context) error{
		AuditAppend().Name(): func(ctx context.Context) error {
			return log.Append(ctx, stopped.runner, auditLine(t, state.EventStart, operation))
		},
		AuditRead().Name(): func(ctx context.Context) error {
			_, err := log.Read(ctx, newReaders(t, stopped.runner.Path))
			return err
		},
	}
	for name, call := range calls {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		start := time.Now()
		err := call(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: got %v, want the error of the passed deadline, with the script named", name, err)
		}
		if waited := time.Since(start); waited > 10*time.Second {
			t.Errorf("%s: waited %s, want the script ended at its deadline of 300ms", name, waited)
		}
	}
	f.unchanged(before)
}

// fixedStream is a runner that starts no shell and returns one stream.
type fixedStream struct {
	stream *fakeStream
	err    error
}

func (r fixedStream) Start(context.Context, Script, []byte) (Stream, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.stream, nil
}

// describeAudit names the type of an error of a script of the audit log
// with its distinguishing fields.
func describeAudit(err error) string {
	var busy *AuditLockBusyError
	var refused *RefusedError
	var failed *FailedError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &busy):
		return "busy " + busy.File
	case errors.As(err, &refused):
		return "refused " + refused.Path + " " + refused.Reason
	case errors.As(err, &failed):
		return "failed " + failed.Stage
	default:
		return "another error"
	}
}

// The result of a script of the audit log is taken only from a result
// line and an exit status that agree. Everything else is a failure of the
// shell, so that no output of a server is mistaken for an appended entry
// or for the content of the audit log.
//
// Spec: HST-036, SEC-017
func TestAuditLog_Interpret(t *testing.T) {
	log := AuditLog{Root: "/var/lib/starshift"}
	tests := []struct {
		name   string
		status int
		stdout string
		// reads is false for a line that only the script that appends
		// writes.
		reads bool
		want  string
	}{
		{name: "done", status: 0, stdout: "starshift done\n", want: ""},
		{name: "busy", status: 89, stdout: "starshift audit-lock-busy\n", reads: true, want: "busy " + state.AuditLockFile},
		{name: "refused_root", status: 82, stdout: "starshift refused root\n", reads: true, want: "refused /var/lib/starshift root"},
		{name: "refused_setup", status: 82, stdout: "starshift refused setup\n", want: "refused locks setup"},
		{name: "refused_lock_file", status: 82, stdout: "starshift refused file lock\n", want: "refused " + state.AuditLockFile + " file"},
		{name: "refused_audit_log", status: 82, stdout: "starshift refused file log\n", reads: true, want: "refused " + state.AuditFile + " file"},
		{name: "refused_earlier_generation", status: 82, stdout: "starshift refused file earlier\n", reads: true, want: "refused " + state.EarlierAuditFile + " file"},
		{name: "malformed", status: 83, stdout: "starshift malformed\n", reads: true, want: "failed values"},
		{name: "failed_open", status: 84, stdout: "starshift failed open\n", reads: true, want: "failed open"},
		{name: "failed_flock", status: 84, stdout: "starshift failed flock\n", reads: true, want: "failed flock"},
		{name: "failed_create", status: 84, stdout: "starshift failed create\n", want: "failed create"},
		{name: "failed_read", status: 84, stdout: "starshift failed read\n", reads: true, want: "failed read"},
		{name: "failed_clock", status: 84, stdout: "starshift failed clock\n", want: "failed clock"},
		{name: "failed_rename", status: 84, stdout: "starshift failed rename\n", want: "failed rename"},
		{name: "failed_append", status: 84, stdout: "starshift failed append\n", want: "failed append"},
		{name: "failed_flush", status: 84, stdout: "starshift failed flush\n", want: "failed flush"},

		{name: "no_output", status: 0, stdout: "", reads: true, want: "failed shell"},
		{name: "done_with_another_status", status: 1, stdout: "starshift done\n", want: "failed shell"},
		{name: "done_without_line_feed", status: 0, stdout: "starshift done", want: "failed shell"},
		{name: "done_twice", status: 0, stdout: "starshift done\nstarshift done\n", want: "failed shell"},
		{name: "done_after_other_output", status: 0, stdout: "x\nstarshift done\n", reads: true, want: "failed shell"},
		{name: "done_with_more_words", status: 0, stdout: "starshift done 1\n", reads: true, want: "failed shell"},
		{name: "busy_with_status_zero", status: 0, stdout: "starshift audit-lock-busy\n", reads: true, want: "failed shell"},
		{name: "busy_without_its_line", status: 89, stdout: "", reads: true, want: "failed shell"},
		{name: "busy_with_more_lines", status: 89, stdout: "starshift audit-lock-busy\nx\n", reads: true, want: "failed shell"},
		{name: "lock_lost_is_no_line_of_the_audit_log", status: 80, stdout: "starshift lock-lost 1 free\n", reads: true, want: "failed shell"},
		{name: "refused_unknown_reason", status: 82, stdout: "starshift refused everything\n", reads: true, want: "failed shell"},
		{name: "refused_unknown_file", status: 82, stdout: "starshift refused file holder\n", reads: true, want: "failed shell"},
		{name: "refused_with_another_status", status: 84, stdout: "starshift refused root\n", reads: true, want: "failed shell"},
		{name: "failed_unknown_stage", status: 84, stdout: "starshift failed everything\n", reads: true, want: "failed shell"},
		{name: "failed_with_more_words", status: 84, stdout: "starshift failed flush now\n", reads: true, want: "failed shell"},
		{name: "syntax_error", status: 2, stdout: "", reads: true, want: "failed shell"},
		{name: "command_not_found", status: 127, stdout: "", reads: true, want: "failed shell"},
		{name: "end_of_main", status: 70, stdout: "", reads: true, want: "failed shell"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := log.interpret(AuditAppend(), Output{Status: tt.status, Stdout: []byte(tt.stdout), Stderr: []byte("diagnostics")})
			if got := describeAudit(err); got != tt.want {
				t.Errorf("append: got %q (%v), want %q", got, err, tt.want)
			}
			var failed *FailedError
			if errors.As(err, &failed) && (failed.Script != "audit-append" || failed.Status != tt.status || failed.Stderr != "diagnostics") {
				t.Errorf("append: got %+v, want the script, the status and the diagnostics", failed)
			}
			if !tt.reads {
				return
			}
			stream := &fakeStream{output: strings.NewReader(tt.stdout), status: tt.status, stderr: "diagnostics"}
			content, err := log.Read(t.Context(), fixedStream{stream: stream})
			if got := describeAudit(err); got != tt.want {
				t.Errorf("read: got %q (%v), want %q", got, err, tt.want)
			}
			if len(content.Earlier)+len(content.Current) != 0 {
				t.Errorf("read: got content with the error, want none")
			}
		})
	}
}

// Spec: HST-036, SEC-017
func TestAuditLog_Read_Interpret(t *testing.T) {
	log := AuditLog{Root: "/var/lib/starshift"}
	large := strings.Repeat("a", MaxAuditRead)
	tests := []struct {
		name   string
		output string
		status int
		err    error
		// earlier and latest are the content of a success.
		earlier, latest string
		// want describes the error, or is "wait" for the error of Wait.
		want string
		// killed is true where the shell is ended because its output is no
		// output of the script.
		killed bool
	}{
		{name: "no_files", output: "starshift audit 0 0\n"},
		{name: "both_files", output: "starshift audit 3 4\nabcdefg", earlier: "abc", latest: "defg"},
		{name: "only_the_earlier_generation", output: "starshift audit 3 0\nabc", earlier: "abc"},
		{name: "content_like_a_result_line", output: "starshift audit 0 15\nstarshift done\n", latest: "starshift done\n"},
		{name: "largest_files", output: "starshift audit 2097152 2097152\n" + large + large, earlier: large, latest: large},

		{name: "content_ends_early", output: "starshift audit 3 4\nabcdef", want: "failed shell", killed: true},
		{name: "content_goes_on", output: "starshift audit 3 4\nabcdefgh", want: "failed shell", killed: true},
		{name: "status_of_a_failure", output: "starshift audit 3 4\nabcdefg", status: 84, want: "failed shell"},
		{name: "one_size", output: "starshift audit 3\nabc", want: "failed shell", killed: true},
		{name: "three_sizes", output: "starshift audit 1 1 1\nabc", want: "failed shell", killed: true},
		{name: "size_is_no_number", output: "starshift audit a 0\n", want: "failed shell", killed: true},
		{name: "size_is_negative", output: "starshift audit -1 0\n", want: "failed shell", killed: true},
		{name: "size_with_a_leading_zero", output: "starshift audit 03 0\nabc", want: "failed shell", killed: true},
		{name: "size_with_a_sign", output: "starshift audit +3 0\nabc", want: "failed shell", killed: true},
		{name: "size_above_the_bound", output: "starshift audit 2097153 0\n" + large + "a", want: "failed shell", killed: true},
		{name: "size_with_many_digits", output: "starshift audit 99999999999999999999 0\n", want: "failed shell", killed: true},
		{name: "empty_size", output: "starshift audit  0\n", want: "failed shell", killed: true},
		{name: "no_line_feed", output: "starshift audit 0 0", want: "failed shell", killed: true},
		{name: "another_first_word", output: "audit 0 0\n", want: "failed shell", killed: true},
		{name: "only_the_first_word", output: "starshift \n", want: "failed shell", killed: true},
		{name: "a_long_line", output: "starshift " + strings.Repeat("a", 2*maxSessionLine) + "\n", want: "failed shell", killed: true},
		{name: "wait_fails", output: "starshift audit 0 0\n", err: errors.New("signal: killed"), want: "wait"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := &fakeStream{output: strings.NewReader(tt.output), status: tt.status, stderr: "diagnostics", err: tt.err}
			content, err := log.Read(t.Context(), fixedStream{stream: stream})
			got := describeAudit(err)
			if tt.err != nil && errors.Is(err, tt.err) {
				got = "wait"
			}
			if got != tt.want {
				t.Errorf("Read: got %q (%v), want %q", got, err, tt.want)
			}
			if string(content.Earlier) != tt.earlier || string(content.Current) != tt.latest {
				t.Errorf("Read: got %d and %d bytes, want %d and %d", len(content.Earlier), len(content.Current), len(tt.earlier), len(tt.latest))
			}
			if stream.wasKilled() != tt.killed {
				t.Errorf("killed: got %t, want %t", stream.wasKilled(), tt.killed)
			}
			if stream.sent() != "" {
				t.Errorf("got %q sent to the script after its values, want nothing", stream.sent())
			}
		})
	}

	t.Run("not_started", func(t *testing.T) {
		cause := errors.New("no connection")
		if _, err := log.Read(t.Context(), fixedStream{err: cause}); !errors.Is(err, cause) {
			t.Errorf("Read: got %v, want the error of the runner", err)
		}
	})
	t.Run("nul_byte_in_the_state_directory", func(t *testing.T) {
		var value *ValueError
		if _, err := (AuditLog{Root: "/var\x00"}).Read(t.Context(), noStreamRunner{t: t}); !errors.As(err, &value) {
			t.Errorf("Read: got %v, want a ValueError", err)
		}
	})
	t.Run("context_has_ended", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		stream := &fakeStream{output: strings.NewReader("starshift audit 0 0\n")}
		if _, err := log.Read(ctx, fixedStream{stream: stream}); !errors.Is(err, context.Canceled) {
			t.Errorf("Read: got %v, want the error of the context", err)
		}
	})
}

// Spec: SEC-017
func TestAuditErrors_QuoteWhatAServerWrote(t *testing.T) {
	hostile := "a\x1b[31mb\nc\x07"
	errs := map[string]error{
		"busy": &AuditLockBusyError{File: hostile, Wait: time.Second},
		"line": &AuditLineError{Reason: hostile},
		"long": &AuditLineError{Reason: LineLong},
	}
	for name, err := range errs {
		t.Run(name, func(t *testing.T) {
			if message := err.Error(); strings.ContainsAny(message, "\x1b\n\x07") {
				t.Errorf("got %q, want no control character in the message", message)
			}
		})
	}
}

// auditInputs returns, for each script of the audit log, the values of a
// run in the fixture.
func auditInputs(t *testing.T, f *fixture) map[string][]byte {
	t.Helper()
	appending, err := frame(f.root, "5", string(auditLine(t, state.EventStart, operation)))
	if err != nil {
		t.Fatalf("frame the values: got %v, want no error", err)
	}
	reading, err := frame(f.root, "5")
	if err != nil {
		t.Fatalf("frame the values: got %v, want no error", err)
	}
	return map[string][]byte{AuditAppend().name: appending, AuditRead().name: reading}
}

// A script of the audit log whose text or values arrive cut appends
// nothing and prints no content, at whatever byte the input ends.
//
// Spec: HST-036
func TestAuditScripts_CutInput(t *testing.T) {
	t.Parallel()
	for _, s := range []Script{AuditAppend(), AuditRead()} {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			f.write(state.AuditLockFile, "")
			f.write(state.AuditFile, filler(300))
			values := auditInputs(t, f)[s.name]
			input := s.text + string(values)
			runner := fixedClock(t)
			before := f.snapshot()

			// Every cut in the values and in the last lines of the text,
			// and a sample of the cuts in the rest of the text.
			var cuts []int
			for cut := 0; cut < len(s.text)-200; cut += 29 {
				cuts = append(cuts, cut)
			}
			for cut := len(s.text) - 200; cut < len(input); cut++ {
				cuts = append(cuts, cut)
			}
			for _, cut := range cuts {
				text, rest := input[:min(cut, len(s.text))], ""
				if cut > len(s.text) {
					rest = input[len(s.text):cut]
				}
				out, err := runner.Run(t.Context(), Script{name: s.name, text: text}, []byte(rest))
				// A text that arrives cut may end with the status 0; it then has
				// written no result line, which is a failure of the script.
				if err == nil && (strings.HasPrefix(string(out.Stdout), "starshift audit ") || string(out.Stdout) == "starshift done\n") {
					t.Errorf("cut at byte %d of %d: got status %d and %q, want no result line of a success", cut, len(input), out.Status, out.Stdout)
				}
			}
			f.unchanged(before)

			// The whole input makes the script do its work.
			out, err := runner.Run(t.Context(), s, values)
			want := "starshift done\n"
			if s.name == AuditRead().name {
				want = "starshift audit 0 300\n" + filler(300)
			}
			if err != nil || out.Status != 0 || string(out.Stdout) != want {
				t.Errorf("whole input: got status %d, %q and %v, want status 0 and %q", out.Status, out.Stdout, err, want)
			}
		})
	}
}

// Bytes that follow the values are never read as commands.
//
// Spec: HST-036, SEC-015
func TestAuditScripts_BytesAfterTheValues(t *testing.T) {
	f := bareFixture(t)
	trailing := "\ntouch marker\n: >marker\n{ touch marker; }\n"
	for name, values := range auditInputs(t, f) {
		t.Run(name, func(t *testing.T) {
			s := AuditAppend()
			if name == AuditRead().name {
				s = AuditRead()
			}
			out, err := fixedClock(t).Run(t.Context(), s, append(values, trailing...))
			if err != nil || out.Status != 0 {
				t.Fatalf("got status %d, %q and %v, want status 0", out.Status, out.Stderr, err)
			}
			for found := range f.snapshot() {
				if strings.HasSuffix(found, "marker") {
					t.Errorf("got the file %q, want no command read from the bytes after the values", found)
				}
			}
		})
	}
}

// The script that reads writes its content to the reader as it is: a
// reader that takes it in small parts receives the same bytes.
func TestAuditLog_Read_InSmallParts(t *testing.T) {
	log := AuditLog{Root: "/var/lib/starshift"}
	output := "starshift audit 5 6\nabcdefghijk"
	stream := &fakeStream{output: iotestOneByte{reader: strings.NewReader(output)}}
	content, err := log.Read(t.Context(), fixedStream{stream: stream})
	if err != nil || string(content.Earlier) != "abcde" || string(content.Current) != "fghijk" {
		t.Errorf("Read: got %q, %q and %v, want both files and no error", content.Earlier, content.Current, err)
	}
}

// iotestOneByte gives its reader one byte at each read.
type iotestOneByte struct {
	reader io.Reader
}

func (r iotestOneByte) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return r.reader.Read(p[:1])
}
