package secret

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
)

// effectiveOf writes a configuration file into a folder of the test and
// returns the configuration and its effective form for one environment.
// The lookup of the test sets no variable.
func effectiveOf(t *testing.T, text, environment string) (*config.Config, *config.Effective) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "starshift.yaml"), []byte(text), 0o600); err != nil {
		t.Fatalf("write the configuration: got error %v, want none", err)
	}
	loaded, err := config.Load(t.Context(), config.Options{Dir: root, ToolVersion: "1.0.0"})
	if err != nil {
		t.Fatalf("load the configuration: got error %v, want none", err)
	}
	effective, err := loaded.Resolve(environment, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("resolve the environment %s: got error %v, want none", environment, err)
	}
	return loaded, effective
}

const sampleConfiguration = `version: 1
project: shop
image: registry.test/shop
servers:
  web1: 192.0.2.10
services:
  web:
    environment:
      DB_USER: { secret: db_user }
      API_KEY: { secret: api_key }
    secrets:
      - client_bundle
      - encoded
      - home_key
secrets:
  db_user:
    command: secret-store get --format json "shop/${STAGE:-production}" | tr -d '\r'
    format: json
    field: /data/username
    timeout: 2m
    pass_environment: [SECRET_STORE_TOKEN, "AWS_*"]
  api_key:
    environment: MYAPP_API_KEY
  client_bundle:
    file: ./certs/client.p12
    format: binary
  encoded:
    command: |
      printf '%s\n' "aHVudGVyMg=="
    decode: base64
  home_key:
    file: ~/.keys/shop
environments:
  staging:
    secrets:
      api_key:
        command: store get staging/api_key
      staging_only:
        environment: STAGING_ONLY
  production: {}
`

