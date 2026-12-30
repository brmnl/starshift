package audit

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// A reader receives the entries of both files in the order in which they
// were appended. A line that cannot be parsed is skipped and counted, and
// nothing repairs it: reading changes no file.
//
// Spec: STA-005, STA-001
func TestRead(t *testing.T) {
	s := newSiteAt(t, "web1", "2026-12-29T14:30:20Z")
	later := strings.Replace(designStart, `"kind":"deploy"`, `"kind":"teleport","beam":{"width":3},"crew":null`, 1)
	later = strings.Replace(later, operation, otherOperation, 1)
	earlier := []string{
		designStart,
		"this line is no JSON text",
		"",
		`[]`,
		`{}`,
		`"a text"`,
		designStart[:120],
		strings.Replace(designStart, "2026-12-29T14:30:20Z", "yesterday", 1),
		strings.Replace(designStart, `"event":"start"`, `"event":"begin"`, 1),
		strings.Replace(designStart, operation, "no identifier", 1),
		designStart + designStart,
		"\x00\xff\xfe",
		// An entry of a later version: a kind and members that this version
		// does not know.
		later,
		designEnd,
	}
	s.write(state.EarlierAuditFile, strings.Join(earlier, "\n")+"\n")

	run := Operation{
		ID: otherOperation, Kind: KindRun, Namespace: shop(t), Servers: []string{"web1"}, Services: []string{"web"},
		Operator: "ana@laptop", ToolVersion: "1.0.0", Task: "migrate", Run: "7c1d0a9b8e7f",
	}
	if err := Start(t.Context(), s.server(), run); err != nil {
		t.Fatalf("Start: got %v, want no error", err)
	}
	// What an interrupted append leaves: a part of an entry. The next
	// entry is a line of its own after it.
	current, _ := s.read(state.AuditFile)
	s.write(state.AuditFile, current+designEnd[:90])
	if err := End(t.Context(), s.server(), run, Result{Outcome: Exited, ExitClass: exit.Success, ExitStatus: new(0)}); err != nil {
		t.Fatalf("End: got %v, want no error", err)
	}
	// A change by hand that leaves no line feed at the end.
	current, _ = s.read(state.AuditFile)
	s.write(state.AuditFile, current+`{"note":"added by hand"}`)
	before := s.names()
	files := map[string]string{}
	for _, name := range []string{state.AuditFile, state.EarlierAuditFile} {
		files[name], _ = s.read(name)
	}

	log, err := Read(t.Context(), s.runner, s.root)
	if err != nil {
		t.Fatalf("Read: got %v, want no error", err)
	}
	type seen struct{ event, operation, kind string }
	var got []seen
	for _, entry := range log.Entries {
		got = append(got, seen{entry.Event, entry.Operation, entry.Kind})
	}
	want := []seen{
		{state.EventStart, operation, "deploy"},
		{state.EventStart, otherOperation, "teleport"},
		{state.EventEnd, operation, "deploy"},
		{state.EventStart, otherOperation, "run"},
		{state.EventEnd, otherOperation, "run"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("entries: got %v, want %v", got, want)
	}
	// Eleven lines of the earlier generation, and in the audit log the
	// part of an entry and the line that was added by hand.
	if log.Skipped != 13 {
		t.Errorf("skipped lines: got %d, want 13", log.Skipped)
	}

	// An entry keeps the members that this version does not know.
	if len(log.Entries) == len(want) {
		line, err := log.Entries[1].Line()
		if err != nil || !strings.Contains(string(line), `"beam":{"width":3}`) || !strings.Contains(string(line), `"crew":null`) {
			t.Errorf("entry of a later version: got %q and %v, want its unknown members kept", line, err)
		}
		last := log.Entries[4]
		if last.Task != "migrate" || last.Run != "7c1d0a9b8e7f" || last.ExitStatus == nil || *last.ExitStatus != 0 || last.Outcome != "exited" {
			t.Errorf("end entry of the run: got %+v, want the task, the run identifier, the outcome and the exit status", last)
		}
	}

	// Reading changed nothing.
	if after := s.names(); !slices.Equal(after, before) {
		t.Errorf("state directory after Read: got %q, want %q", after, before)
	}
	for name, content := range files {
		if now, _ := s.read(name); now != content {
			t.Errorf("%s after Read: got %d bytes, want the %d bytes of before", name, len(now), len(content))
		}
	}
}

// Spec: STA-001, STA-005
func TestRead_WithoutAnAuditLog(t *testing.T) {
	t.Run("state_directory_as_set_up", func(t *testing.T) {
		s := newSite(t, "web1")
		log, err := Read(t.Context(), s.runner, s.root)
		if err != nil || len(log.Entries) != 0 || log.Skipped != 0 {
			t.Errorf("Read: got %+v and %v, want an empty log and no error", log, err)
		}
		if got := s.names(); !slices.Equal(got, []string{state.LocksDir}) {
			t.Errorf("state directory after Read: got %q, want nothing created", got)
		}
	})
	t.Run("no_directory_of_the_lock_files", func(t *testing.T) {
		s := newSite(t, "web1")
		if err := s.files.RemoveAll(state.LocksDir); err != nil {
			t.Fatalf("remove the directory of the lock files: got %v, want no error", err)
		}
		s.write(state.AuditFile, designStart+"\n")
		log, err := Read(t.Context(), s.runner, s.root)
		if err != nil || len(log.Entries) != 1 || log.Skipped != 0 {
			t.Errorf("Read: got %+v and %v, want the one entry and no error", log, err)
		}
		if got := s.names(); !slices.Equal(got, []string{state.AuditFile}) {
			t.Errorf("state directory after Read: got %q, want nothing created", got)
		}
	})
	t.Run("no_state_directory", func(t *testing.T) {
		s := newSite(t, "web1")
		log, err := Read(t.Context(), s.runner, s.root+"/missing")
		var refused *script.RefusedError
		if !errors.As(err, &refused) || refused.Reason != script.RefusedRoot || len(log.Entries) != 0 {
			t.Errorf("Read: got %+v and %v, want a RefusedError for the state directory", log, err)
		}
	})
	t.Run("no_runner", func(t *testing.T) {
		if _, err := Read(t.Context(), nil, ""); !errors.Is(err, ErrNoRunner) {
			t.Errorf("Read: got %v, want ErrNoRunner", err)
		}
	})
}

// A reader takes neither the lock of a project and environment nor the
// server-wide lock, and it reads while an operation holds them.
//
// Spec: STA-008
func TestRead_WhileAnOperationHoldsItsLocks(t *testing.T) {
	s := newSiteAt(t, "web1", "2026-12-29T14:30:20Z")
	if err := Start(t.Context(), s.server(), deployment(t, operation)); err != nil {
		t.Fatalf("Start: got %v, want no error", err)
	}
	// The process of the test holds every lock but the audit lock, as the
	// sessions of an operation do.
	namespace, server := shop(t).Lock(), state.ServerLock()
	s.mkdir(shop(t).LockDir())
	for _, file := range []string{namespace.File, namespace.StepFile, server.File, server.StepFile} {
		s.write(file, "")
		held, err := s.files.Open(file)
		if err != nil {
			t.Fatalf("open %s: got %v, want no error", file, err)
		}
		t.Cleanup(func() {
			if err := held.Close(); err != nil {
				t.Errorf("close %s: got %v, want no error", file, err)
			}
		})
		if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatalf("take the kernel lock on %s: got %v, want no error", file, err)
		}
	}

	start := time.Now()
	log, err := Read(t.Context(), s.runner, s.root)
	if err != nil || len(log.Entries) != 1 {
		t.Fatalf("Read: got %+v and %v, want the one entry and no error", log, err)
	}
	if waited := time.Since(start); waited > 10*time.Second {
		t.Errorf("Read took %s, want no wait for a lock of an operation", waited)
	}
	want, err := state.DecodeAuditEntry(state.AuditFile, []byte(designStart))
	if err != nil || !reflect.DeepEqual(log.Entries[0], want) {
		t.Errorf("entry: got %+v, want %+v (%v)", log.Entries[0], want, err)
	}
	// An operation appends its entries under the same locks: the audit
	// lock is the only one that an append needs.
	if err := End(t.Context(), s.server(), deployment(t, operation), Result{Outcome: Succeeded}); err != nil {
		t.Errorf("End while the locks are held: got %v, want no error", err)
	}
}
