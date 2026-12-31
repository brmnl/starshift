package lock

import (
	"errors"
	"io/fs"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// readStatus reads the status of the two locks of a site.
func (s *site) readStatus() (project, serverWide Status) {
	s.t.Helper()
	project, serverWide, err := ReadStatus(within(s.t), s.server(), shop(s.t))
	if err != nil {
		s.t.Fatalf("ReadStatus on %s: got %v, want no error", s.name, err)
	}
	if project.ServerWide || !serverWide.ServerWide {
		s.t.Errorf("ReadStatus on %s: got the locks in another order, want the lock of the project and environment first", s.name)
	}
	return project, serverWide
}

// wantHolder fails the test unless a status names the holder that
// requestOf leaves for the operation.
func wantHolder(t *testing.T, status Status, operation string) {
	t.Helper()
	holder := status.Holder
	if status.Record != RecordReadable || holder == nil {
		t.Fatalf("holder: got the record %d and %+v, want a holder that can be read", status.Record, holder)
	}
	if holder.Operation != operation || holder.Kind != "deploy" || holder.Release != "20261229-143015-3f9a1c2b" ||
		holder.Operator != "ana@laptop" || holder.Account != "deploy" || !holder.Started.Equal(started()) || holder.ToolVersion != "1.0.0" {
		t.Errorf("holder: got %+v, want the operation %s with the values of its request", holder, operation)
	}
}

// A lock that no operation holds is free and names no holder. While an
// operation holds the lock, and for one change the server-wide lock, the
// status names it as the holder of each, and the operation keeps both.
// After the release both are free again. Reading creates no file.
//
// Spec: STA-016, STA-008, STA-011
func TestReadStatus_FreeAndHeld(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1")
	s := sites[0]
	lock, serverLock := shop(t).Lock(), state.ServerLock()

	project, serverWide := s.readStatus()
	for name, status := range map[string]Status{"lock": project, "server-wide lock": serverWide} {
		if status.Held || status.Record != RecordNone || status.Holder != nil || status.Stale() || status.Eviction != nil || status.Freeze != nil {
			t.Errorf("%s of a server without an operation: got %+v, want it free, without a holder, an eviction or a freeze", name, status)
		}
	}
	if _, exists := s.read(lock.File); exists {
		t.Errorf("lock file: got it created by the read, want nothing created")
	}

	set := mustTake(t, requestOf(t, operation), servers...)
	guard := set.Guards()[0]
	project, serverWide = s.readStatus()
	if !project.Held || project.Stale() {
		t.Errorf("lock of a running operation: got %+v, want it held", project)
	}
	wantHolder(t, project, operation)
	if serverWide.Held || serverWide.Holder != nil {
		t.Errorf("server-wide lock outside a change of the ingress: got %+v, want it free", serverWide)
	}

	if err := guard.TakeServerWide(within(t)); err != nil {
		t.Fatalf("TakeServerWide: got %v, want the lock", err)
	}
	project, serverWide = s.readStatus()
	if !project.Held || !serverWide.Held {
		t.Errorf("locks during a change of the ingress: got %+v and %+v, want both held", project, serverWide)
	}
	wantHolder(t, serverWide, operation)
	// The operation holds both locks as before: it changes a file under
	// each.
	s.wantHeld(lock, holderOf(operation))
	s.wantHeld(serverLock, holderOf(operation))
	if err := guard.Check(within(t)); err != nil {
		t.Errorf("Check after the reads: got %v, want no error", err)
	}
	if err := guard.MakeDir(within(t), state.Generation(1).SitesDir()); err != nil {
		t.Errorf("MakeDir below ingress after the reads: got %v, want no error", err)
	}
	if err := guard.ReleaseServerWide(within(t)); err != nil {
		t.Fatalf("ReleaseServerWide: got %v, want no error", err)
	}
	if _, serverWide = s.readStatus(); serverWide.Held || serverWide.Holder != nil {
		t.Errorf("server-wide lock after the change: got %+v, want it free without a holder", serverWide)
	}

	if err := set.Release(within(t)); err != nil {
		t.Fatalf("Release: got %v, want no error", err)
	}
	if project, _ = s.readStatus(); project.Held || project.Record != RecordNone || project.Holder != nil {
		t.Errorf("lock after the release: got %+v, want it free without a holder", project)
	}
}

// Any number of reads at the same time leaves an operation its lock: its
// heartbeats are answered throughout, every read reports the lock as
// held by the operation, and afterwards the operation still changes files
// under the lock and releases it in an orderly way.
//
// Spec: STA-016, STA-008
func TestReadStatus_ReadersLeaveTheHolderItsLock(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1")
	s := sites[0]
	lock := shop(t).Lock()
	// The heartbeats of this operation follow each other every 20ms, so
	// that many of them fall into the time of the reads.
	set := mustTake(t, requestOf(t, operation), servers...)
	guard := set.Guards()[0]

	const readers, reads = 8, 8
	var group sync.WaitGroup
	problems := make(chan string, readers*reads)
	for range readers {
		group.Go(func() {
			for range reads {
				project, _, err := ReadStatus(within(t), s.server(), shop(t))
				switch {
				case err != nil:
					problems <- "ReadStatus: got " + err.Error() + ", want no error"
				case !project.Held || project.Holder == nil || project.Holder.Operation != operation:
					problems <- "ReadStatus: got a lock that is not held by the operation, want it held"
				}
			}
		})
	}
	// The operation asks for its lock while the reads run.
	for range 20 {
		if err := guard.Check(within(t)); err != nil {
			t.Fatalf("Check while the lock is read: got %v, want no error", err)
		}
	}
	group.Wait()
	close(problems)
	for problem := range problems {
		t.Error(problem)
	}

	if got := guard.State(); got != Locked {
		t.Errorf("state of the server after %d reads: got %s, want locked", readers*reads, got)
	}
	s.wantHeld(lock, holderOf(operation))
	path := shop(t).Dir() + "/changed"
	if err := guard.WriteFile(within(t), path, []byte("after the reads")); err != nil {
		t.Errorf("WriteFile after the reads: got %v, want no error", err)
	}
	if err := set.Release(within(t)); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
	s.wantFree(lock)
}

// The process that holds a lock is killed: the lock is free, which the
// status reads from the lock itself, and the record of the holder is
// shown as stale.
//
// Spec: STA-016, STA-011
func TestReadStatus_StaleHolder(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1")
	s := sites[0]
	lock := shop(t).Lock()
	mustTake(t, requestOf(t, operation), servers...)
	for _, shell := range s.runner.shells() {
		if err := syscall.Kill(-shell, syscall.SIGKILL); err != nil {
			t.Fatalf("kill the lock session: got %v, want no error", err)
		}
	}
	await(t, "free lock after the session was killed", func() bool { return s.free(lock.File) })

	project, _ := s.readStatus()
	if project.Held || !project.Stale() {
		t.Errorf("lock of a killed session: got %+v, want it free with a stale holder", project)
	}
	wantHolder(t, project, operation)
	if got, _ := s.read(lock.HolderFile); got != holderOf(operation) {
		t.Errorf("holder file after the read: got %q, want it as the killed session left it", got)
	}
}

// A freeze of the project and environment and a freeze of the whole
// server are shown with who set them, when and why, and a freeze file
// that cannot be parsed counts as set.
//
// Spec: STA-016, STA-005
func TestReadStatus_Freeze(t *testing.T) {
	t.Parallel()
	sites, _ := newSites(t, "web1")
	s := sites[0]
	lock, serverLock := shop(t).Lock(), state.ServerLock()
	s.mkdir(shop(t).Dir())
	s.write(lock.FreezeFile, `{"format": 1, "operator": "ana@laptop", "account": "deploy", "time": "2026-12-29T09:00:00Z", "reason": "database migration window"}`)
	s.write(serverLock.FreezeFile, "not a freeze file")

	project, serverWide := s.readStatus()
	want := Freeze{Readable: true, Operator: "ana@laptop", Account: "deploy", Time: "2026-12-29T09:00:00Z", Reason: "database migration window"}
	if project.Held || project.Freeze == nil || *project.Freeze != want {
		t.Errorf("freeze of the project and environment: got %+v, want %+v on a free lock", project.Freeze, want)
	}
	if serverWide.Freeze == nil || *serverWide.Freeze != (Freeze{ServerWide: true}) {
		t.Errorf("freeze of the whole server that cannot be parsed: got %+v, want a freeze that counts as set and cannot be read", serverWide.Freeze)
	}
}

// An eviction is shown as requested while the eviction file names the
// operation that holds the lock. An eviction file that names another
// operation, and one that is left while the lock is free, is not shown.
//
// Spec: STA-016
func TestReadStatus_Eviction(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1")
	s := sites[0]
	lock := shop(t).Lock()
	// The heartbeats of this operation follow the times of the product,
	// so that its session does not read the eviction file during the test.
	set, err := Take(within(t), requestOf(t, operation), servers)
	if err != nil {
		t.Fatalf("Take: got %v, want the lock", err)
	}
	releaseAtEnd(t, set)

	s.write(lock.EvictFile, `{"format": 1, "operation": "`+otherOperation+`", "operator": "ben@laptop", "account": "ops", "time": "2026-12-29T15:00:00Z"}`)
	if project, _ := s.readStatus(); !project.Held || project.Eviction != nil {
		t.Errorf("eviction file that names another operation: got %+v, want the lock held and no eviction requested", project)
	}

	s.write(lock.EvictFile, `{"format": 1, "operation": "`+operation+`", "operator": "ben@laptop", "account": "ops", "time": "2026-12-29T15:00:00Z"}`)
	project, serverWide := s.readStatus()
	if !project.Held || project.Eviction == nil {
		t.Fatalf("eviction file that names the holder: got %+v, want the lock held and the eviction requested", project)
	}
	if got := project.Eviction; got.Operator != "ben@laptop" || got.Account != "ops" || got.Time != "2026-12-29T15:00:00Z" {
		t.Errorf("eviction: got %+v, want who asked for it and when", got)
	}
	if serverWide.Eviction != nil {
		t.Errorf("server-wide lock: got the eviction %+v, want none", serverWide.Eviction)
	}

	// The file is removed before the release, so that the session of the
	// operation ends by its release and not by an eviction.
	if err := s.files.Remove(lock.EvictFile); err != nil {
		t.Fatalf("remove the eviction file: got %v, want no error", err)
	}
	if err := set.Release(within(t)); err != nil {
		t.Fatalf("Release: got %v, want no error", err)
	}
	s.write(lock.EvictFile, `{"format": 1, "operation": "`+operation+`"}`)
	if project, _ := s.readStatus(); project.Held || project.Eviction != nil {
		t.Errorf("eviction file that is left on a free lock: got %+v, want no eviction requested", project)
	}
}

// A holder file that names no operation says nothing about the lock,
// which is read from the lock itself: the status states that the record
// cannot be read, for a free lock and for a held one.
//
// Spec: STA-016, STA-005
func TestReadStatus_HolderFileThatCannotBeParsed(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1")
	s := sites[0]
	lock, serverLock := shop(t).Lock(), state.ServerLock()
	s.mkdir(shop(t).Dir())
	s.write(lock.HolderFile, "no operation\nkind=deploy\n")
	s.mkdir(serverLock.HolderFile)

	project, serverWide := s.readStatus()
	if project.Held || project.Record != RecordUnreadable || project.Holder != nil || project.Stale() {
		t.Errorf("free lock with a holder file that names no operation: got %+v, want it free with a record that cannot be read", project)
	}
	if serverWide.Held || serverWide.Record != RecordUnreadable || serverWide.Holder != nil {
		t.Errorf("free lock with a holder file that is a directory: got %+v, want it free with a record that cannot be read", serverWide)
	}

	// An operation takes the lock and writes the record new; the record is
	// then spoiled while the operation holds the lock.
	mustTake(t, requestOf(t, operation), servers...)
	s.write(lock.HolderFile, "deploy of ana\n")
	if project, _ = s.readStatus(); !project.Held || project.Record != RecordUnreadable || project.Holder != nil {
		t.Errorf("held lock with a holder file that names no operation: got %+v, want it held with a record that cannot be read", project)
	}
	s.write(lock.HolderFile, "  \n")
	if project, _ = s.readStatus(); !project.Held || project.Record != RecordNone {
		t.Errorf("held lock with a blank holder file: got %+v, want it held without a record", project)
	}
}

// A server without a state directory is told apart from a server whose
// locks are free.
//
// Spec: STA-016, STA-002
func TestReadStatus_NoStateDirectory(t *testing.T) {
	t.Parallel()
	sites, _ := newSites(t, "web1")
	server := sites[0].server()
	server.Root += "/missing"
	_, _, err := ReadStatus(within(t), server, shop(t))
	var missing *script.NoStateDirError
	if !errors.As(err, &missing) || missing.Root != server.Root || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadStatus: got %v, want a NoStateDirError for %s", err, server.Root)
	}
}

