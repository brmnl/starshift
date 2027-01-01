package config

import (
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// defaultsDir holds the configurations of the golden tests of the built-in
// defaults, each with its effective configuration in a file of the same
// name that ends in ".golden".
const defaultsDir = "testdata/defaults"

// written returns a value as the file holds it: without the entries that a
// built-in default, a recognised environment variable or a command-line
// option supplied.
func written(n *Node) *Node {
	switch n.Kind {
	case KindMap:
		kept := clone(n)
		kept.Entries = nil
		for _, e := range n.Entries {
			if e.supplied() {
				continue
			}
			e.Value = written(e.Value)
			kept.Entries = append(kept.Entries, e)
		}
		return kept
	case KindList:
		kept := clone(n)
		kept.Items = make([]*Node, 0, len(n.Items))
		for _, item := range n.Items {
			kept.Items = append(kept.Items, written(item))
		}
		return kept
	case KindScalar:
	}
	return n
}

// faultOfDefaults states what is wrong with the built-in defaults of an
// effective configuration, or returns an empty string: no map holds a key
// twice, and every entry that a default supplied has no place in the file
// and is of the form of its key.
func faultOfDefaults(v value, s *schema) string {
	return faultBelow(v, s.top, s)
}

// faultBelow checks the defaults of one value, which has the form f.
func faultBelow(v value, f *form, s *schema) string {
	switch v.node.Kind {
	case KindMap:
		seen := map[string]bool{}
		for _, e := range v.node.Entries {
			child := v.member(e)
			if seen[e.Key] {
				return child.keyPath() + ": the map holds the key twice"
			}
			seen[e.Key] = true
			member, _ := memberForm(f, e.Key)
			if !e.Default {
				if member != nil && !isNull(e.Value) {
					if problem := faultBelow(child, member, s); problem != "" {
						return problem
					}
				}
				continue
			}
			if e.KeyPos != (Position{}) || member == nil {
				return child.keyPath() + ": the default has a place in the file, or its key has no form"
			}
			if member.narrow != nil {
				if narrowed := member.narrow(child.effectivePath()); narrowed != nil {
					member = narrowed
				}
			}
			trial := &report{}
			(&structure{report: trial, schema: s}).check(child, member)
			if len(trial.diags) > 0 {
				return child.keyPath() + ": the default is not of the form of its key: " + trial.diags[0].Message
			}
		}
	case KindList:
		list := alternativeOf(f, formList)
		if list == nil || list.element == nil {
			return ""
		}
		for i, item := range v.node.Items {
			if isNull(item) {
				continue
			}
			if problem := faultBelow(v.item(i), list.element, s); problem != "" {
				return problem
			}
		}
	case KindScalar:
	}
	return ""
}

// listing writes an effective configuration as one line for each scalar and
// each empty list or map: its key path and its value. A line that starts
// with "+" is a value that the file does not hold: a built-in default
// supplied it.
func listing(n *Node) string {
	var out strings.Builder
	var walk func(n *Node, path string, supplied bool)
	walk = func(n *Node, path string, supplied bool) {
		switch {
		case n.Kind == KindMap && len(n.Entries) > 0:
			for _, e := range n.Entries {
				below := e.Key
				if path != "" {
					below = path + "." + e.Key
				}
				walk(e.Value, below, supplied || e.supplied())
			}
		case n.Kind == KindList && len(n.Items) > 0:
			for i, item := range n.Items {
				walk(item, path+"["+strconv.Itoa(i)+"]", supplied)
			}
		default:
			mark := "  "
			if supplied {
				mark = "+ "
			}
			out.WriteString(mark + path + " = " + dump(n) + "\n")
		}
	}
	walk(n, "", false)
	return out.String()
}

// effectiveOf loads a text and returns the effective configuration of one
// environment. The configuration is valid.
func effectiveOf(t *testing.T, text, environment string, given ...Setting) *Effective {
	t.Helper()
	cfg, diags := decodeText(t, text, "1.4.0")
	if cfg == nil {
		t.Fatalf("decode: got %v, want a configuration", diags)
	}
	effective, err := cfg.Resolve(environment, variables(variablesOf(text)), given...)
	if err != nil {
		var invalid *InvalidError
		if errors.As(err, &invalid) {
			t.Fatalf("Resolve(%q): got the diagnostics %v, want a valid configuration", environment, invalid.Diagnostics)
		}
		t.Fatalf("Resolve(%q): got error %v, want none", environment, err)
	}
	return effective
}

// entryAt returns the entry at a key path of a document, given as the keys
// and, for the items of a list, their indexes. For an item the entry holds
// the item only.
func entryAt(root *Node, steps ...string) (Entry, bool) {
	at := Entry{Value: root}
	for _, step := range steps {
		n := at.Value
		switch n.Kind {
		case KindList:
			index, err := strconv.Atoi(step)
			if err != nil || index < 0 || index >= len(n.Items) {
				return Entry{}, false
			}
			at = Entry{Value: n.Items[index]}
		case KindMap:
			e, found := n.Entry(step)
			if !found {
				return Entry{}, false
			}
			at = e
		case KindScalar:
			return Entry{}, false
		}
	}
	return at, true
}

// Spec: CFG-029
// Spec: CFG-015
// Spec: CFG-043
func TestDefaults_Golden(t *testing.T) {
	update := flag.Lookup(updateFlag).Value.String() == "true"
	folder := os.DirFS(defaultsDir)
	names, err := fs.Glob(folder, "*.yaml")
	if err != nil || len(names) < 5 {
		t.Fatalf("list %s: got %d configurations and error %v, want the configurations", defaultsDir, len(names), err)
	}
	index := newSchema()
	for _, name := range names {
		t.Run(strings.TrimSuffix(name, ".yaml"), func(t *testing.T) {
			content, err := fs.ReadFile(folder, name)
			if err != nil {
				t.Fatalf("read the configuration: got error %v, want none", err)
			}
			text := string(content)
			cfg, diags := decodeText(t, text, "1.4.0")
			if cfg == nil {
				t.Fatalf("decode: got %v, want a configuration", diags)
			}
			before := dump(cfg.Document)
			environments := cfg.Environments
			if len(environments) == 0 {
				environments = []string{DefaultEnvironment}
			}
			got := "# A line that starts with \"+\" is a value that a built-in default supplied.\n"
			for _, environment := range environments {
				effective := effectiveOf(t, text, environment)
				if len(effective.Warnings) != 0 {
					t.Errorf("warnings of %s: got %v, want none", environment, effective.Warnings)
				}
				if problem := faultOfDefaults(top(effective.Document), index); problem != "" {
					t.Errorf("defaults of %s: got %s, want every default without a place and of the form of its key", environment, problem)
				}
				// The file holds what it held before the defaults.
				if _, found := effective.Document.Entry(keyEnvironments); found {
					t.Errorf("effective configuration of %s: got the key environments, want none", environment)
				}
				// Output shows every value, the defaults included.
				shown := cfg.Display(effective)
				for _, line := range strings.Split(strings.TrimSuffix(listing(effective.Document), "\n"), "\n") {
					path, _, _ := strings.Cut(line[2:], " = ")
					if _, found := shown.Lookup(path); !found {
						t.Errorf("Display of %s: got no part %s, want every value of the effective configuration", environment, path)
					}
				}
				got += "environment " + environment + "\n" + listing(effective.Document)
			}
			if after := dump(cfg.Document); after != before {
				t.Errorf("document of the file after Resolve:\n got %s\nwant %s", after, before)
			}

			goldenName := strings.TrimSuffix(name, ".yaml") + ".golden"
			if update {
				if err := os.WriteFile(filepath.Join(defaultsDir, goldenName), []byte(got), 0o600); err != nil {
					t.Fatalf("write the golden file: got error %v, want none", err)
				}
			}
			want, err := fs.ReadFile(folder, goldenName)
			if err != nil {
				t.Fatalf("read the golden file: got error %v, want the file; run the test with -update to write it", err)
			}
			if got != string(want) {
				t.Errorf("effective configuration of %s:\n got:\n%s\nwant:\n%s\nrun the test with -update to write the golden file again", name, got, want)
			}
		})
	}
}

// Spec: CFG-047
// Spec: CFG-029
func TestDefaults_EveryKeyOfTheIndexHasARow(t *testing.T) {
	s := newSchema()
	rows := map[string]builtin{}
	for _, row := range builtins() {
		if _, twice := rows[row.path]; twice {
			t.Errorf("table of defaults: got the key %s twice, want it once", row.path)
		}
		rows[row.path] = row
		stated := 0
		for _, is := range []bool{row.text != "", row.empty != 0, row.value != nil, row.below, row.none != ""} {
			if is {
				stated++
			}
		}
		if stated != 1 || (row.option != nil && !row.below) {
			t.Errorf("row of %s: got %d of a text, an empty value, a rule, a map of its keys and a reason, want exactly one", row.path, stated)
		}
	}

	// Every key of the index has a row: a default, or the reason why it
	// has none. This holds for the keys of both tiers.
	listed := map[string]bool{}
	for _, k := range s.keys {
		listed[k.path] = true
		if _, found := rows[k.path]; !found {
			t.Errorf("table of defaults: got no row for the key %s of the index, want its default or the reason why it has none", k.path)
		}
	}
	if len(listed) < 200 {
		t.Fatalf("index: got %d keys, want the whole index", len(listed))
	}

	// Every other row is that of a map which the index implies by its
	// keys, and states that the map is not added.
	implied := map[string]bool{}
	for _, path := range s.paths {
		implied[path] = true
	}
	for path, row := range rows {
		switch {
		case listed[path]:
		case !implied[path]:
			t.Errorf("table of defaults: got a row for %s, want none: it is no key of the index", path)
		case row.none == "":
			t.Errorf("row of %s: got a default for a map that the index does not list, want only the reason why the map is not added", path)
		}
	}
}

// Spec: CFG-047
func TestDefaults_AreOfTheFormOfTheirKey(t *testing.T) {
	s := newSchema()
	forms := map[string]*form{}
	for f, path := range s.paths {
		forms[path] = f
	}
	for _, row := range builtins() {
		var supplied *Node
		switch {
		case row.text != "":
			supplied = scalarOf(row.text)
			if row.inQuotes {
				supplied.Style = StyleQuoted
			}
		case row.empty != 0:
			supplied = &Node{Kind: row.empty}
		default:
			continue
		}
		t.Run(row.path, func(t *testing.T) {
			f := forms[row.path]
			if f == nil {
				t.Fatalf("form of %s: got none, want the form of the key", row.path)
			}
			if f.narrow != nil {
				if narrowed := f.narrow(nil); narrowed != nil {
					f = narrowed
				}
			}
			trial := &report{}
			(&structure{report: trial, schema: s}).check(value{node: supplied}, f)
			if len(trial.diags) != 0 {
				t.Errorf("default of %s: got %v, want a value that the key takes", row.path, trial.diags)
			}
		})
	}
}

// requirement returns the lines of one requirement of the specification:
// from its heading to the next one.
func requirement(t *testing.T, id string) []string {
	t.Helper()
	documents, err := filepath.Glob(filepath.Join(specDir, "*.md"))
	if err != nil || len(documents) == 0 {
		t.Fatalf("list the specification: got %d documents and error %v, want the documents", len(documents), err)
	}
	for _, document := range documents {
		lines := readSpec(t, filepath.Base(document))
		for i, line := range lines {
			if !strings.HasPrefix(line, "### "+id+" ") {
				continue
			}
			end := i + 1
			for end < len(lines) && !strings.HasPrefix(lines[end], "#") {
				end++
			}
			return lines[i:end]
		}
	}
	t.Fatalf("requirement %s: got none, want it in the specification", id)
	return nil
}

// statedDefault returns the cell that the tables of a requirement state as
// the default of a key: the cell of the column Default in the row whose
// first cell names the key, by the longest end of its key path.
func statedDefault(lines []string, path string) (string, bool) {
	parts := strings.Split(path, ".")
	for from := range parts {
		name := "`" + strings.TrimSuffix(strings.Join(parts[from:], "."), itemSuffix) + "`"
		column := -1
		for _, line := range lines {
			if !strings.HasPrefix(line, "|") {
				column = -1
				continue
			}
			cells := strings.Split(strings.Trim(line, "|"), " | ")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			if column < 0 {
				// The header of a table.
				column = slices.Index(cells, "Default")
				if column < 0 {
					column = len(cells)
				}
				continue
			}
			if column < len(cells) && strings.Contains(cells[0], name) {
				return cells[column], true
			}
		}
	}
	return "", false
}

// Spec: CFG-047
func TestDefaults_FollowTheSpecification(t *testing.T) {
	owners := map[string]string{}
	for _, k := range index() {
		owners[k.path] = k.owner
	}
	// The requirements that state a default in their text and not in a
	// table, each with the words that state it.
	inText := map[string][2]string{
		"hooks.<hook point>": {"HKS-001", "every list is empty by default"},
		keyAliases:           {"HKS-025", "by default there is no alias"},
		// An implied row of the index, which names no owner.
		"registry.additional": {"IMG-003", "| `registry.additional` | map | `{}` |"},
	}
	checked := 0
	for _, row := range builtins() {
		if row.text == "" && row.empty == 0 {
			continue
		}
		checked++
		t.Run(row.path, func(t *testing.T) {
			if stated, found := inText[row.path]; found {
				if text := strings.Join(requirement(t, stated[0]), "\n"); !strings.Contains(text, stated[1]) {
					t.Errorf("default of %s: got no %q in %s, want the requirement to state the default", row.path, stated[1], stated[0])
				}
				return
			}
			var cell string
			found := false
			for owner := range strings.SplitSeq(owners[row.path], ", ") {
				if owner == "" {
					continue
				}
				if cell, found = statedDefault(requirement(t, owner), row.path); found {
					break
				}
			}
			if !found {
				t.Fatalf("default of %s: got no row of a table with the column Default in %q, want the owning requirement to state the default", row.path, owners[row.path])
			}
			stated := strings.NewReplacer("`", "", `"`, "", " ", "").Replace(cell)
			switch {
			case row.text != "" && !strings.HasPrefix(stated, row.text):
				t.Errorf("default of %s: got %q, want what the specification states: %q", row.path, row.text, cell)
			case row.empty == KindList && !strings.HasPrefix(strings.ToLower(stated), "empty") && !strings.HasPrefix(stated, "[]"):
				t.Errorf("default of %s: got the empty list, want what the specification states: %q", row.path, cell)
			case row.empty == KindMap && !strings.HasPrefix(strings.ToLower(stated), "empty") && !strings.HasPrefix(stated, "{}"):
				t.Errorf("default of %s: got the empty map, want what the specification states: %q", row.path, cell)
			}
		})
	}
	if checked < 80 {
		t.Errorf("defaults that are the same everywhere: got %d, want the rows of the table", checked)
	}
}

// Spec: CFG-029
// Spec: CFG-015
// Spec: SVC-019
// Spec: SVC-045
func TestDefaults_ThatDependOnOtherValues(t *testing.T) {
	const (
		absent  = "<no value>"
		routes  = "routes: [{hosts: [a.example.com]}]"
		secrets = "secrets:\n  token: {command: secret-store get token}\n  key: {environment: APP_KEY}\n"
		// three is an inventory of three servers, two of them in a group.
		three = "version: 1\nproject: myapp\nservers:\n  a: 192.0.2.1\n  b: {host: 192.0.2.2, groups: [eu]}\n  c: {host: 192.0.2.3, groups: [eu]}\n"
	)
	tests := []struct {
		name        string
		text        string
		environment string
		// want holds, for key paths of the effective configuration, the
		// value that a built-in default supplied, or absent.
		want map[string]string
		// held holds the values that the file gives: no default.
		held map[string]string
	}{
		{
			name: "image_is_the_project_name", text: minimal,
			want: map[string]string{"image": "myapp", "services.web.image": absent},
		},
		{
			name: "image_of_the_file", text: minimal + "image: example/web\n",
			held: map[string]string{"image": "example/web"},
		},
		{
			name: "image_of_a_service_with_a_build", text: service("build: {}") + "image: example/shop\n",
			want: map[string]string{"services.web.image": "example/shop-web", "services.web.build.context": ".", "services.web.build.dockerfile": "Dockerfile"},
		},
		{
			name: "platform_without_build_platforms", text: minimal,
			want: map[string]string{"servers.web-1.platform": "linux/amd64", "servers.web-1.groups": "[]", "servers.web-1.allow_unmanaged_firewall": "false"},
		},
		{
			name: "platform_of_the_single_build_platform", text: minimal + "build: {platforms: [linux/arm64]}\n",
			want: map[string]string{"servers.web-1.platform": "linux/arm64"},
		},
		{
			name: "platform_with_a_project_image_that_is_never_built", text: minimal + "build: false\nregistry: {server: registry.example.com}\n",
			want: map[string]string{"servers.web-1.platform": "linux/amd64"},
			held: map[string]string{"build": "false"},
		},
		{
			name: "platform_with_several_build_platforms",
			text: "version: 1\nproject: myapp\nbuild: {platforms: [linux/amd64, linux/arm64]}\nservers:\n  a: {host: 192.0.2.1, platform: linux/arm64}\nservices:\n  web: {}\n",
			held: map[string]string{"servers.a.platform": "linux/arm64"},
		},
		{
			name: "keys_of_a_secret_by_its_source", text: minimal + secrets,
			want: map[string]string{
				"secrets.token.format": "text", "secrets.token.timeout": "30s", "secrets.token.pass_environment": "[]",
				"secrets.key.format": "text", "secrets.key.timeout": absent, "secrets.key.pass_environment": absent,
			},
		},
		{
			name: "target_and_mode_of_a_secret_file", text: service("secrets: [{source: token}, key]") + secrets,
			want: map[string]string{"services.web.secrets.0.target": "token", "services.web.secrets.0.mode": `"0400"`},
			held: map[string]string{"services.web.secrets.1": "key"},
		},
		{
			name: "service_without_a_route", text: minimal,
			want: map[string]string{
				"services.web.enabled": "true", "services.web.hostname": "web", "services.web.stateful": "false",
				"services.web.health.disable": "false", "services.web.health.stable_period": "10s", "services.web.health.readiness_timeout": "30s",
				"services.web.health.path": absent, "services.web.health.interval": absent, "services.web.health.timeout": absent,
				"services.web.health.retries": absent, "services.web.health.start_period": absent,
				"services.web.replacement": "overlap", "services.web.stop_timeout": "30s", "services.web.drain_timeout": absent,
				"services.web.stop_signal": absent, "services.web.restart": "unless-stopped", "services.web.init": "false",
				"services.web.cap_drop": "[ALL]", "services.web.cap_add": "[]", "services.web.no_new_privileges": "true", "services.web.pids_limit": "4096",
				"services.web.pre_update": absent, "services.web.mem_limit": absent, "services.web.cpus": absent, "services.web.servers": absent,
				"services.web.logging.driver": "local", "services.web.logging.options.max-size": "20m",
				"services.web.logging.options.max-file": "5", "services.web.logging.options.compress": "true",
				"services.web.network.aliases": "[]", "services.web.network.external": "[]",
			},
		},
		{
			name: "service_with_a_route", text: service("port: 8080", routes),
			want: map[string]string{
				"services.web.routes.0.port": "8080", "services.web.routes.0.tls": "auto", "services.web.routes.0.redirect_to_https": "true",
				"services.web.routes.0.access_log": "true", "services.web.routes.0.strip_prefix": "false", "services.web.routes.0.snippets": "[]",
				"services.web.routes.0.timeouts.connect": "3s", "services.web.routes.0.timeouts.response_header": "0s",
				"services.web.routes.0.paths": absent, "services.web.routes.0.max_body_size": absent, "services.web.routes.0.buffering": absent,
				"services.web.health.path": "/", "services.web.health.port": "8080", "services.web.health.method": "GET",
				"services.web.health.headers": "{}", "services.web.health.status": "200-399", "services.web.health.passes": "1",
				"services.web.health.interval": "1s", "services.web.health.timeout": "5s", "services.web.health.stable_period": absent,
				"services.web.health.retries": absent, "services.web.health.start_interval": absent,
				"services.web.drain_timeout": "30s", "services.web.replacement": "overlap",
			},
		},
		{
			name: "route_with_a_port_of_its_own", text: service("port: 8080", "routes: [{hosts: [a.example.com], port: 3000}]"),
			want: map[string]string{"services.web.health.port": "8080", "services.web.health.path": "/"},
			held: map[string]string{"services.web.routes.0.port": "3000"},
		},
		{
			name: "route_that_is_served_over_HTTP_only", text: service("port: 8080", `routes: [{hosts: [a.example.com], tls: "off"}]`),
			want: map[string]string{"services.web.routes.0.redirect_to_https": absent, "services.web.routes.0.access_log": "true"},
			held: map[string]string{"services.web.routes.0.tls": `"off"`},
		},
		{
			// The mode internal of the first route is that of the host
			// name, so the second route has no default of its own.
			name: "setting_of_a_host_name_that_another_route_sets",
			text: service("port: 8080", "routes:", "  - {hosts: [A.example.com], tls: internal, access_log: false}", "  - {hosts: [a.example.com], paths: [/api]}",
				"  - {hosts: [b.example.com]}"),
			want: map[string]string{
				"services.web.routes.1.tls": absent, "services.web.routes.1.access_log": absent, "services.web.routes.1.redirect_to_https": "true",
				"services.web.routes.0.redirect_to_https": "true", "services.web.routes.2.tls": "auto", "services.web.routes.2.access_log": "true",
			},
		},
		{
			// The routes of a service that is disabled set nothing for a
			// host name.
			name: "setting_of_a_host_name_in_a_disabled_service",
			text: service("port: 8080", routes) + "  old:\n    enabled: false\n    port: 8080\n    routes: [{hosts: [a.example.com], tls: \"off\"}]\n",
			want: map[string]string{"services.web.routes.0.tls": "auto", "services.web.routes.0.redirect_to_https": "true"},
		},
		{
			name: "access_log_as_a_map", text: service("port: 8080", "routes: [{hosts: [a.example.com], access_log: {redact_query: true}}]"),
			want: map[string]string{
				"services.web.routes.0.access_log.enabled": "true", "services.web.routes.0.access_log.request_headers": "[]",
				"services.web.routes.0.access_log.response_headers": "[]", "services.web.routes.0.access_log.mask_client_address": "false",
			},
			held: map[string]string{"services.web.routes.0.access_log.redact_query": "true"},
		},
		{
			name: "command_check_of_a_service_without_a_route", text: service("health: {command: [bin/check]}"),
			want: map[string]string{
				"services.web.health.interval": "30s", "services.web.health.timeout": "5s", "services.web.health.retries": "3",
				"services.web.health.start_period": "30s", "services.web.health.start_interval": "1s",
				"services.web.health.stable_period": absent, "services.web.health.path": absent, "services.web.health.passes": absent,
			},
		},
		{
			// The interval and the timeout are those of the HTTP probe.
			name: "command_check_of_a_service_with_a_route", text: service("port: 8080", routes, "health: {command: [bin/check], readiness_timeout: 45s}"),
			want: map[string]string{
				"services.web.health.interval": "1s", "services.web.health.timeout": "5s", "services.web.health.retries": "3",
				"services.web.health.start_period": "45s", "services.web.health.start_interval": "1s", "services.web.health.stable_period": absent,
			},
			held: map[string]string{"services.web.health.readiness_timeout": "45s"},
		},
		{
			name: "timeouts_of_a_service_follow_those_of_the_project",
			text: service("port: 8080", routes, "health: {command: [bin/check]}") + "deploy: {readiness_timeout: 2m, drain_timeout: 5s, stop_timeout: 10s}\n",
			want: map[string]string{
				"services.web.health.readiness_timeout": "2m", "services.web.health.start_period": "2m",
				"services.web.drain_timeout": "5s", "services.web.stop_timeout": "10s", "deploy.keep_releases": "5",
			},
			held: map[string]string{"deploy.readiness_timeout": "2m"},
		},
		{
			name: "timeouts_of_a_service_follow_the_entry_of_the_environment", environment: "staging",
			text: minimal + "deploy: {stop_timeout: 10s}\nenvironments:\n  staging:\n    deploy: {stop_timeout: 20s, readiness_timeout: 1m}\n",
			want: map[string]string{"services.web.stop_timeout": "20s", "services.web.health.readiness_timeout": "1m", "deploy.drain_timeout": "30s"},
			held: map[string]string{"deploy.stop_timeout": "20s"},
		},
		{
			name: "replacement_of_a_service_that_publishes_a_port", text: service("publish: [{published: 5353, exposure: loopback}]"),
			want: map[string]string{"services.web.replacement": "stop-first", "services.web.publish.0.target": "5353", "services.web.publish.0.protocol": "tcp"},
		},
		{
			name: "replacement_of_a_service_that_writes_storage", text: service(`volumes: ["data:/data"]`),
			want: map[string]string{"services.web.replacement": "stop-first"},
		},
		{
			name: "replacement_of_a_service_with_shared_and_read_only_storage",
			text: service(`volumes: ["conf:/conf:ro", {source: shared, target: /shared, shared: true}, {source: /srv/data, target: /srv, read_only: true}]`),
			want: map[string]string{
				"services.web.replacement": "overlap", "services.web.volumes.1.type": "volume", "services.web.volumes.1.read_only": "false",
				"services.web.volumes.1.external": "false", "services.web.volumes.2.type": "bind", "services.web.volumes.2.shared": "false",
			},
			held: map[string]string{"services.web.volumes.0": `"conf:/conf:ro"`, "services.web.volumes.1.shared": "true"},
		},
		{
			name: "stateful_service", text: service("stateful: true", `volumes: ["data:/data"]`),
			want: map[string]string{"services.web.replacement": absent, "services.web.cap_drop": "[]", "services.web.pre_update": "[]", "services.web.cap_add": "[]"},
		},
		{
			name: "options_of_the_logging_driver_json_file", text: service("logging: {driver: json-file, options: {max-size: 10m}}"),
			want: map[string]string{"services.web.logging.options.max-file": "5", "services.web.logging.options.compress": absent},
			held: map[string]string{"services.web.logging.options.max-size": "10m"},
		},
		{
			name: "options_of_a_logging_driver_without_bounds", text: service("logging: {driver: journald}"),
			want: map[string]string{"services.web.logging.options": absent},
		},
		{
			name: "options_of_the_logging_driver_local_that_are_not_set", text: service("logging: {options: {max-file: 3}}"),
			want: map[string]string{"services.web.logging.driver": "local", "services.web.logging.options.max-size": "20m", "services.web.logging.options.compress": "true"},
			held: map[string]string{"services.web.logging.options.max-file": "3"},
		},
		{
			name: "asset_folder", text: service("assets: {path: /app/public}"),
			want: map[string]string{"services.web.assets.keep_releases": "2"},
		},
		{
			// The default is at most the number of releases that are kept
			// for rollback, which is the upper end of the range of the key.
			name: "asset_folder_and_one_kept_release", text: service("assets: {path: /app/public}") + "deploy: {keep_releases: 1}\n",
			want: map[string]string{"services.web.assets.keep_releases": "1"},
			held: map[string]string{"deploy.keep_releases": "1"},
		},
		{
			// The default of the running period is shorter than the
			// readiness timeout: half of a timeout of 20s or less.
			name: "running_period_and_a_short_readiness_timeout", text: service("health: {readiness_timeout: 5s}"),
			want: map[string]string{"services.web.health.stable_period": "2s500ms"},
			held: map[string]string{"services.web.health.readiness_timeout": "5s"},
		},
		{
			name: "running_period_and_a_short_readiness_timeout_of_the_project", text: minimal + "deploy: {readiness_timeout: 12s}\n",
			want: map[string]string{"services.web.health.stable_period": "6s", "services.web.health.readiness_timeout": "12s"},
			held: map[string]string{"deploy.readiness_timeout": "12s"},
		},
		{
			name: "running_period_and_the_shortest_readiness_timeout", text: service("health: {readiness_timeout: 1s}"),
			want: map[string]string{"services.web.health.stable_period": "1s"},
			held: map[string]string{"services.web.health.readiness_timeout": "1s"},
		},
		{
			name: "asset_folder_in_its_short_form", text: service("assets: /app/public"),
			held: map[string]string{"services.web.assets": "/app/public"},
		},
		{
			// The service web runs on the servers of the group eu, of
			// which b is the first in the order of the inventory.
			name: "task_takes_over_from_its_base_service",
			text: three + secrets + "services:\n  web:\n    servers: [eu]\n    entrypoint: [bin/entry]\n    secrets: [token]\n    volumes: [\"data:/data\"]\n" +
				"tasks:\n  migrate: {service: web, command: [bin/migrate]}\n  console: {service: web, command: bin/console, secrets: [key], server: c, timeout: 0s}\n",
			want: map[string]string{
				"tasks.migrate.entrypoint": "[bin/entry]", "tasks.migrate.secrets": "[token]", "tasks.migrate.volumes": `["data:/data"]`,
				"tasks.migrate.files": absent, "tasks.migrate.server": "b", "tasks.migrate.timeout": "10m", "tasks.migrate.environment": "{}",
				"tasks.console.volumes": `["data:/data"]`,
			},
			held: map[string]string{"tasks.console.secrets": "[key]", "tasks.console.server": "c", "tasks.console.timeout": "0s"},
		},
		{
			name: "task_on_the_one_server_of_the_inventory", text: minimal + "tasks:\n  migrate: {service: web, command: [bin/migrate]}\n",
			want: map[string]string{"tasks.migrate.server": "web-1", "tasks.migrate.entrypoint": absent, "tasks.migrate.volumes": absent},
		},
		{
			name: "hook_entries_by_their_hook_point",
			text: minimal + "  db: {stateful: true, image: \"postgres:17.2\"}\nhooks:\n  pre-deploy: [{run: bin/check}, bin/notify]\n" +
				"  pre-switch: [{run: bin/migrate, in: release}]\n  on-failure: [{run: bin/alert}]\n  finally: [{run: bin/tidy, timeout: 2m}]\n",
			want: map[string]string{
				"hooks.pre-deploy.0.in": "local", "hooks.pre-deploy.0.timeout": "10m", "hooks.pre-deploy.0.required": "false",
				"hooks.pre-deploy.0.secrets": "[]", "hooks.pre-deploy.0.pass_environment": "[]", "hooks.pre-deploy.0.service": absent,
				// The only application service that is enabled.
				"hooks.pre-switch.0.service": "web", "hooks.pre-switch.0.pass_environment": absent, "hooks.pre-switch.0.timeout": "10m",
				"hooks.on-failure.0.timeout": "60s", "hooks.finally.0.in": "local",
				"hooks.pre-build": "[]", "hooks.post-deploy": "[]", "services.db.pre_update": "[]",
			},
			held: map[string]string{"hooks.pre-deploy.1": "bin/notify", "hooks.finally.0.timeout": "2m"},
		},
		{
			// A configuration without the key ingress expresses no
			// settings of the shared ingress.
			name: "no_settings_of_the_shared_ingress", text: minimal,
			want: map[string]string{
				"ingress": absent, "registry.verify": absent, "registry.transfer.port": "15050", "registry.additional": "{}",
				"registry.transfer.image": absent, "deploy.batch_size": "100%", "deploy.parallel_services": "false", "aliases": "{}",
				"build.source": "commit", "build.allow_dirty": "false", "build.platforms": absent, "build.sbom": "false",
			},
		},
		{
			name: "complete_settings_of_the_shared_ingress", text: minimal + "ingress: {log_level: warn}\n",
			want: map[string]string{
				"ingress.publish": "true", "ingress.bind": "public", "ingress.http_port": "80", "ingress.https_port": "443", "ingress.http3": "true",
				"ingress.stop_timeout": "30s", "ingress.stream_close_delay": "0s", "ingress.access_log": "true", "ingress.trusted_proxies": "[]",
				"ingress.timeouts.read_header": "1m", "ingress.timeouts.idle": "5m", "ingress.max_header_size": "16KiB",
				"ingress.log_max_size": "20MiB", "ingress.log_max_files": "5", "ingress.metrics.enabled": "false", "ingress.metrics.port": "9180",
				"ingress.metrics.bind": "loopback", "ingress.metrics.allow": "[]",
				"ingress.image": absent, "ingress.mem_limit": absent, "ingress.acme": absent, "ingress.snippets": absent,
			},
			held: map[string]string{"ingress.log_level": "warn"},
		},
		{
			name: "ingress_that_publishes_no_port", text: minimal + "ingress: {publish: false, acme: {dns: {provider: example}}}\n",
			want: map[string]string{"ingress.http3": "false", "ingress.acme.dns.arguments": "[]", "ingress.acme.dns.options": "{}", "ingress.acme.ca": absent},
		},
		{
			name: "signature_policy", text: minimal + "registry: {server: registry.example.com, verify: {key: keys/cosign.pub}}\n",
			want: map[string]string{"registry.verify.timeout": "60s", "registry.verify.trusted_root": absent},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			environment := tt.environment
			if environment == "" {
				environment = DefaultEnvironment
			}
			document := effectiveOf(t, tt.text, environment).Document
			check := func(expected map[string]string, supplied bool) {
				for path, want := range expected {
					e, found := entryAt(document, strings.Split(path, ".")...)
					got := absent
					if found {
						got = dump(e.Value)
					}
					switch {
					case got != want:
						t.Errorf("%s: got %s, want %s", path, got, want)
					case found && e.Default != supplied:
						t.Errorf("%s: got a value that a default supplied: %t, want %t", path, e.Default, supplied)
					}
				}
			}
			check(tt.want, true)
			check(tt.held, false)
		})
	}
}

