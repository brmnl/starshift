package config

import (
	"strings"
	"testing"
)

// The tests of this file check what the owning requirements of the keys
// state about several keys together: references, names that are unique or
// reserved, and combinations of settings. Each configuration is a case of
// the requirement in docs/cases, as far as the effective configuration of
// an environment decides it.

// inventory returns a configuration with the given server entries, each
// indented as a key of servers, and with a service on the server a. The
// first entry is line 6.
func inventory(lines ...string) string {
	text := "version: 1\nproject: myapp\nservices:\n  web: {servers: [a]}\nservers:\n"
	for _, line := range lines {
		text += "  " + line + "\n"
	}
	return text
}

// services returns a configuration with the servers app1 and app2 and the
// given service definitions, each indented as a key of services. The first
// definition is line 7.
func services(lines ...string) string {
	text := "version: 1\nproject: myapp\nservers:\n  app1: 192.0.2.1\n  app2: 192.0.2.2\nservices:\n"
	for _, line := range lines {
		text += "  " + line + "\n"
	}
	return text
}

// Spec: HST-001, HST-003, HST-004, HST-020, HST-024, IMG-018
func TestSemantic_Inventory(t *testing.T) {
	duplicate := func(line int) []expected {
		return []expected{fault(codeNameDuplicate, "servers.b", line, "the servers a and b", "the same host, the same port and the same route")}
	}
	const deployKey = "secrets:\n  deploy_key: {environment: DEPLOY_KEY}\n"
	runSemanticCases(t, []semanticCase{
		{
			name: "inventory_without_a_server",
			text: "version: 1\nproject: myapp\nservices:\n  web: {}\n",
			want: []expected{fault(codeKeyMissing, "servers", 1, "the inventory holds no server")},
		},
		{
			name: "name_of_a_server_and_of_a_group",
			text: inventory("web: 192.0.2.1", "a: {host: 192.0.2.2, groups: [web]}"),
			want: []expected{fault(codeNameDuplicate, "servers.a.groups[0]", 7, "the name web is used for a server and for a group")},
		},
		{
			name: "server_named_all",
			text: inventory("all: 192.0.2.1", "a: 192.0.2.2"),
			want: []expected{fault(codeNameReserved, "servers.all", 6, "all is reserved")},
		},
		{
			name: "group_named_all",
			text: inventory("a: {host: 192.0.2.2, groups: [all]}"),
			want: []expected{fault(codeNameReserved, "servers.a.groups[0]", 6, "all is reserved")},
		},
		{name: "host_names_that_differ_in_letter_case", text: inventory("a: {host: Example.COM}", "b: {host: example.com}"), want: duplicate(7)},
		{name: "addresses_that_are_equal_by_value", text: inventory("a: {host: \"2001:db8::1\"}", "b: {host: \"2001:0db8:0:0:0:0:0:1\"}"), want: duplicate(7)},
		{name: "absent_port_is_22", text: inventory("a: 192.0.2.1", "b: {host: 192.0.2.1, port: 22}"), want: duplicate(7)},
		{name: "same_host_and_different_ports", text: inventory("a: {host: 192.0.2.1, port: 22}", "b: {host: 192.0.2.1, port: 2222}")},
		{
			name: "same_host_behind_different_jump_servers",
			text: inventory("a: {host: 10.0.0.10, jump: ops@bastion-a.example.com}", "b: {host: 10.0.0.10, jump: ops@bastion-b.example.com}"),
		},
		{
			name: "same_host_behind_the_same_jump_server",
			text: inventory("a: {host: 10.0.0.10, jump: ops@bastion-a.example.com}", "b: {host: 10.0.0.10, jump: [other@Bastion-A.example.com:22]}"),
			want: duplicate(7),
		},
		{
			name: "same_host_behind_one_jump_host_with_two_ports",
			text: inventory("a: {host: 10.0.0.10, jump: \"ops@bastion.example.com:2200\"}", "b: {host: 10.0.0.10, jump: \"ops@bastion.example.com:2201\"}"),
		},
		{
			name: "jump_servers_that_two_servers_share",
			text: inventory("a: {host: 10.0.0.10, jump: [ops@one, ops@two]}", "b: {host: 10.0.0.11, jump: [ops@one, ops@two]}", "c: {host: two, jump: ops@one}"),
		},
		{
			name: "different_routes_with_one_identifier",
			text: inventory("a: {host: b_22__c, jump: ops@a}", "b: {host: c, jump: [ops@a, ops@b]}"),
			want: []expected{fault(codeNameDuplicate, "servers.b", 7, "the server a", "the server b", "the same route identifier")},
		},
		{
			// The message does not repeat the host that a variable gave.
			name: "one_identifier_with_a_host_from_a_variable",
			text: inventory("a: {host: \"${FIRST}\", jump: ops@a}", "b: {host: c, jump: [ops@a, ops@b]}"),
			set:  map[string]string{"FIRST": "b_22__c"},
			want: []expected{fault(codeNameDuplicate, "servers.b", 7, "the server a", "the server b", "the same route identifier")},
		},
		{
			name: "jump_server_with_the_identifier_of_a_server",
			text: inventory("a: {host: b_22__c, jump: ops@a}", "b: {host: d, jump: [ops@a, ops@b, ops@c]}"),
			want: []expected{fault(codeNameDuplicate, "servers.b", 7, "the server a", "the server b", "the same route identifier")},
		},
		{
			name: "host_reached_directly_with_the_form_of_an_identifier",
			text: inventory("a: a_22__c_22", "b: {host: c, jump: ops@a}"),
			want: []expected{fault(codeNameDuplicate, "servers.b", 7, "the server a", "the server b", "the same route identifier")},
		},
		{
			name: "identity_with_a_file_and_a_secret",
			text: inventory("a: {host: 192.0.2.1, identity: {file: ~/.ssh/key, secret: deploy_key}}") + deployKey,
			want: []expected{fault(codeKeyConflict, "servers.a.identity", 6, "exactly one of file and secret")},
		},
		{
			name: "identity_with_a_certificate_and_no_secret",
			text: inventory("a: {host: 192.0.2.1, identity: {file: ~/.ssh/key, certificate_secret: deploy_key}}") + deployKey,
			want: []expected{fault(codeKeyNotPermitted, "servers.a.identity.certificate_secret", 6, "together with identity.secret only")},
		},
		{
			name: "identity_with_a_secret_that_is_not_declared",
			text: inventory("a: {host: 192.0.2.1, identity: {secret: deploy_key}}"),
			want: []expected{fault(codeReference, "servers.a.identity.secret", 6, "the secret deploy_key is not declared")},
		},
		{name: "identity_with_a_secret", text: inventory("a: {host: 192.0.2.1, identity: {secret: deploy_key, certificate_secret: deploy_key}}") + deployKey},
		{name: "identity_with_a_file_and_a_passphrase", text: inventory("a: {host: 192.0.2.1, identity: {file: ~/.ssh/key, passphrase_secret: deploy_key}}") + deployKey},
		{name: "identity_with_a_secret_and_a_passphrase", text: inventory("a: {host: 192.0.2.1, identity: {secret: deploy_key, passphrase_secret: deploy_key}}") + deployKey},
		{
			name: "identity_with_a_passphrase_that_is_not_declared",
			text: inventory("a: {host: 192.0.2.1, identity: {file: ~/.ssh/key, passphrase_secret: key_passphrase}}") + deployKey,
			want: []expected{fault(codeReference, "servers.a.identity.passphrase_secret", 6, "the secret key_passphrase is not declared")},
		},
		{
			name: "identity_with_a_passphrase_and_no_key",
			text: inventory("a: {host: 192.0.2.1, identity: {passphrase_secret: deploy_key}}") + deployKey,
			want: []expected{fault(codeKeyMissing, "servers.a.identity", 6, "neither a file nor a secret")},
		},
		{
			name: "server_without_a_platform_and_several_build_platforms",
			text: inventory("a: {host: 192.0.2.1, platform: linux/amd64}", "b: 192.0.2.2") + "build: {platforms: [linux/amd64, linux/arm64]}\n",
			want: []expected{fault(codeKeyMissing, "servers.b", 7, "the server b states no platform")},
		},
		{name: "server_without_a_platform_and_one_build_platform", text: inventory("a: 192.0.2.1") + "build: {platforms: [linux/arm64]}\n"},
	})
}

