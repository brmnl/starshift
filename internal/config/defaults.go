package config

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/duration"
)

// builtin is one row of the table of built-in defaults: what a key of the
// index has where the configuration gives it no value. A row states exactly
// one of text, empty, value, below and none.
type builtin struct {
	// path is the key path as the index writes it. A map that the index
	// implies and does not list has a row where the table states when it
	// exists.
	path string
	// text is the default of a scalar that is the same at every place,
	// and inQuotes states that it is written in quotes.
	text     string
	inQuotes bool
	// empty is KindList or KindMap for a key whose default is the empty
	// list or the empty map.
	empty Kind
	// value returns the default where it depends on other values: on
	// another key, on the kind of a service or on the place of the key.
	// holder is the map that holds the key. It returns nil where the key
	// has no default.
	value valuer
	// below is true for a map that has no default of its own and exists
	// where a key below it has one.
	below bool
	// option returns the default of a key of a map whose keys the index
	// does not list one by one, or nil. holder is that map.
	option func(d *defaulter, holder value, name string) *Node
	// none states why the key has no default. A map with such a row is
	// never added, and its keys take their defaults where the file holds
	// the map.
	none string
	// words states, for a key whose default is no value of the key, what
	// applies where the effective configuration holds no value for it,
	// such as "unlimited". The command config show prints it as a
	// comment (CFG-043). With beside, the words apply only in a map that
	// holds the key of that name: the key whose default states the case
	// in which this key has none.
	words  string
	beside string
}

// inWords returns the row with what applies without a value of the key.
func (b builtin) inWords(words string) builtin {
	b.words = words
	return b
}

// besideStablePeriod returns the row whose words apply only in a map that
// holds the running period: on a service without a route and without
// health.command, the one case in which the health check of the image
// gives its own settings.
func (b builtin) besideStablePeriod() builtin {
	b.beside = keyStablePeriod
	return b
}

// The defaults that are no value of their key, in words.
const (
	wordsUnlimited = "unlimited"
	wordsOfImage   = "that of the health check of the image, where the image declares one"
)

// keyStablePeriod is the key of the running period, which has a default
// exactly on a service without a route and without health.command: the
// case in which the health check of the image gives its own settings.
const keyStablePeriod = "stable_period"

// defaultsInWords returns the rows of the table whose default is no value
// of the key, by the key path.
func defaultsInWords() map[string]builtin {
	rows := map[string]builtin{}
	for _, row := range builtins() {
		if row.words != "" {
			rows[row.path] = row
		}
	}
	return rows
}

// valuer returns the default of a key of the map holder, or nil where the
// key has none.
type valuer func(d *defaulter, holder value) *Node

// The reasons for which a key has no default.
const (
	// reasonRequired is the reason of a key that its owning requirement
	// requires, always or under a condition that it states.
	reasonRequired = "the key is required"
	// reasonUnset is the reason of a key for which its owning requirement
	// states that it has no default.
	reasonUnset = "the owning requirement states no default"
	// reasonOfImage is the reason of a key whose value the image of the
	// service gives where the configuration sets none.
	reasonOfImage = "the image gives the value, which the configuration does not hold"
	// reasonOutside is the reason of a key that is no part of an effective
	// configuration.
	reasonOutside = "the key is no part of an effective configuration"
	// reasonNamed is the reason of a key that stands for names.
	reasonNamed = "an entry exists where the file names it"
	// reasonItem is the reason of the row of the items of a list.
	reasonItem = "an item of a list has no default; its keys have theirs"
	// reasonOfRelease is the reason of a key whose default is a constant of
	// each release of starshift, which the specification does not state.
	reasonOfRelease = "the default is a reference that each release fixes, and the specification states none"
)

