package secret

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// maxJSONDepth is the number of levels of objects and arrays that a JSON
// document may span.
const maxJSONDepth = 10000

// The faults of a content that is no JSON document as SCT-007 takes it.
// Each follows the words "the content of <source>". None holds a byte of
// the content.
const (
	jsonInvalid  = "is not one valid JSON document in UTF-8"
	jsonRepeated = "is a JSON document in which an object repeats a key"
	jsonTooDeep  = "is a JSON document with more than 10000 levels of objects and arrays"
)

// jsonKind is the kind of a JSON value.
type jsonKind int

// The kinds of JSON values. jsonNothing stands for no value.
const (
	jsonNothing jsonKind = iota
	jsonString
	jsonNumber
	jsonBoolean
	jsonObject
	jsonArray
	jsonNull
)

// String names the kind for a message.
func (k jsonKind) String() string {
	switch k {
	case jsonString:
		return "a string"
	case jsonNumber:
		return "a number"
	case jsonBoolean:
		return "a boolean"
	case jsonObject:
		return "an object"
	case jsonArray:
		return "an array"
	case jsonNull:
		return "null"
	}
	return "nothing"
}

// selection is the value that a JSON Pointer selects in a document.
type selection struct {
	// kind is the kind of the value, and jsonNothing when the pointer
	// selects nothing.
	kind jsonKind
	// text holds the content of a string after JSON unescaping.
	text []byte
}

// parsePointer returns the reference tokens of a JSON Pointer as RFC 6901
// defines it, each with its escapes replaced. It reports false for a text
// that is no JSON Pointer.
func parsePointer(pointer string) ([]string, bool) {
	if pointer == "" {
		return nil, true
	}
	if pointer[0] != '/' {
		return nil, false
	}
	tokens := strings.Split(pointer[1:], "/")
	for i, token := range tokens {
		for j := 0; j < len(token); j++ {
			if token[j] == '~' && (j+1 == len(token) || (token[j+1] != '0' && token[j+1] != '1')) {
				return nil, false
			}
		}
		// The order matters: "~01" stands for "~1".
		tokens[i] = strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
	}
	return tokens, true
}

// isIndex reports whether a reference token names the element of an array
// at the given place: the digits of the place without a leading zero. The
// token "-" names the place after the last element, where nothing is.
func isIndex(token string, place int) bool {
	if token == "" || len(token) > 9 || (len(token) > 1 && token[0] == '0') {
		return false
	}
	index := 0
	for i := range len(token) {
		if token[i] < '0' || token[i] > '9' {
			return false
		}
		index = index*10 + int(token[i]-'0')
	}
	return index == place
}

// selectJSON reads a content as one JSON document and returns the value
// that the reference tokens of a JSON Pointer select in it. The whole
// document is checked, also outside the selected value: it is valid JSON
// as RFC 8259 defines it, in UTF-8, no object repeats a key at any depth,
// and no string holds half of a surrogate pair. The fault is one of the
// fixed texts above, and empty for a document that is valid.
func selectJSON(content []byte, tokens []string) (selection, string) {
	if !utf8.Valid(content) {
		return selection{}, jsonInvalid
	}
	r := &jsonReader{data: content}
	r.space()
	if !r.value(tokens, true, 0) {
		if r.fault == "" {
			r.fault = jsonInvalid
		}
		return selection{}, r.fault
	}
	r.space()
	if r.pos != len(r.data) {
		return selection{}, jsonInvalid
	}
	return r.found, ""
}

// jsonReader reads one JSON document.
type jsonReader struct {
	data []byte
	pos  int
	// found is the value that the pointer selects.
	found selection
	// fault is the fault of the document, where it is another one than
	// jsonInvalid.
	fault string
}

// space passes over white space.
func (r *jsonReader) space() {
	for r.pos < len(r.data) {
		switch r.data[r.pos] {
		case ' ', '\t', '\n', '\r':
			r.pos++
		default:
			return
		}
	}
}

// take passes over the byte c and reports whether it was there.
func (r *jsonReader) take(c byte) bool {
	if r.pos < len(r.data) && r.data[r.pos] == c {
		r.pos++
		return true
	}
	return false
}

// value reads one value. tokens are the reference tokens that remain, and
// onPath states that the value lies on the path of the pointer: with no
// token left it is the selected value. It reports false for a document
// that is not valid.
func (r *jsonReader) value(tokens []string, onPath bool, depth int) bool {
	if r.pos >= len(r.data) {
		return false
	}
	selected := onPath && len(tokens) == 0
	switch c := r.data[r.pos]; {
	case c == '{':
		if selected {
			r.found = selection{kind: jsonObject}
		}
		return r.object(tokens, onPath, depth)
	case c == '[':
		if selected {
			r.found = selection{kind: jsonArray}
		}
		return r.array(tokens, onPath, depth)
	case c == '"':
		text, ok := r.text(selected)
		if ok && selected {
			r.found = selection{kind: jsonString, text: text}
		}
		return ok
	case c == '-' || (c >= '0' && c <= '9'):
		if selected {
			r.found = selection{kind: jsonNumber}
		}
		return r.number()
	case c == 't' || c == 'f':
		if selected {
			r.found = selection{kind: jsonBoolean}
		}
		return r.word("true") || r.word("false")
	case c == 'n':
		if selected {
			r.found = selection{kind: jsonNull}
		}
		return r.word("null")
	}
	return false
}

