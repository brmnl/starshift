package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/planner"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/exit"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/pruning"
	"github.com/brmnl/starshift/internal/removal"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/tools/jsonschema"
	"github.com/brmnl/starshift/internal/version"
	"github.com/brmnl/starshift/internal/volumes"
)

const (
	// moduleRoot is the root of the repository, seen from this package.
	moduleRoot = "../.."
	// updateFlag is the flag that writes the generated files again.
	updateFlag = "update"
	// readerRule is what every schema file states for a program that reads
	// the documents.
	readerRule = "A reader ignores a member that it does not know, treats a value of an open enumeration that it does not know as unknown, and rejects a major version that it does not know."
)

// TestMain adds the flag -update to the tests of this package. When the
// test binary was started under the name of the OpenSSH client, it acts
// as a stand-in for the client instead: no test starts the client of the
// machine. Under the name of the docker program it acts as a stand-in
// for that program, which answers queries from a file of the test. Under
// the name of Git it only records that it was started.
func TestMain(m *testing.M) {
	switch name := filepath.Base(os.Args[0]); name {
	case clientProgram:
		standIn()
		return
	case programDocker:
		standInDocker()
		return
	case programGit, programShell:
		standInStarted(name)
		return
	}
	flag.Bool(updateFlag, false, "write the schema files in "+jsonschema.Directory+" again from the declaration of the documents")
	m.Run()
}

// schemaDirectory returns the folder of the published schema files.
func schemaDirectory() string {
	return filepath.Join(moduleRoot, filepath.FromSlash(jsonschema.Directory))
}

// memberTypes returns the rule of each type of a member whose values the
// Go type alone does not state.
func memberTypes() map[reflect.Type]*jsonschema.Schema {
	var outcomes []string
	for _, outcome := range output.Outcomes() {
		outcomes = append(outcomes, string(outcome))
	}
	var severities []string
	for _, severity := range static.DiagnosticSeverities() {
		severities = append(severities, string(severity))
	}
	var sources []string
	for _, source := range static.InitSources() {
		sources = append(sources, string(source))
	}
	var profiles, results, changes, confirmations []string
	for _, profile := range sshProfiles() {
		profiles = append(profiles, string(profile))
	}
	for _, result := range serverResults() {
		results = append(results, string(result))
	}
	for _, change := range trustChanges() {
		changes = append(changes, string(change))
	}
	for _, confirmation := range trustConfirmations() {
		confirmations = append(confirmations, string(confirmation))
	}
	var states, records []string
	for _, state := range lockStates() {
		states = append(states, string(state))
	}
	for _, record := range holderRecords() {
		records = append(records, string(record))
	}
	var environments, kinds, statuses, modes, reasons, gates, entries []string
	for _, environment := range state.EnvironmentStates() {
		environments = append(environments, string(environment))
	}
	for _, kind := range releaseKinds() {
		kinds = append(kinds, string(kind))
	}
	for _, status := range recordStatuses() {
		statuses = append(statuses, string(status))
	}
	for _, mode := range replacementModes() {
		modes = append(modes, string(mode))
	}
	for _, reason := range uncountedReasons() {
		reasons = append(reasons, string(reason))
	}
	for _, gate := range gateRecords() {
		gates = append(gates, string(gate))
	}
	for _, entry := range entryStates() {
		entries = append(entries, string(entry))
	}
	var findings, findingLevels []string
	for _, result := range findingResults() {
		findings = append(findings, string(result))
	}
	for _, severity := range findingSeverities() {
		findingLevels = append(findingLevels, string(severity))
	}
	var actions, planStates []string
	for _, action := range planner.Actions() {
		actions = append(actions, string(action))
	}
	for _, status := range planner.Statuses() {
		planStates = append(planStates, string(status))
	}
	var objectKinds, removalScopes, pruneKinds, volumeStates []string
	for _, state := range volumes.States() {
		volumeStates = append(volumeStates, string(state))
	}
	for _, kind := range pruning.Kinds() {
		pruneKinds = append(pruneKinds, string(kind))
	}
	for _, kind := range removal.Kinds() {
		objectKinds = append(objectKinds, string(kind))
	}
	for _, scope := range operations.RemovalScopes() {
		removalScopes = append(removalScopes, string(scope))
	}
	types := map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[pruning.Kind]():              jsonschema.Closed(pruneKinds...),
		reflect.TypeFor[volumes.State]():             jsonschema.Closed(volumeStates...),
		reflect.TypeFor[removal.Kind]():              jsonschema.Closed(objectKinds...),
		reflect.TypeFor[operations.RemovalScope]():   jsonschema.Closed(removalScopes...),
		reflect.TypeFor[planner.Action]():            jsonschema.Closed(actions...),
		reflect.TypeFor[planner.Status]():            jsonschema.Closed(planStates...),
		reflect.TypeFor[json.RawMessage]():           jsonschema.Any("The rendered definition of a service in an offline plan, or null."),
		reflect.TypeFor[output.Phase]():              jsonschema.Open("lifecycle phases"),
		reflect.TypeFor[output.StateAfter]():         jsonschema.Closed(string(output.AfterUnchanged), string(output.AfterChanged), string(output.AfterPartial), string(output.AfterUnknown)),
		reflect.TypeFor[output.ServerOutcome]():      jsonschema.Closed(string(output.ServerSucceeded), string(output.ServerUnchanged), string(output.ServerFailed), string(output.ServerPartial), string(output.ServerNotStarted), string(output.ServerUnknown)),
		reflect.TypeFor[output.ServiceOutcome]():     jsonschema.Closed(string(output.ServiceDone), string(output.ServiceFailed), string(output.ServiceNotStarted), string(output.ServiceStopped), string(output.ServiceUnknown)),
		reflect.TypeFor[findingID]():                 jsonschema.Open("identifiers of findings"),
		reflect.TypeFor[findingResult]():             jsonschema.Closed(findings...),
		reflect.TypeFor[findingSeverity]():           jsonschema.Closed(findingLevels...),
		reflect.TypeFor[output.Timestamp]():          jsonschema.DateTime(),
		reflect.TypeFor[output.Outcome]():            jsonschema.Closed(outcomes...),
		reflect.TypeFor[exit.Code]():                 jsonschema.Open("error codes"),
		reflect.TypeFor[output.WarningCode]():        jsonschema.Open("warning codes"),
		reflect.TypeFor[static.InitSource]():         jsonschema.Closed(sources...),
		reflect.TypeFor[static.DiagnosticSeverity](): jsonschema.Closed(severities...),
		reflect.TypeFor[static.DiagnosticCode]():     jsonschema.Open("codes of the diagnostics of the configuration"),
		reflect.TypeFor[sshProfile]():                jsonschema.Closed(profiles...),
		reflect.TypeFor[serverResult]():              jsonschema.Closed(results...),
		reflect.TypeFor[trustChange]():               jsonschema.Closed(changes...),
		reflect.TypeFor[trustConfirmation]():         jsonschema.Closed(confirmations...),
		reflect.TypeFor[lockState]():                 jsonschema.Closed(states...),
		reflect.TypeFor[holderRecord]():              jsonschema.Closed(records...),
		reflect.TypeFor[state.EnvironmentState]():    jsonschema.Closed(environments...),
		reflect.TypeFor[releaseKind]():               jsonschema.Closed(kinds...),
		reflect.TypeFor[recordStatus]():              jsonschema.Closed(statuses...),
		reflect.TypeFor[replacementMode]():           jsonschema.Closed(modes...),
		reflect.TypeFor[uncountedReason]():           jsonschema.Closed(reasons...),
		reflect.TypeFor[gateRecord]():                jsonschema.Closed(gates...),
		reflect.TypeFor[entryState]():                jsonschema.Closed(entries...),
		reflect.TypeFor[storedDefinition]():          jsonschema.Any("The stored definition of the service as an object, as the release record holds it, or null without --definition."),
		reflect.TypeFor[static.ShownJSON]():          jsonschema.Any("The effective configuration as an object with the keys of the configuration, or the part of it at a key path, which can be a value of any type."),
		reflect.TypeFor[static.ProvenanceJSON]():     jsonschema.Any("With --provenance an object that maps the key path of each scalar, each list and each empty map of config to its origin, otherwise null. An origin has the members kind (default, base, environment, server_environment, variable or option), file, line, anchor_line, environment, selector, variables and option; a member that does not apply is null, and variables is then empty."),
	}
	maps.Copy(types, statusMemberTypes())
	return types
}