// Spec: IMG-001, IMG-002, IMG-005, IMG-013, IMG-014
func TestSemantic_ImagesAndRegistries(t *testing.T) {
	runSemanticCases(t, []semanticCase{
		{name: "image_below_the_registry", text: keys("image: acme/myapp", "registry: {server: registry.example.com}")},
		{name: "image_with_the_address_of_the_registry", text: keys("image: registry.example.com/acme/myapp", "registry: {server: Registry.Example.com}")},
		{
			name: "image_with_another_registry_address",
			text: keys("image: registry.example.com/acme/myapp", "registry: {server: other.example.com}"),
			want: []expected{fault(codeKeyConflict, "image", 8, "differs from registry.server")},
		},
		{
			name: "password_that_refers_to_no_declared_secret",
			text: keys("registry: {server: registry.example.com, username: deploy, password: {secret: registry_password}}"),
			want: []expected{fault(codeReference, "registry.password.secret", 8, "the secret registry_password is not declared")},
		},
		{
			name: "user_name_without_a_password",
			text: keys("registry: {server: registry.example.com, username: deploy}"),
			want: []expected{fault(codeKeyMissing, "registry.password", 8, "username and password are given together")},
		},
		{
			name: "credentials_without_a_registry_address",
			text: keys("registry: {username: deploy, password: {secret: p}}", "secrets: {p: {environment: P}}"),
			want: []expected{fault(codeKeyConflict, "registry", 8, "credentials and no address")},
		},
		{
			name: "registry_on_a_loopback_address",
			text: keys("registry: {server: \"127.0.0.1:5000\"}"),
			want: []expected{warning(codeLoopback, "registry.server", 8, "loopback address")},
		},
		{name: "external_image_with_a_tag_or_a_digest", text: service("image: redis:7.4") + "  cache: {image: \"redis@sha256:" + strings.Repeat("a", 64) + "\"}\n"},
		{
			name: "external_image_without_a_tag_and_a_digest",
			text: service("image: redis"),
			want: []expected{fault(codeValueInvalid, "services.web.image", 8, "needs a tag or a digest")},
		},
		{
			name: "build_argument_whose_name_suggests_a_secret",
			text: keys("build:", "  args: {API_TOKEN: abc, VERSION: \"1\"}"),
			want: []expected{warning(codeArgumentName, "build.args.API_TOKEN", 9, "build arguments are recorded in the image history")},
		},
		{
			name: "label_that_starshift_sets",
			text: keys("build:", "  labels: {dev.starshift.project: x, org.opencontainers.image.revision: abc, org.opencontainers.image.title: shop}"),
			want: []expected{
				fault(codeNameReserved, "build.labels.dev.starshift.project", 9),
				fault(codeNameReserved, "build.labels.org.opencontainers.image.revision", 9),
			},
		},
		{
			name: "build_secret_that_is_not_declared",
			text: keys("build:", "  secrets: [npm_token]"),
			want: []expected{fault(codeReference, "build.secrets[0]", 9, "the secret npm_token is not declared")},
		},
		{
			// The command of a build secret is data: nothing runs.
			name: "build_secret_with_a_command",
			text: keys("build:", "  secrets: [npm_token]", "secrets:", "  npm_token: {command: pass show ci/npm-token}"),
		},
	})
}

