package config

import "time"

// tier is the tier of the specification that a key belongs to.
type tier int

// The tiers. A key of the Release 1 tier is part of the closed set of keys,
// and its structure is validated in every version.
const (
	core tier = iota + 1
	release1
)

// String returns the name of the tier as the specification writes it.
func (t tier) String() string {
	if t == release1 {
		return "Release 1"
	}
	return "Core"
}

// topLevel is the path of the top-level map of the file.
const topLevel = "."

// key is one row of the index of configuration keys.
type key struct {
	// path is the key path as the index of the specification writes it:
	// <name>, <address> and <hook point> stand for a name, and [] for
	// each item of a list.
	path string
	// owner holds the identifiers of the owning requirements as the index
	// names them, such as "SVC-016, SVC-017". They state type, default,
	// allowed values, short forms and effect of the key.
	owner string
	// tier is the tier of the requirement that the index names first,
	// or the Release 1 tier where the index marks the key with it: the
	// requirement that states the rule of the key, which later then names,
	// has that tier, while the table of the first owner lists the key.
	tier  tier
	later string
	// is states what the key takes.
	is form
	// like is the path of the key whose form this key has, where the index
	// refers to another key instead of listing the keys below this one.
	// except lists the keys of that form that this key does not take, and
	// whyNot states why.
	like   string
	except []string
	whyNot string
	// implied is true for a map or list that the index does not list,
	// because its keys imply it. It has a row only where its owning
	// requirement states more than its keys: the rule of its names, the
	// range of its length, or a short form.
	implied bool
	// early is true for a key that is checked before the structure, with
	// the header of the file.
	early bool
	// notHere is the path of a map whose keys are not permitted in this
	// map unless this map lists them, and whyNotHere states why.
	notHere    string
	whyNotHere string
	// renamed holds keys that this map does not take and that a user may
	// expect, each with the hint that the diagnostic gives.
	renamed map[string]string
}