// A key that the entry of an environment removes has no value, so its
// built-in default applies.
//
// Spec: CFG-027
// Spec: CFG-029
func TestResolve_RemovedKeyTakesItsDefault(t *testing.T) {
	text := service("stop_timeout: 10s", "restart: always", "health: {readiness_timeout: 45s}") +
		"deploy: {stop_timeout: 20s, keep_releases: 9}\n" +
		"environments:\n" +
		"  staging:\n    services: {web: {stop_timeout: null, restart: null}}\n" +
		"  production:\n    deploy: {stop_timeout: null}\n    services: {web: {stop_timeout: null, health: null}}\n"
	tests := []struct {
		environment string
		path        string
		want        string
	}{
		// The timeout of the service follows that of the project again.
		{environment: "staging", path: "services.web.stop_timeout", want: "20s"},
		{environment: "staging", path: "services.web.restart", want: "unless-stopped"},
		{environment: "production", path: "deploy.stop_timeout", want: "30s"},
		{environment: "production", path: "services.web.stop_timeout", want: "30s"},
		{environment: "production", path: "services.web.health.readiness_timeout", want: "30s"},
	}
	for _, tt := range tests {
		t.Run(tt.environment+"_"+tt.path, func(t *testing.T) {
			effective := effectiveOf(t, text, tt.environment)
			e, found := entryAt(effective.Document, strings.Split(tt.path, ".")...)
			if !found || dump(e.Value) != tt.want || !e.Default {
				t.Errorf("%s in %s: got %+v, %t, want the default %s", tt.path, tt.environment, e, found, tt.want)
			}
			if len(effective.Removed) == 0 {
				t.Errorf("removed keys of %s: got none, want those of the entry", tt.environment)
			}
		})
	}
	// A key that the entry does not remove keeps its value.
	effective := effectiveOf(t, text, "production")
	if e, _ := entryAt(effective.Document, "deploy", "keep_releases"); e.Value == nil || e.Value.Text != "9" || e.Default {
		t.Errorf("deploy.keep_releases in production: got %+v, want the value 9 of the file", e)
	}
}