// object reads an object, whose opening brace is the next byte.
func (r *jsonReader) object(tokens []string, onPath bool, depth int) bool {
	if depth >= maxJSONDepth {
		r.fault = jsonTooDeep
		return false
	}
	r.pos++
	r.space()
	if r.take('}') {
		return true
	}
	keys := map[string]struct{}{}
	for {
		if r.pos >= len(r.data) || r.data[r.pos] != '"' {
			return false
		}
		name, ok := r.text(true)
		if !ok {
			return false
		}
		key := string(name)
		if _, repeated := keys[key]; repeated {
			r.fault = jsonRepeated
			return false
		}
		keys[key] = struct{}{}
		r.space()
		if !r.take(':') {
			return false
		}
		r.space()
		var rest []string
		follows := onPath && len(tokens) > 0 && tokens[0] == key
		if follows {
			rest = tokens[1:]
		}
		if !r.value(rest, follows, depth+1) {
			return false
		}
		r.space()
		if r.take('}') {
			return true
		}
		if !r.take(',') {
			return false
		}
		r.space()
	}
}

// array reads an array, whose opening bracket is the next byte.
func (r *jsonReader) array(tokens []string, onPath bool, depth int) bool {
	if depth >= maxJSONDepth {
		r.fault = jsonTooDeep
		return false
	}
	r.pos++
	r.space()
	if r.take(']') {
		return true
	}
	for place := 0; ; place++ {
		var rest []string
		follows := onPath && len(tokens) > 0 && isIndex(tokens[0], place)
		if follows {
			rest = tokens[1:]
		}
		if !r.value(rest, follows, depth+1) {
			return false
		}
		r.space()
		if r.take(']') {
			return true
		}
		if !r.take(',') {
			return false
		}
		r.space()
	}
}

// word reads one of the literal names.
func (r *jsonReader) word(name string) bool {
	if len(r.data)-r.pos < len(name) || string(r.data[r.pos:r.pos+len(name)]) != name {
		return false
	}
	r.pos += len(name)
	return true
}

// digits passes over decimal digits and returns their number.
func (r *jsonReader) digits() int {
	start := r.pos
	for r.pos < len(r.data) && r.data[r.pos] >= '0' && r.data[r.pos] <= '9' {
		r.pos++
	}
	return r.pos - start
}

// number reads a number.
func (r *jsonReader) number() bool {
	r.take('-')
	// A zero stands alone before the fraction: no number has a leading
	// zero.
	if !r.take('0') && r.digits() == 0 {
		return false
	}
	if r.take('.') && r.digits() == 0 {
		return false
	}
	if r.take('e') || r.take('E') {
		if !r.take('+') {
			r.take('-')
		}
		if r.digits() == 0 {
			return false
		}
	}
	return true
}

// text reads a string, whose opening quote is the next byte, and returns
// its content after unescaping when keep is true. The content is a new
// sequence of bytes.
func (r *jsonReader) text(keep bool) ([]byte, bool) {
	r.pos++
	var content []byte
	if keep {
		content = []byte{}
	}
	for r.pos < len(r.data) {
		c := r.data[r.pos]
		switch {
		case c == '"':
			r.pos++
			return content, true
		case c < 0x20:
			return nil, false
		case c != '\\':
			// The bytes up to the next quote, escape or control
			// character are taken as they are.
			start := r.pos
			for r.pos < len(r.data) && r.data[r.pos] != '"' && r.data[r.pos] != '\\' && r.data[r.pos] >= 0x20 {
				r.pos++
			}
			if keep {
				content = append(content, r.data[start:r.pos]...)
			}
		default:
			unescaped, ok := r.escape()
			if !ok {
				return nil, false
			}
			if keep {
				content = utf8.AppendRune(content, unescaped)
			}
		}
	}
	return nil, false
}

// escape reads an escape, whose backslash is the next byte, and returns
// the character that it stands for.
func (r *jsonReader) escape() (rune, bool) {
	r.pos++
	if r.pos >= len(r.data) {
		return 0, false
	}
	c := r.data[r.pos]
	r.pos++
	switch c {
	case '"', '\\', '/':
		return rune(c), true
	case 'b':
		return '\b', true
	case 'f':
		return '\f', true
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	case 'u':
		first, ok := r.hex()
		if !ok {
			return 0, false
		}
		if !utf16.IsSurrogate(first) {
			return first, true
		}
		// A surrogate stands for a character only as the first half of
		// a pair. Half a pair has no form in UTF-8, so a value with one
		// would not be the string of the document.
		if !r.take('\\') || !r.take('u') {
			return 0, false
		}
		second, ok := r.hex()
		if !ok {
			return 0, false
		}
		joined := utf16.DecodeRune(first, second)
		return joined, joined != utf8.RuneError
	}
	return 0, false
}

// hex reads four hexadecimal digits.
func (r *jsonReader) hex() (rune, bool) {
	if len(r.data)-r.pos < 4 {
		return 0, false
	}
	var value rune
	for _, c := range r.data[r.pos : r.pos+4] {
		switch {
		case c >= '0' && c <= '9':
			value = value<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			value = value<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			value = value<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	r.pos += 4
	return value, true
}
