package secret

import (
	"bytes"
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// Spec: SCT-006
func TestProcess_Formats(t *testing.T) {
	body := strings.Repeat("artificial+line+of+a+key+that+a+test+made+up+0123456789+abcdefgh\n", 25)
	key := "-----BEGIN ARTIFICIAL TEST KEY-----\n" + body + "-----END ARTIFICIAL TEST KEY-----"
	tests := []struct {
		name    string
		kind    SourceKind
		format  Format
		base64  bool
		content string
		want    string
	}{
		{name: "text_without_a_line_ending", kind: SourceFile, content: "hunter2", want: "hunter2"},
		{name: "text_line_feed_removed", kind: SourceFile, content: "hunter2\n", want: "hunter2"},
		{name: "text_carriage_return_and_line_feed_removed", kind: SourceCommand, content: "hunter2\r\n", want: "hunter2"},
		{name: "text_second_line_feed_kept", kind: SourceCommand, content: "value\n\n", want: "value\n"},
		{name: "text_second_pair_kept", kind: SourceFile, content: "value\r\n\r\n", want: "value\r\n"},
		{name: "text_line_feed_then_carriage_return_kept", kind: SourceFile, content: "value\n\r", want: "value\n\r"},
		{name: "text_carriage_return_alone_kept", kind: SourceFile, content: "value\r", want: "value\r"},
		{name: "text_spaces_kept", kind: SourceFile, content: " value \n", want: " value "},
		{name: "text_of_a_variable_keeps_its_line_feed", kind: SourceEnvironment, content: "value\n", want: "value\n"},
		{name: "text_of_a_variable_keeps_both_bytes", kind: SourceEnvironment, content: "value\r\n", want: "value\r\n"},
		{name: "text_not_ascii", kind: SourceFile, content: "pässwörd €\n", want: "pässwörd €"},
		// SCT-006-2: a key of 27 lines ends with the last character of
		// its final line.
		{name: "text_key_of_27_lines", kind: SourceFile, content: key + "\n", want: key},
		{name: "binary_exact", kind: SourceFile, format: FormatBinary, content: "a\x00b\xff\n", want: "a\x00b\xff\n"},
		{name: "binary_line_endings_kept", kind: SourceCommand, format: FormatBinary, content: "value\r\n\n", want: "value\r\n\n"},
		{name: "binary_one_line_feed", kind: SourceCommand, format: FormatBinary, content: "\n", want: "\n"},
		{name: "base64_of_text", kind: SourceCommand, base64: true, content: "aHVudGVyMg==\n", want: "hunter2"},
		{name: "base64_gives_bytes_that_are_no_text", kind: SourceFile, base64: true, content: "AP/+", want: "\x00\xff\xfe"},
		{name: "base64_in_lines", kind: SourceFile, base64: true, content: "aHVu\ndGVy\r\nMg==\n", want: "hunter2"},
		{name: "base64_of_a_variable", kind: SourceEnvironment, base64: true, content: "aHVudGVyMg==", want: "hunter2"},
		{name: "base64_of_binary_content", kind: SourceFile, format: FormatBinary, base64: true, content: "aHVudGVyMgo=\n", want: "hunter2\n"},
		{name: "base64_of_a_field", kind: SourceCommand, format: FormatJSON, base64: true, content: `{"key":"aHVudGVyMg=="}`, want: "hunter2"},
		{name: "decoded_value_keeps_its_line_feed", kind: SourceCommand, base64: true, content: "dmFsdWUK\n", want: "value\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			definition := Definition{Name: "s", Kind: tt.kind, Source: "the-source", Format: tt.format, Base64: tt.base64}
			if tt.format == FormatJSON {
				definition.Field = "/key"
			}
			content := []byte(tt.content)
			before := bytes.Clone(content)
			got, failed := process(definition, content)
			if failed != nil {
				t.Fatalf("process: got the fault %s (%s), want a value", failed.code, failed.reason)
			}
			if string(got) != tt.want {
				t.Errorf("process: got %q, want %q", got, tt.want)
			}
			if !bytes.Equal(content, before) {
				t.Errorf("content after process: got %q, want it unchanged: %q", content, before)
			}
		})
	}
}