// Spec: SVC-002, SVC-004, SVC-007, SVC-009, SVC-010, SVC-014, SVC-015, SVC-018, SVC-019, SVC-023, SVC-024, SVC-030, DAT-001, DAT-002
func TestSemantic_Services(t *testing.T) {
	placed := "version: 1\nproject: myapp\nservers:\n  app1: 192.0.2.1\n  w1: {host: 192.0.2.2, groups: [workers]}\nservices:\n" +
		"  web: {servers: [app1], needs: [jobs]}\n  jobs: {servers: [workers]}\n" +
		"environments:\n  staging:\n    servers: {w1: null}\n  quiet:\n    servers: {w1: null}\n    services: {jobs: {enabled: false}, web: {needs: null}}\n  production: {}\n"
	search := services("web: {servers: [app1], needs: [search]}", "search: {servers: [app1]}") +
		"environments:\n  staging:\n    services: {search: {enabled: false}}\n  production: {}\n"
	runSemanticCases(t, []semanticCase{
		{
			name: "service_named_all",
			text: services("all: {servers: [app1]}"),
			want: []expected{fault(codeNameReserved, "services.all", 7, "all is reserved")},
		},
		{
			name: "command_string_with_an_operator_of_a_shell",
			text: services("web: {servers: [app1], command: \"migrate && serve\"}", "api: {servers: [app1], command: \"sh -c 'migrate && serve'\"}"),
			want: []expected{warning(codeShellSyntax, "services.web.command", 7, "no shell interprets")},
		},
		{
			// Case SVC-004-5: a string that holds no argument cannot be
			// the command of a container.
			name: "command_string_of_white_space_only",
			text: services("web: {servers: [app1], command: \"   \"}", "api: {servers: [app1], entrypoint: \" \"}"),
			want: []expected{
				fault(codeValueInvalid, "services.web.command", 7, "holds no argument"),
				fault(codeValueInvalid, "services.api.entrypoint", 8, "holds no argument"),
			},
		},
		{
			// Case SVC-004-6.
			name: "command_string_with_a_quote_that_is_never_closed",
			text: services("web: {servers: [app1], command: \"sh -c 'echo hello\"}", "api: {servers: [app1], command: 'say \"hello'}"),
			want: []expected{
				fault(codeValueInvalid, "services.web.command", 7, "the quote '", "never closed"),
				fault(codeValueInvalid, "services.api.command", 8, "the quote \"", "never closed"),
			},
		},
		{
			// Quotes that are closed and an empty argument in quotes are
			// accepted, and so is a list.
			name: "command_strings_that_split_into_arguments",
			text: services("web: {servers: [app1], command: \"sh -c 'echo hello'\", entrypoint: []}", "api: {servers: [app1], command: 'run \"\" it'}"),
		},
		{
			name: "variable_with_the_reserved_prefix",
			text: services("web: {servers: [app1], environment: {STARSHIFT_RELEASE: custom}}"),
			want: []expected{fault(codeNameReserved, "services.web.environment.STARSHIFT_RELEASE", 7, "the prefix STARSHIFT_ is reserved")},
		},
		{
			name: "service_that_does_not_say_where_it_runs",
			text: services("web: {}"),
			want: []expected{fault(codeKeyMissing, "services.web.servers", 7, "the service web does not say where it runs")},
		},
		{name: "service_in_an_inventory_of_one_server", text: minimal},
		{
			name: "placement_that_names_no_server_and_no_group",
			text: services("web: {servers: [app1, app9]}"),
			want: []expected{fault(codeReference, "services.web.servers[1]", 7, "the service web", "app9", "neither a server nor a group")},
		},
		{
			name: "empty_placement",
			text: services("web: {servers: []}"),
			want: []expected{fault(codeNoServer, "services.web.servers", 7, "the service web runs on no server")},
		},
		{name: "group_with_a_server", text: placed, environment: "production"},
		{
			name: "group_without_a_server_in_the_environment", text: placed, environment: "staging",
			want: []expected{
				fault(codeNoServer, "services.jobs.servers", 8, "the service jobs", "the environment staging"),
				fault(codeReference, "services.jobs.servers[0]", 8, "workers"),
			},
		},
		{name: "service_without_a_server_that_is_disabled", text: placed, environment: "quiet"},
		{
			name: "label_of_the_reserved_namespace",
			text: services("web: {servers: [app1], labels: {dev.starshift.release: custom, com.example.team: storefront}}"),
			want: []expected{fault(codeNameReserved, "services.web.labels.dev.starshift.release", 7, "the namespace dev.starshift. is reserved")},
		},
		{
			name: "keys_of_the_probe_on_a_service_without_a_route",
			text: services("web: {servers: [app1], health: {path: /up}}"),
			want: []expected{fault(codeKeyNotPermitted, "services.web.health.path", 7, "only a service with a route")},
		},
		{
			name: "running_period_together_with_a_command",
			text: services("web: {servers: [app1], health: {command: [check], stable_period: 10s}}"),
			want: []expected{fault(codeKeyNotPermitted, "services.web.health.stable_period", 7, "without a route and without health.command")},
		},
		{
			name: "disable_together_with_a_command",
			text: services("web: {servers: [app1], health: {command: [check], disable: true}}"),
			want: []expected{fault(codeKeyConflict, "services.web.health.disable", 7, "not valid together with health.command")},
		},
		{
			name: "running_period_that_is_not_shorter_than_the_readiness_timeout",
			text: services("web: {servers: [app1], health: {stable_period: 45s}}"),
			want: []expected{fault(codeValueInvalid, "services.web.health.stable_period", 7, "not shorter than the readiness timeout")},
		},
		{
			name: "running_period_below_a_longer_readiness_timeout",
			text: services("web: {servers: [app1], health: {stable_period: 45s, readiness_timeout: 1m}}", "api: {servers: [app1], health: {stable_period: 50s}}") +
				"deploy: {readiness_timeout: 2m}\n",
		},
		{
			name: "replacement_on_a_stateful_service",
			text: services("db: {servers: [app1], stateful: true, image: \"postgres:17.2\", replacement: stop-first}"),
			want: []expected{fault(codeKeyNotPermitted, "services.db.replacement", 7, "always replaced stop-first")},
		},
		{
			name: "overlap_with_a_published_port",
			text: services("dns: {servers: [app1], replacement: overlap, publish: [{published: 8053, exposure: loopback}]}"),
			want: []expected{fault(codeKeyConflict, "services.dns.replacement", 7, "the service dns", `"8053"`, "cannot be replaced with overlap")},
		},
		{
			name: "overlap_with_a_writable_volume_that_is_not_shared",
			text: services("web: {servers: [app1], replacement: overlap, volumes: [\"uploads:/data\"]}"),
			want: []expected{fault(codeKeyConflict, "services.web.replacement", 7, "not shared between containers")},
		},
		{
			name: "overlap_with_read_only_and_shared_storage",
			text: services("web: {servers: [app1], replacement: overlap, volumes: [\"conf:/conf:ro\", {source: uploads, target: /data, shared: true}]}"),
		},
		{
			name: "need_that_names_no_service",
			text: services("web: {servers: [app1], needs: [cache]}", "worker: {servers: [app1]}"),
			want: []expected{fault(codeReference, "services.web.needs[0]", 7, "cache", "the services are web and worker")},
		},
		{
			name: "needs_in_a_cycle",
			text: services("web: {servers: [app1], needs: [worker]}", "worker: {servers: [app1], needs: [web]}"),
			want: []expected{fault(codeCycle, "services.worker.needs[0]", 8, "web -> worker -> web")},
		},
		{name: "need_of_an_enabled_service", text: search, environment: "production"},
		{
			name: "need_of_a_service_that_is_disabled_in_the_environment", text: search, environment: "staging",
			want: []expected{fault(codeReferenceDisabled, "services.web.needs[0]", 7, "the service web", "the service search", "staging")},
		},
		{
			name: "stateful_service_that_needs_an_application_service",
			text: services("web: {servers: [app1]}", "db: {servers: [app1], stateful: true, image: \"postgres:17.2\", needs: [web]}"),
			want: []expected{fault(codeKeyConflict, "services.db.needs[0]", 8, "the stateful service db", "the application service web")},
		},
		{
			name: "stateful_service_with_an_asset_folder",
			text: services("db: {servers: [app1], stateful: true, image: \"postgres:17.2\", assets: /public}"),
			want: []expected{fault(codeKeyNotPermitted, "services.db.assets", 7, "a stateful service has no asset folder")},
		},
		{
			name: "stateful_service_without_a_placement",
			text: services("db: {stateful: true, image: \"postgres:17.2\"}"),
			want: []expected{fault(codeKeyMissing, "services.db.servers", 7, "a stateful service runs on exactly one server")},
		},
		{
			name: "stateful_service_on_two_servers",
			text: services("db: {servers: [app1, app2], stateful: true, image: \"postgres:17.2\"}"),
			want: []expected{fault(codeKeyConflict, "services.db.servers", 7, "the stateful service db", "app1 and app2")},
		},
		{name: "configuration_whose_services_are_all_stateful", text: services("db: {servers: [app1], stateful: true, image: \"postgres:17.2\"}")},
	})
}

