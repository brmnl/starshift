package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// semanticCase is a configuration with the diagnostics that the validation
// of the effective configuration of one environment reports for it.
type semanticCase struct {
	name string
	text string
	// environment is the environment that is validated. An empty one is
	// the environment default.
	environment string
	set         map[string]string
	want        []expected
}

// runSemanticCases resolves each configuration with every step and
// compares its diagnostics. A configuration without an error has an
// effective configuration, also when it has warnings.
func runSemanticCases(t *testing.T, tests []semanticCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			environment := tt.environment
			if environment == "" {
				environment = DefaultEnvironment
			}
			effective, diags := validateIn(t, tt.text, environment, tt.set)
			compare(t, diags, tt.want)
			checkRendered(t, tt.text, environment, tt.set, diags)
			if got := effective != nil; got != !diags.HasErrors() {
				t.Errorf("effective configuration: got %t, want %t", got, !diags.HasErrors())
			}
			// No diagnostic holds the value of a variable, unless the
			// value is a word of the expected message itself.
			var expectedText strings.Builder
			for _, w := range tt.want {
				expectedText.WriteString(strings.Join(w.contains, " "))
			}
			for _, d := range diags {
				for name, value := range tt.set {
					if len(value) >= 4 && !strings.Contains(expectedText.String(), value) && strings.Contains(d.String(), value) {
						t.Errorf("diagnostic: got %q, want it without the value of %s", d.String(), name)
					}
				}
			}
		})
	}
}

// warning returns what is expected of one warning.
func warning(code, path string, line int, contains ...string) expected {
	return expected{severity: SeverityWarning, code: code, path: path, line: line, contains: contains}
}

// Spec: CFG-015, CFG-032
func TestSemantic_RequiredKeys(t *testing.T) {
	runSemanticCases(t, []semanticCase{
		{name: "minimal_configuration", text: minimal},
		{
			name: "no_servers",
			text: "version: 1\nproject: myapp\nservices:\n  web: {}\n",
			want: []expected{fault(codeKeyMissing, "servers", 1, "the required key is missing", "the inventory holds no server")},
		},
		{
			name: "empty_inventory",
			text: "version: 1\nproject: myapp\nservers: {}\nservices:\n  web: {}\n",
			want: []expected{fault(codeKeyMissing, "servers", 3, "the inventory is empty")},
		},
		{
			name: "no_services",
			text: "version: 1\nproject: myapp\nservers:\n  web-1: 192.0.2.10\n",
			want: []expected{fault(codeKeyMissing, "services", 1, "at least one service")},
		},
		{
			name: "required_keys_below_the_top_level",
			text: keys("tasks:", "  migrate: {}", "hooks:", "  pre-deploy:", "    - {name: check}"),
			want: []expected{
				fault(codeKeyMissing, "tasks.migrate.command", 9, "the required key is missing"),
				fault(codeKeyMissing, "tasks.migrate.service", 9, "the required key is missing"),
				fault(codeKeyMissing, "hooks.pre-deploy[0].run", 12, "the required key is missing"),
			},
		},
		{
			name: "server_entry_without_a_host",
			text: "version: 1\nproject: myapp\nservers:\n  web-1: {user: deploy}\nservices:\n  web: {}\n",
			want: []expected{fault(codeKeyMissing, "servers.web-1.host", 4)},
		},
	})
}

