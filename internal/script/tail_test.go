package script

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// tails returns the store of kept log tails of the fixture, with the real
// shell and utilities.
func (f *fixture) tails() Tails {
	return Tails{Runner: LocalRunner{Path: os.Getenv("PATH")}, Root: f.root}
}

// A run of a task keeps the log tail of its own container while another
// operation holds the lock of the project and environment: the script
// makes no check of a lock (case TSK-011-4).
//
// Spec: TSK-011, OPR-028
func TestTails_WriteFile(t *testing.T) {
	// The fixture holds the lock for an operation, as a deployment that
	// runs at the same time does.
	f := newFixture(t)
	logs := f.namespace.LogsDir()
	f.mkdir(logs)
	file := logs + "/20261229T143015Z-web-4f1c2b3a5d6e.log"

	tests := []struct {
		name    string
		before  func()
		content string
	}{
		{name: "new_file", content: "2026-12-29T14:30:14Z migrating\n2026-12-29T14:30:15Z stopped\n"},
		{name: "file_that_exists", content: "the tail of the same container, kept again\n"},
		{name: "empty", content: ""},
		{name: "any_bytes", content: "a\x00b\nstarshift done\n\xff\xfe $(touch marker) `id`\n"},
		{name: "long", content: strings.Repeat("a line of the log of the container\n", 4000)},
		{
			// The temporary file of a write that was interrupted is
			// replaced.
			name:    "temporary_file_of_an_interrupted_write",
			before:  func() { f.write(logs+"/.20261229T143015Z-web-4f1c2b3a5d6e.log.tmp", "half") },
			content: "whole\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.before != nil {
				tt.before()
			}
			if err := f.tails().WriteFile(t.Context(), file, []byte(tt.content)); err != nil {
				t.Fatalf("WriteFile: got %v, want no error", err)
			}
			if got, exists := f.read(file); !exists || got != tt.content {
				t.Errorf("content: got %d bytes (exists: %t), want the %d bytes that were given", len(got), exists, len(tt.content))
			}
			if got := f.mode(file).Perm(); got != 0o660 {
				t.Errorf("mode: got %o, want 660", got)
			}
			if _, exists := f.read(logs + "/.20261229T143015Z-web-4f1c2b3a5d6e.log.tmp"); exists {
				t.Errorf("got the temporary file, want none")
			}
			if _, exists := f.read("marker"); exists {
				t.Errorf("got a file that the content created, want the content never run")
			}
		})
	}
	// The holder of the lock still holds it.
	if f.free(f.lock.File) {
		t.Errorf("lock: got it free, want it held by the other operation")
	}
}

// The script writes a kept log tail and nothing else: every other path
// is refused with nothing changed, because no lock protects the write.
//
// Spec: HST-036, SEC-018
func TestTails_RefusesEveryOtherPath(t *testing.T) {
	f := newFixture(t)
	logs := f.namespace.LogsDir()
	f.mkdir(logs)
	f.mkdir(logs + "/kept")
	f.mkdir(f.namespace.ServicesDir())
	f.write(f.namespace.ServicesDir()+"/web.json", "{}")
	f.write(logs+"/target.log", "the file that a link names\n")
	if err := f.files.Symlink("target.log", logs+"/link.log"); err != nil {
		t.Fatalf("create the symbolic link: got %v, want no error", err)
	}
	f.mkdir(logs + "/directory.log")
	f.mkdir("projects/shop/staging")
	if err := f.files.Symlink("../production/logs", "projects/shop/staging/logs"); err != nil {
		t.Fatalf("create the symbolic link: got %v, want no error", err)
	}
	before := f.snapshot()

	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "service_record", path: f.namespace.ServicesDir() + "/web.json", want: "path"},
		{name: "service_record_named_as_a_log", path: f.namespace.ServicesDir() + "/web.log", want: "path"},
		{name: "release_record", path: f.namespace.ReleasesDir() + "/1-20261229-143015-3f9a1c2b.json", want: "path"},
		{name: "holder_file", path: f.namespace.Dir() + "/holder", want: "path"},
		{name: "another_ending", path: logs + "/tail.txt", want: "path"},
		{name: "no_ending", path: logs + "/log", want: "path"},
		{name: "below_a_directory_of_logs", path: logs + "/kept/tail.log", want: "path"},
		{name: "the_directory_of_logs", path: logs, want: "path"},
		{name: "logs_at_the_top", path: "logs/tail.log", want: "path"},
		{name: "logs_of_a_project", path: "projects/shop/logs/tail.log", want: "path"},
		{name: "another_first_directory", path: "ingress/shop/production/logs/tail.log", want: "path"},
		{name: "below_locks", path: "locks/shop/production/logs/tail.log", want: "path"},
		{name: "temporary_file", path: logs + "/.tail.log", want: "path"},
		{name: "parent_directory", path: logs + "/../services/web.log", want: "path"},
		{name: "empty_component", path: "projects/shop//logs/tail.log", want: "path"},
		{name: "absolute", path: "/" + logs + "/tail.log", want: "path"},
		{name: "empty", path: "", want: "path"},
		{name: "version_file", path: "VERSION", want: "path"},
		{name: "link_as_the_file", path: logs + "/link.log", want: "file"},
		{name: "directory_as_the_file", path: logs + "/directory.log", want: "file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := f.tails().WriteFile(t.Context(), tt.path, []byte("content\n"))
			if got, want := describe(err), "refused "+tt.path+" "+tt.want; got != want {
				t.Errorf("WriteFile: got %q (%v), want %q", got, err, want)
			}
		})
	}
	directories := []struct {
		name string
		path string
		want string
	}{
		// No directory is created: without the directory of the logs the
		// tail is not kept.
		{name: "no_directory_of_logs", path: "projects/blog/production/logs/tail.log", want: "refused projects/blog directory"},
		{name: "directory_of_logs_is_a_link", path: "projects/shop/staging/logs/tail.log", want: "refused projects/shop/staging/logs directory"},
	}
	for _, tt := range directories {
		t.Run(tt.name, func(t *testing.T) {
			err := f.tails().WriteFile(t.Context(), tt.path, []byte("content\n"))
			if got := describe(err); got != tt.want {
				t.Errorf("WriteFile: got %q (%v), want %q", got, err, tt.want)
			}
		})
	}
	t.Run("no_state_directory", func(t *testing.T) {
		store := Tails{Runner: f.tails().Runner, Root: f.root + "/missing"}
		err := store.WriteFile(t.Context(), logs+"/tail.log", []byte("content\n"))
		if got, want := describe(err), "refused "+store.Root+" root"; got != want {
			t.Errorf("WriteFile: got %q (%v), want %q", got, err, want)
		}
	})
	f.unchanged(before)
}