// builtins returns the table of built-in defaults: one row for every key
// of the index, with its default or with the reason why it has none. The
// owning requirement of the key states the default; the index names the
// owner. A default is written here and nowhere else: step 8 of the order
// of evaluation fills the table into the effective configuration, and the
// rules of step 10 read the effective value.
//
// A later change adds a key as one row here together with its row of the
// index. A test fails for a key of the index without a row.
func builtins() []builtin {
	return []builtin{
		// The file itself: 01-configuration.md. The key confirm stands in
		// the entry of an environment, which is no part of an effective
		// configuration, so step 8 has no place for its default.
		none("version", reasonRequired),
		none("minimum_tool_version", reasonUnset),
		none("project", reasonRequired),
		none("environments", reasonOutside),
		none("environments.<name>", reasonOutside),
		fixed("environments.<name>.confirm", wordFalse),
		none("x-<name>", reasonOutside),

		// Images, registries and the build: 03-build-and-images.md.
		derived("image", projectName),
		none("registry.server", reasonUnset),
		none("registry.username", reasonUnset),
		none("registry.password", reasonUnset),
		none("registry.pull.username", reasonUnset),
		none("registry.pull.password", reasonUnset),
		emptyMap("registry.additional"),
		none("registry.additional.<address>.username", reasonUnset),
		none("registry.additional.<address>.password", reasonUnset),
		none("registry.additional.<address>.pull.username", reasonUnset),
		none("registry.additional.<address>.pull.password", reasonUnset),
		fixed("registry.transfer.port", "15050"),
		none("registry.transfer.image", reasonOfRelease),
		// Without the key no signature is verified (IMG-040).
		none("registry.verify", "the key declares a signature policy, and without it there is none"),
		none("registry.verify.key", reasonUnset),
		none("registry.verify.certificate_identity", reasonUnset),
		none("registry.verify.certificate_identity_regexp", reasonUnset),
		none("registry.verify.certificate_oidc_issuer", reasonUnset),
		none("registry.verify.certificate_oidc_issuer_regexp", reasonUnset),
		none("registry.verify.trusted_root", reasonUnset),
		fixed("registry.verify.timeout", "60s"),
		emptyMap("build"),
		fixed("build.source", "commit"),
		fixed("build.allow_dirty", wordFalse),
		fixed("build.context", "."),
		fixed("build.dockerfile", "Dockerfile"),
		none("build.target", "without the key the last stage of the build file is built"),
		emptyMap("build.args"),
		emptyMap("build.labels"),
		emptyList("build.secrets"),
		emptyList("build.ssh"),
		none("build.builder", "without the key the builder that Buildx selects is used"),
		none("build.platforms", "the default is derived from the servers that run the image (IMG-017), which step 8 does not compute").
			inWords("the platforms of the servers that run the image"),
		emptyList("build.cache_from"),
		emptyList("build.cache_to"),
		none("build.provenance", "without the key the default of the builder applies"),
		fixed("build.sbom", wordFalse),

		// The inventory: 02-servers-and-ssh.md.
		none("servers", reasonRequired),
		none("servers.<name>", reasonNamed),
		none("servers.<name>.host", reasonRequired),
		none("servers.<name>.user", reasonUnset),
		none("servers.<name>.port", "the port is 22 or the one that the SSH configuration of the operator sets, by the profile of the connection, which the configuration does not hold").
			inWords("22, or with the operator profile the port that the SSH configuration of the operator sets"),
		none("servers.<name>.jump", reasonUnset),
		emptyList("servers.<name>.groups"),
		derived("servers.<name>.platform", platformOfServer),
		fixed("servers.<name>.allow_unmanaged_firewall", wordFalse),
		none("servers.<name>.identity.file", reasonUnset),
		none("servers.<name>.identity.secret", reasonUnset),
		none("servers.<name>.identity.certificate_secret", reasonUnset),
		none("servers.<name>.identity.passphrase_secret", reasonUnset),

		// Secret sources: 12-secrets.md. The timeout and the passed
		// variables apply to the source command only.
		none("secrets", reasonUnset),
		none("secrets.<name>.command", reasonUnset),
		none("secrets.<name>.environment", reasonUnset),
		none("secrets.<name>.file", reasonUnset),
		fixed("secrets.<name>.format", "text"),
		none("secrets.<name>.field", reasonUnset),
		none("secrets.<name>.decode", reasonUnset),
		derived("secrets.<name>.timeout", where(hasCommand, constant("30s"))),
		derived("secrets.<name>.pass_environment", where(hasCommand, emptyValue(KindList))),

		// Services: 08-services.md, with the keys that other documents own.
		none("services", reasonRequired),
		none("services.<name>", reasonNamed),
		fixed("services.<name>.enabled", wordTrue),
		derived("services.<name>.image", imageOfService),
		none("services.<name>.build", "without the key the service has no versioned image of its own"),
		none("services.<name>.command", reasonOfImage),
		none("services.<name>.entrypoint", reasonOfImage),
		none("services.<name>.working_dir", reasonOfImage),
		none("services.<name>.environment", reasonUnset),
		none("services.<name>.server_environment", reasonUnset),
		none("services.<name>.secrets", reasonUnset),
		none("services.<name>.secrets[]", reasonItem),
		none("services.<name>.secrets[].source", reasonRequired),
		derived("services.<name>.secrets[].target", sibling(keySource)),
		fixedInQuotes("services.<name>.secrets[].mode", "0400"),
		none("services.<name>.port", reasonUnset),
		none("services.<name>.servers", "the placement of a service follows SVC-009 and is no default of the key"),
		derived("services.<name>.hostname", nameOfHolder),
		emptyMap("services.<name>.labels"),

		// Routes: 06-ingress.md and 07-tls-and-request-handling.md. The
		// keys tls, redirect_to_https and access_log are settings of the
		// host name: the default applies where no route of the host name
		// sets the key (TLS-002).
		none("services.<name>.routes", reasonUnset),
		none("services.<name>.routes[].hosts", reasonRequired),
		none("services.<name>.routes[].paths", "without the key the route receives every path"),
		fixed("services.<name>.routes[].strip_prefix", wordFalse),
		derived("services.<name>.routes[].port", portOfService),
		emptyList("services.<name>.routes[].snippets"),
		derived("services.<name>.routes[].tls", unlessSetForHost("tls", constant(tlsAuto))),
		none("services.<name>.routes[].tls.mode", reasonRequired),
		none("services.<name>.routes[].tls.certificate", reasonRequired),
		none("services.<name>.routes[].tls.key", reasonRequired),
		derived("services.<name>.routes[].redirect_to_https", unlessSetForHost("redirect_to_https", where(servedOverTLS, constant(wordTrue)))),
		none("services.<name>.routes[].basic_auth", reasonUnset),
		none("services.<name>.routes[].basic_auth[].user", reasonRequired),
		none("services.<name>.routes[].basic_auth[].password_hash", reasonRequired),
		none("services.<name>.routes[].allow_ips", "without the key every address is allowed"),
		none("services.<name>.routes[].client_certificates.ca", reasonRequired),
		fixed("services.<name>.routes[].timeouts.connect", "3s"),
		fixed("services.<name>.routes[].timeouts.response_header", "0s"),
		none("services.<name>.routes[].max_body_size", "without the key the size of a request body has no limit"),
		none("services.<name>.routes[].buffering.request", "without the key nothing is buffered"),
		none("services.<name>.routes[].buffering.response", "without the key nothing is buffered"),
		derived("services.<name>.routes[].access_log", unlessSetForHost("access_log", constant(wordTrue))),
		fixed("services.<name>.routes[].access_log.enabled", wordTrue),
		emptyList("services.<name>.routes[].access_log.request_headers"),
		emptyList("services.<name>.routes[].access_log.response_headers"),
		fixed("services.<name>.routes[].access_log.mask_client_address", wordFalse),
		fixed("services.<name>.routes[].access_log.redact_query", wordFalse),

		// Readiness. The keys of the HTTP probe have a default on a
		// service with a route (SVC-016), those of the command check on
		// a service with health.command (SVC-017), and the running
		// period on a service with neither (SVC-019). Without a route
		// and without a command, the health check of the image gives
		// the interval, the timeout, the retries and the start period.
		derived("services.<name>.health.path", where(isRouted, constant("/"))),
		derived("services.<name>.health.port", where(isRouted, portOfService)),
		derived("services.<name>.health.method", where(isRouted, constant("GET"))),
		derived("services.<name>.health.headers", where(isRouted, emptyValue(KindMap))),
		derived("services.<name>.health.status", where(isRouted, constant("200-399"))),
		derived("services.<name>.health.passes", where(isRouted, constant("1"))),
		derived("services.<name>.health.interval", choose(isRouted, constant("1s"), where(hasHealthCommand, constant("30s")))).inWords(wordsOfImage).besideStablePeriod(),
		derived("services.<name>.health.timeout", where(anyOf(isRouted, hasHealthCommand), constant("5s"))).inWords(wordsOfImage).besideStablePeriod(),
		none("services.<name>.health.command", reasonUnset),
		derived("services.<name>.health.retries", where(hasHealthCommand, constant("3"))).inWords(wordsOfImage).besideStablePeriod(),
		derived("services.<name>.health.start_period", where(hasHealthCommand, readinessTimeoutOfService)).inWords(wordsOfImage).besideStablePeriod(),
		derived("services.<name>.health.start_interval", where(hasHealthCommand, constant("1s"))),
		fixed("services.<name>.health.disable", wordFalse),
		derived("services.<name>.health.stable_period", where(neither(isRouted, hasHealthCommand), stablePeriodOfService)),
		derived("services.<name>.health.readiness_timeout", follows("deploy", "readiness_timeout")),

		// Replacement, stop, resources and safety settings.
		derived("services.<name>.replacement", replacementOfService),
		none("services.<name>.stop_signal", "the default is the stop signal that the image declares, otherwise SIGTERM, and the configuration does not hold the image").
			inWords("the stop signal of the image, otherwise SIGTERM"),
		derived("services.<name>.stop_timeout", follows("deploy", "stop_timeout")),
		derived("services.<name>.drain_timeout", where(isRouted, follows("deploy", "drain_timeout"))),
		fixed("services.<name>.init", wordFalse),
		fixed("services.<name>.restart", "unless-stopped"),
		emptyList("services.<name>.needs"),
		fixed("services.<name>.logging.driver", "local"),
		{path: "services.<name>.logging.options", below: true, option: optionsOfLogging()},
		none("services.<name>.mem_limit", "without the key the memory has no limit").inWords(wordsUnlimited),
		none("services.<name>.cpus", "without the key the processor time has no limit").inWords(wordsUnlimited),
		fixed("services.<name>.no_new_privileges", wordTrue),
		fixed("services.<name>.pids_limit", "4096"),
		derived("services.<name>.cap_drop", choose(isStateful, emptyValue(KindList), words("ALL"))),
		emptyList("services.<name>.cap_add"),
		fixed("services.<name>.read_only", wordFalse),
		emptyList("services.<name>.tmpfs"),
		none("services.<name>.tmpfs[]", reasonItem),
		none("services.<name>.tmpfs[].path", reasonRequired),
		none("services.<name>.tmpfs[].size", "without the key the default of the kernel applies"),
		none("services.<name>.user", reasonOfImage),
		emptyList("services.<name>.exceptions"),
		fixed("services.<name>.privileged", wordFalse),
		none("services.<name>.pid", reasonUnset),
		none("services.<name>.assets", reasonUnset),
		none("services.<name>.assets.path", reasonRequired),
		derived("services.<name>.assets.keep_releases", keptAssetReleases),

		// Stateful services and storage:
		// 09-stateful-services-and-storage.md.
		fixed("services.<name>.stateful", wordFalse),
		derived("services.<name>.pre_update", where(isStateful, emptyValue(KindList))),
		none("services.<name>.volumes", reasonUnset),
		none("services.<name>.volumes[]", reasonItem),
		derived("services.<name>.volumes[].type", typeOfMount),
		none("services.<name>.volumes[].source", reasonRequired),
		none("services.<name>.volumes[].target", reasonRequired),
		fixed("services.<name>.volumes[].read_only", wordFalse),
		fixed("services.<name>.volumes[].external", wordFalse),
		fixed("services.<name>.volumes[].shared", wordFalse),
		none("services.<name>.files", reasonUnset),
		none("services.<name>.files[].source", reasonUnset),
		none("services.<name>.files[].content", reasonUnset),
		none("services.<name>.files[].target", reasonRequired),
		fixedInQuotes("services.<name>.files[].mode", "0444"),

		// Networking: 11-networking.md.
		none("services.<name>.publish", reasonUnset),
		none("services.<name>.publish[].published", reasonRequired),
		derived("services.<name>.publish[].target", sibling("published")),
		fixed("services.<name>.publish[].protocol", "tcp"),
		none("services.<name>.publish[].exposure", reasonRequired),
		emptyList("services.<name>.network.aliases"),
		emptyList("services.<name>.network.external"),

		// Tasks: 10-tasks-and-commands.md. A task takes over the entry
		// point and the lists of its base service unless it sets them.
		none("tasks", reasonUnset),
		none("tasks.<name>", reasonNamed),
		none("tasks.<name>.service", reasonRequired),
		none("tasks.<name>.command", reasonRequired),
		derived("tasks.<name>.entrypoint", ofBaseService("entrypoint")),
		emptyMap("tasks.<name>.environment"),
		derived("tasks.<name>.secrets", ofBaseService(keySecrets)),
		derived("tasks.<name>.volumes", ofBaseService("volumes")),
		derived("tasks.<name>.files", ofBaseService("files")),
		derived("tasks.<name>.server", firstServerOfBaseService),
		fixed("tasks.<name>.timeout", "10m"),

		// Hooks and aliases: 13-hooks.md. Every hook point has a list,
		// which is empty by default (HKS-001).
		{path: keyHooks, below: true},
		emptyList("hooks.<hook point>"),
		none("hooks.<hook point>[]", reasonItem),
		none("hooks.<hook point>[].run", reasonRequired),
		none("hooks.<hook point>[].name", reasonUnset),
		fixed("hooks.<hook point>[].in", "local"),
		derived("hooks.<hook point>[].service", onlyApplicationService),
		derived("hooks.<hook point>[].timeout", timeoutOfEntryByPoint),
		emptyList("hooks.<hook point>[].secrets"),
		derived("hooks.<hook point>[].pass_environment", where(runsLocally, emptyValue(KindList))),
		fixed("hooks.<hook point>[].required", wordFalse),
		emptyMap(keyAliases),

		// The shared ingress: 06-ingress.md and
		// 07-tls-and-request-handling.md. A configuration without the key
		// ingress expresses no settings; one with the key expresses the
		// complete set, each unset key with its default (ING-011).
		none("ingress", "a configuration without the key expresses no settings of the shared ingress"),
		none("ingress.image", reasonOfRelease),
		fixed("ingress.publish", wordTrue),
		fixed("ingress.bind", "public"),
		fixed("ingress.http_port", "80"),
		fixed("ingress.https_port", "443"),
		derived("ingress.http3", follows("ingress", "publish")),
		fixed("ingress.stop_timeout", "30s"),
		none("ingress.mem_limit", reasonUnset),
		fixed("ingress.stream_close_delay", "0s"),
		none("ingress.health_host", reasonUnset),
		fixed("ingress.log_level", "info"),
		none("ingress.global_options", reasonUnset),
		none("ingress.snippets", reasonUnset),
		none("ingress.acme.email", reasonUnset),
		none("ingress.acme.ca", "the default is the production directory of Let's Encrypt, whose address the specification does not state"),
		none("ingress.acme.ca_root", reasonUnset),
		none("ingress.acme.dns", "without the key a host name is not validated through DNS"),
		none("ingress.acme.dns.provider", reasonRequired),
		emptyList("ingress.acme.dns.arguments"),
		emptyMap("ingress.acme.dns.options"),
		emptyList("ingress.trusted_proxies"),
		fixed("ingress.timeouts.read_header", "1m"),
		fixed("ingress.timeouts.read_body_idle", "1m"),
		fixed("ingress.timeouts.write_idle", "1m"),
		fixed("ingress.timeouts.idle", "5m"),
		fixed("ingress.max_header_size", "16KiB"),
		fixed("ingress.access_log", wordTrue),
		fixed("ingress.log_max_size", "20MiB"),
		fixed("ingress.log_max_files", "5"),
		fixed("ingress.metrics.enabled", wordFalse),
		fixed("ingress.metrics.port", "9180"),
		fixed("ingress.metrics.bind", "loopback"),
		emptyList("ingress.metrics.allow"),

		// The rollout: 04-deployment-and-releases.md.
		fixed("deploy.readiness_timeout", "30s"),
		fixed("deploy.drain_timeout", "30s"),
		fixed("deploy.stop_timeout", "30s"),
		fixed("deploy.keep_releases", "5"),
		fixed("deploy.batch_size", "100%"),
		fixed("deploy.batch_pause", "0s"),
		fixed("deploy.parallel_services", wordFalse),
	}
}