// Spec: CFG-027, CFG-031, CFG-032
func TestSemantic_RequiredKeyThatAnEntrySuppliesOrRemoves(t *testing.T) {
	removal := minimal + "environments:\n  staging: {}\n  production:\n    servers: null\n"
	parts := "version: 1\nproject: myapp\nservices:\n  web: {}\nenvironments:\n" +
		"  staging: {servers: {web-1: 192.0.2.10}}\n  production: {servers: {web-1: 192.0.2.20}}\n  qa: {}\n"
	tests := []semanticCase{
		{name: "environment_that_keeps_the_key", text: removal, environment: "staging"},
		{
			name: "removal_that_leaves_a_required_key_without_a_value", text: removal, environment: "production",
			want: []expected{fault(codeKeyMissing, "environments.production.servers", 11, "the required key is missing", "removes the key on line 11")},
		},
		{name: "entry_that_supplies_the_key", text: parts, environment: "staging"},
		{name: "another_entry_that_supplies_the_key", text: parts, environment: "production"},
		{
			name: "entry_that_does_not_supply_the_key", text: parts, environment: "qa",
			want: []expected{fault(codeKeyMissing, "servers", 1, "the required key is missing")},
		},
	}
	runSemanticCases(t, tests)
	// A diagnostic names the environment for what is written in its
	// entry: the removal is, and the key that no entry supplies is not.
	// The command names the environment that it validates.
	for environment, want := range map[string]string{"production": "production", "qa": ""} {
		t.Run("environment_of_the_diagnostic_for_"+environment, func(t *testing.T) {
			text := removal
			if environment == "qa" {
				text = parts
			}
			_, diags := validateIn(t, text, environment, nil)
			if len(diags) != 1 || diags[0].Environment != want {
				t.Errorf("diagnostics: got %v, want one with the environment %q", diags, want)
			}
		})
	}
}

// Spec: CFG-032
func TestSemantic_References(t *testing.T) {
	removed := "version: 1\nproject: myapp\nservers:\n  web-1: 192.0.2.10\n  web-2: 192.0.2.11\nservices:\n  web:\n    servers: [web-2]\n" +
		"environments:\n  staging: {}\n  production:\n    servers:\n      web-2: null\n"
	runSemanticCases(t, []semanticCase{
		{
			name: "secret_that_is_not_declared",
			text: service("environment:", "  API_KEY: {secret: api_key}"),
			want: []expected{fault(codeReference, "services.web.environment.API_KEY.secret", 9, "the secret api_key is not declared")},
		},
		{
			name: "secret_that_is_declared",
			text: service("environment:", "  API_KEY: {secret: api_key}") + "secrets:\n  api_key: {environment: NOT_SET_ANYWHERE}\n",
		},
		{
			name: "server_that_the_selected_environment_removes", text: removed, environment: "production",
			want: []expected{
				fault(codeNoServer, "services.web.servers", 8, "the service web", "production"),
				fault(codeReference, "services.web.servers[0]", 8, "the service web", "web-2", "neither a server nor a group"),
			},
		},
		{name: "error_of_another_environment_only", text: removed, environment: "staging"},
		{
			name: "group_service_and_task_references",
			text: keys("tasks:", "  migrate: {service: wbe, command: [x]}") + "  console: {service: web, command: [x], server: web-9}\n",
			want: []expected{
				fault(codeReference, "tasks.migrate.service", 9, "the task migrate", "wbe", "not defined"),
				fault(codeReference, "tasks.console.server", 10, "the task console", "web-9"),
			},
		},
		{
			name: "name_that_a_variable_gives",
			text: service("servers: [\"${SERVER}\"]", "environment:", "  KEY: {secret: \"${ITS_NAME}\"}"),
			set:  map[string]string{"SERVER": "web-9", "ITS_NAME": "undeclared_name"},
			want: []expected{
				fault(codeNoServer, "services.web.servers", 8),
				fault(codeReference, "services.web.servers[0]", 8, "the entry that the reference to the variable SERVER gives"),
				fault(codeReference, "services.web.environment.KEY.secret", 10, "the secret that the reference to the variable ITS_NAME gives"),
			},
		},
		{
			name: "name_that_a_variable_gives_and_that_is_defined",
			text: service("servers: [\"${SERVER}\"]"), set: map[string]string{"SERVER": "web-1"},
		},
	})
}