// Spec: SVC-008, ING-020, ING-021, ING-025, ING-032, TLS-001, TLS-002, TLS-003, TLS-007, TLS-014, ING-010
func TestSemantic_RoutesAndIngress(t *testing.T) {
	const pemFiles = "secrets:\n  c: {file: certs/c.pem}\n  k: {file: certs/k.pem}\n"
	runSemanticCases(t, []semanticCase{
		{
			name: "route_without_a_port",
			text: service("routes:", "  - hosts: [example.com]"),
			want: []expected{fault(codeKeyMissing, "services.web.port", 8, "the service web has a route", "a port")},
		},
		{
			// The port of the service is needed also where each route
			// states its own: the HTTP probe uses it (SVC-008).
			name: "port_of_every_route_and_none_of_the_service",
			text: service("routes:", "  - {hosts: [example.com], port: 8080}", "  - {hosts: [www.example.com], port: 9090}"),
			want: []expected{fault(codeKeyMissing, "services.web.port", 8, "the service web has a route", "a port")},
		},
		{
			name: "port_of_every_route_and_of_the_probe_and_none_of_the_service",
			text: service("routes:", "  - {hosts: [example.com], port: 8080}", "health: {port: 8080}"),
			want: []expected{fault(codeKeyMissing, "services.web.port", 8, "the service web has a route", "a port")},
		},
		{name: "port_of_the_service_and_of_a_route", text: service("port: 8080", "routes:", "  - {hosts: [example.com], port: 9090}") + "  api: {port: 3000, routes: [{hosts: [api.example.com]}]}\n"},
		{
			name: "route_without_hosts_and_prefix_that_is_stripped_without_paths",
			text: service("port: 8080", "routes:", "  - {paths: [/api]}", "  - {hosts: [example.com], strip_prefix: true}"),
			want: []expected{
				fault(codeKeyMissing, "services.web.routes[0].hosts", 10, "the required key is missing"),
				fault(codeKeyConflict, "services.web.routes[1].strip_prefix", 11, "only together with paths"),
			},
		},
		{
			name: "address_as_host_name_with_a_tls_mode",
			text: service("port: 8080", "routes:", "  - {hosts: [\"192.0.2.10\"], tls: internal}", "  - {hosts: [\"2001:db8::10\"]}", "  - {hosts: [\"192.0.2.11\"], tls: \"off\"}"),
			want: []expected{
				fault(codeValueInvalid, "services.web.routes[0].hosts[0]", 10, "served over HTTP only", `tls: "off"`),
				fault(codeValueInvalid, "services.web.routes[1].hosts[0]", 11, "served over HTTP only", `tls: "off"`),
			},
		},
		{
			name: "host_name_for_which_no_certificate_is_issued",
			text: service("port: 8080", "routes:", "  - {hosts: [app.internal]}", "  - {hosts: [app2.internal], tls: internal}", "  - {hosts: [localhost], tls: auto}"),
			want: []expected{
				fault(codeValueInvalid, "services.web.routes[0].hosts[0]", 10, "internal, files"),
				fault(codeValueInvalid, "services.web.routes[2].hosts[0]", 12, "internal, files"),
			},
		},
		{
			name: "automatic_certificates_for_a_host_name_on_two_servers",
			text: services("web: {servers: [app1, app2], port: 8080, routes: [{hosts: [shop.example.com]}]}",
				"api: {servers: [app1], port: 3000, routes: [{hosts: [api.example.com], paths: [/v1]}]}",
				"jobs: {servers: [app2], port: 3000, routes: [{hosts: [api.example.com], paths: [/v2]}]}",
				"admin: {servers: [app1, app2], port: 3000, routes: [{hosts: [admin.example.com], tls: internal}]}"),
			want: []expected{
				fault(codeValueInvalid, "services.web.routes[0].hosts[0]", 7, "shop.example.com", "app1 and app2", "ingress.acme.dns", "mode: files"),
				fault(codeValueInvalid, "services.api.routes[0].hosts[0]", 8, "api.example.com", "app1 and app2"),
			},
		},
		{
			name: "two_services_with_the_same_host_name_and_no_paths",
			text: service("port: 8080", "routes: [{hosts: [example.com]}]") + "  api: {port: 3000, routes: [{hosts: [Example.com]}]}\n",
			want: []expected{fault(codeNameDuplicate, "services.api.routes[0].hosts[0]", 10, "the service web", "the service api", "no path prefix")},
		},
		{
			name: "path_prefixes_that_differ_in_letter_case_only",
			text: service("port: 8080", "routes:", "  - {hosts: [example.com], paths: [/api]}", "  - {hosts: [example.com], paths: [/API]}", "  - {hosts: [example.com], paths: [/v2]}", "  - {hosts: [example.com]}"),
			want: []expected{fault(codeNameDuplicate, "services.web.routes[1].hosts[0]", 11, "the same path prefix")},
		},
		{
			name: "drain_timeout_without_a_route",
			text: service("drain_timeout: 10s"),
			want: []expected{fault(codeKeyNotPermitted, "services.web.drain_timeout", 8, "only on a service with a route")},
		},
		{
			name: "tls_modes",
			text: service("port: 8080", "routes:", "  - {hosts: [a.example.com]}", "  - {hosts: [b.example.com], tls: internal}",
				"  - {hosts: [c.example.com], tls: {mode: files, certificate: {secret: c}, key: {secret: k}}}", "  - {hosts: [d.example.com], tls: \"off\"}") + pemFiles,
		},
		{
			name: "certificate_and_key_that_do_not_fit_the_mode",
			text: service("port: 8080", "routes:", "  - {hosts: [a.example.com], tls: {mode: files, certificate: {secret: c}}}",
				"  - {hosts: [b.example.com], tls: {mode: auto, key: {secret: k}}}", "  - {hosts: [c.example.com], tls: {certificate: {secret: c}}}") + pemFiles,
			want: []expected{
				fault(codeKeyMissing, "services.web.routes[0].tls.key", 10, "required with the mode files"),
				fault(codeKeyNotPermitted, "services.web.routes[1].tls.key", 11, "with the mode files only"),
				fault(codeKeyMissing, "services.web.routes[2].tls.mode", 12, "the required key is missing"),
			},
		},
		{
			name: "setting_of_a_host_name_with_two_values",
			text: service("port: 8080", "routes:", "  - {hosts: [example.com], paths: [/a], tls: internal}", "  - {hosts: [example.com], paths: [/b], tls: \"off\"}"),
			want: []expected{fault(codeKeyConflict, "services.web.routes[1].tls", 11, "a setting of the host name", `"example.com"`, "on line 10")},
		},
		{
			name: "setting_of_a_host_name_with_the_same_value_in_two_forms",
			text: service("port: 8080", "routes:", "  - {hosts: [example.com], paths: [/a], tls: false, access_log: false}",
				"  - {hosts: [example.com], paths: [/b], tls: \"off\", access_log: {enabled: false}}", "  - {hosts: [example.com], paths: [/c]}"),
		},
		{
			name: "redirect_on_a_route_without_tls",
			text: service("port: 8080", "routes:", "  - {hosts: [example.com], tls: \"off\", redirect_to_https: true}"),
			want: []expected{fault(codeKeyNotPermitted, "services.web.routes[0].redirect_to_https", 10, "nothing to redirect to")},
		},
		{
			name: "client_certificates_on_a_host_name_that_is_served_over_http_too",
			text: service("port: 8080", "routes:", "  - {hosts: [example.com], client_certificates: {ca: certs/ca.pem}, redirect_to_https: false}"),
			want: []expected{fault(codeKeyConflict, "services.web.routes[0].redirect_to_https", 10, `"example.com"`, "client_certificates", "redirect_to_https: false")},
		},
		{
			name: "client_certificates_and_no_redirect_on_routes_of_two_services",
			text: service("port: 8080", "routes: [{hosts: [example.com], client_certificates: {ca: certs/ca.pem}}]") +
				"  api: {port: 3000, routes: [{hosts: [example.com], paths: [/api], redirect_to_https: false}]}\n",
			want: []expected{fault(codeKeyConflict, "services.api.routes[0].redirect_to_https", 10, `"example.com"`, "on line 9")},
		},
		{
			name: "settings_of_the_ingress_that_need_published_ports",
			text: keys("ingress: {publish: false, https_port: 8443, http3: false}"),
			want: []expected{fault(codeKeyConflict, "ingress.https_port", 8, "publish: false")},
		},
		{
			name: "http_and_https_on_one_port",
			text: keys("ingress: {http_port: 443, https_port: 443}"),
			want: []expected{fault(codeKeyConflict, "ingress.https_port", 8, "the same port")},
		},
		{
			name: "http_on_the_default_port_of_https",
			text: keys("ingress: {http_port: 443}"),
			want: []expected{fault(codeKeyConflict, "ingress.http_port", 8, "the same port")},
		},
		{name: "ingress_without_published_ports", text: keys("ingress: {publish: false, http3: false, stop_timeout: 30s}")},
	})
}

