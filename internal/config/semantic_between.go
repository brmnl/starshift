package config

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// The rules of this file concern several parts of the configuration
// together: services among each other, tasks, hook entries, aliases, the
// shared ingress and the published ports.

// acrossServices checks the rules between the services of the project.
func (s *semantics) acrossServices() {
	s.needs()
	s.sharedNames()
	s.sharedStorage()
	s.hostNames()
}

// needs checks the dependencies between services (SVC-030, CFG-028,
// DAT-001).
func (s *semantics) needs() {
	names := make([]string, 0, len(s.services))
	for _, svc := range s.services {
		names = append(names, svc.name)
	}
	graph := map[string][]value{}
	for _, svc := range s.services {
		needs, _ := svc.v.child("needs")
		s.unique(needs.elements(), "service")
		for _, need := range needs.elements() {
			text, ok := need.word()
			other := s.byName[text]
			switch {
			case !ok:
			case other == nil:
				s.fault(codeReference, need, the("entry", need)+" names no service of the project; the services are "+list(names))
			case other == svc:
				s.fault(codeKeyConflict, need, "the service "+svc.name+" needs itself")
			case svc.enabled && !other.enabled:
				s.fault(codeReferenceDisabled, need, "the service "+svc.name+" needs the service "+other.name+", which is disabled in the environment "+s.environment)
			case svc.stateful && !other.stateful:
				s.fault(codeKeyConflict, need, "the stateful service "+svc.name+" needs the application service "+other.name+
					"; stateful services are created before application services")
			default:
				graph[svc.name] = append(graph[svc.name], need)
			}
		}
	}
	// A cycle is reported once, at the entry that closes it.
	state := map[string]int{}
	var trail []string
	var visit func(name string)
	visit = func(name string) {
		state[name] = 1
		trail = append(trail, name)
		for _, need := range graph[name] {
			next, _ := need.word()
			switch state[next] {
			case 0:
				visit(next)
			case 1:
				cycle := append(slices.Clone(trail[slices.Index(trail, next):]), next)
				s.fault(codeCycle, need, "the services need each other in a cycle: "+strings.Join(cycle, " -> "))
			}
		}
		trail = trail[:len(trail)-1]
		state[name] = 2
	}
	for _, name := range names {
		if state[name] == 0 {
			visit(name)
		}
	}
}

// sharedNames checks the names that the services share: an alias that two
// services declare (NET-023), and a repository that services name with
// different build settings (IMG-006).
func (s *semantics) sharedNames() {
	aliases := map[string]string{}
	builds := map[string]*serviceView{}
	for _, svc := range s.services {
		network, _ := svc.v.child("network")
		declared, _ := network.child("aliases")
		for _, alias := range declared.elements() {
			text, ok := alias.word()
			if !ok {
				continue
			}
			if owner, taken := aliases[text]; taken && owner != svc.name {
				s.fault(codeNameDuplicate, alias, "the services "+owner+" and "+svc.name+" declare the same alias")
				continue
			}
			aliases[text] = svc.name
		}
		build, hasBuild := svc.v.child(keyBuild)
		if !hasBuild {
			continue
		}
		repository := normalRepository(s.repositoryOf(svc.v))
		first, shared := builds[repository]
		if !shared {
			builds[repository] = svc
			continue
		}
		if earlier, _ := first.v.child(keyBuild); dumpNode(earlier.node) != dumpNode(build.node) {
			s.fault(codeKeyConflict, build, "the services "+first.name+" and "+svc.name+" name the same repository with different build settings")
		}
	}
}

// storageUse is one mount of a service or task.
type storageUse struct {
	// svc is nil for the mount of a task.
	svc *serviceView
	m   mount
}