// The rules of step 10 go by what the file holds where a requirement
// concerns a value that is written: a built-in default that stands in the
// effective configuration is no such value, and no diagnostic is located
// at it.
//
// Spec: CFG-029
// Spec: CFG-034
func TestResolve_NoRuleTakesADefaultForAWrittenValue(t *testing.T) {
	tests := []struct {
		name string
		text string
		// want holds the codes of the diagnostics.
		want []string
	}{
		// The default of health.stable_period follows this readiness
		// timeout, so it is shorter. Only a written period is refused.
		{name: "running_period_and_a_short_readiness_timeout", text: service("health: {readiness_timeout: 5s}")},
		// The warning for a long stop timeout concerns the key of a
		// service, which here follows that of the project.
		{name: "stop_timeout_that_follows_the_project", text: minimal + "deploy: {stop_timeout: 10m}\n"},
		// The default of assets.keep_releases follows this limit.
		{name: "kept_assets_and_one_kept_release", text: service("assets: {path: /app/public}") + "deploy: {keep_releases: 1}\n"},
		// The keys of the HTTP probe and the drain timeout have no
		// default on a service without a route, and the key replacement
		// none on a stateful service.
		{name: "service_without_a_route", text: minimal},
		{name: "stateful_service", text: service("stateful: true", `volumes: ["data:/data"]`, "publish: [{published: 5432, exposure: loopback}]")},
		// One route sets the TLS mode of the host name, the other takes it.
		{
			name: "setting_of_a_host_name_on_one_route",
			text: service("port: 8080", "routes:", `  - {hosts: [a.example.com], tls: "off", access_log: {enabled: false}}`, "  - {hosts: [a.example.com], paths: [/api]}"),
		},
		// A configuration without the key ingress states no ports of the
		// ingress, so a mapping on port 80 collides with nothing.
		{name: "published_port_without_settings_of_the_ingress", text: service("port: 8080", "routes: [{hosts: [a.example.com]}]", "publish: [{published: 80, exposure: public}]")},
		{
			name: "published_port_with_settings_of_the_ingress",
			text: service("port: 8080", "routes: [{hosts: [a.example.com]}]", "publish: [{published: 443, protocol: udp, exposure: public}]") + "ingress: {}\n",
			want: []string{codeKeyConflict},
		},
		// Two services name one repository. Their build settings are
		// compared as they are written.
		{
			name: "build_settings_as_they_are_written",
			text: minimal + "  a: {image: example/job, build: {}}\n  b: {image: example/job, build: {context: .}}\n",
			want: []string{codeKeyConflict},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, diags := decodeText(t, tt.text, "1.4.0")
			if cfg == nil {
				t.Fatalf("decode: got %v, want a configuration", diags)
			}
			diags, err := cfg.Diagnose(DefaultEnvironment, nil, false)
			if err != nil {
				t.Fatalf("Diagnose: got error %v, want none", err)
			}
			var got []string
			for _, d := range diags {
				got = append(got, d.Code)
				if d.Line < 1 || d.Column < 1 {
					t.Errorf("diagnostic: got %+v, want the place of a value that the file holds", d)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("diagnostics: got %v, want the codes %v", diags, tt.want)
			}
		})
	}
}