// Spec: DAT-021, DAT-026, SEC-018, SCT-017
func TestSemantic_Storage(t *testing.T) {
	const oneSource = "secrets:\n  api_key: {environment: API_KEY}\n"
	runSemanticCases(t, []semanticCase{
		{
			name: "volume_entries_of_a_valid_service",
			text: service("volumes:", "  - uploads:/app/public/uploads", "  - /srv/certs/corporate:/etc/ssl/corporate:ro", "  - /var/lib/myapp:/var/lib/myapp",
				"  - {type: volume, source: legacy_reports, target: /app/reports, external: true, read_only: true}"),
		},
		{
			name: "one_volume_with_two_values_of_shared",
			text: services("a: {servers: [app1], volumes: [\"uploads:/data\"]}", "b: {servers: [app2], volumes: [{source: uploads, target: /data, shared: true}]}"),
			want: []expected{fault(codeKeyConflict, "services.b.volumes[0]", 8, "different values of external or shared")},
		},
		{
			name: "bind_mounts_of_protected_paths",
			text: service("volumes:", "  - /var/lib:/host-data", "  - /var:/host-var:ro", "  - /var/lib/docker/volumes:/volumes", "  - /:/host", "  - /home/app:/home"),
			want: []expected{
				fault(codeValueInvalid, "services.web.volumes[0]", 9, "contains the protected paths /var/lib/docker and /var/lib/starshift"),
				fault(codeValueInvalid, "services.web.volumes[1]", 10, "/var/run, /var/lib/docker and /var/lib/starshift"),
				fault(codeValueInvalid, "services.web.volumes[2]", 11, "the protected path /var/lib/docker", "lies inside it"),
				fault(codeValueInvalid, "services.web.volumes[3]", 12, "contains the protected paths /etc, /proc"),
				fault(codeValueInvalid, "services.web.volumes[4]", 13, "the protected path /home"),
			},
		},
		{
			name: "two_services_that_write_to_one_volume_on_one_server",
			text: services("web: {servers: [app1], volumes: [\"uploads:/data\"]}", "worker: {servers: [app1, app2], volumes: [\"uploads:/data\"]}"),
			want: []expected{fault(codeKeyConflict, "services.worker.volumes[0]", 8, "the services web and worker", "shared: true")},
		},
		{
			name: "two_services_that_write_to_one_volume_on_different_servers",
			text: services("web: {servers: [app1], volumes: [\"uploads:/data\"]}", "worker: {servers: [app2], volumes: [\"uploads:/data\"]}"),
		},
		{
			name: "bind_mounts_of_which_one_contains_the_other",
			text: services("web: {servers: [app1], volumes: [\"/srv/data/web:/data\"]}", "worker: {servers: [app1], volumes: [\"/srv/data:/data\"]}"),
			want: []expected{fault(codeKeyConflict, "services.web.volumes[0]", 7, "the services worker and web")},
		},
		{
			name: "one_writer_and_readers",
			text: services("web: {servers: [app1], volumes: [\"uploads:/data\"]}", "worker: {servers: [app1], volumes: [\"uploads:/data:ro\"]}"),
		},
		{
			name: "secret_file_below_a_temporary_file_system",
			text: service("tmpfs: [/run]", "secrets: [api_key]") + oneSource,
			want: []expected{fault(codeKeyConflict, "services.web.secrets[0]", 9, "lies at or below", "a temporary file system")},
		},
		{
			name: "two_secret_files_with_one_target",
			text: service("secrets:", "  - {source: api_key, target: token}", "  - {source: api_key, target: /run/secrets/token}") + oneSource,
			want: []expected{fault(codeNameDuplicate, "services.web.secrets[1].target", 10, "two secret files")},
		},
		{
			name: "secret_files_with_their_own_targets",
			text: service("secrets:", "  - api_key", "  - {source: api_key, target: client.p12}", "  - {source: api_key, target: /etc/myapp/signing.pem, mode: \"0440\"}") + oneSource,
		},
	})
	t.Run("bind_mount_whose_source_is_not_normalised", func(t *testing.T) {
		_, diags := decodeText(t, service("volumes:", "  - /srv/app/../../etc:/etc/app"), "1.4.0")
		compare(t, diags, []expected{fault(codeValueInvalid, "services.web.volumes[0]", 9, "normalised")})
	})
}

