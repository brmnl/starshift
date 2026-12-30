package audit

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The greatest lengths of the values that have no length of their own in
// the specification.
const (
	maxIdentity    = 128
	maxToolVersion = 64
	maxVolume      = 128
	maxCode        = 64
)

// encode returns the line of one entry as the fixed script takes it: one
// JSON object with the zero time as its first member, followed by one
// line feed, of at most script.MaxAuditLine bytes. It returns a
// *FieldError for a value that does not have its form.
func encode(operation Operation, account, event string, result *Result) ([]byte, error) {
	entry, err := operation.entry(account, event)
	if err != nil {
		return nil, err
	}
	if result != nil {
		if err := result.fill(operation.Kind, &entry); err != nil {
			return nil, err
		}
	}
	return shorten(entry)
}

// entry returns the entry with the fields that the start and the end have
// in common. Its time stays the zero time: the server writes the time.
func (o Operation) entry(account, event string) (state.AuditEntry, error) {
	switch {
	case !state.ValidOperation(o.ID):
		return state.AuditEntry{}, &FieldError{Field: "operation"}
	case !o.Kind.valid():
		return state.AuditEntry{}, &FieldError{Field: "kind"}
	case o.Release != "" && !state.ValidRelease(o.Release):
		return state.AuditEntry{}, &FieldError{Field: "release"}
	case !validIdentity(account):
		return state.AuditEntry{}, &FieldError{Field: "account"}
	case !validIdentity(o.Operator):
		return state.AuditEntry{}, &FieldError{Field: "operator"}
	case !validToolVersion(o.ToolVersion):
		return state.AuditEntry{}, &FieldError{Field: "tool_version"}
	case o.Kind == KindRun && !validTask(o.Task), o.Kind != KindRun && o.Task != "":
		return state.AuditEntry{}, &FieldError{Field: "task"}
	case o.Kind == KindRun && !validRun(o.Run), o.Kind != KindRun && o.Run != "":
		return state.AuditEntry{}, &FieldError{Field: "run"}
	case o.Kind != KindVolumeRemove && len(o.Volumes) > 0:
		return state.AuditEntry{}, &FieldError{Field: "volumes"}
	case o.Hooks != "" && (o.Kind != KindRecover || (o.Hooks != HooksCompleted && o.Hooks != HooksRerun)):
		return state.AuditEntry{}, &FieldError{Field: "hooks"}
	}
	servers, err := names("servers", o.Servers, validServer)
	if err != nil {
		return state.AuditEntry{}, err
	}
	services, err := names("services", o.Services, state.ValidName)
	if err != nil {
		return state.AuditEntry{}, err
	}
	volumes, err := names("volumes", o.Volumes, validVolume)
	if err != nil {
		return state.AuditEntry{}, err
	}
	entry := state.AuditEntry{
		Event:       event,
		Operation:   o.ID,
		Kind:        string(o.Kind),
		Project:     o.Namespace.Project(),
		Environment: o.Namespace.Environment(),
		Release:     o.Release,
		Servers:     servers,
		Services:    services,
		Account:     account,
		Operator:    o.Operator,
		ToolVersion: o.ToolVersion,
		Task:        o.Task,
		Run:         o.Run,
		Hooks:       string(o.Hooks),
	}
	// A list that does not apply is absent from the line.
	if len(volumes) > 0 {
		entry.Volumes = volumes
	}
	return entry, nil
}

// fill adds the fields of an end entry.
func (r Result) fill(kind Kind, entry *state.AuditEntry) error {
	switch {
	case !r.Outcome.fits(kind):
		return &FieldError{Field: "outcome"}
	case !r.ExitClass.Valid() && (kind != KindRun && kind != KindExec || r.ExitClass < 0 || r.ExitClass > 255):
		return &FieldError{Field: "exit_class"}
	case r.Duration < 0:
		return &FieldError{Field: "duration_ms"}
	case r.Error != "" && !validCode(string(r.Error)):
		return &FieldError{Field: "error"}
	case r.ExitStatus != nil && (kind != KindRun && kind != KindExec || *r.ExitStatus < 0 || *r.ExitStatus > 255):
		return &FieldError{Field: "exit_status"}
	}
	skipped, err := names("skipped_hooks", r.SkippedHooks, validHook)
	if err != nil {
		return err
	}
	entry.Outcome = string(r.Outcome)
	entry.ExitClass = new(int(r.ExitClass))
	entry.DurationMS = new(r.Duration.Milliseconds())
	if r.Error != "" {
		code, err := json.Marshal(string(r.Error))
		if err != nil {
			return &FieldError{Field: "error"}
		}
		entry.Error = code
	}
	if r.ExitStatus != nil {
		entry.ExitStatus = new(*r.ExitStatus)
	}
	if len(skipped) > 0 {
		entry.SkippedHooks = skipped
	}
	return nil
}

// names returns a copy of a list whose every name has the form of its
// kind. The copy is never nil, so that an empty list is written as one.
func names(field string, list []string, valid func(string) bool) ([]string, error) {
	checked := make([]string, 0, len(list))
	for _, name := range list {
		if !valid(name) {
			return nil, &FieldError{Field: field}
		}
		checked = append(checked, name)
	}
	return checked, nil
}