// Spec: CFG-028
func TestSemantic_DisabledService(t *testing.T) {
	text := "version: 1\nproject: myapp\nservers:\n  web-1: 192.0.2.10\nservices:\n  web: {needs: [demo]}\n" +
		"  demo: {enabled: false, servers: [not-in-the-inventory]}\n" +
		"tasks:\n  report: {service: demo, command: [report]}\n" +
		"environments:\n  staging:\n    services: {demo: {enabled: true, servers: [web-1]}}\n  production: {}\n"
	runSemanticCases(t, []semanticCase{
		{name: "enabled_in_the_selected_environment", text: text, environment: "staging"},
		{
			name: "disabled_in_the_selected_environment", text: text, environment: "production",
			want: []expected{
				fault(codeReferenceDisabled, "services.web.needs[0]", 6, "the service web", "the service demo", "disabled in the environment production"),
				fault(codeReferenceDisabled, "tasks.report.service", 9, "the task report", "the service demo", "disabled"),
			},
		},
	})
}

// Spec: CFG-033
func TestSemantic_Severity(t *testing.T) {
	runSemanticCases(t, []semanticCase{
		{
			name: "warnings_do_not_make_the_configuration_invalid",
			text: service("command: \"migrate && serve\"", "stop_timeout: 10m"),
			want: []expected{
				warning(codeShellSyntax, "services.web.command", 8, "no shell interprets"),
				warning(codeLongStop, "services.web.stop_timeout", 9),
			},
		},
		{
			name: "error_and_warning_in_the_order_of_their_positions",
			text: service("command: \"migrate && serve\"", "needs: [missing]", "stop_timeout: 10m"),
			want: []expected{
				warning(codeShellSyntax, "services.web.command", 8),
				fault(codeReference, "services.web.needs[0]", 9),
				warning(codeLongStop, "services.web.stop_timeout", 10),
			},
		},
		{
			name: "warning_about_a_variable_with_a_sensitive_name",
			text: service("environment:", "  DATABASE_PASSWORD: ${DB_PASSWORD}"), set: map[string]string{"DB_PASSWORD": "hunter2-value"},
			want: []expected{warning(codeVariableSensitive, "services.web.environment.DATABASE_PASSWORD", 9, "DB_PASSWORD")},
		},
	})
}

// Spec: CFG-034
func TestSemantic_EveryProblemInOneRun(t *testing.T) {
	// all returns the diagnostics of the file and of the environment
	// default in the order of their positions, as a command reports them.
	all := func(t *testing.T, name, text string) (Diagnostics, bool) {
		t.Helper()
		_, err := decode(Source{Name: name}, []byte(text), "1.4.0")
		var invalid *InvalidError
		if !errors.As(err, &invalid) {
			t.Fatalf("decode: got error %v, want an *InvalidError", err)
		}
		diags := invalid.Diagnostics
		if invalid.Partial == nil {
			return diags, false
		}
		if _, err := invalid.Partial.Resolve(DefaultEnvironment, nil); errors.As(err, &invalid) {
			diags = append(diags, invalid.Diagnostics...)
		}
		diags.sortByPosition()
		return diags, true
	}
	t.Run("structural_and_semantic_problems_of_one_file", func(t *testing.T) {
		folder, _ := fixtures(t)
		text, err := fs.ReadFile(folder, "cfg-034-1.yaml")
		if err != nil {
			t.Fatalf("read the configuration: got error %v, want none", err)
		}
		diags, _ := all(t, testFile, string(text))
		compare(t, diags, []expected{
			hinted("services.web.helth", 14, `did you mean "health"?`),
			fault(codeValueType, "services.worker.health.interval", 22, "is no duration"),
			fault(codeReference, "hooks.pre-deploy[0].secrets[0]", 40, "the secret chat_webhook is not declared"),
		})
	})
	t.Run("rules_run_for_the_parts_whose_structure_is_valid", func(t *testing.T) {
		text := service("port: eighty", "servers: [web-9]", "needs: [missing, 5 5]", "routes:", "  - {hosts: [], paths: [/a]}")
		diags, _ := all(t, testFile, text)
		compare(t, diags, []expected{
			fault(codeValueType, "services.web.port", 8),
			fault(codeNoServer, "services.web.servers", 9),
			fault(codeReference, "services.web.servers[0]", 9),
			fault(codeReference, "services.web.needs[0]", 10),
			fault(codeValueInvalid, "services.web.needs[1]", 10),
			fault(codeValueInvalid, "services.web.routes[0].hosts", 12, "the list has 0 entries"),
		})
	})
	t.Run("syntax_error_is_reported_alone", func(t *testing.T) {
		text := minimal + "deploy: [\n" + strings.Repeat("# comment\n", 11) + "helth: 1\n"
		diags, partial := all(t, testFile, text)
		if partial || len(diags) != 1 || diags[0].Code != codeSyntax {
			t.Errorf("diagnostics: got %v and a partial configuration %t, want only the syntax error and none", diags, partial)
		}
	})
	t.Run("merged_value_names_where_it_is_written", func(t *testing.T) {
		text := "version: 1\nproject: myapp\nx-environment: &environment\n  TOKEN: {secret: undeclared}\nservers:\n  web-1: 192.0.2.10\n" +
			"services:\n  web:\n    environment: *environment\nenvironments:\n  staging:\n    services:\n      web:\n        needs: [missing]\n"
		_, diags := validateIn(t, text, "staging", nil)
		compare(t, diags, []expected{
			fault(codeReference, "services.web.environment.TOKEN.secret", 9, "the alias on line 9 refers to the anchor on line 3", "written on line 4"),
			fault(codeReference, "environments.staging.services.web.needs[0]", 14),
		})
		if diags[0].Environment != "" || diags[1].Environment != "staging" {
			t.Errorf("environments of the diagnostics: got %q and %q, want none for the value of the base and staging for that of the entry",
				diags[0].Environment, diags[1].Environment)
		}
		for _, d := range diags {
			if d.File != testFile || d.Column < 1 {
				t.Errorf("diagnostic: got %+v, want the file and a column", d)
			}
		}
	})
}

