package hook

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
)

// effectiveOf writes a configuration file into a folder and returns its
// effective form for one environment. The lookup of the test sets no
// variable.
func effectiveOf(t *testing.T, root, text, environment string) *config.Effective {
	t.Helper()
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
	return effective
}

// base is a configuration without hook entries.
const base = `version: 1
project: shop
image: registry.test/shop
servers:
  web1: 192.0.2.10
services:
  web: {}
secrets:
  chat_webhook:
    environment: CHAT_WEBHOOK
  scanner_token:
    file: ./scanner-token
`

const sampleHooks = base + `hooks:
  pre-build:
    - make test
    - run: make test
  post-build:
    - name: scan
      run: image-scanner --fail-on critical "$STARSHIFT_IMAGE"
      timeout: 15m
      required: true
      secrets: [scanner_token]
      pass_environment: [DOCKER_CONFIG, "AWS_*"]
  pre-switch:
    - name: migrate
      run: bin/migrate
      in: release
    - run: |
        set -eu
        echo "release ${STARSHIFT_RELEASE}" \
          "of $$"
      timeout: 90s
  on-failure:
    - run: .starshift/hooks/notify.sh failed
      secrets: [chat_webhook]
  finally:
    - "true"
environments:
  staging:
    hooks:
      post-build:
        - echo staging only
      finally: []
  production: {}
`

// The declared entries of every hook point, with the value of each key:
// what the file writes, or the default of the key at its hook point.
// HKS-002-1 at the level of the package: an entry that is a string is
// equal to a map that has only run, and an entry without a name is
// identified by its hook point and its place.
//
// Spec: HKS-001, HKS-002
func TestEntries(t *testing.T) {
	effective := effectiveOf(t, t.TempDir(), sampleHooks, "production")
	declared, err := Entries(effective)
	if err != nil {
		t.Fatalf("Entries: got error %v, want none", err)
	}
	want := map[Point][]Entry{
		PreBuild: {
			{ID: "pre-build[1]", Run: "make test", In: InLocal, Timeout: 10 * time.Minute},
			{ID: "pre-build[2]", Run: "make test", In: InLocal, Timeout: 10 * time.Minute},
		},
		PostBuild: {
			{
				ID: "scan", Name: "scan", Run: `image-scanner --fail-on critical "$STARSHIFT_IMAGE"`, In: InLocal, Timeout: 15 * time.Minute,
				Secrets: []string{"scanner_token"}, PassEnvironment: []string{"DOCKER_CONFIG", "AWS_*"}, Required: true,
			},
		},
		PreDeploy: nil,
		PreSwitch: {
			{ID: "migrate", Name: "migrate", Run: "bin/migrate", In: InRelease, Service: "web", Timeout: 10 * time.Minute},
			{
				// The text of run is taken as it is written: the
				// references of the loader are not replaced in it.
				ID: "pre-switch[2]", Run: "set -eu\necho \"release ${STARSHIFT_RELEASE}\" \\\n  \"of $$\"\n", In: InLocal, Timeout: 90 * time.Second,
			},
		},
		PreBatch:   nil,
		PostBatch:  nil,
		PostDeploy: nil,
		OnFailure: {
			{ID: "on-failure[1]", Run: ".starshift/hooks/notify.sh failed", In: InLocal, Timeout: time.Minute, Secrets: []string{"chat_webhook"}},
		},
		Finally: {
			{ID: "finally[1]", Run: "true", In: InLocal, Timeout: time.Minute},
		},
	}
	if len(declared) != len(want) {
		t.Errorf("hook points: got %d, want the nine hook points", len(declared))
	}
	for _, point := range Points() {
		got, found := declared[point]
		if !found {
			t.Errorf("hook point %s: got no list, want one", point)
			continue
		}
		if len(got) != len(want[point]) {
			t.Errorf("entries of %s: got %d (%+v), want %d", point, len(got), got, len(want[point]))
			continue
		}
		for i := range got {
			if !reflect.DeepEqual(normal(got[i]), normal(want[point][i])) {
				t.Errorf("entry %d of %s:\n got %+v\nwant %+v", i+1, point, got[i], want[point][i])
			}
		}
	}
	// HKS-002-1.
	first, second := declared[PreBuild][0], declared[PreBuild][1]
	first.ID, second.ID = "", ""
	if !reflect.DeepEqual(normal(first), normal(second)) {
		t.Errorf("an entry that is a string and a map that has only run: got %+v and %+v, want equal entries", first, second)
	}
}