// sharedStorage checks the storage that several services use (DAT-021,
// DAT-026): one volume has one value of external and of shared in the
// whole project, and storage that two services mount for writing on one
// server is declared as shared. Bind mounts whose sources are equal, or of
// which one contains the other, are the same storage.
func (s *semantics) sharedStorage() {
	var uses []storageUse
	for _, svc := range s.services {
		for _, m := range svc.mounts {
			if m.source != "" {
				uses = append(uses, storageUse{svc: svc, m: m})
			}
		}
	}
	tasks, _ := s.top.child(keyTasks)
	for _, task := range tasks.children() {
		for _, m := range mountsOf(s.defaults, task) {
			if m.source != "" {
				uses = append(uses, storageUse{m: m})
			}
		}
	}
	declared := map[string]mount{}
	// writers holds the services that mount a storage for writing.
	writers := map[string][]storageUse{}
	var binds []storageUse
	for _, use := range uses {
		if use.m.bind {
			binds = append(binds, use)
			continue
		}
		earlier, known := declared[use.m.source]
		switch {
		case !known:
			declared[use.m.source] = use.m
		case earlier.external != use.m.external || earlier.shared != use.m.shared:
			s.fault(codeKeyConflict, use.m.v, "two entries of the project name this volume with different values of external or shared")
			continue
		}
		s.writer(writers, "v"+use.m.source, []string{"v" + use.m.source}, use)
	}
	// A path is compared with the paths that contain it, so the shorter
	// path comes first.
	slices.SortStableFunc(binds, func(a, b storageUse) int { return len(a.m.source) - len(b.m.source) })
	for _, use := range binds {
		var around []string
		for at := use.m.source; at != ""; at = parentOf(at) {
			around = append(around, "b"+at)
			if at == "/" {
				break
			}
		}
		s.writer(writers, "b"+use.m.source, around, use)
	}
}

// writer notes a service that mounts a storage for writing, and reports
// the mount when another service writes to the same storage on a common
// server and not both declare it as shared. around names the storage and
// what contains it.
func (s *semantics) writer(writers map[string][]storageUse, storage string, around []string, use storageUse) {
	if use.svc == nil || !use.svc.enabled || !use.m.writable {
		return
	}
	defer func() { writers[storage] = append(writers[storage], use) }()
	for _, at := range around {
		for _, other := range writers[at] {
			if other.svc == use.svc || (other.m.shared && use.m.shared) || !other.svc.placed.meets(use.svc.placed) {
				continue
			}
			s.fault(codeKeyConflict, use.m.v, "the services "+other.svc.name+" and "+use.svc.name+
				" mount the same storage for writing on one server; such storage is declared with shared: true in both")
			return
		}
	}
}

// hostUse is one use of a host name by a route.
type hostUse struct {
	svc  *serviceView
	read ingressRoute
	host value
}

// hostNames checks the rules between the routes of the project (ING-025,
// TLS-002, TLS-008, TLS-014): no two routes have the same host name and
// path prefix, and a setting of a host name has one value on all routes of
// that host name.
func (s *semantics) hostNames() {
	byHost := map[string][]hostUse{}
	var order []string
	for _, svc := range s.services {
		if !svc.enabled {
			continue
		}
		for _, read := range svc.routes {
			for _, host := range read.hosts {
				text, _ := host.word()
				name := strings.ToLower(text)
				if _, seen := byHost[name]; !seen {
					order = append(order, name)
				}
				byHost[name] = append(byHost[name], hostUse{svc: svc, read: read, host: host})
			}
		}
	}
	for _, name := range order {
		uses := byHost[name]
		s.samePrefix(uses)
		s.hostSettings(uses)
		servers := newServerSet(len(s.servers))
		for _, use := range uses {
			if use.read.mode == tlsAuto {
				servers.join(use.svc.placed)
			}
		}
		switch {
		case servers.count() > 1 && !s.dnsValidation():
			// TLS-007: the validation request of the HTTP and TLS-ALPN
			// challenges reaches a server that did not start it.
			s.fault(codeValueInvalid, uses[0].host, "the host name "+name+" has tls: auto and is served by the servers "+s.named(servers)+
				"; each server would ask for its own certificate, and the challenge of one reaches another; "+
				`the arrangements are tls: "off" behind a load balancer that terminates TLS, with ingress.trusted_proxies; `+
				"tls with mode: files, whose pair is delivered to every server; and tls: auto with DNS validation under ingress.acme.dns")
		case servers.count() > 5:
			s.warn(codeManyServers, uses[0].host, "the host name is served by more than 5 servers, and each needs its own certificate; "+
				"the default certificate authority issues at most 5 certificates a week for the same names", "")
		}
	}
}