// fixed returns the row of a scalar whose default is the same everywhere.
func fixed(path, text string) builtin {
	return builtin{path: path, text: text}
}

// fixedInQuotes returns the row of a key whose default is one text that
// is written in quotes, as the form of the key requires: a file mode.
func fixedInQuotes(path, text string) builtin {
	return builtin{path: path, text: text, inQuotes: true}
}

// emptyList returns the row of a key whose default is the empty list.
func emptyList(path string) builtin {
	return builtin{path: path, empty: KindList}
}

// emptyMap returns the row of a key whose default is the empty map. The
// keys of the map then take their defaults.
func emptyMap(path string) builtin {
	return builtin{path: path, empty: KindMap}
}

// derived returns the row of a key whose default depends on other values.
func derived(path string, value valuer) builtin {
	return builtin{path: path, value: value}
}

// none returns the row of a key that has no default.
func none(path, reason string) builtin {
	return builtin{path: path, none: reason}
}

// scalarOf returns a scalar that a default supplies.
func scalarOf(text string) *Node {
	return &Node{Kind: KindScalar, Text: text, Style: StylePlain}
}

// constant returns the default that is one text. Every place that has the
// default shares the one value.
func constant(text string) valuer {
	shared := scalarOf(text)
	return func(*defaulter, value) *Node { return shared }
}