// schemaFileOf returns the name and the content of the schema file of a
// declared document.
func schemaFileOf(t *testing.T, declaration output.Declaration) (string, []byte) {
	t.Helper()
	name, err := jsonschema.FileName(string(declaration.Schema))
	if err != nil {
		t.Fatalf("file name of the schema: got error %v, want none", err)
	}
	schema, err := jsonschema.Generate(declaration.Type, memberTypes())
	if err != nil {
		t.Fatalf("schema of %s: got error %v, want none", declaration.Schema, err)
	}
	schema.Dialect = jsonschema.Dialect
	schema.Title = string(declaration.Schema)
	schema.Description = declaration.Description + " " + readerRule
	identifier, ok := schema.Property("schema")
	if !ok {
		t.Fatalf("member schema of %s: got none, want the common members", declaration.Schema)
	}
	identifier.Description = "Schema identifier: the kind of the document and the major version of its form."
	identifier.Enum = []string{string(declaration.Schema)}
	content, err := schema.Encode()
	if err != nil {
		t.Fatalf("schema of %s: got error %v, want none", declaration.Schema, err)
	}
	return name, content
}

// publishedSchema reads the schema file of a schema identifier.
func publishedSchema(tb testing.TB, identifier string) []byte {
	tb.Helper()
	name, err := jsonschema.FileName(identifier)
	if err != nil {
		tb.Fatalf("file name of the schema: got error %v, want none", err)
	}
	content, err := fs.ReadFile(os.DirFS(schemaDirectory()), name)
	if err != nil {
		tb.Fatalf("read the schema file of %s: got error %v, want the file; run the test with -update to write it", identifier, err)
	}
	return content
}

// schemaValidators returns a validator for each declared document, read
// from its published schema file, by the schema identifier.
func schemaValidators(tb testing.TB) map[string]*jsonschema.Validator {
	tb.Helper()
	validators := map[string]*jsonschema.Validator{}
	for _, identifier := range schemas() {
		validator, err := jsonschema.NewValidator(publishedSchema(tb, string(identifier)))
		if err != nil {
			tb.Fatalf("schema file of %s: got error %v, want a schema", identifier, err)
		}
		validators[string(identifier)] = validator
	}
	return validators
}

