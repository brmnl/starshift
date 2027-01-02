package config

import (
	"bytes"
	"encoding/json"
	"flag"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/tools/jsonschema"
)

// publishedFile returns the path of the published schema of the format
// version 1.
func publishedFile() string {
	return filepath.Join("..", "..", filepath.FromSlash(jsonschema.Directory), "config-v1.schema.json")
}

// published returns the published schema that the definitions of this
// version generate, with a validator that reads it.
func published(tb testing.TB) ([]byte, *jsonschema.Validator) {
	tb.Helper()
	document, supported, err := PublishedSchema(FormatVersion)
	if err != nil || !supported {
		tb.Fatalf("PublishedSchema(%d): got %t and the error %v, want the schema", FormatVersion, supported, err)
	}
	validator, err := jsonschema.NewValidator(document)
	if err != nil {
		tb.Fatalf("read the schema: got error %v, want a schema that the validator of the tests reads", err)
	}
	return document, validator
}

// asEditor returns a value as JSON in the way in which an editor reads a
// file: a plain scalar has the type that the core schema of YAML 1.2 gives
// it.
func asEditor(tb testing.TB, n *Node) string {
	tb.Helper()
	var read func(n *Node) any
	read = func(n *Node) any {
		switch n.Kind {
		case KindMap:
			m := map[string]any{}
			for _, e := range n.Entries {
				m[e.Key] = read(e.Value)
			}
			return m
		case KindList:
			items := []any{}
			for _, item := range n.Items {
				items = append(items, read(item))
			}
			return items
		case KindScalar:
		}
		switch text := n.Text; {
		case n.Style != StylePlain:
			return text
		case slices.Contains([]string{"", "~", "null", "Null", "NULL"}, text):
			return nil
		case slices.Contains([]string{"true", "True", "TRUE"}, text):
			return true
		case slices.Contains([]string{"false", "False", "FALSE"}, text):
			return false
		case decimalFault(text) == "":
			return json.Number(text)
		case regexp.MustCompile(`^([-+]?[0-9]+|0x[0-9a-fA-F]+|0o[0-7]+|[-+]?(\.[0-9]+|[0-9]+(\.[0-9]*)?)([eE][-+]?[0-9]+)?|[-+]?\.(inf|Inf|INF)|\.(nan|NaN|NAN))$`).MatchString(text):
			// Another number, whose value no rule of a valid file needs.
			return 7.5
		}
		return n.Text
	}
	document, err := json.Marshal(read(n))
	if err != nil {
		tb.Fatalf("write the document as JSON: got error %v, want none", err)
	}
	return string(document)
}