// samePrefix reports two routes of one host name that have the same path
// prefix, or that both have none.
func (s *semantics) samePrefix(uses []hostUse) {
	taken := map[string]*serviceView{}
	for _, use := range uses {
		prefixes := use.read.paths
		if len(prefixes) == 0 {
			prefixes = []string{""}
		}
		for _, prefix := range prefixes {
			if owner, found := taken[prefix]; found {
				what := "the same path prefix"
				if prefix == "" {
					what = "no path prefix"
				}
				s.fault(codeNameDuplicate, use.host, "a route of the service "+owner.name+" and a route of the service "+use.svc.name+
					" have this host name and "+what+"; a request has one route")
				break
			}
		}
		for _, prefix := range prefixes {
			if _, found := taken[prefix]; !found {
				taken[prefix] = use.svc
			}
		}
	}
}

// hostSettings reports a setting of a host name that several of its routes
// set to different values, and a host name with client certificates that
// is also served over HTTP.
func (s *semantics) hostSettings(uses []hostUse) {
	for _, key := range []string{"tls", "redirect_to_https", "client_certificates", "access_log"} {
		var first value
		set := false
		for _, use := range uses {
			setting, found := use.read.v.child(key)
			switch {
			case !found:
			case !set:
				first, set = setting, true
			case hostSetting(key, first) != hostSetting(key, setting):
				s.fault(codeKeyConflict, setting, key+" is a setting of the host name"+quoted(use.host)+
					", and another route of the host name sets it to another value on line "+strconv.Itoa(first.node.Pos.Line))
			}
		}
	}
	var plain, certificates, host value
	for _, use := range uses {
		if redirect, found := use.read.v.child("redirect_to_https"); found && use.read.v.wordAt("redirect_to_https") == wordFalse {
			plain, host = redirect, use.host
		}
		if required, found := use.read.v.child("client_certificates"); found {
			certificates = required
		}
	}
	if plain.node != nil && certificates.node != nil {
		s.fault(codeKeyConflict, plain, "the host name"+quoted(host)+" requires client certificates by the key client_certificates on line "+
			strconv.Itoa(certificates.node.Pos.Line)+", and redirect_to_https: false would serve its routes over HTTP without one")
	}
}

// hostSetting returns a text that two values of a setting of a host name
// share exactly when they mean the same.
func hostSetting(key string, setting value) string {
	text, isScalar := setting.word()
	switch {
	case key == "tls" && isScalar && text == wordFalse:
		return "s" + tlsOff
	case key == "tls" && setting.isMap() && setting.written() == 1 && setting.has("mode"):
		return "s" + setting.wordAt("mode")
	case key == "access_log" && setting.isMap() && setting.written() == 1 && setting.has("enabled"):
		return "s" + setting.wordAt("enabled")
	}
	return dumpNode(setting.node)
}

// tasks checks the named tasks (TSK-001, CFG-028).
func (s *semantics) tasks() {
	tasks, _ := s.top.child(keyTasks)
	for _, task := range tasks.children() {
		name := task.name()
		switch {
		case name == reservedAll:
			s.faultKey(codeNameReserved, task, "the name all is reserved")
		case s.byName[name] != nil:
			s.faultKey(codeNameDuplicate, task, "the task "+name+" has the name of a service")
		}
		if !task.isMap() {
			continue
		}
		s.require(task, keyCommand)
		s.shellSyntax(task, keyCommand, "entrypoint")
		environment, _ := task.child(keyEnvironment)
		s.variables(environment)
		s.storage(task, nil)
		base, found := s.require(task, keyService)
		if !found {
			continue
		}
		text, _ := base.word()
		svc := s.byName[text]
		switch {
		case svc == nil:
			s.fault(codeReference, base, "the task "+name+" is based on "+the("service", base)+", which is not defined")
			continue
		case !svc.enabled:
			s.fault(codeReferenceDisabled, base, "the task "+name+" is based on the service "+svc.name+", which is disabled in the environment "+s.environment)
			continue
		}
		if server, has := task.child("server"); has && svc.placed != nil {
			if on, _ := server.word(); !s.runsOn(svc, on) {
				s.fault(codeReference, server, "the task "+name+" names "+the("server", server)+", on which its base service "+svc.name+" does not run")
			}
		}
	}
}