// Spec: SCT-006, SCT-014
func TestProcess_Faults(t *testing.T) {
	tests := []struct {
		name     string
		kind     SourceKind
		format   Format
		base64   bool
		content  string
		code     exit.Code
		mentions []string
	}{
		{name: "text_not_utf8", kind: SourceFile, content: "abc\xff", code: exit.SecretValueInvalid, mentions: []string{"UTF-8", "format: binary"}},
		{name: "text_cut_inside_a_character", kind: SourceCommand, content: "pässw\xc3", code: exit.SecretValueInvalid, mentions: []string{"UTF-8"}},
		{name: "text_with_a_nul_byte", kind: SourceFile, content: "abc\x00def", code: exit.SecretValueInvalid, mentions: []string{"NUL byte", "format: binary"}},
		{name: "text_empty", kind: SourceCommand, content: "", code: exit.SecretEmpty},
		{name: "text_line_feed_only", kind: SourceCommand, content: "\n", code: exit.SecretEmpty},
		{name: "text_pair_only", kind: SourceFile, content: "\r\n", code: exit.SecretEmpty},
		{name: "text_of_a_variable_empty", kind: SourceEnvironment, content: "", code: exit.SecretEmpty, mentions: []string{"the environment variable the-source"}},
		{name: "binary_empty", kind: SourceFile, format: FormatBinary, content: "", code: exit.SecretEmpty},
		{name: "base64_other_alphabet", kind: SourceFile, base64: true, content: "AP_-", code: exit.SecretValueInvalid, mentions: []string{"base64"}},
		{name: "base64_without_padding", kind: SourceFile, base64: true, content: "aHVudGVyMg", code: exit.SecretValueInvalid, mentions: []string{"base64", "padding"}},
		{name: "base64_with_a_space", kind: SourceFile, base64: true, content: "aHVu dGVyMg==", code: exit.SecretValueInvalid},
		{name: "base64_no_text_at_all", kind: SourceCommand, base64: true, content: "not base64!", code: exit.SecretValueInvalid},
		{name: "base64_of_nothing", kind: SourceCommand, base64: true, content: "\n", code: exit.SecretEmpty},
		{name: "base64_before_the_text_check", kind: SourceFile, base64: true, content: "aHVu\xff", code: exit.SecretValueInvalid, mentions: []string{"UTF-8"}},
		{name: "base64_of_a_field_that_is_none", kind: SourceCommand, format: FormatJSON, base64: true, content: `{"key":"***"}`, code: exit.SecretValueInvalid, mentions: []string{"base64"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			definition := Definition{Name: "s", Kind: tt.kind, Source: "the-source", Format: tt.format, Base64: tt.base64}
			if tt.format == FormatJSON {
				definition.Field = "/key"
			}
			got, failed := process(definition, []byte(tt.content))
			if failed == nil {
				t.Fatalf("process: got the value %q, want the fault %s", got, tt.code)
			}
			if got != nil {
				t.Errorf("process: got the value %q with a fault, want none", got)
			}
			checkFailure(t, failed.failure([]string{"s"}), tt.code, append(tt.mentions, "the-source")...)
		})
	}
}