// Spec: CFG-029
func TestResolve_SettingsOfTheInvocation(t *testing.T) {
	workingTree := Setting{Path: []string{"build", "source"}, Text: "working_tree", Option: "--working-tree"}
	t.Run("option_over_a_default", func(t *testing.T) {
		cfg, _ := decodeText(t, minimal, "1.4.0")
		before := dump(cfg.Document)
		effective, err := cfg.Resolve(DefaultEnvironment, nil, workingTree)
		if err != nil {
			t.Fatalf("Resolve: got error %v, want none", err)
		}
		e, found := entryAt(effective.Document, "build", "source")
		if !found || e.Value.Text != "working_tree" || e.Option != "--working-tree" || e.Default || e.Variable != "" || e.KeyPos != (Position{}) {
			t.Errorf("build.source: got %+v, want the value of the option, which names the option and has no place in the file", e)
		}
		// The value counts for the invocation only: the file is not
		// changed, and the next invocation has the default again.
		if after := dump(cfg.Document); after != before {
			t.Errorf("document of the file: got %s, want %s", after, before)
		}
		again, err := cfg.Resolve(DefaultEnvironment, nil)
		if err != nil {
			t.Fatalf("Resolve without the option: got error %v, want none", err)
		}
		if e, _ := entryAt(again.Document, "build", "source"); e.Value == nil || e.Value.Text != "commit" || !e.Default {
			t.Errorf("build.source without the option: got %+v, want the default commit", e)
		}
	})
	t.Run("option_over_a_value_of_the_file", func(t *testing.T) {
		text := minimal + "build:\n  allow_dirty: false\n  source: commit\n"
		effective := effectiveOf(t, text, DefaultEnvironment, Setting{Path: []string{"build", "allow_dirty"}, Text: "true", Option: "--allow-dirty"}, workingTree)
		build, _ := entryAt(effective.Document, "build")
		if got, want := dump(build.Value), "{allow_dirty: \"true\", source: \"working_tree\", context: ., dockerfile: Dockerfile, args: {}, labels: {}, "+
			"secrets: [], ssh: [], cache_from: [], cache_to: [], sbom: false}"; got != want {
			t.Errorf("build:\n got %s\nwant %s", got, want)
		}
		if build.Default || build.Option != "" || build.KeyPos == (Position{}) {
			t.Errorf("build: got %+v, want the entry of the file", build)
		}
	})
	t.Run("option_takes_precedence_over_a_variable", func(t *testing.T) {
		ofVariable := Setting{Path: []string{"deploy", "keep_releases"}, Text: "9", Variable: "STARSHIFT_KEEP"}
		ofOption := Setting{Path: []string{"deploy", "keep_releases"}, Text: "7", Option: "--keep"}
		for _, given := range [][]Setting{{ofVariable, ofOption}, {ofOption, ofVariable}} {
			effective := effectiveOf(t, minimal, DefaultEnvironment, given...)
			if e, _ := entryAt(effective.Document, "deploy", "keep_releases"); e.Value == nil || e.Value.Text != "7" || e.Option != "--keep" || e.Variable != "" {
				t.Errorf("deploy.keep_releases: got %+v, want the value 7 of the option", e)
			}
		}
		effective := effectiveOf(t, minimal, DefaultEnvironment, ofVariable)
		if e, _ := entryAt(effective.Document, "deploy", "keep_releases"); e.Value == nil || e.Value.Text != "9" || e.Variable != "STARSHIFT_KEEP" {
			t.Errorf("deploy.keep_releases: got %+v, want the value 9 of the variable", e)
		}
	})
	t.Run("setting_changes_its_one_key", func(t *testing.T) {
		// The services have the same defaults, which they share. A
		// setting for one of them leaves the other as it is, and a key
		// that follows another was filled in before the setting.
		text := minimal + "  worker: {}\n"
		effective := effectiveOf(t, text, DefaultEnvironment,
			Setting{Path: []string{"services", "web", "health", "readiness_timeout"}, Text: "5s", Option: "--readiness"},
			Setting{Path: []string{"deploy", "stop_timeout"}, Text: "50s", Option: "--stop"})
		for path, want := range map[string]string{
			"services.web.health.readiness_timeout":    `"5s"`,
			"services.web.health.stable_period":        "10s",
			"services.worker.health.readiness_timeout": "30s",
			"deploy.stop_timeout":                      `"50s"`,
			"services.web.stop_timeout":                "30s",
		} {
			if e, found := entryAt(effective.Document, strings.Split(path, ".")...); !found || dump(e.Value) != want {
				t.Errorf("%s: got %v, %t, want %s", path, e.Value, found, want)
			}
		}
		again := effectiveOf(t, text, DefaultEnvironment)
		if e, _ := entryAt(again.Document, "services", "web", "health", "readiness_timeout"); e.Value == nil || e.Value.Text != "30s" {
			t.Errorf("services.web.health.readiness_timeout without the option: got %+v, want the default 30s", e)
		}
	})
	t.Run("setting_is_no_value_of_the_file", func(t *testing.T) {
		// With publish: false the key http3 is refused where the file
		// sets it to true. A value that an option supplied is no such
		// key, and no diagnostic is located at it.
		text := minimal + "ingress: {publish: false}\n"
		effective := effectiveOf(t, text, DefaultEnvironment, Setting{Path: []string{"ingress", "http3"}, Text: "true", Option: "--http3"})
		if len(effective.Warnings) != 0 {
			t.Errorf("warnings: got %v, want none", effective.Warnings)
		}
	})
	t.Run("setting_that_cannot_be_applied", func(t *testing.T) {
		tests := []struct {
			name    string
			text    string
			setting Setting
			want    string
		}{
			{name: "key_that_is_not_in_the_index", text: minimal, setting: Setting{Path: []string{"build", "sauce"}, Text: "x", Option: "--x"}, want: "no key of that path"},
			{name: "key_that_takes_no_scalar", text: minimal, setting: Setting{Path: []string{"build", "args"}, Text: "x", Option: "--x"}, want: "no key of that path"},
			{name: "value_that_the_key_does_not_take", text: minimal, setting: Setting{Path: []string{"build", "source"}, Text: "sideways", Option: "--x"}, want: "the value is not accepted"},
			{name: "value_outside_the_range", text: minimal, setting: Setting{Path: []string{"deploy", "keep_releases"}, Text: "0", Variable: "X"}, want: "the value is not accepted"},
			{name: "no_origin", text: minimal, setting: Setting{Path: []string{"build", "source"}, Text: "commit"}, want: "not exactly one"},
			{name: "two_origins", text: minimal, setting: Setting{Path: []string{"build", "source"}, Text: "commit", Option: "--x", Variable: "X"}, want: "not exactly one"},
			{name: "no_key", text: minimal, setting: Setting{Text: "commit", Option: "--x"}, want: "names no key"},
			{
				name: "map_that_the_configuration_does_not_hold", text: minimal + "build: false\nregistry: {server: registry.example.com}\n",
				setting: workingTree, want: "holds no map at build",
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				cfg, _ := decodeText(t, tt.text, "1.4.0")
				effective, err := cfg.Resolve(DefaultEnvironment, nil, tt.setting)
				var fault *SettingError
				if effective != nil || !errors.As(err, &fault) || !strings.Contains(fault.Error(), tt.want) {
					t.Errorf("Resolve: got configuration %t and error %v, want only a *SettingError with %q", effective != nil, err, tt.want)
				}
			})
		}
	})
}