// Spec: SCT-001, SCT-005, SCT-009, SCT-016, HKS-002, HKS-006, HKS-008, HKS-010, TSK-001
func TestSemantic_SecretsHooksAndTasks(t *testing.T) {
	const databaseSource = "secrets:\n  db_password: {environment: DB_PASSWORD}\n"
	replaced := minimal + "secrets:\n  api_key: {command: get-key, timeout: 2m}\nenvironments:\n  staging:\n    secrets:\n      api_key: {environment: STAGING_API_KEY}\n  production: {}\n"
	runSemanticCases(t, []semanticCase{
		{
			name: "secret_with_two_sources",
			text: keys("secrets:", "  db_password: {command: get, file: secrets/db}"),
			want: []expected{fault(codeKeyConflict, "secrets.db_password", 9, "more than one source", "command and file")},
		},
		{name: "definition_of_an_environment_replaces_that_of_the_base", text: replaced, environment: "staging"},
		{name: "definition_of_the_base", text: replaced, environment: "production"},
		{
			name: "variable_of_a_secret_passed_to_the_command_of_another",
			text: minimal + databaseSource + "  db_user: {command: get-user, pass_environment: [DB_PASSWORD]}\n",
			want: []expected{fault(codeKeyConflict, "secrets.db_user.pass_environment[0]", 10, "DB_PASSWORD", "the secret db_password", "the secret db_user")},
		},
		{
			name: "variable_of_a_secret_selected_by_a_prefix",
			text: minimal + databaseSource + "  db_user: {command: get-user, pass_environment: [\"DB_*\", HOME]}\n",
			want: []expected{fault(codeKeyConflict, "secrets.db_user.pass_environment[0]", 10, "DB_PASSWORD", "the secret db_password", "the secret db_user")},
		},
		{
			name: "reference_to_a_secret_that_is_not_defined",
			text: service("environment:", "  API_KEY: {secret: api_key}"),
			want: []expected{fault(codeReference, "services.web.environment.API_KEY.secret", 9, "the secret api_key is not declared")},
		},
		{
			name: "reference_to_a_defined_secret_for_basic_authentication",
			text: service("port: 8080", "routes:", "  - {hosts: [example.com], basic_auth: [{user: admin, password_hash: {secret: admin_hash}}]}") +
				"secrets:\n  admin_hash: {file: secrets/admin.hash}\n",
		},
		{
			name: "binary_secret_as_an_environment_variable",
			text: service("environment:", "  CERT: {secret: client_bundle}") + "secrets:\n  client_bundle: {file: certs/client.p12, format: binary}\n",
			want: []expected{fault(codeKeyConflict, "services.web.environment.CERT", 9, "format binary", "as a file")},
		},
		{
			name: "two_entries_with_one_name",
			text: keys("hooks:", "  pre-build: [{name: scan, run: a}]", "  post-build: [{name: scan, run: b}]"),
			want: []expected{fault(codeNameDuplicate, "hooks.post-build[0].name", 10, "two entries have this name")},
		},
		{
			name: "entry_that_passes_a_variable_of_starshift",
			text: keys("hooks:", "  pre-deploy: [{run: a, pass_environment: [STARSHIFT_OUTCOME]}]"),
			want: []expected{fault(codeNameReserved, "hooks.pre-deploy[0].pass_environment[0]", 9, "STARSHIFT_")},
		},
		{
			name: "entry_that_passes_the_variable_of_a_secret",
			text: keys("hooks:", "  pre-deploy:", "    - {run: a, secrets: [], pass_environment: [DB_PASSWORD]}", "    - {run: b, pass_environment: [\"DB_*\"]}") + databaseSource,
			want: []expected{
				fault(codeKeyConflict, "hooks.pre-deploy[0].pass_environment[0]", 10, "DB_PASSWORD", "the secret db_password"),
				fault(codeKeyConflict, "hooks.pre-deploy[1].pass_environment[0]", 11, "DB_PASSWORD", "the secret db_password"),
			},
		},
		{
			name: "entry_with_a_secret_that_is_not_defined",
			text: keys("hooks:", "  pre-deploy: [{run: a, secrets: [nosuch]}]"),
			want: []expected{fault(codeReference, "hooks.pre-deploy[0].secrets[0]", 9, "the secret nosuch is not declared")},
		},
		{
			name: "entry_in_the_release_of_a_project_with_two_application_services",
			text: services("web: {servers: [app1]}", "worker: {servers: [app1]}") + "hooks:\n  pre-switch:\n    - {run: bin/migrate, in: release}\n",
			want: []expected{fault(codeKeyMissing, "hooks.pre-switch[0].service", 11, "name the service")},
		},
		{name: "entry_in_the_release_of_the_only_application_service", text: keys("hooks:", "  pre-switch: [{run: bin/migrate, in: release}]")},
		{
			name: "entry_in_the_release_of_a_stateful_service",
			text: services("web: {servers: [app1]}", "db: {servers: [app1], stateful: true, image: \"postgres:17.2\"}") +
				"hooks:\n  pre-switch:\n    - {run: bin/migrate, in: release, service: db}\n",
			want: []expected{fault(codeKeyConflict, "hooks.pre-switch[0].service", 11, "db is a stateful service")},
		},
		{
			name: "tasks_of_a_valid_configuration",
			text: keys("tasks:", "  migrate: {service: web, command: [bin/migrate], timeout: 20m}", "  console: {service: web, command: bin/console, timeout: 0s}",
				"  dump: {service: web, command: [pg_dump], volumes: [\"dumps:/dumps\"], server: web-1}"),
		},
		{
			name: "task_based_on_a_service_that_is_not_defined",
			text: keys("tasks:", "  migrate: {service: wbe, command: [bin/migrate]}"),
			want: []expected{fault(codeReference, "tasks.migrate.service", 9, "the task migrate", "the service wbe", "not defined")},
		},
		{
			name: "task_without_a_command",
			text: keys("tasks:", "  migrate: {service: web}"),
			want: []expected{fault(codeKeyMissing, "tasks.migrate.command", 9, "the required key is missing")},
		},
		{
			name: "task_with_the_name_of_a_service",
			text: keys("tasks:", "  web: {service: web, command: [x]}"),
			want: []expected{fault(codeNameDuplicate, "tasks.web", 9, "the task web has the name of a service")},
		},
	})
}
