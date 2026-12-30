package secret

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/exit"
)

// documentThrough returns a JSON document in which the reference tokens
// lead to the given leaf, written as JSON.
func documentThrough(tokens []string, leaf string) []byte {
	document := leaf
	for _, token := range slices.Backward(tokens) {
		key, err := json.Marshal(token)
		if err != nil {
			// A token that the encoder does not take leads nowhere.
			return []byte("{}")
		}
		document = "{" + string(key) + ":" + document + "}"
	}
	return []byte(document)
}

// faultsOf returns every fault that the processing of a definition can
// report, whatever the content is: the faults of contents that the test
// builds so that each kind of fault occurs.
func faultsOf(definition Definition, large []byte) []fault {
	contents := [][]byte{
		nil, []byte("\n"), []byte("\xff"), []byte("\x00"), []byte("!"), []byte("{"), []byte(`{"a":1,"a":2}`),
		[]byte(strings.Repeat("[", maxJSONDepth+1)), large,
	}
	if tokens, ok := parsePointer(definition.Field); ok {
		for _, leaf := range []string{`"!"`, `""`, "1", "true", "null", "{}", "[]"} {
			contents = append(contents, documentThrough(tokens, leaf))
		}
		if len(tokens) > 0 {
			// A document in which the pointer selects nothing, and
			// documents with an array on the way.
			contents = append(contents, []byte("{}"), []byte("[]"), []byte(`"!"`), documentThrough(tokens[:len(tokens)-1], "[]"))
			for _, leaf := range []string{`"!"`, `""`, "1", "true", "null", "{}", "[]"} {
				contents = append(contents, documentThrough(tokens[:len(tokens)-1], "["+leaf+"]"))
			}
		}
	}
	var faults []fault
	for _, content := range contents {
		if _, failed := process(definition, content); failed != nil {
			faults = append(faults, *failed)
		}
	}
	return faults
}

// sameFault reports whether two faults have the same texts.
func sameFault(a, b fault) bool {
	return a.code == b.code && a.reason == b.reason && a.cause == b.cause && a.command == b.command && slices.Equal(a.next, b.next)
}

// FuzzProcess checks the processing of the content of a source for every
// format, with and without the decoding (SCT-006, SCT-007): it gives a
// value of one byte or more, or a fault, and never both. The value is
// what the format states. A fault is one of the faults that the
// definition can have whatever the content is, so no fault holds a part
// of the content.
//
// Spec: SCT-006, SCT-007, SCT-014
func FuzzProcess(f *testing.F) {
	seeds := []struct {
		content string
		kind    uint8
		format  uint8
		field   string
		decode  bool
	}{
		{content: "hunter2\n", kind: 1},
		{content: "hunter2\r\n", kind: 3},
		{content: "value\n\n", kind: 1},
		{content: "value\n", kind: 2},
		{content: "", kind: 1},
		{content: "abc\xff", kind: 3},
		{content: "abc\x00def", kind: 3},
		{content: "a\x00b\xff\n", kind: 3, format: 1},
		{content: "aHVudGVyMg==\n", kind: 1, decode: true},
		{content: "aHVu\ndGVyMg==", kind: 3, decode: true},
		{content: "not base64!", kind: 1, decode: true},
		{content: `{"data":{"username":"app","password":"p\nq"}}`, kind: 1, format: 2, field: "/data/password"},
		{content: `{"data":{"username":"app","password":"p\nq"}}`, kind: 1, format: 2, field: "/data/token"},
		{content: `{"port":5432}`, kind: 1, format: 2, field: "/port"},
		{content: `{"a":"1","a":"2"}`, kind: 1, format: 2, field: "/a"},
		{content: `{"list":["a",{"k":"dg=="}]}`, kind: 3, format: 2, field: "/list/1/k", decode: true},
		{content: `"alone"`, kind: 2, format: 2, field: ""},
		{content: `{"a~b/c":"v"}`, kind: 2, format: 2, field: "/a~0b~1c"},
		{content: `{"k":"😀"}`, kind: 1, format: 2, field: "/k"},
		{content: `{"k":"v"}`, kind: 1, format: 2, field: "k"},
	}
	for _, seed := range seeds {
		f.Add([]byte(seed.content), seed.kind, seed.format, seed.field, seed.decode)
	}
	large := bytes.Repeat([]byte(" "), maxContent+1)
	f.Fuzz(func(t *testing.T, content []byte, kind, format uint8, field string, decode bool) {
		definition := Definition{
			Name: "s", Kind: SourceKind(kind%3) + SourceCommand, Source: "the-source",
			Format: Format(format % 3), Base64: decode,
		}
		if definition.Format == FormatJSON {
			definition.Field = field
		}
		before := bytes.Clone(content)
		value, failed := process(definition, content)
		if !bytes.Equal(content, before) {
			t.Fatalf("content after process: got a changed content, want it unchanged")
		}
		if failed != nil {
			if value != nil {
				t.Errorf("process: got a value and the fault %s, want one of the two", failed.code)
			}
			if _, declared := exit.LookupCode(failed.code); !declared || !strings.HasPrefix(string(failed.code), "secret.") {
				t.Errorf("code of the fault: got %q, want a declared code of a secret", failed.code)
			}
			possible := faultsOf(definition, large)
			if !slices.ContainsFunc(possible, func(other fault) bool { return sameFault(*failed, other) }) {
				t.Errorf("fault of the content %q: got %s: %q, want one of the faults that do not depend on the content", content, failed.code, failed.reason)
			}
			return
		}
		if len(value) == 0 {
			t.Fatalf("process: got a value of zero bytes and no fault, want the fault %s", exit.SecretEmpty)
		}

		// What the format gives, before the decoding.
		formatted := value
		if decode {
			formatted = undecoded(t, definition, content, value)
		}
		switch definition.Format {
		case FormatBinary:
			if !bytes.Equal(formatted, content) {
				t.Errorf("binary: got %q, want the exact content %q", formatted, content)
			}
		case FormatText:
			if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
				t.Errorf("text: got a value for the content %q, want a fault: the content is no text", content)
			}
			if !bytes.HasPrefix(content, formatted) {
				t.Fatalf("text: got %q of the content %q, want the start of the content", formatted, content)
			}
			removed := string(content[len(formatted):])
			if removed != "" && removed != "\n" && removed != "\r\n" {
				t.Errorf("text: got %q of the content %q, want the content without at most one line ending", formatted, content)
			}
			if definition.Kind == SourceEnvironment && removed != "" {
				t.Errorf("text of a variable: got %q of %q, want nothing removed", formatted, content)
			}
			if definition.Kind != SourceEnvironment && removed == "" && bytes.HasSuffix(content, []byte("\n")) {
				t.Errorf("text: got the content %q unchanged, want one line ending removed", content)
			}
		case FormatJSON:
			want, kind := selectedByTheLibrary(t, content, field)
			if kind != jsonString {
				t.Errorf("json: got a value for the field %q of %q, want none: the library finds %s there", field, content, kind)
			} else if string(formatted) != want {
				t.Errorf("json: got %q for the field %q of %q, want %q", formatted, field, content, want)
			}
		}
	})
}

