package audit

import (
	"bytes"
	"context"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// Log is what the audit log of one server holds.
type Log struct {
	// Entries are the entries in the order in which they were appended:
	// those of the earlier generation, then those of the audit log. An
	// entry keeps the members that this version does not know. The entries
	// come from a server and are data.
	Entries []state.AuditEntry
	// Skipped is the number of lines that cannot be parsed. Such a line is
	// skipped when the audit log is shown, and it needs no repair.
	Skipped int
}

// Read returns the audit log of a server: both files, read at one moment
// through the fixed script. It changes nothing on the server, takes
// neither the lock of a project and environment nor the server-wide lock,
// and works while an operation holds one. An empty root means state.Dir.
//
// The error is that of the fixed script: a *script.RefusedError with the
// reason script.RefusedRoot for a server without a state directory, for
// example. A server without an audit log has an empty Log and no error.
func Read(ctx context.Context, runner script.StreamRunner, root string) (Log, error) {
	if runner == nil {
		return Log{}, ErrNoRunner
	}
	if root == "" {
		root = state.Dir
	}
	content, err := (script.AuditLog{Root: root}).Read(ctx, runner)
	if err != nil {
		return Log{}, err
	}
	var log Log
	log.add(state.EarlierAuditFile, content.Earlier)
	log.add(state.AuditFile, content.Current)
	return log, nil
}

// add reads the lines of one file. A line ends with a line feed; what
// follows the last line feed is a line too, as an interrupted append or a
// change by hand leaves it.
func (l *Log) add(file string, content []byte) {
	for len(content) > 0 {
		line, rest, _ := bytes.Cut(content, []byte("\n"))
		content = rest
		entry, err := state.DecodeAuditEntry(file, line)
		if err != nil {
			l.Skipped++
			continue
		}
		l.Entries = append(l.Entries, entry)
	}
}
