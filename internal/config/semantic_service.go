package config

import (
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/duration"
)

// The rules of this file concern one service: its placement, its image,
// its routes, its readiness check, its replacement and its safety
// settings. The storage of a service is in semantic_storage.go, and the
// rules between services in semantic_project.go and semantic_between.go.

// The TLS modes of a route.
const (
	tlsAuto  = "auto"
	tlsFiles = "files"
	tlsOff   = "off"
)

// ingressRoute is a route of a service as the rules see it.
type ingressRoute struct {
	v     value
	hosts []value
	// paths holds the path prefixes in lower case. It is empty for a route
	// that receives every path.
	paths []string
	// mode is the TLS mode of the route: auto unless the route sets one.
	mode string
}

// loadServices notes the services with their placement, their routes and
// their mounts, for the rules of each service and between services.
func (s *semantics) loadServices() {
	services, usable := s.top.child(keyServices)
	definitions := services.children()
	switch {
	case !s.top.has(keyServices):
		s.missing(s.top, keyServices, "the required key is missing: a configuration needs at least one service")
	case usable && len(services.node.Entries) == 0:
		s.fault(codeKeyMissing, services, "the configuration holds no service; it needs at least one")
	}
	for _, definition := range definitions {
		svc := &serviceView{
			name:     definition.name(),
			v:        definition,
			enabled:  s.flag(definition, "enabled"),
			stateful: s.flag(definition, "stateful"),
		}
		routes, _ := definition.child("routes")
		for _, r := range routes.elements() {
			if r.isMap() {
				svc.routes = append(svc.routes, routeOfService(r))
			}
		}
		svc.mounts = mountsOf(s.defaults, definition)
		s.services = append(s.services, svc)
		s.byName[svc.name] = svc
	}
	for _, svc := range s.services {
		s.placement(svc)
	}
}

// routeOfService reads one route. A route that does not set its TLS mode
// is read with the mode auto, also where another route of one of its host
// names sets the mode for the host name: the rules of one route go by what
// the route itself states.
func routeOfService(r value) ingressRoute {
	read := ingressRoute{v: r, mode: tlsAuto}
	hosts, _ := r.child("hosts")
	read.hosts = hosts.words()
	paths, _ := r.child("paths")
	for _, prefix := range paths.words() {
		text, _ := prefix.word()
		read.paths = append(read.paths, strings.ToLower(text))
	}
	if tls, found := r.child("tls"); found {
		read.mode = modeOf(tls)
	} else if r.has("tls") {
		// The mode is not valid, so no rule goes by it.
		read.mode = ""
	}
	return read
}

// modeOf returns the TLS mode that the key tls of a route states: its
// mode as a string, off for false, or the key mode of its map.
func modeOf(tls value) string {
	switch text, isScalar := tls.word(); {
	case isScalar && text == wordFalse:
		return tlsOff
	case isScalar:
		return text
	}
	return tls.wordAt("mode")
}

// placement resolves the servers of a service (SVC-009, SVC-010, DAT-002).
// A service that is disabled in the environment is not checked for its
// placement.
func (s *semantics) placement(svc *serviceView) {
	servers, usable := svc.v.child(keyServers)
	at := svc.v
	set := newServerSet(len(s.servers))
	known := true
	switch {
	case svc.v.has(keyServers) && !usable:
		known = false
	case usable:
		at = servers
		// An entry that is no name was reported, and without it the
		// placement is not known.
		known = len(servers.elements()) == len(servers.node.Items)
		for _, item := range servers.elements() {
			name, ok := item.word()
			if !ok {
				continue
			}
			if !s.isServerOrGroup(name) {
				known = false
				if svc.enabled {
					s.fault(codeReference, item, "the service "+svc.name+" names "+the("entry", item)+
						", which is neither a server nor a group of the inventory of the environment "+s.environment)
				}
				continue
			}
			set.join(s.expand(name))
		}
	case len(s.servers) == 1:
		set.add(0)
	case len(s.servers) > 1:
		known = false
		if svc.enabled && svc.v.isMap() {
			message := "the service " + svc.name + " does not say where it runs, and the inventory has more than one server"
			if svc.stateful {
				message += "; a stateful service runs on exactly one server"
			}
			s.missing(svc.v, keyServers, message)
		}
	}
	if known {
		svc.placed = set
	}
	switch {
	case !svc.enabled:
	case usable && set.count() == 0 && len(s.servers) > 0 && len(servers.elements()) == len(servers.node.Items):
		s.fault(codeNoServer, at, "the service "+svc.name+" runs on no server in the environment "+s.environment)
	case svc.stateful && svc.placed.count() > 1:
		s.fault(codeKeyConflict, at, "the stateful service "+svc.name+" runs on exactly one server; its placement resolves to "+s.named(svc.placed))
	}
}