// Spec: CFG-029
// Spec: SVC-006
func TestEffective_OnServer(t *testing.T) {
	// The configuration of case CFG-043-3, with a service beside it that
	// does not run on the server.
	text := "version: 1\nproject: myapp\nservers:\n  worker-1: 192.0.2.1\n  worker-3: {host: 192.0.2.3, groups: [workers-eu]}\n" +
		"services:\n" +
		"  worker:\n    servers: [worker-3]\n    environment: {QUEUES: default}\n" +
		"    server_environment:\n      workers-eu: {REGION: eu}\n      worker-3: {QUEUES: \"default,slow\"}\n" +
		"  web:\n    servers: [worker-1]\n    environment: {REGION: none}\n    server_environment:\n      worker-1: {NODE: \"1\"}\n" +
		"  plain:\n    servers: [worker-3]\n    server_environment:\n      worker-3: {ONLY: here}\n" +
		"  idle:\n    servers: [worker-3]\n    enabled: false\n    server_environment:\n      worker-3: {ONLY: here}\n"
	effective := effectiveOf(t, text, DefaultEnvironment)
	before := dump(effective.Document)

	applied, found := effective.OnServer("worker-3")
	if !found || applied.Server != "worker-3" || applied.Environment != effective.Environment {
		t.Fatalf("OnServer(worker-3): got %+v, %t, want the configuration as it applies to the server", applied, found)
	}
	tests := []struct {
		path string
		want string
	}{
		// The entry of the group applies, and that of the server wins.
		{path: "services.worker.environment", want: `{QUEUES: "default,slow", REGION: eu}`},
		// The key server_environment stays as it is written.
		{path: "services.worker.server_environment", want: `{workers-eu: {REGION: eu}, worker-3: {QUEUES: "default,slow"}}`},
		// A service that does not run on the server keeps its variables.
		{path: "services.web.environment", want: `{REGION: none}`},
		// A service without the key environment gets it.
		{path: "services.plain.environment", want: `{ONLY: here}`},
		{path: "services.worker.stop_timeout", want: "30s"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			e, found := entryAt(applied.Document, strings.Split(tt.path, ".")...)
			if !found || dump(e.Value) != tt.want {
				t.Errorf("%s on worker-3: got %v, %t, want %s", tt.path, e.Value, found, tt.want)
			}
		})
	}
	// A disabled service has no container on the server.
	if _, found := entryAt(applied.Document, "services", "idle", "environment"); found {
		t.Errorf("services.idle.environment on worker-3: got a value, want none for a disabled service")
	}
	// A variable of the result names the entry that supplied it.
	for name, want := range map[string]string{"QUEUES": "worker-3", "REGION": "workers-eu"} {
		e, _ := entryAt(applied.Document, "services", "worker", "environment", name)
		if e.Selector != want || e.KeyPos == (Position{}) {
			t.Errorf("origin of %s: got the selector %q at %+v, want %q and the place of the entry", name, e.Selector, e.KeyPos, want)
		}
	}
	if after := dump(effective.Document); after != before || effective.Server != "" {
		t.Errorf("effective configuration after OnServer:\n got %s\nwant %s", after, before)
	}

	other, found := effective.OnServer("worker-1")
	if e, _ := entryAt(other.Document, "services", "web", "environment"); !found || dump(e.Value) != `{REGION: none, NODE: "1"}` {
		t.Errorf("services.web.environment on worker-1: got %v, want the variable of the entry of the server added", e.Value)
	}
	if e, _ := entryAt(other.Document, "services", "worker", "environment"); dump(e.Value) != `{QUEUES: default}` {
		t.Errorf("services.worker.environment on worker-1: got %v, want the variables as they are written", e.Value)
	}
	if applied, found := effective.OnServer("workers-eu"); found || applied != nil {
		t.Errorf("OnServer of a group: got %v, %t, want none: a group is no server", applied, found)
	}
}

