package config

import (
	"slices"
	"sort"
	"testing"
)

// The tests of this file check what the owning requirements of the keys
// state about a single key: the keys that a map takes, and the type, the
// allowed values, the range and the pattern of a value. Each configuration
// is a case of the requirement in docs/cases, as far as the structure of
// the file decides it.

// Spec: SVC-003
func TestIndex_HasTheKeysOfAService(t *testing.T) {
	var want []string
	for _, row := range tableOf(t, readSpec(t, "08-services.md"), "### SVC-003 ") {
		want = append(want, leadingKeys(row[0])...)
	}
	sort.Strings(want)
	got := newSchema().top.member("services").named.memberNames()
	sort.Strings(got)
	if !slices.Equal(got, want) {
		t.Errorf("keys of a service:\n got %v\nwant %v", got, want)
	}
}

// Spec: HST-001, HST-002, SEC-013
func TestStructure_Servers(t *testing.T) {
	runStructureCases(t, []structureCase{
		{
			name: "entries_as_maps_and_in_the_short_form",
			text: "version: 1\nproject: myapp\nservices:\n  web: {}\nservers:\n" +
				"  web1: {host: 203.0.113.10, user: deploy, groups: [web]}\n" +
				"  db1: {host: \"2001:db8::20\", user: deploy, port: 2222, jump: deploy@bastion.example.com}\n" +
				"  alias: {host: my_ssh_alias}\n  tools: 198.51.100.7\n",
		},
		{
			name: "servers_as_a_list",
			text: "version: 1\nproject: myapp\nservices:\n  web: {}\nservers:\n  - 192.0.2.10\n",
			want: []expected{fault(codeValueType, "servers", 6, "a list is not accepted", "a map")},
		},
		{
			name: "port_outside_the_range",
			text: server("host: 192.0.2.10", "port: 70000"),
			want: []expected{fault(codeValueInvalid, "servers.web-1.port", 8, "1 to 65535")},
		},
		{
			name: "host_that_starts_with_a_hyphen",
			text: server("host: \"-oProxyCommand=id\""),
			want: []expected{fault(codeValueInvalid, "servers.web-1.host", 7, "the first not -")},
		},
		{
			name: "host_with_other_characters",
			text: server("host: \"web1.example.com; reboot\""),
			want: []expected{fault(codeValueInvalid, "servers.web-1.host", 7, "letters, digits, ., -, _ and :")},
		},
		{
			name: "keys_for_options_of_the_ssh_client",
			text: server("host: 192.0.2.10", "proxy_command: nc %h %p", "forward_agent: true", "identity: {key: \"-----BEGIN OPENSSH PRIVATE KEY-----\"}"),
			want: []expected{
				fault(codeKeyUnknown, "servers.web-1.proxy_command", 8, "unknown key"),
				fault(codeKeyUnknown, "servers.web-1.forward_agent", 9, "unknown key"),
				fault(codeKeyUnknown, "servers.web-1.identity.key", 10, "unknown key"),
			},
		},
		{
			name: "boolean_key_with_another_word",
			text: server("host: 192.0.2.10", "allow_unmanaged_firewall: yes-please"),
			want: []expected{fault(codeValueType, "servers.web-1.allow_unmanaged_firewall", 8, "is no boolean", "true or false")},
		},
		{
			name: "platform_and_name_outside_the_allowed_values",
			text: server("host: 192.0.2.10", "platform: linux/riscv64") + "  Web_2: 192.0.2.11\n",
			want: []expected{
				fault(codeValueInvalid, "servers.web-1.platform", 8, "linux/amd64 and linux/arm64"),
				fault(codeKeyInvalid, "servers.Web_2", 9, "1 to 63 characters"),
			},
		},
	})
}