// serviceRules checks the rules of one service.
func (s *semantics) serviceRules(svc *serviceView) {
	v := svc.v
	if svc.name == reservedAll {
		s.faultKey(codeNameReserved, v, "the name all is reserved")
	}
	if !v.isMap() {
		return
	}
	s.imageOf(svc)
	s.shellSyntax(v, keyCommand, "entrypoint")
	environment, _ := v.child(keyEnvironment)
	s.variables(environment)
	s.serverEnvironment(svc)
	labels, _ := v.child("labels")
	for _, label := range labels.children() {
		if isReservedLabel(label.name()) {
			s.faultKey(codeNameReserved, label, "the namespace "+reservedLabel+" is reserved for the labels that starshift sets")
		}
	}
	s.routes(svc)
	s.health(svc)
	s.replacement(svc)
	s.logging(v)
	s.exceptions(svc)
	s.storage(v, svc)
	s.published(v)
	s.network(svc)
}

// imageOf checks the image of a service against its key build (IMG-005,
// IMG-006).
func (s *semantics) imageOf(svc *serviceView) {
	image, _ := svc.v.child(keyImage)
	build, _ := svc.v.child(keyBuild)
	hasImage, hasBuild := svc.v.has(keyImage), svc.v.has(keyBuild)
	text, isScalar := image.word()
	if parts, ok := parseImage(text); isScalar && ok {
		switch {
		case !hasBuild && !parts.tag && !parts.digest:
			s.fault(codeValueInvalid, image, "the reference of an external image needs a tag or a digest; no tag is implied")
		case hasBuild && (parts.tag || parts.digest || parts.upper):
			s.fault(codeValueInvalid, image, "the image of a service with the key build is a repository in lower case, without a tag and without a digest")
		}
	}
	if !hasBuild {
		return
	}
	s.build(build)
	if never, _ := build.word(); never != wordFalse {
		return
	}
	if !hasImage {
		s.missing(svc.v, keyImage, "the key is required with build: false")
	}
	if registryOf(s.repositoryOf(svc.v)) == "" && s.registryKnown() && !svc.v.unusable(keyImage) {
		s.fault(codeKeyConflict, build, "the image of the service "+svc.name+" is never built and has no registry; set registry.server, or name the registry in image")
	}
}

// shellSyntax checks a command that is written as a string (SVC-004). One
// that cannot be split into arguments is an error: it holds no argument,
// or a quote in it is never closed. One that holds an operator of a shell
// outside quotes is a warning: no shell interprets it.
func (s *semantics) shellSyntax(holder value, keys ...string) {
	for _, key := range keys {
		command, found := holder.child(key)
		text, isString := command.word()
		if !found || !isString {
			continue
		}
		if problem := unsplittable(text); problem != "" {
			hint := "write the command as a list, one argument per element"
			if key == "entrypoint" {
				hint += "; the empty list [] removes the entry point of the image"
			}
			s.report.fault(codeValueInvalid, command, "the value "+problem+": a command that is written as a string is split into arguments at white space, and quotes keep white space inside one argument", hint)
			continue
		}
		if operator := shellOperator(text); operator != "" {
			s.warn(codeShellSyntax, command, "the value holds "+operator+" outside quotes, and no shell interprets it: the value is split into arguments at white space",
				"write the command as a list, or start a shell in it")
		}
	}
}