// Spec: SCT-001, SCT-004
func TestDefinitions(t *testing.T) {
	tests := []struct {
		name        string
		environment string
		want        []Definition
	}{
		{
			name:        "project_level",
			environment: "production",
			want: []Definition{
				{
					Name: "db_user", Kind: SourceCommand, Source: `secret-store get --format json "shop/${STAGE:-production}" | tr -d '\r'`,
					Format: FormatJSON, Field: "/data/username", Timeout: 2 * time.Minute, PassEnvironment: []string{"SECRET_STORE_TOKEN", "AWS_*"},
				},
				{Name: "api_key", Kind: SourceEnvironment, Source: "MYAPP_API_KEY"},
				{Name: "client_bundle", Kind: SourceFile, Source: "./certs/client.p12", Format: FormatBinary},
				// The default of the timeout is 30s, and the command is
				// the text of the block with its line feed.
				{Name: "encoded", Kind: SourceCommand, Source: "printf '%s\\n' \"aHVudGVyMg==\"\n", Base64: true, Timeout: 30 * time.Second},
				{Name: "home_key", Kind: SourceFile, Source: "~/.keys/shop"},
			},
		},
		{
			// SCT-001-2: the definition of an environment replaces the
			// one of the project as a whole.
			name:        "definition_of_an_environment",
			environment: "staging",
			want: []Definition{
				{
					Name: "db_user", Kind: SourceCommand, Source: `secret-store get --format json "shop/${STAGE:-production}" | tr -d '\r'`,
					Format: FormatJSON, Field: "/data/username", Timeout: 2 * time.Minute, PassEnvironment: []string{"SECRET_STORE_TOKEN", "AWS_*"},
				},
				{Name: "api_key", Kind: SourceCommand, Source: "store get staging/api_key", Timeout: 30 * time.Second},
				{Name: "client_bundle", Kind: SourceFile, Source: "./certs/client.p12", Format: FormatBinary},
				{Name: "encoded", Kind: SourceCommand, Source: "printf '%s\\n' \"aHVudGVyMg==\"\n", Base64: true, Timeout: 30 * time.Second},
				{Name: "home_key", Kind: SourceFile, Source: "~/.keys/shop"},
				{Name: "staging_only", Kind: SourceEnvironment, Source: "STAGING_ONLY"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, effective := effectiveOf(t, sampleConfiguration, tt.environment)
			got, err := Definitions(effective)
			if err != nil {
				t.Fatalf("Definitions: got error %v, want none", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("Definitions: got %d definitions (%+v), want %d", len(got), got, len(tt.want))
			}
			for i, want := range tt.want {
				if !reflect.DeepEqual(got[i], want) {
					t.Errorf("definition %d:\n got %+v\nwant %+v", i, got[i], want)
				}
			}
		})
	}
}

// Spec: SCT-001
func TestDefinitions_None(t *testing.T) {
	const text = "version: 1\nproject: shop\nimage: registry.test/shop\nservers:\n  web1: 192.0.2.10\nservices:\n  web: {}\n"
	_, effective := effectiveOf(t, text, config.DefaultEnvironment)
	tests := []struct {
		name      string
		effective *config.Effective
	}{
		{name: "no_key_secrets", effective: effective},
		{name: "no_configuration", effective: nil},
		{name: "no_document", effective: &config.Effective{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Definitions(tt.effective)
			if err != nil || len(got) != 0 {
				t.Errorf("Definitions: got %+v, %v, want no definition and no error", got, err)
			}
		})
	}
}

// A document that the validation did not accept gives an error and no
// definition.
//
// Spec: SCT-001
func TestDefinitions_DocumentThatIsNotValid(t *testing.T) {
	scalar := func(text string) *config.Node { return &config.Node{Kind: config.KindScalar, Text: text} }
	mapping := func(entries ...config.Entry) *config.Node {
		return &config.Node{Kind: config.KindMap, Entries: entries}
	}
	secrets := func(definition *config.Node) *config.Effective {
		return &config.Effective{Document: mapping(config.Entry{Key: "secrets", Value: mapping(config.Entry{Key: "db_password", Value: definition})})}
	}
	tests := []struct {
		name      string
		effective *config.Effective
	}{
		{name: "secrets_is_no_map", effective: &config.Effective{Document: mapping(config.Entry{Key: "secrets", Value: scalar("x")})}},
		{name: "definition_is_no_map", effective: secrets(scalar("printf value"))},
		{name: "no_source", effective: secrets(mapping(config.Entry{Key: "format", Value: scalar("text")}))},
		{
			name: "two_sources",
			effective: secrets(mapping(
				config.Entry{Key: "command", Value: scalar("printf value")}, config.Entry{Key: "file", Value: scalar("key")},
			)),
		},
		{name: "unknown_key", effective: secrets(mapping(config.Entry{Key: "command", Value: scalar("true")}, config.Entry{Key: "value", Value: scalar("literal")}))},
		{name: "unknown_format", effective: secrets(mapping(config.Entry{Key: "command", Value: scalar("true")}, config.Entry{Key: "format", Value: scalar("yaml")}))},
		{name: "unknown_decoding", effective: secrets(mapping(config.Entry{Key: "command", Value: scalar("true")}, config.Entry{Key: "decode", Value: scalar("hex")}))},
		{name: "timeout_that_is_no_duration", effective: secrets(mapping(config.Entry{Key: "command", Value: scalar("true")}, config.Entry{Key: "timeout", Value: scalar("soon")}))},
		{name: "source_that_is_a_list", effective: secrets(mapping(config.Entry{Key: "command", Value: &config.Node{Kind: config.KindList}}))},
		{
			name: "pass_environment_that_is_no_list",
			effective: secrets(mapping(
				config.Entry{Key: "command", Value: scalar("true")}, config.Entry{Key: "pass_environment", Value: scalar("PATH")},
			)),
		},
		{
			name: "pass_environment_with_a_map",
			effective: secrets(mapping(
				config.Entry{Key: "command", Value: scalar("true")},
				config.Entry{Key: "pass_environment", Value: &config.Node{Kind: config.KindList, Items: []*config.Node{mapping()}}},
			)),
		},
		{name: "key_without_a_value", effective: secrets(mapping(config.Entry{Key: "command"}))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Definitions(tt.effective)
			if err == nil || got != nil {
				t.Errorf("Definitions: got %+v, %v, want an error and no definition", got, err)
			}
		})
	}
}

// The definitions of a loaded configuration resolve: the path of a file
// is relative to the folder of the configuration file, whatever the
// current directory, and a command runs in that folder.
//
// Spec: SCT-003, CFG-038
func TestDefinitions_Resolve(t *testing.T) {
	const text = `version: 1
project: shop
image: registry.test/shop
servers:
  web1: 192.0.2.10
services:
  web:
    secrets: [signing_key, listing]
secrets:
  signing_key:
    file: ./keys/signing.pem
  listing:
    command: ls keys
    timeout: 20s
`
	loaded, effective := effectiveOf(t, text, config.DefaultEnvironment)
	writeFile(t, filepath.Join(loaded.Source.Root, "keys", "signing.pem"), []byte("content-of-the-signing-key\n"), 0o600)
	definitions, err := Definitions(effective)
	if err != nil {
		t.Fatalf("Definitions: got error %v, want none", err)
	}
	p := newProject(t)
	options := p.options(definitions...)
	options.Root = loaded.Source.Root
	options.Project, options.Environment = loaded.Project, effective.Environment
	r := NewResolver(options)
	wantValue(t, r, "signing_key", []byte("content-of-the-signing-key"))
	wantValue(t, r, "listing", []byte("signing.pem"))
	if !slices.Contains(r.commandEnvironment(definitions[1]), "STARSHIFT_PROJECT=shop") {
		t.Errorf("environment of the command: got %q, want the project name of the configuration", r.commandEnvironment(definitions[1]))
	}
}