// words returns the default that is a list of texts.
func words(texts ...string) valuer {
	shared := &Node{Kind: KindList}
	for _, text := range texts {
		shared.Items = append(shared.Items, scalarOf(text))
	}
	return func(*defaulter, value) *Node { return shared }
}

// emptyValue returns the default that is the empty list or the empty map.
func emptyValue(kind Kind) valuer {
	shared := &Node{Kind: kind}
	return func(*defaulter, value) *Node { return shared }
}

// textOrNone returns a scalar, or nil for an empty text: there is then
// nothing that the default could follow.
func textOrNone(text string) *Node {
	if text == "" {
		return nil
	}
	return scalarOf(text)
}

// where returns the default that applies under a condition only.
func where(applies func(d *defaulter, holder value) bool, then valuer) valuer {
	return choose(applies, then, func(*defaulter, value) *Node { return nil })
}

// choose returns the default that is one of two by a condition.
func choose(applies func(d *defaulter, holder value) bool, then, otherwise valuer) valuer {
	return func(d *defaulter, holder value) *Node {
		if applies(d, holder) {
			return then(d, holder)
		}
		return otherwise(d, holder)
	}
}

// anyOf returns the condition that holds when one of the conditions does.
func anyOf(conditions ...func(d *defaulter, holder value) bool) func(d *defaulter, holder value) bool {
	return func(d *defaulter, holder value) bool {
		return slices.ContainsFunc(conditions, func(holds func(*defaulter, value) bool) bool { return holds(d, holder) })
	}
}