// Spec: SCT-007
func TestProcess_JSON(t *testing.T) {
	const document = `{"data":{"username":"app","password":"p\nq","":"empty-key","a/b":"slash","m~n":"tilde","~1":"escaped","list":["zero","one",{"deep":"two"}],"01":"leading-zero","-":"hyphen"},"top":"level"}`
	tests := []struct {
		name    string
		content string
		field   string
		want    string
	}{
		// SCT-007-1.
		{name: "escaped_line_feed", content: `{"data":{"username":"app","password":"p\nq"}}`, field: "/data/password", want: "p\nq"},
		{name: "other_field_of_the_same_document", content: document, field: "/data/username", want: "app"},
		{name: "top_level", content: document, field: "/top", want: "level"},
		{name: "whole_document", content: ` "a string alone" `, field: "", want: "a string alone"},
		{name: "empty_key", content: document, field: "/data/", want: "empty-key"},
		{name: "escaped_slash", content: document, field: "/data/a~1b", want: "slash"},
		{name: "escaped_tilde", content: document, field: "/data/m~0n", want: "tilde"},
		{name: "tilde_then_one", content: document, field: "/data/~01", want: "escaped"},
		{name: "element_of_an_array", content: document, field: "/data/list/1", want: "one"},
		{name: "first_element", content: document, field: "/data/list/0", want: "zero"},
		{name: "below_an_array", content: document, field: "/data/list/2/deep", want: "two"},
		{name: "key_with_a_leading_zero", content: document, field: "/data/01", want: "leading-zero"},
		{name: "key_that_is_a_hyphen", content: document, field: "/data/-", want: "hyphen"},
		{name: "nothing_trimmed", content: `{"k":"  value\n\n"}`, field: "/k", want: "  value\n\n"},
		{name: "every_escape", content: `{"k":"\"\\\/\b\f\n\r\tAä€"}`, field: "/k", want: "\"\\/\b\f\n\r\tAä€"},
		{name: "surrogate_pair", content: `{"k":"😀 😀"}`, field: "/k", want: "😀 😀"},
		{name: "escaped_nul", content: `{"k":"a\u0000b"}`, field: "/k", want: "a\x00b"},
		{name: "character_written_directly", content: `{"k":"pässwörd 😀"}`, field: "/k", want: "pässwörd 😀"},
		{name: "white_space_around", content: " \t\r\n{ \"k\" :\n\"v\" } \n", field: "/k", want: "v"},
		{name: "trailing_line_feed_of_the_document", content: "{\"k\":\"v\"}\n", field: "/k", want: "v"},
		{name: "key_written_with_an_escape", content: `{"k":"v"}`, field: "/k", want: "v"},
		{name: "other_values_of_every_kind", content: `{"n":-1.5e+10,"z":0,"t":true,"f":false,"x":null,"o":{},"a":[],"k":"v"}`, field: "/k", want: "v"},
		{name: "same_key_in_different_objects", content: `{"a":{"k":"1"},"b":{"k":"2"},"c":[{"k":"3"},{"k":"4"}]}`, field: "/b/k", want: "2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			definition := Definition{Name: "db_user", Kind: SourceCommand, Source: "the-source", Format: FormatJSON, Field: tt.field}
			got, failed := process(definition, []byte(tt.content))
			if failed != nil {
				t.Fatalf("process: got the fault %s (%s), want a value", failed.code, failed.reason)
			}
			if string(got) != tt.want {
				t.Errorf("process: got %q, want %q", got, tt.want)
			}
		})
	}
}