// ownDocumentOfAFailure returns the kinds of documents that a command
// writes also when it fails, because it ran far enough to construct its
// own document.
func ownDocumentOfAFailure() []string {
	return []string{string(static.SchemaConfigValidate), string(schemaDoctor), string(schemaLockStatus), string(schemaIngressStatus), string(schemaReleases), string(operations.SchemaOperation), string(operations.SchemaRemove), string(operations.SchemaPrune), string(operations.SchemaVolumeRemove), string(schemaServerCheck), string(schemaServerSetup), string(schemaServerTrust), string(schemaStatus), string(schemaContainers)}
}

// checkDocument checks what a run wrote to standard output as a JSON
// document: exactly one document and a line feed, valid against the schema
// file of its schema identifier and without a member that the file does
// not declare, with the exit class of the process and with errors exactly
// after a failure. The kind error is written after a failure only, and a
// failure writes it unless the command writes its own document for a
// failure. It returns the schema identifier.
func checkDocument(t *testing.T, validators map[string]*jsonschema.Validator, got result) string {
	t.Helper()
	stdout := got.stdout
	if !strings.HasPrefix(stdout, "{") || !strings.HasSuffix(stdout, "}\n") {
		t.Fatalf("standard output: got %q, want one JSON document followed by a line feed", stdout)
	}
	decoded, err := jsonschema.Decode([]byte(stdout))
	if err != nil {
		t.Fatalf("standard output: got error %v, want exactly one JSON document with unique member names", err)
	}
	document, ok := decoded.(map[string]any)
	if !ok {
		t.Fatalf("standard output: got %v, want one JSON object", decoded)
	}
	if hasSequence(stdout) {
		t.Errorf("standard output: got %q, want no control sequence", stdout)
	}

	identifier, _ := document["schema"].(string)
	validator, declared := validators[identifier]
	if !declared {
		t.Fatalf("schema of the document: got %q, want one of the declared identifiers %q", document["schema"], schemas())
	}
	for _, problem := range validator.ValidateClosed([]byte(stdout)) {
		t.Errorf("document against the schema file of %s: %s", identifier, problem)
	}

	if document["exit_class"] != json.Number(strconv.Itoa(int(got.class))) {
		t.Errorf("exit_class: got %v, want the exit class of the process, %d", document["exit_class"], got.class)
	}
	errs, _ := document["errors"].([]any)
	failed, isError := got.class != exit.Success, identifier == "error/v1"
	if document["outcome"] == string(output.OutcomeExited) {
		// The command of "run" ran to its end: its exit status is that of
		// the process and no failure of starshift (CLI-028).
		failed = false
	}
	if failed != (len(errs) > 0) || (isError && !failed) || (failed && !isError && !slices.Contains(ownDocumentOfAFailure(), identifier)) {
		t.Errorf("document of a run with the exit class %d: got the kind %s with %d errors, want errors exactly after a failure, and the kind error or the document of a command that writes its own", got.class, identifier, len(errs))
	}
	for _, member := range []string{"started_at", "finished_at", "built_at"} {
		if timestamp, isSet := document[member].(string); isSet && !strings.HasSuffix(timestamp, "Z") {
			t.Errorf("%s: got %q, want a timestamp in UTC", member, timestamp)
		}
	}
	return identifier
}