// Spec: CFG-046, DST-036
func TestPublishedSchema_File(t *testing.T) {
	want, _ := published(t)
	if flag.Lookup(updateFlag).Value.String() == "true" {
		if err := os.WriteFile(publishedFile(), want, 0o600); err != nil {
			t.Fatalf("write the schema file: got error %v, want none", err)
		}
	}
	got, err := os.ReadFile(publishedFile())
	if err != nil {
		t.Fatalf("read the schema file: got error %v, want the file; run the test with -update to write it", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is stale: it differs from what the definitions of the configuration generate; run go test ./internal/config -run TestPublishedSchema_File -update", publishedFile())
	}
	var head struct {
		ID      string `json:"$id"`
		Dialect string `json:"$schema"`
	}
	if err := json.Unmarshal(got, &head); err != nil {
		t.Fatalf("decode the schema file: got error %v, want none", err)
	}
	if head.ID != "https://github.com/brmnl/starshift/releases/latest/download/config-v1.schema.json" || head.Dialect != jsonschema.Dialect {
		t.Errorf("identifier and dialect: got %q and %q, want the address of the schema and %q", head.ID, head.Dialect, jsonschema.Dialect)
	}
}

// Spec: CFG-046
func TestPublishedSchema_OfAnotherVersion(t *testing.T) {
	for _, version := range []int{-1, 0, FormatVersion + 1} {
		if document, supported, err := PublishedSchema(version); supported || err != nil || document != nil {
			t.Errorf("PublishedSchema(%d): got %d bytes, %t and the error %v, want none and false", version, len(document), supported, err)
		}
	}
	if versions := PublishedVersions(); !slices.Equal(versions, []int{FormatVersion}) {
		t.Errorf("PublishedVersions: got %v, want the format version", versions)
	}
}

// Spec: CFG-046, DST-036
func TestMeanings_DescribeEveryKey(t *testing.T) {
	keys := map[string]bool{}
	for _, path := range newSchema().paths {
		if path != topLevel {
			keys[path] = true
		}
	}
	defaults := map[string]builtin{}
	for _, row := range builtins() {
		defaults[row.path] = row
	}
	described := map[string]bool{}
	for _, m := range meanings() {
		switch {
		case !keys[m.path]:
			t.Errorf("description of %s: got a row, want none for a path that is no key", m.path)
		case described[m.path]:
			t.Errorf("description of %s: got two rows, want one", m.path)
		case !strings.HasSuffix(m.text, ".") || m.unset != "" && !strings.HasSuffix(m.unset, "."):
			t.Errorf("description of %s: got %q and %q, want sentences", m.path, m.text, m.unset)
		}
		described[m.path] = true
		row := defaults[m.path]
		if fixed := row.text != "" || row.empty != 0; fixed == (m.unset != "") {
			t.Errorf("description of %s: got %q for what applies without the key, want a text exactly where the key has no fixed default", m.path, m.unset)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(keys)) {
		if !described[path] {
			t.Errorf("description of %s: got none, want a row in the table of descriptions", path)
		}
	}
}

// Every key of the schema has a description, and the keys that have a
// fixed default have it as a value of the form of the key.
//
// Spec: CFG-046
func TestPublishedSchema_DescribesEveryProperty(t *testing.T) {
	document, _ := published(t)
	var root map[string]any
	if err := json.Unmarshal(document, &root); err != nil {
		t.Fatalf("decode the schema: got error %v, want none", err)
	}
	var walk func(schema map[string]any, path string)
	walk = func(schema map[string]any, path string) {
		if text, _ := schema["description"].(string); text == "" && !strings.Contains(path, "anyOf") {
			t.Errorf("description at %s: got none, want one", path)
		}
		if preset, has := schema["default"]; has {
			// The schema without its default accepts the default.
			bare := maps.Clone(schema)
			encoded, err := json.Marshal(bare)
			if err != nil {
				t.Fatalf("encode the schema at %s: got error %v, want none", path, err)
			}
			validator, err := jsonschema.NewValidator(encoded)
			if err != nil {
				t.Fatalf("read the schema at %s: got error %v, want none", path, err)
			}
			value, err := json.Marshal(preset)
			if err != nil {
				t.Fatalf("encode the default at %s: got error %v, want none", path, err)
			}
			if problems := validator.Validate(value); len(problems) > 0 {
				t.Errorf("default at %s: got %s, which its schema refuses: %q", path, value, problems)
			}
		}
		for _, keyword := range []string{"properties", "patternProperties"} {
			members, _ := schema[keyword].(map[string]any)
			for name, member := range members {
				walk(member.(map[string]any), path+"."+name)
			}
		}
		for _, keyword := range []string{"items", "additionalProperties"} {
			if below, isSchema := schema[keyword].(map[string]any); isSchema {
				walk(below, path+"."+keyword)
			}
		}
		alternatives, _ := schema["anyOf"].([]any)
		for _, alternative := range alternatives {
			below := alternative.(map[string]any)
			for _, keyword := range []string{"properties", "items", "additionalProperties"} {
				switch value := below[keyword].(type) {
				case map[string]any:
					if keyword != "properties" {
						walk(value, path+"."+keyword)
						continue
					}
					for name, member := range value {
						walk(member.(map[string]any), path+"."+name)
					}
				}
			}
		}
	}
	walk(root, "$")
}

// documentAt returns the text of a file that holds a value at a key path of
// the index, in the base configuration or in the entry of an environment.
func documentAt(path, text string, inEnvironment bool) string {
	replaced := strings.NewReplacer(
		"<hook point>", "pre-switch", "<address>", `"registry.example.com:5000"`, "x-<name>", "x-note", "<name>", "web", "[]", ".[]",
	).Replace(strings.ReplaceAll(path, "registry.additional.<address>", "registry.additional.@"))
	parts := strings.Split(replaced, ".")
	if inEnvironment {
		parts = append([]string{keyEnvironments, "staging"}, parts...)
	}
	for _, part := range slices.Backward(parts) {
		if part == "[]" {
			text = "[" + text + "]"
			continue
		}
		text = "{" + strings.ReplaceAll(part, "@", `"registry.example.com:5000"`) + ": " + text + "}"
	}
	return text
}

// What the validator accepts as the structure of a file is accepted by the
// schema: every key with values of every kind, in the base configuration
// and in the entry of an environment.
//
// Spec: CFG-046
func TestPublishedSchema_AcceptsWhatTheValidatorAccepts(t *testing.T) {
	_, validator := published(t)
	index := newSchema()
	values := []string{
		`null`, `~`, `""`, `true`, `"true"`, `false`, `"false"`, `yes`, `"no"`, `"off"`, `0`, `1`, `"1"`, `8080`, `"8080"`, `65536`, `-1`, `1.5`, `"1.5"`, `007`, `"0400"`, `"0444"`,
		`1e3`, `0x1F`, `.inf`, `30s`, `1m30s`, `90m`, `0s`, `100ms`, `"5s"`, `512MiB`, `64m`, `"1GiB"`, `50%`, `"200-399"`, `1.2`, `1.2.3`,
		`"${VALUE}"`, `a$$b`, `web`, `public`, `loopback`, `unlimited`, `ALL`, `NET_RAW`, `SYS_NICE`, `privileged`, `auto`, `internal`, `files`, `max`, `always`,
		`on-failure:3`, `SIGTERM`, `GET`, `tcp`, `bind`, `text`, `base64`, `commit`, `linux/arm64`, `json-file`, `stop-first`, `release`, `default`, `info`, `host`, `/srv/data`, `./file.pem`,
		`example.com`, `192.0.2.10`, `10.0.0.0/8`, `"2001:db8::1"`, `https://ca.example.com/directory`, `admin@example.com`, `X-Request-Id`, `type=gha`,
		`registry.example.com/team/app`, `registry.example.com/team/app:1.4`, `registry.example.com/team/app@sha256:` + strings.Repeat("ab", 32),
		`data:/var/lib/data`, `exec web -- bin/console`, `/data/username`,
		`[]`, `{}`, `[a]`, `["a", 1]`, `[1, 2]`, `[null]`, `["${VALUE}"]`, `[10.0.0.1]`, `[a, b, c, d, e]`, `{secret: db_password}`, `{secret: "${VALUE}"}`, `{secret: null}`, `{secret: a, other: b}`,
		`{a: b}`, `{A_B: 1}`, `{A: {secret: b}}`, `{A: null}`, `{A: true}`, `{web: {A: b}}`, `{max-size: 10m, max-file: 3}`,
	}
	// A reference is checked when its value is known, and "$$" stands for
	// one "$": such a value is accepted where the validator takes what the
	// substitution can give.
	stands := map[string][]string{
		"${VALUE}": {"1", "a", "true", "30s", "512MiB", "50%", "web", "public", "tcp", "/srv/data", "192.0.2.10", "default", "ALL", "always", "SIGTERM", "GET"},
		"$$":       {"$"},
	}
	takes := func(path, text string, inEnvironment bool) (*Node, bool) {
		file := documentAt(path, text, inEnvironment)
		root, diags := Parse(testFile, []byte(file))
		if root == nil || len(diags) > 0 {
			t.Fatalf("Parse(%s): got %v, want a document", file, diags)
		}
		s := &structure{report: &report{file: testFile}, schema: index}
		s.file(top(root))
		s.report.environments(top(root))
		// The header of a file is checked apart from the structure.
		if f := index.top.member(path); f != nil && f.key != nil && f.key.early {
			s.check(top(root).member(root.Entries[0]), f)
		}
		return root, len(s.report.diags) == 0
	}
	accepted := map[string]int{}
	for _, path := range slices.Sorted(maps.Values(index.paths)) {
		if path == topLevel {
			continue
		}
		for _, inEnvironment := range []bool{false, true} {
			if inEnvironment && (strings.HasPrefix(path, keyEnvironments) || strings.HasPrefix(path, extensionPrefix) || notPerEnvironment(strings.Split(path, ".")[0]) != "") {
				continue
			}
			for _, text := range values {
				// Beside null, an entry takes what the base takes.
				if inEnvironment && !strings.Contains(text, "null") && text != "~" && text != "{}" {
					continue
				}
				root, taken := takes(path, text, inEnvironment)
				for written, given := range stands {
					taken = taken && (!strings.Contains(text, written) || slices.ContainsFunc(given, func(value string) bool {
						_, ok := takes(path, strings.ReplaceAll(text, written, value), inEnvironment)
						return ok
					}))
				}
				if !taken {
					continue
				}
				accepted[path]++
				// The header is completed: the validator reports a missing
				// key at another place.
				document := strings.TrimPrefix(asEditor(t, root), "{")
				if path != keyVersion {
					document = `"version": 1, ` + document
				}
				if path != keyProject {
					document = `"project": "shop", ` + document
				}
				if problems := validator.Validate([]byte("{" + document)); len(problems) > 0 {
					t.Errorf("schema on %s: got %q, want it to accept what the validator accepts", documentAt(path, text, inEnvironment), problems)
				}
			}
		}
		if accepted[path] == 0 {
			t.Errorf("values of %s: got none that the validator accepts, want at least one among the values of this test", path)
		}
	}
}

// Spec: CFG-046
func TestPublishedSchema_OnTheConfigurationsOfTheGoldenTests(t *testing.T) {
	_, validator := published(t)
	folder, names := fixtures(t)
	valid := 0
	for _, name := range names {
		text, err := fs.ReadFile(folder, name)
		if err != nil {
			t.Fatalf("read %s: got error %v, want none", name, err)
		}
		golden, _ := validate(t, name, string(text))
		root, diags := Parse(name, text)
		if strings.Contains(golden, "  [") || root == nil || len(diags) > 0 {
			continue
		}
		valid++
		if problems := validator.Validate([]byte(asEditor(t, root))); len(problems) > 0 {
			t.Errorf("schema on %s: got %q, want it to accept a valid configuration", name, problems)
		}
	}
	if valid < 2 {
		t.Errorf("valid configurations: got %d, want those with every key among them", valid)
	}
}

// Spec: CFG-046
func TestPublishedSchema_TellsAnEditorWhatIsWrong(t *testing.T) {
	_, validator := published(t)
	const minimal = "version: 1\nproject: shop\nservers: {web-1: 192.0.2.10}\n"
	tests := []struct {
		name string
		text string
		// want is a part of a problem, or empty for a valid file.
		want string
	}{
		{name: "minimal", text: minimal + "services: {web: {}}\n"},
		{name: "reference_in_an_integer", text: minimal + "services: {web: {port: \"${PORT}\"}}\n"},
		{name: "reference_in_a_plain_scalar", text: minimal + "services:\n  web:\n    port: ${PORT}\n    init: ${INIT}\n    stop_timeout: ${STOP}\n    mem_limit: ${MEMORY}\n    replacement: ${MODE}\n"},
		{name: "number_as_a_string", text: minimal + "services: {web: {environment: {WORKERS: 4}, user: 1000}}\n"},
		{name: "extension_key", text: minimal + "services: {web: {}}\nx-anything: [1, {a: null}]\n"},
		{name: "null_in_an_environment", text: minimal + "services: {web: {port: 80}}\nenvironments: {staging: {services: {web: {port: null, health: }}}}\n"},
		{name: "no_version", text: "project: shop\n", want: `no member "version"`},
		{name: "unknown_key", text: minimal + "networks: {}\n", want: `"networks"`},
		{name: "unknown_key_of_a_service", text: minimal + "services: {web: {replicas: 2}}\n", want: `"replicas"`},
		{name: "extension_key_of_a_service", text: minimal + "services: {web: {x-note: a}}\n", want: `"x-note"`},
		{name: "null_in_the_base", text: minimal + "services: {web: {port: }}\n", want: "$.services.web.port"},
		{name: "environment_without_a_value", text: minimal + "environments: {staging: }\n", want: "$.environments.staging"},
		{name: "project_in_an_environment", text: minimal + "environments: {staging: {project: a}}\n", want: `"project"`},
		{name: "port_outside_its_range", text: minimal + "services: {web: {port: 70000}}\n", want: "$.services.web.port"},
		{name: "word_that_is_not_allowed", text: minimal + "services: {web: {replacement: rolling}}\n", want: "$.services.web.replacement"},
		{name: "duration_without_a_unit", text: minimal + "deploy: {stop_timeout: 30}\n", want: "$.deploy.stop_timeout"},
		{name: "hook_point_that_does_not_exist", text: minimal + "hooks: {before-deploy: []}\n", want: "before-deploy"},
		{name: "literal_password", text: minimal + "registry: {password: hunter2}\n", want: "$.registry.password"},
		{name: "no_host_in_a_route", text: minimal + "services: {web: {routes: [{hosts: []}]}}\n", want: "$.services.web.routes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, diags := Parse(testFile, []byte(tt.text))
			if root == nil || len(diags) > 0 {
				t.Fatalf("Parse: got %v, want a document", diags)
			}
			problems := strings.Join(validator.Validate([]byte(asEditor(t, root))), "\n")
			if tt.want == "" && problems != "" || tt.want != "" && !strings.Contains(problems, tt.want) {
				t.Errorf("schema on the file: got %q, want %q", problems, tt.want)
			}
		})
	}
}