// Spec: SCT-007, SCT-014
func TestProcess_JSONFaults(t *testing.T) {
	deep := strings.Repeat("[", maxJSONDepth+1) + strings.Repeat("]", maxJSONDepth+1)
	tests := []struct {
		name     string
		content  string
		field    string
		code     exit.Code
		mentions []string
	}{
		// SCT-007-2.
		{name: "pointer_selects_nothing", content: `{"data":{"username":"app","password":"p\nq"}}`, field: "/data/token", code: exit.SecretFieldMissing, mentions: []string{"/data/token", "selects nothing"}},
		{name: "pointer_below_a_string", content: `{"data":"text"}`, field: "/data/token", code: exit.SecretFieldMissing},
		{name: "pointer_past_the_array", content: `{"list":["a"]}`, field: "/list/1", code: exit.SecretFieldMissing},
		{name: "pointer_after_the_last_element", content: `{"list":["a"]}`, field: "/list/-", code: exit.SecretFieldMissing},
		{name: "index_with_a_leading_zero", content: `{"list":["a","b"]}`, field: "/list/01", code: exit.SecretFieldMissing},
		{name: "index_that_is_no_number", content: `{"list":["a","b"]}`, field: "/list/first", code: exit.SecretFieldMissing},
		{name: "index_with_a_sign", content: `{"list":["a","b"]}`, field: "/list/+1", code: exit.SecretFieldMissing},
		{name: "index_beyond_every_array", content: `{"list":["a","b"]}`, field: "/list/99999999999999999999", code: exit.SecretFieldMissing},
		{name: "key_in_another_letter_case", content: `{"Key":"v"}`, field: "/key", code: exit.SecretFieldMissing},
		{name: "text_that_is_no_pointer", content: `{"key":"v"}`, field: "key", code: exit.SecretFieldMissing, mentions: []string{"no JSON Pointer"}},
		{name: "pointer_with_a_wrong_escape", content: `{"a~2":"v"}`, field: "/a~2", code: exit.SecretFieldMissing, mentions: []string{"no JSON Pointer"}},
		// SCT-007-3.
		{name: "number", content: `{"port":5432}`, field: "/port", code: exit.SecretFieldNotString, mentions: []string{"/port", "a number"}},
		{name: "boolean", content: `{"on":true}`, field: "/on", code: exit.SecretFieldNotString, mentions: []string{"a boolean"}},
		{name: "object", content: `{"data":{"k":"v"}}`, field: "/data", code: exit.SecretFieldNotString, mentions: []string{"an object"}},
		{name: "array", content: `{"list":["v"]}`, field: "/list", code: exit.SecretFieldNotString, mentions: []string{"an array"}},
		{name: "null", content: `{"k":null}`, field: "/k", code: exit.SecretFieldNotString, mentions: []string{"null"}},
		{name: "whole_document_is_an_object", content: `{"k":"v"}`, field: "", code: exit.SecretFieldNotString},
		// SCT-007-4.
		{name: "repeated_key", content: `{"a":"1","a":"2"}`, field: "/a", code: exit.SecretValueInvalid, mentions: []string{"repeats a key"}},
		{name: "repeated_key_at_depth", content: `{"a":"1","b":[{"c":{"d":1,"e":2,"d":3}}]}`, field: "/a", code: exit.SecretValueInvalid, mentions: []string{"repeats a key"}},
		{name: "repeated_key_written_with_an_escape", content: `{"a":"1","a":"2"}`, field: "/a", code: exit.SecretValueInvalid, mentions: []string{"repeats a key"}},
		{name: "not_json", content: `hunter2`, field: "/a", code: exit.SecretValueInvalid, mentions: []string{"JSON document"}},
		{name: "empty", content: ``, field: "/a", code: exit.SecretValueInvalid},
		{name: "white_space_only", content: " \n", field: "/a", code: exit.SecretValueInvalid},
		{name: "two_documents", content: `{"a":"1"} {"a":"2"}`, field: "/a", code: exit.SecretValueInvalid},
		{name: "text_after_the_document", content: `{"a":"1"} x`, field: "/a", code: exit.SecretValueInvalid},
		{name: "cut_off", content: `{"a":"1"`, field: "/a", code: exit.SecretValueInvalid},
		{name: "trailing_comma", content: `{"a":"1",}`, field: "/a", code: exit.SecretValueInvalid},
		{name: "single_quotes", content: `{'a':'1'}`, field: "/a", code: exit.SecretValueInvalid},
		{name: "key_without_quotes", content: `{a:"1"}`, field: "/a", code: exit.SecretValueInvalid},
		{name: "comment", content: "{\"a\":\"1\"} // note", field: "/a", code: exit.SecretValueInvalid},
		{name: "line_feed_inside_a_string", content: "{\"a\":\"1\n2\"}", field: "/a", code: exit.SecretValueInvalid},
		{name: "unknown_escape", content: `{"a":"\x41"}`, field: "/a", code: exit.SecretValueInvalid},
		{name: "half_of_a_surrogate_pair", content: `{"a":"\ud83d"}`, field: "/a", code: exit.SecretValueInvalid},
		{name: "second_half_alone", content: `{"a":"\ude00"}`, field: "/a", code: exit.SecretValueInvalid},
		{name: "half_followed_by_another_character", content: `{"a":"\ud83dA"}`, field: "/a", code: exit.SecretValueInvalid},
		{name: "number_with_a_leading_zero", content: `{"a":"1","n":01}`, field: "/a", code: exit.SecretValueInvalid},
		{name: "number_without_digits_after_the_point", content: `{"a":"1","n":1.}`, field: "/a", code: exit.SecretValueInvalid},
		{name: "word_that_is_no_literal", content: `{"a":"1","n":nil}`, field: "/a", code: exit.SecretValueInvalid},
		{name: "not_utf8", content: "{\"a\":\"\xff\"}", field: "/a", code: exit.SecretValueInvalid},
		{name: "byte_order_mark", content: "\xef\xbb\xbf{\"a\":\"1\"}", field: "/a", code: exit.SecretValueInvalid},
		{name: "nested_too_deep", content: deep, field: "/0", code: exit.SecretValueInvalid, mentions: []string{"levels"}},
		{name: "empty_string_selected", content: `{"a":""}`, field: "/a", code: exit.SecretEmpty},
		{name: "larger_than_the_limit", content: `{"a":"` + strings.Repeat("x", maxContent) + `"}`, field: "/a", code: exit.SecretTooLarge, mentions: []string{"1 MiB"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			definition := Definition{Name: "db_user", Kind: SourceEnvironment, Source: "THE_SOURCE", Format: FormatJSON, Field: tt.field}
			got, failed := process(definition, []byte(tt.content))
			if failed == nil {
				t.Fatalf("process: got the value %q, want the fault %s", got, tt.code)
			}
			checkFailure(t, failed.failure([]string{"db_user"}), tt.code, append(tt.mentions, "db_user", "THE_SOURCE")...)
		})
	}
}