// normal returns an entry in which a list without elements is nil.
func normal(entry Entry) Entry {
	if len(entry.Secrets) == 0 {
		entry.Secrets = nil
	}
	if len(entry.PassEnvironment) == 0 {
		entry.PassEnvironment = nil
	}
	return entry
}

// A list that an environment sets replaces the list of the project as a
// whole.
//
// Spec: HKS-001
func TestEntries_ListOfAnEnvironment(t *testing.T) {
	declared, err := Entries(effectiveOf(t, t.TempDir(), sampleHooks, "staging"))
	if err != nil {
		t.Fatalf("Entries: got error %v, want none", err)
	}
	if got := declared[PostBuild]; len(got) != 1 || got[0].ID != "post-build[1]" || got[0].Run != "echo staging only" || got[0].Required {
		t.Errorf("entries of post-build in staging: got %+v, want the one entry of the environment", got)
	}
	if got := declared[Finally]; len(got) != 0 {
		t.Errorf("entries of finally in staging: got %+v, want none", got)
	}
	if got := declared[PreBuild]; len(got) != 2 {
		t.Errorf("entries of pre-build in staging: got %+v, want the two entries of the project", got)
	}
}

// A configuration without the key hooks, and no configuration, have the
// nine hook points without an entry.
//
// Spec: HKS-001
func TestEntries_None(t *testing.T) {
	tests := []struct {
		name      string
		effective *config.Effective
	}{
		{name: "no_key_hooks", effective: effectiveOf(t, t.TempDir(), base, "default")},
		{name: "no_document", effective: &config.Effective{}},
		{name: "no_configuration"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			declared, err := Entries(tt.effective)
			if err != nil {
				t.Fatalf("Entries: got error %v, want none", err)
			}
			if len(declared) != len(Points()) {
				t.Errorf("hook points: got %d, want %d", len(declared), len(Points()))
			}
			for point, entries := range declared {
				if !slices.Contains(Points(), point) || len(entries) != 0 {
					t.Errorf("hook point %s: got %d entries, want a hook point without entries", point, len(entries))
				}
			}
		})
	}
}

// The hook points of the package are those of the configuration, in the
// same order, and the defaults of an entry that is written as a string
// are those that the configuration gives a map that has only run, at
// every hook point: the effective configuration holds no keys for the
// short form.
//
// Spec: HKS-001, HKS-002
func TestEntries_DefaultsOfTheShortForm(t *testing.T) {
	var text strings.Builder
	text.WriteString(base + "hooks:\n")
	for _, point := range Points() {
		text.WriteString("  " + string(point) + ":\n    - echo short\n    - run: echo short\n")
	}
	effective := effectiveOf(t, t.TempDir(), text.String(), "default")
	hooks, found := effective.Document.Entry("hooks")
	if !found {
		t.Fatalf("effective configuration: got no key hooks, want one")
	}
	var points []Point
	for _, list := range hooks.Value.Entries {
		points = append(points, Point(list.Key))
	}
	if !slices.Equal(points, Points()) {
		t.Errorf("Points: got %q, want the hook points of the configuration in their order, %q", Points(), points)
	}
	declared, err := Entries(effective)
	if err != nil {
		t.Fatalf("Entries: got error %v, want none", err)
	}
	for _, point := range Points() {
		entries := declared[point]
		if len(entries) != 2 {
			t.Fatalf("entries of %s: got %d, want 2", point, len(entries))
		}
		short, long := entries[0], entries[1]
		if short.ID != string(point)+"[1]" || long.ID != string(point)+"[2]" {
			t.Errorf("identifiers at %s: got %q and %q, want the hook point with the places 1 and 2", point, short.ID, long.ID)
		}
		short.ID, long.ID = "", ""
		if !reflect.DeepEqual(normal(short), normal(long)) {
			t.Errorf("defaults at %s: got %+v for the short form, want those of the configuration, %+v", point, short, long)
		}
		wantTimeout := 10 * time.Minute
		if point == OnFailure || point == Finally {
			wantTimeout = time.Minute
		}
		if short.Timeout != wantTimeout || short.In != InLocal || short.Required {
			t.Errorf("defaults at %s: got the timeout %s, in %q and required %t, want %s, local and false", point, short.Timeout, short.In, short.Required, wantTimeout)
		}
	}
}