// Spec: CFG-029, CFG-035
func TestSemantic_StaticStageOnTheEffectiveConfiguration(t *testing.T) {
	runSemanticCases(t, []semanticCase{
		{
			// Nothing of a server or a registry is looked at: a host name
			// that does not resolve and an image that does not exist are
			// no matter of the static stage.
			name: "what_only_a_server_or_a_registry_can_answer",
			text: "version: 1\nproject: myapp\nimage: registry.invalid/none/app\nservers:\n  web-1: {host: does-not-resolve.invalid, platform: linux/arm64}\n" +
				"services:\n  web: {cpus: 512}\n  cache: {image: \"registry.invalid/none/cache:1\"}\n",
		},
		{
			// The entry is merged first: the rule sees the port that the
			// entry supplies.
			name: "value_that_the_entry_supplies", environment: "staging",
			text: service("routes:", "  - hosts: [shop.example.com]") + "environments:\n  staging:\n    services: {web: {port: 8080}}\n  production: {}\n",
		},
		{
			name: "value_that_only_another_entry_supplies", environment: "production",
			text: service("routes:", "  - hosts: [shop.example.com]") + "environments:\n  staging:\n    services: {web: {port: 8080}}\n  production: {}\n",
			want: []expected{fault(codeKeyMissing, "services.web.port", 8, "the service web has a route")},
		},
		{
			// The variables are substituted before the rules run.
			name: "value_that_a_variable_supplies",
			text: service("replacement: ${MODE}", "publish:", "  - {published: 8080, exposure: loopback}"), set: map[string]string{"MODE": "overlap"},
			want: []expected{fault(codeKeyConflict, "services.web.replacement", 8, "cannot be replaced with overlap")},
		},
		{
			name: "value_of_a_variable_that_fits",
			text: service("replacement: ${MODE}", "publish:", "  - {published: 8080, exposure: loopback}"), set: map[string]string{"MODE": "stop-first"},
		},
		{
			// A substituted value that is not of the type of its key is
			// reported once, and no rule goes by it.
			name: "value_of_a_variable_that_is_not_of_the_type_of_its_key",
			text: service("servers: [\"${SERVER}\"]"), set: map[string]string{"SERVER": "Not A Name"},
			want: []expected{fault(codeValueInvalid, "services.web.servers[0]", 8, "the variable SERVER")},
		},
	})
}