// Spec: SVC-003, SVC-005, SVC-008, SVC-013, SVC-016, SVC-026, SVC-028, SVC-039, NET-025, SEC-013
func TestStructure_Services(t *testing.T) {
	runStructureCases(t, []structureCase{
		{name: "empty_definition", text: minimal},
		{
			name: "keys_that_carry_raw_options",
			text: service("runtime_options: --privileged", "options: {cap-add: SYS_ADMIN}"),
			want: []expected{
				fault(codeKeyUnknown, "services.web.runtime_options", 8, "unknown key"),
				fault(codeKeyUnknown, "services.web.options", 9, "unknown key"),
			},
		},
		{
			name: "keys_that_are_known_under_another_name",
			text: service("stop_grace_period: 30s", "healthcheck: {}", "depends_on: [db]", "mem_reservation: 64MiB", "deploy: {}", "security_opt: []"),
			want: []expected{
				hinted("services.web.stop_grace_period", 8, "stop_timeout"),
				hinted("services.web.healthcheck", 9, "health"),
				hinted("services.web.depends_on", 10, "needs"),
				hinted("services.web.mem_reservation", 11, "mem_limit and cpus"),
				hinted("services.web.deploy", 12, "mem_limit and cpus"),
				hinted("services.web.security_opt", 13, "no_new_privileges"),
			},
		},
		{
			name: "network_settings_that_are_refused",
			text: service("ports: [\"8080:80\"]", "networks: [front]", "links: [db]", "network_mode: host", "extra_hosts: []", "network: {driver: macvlan}"),
			want: []expected{
				hinted("services.web.ports", 8, "publish"),
				hinted("services.web.networks", 9, "network"),
				hinted("services.web.links", 10, "by service name"),
				hinted("services.web.network_mode", 11, "not offered"),
				hinted("services.web.extra_hosts", 12, "not offered"),
				fault(codeKeyUnknown, "services.web.network.driver", 13, "unknown key"),
			},
		},
		{
			name: "environment_values_taken_as_written",
			text: service("environment: {WEB_CONCURRENCY: 4, PRICE_FORMAT: \"$%.2f\", VERSION: 1.10, EMPTY: \"\", TOKEN: {secret: api_key}}"),
		},
		{
			name: "environment_value_that_needs_quotes",
			text: service("environment:", "  DEBUG: true", "  MODE: null", "  LIST: [a]"),
			want: []expected{
				fault(codeValueType, "services.web.environment.DEBUG", 9, "quote this value"),
				fault(codeValueType, "services.web.environment.MODE", 10, "the key has no value"),
				fault(codeValueType, "services.web.environment.LIST", 11, "a list is not accepted"),
			},
		},
		{
			name: "environment_name_that_is_no_name_of_a_variable",
			text: service("environment:", "  \"1ST\": x"),
			want: []expected{fault(codeKeyInvalid, "services.web.environment.1ST", 9, "the name of a variable")},
		},
		{
			name: "port_outside_the_range",
			text: service("port: 70000"),
			want: []expected{fault(codeValueInvalid, "services.web.port", 8, "1 to 65535")},
		},
		{
			name: "hostname_outside_the_pattern",
			text: service("hostname: Main_Node"),
			want: []expected{fault(codeValueInvalid, "services.web.hostname", 8, "lower-case letters, digits and hyphens")},
		},
		{
			name: "path_of_the_probe_without_a_leading_slash",
			text: service("health: {path: up}"),
			want: []expected{fault(codeValueInvalid, "services.web.health.path", 8, "starts with /")},
		},
		{
			name: "values_of_the_probe_within_their_ranges",
			text: service("health: {path: /up, port: 8080, method: HEAD, headers: {Host: example.com}, status: \"200-399\", passes: 10, interval: 60s, timeout: 100ms}"),
		},
		{
			name: "stop_signal_that_cannot_be_handled",
			text: service("stop_signal: SIGKILL"),
			want: []expected{fault(codeValueInvalid, "services.web.stop_signal", 8, "SIGKILL and SIGSTOP are not accepted")},
		},
		{
			name: "restart_policies",
			text: service("restart: on-failure:100") + "  a: {restart: \"no\"}\n  b: {restart: always}\n",
		},
		{
			name: "restart_policy_as_a_boolean",
			text: service("restart: false"),
			want: []expected{fault(codeValueInvalid, "services.web.restart", 8, `"no"`)},
		},
		{
			name: "restart_policy_with_a_count_outside_the_range",
			text: service("restart: on-failure:0"),
			want: []expected{fault(codeValueInvalid, "services.web.restart", 8, "<n> from 1 to 100")},
		},
		{
			name: "capabilities_of_the_permitted_sets",
			text: service("cap_drop: [ALL]", "cap_add: [CHOWN, SETUID, SETGID, SYS_NICE, IPC_LOCK]") + "  db: {cap_drop: []}\n",
		},
		{
			name: "capability_outside_the_permitted_set",
			text: service("cap_add: [SYS_ADMIN]", "cap_drop: [SYS_NICE]"),
			want: []expected{
				fault(codeValueInvalid, "services.web.cap_add[0]", 8, "NET_BIND_SERVICE", "SYS_NICE and IPC_LOCK"),
				fault(codeValueInvalid, "services.web.cap_drop[0]", 9, "one of ALL, AUDIT_WRITE"),
			},
		},
	})
}