// hookEntry is one hook entry with the place where it stands.
type hookEntry struct {
	v value
	// point is the hook point, or an empty string for an entry of
	// pre_update.
	point string
}

// hooks checks the hook entries and the entries before an update
// (HKS-002, HKS-006, HKS-008, HKS-010, DAT-015).
func (s *semantics) hooks() {
	var entries []hookEntry
	hooks, _ := s.top.child(keyHooks)
	for _, point := range hooks.children() {
		for _, entry := range point.elements() {
			entries = append(entries, hookEntry{v: entry, point: point.name()})
		}
	}
	for _, svc := range s.services {
		before, _ := svc.v.child("pre_update")
		for _, entry := range before.elements() {
			entries = append(entries, hookEntry{v: entry})
		}
	}
	names := map[string]bool{}
	for _, entry := range entries {
		v := entry.v
		if !v.isMap() {
			continue
		}
		s.require(v, "run")
		if name, found := v.child("name"); found {
			text, _ := name.word()
			switch {
			case slices.Contains(hookPoints(), text):
				s.fault(codeNameReserved, name, "the name of an entry is not the name of a hook point")
			case names[text]:
				s.fault(codeNameDuplicate, name, "two entries have this name; the name of an entry is unique among all hook points and all pre_update lists")
			}
			names[text] = true
		}
		inContainer := s.word(v, "in") == inRelease
		base, hasBase := v.child(keyService)
		passed, hasPassed := v.child("pass_environment")
		switch {
		case v.unusable("in"):
			// Where the entry runs is not known, so no rule goes by it.
			hasPassed = false
		case hasBase && !inContainer:
			s.faultKey(codeKeyNotPermitted, base, "the key is allowed with in: release only")
		case hasBase:
			s.baseOfEntry(base)
		case inContainer && entry.point != "":
			s.onlyApplication(v)
		}
		if hasPassed && inContainer {
			s.faultKey(codeKeyNotPermitted, passed, "the key is allowed with in: local only")
		} else if hasPassed {
			s.passedVariables(passed, "")
		}
		secrets, _ := v.child(keySecrets)
		s.unique(secrets.elements(), "secret")
		for _, name := range secrets.elements() {
			if referred, ok := s.secretName(name); ok && referred.format == formatBinary {
				s.fault(codeKeyConflict, name, "a secret with the format binary cannot be the environment variable of an entry")
			}
		}
	}
}

// baseOfEntry checks the service in whose container an entry with in:
// release runs: an application service that is enabled.
func (s *semantics) baseOfEntry(base value) {
	text, _ := base.word()
	svc := s.byName[text]
	switch {
	case svc == nil:
		s.fault(codeReference, base, the("service", base)+" is not defined")
	case !svc.enabled:
		s.fault(codeReferenceDisabled, base, "the service "+svc.name+" is disabled in the environment "+s.environment)
	case svc.stateful:
		s.fault(codeKeyConflict, base, "an entry runs in a container of an application service, and "+svc.name+" is a stateful service")
	}
}

// onlyApplication reports an entry with in: release and without service in
// a project that does not have exactly one application service.
func (s *semantics) onlyApplication(entry value) {
	var applications []string
	for _, svc := range s.services {
		if svc.enabled && !svc.stateful {
			applications = append(applications, svc.name)
		}
	}
	if len(applications) != 1 {
		s.missing(entry, keyService, "the entry runs in a container of the new release, and the project does not have exactly one application service; name the service")
	}
}

