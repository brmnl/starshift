package secret

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// marker is a value that a test made up and that occurs nowhere else.
const sourceMarker = "MARKER-artificial-7d2f91c4-b6e0-made-up-by-a-test"

// sourceMarkerForms returns the forms in which the marker is searched for.
func sourceMarkerForms() [][]byte {
	raw := []byte(sourceMarker)
	return [][]byte{
		raw,
		[]byte(base64.StdEncoding.EncodeToString(raw)),
		[]byte(base64.RawURLEncoding.EncodeToString(raw)),
		[]byte(hex.EncodeToString(raw)),
		[]byte(strings.ToUpper(hex.EncodeToString(raw))),
	}
}

// holdsSourceMarker reports whether a text holds a form of the marker.
func holdsSourceMarker(text []byte) bool {
	return slices.ContainsFunc(sourceMarkerForms(), func(form []byte) bool { return bytes.Contains(text, form) })
}

// The marker test: after each resolution that succeeds and each one that
// fails, the value of the source is in no text of an error in any form
// that the package fmt gives it, in no warning, in no rendering of the
// value, of the report or of the resolver, and in no file of the folders
// of the test other than the source file itself. A secret command that
// prints the marker on its standard error and fails is among the cases.
//
// Spec: SCT-014, SCT-027, SCT-030, SEC-027
func TestResolve_MarkerValueAppearsNowhere(t *testing.T) {
	fromVariable := func(name, text string) Definition {
		return Definition{Name: name, Kind: SourceCommand, Source: text, PassEnvironment: []string{"MARKER", "MARKER_ENCODED"}, Timeout: time.Minute}
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(sourceMarker))
	tests := []struct {
		name string
		// prepare returns the definition of the secret s and the files
		// that are its source, which hold the marker.
		prepare func(p *project) (Definition, []string)
		// code is the code of the failure, and empty for a resolution
		// that succeeds.
		code exit.Code
		// value is the value of a resolution that succeeds.
		value string
	}{
		{
			name: "variable",
			prepare: func(p *project) (Definition, []string) {
				p.set("API_KEY", sourceMarker)
				return Definition{Kind: SourceEnvironment, Source: "API_KEY"}, nil
			},
			value: sourceMarker,
		},
		{
			name: "file",
			prepare: func(p *project) (Definition, []string) {
				return Definition{Kind: SourceFile, Source: "key"}, []string{p.write("key", []byte(sourceMarker+"\n"), 0o600)}
			},
			value: sourceMarker,
		},
		{
			name: "binary_file",
			prepare: func(p *project) (Definition, []string) {
				return Definition{Kind: SourceFile, Source: "key", Format: FormatBinary}, []string{p.write("key", []byte("\x00"+sourceMarker+"\xff"), 0o600)}
			},
			value: "\x00" + sourceMarker + "\xff",
		},
		{
			name: "command",
			prepare: func(*project) (Definition, []string) {
				return fromVariable("s", `printf '%s\n' "$MARKER"; echo "$MARKER" >&2`), nil
			},
			value: sourceMarker,
		},
		{
			name: "field_of_a_document",
			prepare: func(p *project) (Definition, []string) {
				document := `{"data":{"password":"` + sourceMarker + `","` + sourceMarker + `":"` + sourceMarker + `-other"}}`
				return Definition{Kind: SourceFile, Source: "document.json", Format: FormatJSON, Field: "/data/password"},
					[]string{p.write("document.json", []byte(document), 0o600)}
			},
			value: sourceMarker,
		},
		{
			name: "decoded_value",
			prepare: func(*project) (Definition, []string) {
				definition := fromVariable("s", `printf '%s\n' "$MARKER_ENCODED"`)
				definition.Base64 = true
				return definition, nil
			},
			value: sourceMarker,
		},
		{
			// The case that SEC-027 names.
			name: "command_prints_the_marker_on_standard_error_and_fails",
			prepare: func(*project) (Definition, []string) {
				return fromVariable("s", `echo "access denied for $MARKER" >&2; exit 3`), nil
			},
			code: exit.SecretCommandFailed,
		},
		{
			name: "command_prints_the_marker_on_both_streams_and_fails",
			prepare: func(*project) (Definition, []string) {
				return fromVariable("s", `printf '%s' "$MARKER"; echo "$MARKER" >&2; exit 1`), nil
			},
			code: exit.SecretCommandFailed,
		},
		{
			name: "command_prints_the_marker_and_times_out",
			prepare: func(*project) (Definition, []string) {
				definition := fromVariable("s", `printf '%s' "$MARKER"; echo "$MARKER" >&2; exec sleep 30`)
				definition.Timeout = 500 * time.Millisecond
				return definition, nil
			},
			code: exit.SecretCommandTimeout,
		},
		{
			name: "command_prints_the_marker_and_too_much",
			prepare: func(*project) (Definition, []string) {
				return fromVariable("s", `while :; do printf '%s%4096s' "$MARKER" x; done`), nil
			},
			code: exit.SecretTooLarge,
		},
		{
			name: "command_prints_the_marker_and_bytes_that_are_no_text",
			prepare: func(*project) (Definition, []string) {
				return fromVariable("s", `printf '%s\377' "$MARKER"`), nil
			},
			code: exit.SecretValueInvalid,
		},
		{
			name: "file_open_to_others",
			prepare: func(p *project) (Definition, []string) {
				return Definition{Kind: SourceFile, Source: "key"}, []string{p.write("key", []byte(sourceMarker), 0o644)}
			},
			code: exit.SecretFilePermissions,
		},
		{
			name: "file_larger_than_the_limit",
			prepare: func(p *project) (Definition, []string) {
				content := append([]byte(sourceMarker), bytes.Repeat([]byte("x"), maxContent)...)
				return Definition{Kind: SourceFile, Source: "key"}, []string{p.write("key", content, 0o600)}
			},
			code: exit.SecretTooLarge,
		},
		{
			name: "file_with_a_nul_byte",
			prepare: func(p *project) (Definition, []string) {
				return Definition{Kind: SourceFile, Source: "key"}, []string{p.write("key", []byte(sourceMarker+"\x00"+sourceMarker), 0o600)}
			},
			code: exit.SecretValueInvalid,
		},
		{
			name: "file_that_is_no_base64",
			prepare: func(p *project) (Definition, []string) {
				return Definition{Kind: SourceFile, Source: "key", Base64: true}, []string{p.write("key", []byte(sourceMarker+"!"), 0o600)}
			},
			code: exit.SecretValueInvalid,
		},
		{
			name: "document_that_is_not_valid",
			prepare: func(p *project) (Definition, []string) {
				p.set("DOCUMENT", `{"password":"`+sourceMarker+`",`+sourceMarker+`}`)
				return Definition{Kind: SourceEnvironment, Source: "DOCUMENT", Format: FormatJSON, Field: "/password"}, nil
			},
			code: exit.SecretValueInvalid,
		},
		{
			name: "document_that_repeats_a_key",
			prepare: func(p *project) (Definition, []string) {
				p.set("DOCUMENT", `{"`+sourceMarker+`":"`+sourceMarker+`","`+sourceMarker+`":"again"}`)
				return Definition{Kind: SourceEnvironment, Source: "DOCUMENT", Format: FormatJSON, Field: "/password"}, nil
			},
			code: exit.SecretValueInvalid,
		},
		{
			name: "field_that_is_missing",
			prepare: func(p *project) (Definition, []string) {
				p.set("DOCUMENT", `{"`+sourceMarker+`":"`+sourceMarker+`"}`)
				return Definition{Kind: SourceEnvironment, Source: "DOCUMENT", Format: FormatJSON, Field: "/password"}, nil
			},
			code: exit.SecretFieldMissing,
		},
		{
			name: "field_that_is_no_string",
			prepare: func(p *project) (Definition, []string) {
				p.set("DOCUMENT", `{"password":["`+sourceMarker+`"],"`+sourceMarker+`":1}`)
				return Definition{Kind: SourceEnvironment, Source: "DOCUMENT", Format: FormatJSON, Field: "/password"}, nil
			},
			code: exit.SecretFieldNotString,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			p.set("MARKER", sourceMarker)
			p.set("MARKER_ENCODED", encoded)
			definition, sources := tt.prepare(p)
			definition.Name = "s"
			r := p.resolver(definition)

			report, err := r.Resolve(t.Context(), "s")
			if err != nil {
				t.Fatalf("Resolve: got error %v, want none", err)
			}
			var texts bytes.Buffer
			value, resolved := r.Value("s")
			switch {
			case tt.code == "":
				if !resolved || len(report.Failures) != 0 || string(value.Reveal()) != tt.value {
					t.Fatalf("Resolve: got resolved %t and %d failures, want the value of the source", resolved, len(report.Failures))
				}
			case resolved || len(report.Failures) != 1 || report.Failures[0].Err.Code != tt.code:
				t.Fatalf("Resolve: got resolved %t and the failures %+v, want the failure %s", resolved, report.Failures, tt.code)
			default:
				texts.WriteString(renderings(report.Failures[0].Err))
			}

			// Everything that the caller receives, in every form that a
			// formatting function gives it.
			serialised, err := json.Marshal(map[string]any{"value": value, "report": report})
			if err != nil {
				t.Fatalf("serialise the value and the report: got error %v, want none", err)
			}
			texts.Write(serialised)
			for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
				fmt.Fprintf(&texts, "\n"+verb+"\n"+verb+"\n"+verb+"\n"+verb+"\n"+verb, value, &value, report, r, *r)
				for _, failure := range report.Failures {
					fmt.Fprintf(&texts, "\n"+verb+"\n"+verb, failure, failure.Err)
				}
			}
			texts.WriteString(strings.Join(report.Unfiltered, "\n"))
			if holdsSourceMarker(texts.Bytes()) {
				t.Errorf("texts of the resolution: got the marker value in them, want it in no error, warning or rendering")
			}

			// Every file of the folders of the test, except the source.
			base := filepath.Dir(p.root)
			err = filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
				if err != nil || !entry.Type().IsRegular() || slices.Contains(sources, path) {
					return err
				}
				content, err := os.ReadFile(path) //nolint:gosec // The file lies in a temporary directory of the test.
				if err != nil {
					return err
				}
				if holdsSourceMarker(content) || holdsSourceMarker([]byte(path)) {
					t.Errorf("file %s: got the marker value in it, want it in no file other than the source", path)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("search the folders of the test: got error %v, want none", err)
			}
		})
	}
}
