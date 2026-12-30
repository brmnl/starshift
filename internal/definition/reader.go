package definition

import (
	"fmt"
	"strconv"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/size"
)

// The words of a boolean in an effective configuration.
const (
	wordTrue  = "true"
	wordFalse = "false"
)

// reader reads the values of one map of an effective configuration. The
// configuration is valid, so every value has the form of its key; a value
// that has not is noted as the one error of the reader, which wraps
// ErrNotValid, and the reader goes on with the zero value.
type reader struct {
	// path is the key path of the map, such as "services.web". It is
	// empty for the top-level map.
	path string
	// err is the first value that has not the form of its key.
	err error
}

// invalid returns the error for a key of the map that does not hold what
// the validation guarantees. An empty key names the map itself.
func (r *reader) invalid(key, rule string) error {
	path := r.path
	switch {
	case path == "":
		path = key
	case key != "":
		path += "." + key
	}
	return fmt.Errorf("%w: %s %s", ErrNotValid, path, rule)
}

// fail notes a key that does not hold what the validation guarantees.
func (r *reader) fail(key, rule string) {
	if r.err == nil {
		r.err = r.invalid(key, rule)
	}
}

// below returns the reader of the map under a key of the map.
func (r *reader) below(key string) *reader {
	return &reader{path: r.path + "." + key}
}

// take notes the error of the reader of a map below.
func (r *reader) take(sub *reader) {
	if r.err == nil {
		r.err = sub.err
	}
}

// child returns the value under a key of a map, or nil when n is no map
// or holds no such key.
func child(n *config.Node, key string) *config.Node {
	if n == nil || n.Kind != config.KindMap {
		return nil
	}
	if entry, found := n.Entry(key); found {
		return entry.Value
	}
	return nil
}

// word returns the scalar under a key, or an empty string for a key
// without a value.
func (r *reader) word(holder *config.Node, key string) string {
	held := child(holder, key)
	switch {
	case held == nil:
		return ""
	case held.Kind != config.KindScalar:
		r.fail(key, "is no scalar")
		return ""
	}
	return held.Text
}

// required returns the scalar under a key that has a value in every valid
// effective configuration: the file gives it, or its built-in default.
func (r *reader) required(holder *config.Node, key string) string {
	text := r.word(holder, key)
	if text == "" {
		r.fail(key, "has no value")
	}
	return text
}

// flag returns the boolean under a key, and false for a key without a
// value.
func (r *reader) flag(holder *config.Node, key string) bool {
	switch text := r.word(holder, key); text {
	case wordTrue:
		return true
	case wordFalse, "":
		return false
	}
	r.fail(key, "is neither true nor false")
	return false
}

// number returns the integer under a key, and zero for a key without a
// value.
func (r *reader) number(holder *config.Node, key string) int64 {
	text := r.word(holder, key)
	if text == "" {
		return 0
	}
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		r.fail(key, "is no integer")
		return 0
	}
	return number
}

// count returns the small integer under a key, and zero for a key without
// a value. A value that does not fit 32 bits is refused, so that the
// result fits an int on every platform.
func (r *reader) count(holder *config.Node, key string) int {
	text := r.word(holder, key)
	if text == "" {
		return 0
	}
	number, err := strconv.ParseInt(text, 10, 32)
	if err != nil {
		r.fail(key, "is no integer of 32 bits")
		return 0
	}
	return int(number)
}

// period returns the duration under a key. A key without a value gives
// zero, unless the key has a value in every valid effective configuration.
func (r *reader) period(holder *config.Node, key string, always bool) Duration {
	text := r.word(holder, key)
	if text == "" {
		if always {
			r.fail(key, "has no value")
		}
		return 0
	}
	parsed, err := duration.Parse(text)
	if err != nil || parsed < 0 || parsed%time.Millisecond != 0 {
		r.fail(key, "is no duration")
		return 0
	}
	return Duration(parsed)
}

// size returns the size in bytes under a key, and zero for a key without
// a value.
func (r *reader) size(holder *config.Node, key string) int64 {
	text := r.word(holder, key)
	if text == "" {
		return 0
	}
	bytes, err := size.Parse(text)
	if err != nil || bytes < 0 {
		r.fail(key, "is no size")
		return 0
	}
	return bytes
}

// list returns the scalars of the list under a key, and nil for a key
// without a value.
func (r *reader) list(holder *config.Node, key string) []string {
	held := child(holder, key)
	if held == nil {
		return nil
	}
	if held.Kind != config.KindList {
		r.fail(key, "is no list")
		return nil
	}
	texts := make([]string, 0, len(held.Items))
	for _, item := range held.Items {
		if item.Kind != config.KindScalar {
			r.fail(key, "holds an entry that is no scalar")
			return nil
		}
		texts = append(texts, item.Text)
	}
	return texts
}

// strings returns the map of scalars under a key, and nil for a key
// without a value.
func (r *reader) strings(holder *config.Node, key string) map[string]string {
	held := child(holder, key)
	if held == nil {
		return nil
	}
	if held.Kind != config.KindMap {
		r.fail(key, "is no map")
		return nil
	}
	values := make(map[string]string, len(held.Entries))
	for _, entry := range held.Entries {
		if entry.Value.Kind != config.KindScalar {
			r.fail(key+"."+entry.Key, "is no scalar")
			return nil
		}
		values[entry.Key] = entry.Value.Text
	}
	return values
}

// command returns the arguments of a command or an entry point
// (docs/spec/08-services.md, SVC-004): a list as it is written, one
// argument per element, and a string split into its arguments. It returns
// nil for a key without a value. An empty list is returned as such where
// it has a meaning: it removes the entry point of the image.
func (r *reader) command(holder *config.Node, key string, emptyAllowed bool) []string {
	held := child(holder, key)
	if held == nil {
		return nil
	}
	var arguments []string
	switch held.Kind {
	case config.KindScalar:
		arguments = splitCommand(held.Text)
		if len(arguments) == 0 {
			r.fail(key, "holds no argument")
			return nil
		}
		return arguments
	case config.KindList:
		arguments = r.list(holder, key)
	case config.KindMap:
		r.fail(key, "is neither a string nor a list")
		return nil
	}
	switch {
	case len(arguments) > 0:
		return arguments
	case emptyAllowed:
		return []string{}
	}
	r.fail(key, "is an empty list")
	return nil
}