// schemaFileNames returns the names of the files in the folder of the
// published schema files, in ascending order.
//
// The schemas of the configuration format lie in the same folder. They are
// no schemas of a document of the program, and the package config tests
// them.
func schemaFileNames(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(schemaDirectory())
	if err != nil {
		t.Fatalf("read the folder of the schema files: got error %v, want none", err)
	}
	var names []string
	format := regexp.MustCompile(`^config-v[0-9]+\.schema\.json$`)
	for _, entry := range entries {
		if !format.MatchString(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	return names
}

// Spec: CLI-024
func TestDocuments_Declaration(t *testing.T) {
	declared := documents()
	// The kinds that the commands write, as the documents of the commands
	// name them.
	wantByCommand := map[string][]output.Schema{
		commandConfigShow:     {"config-show/v1"},
		commandConfigValidate: {"config-validate/v1"},
		commandBuild:          {"operation/v1"},
		commandDeploy:         {"operation/v1"},
		commandDoctor:         {"doctor/v1"},
		commandInit:           {"init/v1"},
		commandLockStatus:     {"lock-status/v1"},
		commandExec:           {"operation/v1"},
		commandIngressStatus:  {"ingress-status/v1"},
		commandReleases:       {"releases/v1"},
		commandServerCheck:    {"server-check/v1"},
		commandServerSetup:    {"server-setup/v1"},
		commandRollback:       {"operation/v1"},
		commandRecover:        {"operation/v1"},
		commandRemove:         {"remove/v1"},
		commandPrune:          {"prune/v1"},
		commandVolumeRemove:   {"volume-remove/v1"},
		commandRun:            {"operation/v1"},
		commandServerTrust:    {"server-trust/v1"},
		commandStatus:         {"status/v1", "containers/v1"},
		commandVersion:        {"version/v1"},
	}
	common := reflect.TypeFor[output.Document]()

	previous := output.Schema("")
	for _, declaration := range declared {
		t.Run(label(string(declaration.Schema)), func(t *testing.T) {
			if _, err := jsonschema.FileName(string(declaration.Schema)); err != nil {
				t.Errorf("schema identifier: got %q, want the form <kind>/v<major>", declaration.Schema)
			}
			if declaration.Schema <= previous {
				t.Errorf("order: got %q after %q, want ascending order and every identifier once", declaration.Schema, previous)
			}
			if !strings.HasSuffix(declaration.Description, ".") || strings.Contains(declaration.Description, "\n") {
				t.Errorf("description: got %q, want one sentence", declaration.Description)
			}
			typ := declaration.Type
			if typ == nil || typ.Kind() != reflect.Struct {
				t.Fatalf("type: got %v, want a struct", typ)
			}
			if typ != common && (typ.NumField() == 0 || !typ.Field(0).Anonymous || typ.Field(0).Type != common) {
				t.Errorf("type %s: got a struct that does not start with the embedded common members, want them first", typ)
			}
		})
		previous = declaration.Schema
	}

	t.Run("kind_error", func(t *testing.T) {
		index := slices.IndexFunc(declared, func(d output.Declaration) bool { return d.Schema == "error/v1" })
		if index < 0 || declared[index].Type != common || output.SchemaError != "error/v1" {
			t.Errorf("declaration of error/v1: got %+v, want the common members only", declared)
		}
	})

	byIdentifier := map[output.Schema]reflect.Type{}
	for _, declaration := range declared {
		byIdentifier[declaration.Schema] = declaration.Type
	}
	for _, cmd := range commands() {
		t.Run("command_"+label(cmd.name), func(t *testing.T) {
			var got []output.Schema
			for _, declaration := range cmd.documents {
				got = append(got, declaration.Schema)
				if typ, ok := byIdentifier[declaration.Schema]; !ok || typ != declaration.Type {
					t.Errorf("document %s of the command: got the type %v in the declaration of all documents, want %v", declaration.Schema, typ, declaration.Type)
				}
			}
			if want := wantByCommand[cmd.name]; !slices.Equal(got, want) {
				t.Errorf("documents of the command: got %q, want %q", got, want)
			}
			if !cmd.accepts(globalOption(optionOutput)) && len(got) > 0 {
				t.Errorf("documents of a command that does not accept --output: got %q, want none", got)
			}
		})
	}
}

// A value that allows only null states nothing that a command writes: a
// value that can be null states its other types, or none when it can have
// any. Every published file is read, with all of its nested values.
//
// Spec: CLI-024
func TestSchemaFiles_NoValueAllowsOnlyNull(t *testing.T) {
	var onlyNull func(path string, value any) []string
	onlyNull = func(path string, value any) []string {
		var found []string
		switch value := value.(type) {
		case map[string]any:
			types, isList := value["type"].([]any)
			if value["type"] == "null" || isList && len(types) == 1 && types[0] == "null" {
				found = append(found, path)
			}
			for name, inner := range value {
				found = append(found, onlyNull(path+"."+name, inner)...)
			}
		case []any:
			for i, inner := range value {
				found = append(found, onlyNull(path+"["+strconv.Itoa(i)+"]", inner)...)
			}
		}
		return found
	}
	names := schemaFileNames(t)
	if len(names) == 0 {
		t.Fatal("published schema files: got none, want one for each declared document")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			content, err := fs.ReadFile(os.DirFS(schemaDirectory()), name)
			if err != nil {
				t.Fatalf("read the schema file: got error %v, want none", err)
			}
			var schema any
			if err := json.Unmarshal(content, &schema); err != nil {
				t.Fatalf("decode the schema file: got error %v, want none", err)
			}
			if found := onlyNull("$", schema); len(found) != 0 {
				t.Errorf("values that allow only null: got %q, want none", found)
			}
		})
	}
}

// Spec: CLI-024
func TestSchemaFiles(t *testing.T) {
	directory := schemaDirectory()
	update := flag.Lookup(updateFlag).Value.String() == "true"
	var wantNames []string
	for _, declaration := range documents() {
		name, want := schemaFileOf(t, declaration)
		wantNames = append(wantNames, name)
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(directory, name)
			if update {
				if err := os.MkdirAll(directory, 0o750); err != nil {
					t.Fatalf("create the folder of the schema files: got error %v, want none", err)
				}
				if err := os.WriteFile(file, want, 0o600); err != nil {
					t.Fatalf("write the schema file: got error %v, want none", err)
				}
			}
			got, err := fs.ReadFile(os.DirFS(directory), name)
			if err != nil {
				t.Fatalf("read the schema file: got error %v, want the file; run the test with -update to write it", err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s:\n got %s\nwant %s\nrun the test with -update to write it again", file, got, want)
			}
			if _, err := jsonschema.NewValidator(got); err != nil {
				t.Errorf("%s: got error %v, want a schema that the validator of the tests reads", file, err)
			}
		})
	}

	// One file for each kind and major version, and no other file.
	slices.Sort(wantNames)
	if gotNames := schemaFileNames(t); !slices.Equal(gotNames, wantNames) {
		t.Errorf("files in %s: got %q, want one for each declared document, %q", directory, gotNames, wantNames)
	}
}

// schemaOf reads a schema file as JSON.
func schemaOf(t *testing.T, identifier output.Schema) map[string]any {
	t.Helper()
	var schema map[string]any
	if err := json.Unmarshal(publishedSchema(t, string(identifier)), &schema); err != nil {
		t.Fatalf("decode the schema file of %s: got error %v, want none", identifier, err)
	}
	return schema
}