// unsplittable returns why a command that is written as a string cannot be
// split into arguments, or an empty string. The rules are those by which
// the definition of a container splits the string: white space separates
// arguments, between single quotes every character stands for itself, and
// a backslash outside single quotes makes the character after it stand
// for itself.
func unsplittable(text string) string {
	var quote byte
	arguments := false
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else if c == '\\' && quote == '"' {
				i++
			}
		case c == '\'' || c == '"':
			quote, arguments = c, true
		case c == '\\':
			arguments = true
			i++
		case c != ' ' && c != '\t' && c != '\n' && c != '\r':
			arguments = true
		}
	}
	switch {
	case quote != 0:
		return "holds the quote " + string(quote) + ", which is never closed"
	case !arguments:
		return "holds no argument"
	}
	return ""
}

// shellOperator returns the first operator of a shell that a command
// string holds outside single quotes, double quotes and after no
// backslash, or an empty string.
func shellOperator(text string) string {
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else if c == '\\' && quote == '"' {
				i++
			}
		case c == '\\':
			i++
		case c == '\'' || c == '"':
			quote = c
		case c == '$' && i+1 < len(text) && text[i+1] == '(':
			return "$("
		case strings.IndexByte("|&;<>`", c) >= 0:
			return string(c)
		}
	}
	return ""
}

// variables checks a map of environment variables (SVC-005, SVC-007,
// SCT-016): no name begins with STARSHIFT_, and a secret reference names a
// defined secret whose value can be an environment variable.
func (s *semantics) variables(environment value) {
	for _, variable := range environment.children() {
		if strings.HasPrefix(variable.name(), reservedVariable) {
			s.faultKey(codeNameReserved, variable, "the prefix "+reservedVariable+" is reserved for the variables that starshift sets")
		}
		if referred, ok := s.secretReference(variable); ok && referred.format == formatBinary {
			s.fault(codeKeyConflict, variable, "a secret with the format binary cannot be an environment variable; deliver it as a file with the key secrets")
		}
	}
}

// serverEnvironment checks the environment variables per server of a
// service (SVC-006).
func (s *semantics) serverEnvironment(svc *serviceView) {
	perServer, _ := svc.v.child("server_environment")
	// setting is a variable that the entry of a group sets.
	type setting struct {
		group   string
		servers serverSet
		text    string
	}
	set := map[string][]setting{}
	for _, entry := range perServer.children() {
		name := entry.name()
		if !s.isServerOrGroup(name) {
			s.faultKey(codeReference, entry, "the key is neither a server nor a group of the inventory of the environment "+s.environment)
			continue
		}
		s.variables(entry)
		servers := s.expand(name)
		if svc.enabled && svc.placed != nil && !servers.meets(svc.placed) {
			s.report.add(SeverityWarning, codeNoEffect, entry, "the entry applies to no server on which the service "+svc.name+" runs", "")
		}
		if s.isServer(name) {
			continue
		}
		// Two groups that share a server set a variable to one value.
		for _, variable := range entry.children() {
			text := identityOf(variable)
			for _, earlier := range set[variable.name()] {
				if earlier.text == text || !earlier.servers.meets(servers) {
					continue
				}
				common := ""
				for place := range earlier.servers.all() {
					if servers.has(place) {
						common = s.servers[place]
						break
					}
				}
				s.fault(codeKeyConflict, variable, "the groups "+earlier.group+" and "+name+" set the variable "+variable.name()+
					" to different values for the server "+common)
				break
			}
			set[variable.name()] = append(set[variable.name()], setting{group: name, servers: servers, text: text})
		}
	}
}

// identityOf returns a text that two values share exactly when they are
// equal: the kinds, keys and texts of a value.
func identityOf(v value) string {
	return dumpNode(v.node)
}