// neither returns the condition that holds when none of the conditions
// does.
func neither(conditions ...func(d *defaulter, holder value) bool) func(d *defaulter, holder value) bool {
	one := anyOf(conditions...)
	return func(d *defaulter, holder value) bool { return !one(d, holder) }
}

// follows returns the default that is the effective value of the scalar at
// a key path: a project-wide value that a key of a service follows.
// The value is that of the whole configuration, so it is read once and
// shared by every key that follows it.
func follows(keys ...string) valuer {
	var once sync.Once
	var shared *Node
	return func(d *defaulter, _ value) *Node {
		once.Do(func() { shared = textOrNone(d.scalar(keys...)) })
		return shared
	}
}

// sibling returns the default that is the value of another key of the
// same map.
func sibling(key string) valuer {
	return func(d *defaulter, holder value) *Node { return textOrNone(d.word(holder, key)) }
}

// projectName is the default of image: the project name (IMG-001).
func projectName(d *defaulter, _ value) *Node {
	return textOrNone(d.project)
}

// versionedRepository returns the repository of the versioned image of a
// service with the key build that names none: that of the project image
// with the name of the service (IMG-006).
func versionedRepository(projectImage, service string) string {
	return projectImage + "-" + service
}

// imageOfService is the default of the image of a service with a build
// map. With build: false the key is required. Without build the service
// runs the project image, which is an image with its version and so no
// value of the key.
func imageOfService(d *defaulter, service value) *Node {
	build, written := service.child(keyBuild)
	image := d.scalar(keyImage)
	if !written || !build.isMap() || image == "" {
		return nil
	}
	return scalarOf(versionedRepository(image, service.name()))
}