// A document at the limit of the depth is read.
//
// Spec: SCT-007
func TestSelectJSON_AtTheLimitOfTheDepth(t *testing.T) {
	content := strings.Repeat("[", maxJSONDepth-1) + `"deep"` + strings.Repeat("]", maxJSONDepth-1)
	tokens := slices.Repeat([]string{"0"}, maxJSONDepth-1)
	found, wrong := selectJSON([]byte(content), tokens)
	if wrong != "" || found.kind != jsonString || string(found.text) != "deep" {
		t.Errorf("selectJSON: got %s %q and the fault %q, want the string deep", found.kind, found.text, wrong)
	}
}

func TestParsePointer(t *testing.T) {
	tests := []struct {
		name    string
		pointer string
		want    []string
		valid   bool
	}{
		{name: "empty", pointer: "", valid: true},
		{name: "one_token", pointer: "/a", want: []string{"a"}, valid: true},
		{name: "several_tokens", pointer: "/data/username", want: []string{"data", "username"}, valid: true},
		{name: "empty_token", pointer: "/", want: []string{""}, valid: true},
		{name: "empty_tokens", pointer: "//a/", want: []string{"", "a", ""}, valid: true},
		{name: "escapes", pointer: "/a~1b/m~0n/~01/~10", want: []string{"a/b", "m~n", "~1", "/0"}, valid: true},
		{name: "no_leading_slash", pointer: "a/b"},
		{name: "tilde_at_the_end", pointer: "/a~"},
		{name: "tilde_before_another_character", pointer: "/a~2b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, valid := parsePointer(tt.pointer)
			if valid != tt.valid || !slices.Equal(got, tt.want) {
				t.Errorf("parsePointer(%q): got %q, %t, want %q, %t", tt.pointer, got, valid, tt.want, tt.valid)
			}
		})
	}
}

// The decoding takes what the usual encoder writes.
//
// Spec: SCT-006
func TestProcess_Base64OfEveryLength(t *testing.T) {
	for length := 1; length <= 64; length++ {
		value := pattern(length)
		encoded := base64.StdEncoding.EncodeToString(value)
		definition := Definition{Name: "s", Kind: SourceFile, Source: "the-source", Format: FormatBinary, Base64: true}
		got, failed := process(definition, []byte(encoded+"\n"))
		if failed != nil || !bytes.Equal(got, value) {
			t.Errorf("process of the base64 form of %d bytes: got %d bytes and a fault: %t, want the bytes", length, len(got), failed != nil)
		}
	}
}