// index returns the index of configuration keys: every key of the closed
// set with its path, its owning requirement, its tier and its form. It
// follows the index of the specification (CFG-047), and a test compares
// the two.
//
// A later change adds a key as one row here, at any place, together with
// the row of the index of the specification. A key below a map or list
// that has no row yet needs no further row: the map or list is implied. A
// pattern that no existing rule states is added as a rule in rule.go.
func index() []key {
	const (
		second = time.Second
		minute = time.Minute
		hour   = time.Hour
		kib    = int64(1) << 10
		mib    = int64(1) << 20
		gib    = int64(1) << 30
	)
	port := integer(1, maxPort)
	platform := word("linux/amd64", "linux/arm64")
	secretName := str(secretNames())
	// A string that is no secret reference is refused without being
	// printed.
	credential := reference().advised("refer to a declared secret: { secret: <name> }")
	username := either(str(nonEmpty()), reference())
	// A command is a list with one argument per element, or a string that
	// is split into arguments.
	command := either(str(nonEmpty()), listOf(str()).count(1, 0))
	variables := mapOf(variableNames(), either(str(), reference()))
	exposure := either(word("public", "loopback"), listOf(str(bindAddresses())).count(1, 16))
	clientTimeout := period(0, hour)

	return []key{
		// The file itself: 01-configuration.md.
		{path: "version", owner: "CFG-011", tier: core, is: integer(FormatVersion, FormatVersion), early: true},
		{path: "minimum_tool_version", owner: "CFG-012", tier: core, is: str(toolVersions()), early: true},
		{path: "project", owner: "CFG-014", tier: core, is: str(environmentNames()), early: true},
		{path: "environments", owner: "CFG-023, CFG-026", tier: core, is: namedMap(environmentNames())},
		{path: "environments.<name>", owner: "CFG-023, CFG-026", tier: core, like: topLevel},
		{path: "environments.<name>.confirm", owner: "CFG-025", tier: release1, is: boolean()},
		{path: "x-<name>", owner: "CFG-010", tier: core, is: anything()},

		// Images, registries and the build: 03-build-and-images.md.
		{path: "image", owner: "IMG-001", tier: core, is: str(repositories())},
		{path: "registry.server", owner: "IMG-002", tier: core, is: str(registryAddresses())},
		{path: "registry.username", owner: "IMG-002", tier: core, is: username},
		{path: "registry.password", owner: "IMG-002", tier: core, is: credential},
		{path: "registry.pull.username", owner: "IMG-003", tier: release1, is: username},
		{path: "registry.pull.password", owner: "IMG-003", tier: release1, is: credential},
		{path: "registry.additional", implied: true, is: namedMap(registryAddresses())},
		{path: "registry.additional.<address>.username", owner: "IMG-003", tier: release1, is: username},
		{path: "registry.additional.<address>.password", owner: "IMG-003", tier: release1, is: credential},
		{path: "registry.additional.<address>.pull.username", owner: "IMG-003", tier: release1, is: username},
		{path: "registry.additional.<address>.pull.password", owner: "IMG-003", tier: release1, is: credential},
		{path: "registry.transfer.port", owner: "IMG-032", tier: core, is: integer(1024, maxPort)},
		{path: "registry.transfer.image", owner: "IMG-032", tier: core, is: str(pinnedImages())},
		{path: "registry.verify.key", owner: "IMG-040", tier: release1, is: str(relativePaths())},
		{path: "registry.verify.certificate_identity", owner: "IMG-040", tier: release1, is: str(nonEmpty())},
		{path: "registry.verify.certificate_identity_regexp", owner: "IMG-040", tier: release1, is: str(nonEmpty())},
		{path: "registry.verify.certificate_oidc_issuer", owner: "IMG-040", tier: release1, is: str(nonEmpty())},
		{path: "registry.verify.certificate_oidc_issuer_regexp", owner: "IMG-040", tier: release1, is: str(nonEmpty())},
		{path: "registry.verify.trusted_root", owner: "IMG-040", tier: release1, is: str(relativePaths())},
		{path: "registry.verify.timeout", owner: "IMG-040", tier: release1, is: period(second, 10*minute)},
		{path: "build", owner: "IMG-013", tier: core, is: either(onlyFalse(), mapping())},
		{path: "build.source", owner: "IMG-012", tier: core, is: word("commit", "working_tree")},
		{path: "build.allow_dirty", owner: "IMG-012", tier: core, is: boolean()},
		{path: "build.context", owner: "IMG-013", tier: core, is: str(relativePaths())},
		{path: "build.dockerfile", owner: "IMG-013", tier: core, is: str(relativePaths())},
		{path: "build.target", owner: "IMG-013", tier: core, is: str(nonEmpty())},
		{path: "build.args", owner: "IMG-013", tier: core, is: mapOf(nonEmpty(), str())},
		{path: "build.labels", owner: "IMG-013", tier: core, is: mapOf(labelKeys(), str())},
		{path: "build.secrets", owner: "IMG-014", tier: core, is: listOf(secretName)},
		{path: "build.ssh", owner: "IMG-015", tier: release1, is: listOf(word("default")).count(0, 1)},
		{path: "build.builder", owner: "IMG-016", tier: core, is: str(nonEmpty())},
		{path: "build.platforms", owner: "IMG-017", tier: core, is: listOf(platform).count(1, 2)},
		{path: "build.cache_from", owner: "IMG-020", tier: release1, is: listOf(str(cacheEntries()))},
		{path: "build.cache_to", owner: "IMG-020", tier: release1, is: listOf(str(cacheEntries()))},
		{path: "build.provenance", owner: "IMG-021", tier: release1, is: either(boolean(), word("min", "max"))},
		{path: "build.sbom", owner: "IMG-021", tier: release1, is: boolean()},

		// The inventory: 02-servers-and-ssh.md. An entry is a map, or a
		// string that holds the host only (HST-001).
		{path: "servers", implied: true, is: namedMap(serverNames())},
		{path: "servers.<name>", owner: "HST-001", tier: core, is: either(str(hosts()), mapping())},
		{path: "servers.<name>.host", owner: "HST-002", tier: core, is: str(hosts())},
		{path: "servers.<name>.user", owner: "HST-002", tier: core, is: str(users())},
		{path: "servers.<name>.port", owner: "HST-002", tier: core, is: port},
		{path: "servers.<name>.jump", owner: "HST-002", tier: release1, later: "HST-015", is: either(str(jumps()), listOf(str(jumps())).count(1, 4))},
		{path: "servers.<name>.groups", owner: "HST-002", tier: core, is: listOf(str(serverNames()))},
		{path: "servers.<name>.platform", owner: "HST-002", tier: core, is: platform},
		{path: "servers.<name>.allow_unmanaged_firewall", owner: "HST-002", tier: core, is: boolean()},
		{path: "servers.<name>.identity.file", owner: "HST-020", tier: core, is: str(identityFiles())},
		{path: "servers.<name>.identity.secret", owner: "HST-020", tier: core, is: secretName},
		{path: "servers.<name>.identity.certificate_secret", owner: "HST-020", tier: core, is: secretName},
		{path: "servers.<name>.identity.passphrase_secret", owner: "HST-020", tier: core, is: secretName},

		// Secret sources: 12-secrets.md.
		{path: "secrets", implied: true, is: namedMap(secretNames())},
		{path: "secrets.<name>.command", owner: "SCT-001", tier: core, is: str(nonEmpty())},
		{path: "secrets.<name>.environment", owner: "SCT-001", tier: core, is: str(variableNames())},
		{path: "secrets.<name>.file", owner: "SCT-001", tier: core, is: str(localPaths())},
		{path: "secrets.<name>.format", owner: "SCT-001", tier: core, is: word("text", "binary", "json")},
		{path: "secrets.<name>.field", owner: "SCT-001", tier: release1, later: "SCT-007", is: str(jsonPointers())},
		{path: "secrets.<name>.decode", owner: "SCT-001", tier: core, is: word("base64")},
		{path: "secrets.<name>.timeout", owner: "SCT-001", tier: core, is: period(second, 10*minute)},
		{path: "secrets.<name>.pass_environment", owner: "SCT-001", tier: core, is: listOf(str(passedVariables()))},

		// Services: 08-services.md, with the keys that other documents own.
		{path: "services", implied: true, is: namedMap(serviceNames())},
		{path: "services.<name>", implied: true, is: mapping(), renamed: map[string]string{
			// SVC-003.
			"stop_grace_period": "use stop_timeout",
			"healthcheck":       "use health",
			"depends_on":        "use needs",
			"mem_reservation":   "use mem_limit and cpus",
			"deploy":            "use mem_limit and cpus",
			"security_opt":      "use the safety settings no_new_privileges, pids_limit, cap_drop, cap_add, read_only, user and exceptions",
			// NET-025.
			"ports":        "use publish",
			"networks":     "use network",
			"links":        "services reach each other by service name",
			"network_mode": notOffered,
			"expose":       notOffered,
			"dns":          notOffered,
			"dns_search":   notOffered,
			"dns_opt":      notOffered,
			"extra_hosts":  notOffered,
			"mac_address":  notOffered,
			"ipv4_address": notOffered,
			"ipv6_address": notOffered,
		}},
		{path: "services.<name>.enabled", owner: "CFG-028", tier: core, is: boolean()},
		{path: "services.<name>.image", owner: "IMG-005, IMG-006", tier: core, is: str(images())},
		{
			path: "services.<name>.build", owner: "IMG-006, IMG-013", tier: release1, like: "build",
			except: []string{"source", "allow_dirty", "builder"}, whyNot: "the key exists in the top-level key build only",
		},
		{path: "services.<name>.command", owner: "SVC-004", tier: core, is: command},
		{path: "services.<name>.entrypoint", owner: "SVC-004", tier: core, is: either(str(nonEmpty()), listOf(str()))},
		{path: "services.<name>.working_dir", owner: "SVC-004", tier: core, is: str(serverPaths())},
		{path: "services.<name>.environment", owner: "SVC-005", tier: core, is: variables},
		{path: "services.<name>.server_environment", owner: "SVC-006", tier: release1, is: mapOf(serverNames(), variables)},
		{path: "services.<name>.secrets", owner: "SCT-017", tier: core, is: listed()},
		{path: "services.<name>.secrets[]", owner: "SCT-017", tier: core, is: either(secretName, mapping())},
		{path: "services.<name>.secrets[].source", owner: "SCT-017", tier: core, is: secretName},
		{path: "services.<name>.secrets[].target", owner: "SCT-017", tier: core, is: str(secretTargets())},
		{path: "services.<name>.secrets[].mode", owner: "SCT-017", tier: core, is: inQuotes(word("0400", "0440", "0444", "0404"))},
		{path: "services.<name>.port", owner: "SVC-008", tier: core, is: port},
		{path: "services.<name>.servers", owner: "SVC-009", tier: core, is: listOf(str(serverNames()))},
		{path: "services.<name>.hostname", owner: "SVC-013", tier: core, is: str(hostLabels())},
		{path: "services.<name>.labels", owner: "SVC-014", tier: core, is: mapOf(labelKeys(), str())},

		// Routes: 06-ingress.md and 07-tls-and-request-handling.md.
		{path: "services.<name>.routes", owner: "ING-020", tier: core, is: listed().count(1, 64)},
		{path: "services.<name>.routes[].hosts", owner: "ING-020", tier: core, is: listOf(str(routeHosts())).count(1, 32)},
		{path: "services.<name>.routes[].paths", owner: "ING-020", tier: core, is: listOf(str(pathPrefixes())).count(1, 32)},
		{path: "services.<name>.routes[].strip_prefix", owner: "ING-020", tier: core, is: boolean()},
		{path: "services.<name>.routes[].port", owner: "ING-020", tier: core, is: port},
		{path: "services.<name>.routes[].snippets", owner: "ING-020", tier: release1, later: "ING-013", is: listOf(str(snippetNames()))},
		{
			path: "services.<name>.routes[].tls", owner: "TLS-001", tier: core,
			is: either(onlyFalse(), word("auto", "internal", "off"), mapping()),
		},
		{path: "services.<name>.routes[].tls.mode", owner: "TLS-001", tier: core, is: word("auto", "internal", "files", "off")},
		{path: "services.<name>.routes[].tls.certificate", owner: "TLS-001", tier: core, is: credential},
		{path: "services.<name>.routes[].tls.key", owner: "TLS-001", tier: core, is: credential},
		{path: "services.<name>.routes[].redirect_to_https", owner: "TLS-014", tier: core, is: boolean()},
		{path: "services.<name>.routes[].basic_auth", implied: true, is: listed().count(1, 64)},
		{path: "services.<name>.routes[].basic_auth[].user", owner: "TLS-019", tier: release1, is: str(basicAuthUsers())},
		{
			path: "services.<name>.routes[].basic_auth[].password_hash", owner: "TLS-019", tier: release1,
			is: reference().advised("refer to a secret that holds a hash: { secret: <name> }; starshift ingress hash-password makes a hash"),
		},
		{path: "services.<name>.routes[].allow_ips", owner: "TLS-021", tier: release1, is: listOf(str(addressRanges())).count(1, 256)},
		{path: "services.<name>.routes[].client_certificates.ca", owner: "TLS-022", tier: release1, is: str(relativePaths())},
		{path: "services.<name>.routes[].timeouts.connect", owner: "TLS-025", tier: core, is: period(100*time.Millisecond, minute)},
		{path: "services.<name>.routes[].timeouts.response_header", owner: "TLS-025", tier: core, is: period(0, 24*hour)},
		{path: "services.<name>.routes[].max_body_size", owner: "TLS-026", tier: release1, is: sized(kib, 0)},
		{path: "services.<name>.routes[].buffering.request", owner: "TLS-027", tier: release1, is: sized(kib, 0)},
		{path: "services.<name>.routes[].buffering.response", owner: "TLS-027", tier: release1, is: sized(kib, 0)},
		{path: "services.<name>.routes[].access_log", owner: "TLS-028", tier: core, is: either(boolean(), mapping())},
		{path: "services.<name>.routes[].access_log.enabled", owner: "TLS-029", tier: core, is: boolean()},
		{
			path: "services.<name>.routes[].access_log.request_headers", owner: "TLS-029", tier: core,
			is: listOf(str(loggedHeaders())).count(0, 32),
		},
		{
			path: "services.<name>.routes[].access_log.response_headers", owner: "TLS-029", tier: core,
			is: listOf(str(loggedHeaders())).count(0, 32),
		},
		{path: "services.<name>.routes[].access_log.mask_client_address", owner: "TLS-029", tier: core, is: boolean()},
		{path: "services.<name>.routes[].access_log.redact_query", owner: "TLS-029", tier: core, is: boolean()},

		// Readiness. The ranges of interval and timeout are those of the
		// HTTP probe and of the command check together; which of the two
		// applies follows from the other keys of the service.
		{path: "services.<name>.health.path", owner: "SVC-016", tier: core, is: str(healthPaths())},
		{path: "services.<name>.health.port", owner: "SVC-016", tier: core, is: port},
		{path: "services.<name>.health.method", owner: "SVC-016", tier: core, is: word("GET", "HEAD")},
		{path: "services.<name>.health.headers", owner: "SVC-016", tier: core, is: mapOf(headerNames(), str(headerValues()))},
		{path: "services.<name>.health.status", owner: "SVC-016", tier: core, is: either(str(statuses()), listOf(str(statuses())))},
		{path: "services.<name>.health.passes", owner: "SVC-016", tier: core, is: integer(1, 10)},
		{path: "services.<name>.health.interval", owner: "SVC-016, SVC-017", tier: core, is: period(100*time.Millisecond, 10*minute)},
		{path: "services.<name>.health.timeout", owner: "SVC-016, SVC-017", tier: core, is: period(100*time.Millisecond, minute)},
		{path: "services.<name>.health.command", owner: "SVC-017", tier: core, is: command},
		{path: "services.<name>.health.retries", owner: "SVC-017", tier: core, is: integer(1, 20)},
		{path: "services.<name>.health.start_period", owner: "SVC-017", tier: core, is: period(0, hour)},
		{path: "services.<name>.health.start_interval", owner: "SVC-017", tier: core, is: period(second, minute)},
		{path: "services.<name>.health.disable", owner: "SVC-018", tier: core, is: boolean()},
		{path: "services.<name>.health.stable_period", owner: "SVC-019", tier: core, is: period(second, 10*minute)},
		{path: "services.<name>.health.readiness_timeout", owner: "SVC-020", tier: core, is: period(second, hour)},

		// Replacement, stop, resources and safety settings.
		{path: "services.<name>.replacement", owner: "SVC-023", tier: core, is: word("overlap", "stop-first")},
		{path: "services.<name>.stop_signal", owner: "SVC-026", tier: core, is: str(signals())},
		{path: "services.<name>.stop_timeout", owner: "SVC-026", tier: core, is: period(second, hour).inWholeSeconds()},
		{path: "services.<name>.drain_timeout", owner: "ING-032", tier: core, is: period(0, hour)},
		{path: "services.<name>.init", owner: "SVC-027", tier: core, is: boolean()},
		{path: "services.<name>.restart", owner: "SVC-028", tier: core, is: str(restartPolicies())},
		{path: "services.<name>.needs", owner: "SVC-030", tier: core, is: listOf(str(serviceNames()))},
		{path: "services.<name>.logging.driver", owner: "SVC-035", tier: release1, is: word("local", "json-file", "journald", "engine-default")},
		{
			// The options of all drivers together. Which of them a driver
			// takes follows from the key driver.
			path: "services.<name>.logging.options", owner: "SVC-035", tier: release1,
			is: mapWith(
				option("max-size", str(logSizes())),
				option("max-file", integer(1, 100)),
				option("compress", boolean()),
				option("tag", str(nonEmpty())),
			),
		},
		{path: "services.<name>.mem_limit", owner: "SVC-036", tier: core, is: sized(6*mib, 0)},
		{path: "services.<name>.cpus", owner: "SVC-036", tier: core, is: decimal(processorShares())},
		{path: "services.<name>.no_new_privileges", owner: "SVC-038", tier: core, is: boolean()},
		{path: "services.<name>.pids_limit", owner: "SVC-038", tier: core, is: either(integer(1, 4194304), word("unlimited"))},
		{path: "services.<name>.cap_drop", owner: "SVC-039", tier: core, is: listOf(word(append([]string{"ALL"}, defaultCapabilities()...)...))},
		{path: "services.<name>.cap_add", owner: "SVC-039", tier: core, is: listOf(word(append(defaultCapabilities(), "SYS_NICE", "IPC_LOCK")...))},
		{path: "services.<name>.read_only", owner: "SVC-040", tier: release1, is: boolean()},
		{path: "services.<name>.tmpfs", owner: "SVC-040", tier: release1, is: listed()},
		{path: "services.<name>.tmpfs[]", owner: "SVC-040", tier: release1, is: either(str(tmpfsPaths()), mapping())},
		{path: "services.<name>.tmpfs[].path", owner: "SVC-040", tier: release1, is: str(tmpfsPaths())},
		{path: "services.<name>.tmpfs[].size", owner: "SVC-040", tier: release1, is: sized(0, 0)},
		{path: "services.<name>.user", owner: "SVC-041", tier: core, is: str(userSpecs())},
		{path: "services.<name>.exceptions", owner: "SVC-042", tier: release1, is: listOf(word("privileged", "host_pid", "docker_socket"))},
		{path: "services.<name>.privileged", owner: "SVC-042", tier: release1, is: boolean()},
		{path: "services.<name>.pid", owner: "SVC-042", tier: release1, is: word("host")},
		{path: "services.<name>.assets", owner: "SVC-045", tier: release1, is: either(str(assetPaths()), mapping())},
		{path: "services.<name>.assets.path", owner: "SVC-045", tier: release1, is: str(assetPaths())},
		{path: "services.<name>.assets.keep_releases", owner: "SVC-045", tier: release1, is: integer(0, 100)},

		// Stateful services and storage: 09-stateful-services-and-storage.md.
		{path: "services.<name>.stateful", owner: "DAT-001", tier: core, is: boolean()},
		{path: "services.<name>.pre_update", owner: "DAT-015", tier: release1, like: "hooks.<hook point>"},
		{path: "services.<name>.volumes", owner: "DAT-021", tier: core, is: listed()},
		{path: "services.<name>.volumes[]", owner: "DAT-021", tier: core, is: either(str(volumeEntries()), mapping())},
		{path: "services.<name>.volumes[].type", owner: "DAT-021", tier: core, is: word("volume", "bind")},
		{path: "services.<name>.volumes[].source", owner: "DAT-021", tier: core, is: str(volumeSources())},
		{path: "services.<name>.volumes[].target", owner: "DAT-021", tier: core, is: str(mountTargets())},
		{path: "services.<name>.volumes[].read_only", owner: "DAT-021", tier: core, is: boolean()},
		{path: "services.<name>.volumes[].external", owner: "DAT-021", tier: core, is: boolean()},
		{path: "services.<name>.volumes[].shared", owner: "DAT-021", tier: core, is: boolean()},
		{path: "services.<name>.files", owner: "DAT-031", tier: release1, is: listed()},
		{path: "services.<name>.files[].source", owner: "DAT-031", tier: release1, is: str(relativePaths())},
		{path: "services.<name>.files[].content", owner: "DAT-031", tier: release1, is: str()},
		{path: "services.<name>.files[].target", owner: "DAT-031", tier: release1, is: str(fileTargets())},
		{path: "services.<name>.files[].mode", owner: "DAT-031", tier: release1, is: inQuotes(str(fileModes()))},

		// Networking: 11-networking.md.
		{path: "services.<name>.publish", owner: "NET-017", tier: release1, is: listed().count(0, 32)},
		{path: "services.<name>.publish[].published", owner: "NET-017", tier: release1, is: port},
		{path: "services.<name>.publish[].target", owner: "NET-017", tier: release1, is: port},
		{path: "services.<name>.publish[].protocol", owner: "NET-017", tier: release1, is: word("tcp", "udp")},
		{path: "services.<name>.publish[].exposure", owner: "NET-017", tier: release1, is: exposure},
		{path: "services.<name>.network.aliases", owner: "NET-023", tier: release1, is: listOf(str(hostLabels())).count(0, 16)},
		{path: "services.<name>.network.external", owner: "NET-024", tier: release1, is: listOf(str(networkNames())).count(0, 8)},

		// Tasks: 10-tasks-and-commands.md. A task takes the listed keys
		// only; the other keys of a service are not permitted in it.
		{path: "tasks", implied: true, is: namedMap(serviceNames())},
		{
			path: "tasks.<name>", implied: true, is: mapping(),
			notHere: "services.<name>", whyNotHere: "the key is a key of a service and is not accepted in a task",
		},
		{path: "tasks.<name>.service", owner: "TSK-001", tier: core, is: str(serviceNames())},
		{path: "tasks.<name>.command", owner: "TSK-001", tier: core, like: "services.<name>.command"},
		{path: "tasks.<name>.entrypoint", owner: "TSK-001", tier: core, like: "services.<name>.entrypoint"},
		{path: "tasks.<name>.environment", owner: "TSK-001", tier: core, like: "services.<name>.environment"},
		{path: "tasks.<name>.secrets", owner: "TSK-001", tier: core, like: "services.<name>.secrets"},
		{path: "tasks.<name>.volumes", owner: "TSK-001", tier: core, like: "services.<name>.volumes"},
		{path: "tasks.<name>.files", owner: "TSK-001", tier: release1, later: "DAT-031", like: "services.<name>.files"},
		{path: "tasks.<name>.server", owner: "TSK-001", tier: core, is: str(serverNames())},
		{path: "tasks.<name>.timeout", owner: "TSK-001", tier: core, is: periodOrZero(second, 24*hour)},

		// Hooks and aliases: 13-hooks.md. An entry is a map, or a string
		// that holds the command only (HKS-002).
		{path: "hooks", implied: true, is: namedMap(among("a hook point", hookPoints()...))},
		{path: "hooks.<hook point>", owner: "HKS-001", tier: core, is: listed()},
		{path: "hooks.<hook point>[]", owner: "HKS-002", tier: core, is: either(str(nonEmpty()), mapping())},
		{path: "hooks.<hook point>[].run", owner: "HKS-002", tier: core, is: str(nonEmpty())},
		{path: "hooks.<hook point>[].name", owner: "HKS-002", tier: core, is: str(hookNames())},
		{path: "hooks.<hook point>[].in", owner: "HKS-002", tier: core, is: word("local", "release").narrowed(placeOfEntry)},
		{path: "hooks.<hook point>[].service", owner: "HKS-002", tier: core, is: str(serviceNames())},
		{path: "hooks.<hook point>[].timeout", owner: "HKS-002", tier: core, is: period(second, 24*hour).narrowed(timeoutOfEntry)},
		{path: "hooks.<hook point>[].secrets", owner: "HKS-002", tier: core, is: listOf(secretName)},
		{path: "hooks.<hook point>[].pass_environment", owner: "HKS-002", tier: core, is: listOf(str(passedVariables()))},
		{path: "hooks.<hook point>[].required", owner: "HKS-002", tier: core, is: boolean()},
		{path: "aliases", owner: "HKS-025", tier: release1, is: mapOf(aliasNames(), str(nonEmpty()))},

		// The shared ingress: 06-ingress.md and
		// 07-tls-and-request-handling.md.
		{path: "ingress.image", owner: "ING-010", tier: core, is: str(pinnedImages())},
		{path: "ingress.publish", owner: "ING-010", tier: core, is: boolean()},
		{path: "ingress.bind", owner: "ING-010", tier: core, is: exposure},
		{path: "ingress.http_port", owner: "ING-010", tier: core, is: port},
		{path: "ingress.https_port", owner: "ING-010", tier: core, is: port},
		{path: "ingress.http3", owner: "ING-010", tier: core, is: boolean()},
		{path: "ingress.stop_timeout", owner: "ING-010", tier: core, is: period(second, 10*minute)},
		{path: "ingress.mem_limit", owner: "ING-010", tier: core, is: sized(64*mib, 0)},
		{path: "ingress.stream_close_delay", owner: "ING-010", tier: core, is: period(0, hour)},
		{path: "ingress.health_host", owner: "ING-010", tier: release1, later: "ING-028", is: str(routeHosts())},
		{path: "ingress.log_level", owner: "ING-010", tier: core, is: word("debug", "info", "warn", "error")},
		{path: "ingress.global_options", owner: "ING-013", tier: release1, is: str(globalOptions())},
		{path: "ingress.snippets", owner: "ING-013", tier: release1, is: mapOf(snippetNames(), str(caddyTexts())).count(0, 32)},
		{path: "ingress.acme.email", owner: "TLS-004", tier: release1, is: str(emailAddresses())},
		{path: "ingress.acme.ca", owner: "TLS-004", tier: release1, is: str(httpsURLs())},
		{path: "ingress.acme.ca_root", owner: "TLS-004", tier: release1, is: str(relativePaths())},
		{path: "ingress.acme.dns.provider", owner: "TLS-008", tier: release1, is: str(dnsProviders())},
		{
			path: "ingress.acme.dns.arguments", owner: "TLS-008", tier: release1,
			is: listOf(either(str(dnsValues()), reference())).count(0, 8),
		},
		{
			path: "ingress.acme.dns.options", owner: "TLS-008", tier: release1,
			is: mapOf(dnsOptionNames(), either(str(dnsValues()), reference())).count(0, 16),
		},
		{path: "ingress.trusted_proxies", owner: "TLS-018", tier: release1, is: listOf(str(trustedProxies())).count(0, 64)},
		{path: "ingress.timeouts.read_header", owner: "TLS-024", tier: core, is: clientTimeout},
		{path: "ingress.timeouts.read_body_idle", owner: "TLS-024", tier: core, is: clientTimeout},
		{path: "ingress.timeouts.write_idle", owner: "TLS-024", tier: core, is: clientTimeout},
		{path: "ingress.timeouts.idle", owner: "TLS-024", tier: core, is: clientTimeout},
		{path: "ingress.max_header_size", owner: "TLS-024", tier: core, is: sized(kib, mib)},
		{path: "ingress.access_log", owner: "TLS-028", tier: core, is: boolean()},
		{path: "ingress.log_max_size", owner: "TLS-030", tier: core, is: sized(mib, gib)},
		{path: "ingress.log_max_files", owner: "TLS-030", tier: core, is: integer(1, 100)},
		{path: "ingress.metrics.enabled", owner: "TLS-031", tier: release1, is: boolean()},
		{path: "ingress.metrics.port", owner: "TLS-031", tier: release1, is: port},
		{
			path: "ingress.metrics.bind", owner: "TLS-031", tier: release1,
			is: either(word("loopback"), listOf(str(internalAddresses())).count(1, 16)),
		},
		{path: "ingress.metrics.allow", owner: "TLS-031", tier: release1, is: listOf(str(addressRanges())).count(0, 32)},

		// The rollout: 04-deployment-and-releases.md.
		{path: "deploy.readiness_timeout", owner: "REL-009", tier: core, is: period(second, hour)},
		{path: "deploy.drain_timeout", owner: "REL-009", tier: core, is: period(0, hour)},
		{path: "deploy.stop_timeout", owner: "REL-009", tier: core, is: period(second, hour).inWholeSeconds()},
		{path: "deploy.keep_releases", owner: "REL-009", tier: core, is: integer(1, 100)},
		{path: "deploy.batch_size", owner: "REL-010", tier: release1, is: either(integer(1, 0), str(percentages()))},
		{path: "deploy.batch_pause", owner: "REL-010", tier: release1, is: period(0, 24*hour)},
		{path: "deploy.parallel_services", owner: "REL-010", tier: release1, is: boolean()},
	}
}

// notOffered is the hint for a network setting that a service does not
// take.
const notOffered = "the setting is not offered"

// The top-level key of the hook entries.
const keyHooks = "hooks"

// placeOfEntry narrows the key in of a hook entry: an entry runs in a
// container of the new release at the hook point pre-switch only.
func placeOfEntry(path []segment) *form {
	if len(path) >= 2 && path[0].key == keyHooks && path[1].key == "pre-switch" {
		return nil
	}
	local := str(&rule{
		accepted: "local; release is accepted at the hook point pre-switch only",
		accepts:  func(text string) bool { return text == "local" },
	})
	return &local
}

// timeoutOfEntry narrows the key timeout of a hook entry: the hook points
// on-failure and finally have a shorter range.
func timeoutOfEntry(path []segment) *form {
	if len(path) >= 2 && path[0].key == keyHooks && (path[1].key == "on-failure" || path[1].key == "finally") {
		short := period(time.Second, 5*time.Minute)
		return &short
	}
	return nil
}