// Spec: TLS-001, TLS-024, TLS-029, ING-010
func TestStructure_RoutesAndIngress(t *testing.T) {
	route := func(lines ...string) string {
		text := service("port: 8080", "routes:", "  - hosts: [shop.example.com]")
		for _, line := range lines {
			text += "        " + line + "\n"
		}
		return text
	}
	runStructureCases(t, []structureCase{
		{
			name: "forms_of_the_tls_mode",
			text: service("routes:", "  - hosts: [a.example.com]", "  - {hosts: [b.example.com], tls: internal}", "  - {hosts: [c.example.com], tls: \"off\"}",
				"  - {hosts: [d.example.com], tls: false}", "  - {hosts: [e.example.com], tls: {mode: files, certificate: {secret: shop_cert}, key: {secret: shop_key}}}"),
		},
		{
			name: "tls_mode_that_no_string_form_has",
			text: service("routes:", "  - {hosts: [a.example.com], tls: files}", "  - {hosts: [b.example.com], tls: strict}", "  - {hosts: [c.example.com], tls: true}"),
			want: []expected{
				fault(codeValueInvalid, "services.web.routes[0].tls", 9, "auto, internal"),
				fault(codeValueInvalid, "services.web.routes[1].tls", 10, "auto, internal"),
				fault(codeValueInvalid, "services.web.routes[2].tls", 11, "false"),
			},
		},
		{
			name: "tls_off_without_quotes",
			text: route("tls: off"),
			want: []expected{fault(codeValueType, "services.web.routes[0].tls", 11, "quote this value")},
		},
		{
			name: "certificate_that_is_no_secret_reference",
			text: route("tls: {mode: files, certificate: certs/shop.pem, key: {secret: shop_key}}"),
			want: []expected{{severity: SeverityError, code: codeValueType, path: "services.web.routes[0].tls.certificate", line: 11, hint: "{ secret: <name> }"}},
		},
		{
			name: "header_that_is_never_logged",
			text: route("access_log: {request_headers: [User-Agent, Cookie]}"),
			want: []expected{fault(codeValueInvalid, "services.web.routes[0].access_log.request_headers[1]", 11, "Cookie")},
		},
		{
			name: "settings_of_the_shared_ingress",
			text: keys("ingress:", "  bind: [\"192.0.2.10\", \"2001:db8::10\"]", "  http3: true", "  stop_timeout: 30s", "  stream_close_delay: 0s", "  access_log: true",
				"  timeouts: {read_header: 0s, idle: 1h}", "  max_header_size: 1MiB"),
		},
		{
			name: "settings_of_the_shared_ingress_outside_their_values",
			text: keys("ingress:", "  bind: []", "  log_level: trace", "  timeouts: {read_header: 2h}", "  max_header_size: 512B", "  retries: 3"),
			want: []expected{
				fault(codeValueInvalid, "ingress.bind", 9, "1 to 16 entries"),
				fault(codeValueInvalid, "ingress.log_level", 10, "debug, info, warn and error"),
				fault(codeValueInvalid, "ingress.timeouts.read_header", 11, "0s to 1h"),
				fault(codeValueInvalid, "ingress.max_header_size", 12, "1KiB to 1MiB"),
				fault(codeKeyUnknown, "ingress.retries", 13),
			},
		},
	})
}