// excludedOptions returns the options that the value of an alias does not
// hold, and the starts of further ones (HKS-025).
func excludedOptions() (options, starts []string) {
	return []string{"--yes", "-y", "--accept-new", "--fingerprint", "--replace", "--hooks"}, []string{"--allow-", "--skip-"}
}

// aliases checks the values of the command aliases (HKS-025, HKS-026): the
// division into words, and the options that only a person types. That the
// first word is a command belongs to the command line, which knows the
// commands.
func (s *semantics) aliases() {
	aliases, _ := s.top.child(keyAliases)
	options, starts := excludedOptions()
	for _, alias := range aliases.children() {
		text, ok := alias.word()
		if !ok {
			continue
		}
		words, balanced := splitWords(text)
		if !balanced {
			s.fault(codeValueInvalid, alias, "the value of the alias "+alias.name()+" has a quote that is not closed")
			continue
		}
		for _, word := range words {
			if word == "--" {
				break
			}
			option, _, _ := strings.Cut(word, "=")
			excluded := slices.Contains(options, option) || slices.ContainsFunc(starts, func(start string) bool { return strings.HasPrefix(option, start) })
			if excluded {
				s.fault(codeValueInvalid, alias, "the value of the alias "+alias.name()+" holds the option "+option+", which has effect only when it is typed on the command line")
			}
		}
	}
}

// splitWords divides the value of an alias into words at spaces and tabs.
// Single and double quotes group characters into one word, and a backslash
// outside single quotes makes the next character literal. It reports false
// for a quote that is not closed.
func splitWords(text string) ([]string, bool) {
	var words []string
	var word strings.Builder
	inWord := false
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote == '\'' && c != '\'':
			word.WriteByte(c)
		case c == '\\' && i+1 < len(text):
			i++
			word.WriteByte(text[i])
			inWord = true
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			word.WriteByte(c)
		case c == '\'' || c == '"':
			quote, inWord = c, true
		case c == ' ' || c == '\t':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, quote == 0
}

// ingress checks the settings of the shared ingress (ING-010, TLS-004,
// TLS-031). A configuration without the key ingress expresses no settings,
// and nothing is checked for it.
func (s *semantics) ingress() {
	ingress, found := s.top.child("ingress")
	if !found || !ingress.isMap() {
		return
	}
	// Only a key that the file sets is refused with publish: false.
	if publish, has := ingress.child("publish"); has && ingress.wordAt("publish") == wordFalse {
		for _, key := range []string{"bind", "http_port", "https_port", "http3"} {
			setting, set := ingress.child(key)
			if set && (key != "http3" || ingress.wordAt("http3") == wordTrue) {
				s.faultKey(codeKeyConflict, setting, "the key has no effect with publish: false on line "+strconv.Itoa(publish.node.Pos.Line)+", which publishes no port of the ingress")
			}
		}
	}
	http, https := s.word(ingress, "http_port"), s.word(ingress, "https_port")
	if http == https {
		at, set := ingress.child("https_port")
		if !set {
			at, _ = ingress.child("http_port")
		}
		s.fault(codeKeyConflict, at, "http_port and https_port are the same port")
	}
	if metrics, has := ingress.child("metrics"); has && metrics.isMap() {
		if number := s.word(metrics, keyPort); number == http || number == https {
			at, set := metrics.child(keyPort)
			if !set {
				at = metrics
			}
			s.fault(codeKeyConflict, at, "the port of the metrics is the HTTP or the HTTPS port of the ingress")
		}
	}
	if acme, has := ingress.child("acme"); has && acme.isMap() {
		if root, set := acme.child("ca_root"); set && !acme.has("ca") {
			s.faultKey(codeKeyNotPermitted, root, "the key is allowed together with ingress.acme.ca only")
		}
		if dns, set := acme.child("dns"); set && dns.isMap() {
			s.require(dns, "provider")
			arguments, _ := dns.child("arguments")
			options, _ := dns.child("options")
			for _, setting := range append(arguments.elements(), options.children()...) {
				s.secretReference(setting)
			}
		}
	}
}