// propertiesOf returns the schemas of the members of an object.
func propertiesOf(t *testing.T, schema map[string]any) map[string]map[string]any {
	t.Helper()
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties of the schema: got %v, want an object", schema["properties"])
	}
	members := map[string]map[string]any{}
	for name, value := range properties {
		member, ok := value.(map[string]any)
		if !ok {
			t.Fatalf("schema of the member %s: got %v, want an object", name, value)
		}
		members[name] = member
	}
	return members
}

// checkConventions checks the schema of one value, and of every value in
// it, against the conventions for all documents.
func checkConventions(t *testing.T, path string, schema map[string]any) {
	t.Helper()
	memberName := regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	if _, isObject := schema["properties"]; isObject {
		members := propertiesOf(t, schema)
		var required []string
		list, _ := schema["required"].([]any)
		for _, entry := range list {
			name, _ := entry.(string)
			required = append(required, name)
		}
		for name, member := range members {
			place := path + "." + name
			if !memberName.MatchString(name) {
				t.Errorf("%s: got the member name %q, want lower case with underscores", place, name)
			}
			if !slices.Contains(required, name) {
				t.Errorf("%s: got a member that a document may leave out, want every member required", place)
			}
			// A size that the engine did not report is null.
			kinds, _ := member["type"].([]any)
			integer := member["type"] == "integer" || slices.Equal(kinds, []any{"integer", "null"})
			if (strings.HasSuffix(name, "_ms") || strings.HasSuffix(name, "_bytes")) && !integer {
				t.Errorf("%s: got the type %v, want an integer, or null where it can be unknown, for a duration or a size", place, member["type"])
			}
			checkConventions(t, place, member)
		}
		if len(required) != len(members) {
			t.Errorf("%s: got the required members %q for %d declared members, want each once", path, required, len(members))
		}
		if schema["additionalProperties"] != true {
			t.Errorf("%s: got additionalProperties %v, want true, so that a member can be added within a major version", path, schema["additionalProperties"])
		}
	}
	if items, isList := schema["items"].(map[string]any); isList {
		checkConventions(t, path+"[]", items)
	}
}

// Spec: CLI-023
func TestSchemaFiles_FollowTheConventions(t *testing.T) {
	for _, identifier := range schemas() {
		t.Run(label(string(identifier)), func(t *testing.T) {
			schema := schemaOf(t, identifier)
			checkConventions(t, "$", schema)
			for keyword, want := range map[string]any{
				"$schema": jsonschema.Dialect,
				"title":   string(identifier),
				"type":    "object",
			} {
				if schema[keyword] != want {
					t.Errorf("%s of the schema: got %v, want %v", keyword, schema[keyword], want)
				}
			}
			if description, _ := schema["description"].(string); !strings.HasSuffix(description, readerRule) {
				t.Errorf("description of the schema: got %q, want it to end with the rule for a reader", description)
			}
			identifierOf := propertiesOf(t, schema)["schema"]
			if !reflect.DeepEqual(identifierOf["enum"], []any{string(identifier)}) {
				t.Errorf("values of the member schema: got %v, want %q alone", identifierOf["enum"], identifier)
			}
		})
	}
}

// configurationSpecification is the document that defines the commands of
// the configuration, seen from this package.
const configurationSpecification = "../../docs/spec/01-configuration.md"

// operationsSpecification is the document that defines the findings and
// the command doctor.
const operationsSpecification = "../../docs/spec/14-operations.md"

// specificationTable returns the rows of one table of a requirement of the
// document of the command line, each as its cells: the table whose first
// heading is the given one.
func specificationTable(t *testing.T, requirement, heading string) [][]string {
	t.Helper()
	return tableOf(t, specification, requirement, heading)
}

// requirementOf returns the text of one requirement of a document of the
// specification, from its heading to the next one.
func requirementOf(t *testing.T, specification, requirement string) string {
	t.Helper()
	content, err := fs.ReadFile(os.DirFS(filepath.Dir(specification)), filepath.Base(specification))
	if err != nil {
		t.Fatalf("read the specification: got error %v, want none", err)
	}
	_, rest, found := strings.Cut(string(content), "\n### "+requirement+" ")
	if !found {
		t.Fatalf("requirement %s in %s: got none, want it", requirement, specification)
	}
	text, _, _ := strings.Cut(rest, "\n### ")
	return text
}

// sentenceOf returns the sentence of a requirement that starts with the
// given words, up to its full stop.
func sentenceOf(t *testing.T, specification, requirement, start string) string {
	t.Helper()
	_, rest, found := strings.Cut(requirementOf(t, specification, requirement), start)
	if !found {
		t.Fatalf("sentence %q of %s: got none, want it", start, requirement)
	}
	sentence, _, _ := strings.Cut(rest, ".\n")
	return sentence
}

// tableOf returns the rows of one table of a requirement of a document of
// the specification, each as its cells: the table whose first heading is
// the given one.
func tableOf(t *testing.T, specification, requirement, heading string) [][]string {
	t.Helper()
	text := requirementOf(t, specification, requirement)
	var rows [][]string
	inTable := false
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "|") {
			inTable = false
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for j := range cells {
			cells[j] = strings.TrimSpace(cells[j])
		}
		switch {
		case i+1 < len(lines) && strings.HasPrefix(lines[i+1], "|---"):
			// The row of the headings, which the ruled line follows.
			inTable = cells[0] == heading
		case inTable && !strings.HasPrefix(cells[0], "---"):
			rows = append(rows, cells)
		}
	}
	if len(rows) == 0 {
		t.Fatalf("table %q of %s: got no row, want the table", heading, requirement)
	}
	return rows
}