// answered is a runner that answers every script with one output.
type answered struct {
	out Output
}

func (a answered) Run(context.Context, Script, []byte) (Output, error) { return a.out, nil }

// The script checks no lock, so a result line of a lock is an answer
// that is not understood.
//
// Spec: HST-036
func TestTails_Answers(t *testing.T) {
	const path = "projects/shop/production/logs/20261229T143015Z-web-4f1c2b3a5d6e.log"
	tests := []struct {
		name   string
		status int
		stdout string
		want   string
	}{
		{name: "done", status: 0, stdout: "starshift done\n", want: ""},
		{name: "refused_path", status: 82, stdout: "starshift refused path\n", want: "refused " + path + " path"},
		{name: "refused_directory", status: 82, stdout: "starshift refused directory 4\n", want: "refused projects/shop/production/logs directory"},
		{name: "refused_root", status: 82, stdout: "starshift refused root\n", want: "refused /var/lib/starshift root"},
		{name: "malformed", status: 83, stdout: "starshift malformed\n", want: "failed values"},
		{name: "incomplete", status: 85, stdout: "starshift incomplete\n", want: "failed content"},
		{name: "failed_rename", status: 84, stdout: "starshift failed rename\n", want: "failed rename"},
		{name: "lock_lost", status: 80, stdout: "starshift lock-lost 1 holder\n", want: "failed shell"},
		{name: "step_lock_busy", status: 81, stdout: "starshift step-lock-busy 1\n", want: "failed shell"},
		{name: "done_with_another_status", status: 1, stdout: "starshift done\n", want: "failed shell"},
		{name: "no_output", status: 0, stdout: "", want: "failed shell"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := Tails{Runner: answered{out: Output{Status: tt.status, Stdout: []byte(tt.stdout)}}, Root: "/var/lib/starshift"}
			if got := describe(store.WriteFile(t.Context(), path, []byte("content\n"))); got != tt.want {
				t.Errorf("WriteFile: got %q, want %q", got, tt.want)
			}
		})
	}
	t.Run("value_that_cannot_be_sent", func(t *testing.T) {
		store := Tails{Runner: noRunner{t: t}, Root: "/var/lib/starshift"}
		var value *ValueError
		if err := store.WriteFile(t.Context(), "projects/a\x00b", nil); !errors.As(err, &value) {
			t.Errorf("WriteFile: got %v, want a ValueError", err)
		}
	})
}

// The script belongs to the fixed scripts and runs with the utilities
// that its text states, and with nothing else.
//
// Spec: HST-036, HST-037
func TestTailWrite_NeedsOnlyTheStatedUtilities(t *testing.T) {
	f := bareFixture(t)
	logs := f.namespace.LogsDir()
	f.mkdir(logs)
	found := false
	for _, s := range Scripts() {
		found = found || s == TailWrite()
	}
	if !found || TailWrite().Name() != "tail-write" {
		t.Errorf("Scripts: got no script tail-write, want one")
	}
	store := Tails{Runner: LocalRunner{Path: toolDir(t, "bash", "head", "wc", "chmod", "sync", "mv", "rm")}, Root: f.root}
	if err := store.WriteFile(t.Context(), logs+"/tail.log", []byte("line\n")); err != nil {
		t.Errorf("WriteFile: got %v, want no error", err)
	}
	if got, _ := f.read(logs + "/tail.log"); got != "line\n" {
		t.Errorf("content: got %q, want the line", got)
	}
}