// platformOfServer is the default of the platform of a server (IMG-018):
// the single entry of the top-level build.platforms, or linux/amd64 when
// that key is not set. With several entries every server states its
// platform.
func platformOfServer(d *defaulter, _ value) *Node {
	build, _ := d.top.child(keyBuild)
	if !build.has("platforms") {
		return scalarOf("linux/amd64")
	}
	platforms, usable := build.child("platforms")
	entries := platforms.elements()
	// A list that is not valid, or that holds an entry that is not, gives
	// no platform.
	if !usable || len(entries) != 1 || len(platforms.node.Items) != 1 {
		return nil
	}
	text, _ := entries[0].word()
	return textOrNone(text)
}

// hasCommand reports whether a secret definition has the source command.
func hasCommand(_ *defaulter, definition value) bool {
	return definition.has(keyCommand)
}

// nameOfHolder is the default that is the name of the map which holds
// the key: the host name of a container is the name of its service
// (SVC-013).
func nameOfHolder(_ *defaulter, holder value) *Node {
	return textOrNone(holder.name())
}

// isRouted reports whether the key stands in a service with a route.
func isRouted(d *defaulter, holder value) bool {
	facts := d.factsOf(holder)
	return facts != nil && facts.routed
}

// hasHealthCommand reports whether the key stands in a service that
// declares health.command.
func hasHealthCommand(d *defaulter, holder value) bool {
	facts := d.factsOf(holder)
	return facts != nil && facts.command
}