// Spec: HKS-001, HKS-002, TSK-001, REL-009, IMG-017, DAT-021, SCT-001
func TestStructure_HooksTasksAndFurtherKeys(t *testing.T) {
	runStructureCases(t, []structureCase{
		{
			name: "hook_entry_as_a_string_and_as_a_map",
			text: keys("hooks:", "  pre-build: [\"make test\"]", "  post-build: [{run: \"make test\"}]", "  pre-switch: [{run: bin/migrate, in: release, service: web}]",
				"  finally: [{run: bin/cleanup, timeout: 5m}]"),
		},
		{
			name: "key_that_is_no_hook_point",
			text: keys("hooks:", "  before-deploy: [\"true\"]"),
			want: []expected{fault(codeKeyUnknown, "hooks.before-deploy", 9,
				"pre-build, post-build, pre-deploy, pre-switch, pre-batch, post-batch, post-deploy, on-failure and finally")},
		},
		{
			name: "entry_in_the_release_at_another_hook_point",
			text: keys("hooks:", "  post-deploy:", "    - {run: bin/notify, in: release}"),
			want: []expected{fault(codeValueInvalid, "hooks.post-deploy[0].in", 10, "release is accepted at the hook point pre-switch only")},
		},
		{
			name: "timeout_beyond_the_range_of_the_hook_point",
			text: keys("hooks:", "  finally:", "    - {run: bin/cleanup, timeout: 10m}", "  on-failure:", "    - {run: bin/notify, timeout: 6m}", "  pre-deploy:", "    - {run: bin/check, timeout: 10m}"),
			want: []expected{
				fault(codeValueInvalid, "hooks.finally[0].timeout", 10, "1s to 5m"),
				fault(codeValueInvalid, "hooks.on-failure[0].timeout", 12, "1s to 5m"),
			},
		},
		{
			name: "tasks",
			text: keys("tasks:", "  migrate: {service: web, command: [bin/migrate], timeout: 20m}", "  console: {service: web, command: bin/console, timeout: 0s}",
				"  db-dump: {service: web, command: [pg_dump], volumes: [\"dumps:/dumps\"]}"),
		},
		{
			name: "keys_that_a_task_does_not_take",
			text: keys("tasks:", "  migrate:", "    service: web", "    command: [bin/migrate]", "    routes: []", "    schedule: daily", "    cron: \"0 3 * * *\""),
			want: []expected{
				fault(codeKeyNotPermitted, "tasks.migrate.routes", 12, "not accepted in a task"),
				fault(codeKeyUnknown, "tasks.migrate.schedule", 13, "unknown key"),
				fault(codeKeyUnknown, "tasks.migrate.cron", 14, "unknown key"),
			},
		},
		{
			name: "number_of_kept_releases_outside_the_range",
			text: keys("deploy:", "  keep_releases: 0"),
			want: []expected{fault(codeValueInvalid, "deploy.keep_releases", 9, "1 to 100")},
		},
		{
			name: "unknown_key_under_deploy",
			text: keys("deploy:", "  keep_release: 3"),
			want: []expected{hinted("deploy.keep_release", 9, `did you mean "keep_releases"?`)},
		},
		{
			name: "platform_that_is_not_supported",
			text: keys("build:", "  platforms: [linux/riscv64]"),
			want: []expected{fault(codeValueInvalid, "build.platforms[0]", 9, "linux/amd64 and linux/arm64")},
		},
		{
			name: "volume_entries_in_both_forms",
			text: service("volumes:", "  - uploads:/app/public/uploads", "  - /srv/certs/corporate:/etc/ssl/corporate:ro",
				"  - {type: volume, source: legacy_reports, target: /app/reports, external: true, read_only: true}"),
		},
		{
			name: "volume_entries_that_are_refused",
			text: service("volumes:", "  - ./data:/data", "  - /data", "  - cache:/cache:nocopy"),
			want: []expected{
				fault(codeValueInvalid, "services.web.volumes[0]", 9, "a bind mount needs an absolute, normalised path on the server"),
				fault(codeValueInvalid, "services.web.volumes[1]", 10, "anonymous volume", "not supported"),
				fault(codeValueInvalid, "services.web.volumes[2]", 11, `"nocopy"`),
			},
		},
		{
			name: "name_of_a_secret_outside_the_pattern",
			text: keys("secrets:", "  db-password: {environment: DB_PASSWORD}"),
			want: []expected{fault(codeKeyInvalid, "secrets.db-password", 9, "the name of a secret")},
		},
		{
			name: "keys_of_a_secret_outside_their_values",
			text: keys("secrets:", "  token: {command: \"\", format: yaml, decode: hex, timeout: 11m, source: vault}"),
			want: []expected{
				fault(codeValueInvalid, "secrets.token.command", 9, "not empty"),
				fault(codeValueInvalid, "secrets.token.format", 9, "text, binary and json"),
				fault(codeValueInvalid, "secrets.token.decode", 9, "base64"),
				fault(codeValueInvalid, "secrets.token.timeout", 9, "1s to 10m"),
				fault(codeKeyUnknown, "secrets.token.source", 9),
			},
		},
	})
}