// binding is a port that is published on a server.
type binding struct {
	v         value
	what      string
	protocol  string
	port      string
	addresses []netip.Addr
	servers   serverSet
}

// addressesOf returns the addresses of an exposure: those of public and
// loopback, or the listed ones.
func addressesOf(exposure value) []netip.Addr {
	text, isWord := exposure.word()
	switch {
	case isWord && text == "public":
		return []netip.Addr{netip.IPv4Unspecified(), netip.IPv6Unspecified()}
	case isWord && text == "loopback":
		return []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, 1}), netip.IPv6Loopback()}
	}
	var addresses []netip.Addr
	for _, address := range exposure.elements() {
		literal, _ := address.word()
		if parsed, err := netip.ParseAddr(literal); err == nil {
			addresses = append(addresses, parsed)
		}
	}
	return addresses
}

// collisions checks the published ports of the project (NET-019): no two
// mappings, and no mapping and the ingress, publish the same port of the
// same protocol on a common server and a common address.
func (s *semantics) collisions() {
	var bindings []binding
	routedOn := newServerSet(len(s.servers))
	for _, svc := range s.services {
		if !svc.enabled {
			continue
		}
		if svc.routed() {
			routedOn.join(svc.placed)
		}
		publish, _ := svc.v.child("publish")
		for _, mapping := range publish.elements() {
			number := mapping.wordAt("published")
			exposure, _ := mapping.child("exposure")
			if number == "" || exposure.node == nil {
				continue
			}
			bindings = append(bindings, binding{
				v: mapping, what: "a mapping of the service " + svc.name, protocol: s.word(mapping, "protocol"), port: number,
				addresses: addressesOf(exposure), servers: svc.placed,
			})
		}
	}
	// The ports of the ingress are compared where the configuration states
	// them: with the key ingress, each unset key with its default.
	if ingress, found := s.top.child("ingress"); found && ingress.isMap() {
		servers := routedOn
		own := func(protocol, port string, addresses []netip.Addr) binding {
			return binding{v: ingress, what: theIngress, protocol: protocol, port: port, addresses: addresses, servers: servers}
		}
		if s.flag(ingress, "publish") {
			addresses := addressesOf(s.at(ingress, "bind"))
			https := s.word(ingress, "https_port")
			bindings = append(bindings, own("tcp", s.word(ingress, "http_port"), addresses), own("tcp", https, addresses))
			if s.flag(ingress, "http3") {
				bindings = append(bindings, own("udp", https, addresses))
			}
		}
		if metrics, has := ingress.child("metrics"); has && s.flag(metrics, "enabled") {
			bindings = append(bindings, own("tcp", s.word(metrics, keyPort), addressesOf(s.at(metrics, "bind"))))
		}
	}
	// Only bindings of the same port and protocol are compared, and they
	// collide when they share an address and a server.
	groups := map[string][]binding{}
	for _, later := range bindings {
		port := later.protocol + " " + later.port
		for _, earlier := range groups[port] {
			if earlier.what == theIngress && later.what == theIngress {
				continue
			}
			if !overlap(earlier.addresses, later.addresses) || !earlier.servers.meets(later.servers) {
				continue
			}
			at, other := later, earlier
			if at.what == theIngress {
				at, other = earlier, later
			}
			s.fault(codeKeyConflict, at.v, "the mapping publishes its port on a server and an address on which "+other.what+" publishes the same port of the same protocol")
			break
		}
		groups[port] = append(groups[port], later)
	}
}

// overlap reports whether two lists of addresses share an address: the
// same address in both, or every address of a family, 0.0.0.0 or ::, in
// one and an address of that family in the other.
func overlap(a, b []netip.Addr) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y || (x.Is4() == y.Is4() && (x.IsUnspecified() || y.IsUnspecified())) {
				return true
			}
		}
	}
	return false
}

// theIngress names the shared ingress as what publishes a port.
const theIngress = "the ingress"