// isStateful reports whether the key stands in a stateful service.
func isStateful(d *defaulter, holder value) bool {
	facts := d.factsOf(holder)
	return facts != nil && facts.stateful
}

// portOfService is the default of the port of a route and of the HTTP
// probe: the port of the service, where it has one (ING-020, SVC-016).
func portOfService(d *defaulter, holder value) *Node {
	service, _ := d.serviceOf(holder)
	return textOrNone(d.word(service, keyPort))
}

// readinessTimeoutOfService is the default of the start period of the
// command check: the readiness timeout of the service (SVC-017).
func readinessTimeoutOfService(d *defaulter, holder value) *Node {
	service, found := d.serviceOf(holder)
	if !found {
		return nil
	}
	return textOrNone(d.word(d.below(service, "health"), "readiness_timeout"))
}

// The running period of a service without another readiness check, and
// the lower end of the range of its key (SVC-019).
const (
	defaultStablePeriod = 10 * time.Second
	minStablePeriod     = time.Second
)

// stablePeriodOfService is the default of the running period (SVC-019):
// 10s, or half of the readiness timeout of the service where that is
// shorter, so that the default is shorter than the timeout as the rule of
// the key demands. It is never below 1s, the lower end of the range of
// the key.
func stablePeriodOfService(d *defaulter, holder value) *Node {
	period := defaultStablePeriod
	if timeout := readinessTimeoutOfService(d, holder); timeout != nil {
		// A timeout that is no duration is reported by the rule of its key.
		if limit, err := duration.Parse(timeout.Text); err == nil && limit > 0 {
			period = max(min(period, limit/2), minStablePeriod)
		}
	}
	return scalarOf(duration.Format(period))
}

// defaultKeptAssetReleases is the number of previous releases whose asset
// files are kept (SVC-045).
const defaultKeptAssetReleases = 2

// keptAssetReleases is the default of assets.keep_releases (SVC-045): 2,
// or deploy.keep_releases where that is lower, because the key is at most
// that number.
func keptAssetReleases(d *defaulter, _ value) *Node {
	kept := defaultKeptAssetReleases
	// A number that is not valid is reported by the rule of its key.
	if limit, err := strconv.Atoi(d.scalar("deploy", "keep_releases")); err == nil && limit >= 0 {
		kept = min(kept, limit)
	}
	return scalarOf(strconv.Itoa(kept))
}

// replacementOfService is the default of the replacement mode (SVC-023,
// SVC-024): stop-first where the service publishes a port or mounts
// storage for writing that is not shared, and otherwise overlap. A
// stateful service does not take the key.
func replacementOfService(d *defaulter, service value) *Node {
	if isStateful(d, service) {
		return nil
	}
	publish, _ := service.child("publish")
	if len(publish.elements()) > 0 || slices.ContainsFunc(mountsOf(d, service), func(m mount) bool { return m.writable && !m.shared }) {
		return scalarOf("stop-first")
	}
	return scalarOf("overlap")
}

