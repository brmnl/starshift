package config

import (
	"io/fs"
	"strconv"
	"strings"
	"testing"
)

// dumpShown writes a shown value in a compact form: a string in double
// quotes, a value of another type with the name of the type, a map in
// braces and a list in brackets.
func dumpShown(s Shown) string {
	switch s.Kind {
	case KindMap:
		parts := make([]string, 0, len(s.Entries))
		for _, e := range s.Entries {
			parts = append(parts, e.Key+": "+dumpShown(e.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case KindList:
		parts := make([]string, 0, len(s.Items))
		for _, item := range s.Items {
			parts = append(parts, dumpShown(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case KindScalar:
	}
	switch s.Type {
	case TypeBoolean:
		return "boolean(" + s.Text + ")"
	case TypeInteger:
		return "integer(" + s.Text + ")"
	case TypeDecimal:
		return "decimal(" + s.Text + ")"
	case TypeString:
	}
	return strconv.Quote(s.Text)
}

// display loads a text, resolves one environment with the given variables
// and returns the effective configuration as output shows it, with the
// built-in defaults.
func display(t *testing.T, text, environment string, set map[string]string) Shown {
	t.Helper()
	shown, _ := displayBoth(t, text, environment, set)
	return shown
}

// displayBoth does the same and returns, beside it, what output shows of
// the values that the file holds: the effective configuration without the
// entries that a built-in default supplied.
func displayBoth(t *testing.T, text, environment string, set map[string]string) (whole, held Shown) {
	t.Helper()
	cfg, diags := decodeText(t, text, "1.4.0")
	if cfg == nil {
		t.Fatalf("decode: got %v, want a configuration", diags)
	}
	effective, err := cfg.Resolve(environment, variables(set))
	if err != nil {
		t.Fatalf("Resolve(%q): got error %v, want none", environment, err)
	}
	before := dump(effective.Document)
	whole = cfg.Display(effective)
	if after := dump(effective.Document); after != before {
		t.Errorf("effective configuration after Display:\n got %s\nwant %s", after, before)
	}
	return whole, cfg.Display(&Effective{Environment: environment, Document: written(effective.Document)})
}

// part returns the part of a shown value at a key path as a compact text.
func part(t *testing.T, shown Shown, path string) string {
	t.Helper()
	found, ok := shown.Lookup(path)
	if !ok {
		t.Fatalf("Lookup(%q): got no part, want one", path)
	}
	return dumpShown(found)
}

// Spec: CFG-043
// Spec: CFG-007
// Spec: CFG-008
func TestDisplay_Types(t *testing.T) {
	text := "version: 1\nproject: myapp\nimage: registry.example.com/myapp/web\n" +
		"build:\n  allow_dirty: false\n  args:\n    RUBY_VERSION: 1.10\n    LEVEL: \"3\"\n    ENABLED: \"true\"\n" +
		"servers:\n  web-1: 192.0.2.10\n  web-2:\n    host: web2.example.com\n    port: \"2222\"\n    groups: [web]\n" +
		"services:\n  web:\n    servers: [web-1]\n    port: 8080\n    enabled: true\n    stop_timeout: 1m30s\n    mem_limit: 512m\n    cpus: 0.50\n" +
		"    command: [\"bin/server\", \"--port\", \"8080\"]\n" +
		"    environment:\n      LOG_LEVEL: info\n      WORKERS: \"4\"\n      EMPTY: \"\"\n" +
		"  worker:\n    servers: [web-2]\n    command: bin/worker --queue default\n    mem_limit: 6145KiB\n" +
		"x-note:\n  anything: [1, 2]\n"
	shown := display(t, text, DefaultEnvironment, nil)
	tests := []struct {
		path string
		want string
	}{
		{path: "version", want: `integer(1)`},
		{path: "project", want: `"myapp"`},
		{path: "build.allow_dirty", want: `boolean(false)`},
		// A plain scalar that looks like a number stays the string that it
		// is written as.
		{path: "build.args.RUBY_VERSION", want: `"1.10"`},
		{path: "build.args", want: `{RUBY_VERSION: "1.10", LEVEL: "3", ENABLED: "true"}`},
		// The short form of a server stays as it is written.
		{path: "servers.web-1", want: `"192.0.2.10"`},
		// The keys that the entry does not set follow with their defaults.
		{path: "servers.web-2", want: `{host: "web2.example.com", port: integer(2222), groups: ["web"], platform: "linux/amd64", allow_unmanaged_firewall: boolean(false)}`},
		{path: "servers.web-2.groups[0]", want: `"web"`},
		{path: "services.web.port", want: `integer(8080)`},
		{path: "services.web.enabled", want: `boolean(true)`},
		{path: "services.web.stop_timeout", want: `"1m30s"`},
		// A size is written in the largest unit that gives a whole number.
		{path: "services.web.mem_limit", want: `"512MiB"`},
		{path: "services.worker.mem_limit", want: `"6145KiB"`},
		{path: "services.web.cpus", want: `decimal(0.50)`},
		{path: "services.web.command", want: `["bin/server", "--port", "8080"]`},
		{path: "services.web.command[2]", want: `"8080"`},
		{path: "services.worker.command", want: `"bin/worker --queue default"`},
		{path: "services.web.environment", want: `{LOG_LEVEL: "info", WORKERS: "4", EMPTY: ""}`},
		// A default has the type of its key, like a value of the file.
		{path: "services.web.restart", want: `"unless-stopped"`},
		{path: "services.web.no_new_privileges", want: `boolean(true)`},
		{path: "services.web.pids_limit", want: `integer(4096)`},
		{path: "services.web.cap_drop", want: `["ALL"]`},
		{path: "services.web.health", want: `{disable: boolean(false), stable_period: "10s", readiness_timeout: "30s"}`},
		{path: "services.web.logging.options", want: `{max-size: "20m", max-file: integer(5), compress: boolean(true)}`},
		{path: "registry.transfer.port", want: `integer(15050)`},
		{path: "deploy.batch_size", want: `"100%"`},
		{path: "deploy.keep_releases", want: `integer(5)`},
		{path: "hooks.finally", want: `[]`},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := part(t, shown, tt.path); got != tt.want {
				t.Errorf("part %s: got %s, want %s", tt.path, got, tt.want)
			}
		})
	}
	t.Run("no_extension_key_and_no_environments", func(t *testing.T) {
		for _, path := range []string{"x-note", "environments"} {
			if found, ok := shown.Lookup(path); ok {
				t.Errorf("Lookup(%q): got %s, want no part", path, dumpShown(found))
			}
		}
	})
	t.Run("order_of_the_file", func(t *testing.T) {
		var keys []string
		for _, e := range shown.Entries {
			keys = append(keys, e.Key)
		}
		// The keys that only a default gives follow those of the file, in
		// the order of the index of keys.
		if got, want := strings.Join(keys, " "), "version project image build servers services registry hooks aliases deploy"; got != want {
			t.Errorf("top-level keys: got %q, want %q", got, want)
		}
	})
}

// Spec: CFG-043
// Spec: CFG-026
// Spec: CFG-027
func TestDisplay_Environment(t *testing.T) {
	text := "version: 1\nproject: myapp\nimage: example/web\n" +
		"servers:\n  web-1:\n    host: 192.0.2.10\n" +
		"services:\n  web:\n    environment:\n      LOG_LEVEL: info\n      FEATURE_BETA: \"1\"\n" +
		"environments:\n" +
		"  staging:\n" +
		"    image: example/web-staging\n" +
		"    services:\n" +
		"      web:\n" +
		"        port: \"${PORT}\"\n" +
		"  production:\n" +
		"    services:\n" +
		"      web:\n" +
		"        environment:\n" +
		"          FEATURE_BETA: null\n" +
		"          REGION: eu\n"
	tests := []struct {
		name        string
		environment string
		want        string
	}{
		{
			name: "staging", environment: "staging",
			want: `{version: integer(1), project: "myapp", image: "example/web-staging", servers: {web-1: {host: "192.0.2.10"}}, ` +
				`services: {web: {environment: {LOG_LEVEL: "info", FEATURE_BETA: "1"}, port: integer(8080)}}}`,
		},
		{
			name: "production", environment: "production",
			want: `{version: integer(1), project: "myapp", image: "example/web", servers: {web-1: {host: "192.0.2.10"}}, ` +
				`services: {web: {environment: {LOG_LEVEL: "info", REGION: "eu"}}}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The merge is that of the values of the file; the defaults
			// stand beside them.
			whole, held := displayBoth(t, text, tt.environment, map[string]string{"PORT": "8080"})
			if got := dumpShown(held); got != tt.want {
				t.Errorf("Display without the defaults:\n got %s\nwant %s", got, tt.want)
			}
			if got, want := part(t, whole, "services.web.stop_timeout"), `"30s"`; got != want {
				t.Errorf("part services.web.stop_timeout: got %s, want the default %s", got, want)
			}
		})
	}
}

// Spec: CFG-045
func TestDisplay_Redaction(t *testing.T) {
	text := "version: 1\nproject: myapp\n" +
		"registry:\n  server: registry.example.com\n  username: deploy\n  password: { secret: registry_password }\n" +
		"build:\n  args:\n    NPM_TOKEN: abc123\n    BASE: ruby\n" +
		"servers:\n  web-1:\n    host: 192.0.2.10\n" +
		"secrets:\n  registry_password:\n    environment: REGISTRY_PASSWORD\n" +
		"  db_password:\n    command: secret-store get shop/db\n" +
		"  api_token:\n    file: secrets/api-token\n" +
		"services:\n  web:\n    secrets:\n      - api_token\n      - source: db_password\n        target: database\n" +
		"    environment:\n" +
		"      API_TOKEN: abc123\n" +
		"      Api_Key: abc123\n" +
		"      SESSION_SECRET: \"\"\n" +
		"      DATABASE_URL: postgres://app:s3cret@db.internal/app\n" +
		"      MIRRORS: \"https://u1:p1@a.example.com/x https://u2@b.example.com redis://:p3@c.example.com:6379/0\"\n" +
		"      UPSTREAM_AUTH: \"Bearer ${API_TOKEN}\"\n" +
		"      REGION: \"${REGION}\"\n" +
		"      FROM_SECRET: { secret: db_password }\n" +
		"      PLAIN: value\n"
	set := map[string]string{"API_TOKEN": "tok-9f3a71c2", "REGION": "eu-central"} //nolint:gosec // The map is the environment of a test; its values are examples, and none is a credential.
	shown := display(t, text, DefaultEnvironment, set)
	tests := []struct {
		path string
		want string
	}{
		// A name that the user chose and that is sensitive.
		{path: "services.web.environment.API_TOKEN", want: `"[redacted]"`},
		{path: "services.web.environment.Api_Key", want: `"[redacted]"`},
		{path: "services.web.environment.SESSION_SECRET", want: `"[redacted]"`},
		{path: "build.args.NPM_TOKEN", want: `"[redacted]"`},
		{path: "build.args.BASE", want: `"ruby"`},
		// The password of a URL.
		{path: "services.web.environment.DATABASE_URL", want: `"postgres://app:[redacted]@db.internal/app"`},
		{path: "services.web.environment.MIRRORS", want: `"https://u1:[redacted]@a.example.com/x https://u2@b.example.com redis://:[redacted]@c.example.com:6379/0"`},
		// A value that holds a variable with a sensitive name.
		{path: "services.web.environment.UPSTREAM_AUTH", want: `"[redacted]"`},
		{path: "services.web.environment.REGION", want: `"eu-central"`},
		{path: "services.web.environment.PLAIN", want: `"value"`},
		// A secret is a reference by its name and the kind of its source.
		{path: "services.web.environment.FROM_SECRET", want: `{secret: "db_password"}`},
		{path: "registry.password", want: `{secret: "registry_password"}`},
		{path: "services.web.secrets", want: `["api_token", {source: "db_password", target: "database", mode: "0400"}]`},
		{path: "secrets.registry_password", want: `{environment: "REGISTRY_PASSWORD", format: "text"}`},
		{path: "secrets.db_password", want: `{command: "secret-store get shop/db", format: "text", timeout: "30s", pass_environment: []}`},
		{path: "secrets.api_token", want: `{file: "secrets/api-token", format: "text"}`},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := part(t, shown, tt.path); got != tt.want {
				t.Errorf("part %s: got %s, want %s", tt.path, got, tt.want)
			}
		})
	}
	whole := dumpShown(shown)
	for _, value := range []string{"abc123", "s3cret", "tok-9f3a71c2", `"p1`, ":p3@"} {
		if strings.Contains(whole, value) {
			t.Errorf("Display: got %s, want it not to hold %q", whole, value)
		}
	}
}

// Spec: CFG-045
func TestWithoutPasswords(t *testing.T) {
	//nolint:gosec // The URLs are examples of the test; none of their passwords is in use.
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "no_url", text: "bin/server --port 8080", want: "bin/server --port 8080"},
		{name: "url_without_user_information", text: "https://example.com/a@b:c", want: "https://example.com/a@b:c"},
		{name: "url_with_a_user_only", text: "ssh://deploy@example.com", want: "ssh://deploy@example.com"},
		{name: "url_with_an_empty_password", text: "ssh://deploy:@example.com", want: "ssh://deploy:@example.com"},
		{name: "url_with_a_password", text: "postgres://app:s3cret@db.internal/app", want: "postgres://app:[redacted]@db.internal/app"},
		{name: "password_without_a_user", text: "redis://:s3cret@cache:6379", want: "redis://:[redacted]@cache:6379"},
		{name: "password_with_an_at_sign", text: "https://u:p@ss@example.com/", want: "https://u:[redacted]@example.com/"},
		{name: "password_with_a_colon", text: "https://u:p:q@example.com/", want: "https://u:[redacted]@example.com/"},
		{name: "address_in_brackets", text: "postgres://app:s3cret@[2001:db8::10]:5432/app", want: "postgres://app:[redacted]@[2001:db8::10]:5432/app"},
		{name: "scheme_with_other_characters", text: "git+ssh://u:p4ss@example.com/repo", want: "git+ssh://u:[redacted]@example.com/repo"},
		{name: "url_inside_a_text", text: "see https://u:p4ss@example.com for more", want: "see https://u:[redacted]@example.com for more"},
		{name: "two_urls", text: "a://u:one@x,b://u:two@y", want: "a://u:[redacted]@x,b://u:[redacted]@y"},
		{name: "url_in_a_query", text: "https://example.com/?next=https://u:p4ss@x/", want: "https://example.com/?next=https://u:[redacted]@x/"},
		// A password that holds "/", "?" or "#" as it stands is no valid
		// URL, and programs accept it all the same. It is hidden too, at
		// the price of the case "port_and_an_at_sign_in_the_path".
		{name: "password_with_a_slash", text: "postgres://app:pa/ss@db.internal/app", want: "postgres://app:[redacted]@db.internal/app"},
		{name: "password_that_begins_with_a_slash", text: "postgres://app:/pass@db/app", want: "postgres://app:[redacted]@db/app"},
		{name: "password_with_a_question_mark_and_a_hash", text: "amqp://u:p?a#b@mq:5672/", want: "amqp://u:[redacted]@mq:5672/"},
		{name: "password_with_a_slash_and_an_at_sign", text: "https://u:p/a@b@example.com/x", want: "https://u:[redacted]@example.com/x"},
		{name: "password_with_a_slash_inside_a_text", text: "db postgres://app:pa/ss@db/app, mail a@b", want: "db postgres://app:[redacted]@db/app, mail a@b"},
		{name: "port_and_an_at_sign_in_the_path", text: "https://example.com:8443/users/@me", want: "https://example.com:[redacted]@me"},
		{name: "at_sign_in_the_path_without_a_colon", text: "https://example.com/users/@me", want: "https://example.com/users/@me"},
		{name: "at_sign_in_the_query_without_a_colon", text: "https://example.com/?mail=a@b.example", want: "https://example.com/?mail=a@b.example"},
		{name: "address_in_brackets_and_an_at_sign_in_the_path", text: "http://[2001:db8::1]:8080/@me", want: "http://[2001:db8::1]:8080/@me"},
		{name: "port_without_an_at_sign", text: "https://example.com:8443/a/b", want: "https://example.com:8443/a/b"},
		{name: "no_scheme", text: "://u:p4ss@example.com", want: "://u:p4ss@example.com"},
		{name: "scheme_of_digits", text: "12://u:p4ss@example.com", want: "12://u:p4ss@example.com"},
		{name: "separator_at_the_end", text: "https://", want: "https://"},
		{name: "empty", text: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := withoutPasswords(tt.text); got != tt.want {
				t.Errorf("withoutPasswords(%q): got %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

// Spec: CFG-043
func TestShown_Lookup(t *testing.T) {
	text := "version: 1\nproject: myapp\n" +
		"build:\n  labels:\n    org.opencontainers.image.title: shop\n    org: other\n" +
		"servers:\n  web: 192.0.2.10\n  web-2:\n    host: 192.0.2.11\n    groups: [a, b]\n" +
		"services:\n  web:\n    servers: [web]\n    command: [bin/server, --verbose]\n"
	shown := display(t, text, DefaultEnvironment, nil)
	tests := []struct {
		path string
		// want is the part in the compact form, or empty for a path that
		// names no part.
		want string
	}{
		{path: "project", want: `"myapp"`},
		{path: "servers.web", want: `"192.0.2.10"`},
		{path: "servers.web-2.host", want: `"192.0.2.11"`},
		{path: "servers.web-2.groups", want: `["a", "b"]`},
		{path: "servers.web-2.groups[0]", want: `"a"`},
		{path: "servers.web-2.groups[1]", want: `"b"`},
		{path: "services.web.command[1]", want: `"--verbose"`},
		// A key that holds a full stop is found as it is written.
		{path: "build.labels.org.opencontainers.image.title", want: `"shop"`},
		{path: "build.labels.org", want: `"other"`},
		{path: "servers.web-2.groups[2]"},
		{path: "servers.web-2.groups[-1]"},
		{path: "servers.web-2.groups[01]"},
		{path: "servers.web-2.groups[a]"},
		{path: "servers.web-2.groups[0"},
		{path: "servers.web-2.groups[0]x"},
		{path: "servers.web-2.groups.0"},
		{path: "servers.web-2[0]"},
		{path: "servers.web-"},
		{path: "servers.web."},
		{path: "servers."},
		{path: ".servers"},
		{path: "project.name"},
		{path: "project[0]"},
		{path: "Project"},
		{path: "servers.web-3"},
		{path: "build.labels.org.opencontainers"},
		{path: "[0]"},
	}
	for _, tt := range tests {
		t.Run(label(tt.path), func(t *testing.T) {
			found, ok := shown.Lookup(tt.path)
			if ok != (tt.want != "") {
				t.Fatalf("Lookup(%q): got a part: %t, want one: %t", tt.path, ok, tt.want != "")
			}
			if ok && dumpShown(found) != tt.want {
				t.Errorf("Lookup(%q): got %s, want %s", tt.path, dumpShown(found), tt.want)
			}
		})
	}
	t.Run("empty_path", func(t *testing.T) {
		if found, ok := shown.Lookup(""); !ok || dumpShown(found) != dumpShown(shown) {
			t.Errorf("Lookup(\"\"): got %s, %t, want the value itself", dumpShown(found), ok)
		}
	})
}

// label returns a key path as the name of a subtest.
func label(path string) string {
	return strings.NewReplacer(" ", "_", "/", "_").Replace(path)
}

// Every fixture of the structural validation that is valid is shown without
// a value that the rules keep out of output, and every scalar has a type.
//
// Spec: CFG-043
// Spec: CFG-045
func TestDisplay_Fixtures(t *testing.T) {
	folder, names := fixtures(t)
	for _, name := range names {
		t.Run(strings.TrimSuffix(name, ".yaml"), func(t *testing.T) {
			content, err := fs.ReadFile(folder, name)
			if err != nil {
				t.Fatalf("read %s: got error %v, want none", name, err)
			}
			text := string(content)
			cfg, err := decode(Source{Name: name}, content, "1.4.0")
			if err != nil {
				// The fixture is not valid as a whole, so it has no
				// effective configuration.
				return
			}
			environments := cfg.Environments
			if len(environments) == 0 {
				environments = []string{DefaultEnvironment}
			}
			for _, environment := range environments {
				effective, err := cfg.Resolve(environment, variables(variablesOf(text)))
				if err != nil {
					continue
				}
				shown := cfg.Display(effective)
				checkShown(t, shown, effective.Document)
			}
		})
	}
}

// checkShown checks that a shown value has the shape of the value of the
// effective configuration that it shows.
func checkShown(t *testing.T, shown Shown, n *Node) {
	t.Helper()
	if shown.Kind != n.Kind {
		t.Fatalf("kind: got %d, want that of the effective configuration, %d", shown.Kind, n.Kind)
	}
	switch n.Kind {
	case KindMap:
		if len(shown.Entries) != len(n.Entries) {
			t.Fatalf("entries: got %d, want %d", len(shown.Entries), len(n.Entries))
		}
		for i, e := range n.Entries {
			if shown.Entries[i].Key != e.Key {
				t.Fatalf("key: got %q, want %q", shown.Entries[i].Key, e.Key)
			}
			checkShown(t, shown.Entries[i].Value, e.Value)
		}
	case KindList:
		if len(shown.Items) != len(n.Items) {
			t.Fatalf("items: got %d, want %d", len(shown.Items), len(n.Items))
		}
		for i, item := range n.Items {
			checkShown(t, shown.Items[i], item)
		}
	case KindScalar:
		if shown.Type < TypeString || shown.Type > TypeDecimal {
			t.Errorf("type of the scalar %q: got %d, want a type of output", n.Text, shown.Type)
		}
	}
}