// dumpNode writes what the file holds of a node, for a comparison: an
// entry that the file does not hold is left out.
func dumpNode(n *Node) string {
	switch n.Kind {
	case KindMap:
		parts := make([]string, 0, len(n.Entries))
		for _, e := range n.Entries {
			if !e.supplied() {
				parts = append(parts, e.Key+"\x01"+dumpNode(e.Value))
			}
		}
		slices.Sort(parts)
		return "{" + strings.Join(parts, "\x02") + "}"
	case KindList:
		parts := make([]string, 0, len(n.Items))
		for _, item := range n.Items {
			parts = append(parts, dumpNode(item))
		}
		return "[" + strings.Join(parts, "\x02") + "]"
	case KindScalar:
	}
	return "s" + n.Text
}

// routes checks the routes of a service (SVC-008, ING-020, ING-021, TLS-001,
// TLS-003, TLS-014, TLS-019, TLS-022). The rules between routes are in
// hostNames.
func (s *semantics) routes(svc *serviceView) {
	for _, read := range svc.routes {
		r := read.v
		s.require(r, "hosts")
		if strip, found := r.child("strip_prefix"); found && r.wordAt("strip_prefix") == wordTrue && !r.has("paths") {
			s.fault(codeKeyConflict, strip, "strip_prefix is true only together with paths")
		}
		if tls, found := r.child("tls"); found && tls.isMap() {
			s.require(tls, "mode")
			for _, key := range []string{"certificate", "key"} {
				reference, has := tls.child(key)
				switch {
				case read.mode == tlsFiles && !tls.has(key):
					s.missing(tls, key, "the key is required with the mode files")
				case read.mode != tlsFiles && read.mode != "" && has:
					s.faultKey(codeKeyNotPermitted, reference, "the key is allowed with the mode files only")
				}
				s.secretReference(reference)
			}
		}
		for _, host := range read.hosts {
			text, _ := host.word()
			switch {
			case isAddress(text) && read.mode != tlsOff && read.mode != "":
				s.fault(codeValueInvalid, host, `an IP address is served over HTTP only; the route needs tls: "off"`)
			case read.mode == tlsAuto && isLocalName(text):
				s.fault(codeValueInvalid, host, "no certificate authority issues a certificate for this host name, and the TLS mode of the route is auto; "+
					`the choices are the modes internal, files and "off"`)
			}
		}
		if redirect, found := r.child("redirect_to_https"); found && read.mode == tlsOff {
			s.faultKey(codeKeyNotPermitted, redirect, `the route has tls: "off", so there is nothing to redirect to`)
		}
		if certificates, found := r.child("client_certificates"); found {
			if read.mode == tlsOff {
				s.faultKey(codeKeyNotPermitted, certificates, `client certificates need TLS, and the route has tls: "off"`)
			}
			if certificates.isMap() {
				s.require(certificates, "ca")
			}
		}
		users, _ := r.child("basic_auth")
		var names []value
		for _, user := range users.elements() {
			if !user.isMap() {
				continue
			}
			if name, ok := s.require(user, "user"); ok {
				names = append(names, name)
			}
			if hash, ok := s.require(user, "password_hash"); ok {
				s.secretReference(hash)
			}
		}
		s.unique(names, "user")
	}
	if len(svc.routes) > 0 && !svc.v.has(keyPort) {
		s.missing(svc.v, keyPort, "the service "+svc.name+" has a route and states no port; a port of a route does not replace the port of the service, which the HTTP probe uses")
	}
}

// dnsValidation reports whether the configuration declares DNS
// validation for the certificates of tls: auto (TLS-008).
func (s *semantics) dnsValidation() bool {
	ingress, _ := s.top.child("ingress")
	acme, _ := ingress.child("acme")
	return acme.has("dns")
}