// optionsOfLogging returns the defaults of the options of the logging
// driver of a service (SVC-034, SVC-035): the driver local bounds the log,
// and json-file keeps five files.
func optionsOfLogging() func(d *defaulter, options value, name string) *Node {
	maxSize, maxFile, compress := scalarOf("20m"), scalarOf("5"), scalarOf(wordTrue)
	return func(d *defaulter, options value, name string) *Node {
		service, found := d.serviceOf(options)
		if !found {
			return nil
		}
		driver := d.word(d.below(service, "logging"), "driver")
		switch {
		case driver == "local" && name == "max-size":
			return maxSize
		case (driver == "local" || driver == "json-file") && name == "max-file":
			return maxFile
		case driver == "local" && name == "compress":
			return compress
		}
		return nil
	}
}

// typeOfMount is the default of the type of a volume entry (DAT-021):
// bind when the source starts with "/", and otherwise volume.
func typeOfMount(_ *defaulter, entry value) *Node {
	switch source := entry.wordAt(keySource); {
	case source == "":
		return nil
	case strings.HasPrefix(source, "/"):
		return scalarOf("bind")
	}
	return scalarOf("volume")
}

// baseOf returns the base service of a task.
func (d *defaulter) baseOf(task value) (value, bool) {
	facts := d.services[task.wordAt(keyService)]
	if facts == nil {
		return value{}, false
	}
	return facts.v, true
}

// ofBaseService returns the default of a key of a task that is the value
// of the same key of its base service (TSK-001), where that service sets
// the key.
func ofBaseService(key string) valuer {
	return func(d *defaulter, task value) *Node {
		base, _ := d.baseOf(task)
		taken, _ := base.child(key)
		return taken.node
	}
}

// firstServerOfBaseService is the default of the server of a task
// (TSK-001): the first server of its base service in the order of the
// inventory.
func firstServerOfBaseService(d *defaulter, task value) *Node {
	base, found := d.baseOf(task)
	if !found {
		return nil
	}
	placement, written := base.child(keyServers)
	switch {
	case written:
	case base.has(keyServers) || len(d.servers) != 1:
		return nil
	default:
		// A service that does not say where it runs is on the one server
		// of the inventory (SVC-009).
		return scalarOf(d.servers[0])
	}
	earliest := len(d.servers)
	for _, entry := range placement.elements() {
		text, _ := entry.word()
		if place, known := d.first[text]; known && place < earliest {
			earliest = place
		}
	}
	if earliest == len(d.servers) {
		return nil
	}
	return scalarOf(d.servers[earliest])
}

// runsLocally reports whether a hook entry runs on the operator machine.
func runsLocally(d *defaulter, entry value) bool {
	return d.word(entry, "in") != inRelease
}

// onlyApplicationService is the default of the service of a hook entry
// with in: release (HKS-002): the only application service that is
// enabled, where the project has exactly one.
func onlyApplicationService(d *defaulter, entry value) *Node {
	if runsLocally(d, entry) || len(d.applications) != 1 {
		return nil
	}
	return scalarOf(d.applications[0])
}

// timeoutOfEntryByPoint is the default of the timeout of a hook entry
// (HKS-002): 60s at the hook points on-failure and finally, and 10m
// everywhere else.
func timeoutOfEntryByPoint(_ *defaulter, entry value) *Node {
	if timeoutOfEntry(entry.effectivePath()) != nil {
		return scalarOf("60s")
	}
	return scalarOf("10m")
}

// settingOfHost returns the value that a route sets for a setting of the
// host name or, where it sets none, the value that a route of an enabled
// service sets for one of its host names. Host names are compared without
// regard to letter case.
func (d *defaulter) settingOfHost(route value, key string) (value, bool) {
	if set, found := route.child(key); found {
		return set, true
	}
	for _, host := range hostNamesOf(route) {
		if set, found := d.hostSettings[settingOfName{host: host, key: key}]; found {
			return set, true
		}
	}
	return value{}, false
}

// unlessSetForHost returns the default of a setting of the host name: it
// applies where none of the routes of the host names of the route sets the
// key (TLS-002). Where another route sets it, that value applies to the
// host name, and the route has no default.
func unlessSetForHost(key string, then valuer) valuer {
	return func(d *defaulter, route value) *Node {
		if _, set := d.settingOfHost(route, key); set {
			return nil
		}
		return then(d, route)
	}
}

// servedOverTLS reports whether the host names of a route have a TLS mode
// other than off. Only then is there something to redirect to (TLS-014).
func servedOverTLS(d *defaulter, route value) bool {
	tls, set := d.settingOfHost(route, "tls")
	return !set || modeOf(tls) != tlsOff
}