// project writes a project with a configuration file and further files
// into a new folder and returns the folder.
func project(t *testing.T, text string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "starshift.yaml", text)
	for name, content := range files {
		write(t, dir, name, content)
	}
	return dir
}

// resolveProject loads the configuration of a project folder and resolves
// one environment. It returns the effective configuration and its
// warnings, or nil and every diagnostic.
func resolveProject(t *testing.T, opts Options, environment string, set map[string]string) (*Effective, Diagnostics) {
	t.Helper()
	opts.ToolVersion = "1.4.0"
	cfg, err := Load(t.Context(), opts)
	if err != nil {
		t.Fatalf("Load: got error %v, want a configuration", err)
	}
	effective, err := cfg.Resolve(environment, variables(set))
	var invalid *InvalidError
	switch {
	case errors.As(err, &invalid):
		return nil, invalid.Diagnostics
	case err != nil:
		t.Fatalf("Resolve: got error %v (%T), want none or an *InvalidError", err, err)
	}
	return effective, effective.Warnings
}

// Spec: CFG-038
func TestSemantic_PathsOfTheProject(t *testing.T) {
	const fileLine = 9
	provisioned := func(source string) string {
		return service("files:", "  - {source: "+source+", target: /etc/app/app.conf}")
	}
	// The same expectations as compare has, for a file of a project folder.
	check := func(t *testing.T, diags Diagnostics, want []expected) {
		t.Helper()
		if len(diags) != len(want) {
			t.Fatalf("diagnostics: got %d (%v), want %d", len(diags), diags, len(want))
		}
		for i, w := range want {
			d := diags[i]
			if d.Severity != w.severity || d.Code != w.code || d.Path != w.path || d.Line != w.line || d.File != "starshift.yaml" {
				t.Errorf("diagnostic %d: got %v, want %v %s for %q on line %d", i, d, w.severity, w.code, w.path, w.line)
			}
			for _, part := range w.contains {
				if !strings.Contains(d.Message, part) {
					t.Errorf("diagnostic %d: got message %q, want it to contain %q", i, d.Message, part)
				}
			}
		}
	}
	const source = "services.web.files[0].source"
	outside := t.TempDir()
	write(t, outside, "site.pem", "outside")
	tests := []struct {
		name  string
		text  string
		files map[string]string
		// prepare adds what is no regular file to the project folder.
		prepare func(t *testing.T, dir string)
		set     map[string]string
		want    []expected
	}{
		{name: "regular_file", text: provisioned("deploy/files/app.conf"), files: map[string]string{"deploy/files/app.conf": "x"}},
		{
			name: "file_that_does_not_exist", text: provisioned("deploy/files/app.conf"),
			want: []expected{warning(codePathMissing, source, fileLine, `"deploy/files/app.conf"`, "does not exist")},
		},
		{
			name: "path_that_leaves_the_project_root", text: provisioned("../shared/app.conf"),
			want: []expected{fault(codePathOutside, source, fileLine, `"../shared/app.conf"`, "leaves the project root")},
		},
		{
			name: "path_that_comes_back_into_the_project_root", text: provisioned("deploy/../conf/app.conf"), files: map[string]string{"conf/app.conf": "x"},
		},
		{
			name: "symbolic_link_that_leads_out_of_the_project_root", text: provisioned("certs/site.pem"),
			prepare: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Symlink(outside, filepath.Join(dir, "certs")); err != nil {
					t.Fatalf("create the link: %v", err)
				}
			},
			want: []expected{fault(codePathOutside, source, fileLine, `"certs/site.pem"`, "through a symbolic link", "certs leads to "+outside)},
		},
		{
			name: "symbolic_link_inside_the_project_root", text: provisioned("current/app.conf"), files: map[string]string{"releases/1/app.conf": "x"},
			prepare: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Symlink(filepath.Join("releases", "1"), filepath.Join(dir, "current")); err != nil {
					t.Fatalf("create the link: %v", err)
				}
			},
		},
		{
			name: "named_pipe", text: provisioned("conf/app.conf"),
			prepare: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Mkdir(filepath.Join(dir, "conf"), 0o750); err != nil {
					t.Fatalf("create the folder: %v", err)
				}
				if err := syscall.Mkfifo(filepath.Join(dir, "conf", "app.conf"), 0o600); err != nil {
					t.Fatalf("create the named pipe: %v", err)
				}
			},
			want: []expected{fault(codePathKind, source, fileLine, `"conf/app.conf"`, "a named pipe", "a regular file")},
		},
		{
			name: "directory_where_a_file_is_named", text: provisioned("conf"), files: map[string]string{"conf/app.conf": "x"},
			want: []expected{fault(codePathKind, source, fileLine, "a directory")},
		},
		{
			name: "path_that_a_variable_gives_is_not_shown", text: provisioned("\"${CONF}\""), set: map[string]string{"CONF": "private/app.conf"},
			want: []expected{warning(codePathMissing, source, fileLine, "does not exist")},
		},
		{
			name: "further_keys_that_name_a_file_of_the_project",
			text: keys("registry: {verify: {key: keys/cosign.pub, trusted_root: ../root.json}}", "ingress: {acme: {ca: \"https://acme.example/dir\", ca_root: certs/root.pem}}"),
			want: []expected{
				warning(codePathMissing, "registry.verify.key", 8),
				fault(codePathOutside, "registry.verify.trusted_root", 8),
				warning(codePathMissing, "ingress.acme.ca_root", 9),
			},
		},
		{
			// The build paths are looked up in the source that is built:
			// they stay inside the project root, and nothing on disk is
			// looked at.
			name: "build_paths",
			text: keys("build: {context: services/web, dockerfile: ../Dockerfile}") + "x-other: &other {context: ., dockerfile: ../shared/Dockerfile}\n" +
				"x-third: &third {context: ../app}\n",
		},
		{
			name: "build_file_that_leaves_the_project_root",
			text: keys("build: {dockerfile: ../shared/Dockerfile}"),
			want: []expected{fault(codePathOutside, "build.dockerfile", 8, "leaves the project root")},
		},
		{
			name: "build_context_that_leaves_the_project_root",
			text: keys("build: {context: ../app}"),
			want: []expected{fault(codePathOutside, "build.context", 8, "leaves the project root")},
		},
		{
			// Command text is no path, and a script that is missing is
			// reported when the command runs.
			name: "command_text",
			text: keys("hooks:", "  pre-deploy:", "    - run: scripts/missing.sh --flag", "secrets:", "  token: {command: ../bin/get-token}"),
		},
		{
			// The file of a secret source has its own rule for a missing
			// file. Only a relative path is a path of the project.
			name: "file_of_a_secret_source",
			text: keys("secrets:", "  missing: {file: secrets/missing}", "  absolute: {file: /nonexistent/token}", "  home: {file: ~/token}",
				"  outside: {file: ../token}", "  linked: {file: certs/site.pem}"),
			prepare: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Symlink(outside, filepath.Join(dir, "certs")); err != nil {
					t.Fatalf("create the link: %v", err)
				}
			},
			want: []expected{
				fault(codePathOutside, "secrets.outside.file", 12, "leaves the project root"),
				fault(codePathOutside, "secrets.linked.file", 13, "through a symbolic link"),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := project(t, tt.text, tt.files)
			if tt.prepare != nil {
				tt.prepare(t, dir)
			}
			effective, diags := resolveProject(t, Options{Dir: dir}, DefaultEnvironment, tt.set)
			check(t, diags, tt.want)
			if got := effective != nil; got != !diags.HasErrors() {
				t.Errorf("effective configuration: got %t, want %t", got, !diags.HasErrors())
			}
			for name, value := range tt.set {
				for _, d := range diags {
					if strings.Contains(d.String(), value) {
						t.Errorf("diagnostic: got %q, want it without the value of %s", d.String(), name)
					}
				}
			}
		})
	}

	t.Run("relative_path_is_resolved_against_the_project_root", func(t *testing.T) {
		// The command runs in another folder, which holds no such file.
		dir := project(t, provisioned("deploy/files/app.conf"), map[string]string{"deploy/files/app.conf": "x"})
		elsewhere := t.TempDir()
		_, diags := resolveProject(t, Options{Dir: elsewhere, Path: filepath.Join(dir, "starshift.yaml")}, DefaultEnvironment, nil)
		if len(diags) != 0 {
			t.Errorf("diagnostics: got %v, want none: the file exists in the project root", diags)
		}
	})
	t.Run("configuration_that_was_not_read_from_a_file", func(t *testing.T) {
		// Without a project root the form of a path is all that is known.
		effective, diags := validateIn(t, provisioned("deploy/files/app.conf"), DefaultEnvironment, nil)
		if effective == nil || len(diags) != 0 {
			t.Errorf("Resolve: got %v, want an effective configuration without diagnostics", diags)
		}
	})
}