// codeNames returns the names that a cell of a table writes as code.
func codeNames(cell string) []string {
	var names []string
	for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(cell, -1) {
		names = append(names, m[1])
	}
	return names
}

// checkStatedType compares the schema of a member with the type that a
// table of the specification states for it.
func checkStatedType(t *testing.T, name, stated string, member map[string]any) {
	t.Helper()
	want := map[string]any{}
	switch {
	case stated == "String":
		want["type"] = "string"
	case stated == "String or `null`":
		want["type"] = []any{"string", "null"}
	case stated == "Integer":
		want["type"] = "integer"
	case stated == "Timestamp":
		want["type"], want["format"] = "string", "date-time"
	case stated == "Enumeration":
		want["type"] = "string"
		if values, _ := member["enum"].([]any); len(values) == 0 {
			t.Errorf("member %s: got no values, want the values of a closed enumeration", name)
		}
	case stated == "Object":
		want["type"] = "object"
	case stated == "List" || strings.HasPrefix(stated, "List of "):
		want["type"] = "array"
	default:
		t.Fatalf("member %s: got the type %q in the specification, want a type that the test knows", name, stated)
	}
	for keyword, value := range want {
		if !reflect.DeepEqual(member[keyword], value) {
			t.Errorf("member %s, stated as %q: got %s %v, want %v", name, stated, keyword, member[keyword], value)
		}
	}
}