// isLocalName reports whether a host name is one for which no public
// certificate authority issues a certificate.
func isLocalName(host string) bool {
	host = strings.ToLower(host)
	if host == "localhost" {
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// health checks the readiness check of a service (SVC-015 to SVC-019).
func (s *semantics) health(svc *serviceView) {
	health, found := svc.v.child("health")
	if !found || !health.isMap() {
		return
	}
	routed, hasCommand := svc.routed(), health.has(keyCommand)
	for _, key := range []string{keyPath, keyPort, "method", "headers", "status", "passes"} {
		if c, has := health.child(key); has && !routed {
			s.faultKey(codeKeyNotPermitted, c, "the key belongs to the HTTP probe, which only a service with a route has")
		}
	}
	stable, hasStable := health.child("stable_period")
	if hasStable && (routed || hasCommand) {
		s.faultKey(codeKeyNotPermitted, stable, "the key is valid only for a service without a route and without health.command")
	}
	// The interval and the timeout belong to the HTTP probe of a service
	// with a route, and otherwise to the check that Docker runs.
	low, intervalHigh, what := time.Second, 10*time.Minute, "the check of a service without a route"
	if routed {
		low, intervalHigh, what = 100*time.Millisecond, time.Minute, "the HTTP probe of a service with a route"
	}
	for key, high := range map[string]time.Duration{"interval": intervalHigh, keyTimeout: time.Minute} {
		if d, ok := health.period(key); ok && (d < low || d > high) {
			c, _ := health.child(key)
			s.fault(codeValueInvalid, c, subject(c, "duration")+" is outside the range for "+what+"; accepted is "+
				duration.Format(low)+" to "+duration.Format(high))
		}
	}
	if disable, has := health.child("disable"); has && health.wordAt("disable") == wordTrue && hasCommand {
		s.fault(codeKeyConflict, disable, "disable turns the health check of the image off and is not valid together with health.command")
	}
	if period, ok := health.period("stable_period"); ok && period >= s.readinessTimeout(svc) {
		s.fault(codeValueInvalid, stable, subject(stable, "duration")+" is not shorter than the readiness timeout of the service")
	}
}

// readinessTimeout returns the readiness timeout of a service in the
// effective configuration: its own, or that of the project.
func (s *semantics) readinessTimeout(svc *serviceView) time.Duration {
	// The value is one that the file holds and that is valid, or a
	// default of the table, so it is a duration.
	timeout, _ := duration.Parse(s.word(s.defaults.below(svc.v, "health"), "readiness_timeout"))
	return timeout
}

// replacement checks how a service is replaced and stopped (SVC-023,
// SVC-024, SVC-026, ING-032, DAT-001, DAT-015, DAT-026, SVC-045).
func (s *semantics) replacement(svc *serviceView) {
	v := svc.v
	if mode, found := v.child("replacement"); found {
		publish, _ := v.child("publish")
		switch {
		case svc.stateful:
			s.faultKey(codeKeyNotPermitted, mode, "a stateful service is always replaced stop-first, and only by an explicit update")
		case v.wordAt("replacement") != "overlap":
		case len(publish.elements()) > 0:
			published, _ := publish.elements()[0].child("published")
			s.fault(codeKeyConflict, mode, "the service "+svc.name+" publishes the port"+quoted(published)+
				", which one container at a time can bind; it cannot be replaced with overlap")
		case slices.ContainsFunc(svc.mounts, func(m mount) bool { return m.writable && !m.shared }):
			s.fault(codeKeyConflict, mode, "the service mounts storage for writing that is not shared between containers; it cannot be replaced with overlap")
		}
	}
	if timeout, ok := v.period("stop_timeout"); ok && timeout > 5*time.Minute {
		c, _ := v.child("stop_timeout")
		s.warn(codeLongStop, c, "a deployment may wait this long for the service on each server before the container is ended forcibly", "")
	}
	refused := []struct {
		key     string
		when    bool
		problem string
	}{
		{"drain_timeout", !svc.routed(), "the key is valid only on a service with a route"},
		{"pre_update", !svc.stateful, "the key is allowed only on a stateful service"},
		{"assets", svc.stateful, "a stateful service has no asset folder"},
	}
	for _, r := range refused {
		if c, found := v.child(r.key); found && r.when {
			s.faultKey(codeKeyNotPermitted, c, r.problem)
		}
	}
}

// logging checks the options of the logging driver of a service
// (SVC-035).
func (s *semantics) logging(v value) {
	logging, found := v.child("logging")
	if !found || !logging.isMap() || logging.unusable("driver") {
		return
	}
	driver := s.word(logging, "driver")
	allowed := map[string][]string{
		"local":          {"max-size", "max-file", "compress"},
		"json-file":      {"max-size", "max-file", "compress"},
		"journald":       {"tag"},
		"engine-default": {},
	}[driver]
	options, hasOptions := logging.child("options")
	for _, option := range options.children() {
		if !slices.Contains(allowed, option.name()) {
			s.faultKey(codeKeyNotPermitted, option, "the logging driver "+driver+" has no such option")
		}
	}
	if driver == "json-file" && !options.has("max-size") {
		holder := logging
		if hasOptions {
			holder = options
		}
		s.fault(codeKeyMissing, holder, "the logging driver json-file needs the option max-size, so that the size of the log is bounded")
	}
}

// The mounts of the socket of the Docker Engine.
func dockerSockets() []string {
	return []string{"/var/run/docker.sock", "/run/docker.sock"}
}

// exceptions checks the blocked settings of a service against its named
// exceptions (SVC-042).
func (s *semantics) exceptions(svc *serviceView) {
	v := svc.v
	exceptions, _ := v.child("exceptions")
	declared := map[string]value{}
	for _, exception := range exceptions.elements() {
		if text, ok := exception.word(); ok {
			declared[text] = exception
		}
	}
	s.unique(exceptions.elements(), "exception")
	uses := map[string]bool{}
	blocked := func(setting value, exception, gives string) {
		uses[exception] = true
		if _, permitted := declared[exception]; !permitted {
			s.fault(codeKeyConflict, setting, "the service "+svc.name+" sets a blocked setting without the exception "+exception+": "+gives+
				"; declare the exception in the list exceptions of the service")
		}
	}
	if privileged, found := v.child("privileged"); found && v.wordAt("privileged") == wordTrue {
		blocked(privileged, "privileged", "privileged mode gives the container every capability and the devices of the server")
	}
	if pid, found := v.child("pid"); found && v.wordAt("pid") == "host" {
		blocked(pid, "host_pid", "the process namespace of the server lets the container see and signal every process")
	}
	for _, m := range svc.mounts {
		if m.bind && slices.Contains(dockerSockets(), m.source) {
			blocked(m.v, "docker_socket", "the socket of the Docker Engine gives the container control of the server")
		}
	}
	for _, name := range []string{"privileged", "host_pid", "docker_socket"} {
		if exception, has := declared[name]; has && !uses[name] {
			s.warn(codeExceptionUnset, exception, "the exception permits nothing that the service sets", "remove the exception")
		}
	}
}

// published checks the published ports of a service (NET-017, NET-018).
func (s *semantics) published(v value) {
	publish, _ := v.child("publish")
	for _, mapping := range publish.elements() {
		if !mapping.isMap() {
			continue
		}
		s.require(mapping, "published")
		if exposure, ok := mapping.child("exposure"); ok {
			s.unique(exposure.elements(), "address")
		} else if !mapping.has("exposure") {
			s.missing(mapping, "exposure", "the key is required: public for every address of the server, loopback, or a list of addresses")
		}
	}
}

// network checks the aliases and the external networks of a service
// (NET-023, NET-024).
func (s *semantics) network(svc *serviceView) {
	network, _ := svc.v.child("network")
	aliases, _ := network.child("aliases")
	for _, alias := range aliases.elements() {
		if text, ok := alias.word(); ok && s.byName[text] != nil {
			s.fault(codeNameDuplicate, alias, the("alias", alias)+" is the name of a service of the project")
		}
	}
	s.unique(aliases.elements(), "alias")
	external, _ := network.child("external")
	own := s.project + "-" + s.environment + "-"
	for _, name := range external.elements() {
		if text, ok := name.word(); ok && (text == own+"default" || text == own+"ingress") {
			s.fault(codeNameReserved, name, "the network belongs to this project and environment; a service is attached to it without a setting")
		}
	}
	if len(external.elements()) > 0 && len(own+svc.name) > maxLabel {
		s.fault(codeKeyConflict, external, "the alias "+own+svc.name+" of the service on an external network is longer than 63 characters and would not be resolved")
	}
}