// undecoded returns the text that the format gave before it was decoded
// as base64, and checks that the value is what the text decodes to.
func undecoded(t *testing.T, definition Definition, content, value []byte) []byte {
	t.Helper()
	plain := definition
	plain.Base64 = false
	formatted, failed := process(plain, content)
	if failed != nil && failed.code != exit.SecretEmpty {
		t.Fatalf("process without the decoding: got the fault %s, want the text that was decoded", failed.code)
	}
	if failed != nil {
		t.Fatalf("process with the decoding: got a value of an empty text, want the fault %s", exit.SecretEmpty)
	}
	want, err := base64.StdEncoding.DecodeString(string(formatted))
	if err != nil || !bytes.Equal(value, want) {
		t.Errorf("decoding of %q: got %q, want %q (error of the library: %v)", formatted, value, want, err)
	}
	return formatted
}

// selectedByTheLibrary returns what a JSON Pointer selects in a document
// as the package encoding/json reads it: the kind of the value and, for
// a string, its content.
func selectedByTheLibrary(t *testing.T, content []byte, pointer string) (string, jsonKind) {
	t.Helper()
	tokens, ok := parsePointer(pointer)
	if !ok {
		return "", jsonNothing
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		t.Fatalf("the library reads %q: got error %v, want a document, because the package accepted it", content, err)
	}
	for _, token := range tokens {
		switch holder := document.(type) {
		case map[string]any:
			member, found := holder[token]
			if !found {
				return "", jsonNothing
			}
			document = member
		case []any:
			index, err := strconv.Atoi(token)
			if err != nil || index < 0 || index >= len(holder) || strconv.Itoa(index) != token {
				return "", jsonNothing
			}
			document = holder[index]
		default:
			return "", jsonNothing
		}
	}
	switch value := document.(type) {
	case string:
		return value, jsonString
	case json.Number:
		return "", jsonNumber
	case bool:
		return "", jsonBoolean
	case map[string]any:
		return "", jsonObject
	case []any:
		return "", jsonArray
	}
	return "", jsonNull
}