// Spec: CFG-029
// Spec: IMG-018
func TestEffective_Default(t *testing.T) {
	text := "version: 1\nproject: myapp\nbuild: {platforms: [linux/arm64]}\nservers:\n  a: 192.0.2.1\n  b: {host: 192.0.2.2, platform: linux/amd64}\n" +
		"services:\n  web: {servers: [a], stop_timeout: 5s}\ndeploy: {stop_timeout: 40s}\n"
	effective := effectiveOf(t, text, DefaultEnvironment)
	tests := []struct {
		name string
		keys []string
		want string
	}{
		// An entry in its short form holds no keys, and the keys have
		// their defaults all the same.
		{name: "key_of_an_entry_in_its_short_form", keys: []string{"servers", "a", "platform"}, want: "linux/arm64"},
		{name: "key_of_an_entry_in_its_short_form_that_is_the_same_everywhere", keys: []string{"servers", "a", "allow_unmanaged_firewall"}, want: "false"},
		// The default of a key that the file sets.
		{name: "key_that_has_a_value", keys: []string{"servers", "b", "platform"}, want: "linux/arm64"},
		{name: "key_that_follows_another", keys: []string{"services", "web", "stop_timeout"}, want: "40s"},
		{name: "top_level_key", keys: []string{"image"}, want: "myapp"},
		{name: "map_of_its_keys", keys: []string{"deploy"}, want: "{readiness_timeout: 30s, drain_timeout: 30s, stop_timeout: 30s, keep_releases: 5, batch_size: 100%, batch_pause: 0s, parallel_services: false}"},
		{name: "key_without_a_default", keys: []string{"servers", "a", "port"}},
		{name: "key_that_is_required", keys: []string{"servers", "a", "host"}},
		{name: "key_that_is_not_in_the_index", keys: []string{"servers", "a", "colour"}},
		{name: "no_key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, found := effective.Default(tt.keys...)
			switch {
			case tt.want == "" && (found || got != nil):
				t.Errorf("Default(%v): got %v, %t, want no default", tt.keys, got, found)
			case tt.want != "" && (!found || dump(got) != tt.want):
				t.Errorf("Default(%v): got %v, %t, want %s", tt.keys, got, found, tt.want)
			}
		})
	}
	if got, found := (&Effective{Document: effective.Document}).Default("image"); found || got != nil {
		t.Errorf("Default of a configuration that Resolve did not return: got %v, %t, want none", got, found)
	}
}