// Spec: CFG-036, SEC-010
func TestResolve_ReadsNoContentAndChangesNothing(t *testing.T) {
	text := "version: 1\nproject: myapp\nservers:\n  web-1: {host: does-not-resolve.invalid}\n" +
		"secrets:\n  token: {command: touch created-by-a-secret}\n  key: {file: secrets/key}\n" +
		"  unset: {environment: NOT_SET_ANYWHERE}\n" +
		"registry:\n  verify: {key: keys/cosign.pub}\n" +
		"services:\n  web:\n    environment: {TOKEN: {secret: unset}, OTHER: {secret: token}}\n" +
		"    secrets: [key]\n" +
		"    files:\n      - {source: conf/app.conf, target: /etc/app.conf}\n" +
		"hooks:\n  pre-deploy:\n    - touch created-by-a-hook\n  finally:\n    - {run: touch created-by-an-entry, secrets: [token]}\n" +
		"aliases:\n  ship: deploy --environment production\n" +
		"environments:\n  staging: {}\n  production:\n    services: {web: {files: null}}\n"
	t.Run("files_that_cannot_be_read", func(t *testing.T) {
		// The files exist and cannot be read: only their existence and
		// their kind are looked at. No secret is resolved, although one
		// has a command and one a variable that is not set, and no hook
		// entry and no alias runs.
		dir := project(t, text, map[string]string{"secrets/key": "secret content", "keys/cosign.pub": "key", "conf/app.conf": "content"})
		for _, name := range []string{"secrets/key", "keys/cosign.pub", "conf/app.conf"} {
			if err := os.Chmod(filepath.Join(dir, name), 0); err != nil {
				t.Fatalf("take the permissions of %s away: %v", name, err)
			}
		}
		before := snapshot(t, dir)
		cfg, err := Load(t.Context(), Options{Dir: dir, ToolVersion: "1.4.0"})
		if err != nil {
			t.Fatalf("Load: got error %v, want a configuration", err)
		}
		for _, environment := range cfg.Environments {
			effective, err := cfg.Resolve(environment, func(string) (string, bool) { return "", false })
			if err != nil || effective == nil || len(effective.Warnings) != 0 {
				t.Fatalf("Resolve(%q): got error %v, want an effective configuration without warnings", environment, err)
			}
		}
		if after := snapshot(t, dir); strings.Join(before, "\n") != strings.Join(after, "\n") {
			t.Errorf("files of the project:\n got %v\nwant %v", after, before)
		}
	})
	t.Run("named_pipes", func(t *testing.T) {
		// Opening a named pipe that nobody writes to would never end. The
		// validation ends, and it names the kind of each file.
		dir := project(t, text, map[string]string{"keys/cosign.pub": "key"})
		for _, name := range []string{"secrets/key", "conf/app.conf"} {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o750); err != nil {
				t.Fatalf("create the folder of %s: %v", name, err)
			}
			if err := syscall.Mkfifo(filepath.Join(dir, name), 0o600); err != nil {
				t.Fatalf("create the named pipe %s: %v", name, err)
			}
		}
		before := snapshot(t, dir)
		_, diags := resolveProject(t, Options{Dir: dir}, "staging", nil)
		var got []string
		for _, d := range diags {
			got = append(got, d.Code+" "+d.Path)
		}
		want := []string{codePathKind + " secrets.key.file", codePathKind + " services.web.files[0].source"}
		if strings.Join(got, ", ") != strings.Join(want, ", ") {
			t.Errorf("diagnostics: got %v, want %v", got, want)
		}
		if after := snapshot(t, dir); strings.Join(before, "\n") != strings.Join(after, "\n") {
			t.Errorf("files of the project:\n got %v\nwant %v", after, before)
		}
	})
}

