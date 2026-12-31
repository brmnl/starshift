package lock

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// Record states what the holder file of a lock holds.
type Record int

// What a holder file holds.
const (
	// RecordNone: the file is empty or does not exist, as a free lock
	// leaves it.
	RecordNone Record = iota
	// RecordReadable: the first line of the file is an operation
	// identifier.
	RecordReadable
	// RecordUnreadable: the file exists and names no operation: it is no
	// regular file that can be read, or its first line is no operation
	// identifier.
	RecordUnreadable
)

// Status is what one lock of a server is at one moment, as a command that
// only reads shows it.
type Status struct {
	// ServerWide is true for the server-wide lock.
	ServerWide bool
	// Held states whether a lock session holds the kernel lock. It is read
	// from the lock itself, never from the holder file or from a time.
	Held bool
	// Record states what the holder file holds.
	Record Record
	// Holder is what the holder file states, for a file that can be read.
	// While the lock is held, it is the holder. While the lock is free, it
	// is a stale record: its operation was killed, or the server was
	// restarted, before the file was written empty.
	Holder *Holder
	// Eviction is the request for an eviction of the holder. It is set
	// only while the lock is held and the eviction file names the holder
	// in the form that its lock session reads: an eviction file that names
	// another operation, or that cannot be read, is ignored.
	Eviction *Eviction
	// Freeze is the freeze of the lock, or for the server-wide lock the
	// freeze of the whole server. A freeze file that exists applies, also
	// when it cannot be read.
	Freeze *Freeze
}

// Stale reports whether the holder file names an operation that holds the
// lock no more.
func (s Status) Stale() bool {
	return !s.Held && s.Holder != nil
}

// maxEviction is the number of bytes of an eviction file in which a lock
// session looks for its operation.
const maxEviction = 4096

// Eviction is what an eviction file states. The fields come from a server
// and are data.
type Eviction struct {
	// Operator and Account name who asked for the eviction, and Time
	// states when, as the file writes it. Each is empty for a file that
	// is no JSON object of the format of this version.
	Operator string
	Account  string
	Time     string

	// text holds the bytes of the file in which a lock session looks for
	// its operation.
	text string
}

// ParseEviction reads the content of an eviction file.
func ParseEviction(data []byte) Eviction {
	eviction := Eviction{text: string(data[:min(len(data), maxEviction)])}
	var file struct {
		Format   *int   `json:"format"`
		Operator string `json:"operator"`
		Account  string `json:"account"`
		Time     string `json:"time"`
	}
	if err := json.Unmarshal(data, &file); err != nil || file.Format == nil || *file.Format != state.Format {
		return eviction
	}
	eviction.Operator = cut(file.Operator, maxHolderValue)
	eviction.Account = cut(file.Account, maxHolderValue)
	eviction.Time = cut(file.Time, maxHolderValue)
	return eviction
}

// Names reports whether the eviction file names the operation, by the
// rule of the lock session, which ends when it does: the first 4096 bytes
// of the file hold the member "operation" with the identifier in quotes.
func (e Eviction) Names(operation string) bool {
	if !state.ValidOperation(operation) {
		return false
	}
	// The identifier holds hexadecimal characters only, so it stands in
	// the pattern as it is.
	pattern := regexp.MustCompile(`"operation"[[:space:]]*:[[:space:]]*"` + operation + `"`)
	return pattern.MatchString(e.text)
}

// ReadStatus reads the status of the lock of a project and environment
// and of the server-wide lock on one server, in this order. It takes no
// lock and changes nothing on the server, and it works while a lock is
// held: the holder keeps its lock (script.Reader.ReadLocks).
//
// The errors are those of script.Reader.ReadLocks: among them a
// *script.NoStateDirError for a server without a state directory, and a
// *script.StepLockBusyError when a lock was being taken or given up for
// longer than 5 seconds.
func ReadStatus(ctx context.Context, server Server, namespace state.Namespace) (project, serverWide Status, err error) {
	reader := script.Reader{Runner: server.Runner, Root: server.root()}
	states, err := reader.ReadLocks(ctx, []script.StatusLock{statusLock(namespace.Lock()), statusLock(state.ServerLock())})
	if err != nil {
		return Status{}, Status{}, err
	}
	return statusOf(states[0], false), statusOf(states[1], true), nil
}

// statusLock returns the files of a lock of the layout from which its
// status is read.
func statusLock(files state.Lock) script.StatusLock {
	return script.StatusLock{
		Lock:       script.Lock{File: files.File, StepFile: files.StepFile, HolderFile: files.HolderFile},
		EvictFile:  files.EvictFile,
		FreezeFile: files.FreezeFile,
	}
}

// statusOf returns the status of a lock from what the script found.
func statusOf(found script.LockState, serverWide bool) Status {
	status := Status{ServerWide: serverWide, Held: found.Held}
	switch holder, readable := ParseHolder(found.Holder.Content); {
	case readable && found.Holder.Readable:
		status.Record, status.Holder = RecordReadable, &holder
	case found.Holder.Exists && (!found.Holder.Readable || strings.TrimSpace(string(found.Holder.Content)) != ""):
		status.Record = RecordUnreadable
	}
	if found.Evict.Readable && status.Held && status.Holder != nil {
		if eviction := ParseEviction(found.Evict.Content); eviction.Names(status.Holder.Operation) {
			status.Eviction = &eviction
		}
	}
	if found.Freeze.Exists {
		freeze := ParseFreeze(found.Freeze.Content, serverWide)
		status.Freeze = &freeze
	}
	return status
}