// The defaults of a file that is not valid are computed without a fault:
// a value that is not of the form of its key gives the keys that follow it
// nothing to go by, and every diagnostic is located at a value of the file.
//
// Spec: CFG-029
// Spec: CFG-034
func TestResolve_DefaultsOfAFileThatIsNotValid(t *testing.T) {
	tests := []struct {
		name string
		text string
	}{
		{name: "build_platforms_that_are_no_list", text: minimal + "build: {platforms: linux/amd64}\n"},
		{name: "build_platforms_with_an_entry_that_is_not_valid", text: minimal + "build: {platforms: [linux/sparc]}\n"},
		{name: "build_that_is_a_number", text: service("build: 7") + "build: 7\n"},
		{name: "deploy_that_is_a_number", text: service("port: 8080", "routes: [{hosts: [a.example.com]}]", "health: {stable_period: 5s}") + "deploy: 5\n"},
		{
			name: "timeout_of_the_project_that_is_no_duration",
			text: service("health: {command: [bin/check], stable_period: 5s}") + "deploy: {readiness_timeout: soon, keep_releases: many}\n",
		},
		{name: "ingress_that_is_a_boolean", text: service("publish: [{published: 80, exposure: public}]") + "ingress: true\n"},
		{
			name: "settings_of_the_ingress_that_are_not_valid",
			text: minimal + "ingress: {publish: maybe, http_port: web, bind: [nowhere], metrics: {enabled: 1, port: none}}\n",
		},
		{
			name: "server_that_is_a_list",
			text: "version: 1\nproject: myapp\nservers:\n  a: [192.0.2.1]\n  b: {host: 192.0.2.2, groups: eu}\nservices:\n  web: {servers: [eu]}\n" +
				"tasks:\n  run: {service: web, command: [x]}\n",
		},
		{
			name: "service_that_is_a_string",
			text: "version: 1\nproject: myapp\nservers:\n  a: 192.0.2.1\nservices:\n  web: here\ntasks:\n  run: {service: web, command: [x]}\n",
		},
		{
			name: "keys_of_a_service_of_another_kind",
			text: service("health: on", "routes: none", "logging: {driver: nope, options: many}", "volumes: {a: b}", "publish: 80", "stateful: perhaps", "enabled: sometimes"),
		},
		{
			name: "entries_of_another_kind",
			text: service("routes: [a.example.com, {hosts: a.example.com, tls: {mode: 5}, access_log: 7}]", "volumes: [{source: 5, type: disk}, 7]",
				"secrets: [{target: x}, [a]]", "publish: [80, {published: web}]"),
		},
		{
			name: "hooks_and_tasks_of_another_kind",
			text: minimal + "hooks: {pre-deploy: run, pre-switch: [{run: x, in: container}], on-failure: [[x]]}\ntasks: {a: x, b: {service: [web]}}\n" +
				"secrets: {a: 5, b: {command: [x], timeout: long}}\n",
		},
		{
			name: "top_level_keys_of_another_kind",
			text: "version: 1\nproject: myapp\nservers: none\nservices: [web]\nimage: [a]\nregistry: here\nhooks: 5\naliases: [a]\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, stages := validate(t, testFile, tt.text)
			faults := 0
			for _, diags := range stages {
				for _, d := range diags {
					if d.Severity == SeverityError {
						faults++
					}
					if d.Line < 1 || d.Column < 1 || d.Path == "" {
						t.Errorf("diagnostic: got %+v, want the place of a value that the file holds", d)
					}
				}
			}
			if faults == 0 {
				t.Errorf("diagnostics: got %v, want an error: the configuration is not valid", stages)
			}
		})
	}
}