// repeatsKey reports whether an object of a JSON document that the
// library accepts repeats a key, at any depth.
func repeatsKey(content []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(content))
	// keys holds the keys of each open object, and nil for an array.
	var keys []map[string]bool
	// isKey states for each open object whether the next string is a key.
	var isKey []bool
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) || err != nil {
			return false
		}
		top := len(keys) - 1
		switch value := token.(type) {
		case json.Delim:
			switch value {
			case '{':
				keys, isKey = append(keys, map[string]bool{}), append(isKey, true)
				continue
			case '[':
				keys, isKey = append(keys, nil), append(isKey, false)
				continue
			}
			keys, isKey = keys[:top], isKey[:top]
			top--
		case string:
			if top >= 0 && keys[top] != nil && isKey[top] {
				if keys[top][value] {
					return true
				}
				keys[top][value] = true
				isKey[top] = false
				continue
			}
		}
		// A value ended: the next string of its object is a key.
		if top >= 0 && keys[top] != nil {
			isKey[top] = true
		}
	}
}

// FuzzSelectJSON compares the reader of JSON documents with the package
// encoding/json (SCT-007): it accepts only what the library accepts, it
// refuses a document that the library accepts only for a key that an
// object repeats, for half of a surrogate pair or for bytes that are no
// UTF-8, and in a document that both accept the pointer selects the same
// value.
//
// Spec: SCT-007
func FuzzSelectJSON(f *testing.F) {
	seeds := []struct{ content, pointer string }{
		{content: `{"data":{"username":"app","password":"p\nq"}}`, pointer: "/data/password"},
		{content: `{"a":"1","a":"2"}`, pointer: "/a"},
		{content: `{"a":{"b":[1,2,{"c":"d"}]}}`, pointer: "/a/b/2/c"},
		{content: `[["x"],{"":"empty"},-0.5e-3,true,false,null]`, pointer: "/1/"},
		{content: `"ä😀\n"`, pointer: ""},
		{content: `{"a":1,"a":2}`, pointer: "/a"},
		{content: `{"a":"\ud83d"}`, pointer: "/a"},
		{content: ` {"k" : "v"} `, pointer: "/k"},
		{content: `{"a~b/c":"v","01":"w"}`, pointer: "/a~0b~1c"},
		{content: `{"a":01}`, pointer: "/a"},
		{content: `{"a":"1"} {"a":"2"}`, pointer: "/a"},
		{content: "{\"a\":\"\xff\"}", pointer: "/a"},
		{content: `[[[[[[[[[["deep"]]]]]]]]]]`, pointer: "/0/0/0/0/0/0/0/0/0/0"},
	}
	for _, seed := range seeds {
		f.Add([]byte(seed.content), seed.pointer)
	}
	f.Fuzz(func(t *testing.T, content []byte, pointer string) {
		tokens, ok := parsePointer(pointer)
		if !ok {
			tokens = nil
			pointer = ""
		}
		found, wrong := selectJSON(content, tokens)
		accepted := json.Valid(content)
		if wrong != "" {
			if found.kind != jsonNothing || found.text != nil {
				t.Errorf("selectJSON(%q): got the fault %q and a value, want one of the two", content, wrong)
			}
			// Without an escaped character and in UTF-8, only a repeated
			// key makes the reader stricter than the library.
			if accepted && utf8.Valid(content) && !bytes.Contains(content, []byte(`\u`)) && !repeatsKey(content) {
				t.Errorf("selectJSON(%q): got the fault %q, want a document: the library accepts it and no object repeats a key", content, wrong)
			}
			if wrong == jsonRepeated && accepted && !repeatsKey(content) {
				t.Errorf("selectJSON(%q): got a repeated key, want none: the library finds none", content)
			}
			return
		}
		if !accepted {
			t.Fatalf("selectJSON(%q): got a document, want a fault: the library does not accept it", content)
		}
		if !utf8.Valid(content) {
			t.Fatalf("selectJSON(%q): got a document, want a fault: the content is no UTF-8", content)
		}
		if repeatsKey(content) {
			t.Fatalf("selectJSON(%q): got a document, want a fault: an object repeats a key", content)
		}
		if found.kind != jsonString && found.text != nil {
			t.Errorf("selectJSON(%q): got a text for %s, want one for a string only", content, found.kind)
		}
		if !utf8.Valid(found.text) {
			t.Errorf("selectJSON(%q): got a string that is no UTF-8, want UTF-8", content)
		}
		want, kind := selectedByTheLibrary(t, content, pointer)
		if found.kind != kind {
			t.Errorf("selectJSON(%q, %q): got %s, want %s as the library finds it", content, pointer, found.kind, kind)
		}
		if kind == jsonString && string(found.text) != want {
			t.Errorf("selectJSON(%q, %q): got the string %q, want %q", content, pointer, found.text, want)
		}
	})
}
