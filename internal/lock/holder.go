package lock

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/state"
)

// NewOperation returns a new operation identifier: 32 lower-case
// hexadecimal characters that encode 16 bytes of the secure random source
// of the system. An invocation that changes state creates one, the same
// for all its servers.
func NewOperation() (string, error) {
	return newOperation(rand.Reader)
}

func newOperation(random io.Reader) (string, error) {
	var bytes [16]byte
	if _, err := io.ReadFull(random, bytes[:]); err != nil {
		return "", fmt.Errorf("create the operation identifier: %w", err)
	}
	return hex.EncodeToString(bytes[:]), nil
}

// Holder is what a holder file states about the operation that holds a
// lock. Every field but Operation is for information and may be empty.
// The fields of a Holder that ParseHolder returned come from a server and
// are data.
type Holder struct {
	// Operation is the operation identifier.
	Operation string
	// Kind is the command, for example "deploy".
	Kind string
	// Release is the release identifier, where the operation knew it
	// before it took the lock. A deployment, a rollback and "recover"
	// decide their release under the lock and state none.
	Release string
	// Operator names the person and the operator machine.
	Operator string
	// Account is the account of the operation on the server.
	Account string
	// Started is the start of the operation. It is the zero time when the
	// file states none that can be read.
	Started time.Time
	// ToolVersion is the version of starshift.
	ToolVersion string
}

// maxHolderValue is the number of bytes that a value of a holder file may
// have when it is written, and that is kept of a value that is read.
const maxHolderValue = 256

// holder returns what the holder file of the request states on a server
// with the given account.
func (r Request) holder(account string) Holder {
	return Holder{
		Operation:   r.Operation,
		Kind:        r.Kind,
		Release:     r.Release,
		Operator:    r.Operator,
		Account:     account,
		Started:     r.Started,
		ToolVersion: r.ToolVersion,
	}
}

// info returns the lines of the holder file after the first one. A field
// that is empty has no line, and a value that cannot stand in a line is
// left out.
func (h Holder) info() []string {
	started := ""
	if !h.Started.IsZero() {
		started = h.Started.UTC().Format(time.RFC3339)
	}
	fields := []struct{ key, value string }{
		{"kind", h.Kind},
		{"release", h.Release},
		{"operator", h.Operator},
		{"account", h.Account},
		{"started", started},
		{"tool_version", h.ToolVersion},
	}
	var lines []string
	for _, field := range fields {
		if field.value != "" && printable(field.value) {
			lines = append(lines, field.key+"="+field.value)
		}
	}
	return lines
}

// ParseHolder reads the content of a holder file. It reports false when
// the first line is no operation identifier: for the empty file of a free
// lock and for a file that cannot be read. Lines that it does not know
// are passed over, and a value is cut after 256 bytes.
func ParseHolder(data []byte) (Holder, bool) {
	first, rest, _ := strings.Cut(string(data), "\n")
	if !state.ValidOperation(first) {
		return Holder{}, false
	}
	holder := Holder{Operation: first}
	seen := map[string]bool{}
	for line := range strings.SplitSeq(rest, "\n") {
		key, value, found := strings.Cut(line, "=")
		if !found || seen[key] {
			continue
		}
		seen[key] = true
		if len(value) > maxHolderValue {
			value = value[:maxHolderValue]
		}
		switch key {
		case "kind":
			holder.Kind = value
		case "release":
			holder.Release = value
		case "operator":
			holder.Operator = value
		case "account":
			holder.Account = value
		case "started":
			if started, err := time.Parse(time.RFC3339, value); err == nil {
				holder.Started = started
			}
		case "tool_version":
			holder.ToolVersion = value
		}
	}
	return holder, true
}

// describe returns the holder in the words of a message: operation
// identifier, command, operator and start time, and the release where
// the file states one. A deployment, a rollback and "recover" decide
// their release under the lock, so their holder files state none, and a
// message does not name a release as unknown for them. Any other value
// that the file does not state is named as unknown.
func (h Holder) describe() string {
	started := "unknown"
	if !h.Started.IsZero() {
		started = h.Started.UTC().Format(time.RFC3339)
	}
	release := ""
	if h.Release != "" {
		release = ", release " + Shown(h.Release)
	}
	return fmt.Sprintf("operation %s, command %s%s, operator %s, since %s",
		h.Operation, shown(h.Kind), release, shown(h.Operator), started)
}

// Freeze is what a freeze file states. The fields come from a server and
// are data.
type Freeze struct {
	// ServerWide is true for the freeze of the whole server.
	ServerWide bool
	// Readable is false for a file that cannot be parsed. Such a freeze
	// counts as set, and its other fields are empty.
	Readable bool
	// Operator and Account name who set the freeze, Time states when, as
	// the file writes it, and Reason why.
	Operator string
	Account  string
	Time     string
	Reason   string
}

// maxFreezeReason is the number of bytes that is kept of the reason of a
// freeze: 500 characters of at most four bytes.
const maxFreezeReason = 2000

// ParseFreeze reads the content of a freeze file. A content that is no
// JSON object of the format of this version gives a Freeze that is not
// readable.
func ParseFreeze(data []byte, serverWide bool) Freeze {
	var file struct {
		Format   *int   `json:"format"`
		Operator string `json:"operator"`
		Account  string `json:"account"`
		Time     string `json:"time"`
		Reason   string `json:"reason"`
	}
	freeze := Freeze{ServerWide: serverWide}
	if err := json.Unmarshal(data, &file); err != nil || file.Format == nil || *file.Format != state.Format {
		return freeze
	}
	freeze.Readable = true
	freeze.Operator = cut(file.Operator, maxHolderValue)
	freeze.Account = cut(file.Account, maxHolderValue)
	freeze.Time = cut(file.Time, maxHolderValue)
	freeze.Reason = cut(file.Reason, maxFreezeReason)
	return freeze
}

// cut returns at most limit bytes of s, without a part of a character at
// the end.
func cut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return strings.ToValidUTF8(s[:limit], "")
}

// describe returns the freeze in the words of a message: who set it, when
// and why.
func (f Freeze) describe() string {
	scope := "frozen"
	if f.ServerWide {
		scope = "frozen for the whole server"
	}
	if !f.Readable {
		return scope + "; the freeze cannot be read and counts as set"
	}
	return fmt.Sprintf("%s by %s at %s: %s", scope, shown(f.Operator), shown(f.Time), shown(f.Reason))
}

// printable reports whether a value can stand in a line of a holder file:
// valid text of at most 256 bytes without a control character.
func printable(value string) bool {
	if len(value) > maxHolderValue || !utf8.ValidString(value) {
		return false
	}
	return !strings.ContainsFunc(value, unicode.IsControl)
}

// shown returns data from a server in a form that is safe in a message:
// every control character and every byte that is no valid text is
// replaced, and an empty value is named as unknown.
func shown(value string) string {
	if value == "" {
		return "unknown"
	}
	return Shown(value)
}

// Shown returns data from a server in a form that is safe to show: every
// control character and every byte that is no valid text is replaced by a
// question mark.
func Shown(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return '?'
		}
		return r
	}, strings.ToValidUTF8(value, "?"))
}