// shorten returns the line of the entry. A line of more than
// script.MaxAuditLine bytes is shortened by cutting the lists of the
// entry from their ends: the last name of the list that takes the most
// bytes is dropped, again and again, until the line fits. Lists of a
// similar size are so cut to a similar size, and no list is emptied while
// another one is long.
func shorten(entry state.AuditEntry) ([]byte, error) {
	lists := []*[]string{&entry.Servers, &entry.Services, &entry.SkippedHooks, &entry.Volumes}
	sizes := make([]int, len(lists))
	for n, list := range lists {
		sizes[n] = listSize(*list)
	}
	for {
		line, err := entry.Line()
		if err != nil {
			return nil, err
		}
		over := len(line) - script.MaxAuditLine
		if over <= 0 {
			return line, nil
		}
		for over > 0 {
			largest := 0
			for n := range lists {
				if sizes[n] > sizes[largest] {
					largest = n
				}
			}
			if sizes[largest] == 0 {
				// Every list is empty. The other fields have bounded lengths
				// that stay below the limit, so this point is not reached.
				return nil, &script.AuditLineError{Reason: script.LineLong}
			}
			list := lists[largest]
			last := len(*list) - 1
			dropped := len((*list)[last]) + 3
			*list = (*list)[:last]
			sizes[largest] -= dropped
			over -= dropped
		}
	}
}

// listSize returns the number of bytes that the names of a list take in a
// line: each name with its two quotes and one comma. A name holds only
// characters that a JSON text holds as they are.
func listSize(list []string) int {
	size := 0
	for _, name := range list {
		size += len(name) + 3
	}
	return size
}

func lower(c byte) bool { return c >= 'a' && c <= 'z' }
func digit(c byte) bool { return c >= '0' && c <= '9' }
func alnum(c byte) bool { return lower(c) || digit(c) || (c >= 'A' && c <= 'Z') }

// validServer reports whether s has the form of a server name: 1 to 63
// lower-case letters, digits and hyphens, beginning and ending with a
// letter or a digit.
func validServer(s string) bool {
	if len(s) < 1 || len(s) > 63 {
		return false
	}
	for i := range len(s) {
		if !lower(s[i]) && !digit(s[i]) && s[i] != '-' {
			return false
		}
	}
	return s[0] != '-' && s[len(s)-1] != '-'
}

// validVolume reports whether s has the form of a volume name: 1 to 128
// letters, digits, underscores, dots and hyphens, beginning with a letter
// or a digit.
func validVolume(s string) bool {
	if len(s) < 1 || len(s) > maxVolume || !alnum(s[0]) {
		return false
	}
	for i := range len(s) {
		if !alnum(s[i]) && s[i] != '_' && s[i] != '.' && s[i] != '-' {
			return false
		}
	}
	return true
}

// validHook reports whether s names a hook point or a hook entry: a
// lower-case letter followed by at most 62 lower-case letters, digits,
// underscores and hyphens, or such a name of a hook point followed by the
// position of an entry without a name, as in "post-build[2]".
func validHook(s string) bool {
	name, position := s, ""
	if open := strings.IndexByte(s, '['); open >= 0 {
		if s[len(s)-1] != ']' {
			return false
		}
		name, position = s[:open], s[open+1:len(s)-1]
		if len(position) < 1 || len(position) > 9 || position[0] == '0' {
			return false
		}
		for i := range len(position) {
			if !digit(position[i]) {
				return false
			}
		}
	}
	if len(name) < 1 || len(name) > 63 || !lower(name[0]) {
		return false
	}
	for i := range len(name) {
		if !lower(name[i]) && !digit(name[i]) && name[i] != '_' && name[i] != '-' {
			return false
		}
	}
	return true
}

// validTask reports whether s is a task name or the hyphen that stands
// for an ad hoc command.
func validTask(s string) bool {
	return s == "-" || state.ValidName(s)
}

// validRun reports whether s has the form of a run identifier: 12
// lower-case hexadecimal characters.
func validRun(s string) bool {
	if len(s) != 12 {
		return false
	}
	for i := range len(s) {
		if !digit(s[i]) && (s[i] < 'a' || s[i] > 'f') {
			return false
		}
	}
	return true
}

// validCode reports whether s has the form of an error code: two or more
// parts joined by dots, each a lower-case letter followed by lower-case
// letters, digits and underscores, of at most 64 characters in all.
func validCode(s string) bool {
	if len(s) > maxCode {
		return false
	}
	parts, start := 0, 0
	for i := 0; i <= len(s); i++ {
		if i < len(s) && s[i] != '.' {
			if !lower(s[i]) && (i == start || !digit(s[i]) && s[i] != '_') {
				return false
			}
			continue
		}
		if i == start {
			return false
		}
		parts++
		start = i + 1
	}
	return parts >= 2
}

// validToolVersion reports whether s has the form of a version of
// starshift: 1 to 64 letters, digits, dots, hyphens and plus signs,
// beginning with a letter or a digit.
func validToolVersion(s string) bool {
	if len(s) < 1 || len(s) > maxToolVersion || !alnum(s[0]) {
		return false
	}
	for i := range len(s) {
		if !alnum(s[i]) && s[i] != '.' && s[i] != '-' && s[i] != '+' {
			return false
		}
	}
	return true
}

// validIdentity reports whether s can name an operator or an account: 1
// to 128 bytes of valid text, in which every character is visible. White
// space, control characters and characters that only direct the display
// of a text are refused, so that the value is one word in a line.
func validIdentity(s string) bool {
	if len(s) < 1 || len(s) > maxIdentity || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsGraphic(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}