// Spec: CLI-023
// Spec: CLI-030
// Spec: CLI-041
func TestSchemaFiles_StateTheMembersOfTheSpecification(t *testing.T) {
	commonRows := specificationTable(t, "CLI-023", "Common member")
	var commonNames []string
	for _, row := range commonRows {
		commonNames = append(commonNames, codeNames(row[0])...)
	}
	// The members of each kind besides the common ones.
	further := map[output.Schema][]string{"error/v1": nil}
	// The members of a document of the kind operation, as the third table
	// of CLI-023 lists them.
	for _, row := range specificationTable(t, "CLI-023", "Member of `operation`") {
		further[operations.SchemaOperation] = append(further[operations.SchemaOperation], codeNames(row[0])...)
	}
	for _, row := range specificationTable(t, "CLI-041", "Line of the text form") {
		further[static.SchemaVersion] = append(further[static.SchemaVersion], codeNames(row[1])...)
	}
	// The members of the validation result and of one diagnostic, as the
	// first row of the table of CFG-041 lists them: the kind, the members
	// of the document, and after "a list of objects with" the members of
	// a diagnostic.
	validation := tableOf(t, configurationSpecification, "CFG-041", "Situation")[0][1]
	ofDocument, ofDiagnostic, found := strings.Cut(validation, ", a list of objects with ")
	if !found {
		t.Fatalf("row of CFG-041: got %q, want the members of the document and of a diagnostic", validation)
	}
	ofDiagnostic, _, _ = strings.Cut(ofDiagnostic, ". ")
	for _, name := range codeNames(ofDocument)[1:] {
		if !slices.Contains(commonNames, name) {
			further[static.SchemaConfigValidate] = append(further[static.SchemaConfigValidate], name)
		}
	}
	wantDiagnostic := codeNames(ofDiagnostic)
	if kind := codeNames(ofDocument)[0]; kind+"/v1" != string(static.SchemaConfigValidate) || len(wantDiagnostic) == 0 {
		t.Fatalf("row of CFG-041: got the kind %q and the members %q of a diagnostic, want the kind of %s and its members", kind, wantDiagnostic, static.SchemaConfigValidate)
	}
	// The members of the document of config show, as the sentence of
	// CFG-043 about JSON output lists them.
	shown := sentenceOf(t, configurationSpecification, "CFG-043", "With JSON output the result document contains ")
	for _, name := range codeNames(shown) {
		if !slices.Contains(commonNames, name) {
			further[static.SchemaConfigShow] = append(further[static.SchemaConfigShow], name)
		}
	}
	if len(further[static.SchemaConfigShow]) == 0 {
		t.Fatalf("sentence of CFG-043: got %q, want the members of the document", shown)
	}
	// The sentence of CFG-040 about JSON output lists the members of the
	// document of init.
	created := sentenceOf(t, configurationSpecification, "CFG-040", "With JSON output the result document contains ")
	for _, name := range codeNames(created) {
		if !slices.Contains(commonNames, name) {
			further[static.SchemaInit] = append(further[static.SchemaInit], name)
		}
	}
	// HST-029 names no member of the document of server trust: the kind
	// follows from CLI-024, and the members are those of the declaration.
	further[schemaServerTrust] = []string{"ssh_profile", "known_hosts_file", "changed", "servers"}
	// HST-043 names what the document of server check holds for each item,
	// and no member: the servers with their items, and whether warnings
	// counted as blocking. HST-045 and HST-048 name no member of the
	// document of server setup: the servers with their steps, scripts and
	// items, and whether the steps were run.
	further[schemaServerCheck] = []string{"strict", "servers"}
	further[schemaServerSetup] = []string{"apply", "servers"}
	// STA-016 names no member of the document of lock status either: its
	// one member holds what the table of the requirement shows per server.
	further[schemaLockStatus] = []string{"servers"}
	// ING-040 names the one member of the document of ingress status.
	further[schemaIngressStatus] = []string{"servers"}
	// REL-041 names no member of the document of releases: the state of
	// the environment, the list of its second table with the number of
	// releases that the servers record and the limit of the list, the
	// servers, and the release that its first table shows in detail.
	further[schemaReleases] = []string{"state", "recorded", "limit", "releases", "servers", "detail"}
	// OPR-032 names the member plan of the document of remove, with the
	// lists removed, kept and effect per server. The document holds
	// beside it whether the command was a dry run, the lifecycle phases,
	// and the servers with what was deleted and what remains (OPR-035).
	further[operations.SchemaRemove] = []string{"dry_run", "phases", "hooks", "servers", "plan"}
	further[operations.SchemaVolumeRemove] = []string{"dry_run", "phases", "hooks", "servers"}
	further[operations.SchemaPrune] = []string{"dry_run", "phases", "hooks", "servers"}
	// OPR-023 names the one member of the document of doctor, and its
	// second table the members of a finding.
	further[schemaDoctor] = []string{"findings"}
	// OPR-008 names the members of the document of status, and OPR-014
	// the one member of the list of containers, beside which the
	// containers that are not managed have a member of their own.
	for _, row := range tableOf(t, operationsSpecification, "OPR-008", "Member") {
		name, _, _ := strings.Cut(codeNames(row[0])[0], ".")
		if !slices.Contains(further[schemaStatus], name) {
			further[schemaStatus] = append(further[schemaStatus], name)
		}
	}
	further[schemaContainers] = []string{"containers", "unmanaged"}
	t.Run("finding_of_doctor", func(t *testing.T) {
		members := propertiesOf(t, schemaOf(t, schemaDoctor))
		entry, _ := members["findings"]["items"].(map[string]any)
		properties := propertiesOf(t, entry)
		var got, want []string
		for name := range properties {
			got = append(got, name)
		}
		for _, row := range tableOf(t, operationsSpecification, "OPR-023", "Member of a finding") {
			want = append(want, codeNames(row[0])...)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) || len(want) == 0 {
			t.Errorf("members of a finding:\n got %q\nwant those of OPR-023, %q", got, want)
		}
		// The values of the result and of the severity, as the table of
		// the members states them.
		for _, row := range tableOf(t, operationsSpecification, "OPR-023", "Member of a finding") {
			member := codeNames(row[0])[0]
			if member != "result" && member != "severity" {
				continue
			}
			var values []any
			for _, name := range codeNames(row[1]) {
				values = append(values, name)
			}
			if got := properties[member]["enum"]; !reflect.DeepEqual(got, values) {
				t.Errorf("values of %s:\n got %v\nwant those of OPR-023, %v", member, got, values)
			}
		}
		var results []string
		for _, row := range tableOf(t, operationsSpecification, "OPR-023", "Result") {
			results = append(results, codeNames(row[0])...)
		}
		var declared []string
		for _, result := range findingResults() {
			declared = append(declared, string(result))
		}
		if !slices.Equal(declared, results) {
			t.Errorf("results of a check: got %q, want those of the table of OPR-023, %q", declared, results)
		}
		if _, closed := properties["id"]["enum"]; closed {
			t.Errorf("identifier of a finding: got a closed enumeration, want an open one (CLI-024)")
		}
		scope := propertiesOf(t, properties["scope"])
		if _, server := scope["server"]; len(scope) != 2 || !server {
			t.Errorf("scope of a finding: got %v, want the members server and service", scope)
		}
	})
	t.Run("diagnostic_of_config-validate", func(t *testing.T) {
		members := propertiesOf(t, schemaOf(t, static.SchemaConfigValidate))
		entry, _ := members["diagnostics"]["items"].(map[string]any)
		var got []string
		for name := range propertiesOf(t, entry) {
			got = append(got, name)
		}
		want := slices.Clone(wantDiagnostic)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("members of a diagnostic:\n got %q\nwant those of CFG-041, %q", got, want)
		}
	})

	for _, identifier := range schemas() {
		t.Run(label(string(identifier)), func(t *testing.T) {
			members := propertiesOf(t, schemaOf(t, identifier))
			for _, row := range commonRows {
				for _, name := range codeNames(row[0]) {
					member, ok := members[name]
					if !ok {
						t.Errorf("common member %s: got none, want it", name)
						continue
					}
					checkStatedType(t, name, row[1], member)
				}
			}

			var outcomes []any
			for _, row := range specificationTable(t, "CLI-023", "`outcome`") {
				for _, name := range codeNames(row[0]) {
					outcomes = append(outcomes, name)
				}
			}
			if got := members["outcome"]["enum"]; !reflect.DeepEqual(got, outcomes) {
				t.Errorf("values of outcome:\n got %v\nwant those of CLI-023, %v", got, outcomes)
			}

			structured, _ := members["errors"]["items"].(map[string]any)
			fields := propertiesOf(t, structured)
			rows := specificationTable(t, "CLI-030", "Field")
			for _, row := range rows {
				name := codeNames(row[0])[0]
				field, ok := fields[name]
				if !ok {
					t.Errorf("field %s of a structured error: got none, want it", name)
					continue
				}
				checkStatedType(t, "errors[]."+name, row[1], field)
			}
			if len(fields) != len(rows) {
				t.Errorf("fields of a structured error: got %d, want the %d of CLI-030", len(fields), len(rows))
			}
			if _, closed := fields["code"]["enum"]; closed {
				t.Errorf("error code: got a closed enumeration, want an open one")
			}

			var got []string
			for name := range members {
				if !slices.Contains(commonNames, name) {
					got = append(got, name)
				}
			}
			want, known := further[identifier]
			if !known {
				t.Fatalf("members of %s in the test: got none, want those that its owning document states", identifier)
			}
			want = slices.Clone(want)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("members besides the common ones:\n got %q\nwant %q", got, want)
			}
		})
	}
}