// Spec: SEC-013, SEC-022
func TestSemantic_SettingsThatAConfigurationCannotSupply(t *testing.T) {
	unknown := func(path string, line int) []expected {
		return []expected{fault(codeKeyUnknown, path, line, "unknown key")}
	}
	runStructureCases(t, []structureCase{
		{name: "options_of_the_ssh_client", text: server("host: 192.0.2.10", "ssh_options: [\"-oProxyCommand=id\"]"), want: unknown("servers.web-1.ssh_options", 8)},
		{name: "proxy_command", text: server("host: 192.0.2.10", "proxy_command: nc %h %p"), want: unknown("servers.web-1.proxy_command", 8)},
		{name: "ssh_configuration_file", text: server("host: 192.0.2.10", "ssh_config: /tmp/ssh_config"), want: unknown("servers.web-1.ssh_config", 8)},
		{name: "ssh_configuration_file_of_the_project", text: keys("ssh: {config: .starshift/ssh_config}"), want: unknown("ssh", 8)},
		{name: "agent_forwarding", text: server("host: 192.0.2.10", "forward_agent: true"), want: unknown("servers.web-1.forward_agent", 8)},
		{
			name: "private_key_material",
			text: server("host: 192.0.2.10", "identity: {private_key: \"-----BEGIN OPENSSH PRIVATE KEY-----\"}"),
			want: unknown("servers.web-1.identity.private_key", 8),
		},
		{
			name: "private_key_material_as_a_secret_source",
			text: keys("secrets: {deploy_key: {value: \"-----BEGIN OPENSSH PRIVATE KEY-----\"}}"),
			want: unknown("secrets.deploy_key.value", 8),
		},
		{name: "options_of_the_docker_command_line", text: service("docker_options: [\"--privileged\"]"), want: unknown("services.web.docker_options", 8)},
		{name: "fields_of_the_docker_engine_api", text: service("host_config: {Privileged: true}"), want: unknown("services.web.host_config", 8)},
		{name: "devices_of_the_server", text: service("devices: [\"/dev/sda\"]"), want: unknown("services.web.devices", 8)},
		{name: "options_of_the_ingress_container", text: keys("ingress: {docker_options: [\"--privileged\"]}"), want: unknown("ingress.docker_options", 8)},
		{name: "options_of_the_build", text: keys("build: {options: [\"--allow=security.insecure\"]}"), want: unknown("build.options", 8)},
		{name: "path_of_the_ssh_program", text: keys("ssh_program: /tmp/ssh"), want: unknown("ssh_program", 8)},
		{name: "path_of_the_docker_program", text: keys("programs: {docker: /tmp/docker, git: /tmp/git}"), want: unknown("programs", 8)},
		{name: "path_of_a_program_per_server", text: server("host: 192.0.2.10", "docker: /tmp/docker"), want: unknown("servers.web-1.docker", 8)},
	})
	runSemanticCases(t, []semanticCase{
		{
			name: "label_of_the_namespace_on_a_service",
			text: service("labels:", "  dev.starshift.project: other"),
			want: []expected{fault(codeNameReserved, "services.web.labels.dev.starshift.project", 9, "reserved")},
		},
		{
			name: "label_of_the_namespace_on_an_image",
			text: keys("build:", "  labels: {dev.starshift.release: custom}"),
			want: []expected{fault(codeNameReserved, "build.labels.dev.starshift.release", 9, "set by starshift")},
		},
		{
			name: "label_outside_the_namespace",
			text: service("labels:", "  com.example.dev.starshift.project: mine"),
		},
	})
}
