package state

import (
	"bytes"
	"encoding/json"
	"time"
)

// The events of the audit log.
const (
	EventStart = "start"
	EventEnd   = "end"
)

// AuditEntry is one line of the audit log: one JSON object. A field that
// does not apply to an entry is absent from its line. An entry holds no
// secret value, no command text and no output.
//
// A line carries no format of its own: the fields of an entry are those
// that the specification lists, and the format of the audit log is that
// of the state directory.
type AuditEntry struct {
	// Time is the time on the clock of the server.
	Time time.Time `json:"time"`
	// Event is EventStart or EventEnd.
	Event     string `json:"event"`
	Operation string `json:"operation"`
	// Kind is the command, for example "deploy" or "lock freeze".
	Kind string `json:"kind"`
	// Project and Environment are empty for an operation on the server as
	// a whole.
	Project     string   `json:"project,omitzero"`
	Environment string   `json:"environment,omitzero"`
	Release     string   `json:"release,omitzero"`
	Servers     []string `json:"servers"`
	Services    []string `json:"services"`
	// Account is the account on the server, as the server reports it.
	Account     string `json:"account"`
	Operator    string `json:"operator"`
	ToolVersion string `json:"tool_version"`
	// Outcome, ExitClass, DurationMS and Error belong to an end entry.
	Outcome    string          `json:"outcome,omitzero"`
	ExitClass  *int            `json:"exit_class,omitzero"`
	DurationMS *int64          `json:"duration_ms,omitzero"`
	Error      json.RawMessage `json:"error,omitzero"`
	// Task and Run belong to an entry of "run".
	Task string `json:"task,omitzero"`
	Run  string `json:"run,omitzero"`
	// ExitStatus belongs to an end entry of "run" and "exec".
	ExitStatus *int `json:"exit_status,omitzero"`
	// SkippedHooks names the hook entries that were skipped on request.
	SkippedHooks []string `json:"skipped_hooks,omitzero"`
	// Volumes names the volumes of "volume remove".
	Volumes []string `json:"volumes,omitzero"`
	// Hooks is the answer that "recover" was given for the entries with
	// unknown outcome.
	Hooks string `json:"hooks,omitzero"`

	rest unknown
}

type plainAuditEntry AuditEntry

// UnmarshalJSON reads the object and keeps the members it does not know.
func (e *AuditEntry) UnmarshalJSON(data []byte) error {
	return decodeObject(data, (*plainAuditEntry)(e), &e.rest)
}

// MarshalJSON writes the object with the members it does not know.
func (e AuditEntry) MarshalJSON() ([]byte, error) { return encodeObject(plainAuditEntry(e), e.rest) }

func (e AuditEntry) check() error {
	switch {
	case !oneOf(e.Event, EventStart, EventEnd):
		return invalid("event")
	case !ValidOperation(e.Operation):
		return invalid("operation")
	case e.Kind == "":
		return invalid("kind")
	}
	return nil
}

// DecodeAuditEntry reads one line of the audit log, with or without its
// line feed. A line that cannot be parsed gives an UnreadableError; such a
// line is skipped when the log is shown.
func DecodeAuditEntry(file string, line []byte) (AuditEntry, error) {
	var e AuditEntry
	if err := e.UnmarshalJSON(line); err != nil {
		return AuditEntry{}, &UnreadableError{File: file, Kind: KindAudit, Reason: describe(err).Error()}
	}
	if err := e.check(); err != nil {
		return AuditEntry{}, &UnreadableError{File: file, Kind: KindAudit, Reason: err.Error()}
	}
	return e, nil
}

// Line returns the entry as one line that ends with a line feed.
func (e AuditEntry) Line() ([]byte, error) {
	if err := e.check(); err != nil {
		return nil, err
	}
	object, err := e.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var line bytes.Buffer
	if err := json.Compact(&line, object); err != nil {
		return nil, err
	}
	line.WriteByte('\n')
	return line.Bytes(), nil
}