// written is one run of the program that is to write a JSON document.
type written struct {
	name string
	got  result
}

// writtenDocuments runs the program in every way that is known to write a
// JSON document: every command line of the tests with JSON output, on
// streams that are terminals and on streams that are none, and a build
// without a recorded revision.
func writtenDocuments(t *testing.T) []written {
	t.Helper()
	var all []written
	asJSON := map[string]string{"STARSHIFT_OUTPUT": "json"}
	inProject(t)
	for _, args := range commandLines() {
		// Help is text, config render and config schema print a text of their own, and the typed --short takes precedence over JSON
		// output that only the variable selects.
		if helpRequested(args) || slices.Contains(args, "--short") || slices.Contains(args, "render") || slices.Contains(args, "schema") {
			continue
		}
		name := "starshift_" + strings.Join(args, "_")
		all = append(all,
			written{name: name, got: run(t, asJSON, args...)},
			written{name: name + "/on_terminals", got: runOn(t, everyTerminal(), asJSON, args...)},
			written{name: name + "/debug", got: run(t, asJSON, slices.Concat([]string{"-vv"}, args)...)},
		)
	}
	for _, f := range slices.Concat(failures(), remoteFailures(t), setupFailures()) {
		all = append(all, written{name: "failure_" + f.name, got: f.run(t, f.enter(t), true)})
	}
	all = append(all, trustDocuments(t)...)
	all = append(all, releasesDocuments(t)...)
	all = append(all, doctorDocuments(t)...)
	all = append(all, deployDocuments(t)...)
	all = append(all, statusDocuments(t)...)
	all = append(all, ingressStatusDocuments(t)...)
	all = append(all, removeDocuments(t)...)
	all = append(all, initDocuments(t)...)
	all = append(all, pruneDocuments(t)...)
	all = append(all, volumeRemoveDocuments(t)...)
	inProject(t)
	for _, args := range [][]string{
		{"version", "--output", "json"},
		{"--output=json", "version"},
		{"--output", "json"},
		{"--output", "json", "version", "--servers", "web-1,web-2"},
	} {
		all = append(all, written{name: "starshift_" + strings.Join(args, "_"), got: run(t, map[string]string{"STARSHIFT_LOG_DIR": "logs"}, args...)})
	}

	var stdout, stderr bytes.Buffer
	err := Run(context.Background(), Invocation{
		Args:   []string{"version", "--output", "json"},
		Getenv: func(string) string { return "" },
		Stdout: &stdout,
		Stderr: &stderr,
		Now:    time.Now,
		Build:  version.FromBuildInfo(nil, "linux/amd64"),
	})
	all = append(all, written{
		name: "build_without_a_revision",
		got:  result{stdout: stdout.String(), stderr: stderr.String(), class: exit.ClassOf(err), err: err},
	})
	return all
}

// Spec: CLI-016
// Spec: CLI-023
// Spec: CLI-024
func TestEveryDocumentIsValidAgainstItsSchema(t *testing.T) {
	validators := schemaValidators(t)
	seen := map[string]bool{}
	for _, w := range writtenDocuments(t) {
		t.Run(w.name, func(t *testing.T) {
			seen[checkDocument(t, validators, w.got)] = true
		})
	}
	for _, identifier := range schemas() {
		t.Run("written_"+label(string(identifier)), func(t *testing.T) {
			if !seen[string(identifier)] {
				t.Errorf("runs of the test that write a document of %s: got none, want one or more", identifier)
			}
		})
	}
}

// Spec: CLI-024
// Spec: CLI-041
func TestVersion_ListsTheDeclaredSchemas(t *testing.T) {
	var want []string
	var wantFiles []string
	for _, declaration := range documents() {
		want = append(want, string(declaration.Schema))
		name, _ := schemaFileOf(t, declaration)
		wantFiles = append(wantFiles, name)
	}
	if !slices.IsSorted(want) || len(want) < 2 {
		t.Fatalf("declared schema identifiers: got %q, want the kind error and the kinds of the commands in ascending order", want)
	}

	t.Run("json", func(t *testing.T) {
		doc := decode(t, run(t, nil, "version", "--output", "json").stdout)
		var got []string
		list, _ := doc["schemas"].([]any)
		for _, entry := range list {
			identifier, _ := entry.(string)
			got = append(got, identifier)
		}
		if !slices.Equal(got, want) {
			t.Errorf("member schemas: got %q, want the declared identifiers %q", got, want)
		}
	})
	t.Run("text", func(t *testing.T) {
		line := "Schemas:               " + strings.Join(want, ", ") + "\n"
		if got := run(t, nil, "version").stdout; !strings.Contains(got, line) {
			t.Errorf("standard output:\n got %q\nwant it to contain %q", got, line)
		}
	})
	t.Run("schema_files", func(t *testing.T) {
		slices.Sort(wantFiles)
		if got := schemaFileNames(t); !slices.Equal(got, wantFiles) {
			t.Errorf("schema files: got %q, want one for each identifier that version lists, %q", got, wantFiles)
		}
	})
}