// A document that the validation did not accept gives an error and no
// entry.
func TestEntries_DocumentThatIsNotValid(t *testing.T) {
	scalar := func(text string) *config.Node { return &config.Node{Kind: config.KindScalar, Text: text} }
	list := func(items ...*config.Node) *config.Node { return &config.Node{Kind: config.KindList, Items: items} }
	mapOf := func(entries ...config.Entry) *config.Node {
		return &config.Node{Kind: config.KindMap, Entries: entries}
	}
	entry := func(key string, value *config.Node) config.Entry { return config.Entry{Key: key, Value: value} }
	document := func(hooks *config.Node) *config.Effective {
		return &config.Effective{Document: mapOf(entry("hooks", hooks))}
	}
	at := func(item *config.Node) *config.Effective {
		return document(mapOf(entry("pre-build", list(item))))
	}
	tests := []struct {
		name      string
		effective *config.Effective
		want      string
	}{
		{name: "hooks_is_no_map", effective: document(list()), want: "no map"},
		{name: "hooks_has_no_value", effective: document(nil), want: "no map"},
		{name: "unknown_hook_point", effective: document(mapOf(entry("before-deploy", list()))), want: "names no hook point"},
		{name: "pre_update_under_hooks", effective: document(mapOf(entry("pre_update", list()))), want: "names no hook point"},
		{name: "hook_point_is_no_list", effective: document(mapOf(entry("pre-build", scalar("true")))), want: "no list"},
		{name: "entry_is_a_list", effective: at(list()), want: "neither a command string nor a map"},
		{name: "entry_is_nothing", effective: at(nil), want: "neither a command string nor a map"},
		{name: "entry_is_an_empty_string", effective: at(scalar("")), want: "neither a command string nor a map"},
		{name: "map_without_run", effective: at(mapOf(entry("name", scalar("scan")))), want: "no command"},
		{name: "key_without_a_value", effective: at(mapOf(entry("run", nil))), want: "no value"},
		{name: "run_is_a_list", effective: at(mapOf(entry("run", list()))), want: "no scalar"},
		{name: "unknown_key", effective: at(mapOf(entry("run", scalar("true")), entry("shell", scalar("bash")))), want: "unknown key shell"},
		{name: "unknown_place", effective: at(mapOf(entry("run", scalar("true")), entry("in", scalar("server")))), want: "names no place"},
		{name: "timeout_that_is_no_duration", effective: at(mapOf(entry("run", scalar("true")), entry("timeout", scalar("soon")))), want: "timeout"},
		{name: "required_that_is_no_boolean", effective: at(mapOf(entry("run", scalar("true")), entry("required", scalar("yes")))), want: "no boolean"},
		{name: "secrets_is_no_list", effective: at(mapOf(entry("run", scalar("true")), entry("secrets", scalar("a")))), want: "no list"},
		{name: "secret_is_no_string", effective: at(mapOf(entry("run", scalar("true")), entry("secrets", list(mapOf())))), want: "no string"},
		{name: "passed_variable_is_no_string", effective: at(mapOf(entry("run", scalar("true")), entry("pass_environment", list(nil)))), want: "no string"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			declared, err := Entries(tt.effective)
			if err == nil || declared != nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Entries: got %v and the error %v, want no entries and an error that names %q", declared, err, tt.want)
			}
		})
	}
}