// Spec: STA-016
func TestParseEviction(t *testing.T) {
	tests := []struct {
		name string
		data string
		// names states whether the file names the operation of the tests.
		names    bool
		operator string
	}{
		{name: "file_of_the_design", data: `{"format": 1, "operation": "` + operation + `", "operator": "ben@laptop", "account": "ops", "time": "2026-12-29T15:00:00Z"}`, names: true, operator: "ben@laptop"},
		{name: "no_space_after_the_colon", data: `{"format":1,"operation":"` + operation + `"}`, names: true},
		{name: "white_space_around_the_colon", data: "{\"format\": 1, \"operation\" \t\n:\r\n \"" + operation + "\"}", names: true},
		{name: "another_operation", data: `{"format": 1, "operation": "` + otherOperation + `", "operator": "ben@laptop"}`, operator: "ben@laptop"},
		{name: "no_json_object_and_the_member_in_it", data: `"operation": "` + operation + `" and more`, names: true},
		{name: "later_format", data: `{"format": 2, "operation": "` + operation + `", "operator": "ben@laptop"}`, names: true},
		{name: "operation_as_a_prefix", data: `{"format": 1, "operation": "` + operation + `0"}`},
		{name: "operation_in_upper_case", data: `{"format": 1, "operation": "` + strings.ToUpper(operation) + `"}`},
		{name: "operation_beyond_the_bytes_that_a_session_reads", data: strings.Repeat(" ", 4096) + `"operation": "` + operation + `"`},
		{name: "empty", data: ""},
		{name: "member_of_another_name", data: `{"format": 1, "operations": "` + operation + `"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			eviction := ParseEviction([]byte(tt.data))
			if got := eviction.Names(operation); got != tt.names {
				t.Errorf("Names: got %t, want %t", got, tt.names)
			}
			if eviction.Operator != tt.operator {
				t.Errorf("operator: got %q, want %q", eviction.Operator, tt.operator)
			}
			if eviction.Names("") || eviction.Names(`[0-9a-f]{32}`) || eviction.Names(".*") {
				t.Errorf("Names of a value that is no operation identifier: got true, want false")
			}
		})
	}
}

// Spec: STA-016
func FuzzParseEviction(f *testing.F) {
	for _, seed := range []string{
		"", "{}", `{"format": 1}`, `{"format": 1, "operation": "` + operation + `", "operator": "ben@laptop", "account": "ops", "time": "..."}`,
		`{"format": 1, "operator": "\u001b[31m\n"}`, `{"format": 1, "operator": 1}`, `{"format": 2}`, `[`, `null`, `"operation":"` + operation + `"`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		eviction := ParseEviction(data)
		if len(eviction.Operator) > 256 || len(eviction.Account) > 256 || len(eviction.Time) > 256 {
			t.Errorf("got %d, %d and %d bytes of the operator, the account and the time, want at most 256 each", len(eviction.Operator), len(eviction.Account), len(eviction.Time))
		}
		head := string(data[:min(len(data), 4096)])
		if eviction.Names(operation) && !strings.Contains(head, operation) {
			t.Errorf("Names: got true for a file whose first 4096 bytes do not hold the operation")
		}
	})
}

// What the script found is turned into the status without a failure, for
// every combination of files.
//
// Spec: STA-016, STA-005
func TestStatusOf(t *testing.T) {
	record := []byte(holderOf(operation))
	read := func(content []byte) script.StatusFile {
		return script.StatusFile{Exists: true, Readable: true, Content: content}
	}
	naming := []byte(`{"format": 1, "operation": "` + operation + `"}`)
	tests := []struct {
		name     string
		found    script.LockState
		record   Record
		stale    bool
		eviction bool
		freeze   bool
	}{
		{name: "free", found: script.LockState{}},
		{name: "free_with_an_empty_holder_file", found: script.LockState{Holder: read(nil)}},
		{name: "held", found: script.LockState{Held: true, Holder: read(record)}, record: RecordReadable},
		{name: "stale", found: script.LockState{Holder: read(record)}, record: RecordReadable, stale: true},
		{name: "held_without_a_record", found: script.LockState{Held: true}},
		{name: "held_with_a_record_that_cannot_be_opened", found: script.LockState{Held: true, Holder: script.StatusFile{Exists: true}}, record: RecordUnreadable},
		{name: "held_with_a_record_of_another_form", found: script.LockState{Held: true, Holder: read([]byte("deploy\n"))}, record: RecordUnreadable},
		{name: "eviction_of_the_holder", found: script.LockState{Held: true, Holder: read(record), Evict: read(naming)}, record: RecordReadable, eviction: true},
		{name: "eviction_file_on_a_free_lock", found: script.LockState{Holder: read(record), Evict: read(naming)}, record: RecordReadable, stale: true},
		{name: "eviction_file_that_cannot_be_opened", found: script.LockState{Held: true, Holder: read(record), Evict: script.StatusFile{Exists: true}}, record: RecordReadable},
		{name: "freeze", found: script.LockState{Freeze: read([]byte(`{"format": 1, "reason": "x"}`))}, freeze: true},
		{name: "freeze_file_that_cannot_be_opened", found: script.LockState{Freeze: script.StatusFile{Exists: true}}, freeze: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := statusOf(tt.found, true)
			if !got.ServerWide || got.Held != tt.found.Held || got.Record != tt.record || got.Stale() != tt.stale ||
				(got.Eviction != nil) != tt.eviction || (got.Freeze != nil) != tt.freeze || (got.Holder != nil) != (tt.record == RecordReadable) {
				t.Errorf("statusOf: got %+v, want the record %d, stale: %t, an eviction: %t, a freeze: %t", got, tt.record, tt.stale, tt.eviction, tt.freeze)
			}
			if got.Freeze != nil && !got.Freeze.ServerWide {
				t.Errorf("freeze of the server-wide lock: got one of a project and environment, want the freeze of the whole server")
			}
		})
	}
}
