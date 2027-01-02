package config

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/route"
)

// The rules of this file concern what a project has once: the secret
// sources, the inventory, the registries and the build settings.

// secretSources checks the definitions of the secrets (SCT-001, SCT-005)
// and notes each for the references to it.
func (s *semantics) secretSources() {
	secrets, _ := s.top.child(keySecrets)
	for _, definition := range secrets.children() {
		name := definition.name()
		if strings.HasPrefix(name, reservedVariable) {
			s.faultKey(codeNameReserved, definition, "the name of a secret does not begin with "+reservedVariable)
		}
		if !definition.isMap() {
			continue
		}
		var sources []string
		for _, source := range []string{keyCommand, keyEnvironment, "file"} {
			if definition.has(source) {
				sources = append(sources, source)
			}
		}
		switch len(sources) {
		case 0:
			s.fault(codeKeyMissing, definition, "the secret names no source; required is exactly one of command, environment and file")
		case 1:
		default:
			s.fault(codeKeyConflict, definition, "the secret names more than one source: "+list(sources)+"; required is exactly one")
		}
		// A format that is not valid is no format, and no rule goes by it.
		format := ""
		if !definition.unusable("format") {
			format = s.word(definition, "format")
		}
		hasCommand, hasVariable := definition.has(keyCommand), definition.has(keyEnvironment)
		if c, found := definition.child("format"); found && format == formatBinary && hasVariable {
			s.fault(codeKeyConflict, c, "the format binary is not allowed with the source environment")
		}
		field, hasField := definition.child("field")
		switch {
		case format == "json" && !definition.has("field"):
			s.missing(definition, "field", "the key is required with the format json")
		case format != "json" && format != "" && hasField:
			s.faultKey(codeKeyNotPermitted, field, "the key is allowed with the format json only")
		}
		for _, key := range []string{keyTimeout, "pass_environment"} {
			if c, found := definition.child(key); found && !hasCommand {
				s.faultKey(codeKeyNotPermitted, c, "the key applies to the source command only")
			}
		}
		s.secrets[name] = secret{v: definition, format: format, variable: definition.wordAt(keyEnvironment)}
	}
	for name, defined := range s.secrets {
		if defined.variable != "" {
			s.sources = append(s.sources, [2]string{defined.variable, name})
		}
	}
	slices.SortFunc(s.sources, func(a, b [2]string) int { return strings.Compare(a[0]+"\x00"+a[1], b[0]+"\x00"+b[1]) })
	for _, definition := range secrets.children() {
		if passed, found := definition.child("pass_environment"); found {
			s.passedVariables(passed, definition.name())
		}
	}
}

// passedVariables checks the variables that a declared command receives
// (SCT-005, HKS-006): none begins with STARSHIFT_, and none is the source
// of a defined secret, which a command receives only as a secret. own is
// the secret whose command it is, or an empty string for a hook entry.
func (s *semantics) passedVariables(passed value, own string) {
	for _, element := range passed.elements() {
		selection, ok := element.word()
		if !ok {
			continue
		}
		if strings.HasPrefix(selection, reservedVariable) {
			s.fault(codeNameReserved, element, "a variable whose name begins with "+reservedVariable+" is not passed on")
		}
		prefix, isPrefix := strings.CutSuffix(selection, "*")
		// The sources are in ascending order, so those that a selection
		// covers stand together.
		first, _ := slices.BinarySearchFunc(s.sources, prefix, func(source [2]string, target string) int {
			return strings.Compare(source[0], target)
		})
		for _, source := range s.sources[first:] {
			variable, name := source[0], source[1]
			if variable != selection && (!isPrefix || !strings.HasPrefix(variable, prefix)) {
				break
			}
			what := "the variable " + variable
			if element.node.unquoted() {
				what = "a variable of the entry"
			}
			message := what + " is the source of the secret " + name + " and is not passed on"
			if own != "" {
				message += " to the command of the secret " + own
			}
			s.fault(codeKeyConflict, element, message+"; a command receives its value only as a secret")
		}
	}
}

// address is where a server is reached, as its entry states it.
type address struct {
	server value
	host   string
	port   string
	// jumps holds the jump servers in route order.
	jumps []route.Hop
}

// inventory checks the servers (HST-001 to HST-004, HST-020, IMG-018) and
// notes the servers and groups for the references to them.
func (s *semantics) inventory() {
	servers, usable := s.top.child(keyServers)
	entries := servers.children()
	switch {
	case !s.top.has(keyServers):
		s.missing(s.top, keyServers, "the required key is missing: the inventory holds no server")
	case usable && len(entries) == 0:
		s.fault(codeKeyMissing, servers, "the inventory is empty: a configuration needs at least one server")
	}
	build, _ := s.top.child(keyBuild)
	platforms, _ := build.child("platforms")
	severalPlatforms := len(platforms.elements()) > 1

	var addresses []address
	var memberships []value
	members := map[string][]string{}
	for _, entry := range entries {
		name := entry.name()
		s.order[name] = len(s.servers)
		s.servers = append(s.servers, name)
		if name == reservedAll {
			s.faultKey(codeNameReserved, entry, "the name all is reserved")
		}
		if severalPlatforms && !entry.has("platform") {
			s.fault(codeKeyMissing, entry, "the server "+name+" states no platform, and build.platforms has several entries; set platform on the server")
		}
		at := address{server: entry, port: "22"}
		if host, short := entry.word(); short {
			at.host = host
		} else if entry.isMap() {
			if host, ok := s.require(entry, "host"); ok {
				at.host, _ = host.word()
			}
			if port := entry.wordAt(keyPort); port != "" {
				at.port = port
			}
			if jump, ok := entry.child("jump"); ok {
				at.jumps = hopsOf(jump.words())
			}
			s.identity(entry)
			groups, _ := entry.child("groups")
			seen := map[string]bool{}
			for _, group := range groups.elements() {
				text, ok := group.word()
				if !ok {
					continue
				}
				if seen[text] {
					s.fault(codeNameDuplicate, group, "the server "+name+" lists "+the("group", group)+" twice")
					continue
				}
				seen[text] = true
				if _, named := members[text]; !named {
					s.groupNames = append(s.groupNames, text)
				}
				members[text] = append(members[text], name)
				memberships = append(memberships, group)
			}
		}
		if at.host != "" {
			addresses = append(addresses, at)
		}
	}
	for group, names := range members {
		set := newServerSet(len(s.servers))
		for _, name := range names {
			set.add(s.order[name])
		}
		s.groups[group] = set
	}
	for _, group := range memberships {
		text, _ := group.word()
		switch {
		case text == reservedAll:
			s.fault(codeNameReserved, group, "the name all is reserved")
		case s.isServer(text):
			s.fault(codeNameDuplicate, group, "the name "+text+" is used for a server and for a group")
		}
	}
	s.addresses(addresses)
}

// routeText is where a server is reached, in the form in which two entries
// are compared: the whole route, hop by hop, with the server last.
func routeText(hops []route.Hop) string {
	normalised := make([]string, 0, len(hops))
	for _, hop := range hops {
		normalised = append(normalised, route.Host(hop.Host)+" "+strconv.Itoa(hop.Port))
	}
	return strings.Join(normalised, ",")
}

// addresses checks that no two entries name one server (HST-004), and that no
// two hops with different routes are looked up under one name (HST-024).
// A hop behind jump servers is looked up by its route identifier, and a
// hop that is reached directly on port 22 by its host alone, which can
// have the form of a route identifier.
func (s *semantics) addresses(addresses []address) {
	reached := map[string]value{}
	type hopRoute struct {
		place  string
		server value
	}
	identified := map[string]hopRoute{}
	for _, at := range addresses {
		server := at.server
		port, _ := strconv.Atoi(at.port)
		hops := append(slices.Clone(at.jumps), route.Hop{Host: at.host, Port: port})
		if earlier, taken := reached[routeText(hops)]; taken {
			s.fault(codeNameDuplicate, server, "the servers "+earlier.name()+" and "+server.name()+
				" have the same host, the same port and the same route; an entry names one server")
			continue
		}
		reached[routeText(hops)] = server

		for last := range hops {
			to := hops[:last+1]
			name := route.Identifier(to)
			if last == 0 {
				if to[0].Port != 22 {
					continue
				}
				name = route.Host(to[0].Host)
			}
			earlier, taken := identified[name]
			if !taken {
				identified[name] = hopRoute{place: routeText(to), server: server}
				continue
			}
			if earlier.place != routeText(to) {
				// The identifier holds the hosts, which a variable or a
				// template can have given, so the message leaves it out.
				s.fault(codeNameDuplicate, server, "a hop of the server "+earlier.server.name()+" and a hop of the server "+server.name()+
					" have different routes and the same route identifier, under which their host keys are recorded; name one of the hosts in another way, for example by its address")
				break
			}
		}
	}
}

// identity checks the identity of a server (HST-020): exactly one of a
// key file and a secret, a certificate only together with the secret, and
// a declared secret for the passphrase of the key. A passphrase without a
// key file and without a secret is the fault of an identity that names
// neither.
func (s *semantics) identity(server value) {
	identity, found := server.child("identity")
	if !found || !identity.isMap() {
		return
	}
	hasFile, hasSecret := identity.has("file"), identity.has(keySecret)
	switch {
	case hasFile && hasSecret:
		s.fault(codeKeyConflict, identity, "the identity names a file and a secret; required is exactly one of file and secret")
	case !hasFile && !hasSecret:
		s.fault(codeKeyMissing, identity, "the identity names neither a file nor a secret; required is exactly one of file and secret")
	}
	if key, ok := identity.child(keySecret); ok {
		s.secretName(key)
	}
	if certificate, ok := identity.child("certificate_secret"); ok {
		if !hasSecret {
			s.faultKey(codeKeyNotPermitted, certificate, "the key is allowed together with identity.secret only")
		}
		s.secretName(certificate)
	}
	if passphrase, ok := identity.child("passphrase_secret"); ok {
		s.secretName(passphrase)
	}
}

// hopsOf reads the jump servers of a server for the comparison of
// entries: the host and the port of each, without the account.
func hopsOf(jumps []value) []route.Hop {
	hops := make([]route.Hop, 0, len(jumps))
	for _, jump := range jumps {
		text, _ := jump.word()
		if at := strings.IndexByte(text, '@'); at >= 0 {
			text = text[at+1:]
		}
		host, port := text, "22"
		if end := strings.IndexByte(text, ']'); strings.HasPrefix(text, "[") && end > 0 {
			host = text[1:end]
			if rest := text[end+1:]; strings.HasPrefix(rest, ":") {
				port = rest[1:]
			}
		} else if name, number, hasPort := strings.Cut(text, ":"); hasPort {
			host, port = name, number
		}
		// A port that is no number is the fault of the form of the value.
		number, _ := strconv.Atoi(port)
		hops = append(hops, route.Hop{Host: host, Port: number})
	}
	return hops
}

// registryOf returns the registry address at the start of a repository or
// image reference, or an empty string when it has none.
func registryOf(reference string) string {
	first, _, more := strings.Cut(reference, "/")
	if more && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first
	}
	return ""
}

// normalRegistry returns a registry address for a comparison: in lower
// case, and the addresses of Docker Hub as one.
func normalRegistry(registry string) string {
	registry = strings.ToLower(registry)
	if registry == "index.docker.io" || registry == "registry-1.docker.io" {
		return dockerHub
	}
	return registry
}

// dockerHub is the registry address of Docker Hub.
const dockerHub = "docker.io"

// normalRepository returns a repository for a comparison, by the rules of
// Docker for a reference: without tag and digest, in lower case, with the
// registry address and with the default path of Docker Hub.
func normalRepository(reference string) string {
	if at := strings.IndexByte(reference, '@'); at >= 0 {
		reference = reference[:at]
	}
	if colon := strings.LastIndexByte(reference, ':'); colon > strings.LastIndexByte(reference, '/') {
		reference = reference[:colon]
	}
	reference = strings.ToLower(reference)
	registry := registryOf(reference)
	path := reference
	if registry == "" {
		registry = dockerHub
	} else {
		path = reference[len(registry)+1:]
	}
	registry = normalRegistry(registry)
	if registry == dockerHub && !strings.Contains(path, "/") {
		path = "library/" + path
	}
	return registry + "/" + path
}

// isLoopback reports whether a registry address is on a loopback address.
func isLoopback(registry string) bool {
	host := registry
	if end := strings.IndexByte(host, ']'); strings.HasPrefix(host, "[") && end > 0 {
		host = host[1:end]
	} else if name, _, hasPort := strings.Cut(host, ":"); hasPort {
		host = name
	}
	if parsed, err := netip.ParseAddr(host); err == nil {
		return parsed.IsLoopback()
	}
	return strings.EqualFold(host, "localhost")
}

// registryKnown reports whether the keys that state the registry of the
// project image are of their form. When one is not, no rule goes by the
// registry address.
func (s *semantics) registryKnown() bool {
	registry, _ := s.top.child("registry")
	return !registry.unusable("server") && !s.top.unusable(keyImage) && !s.top.unusable("registry")
}

// projectRegistry returns the registry address of the project image: that
// of registry.server, or that at the start of image.
func (s *semantics) projectRegistry() string {
	registry, _ := s.top.child("registry")
	if server := registry.wordAt("server"); server != "" {
		return server
	}
	return registryOf(s.top.wordAt(keyImage))
}

// projectRepository returns the repository of the project image: the
// effective value of image, below registry.server where it has no registry
// address.
func (s *semantics) projectRepository() string {
	repository := s.defaults.scalar(keyImage)
	registry, _ := s.top.child("registry")
	if server := registry.wordAt("server"); server != "" && registryOf(repository) == "" {
		repository = server + "/" + repository
	}
	return repository
}

// registry checks the registries and their credentials (IMG-001 to
// IMG-003) and the signature policy (IMG-040).
func (s *semantics) registry() {
	registry, _ := s.top.child("registry")
	server, hasServer := registry.child("server")
	image, hasImage := s.top.child(keyImage)
	ofImage := registryOf(s.top.wordAt(keyImage))
	if hasServer && hasImage && ofImage != "" && normalRegistry(ofImage) != normalRegistry(registry.wordAt("server")) {
		s.fault(codeKeyConflict, image, "the registry address of image differs from registry.server")
	}
	project := s.projectRegistry()
	if s.credentials(registry) && project == "" && s.registryKnown() {
		s.fault(codeKeyConflict, registry, "the registry has credentials and no address; set registry.server, or name the registry in image")
	}
	if project != "" && isLoopback(project) {
		at := image
		if hasServer {
			at = server
		}
		s.warn(codeLoopback, at, "the registry address is a loopback address: it is used as written on the operator machine and on every server, and it is not forwarded", "")
	}
	if pull, found := registry.child("pull"); found {
		s.credentials(pull)
	}
	additional, _ := registry.child("additional")
	var seen []string
	for _, entry := range additional.children() {
		normal := normalRegistry(entry.name())
		switch {
		case project != "" && normal == normalRegistry(project):
			s.faultKey(codeNameDuplicate, entry, "the address is the registry address of the project image; its credentials stand under registry")
		case slices.Contains(seen, normal):
			s.faultKey(codeNameDuplicate, entry, "the address is listed twice under registry.additional")
		}
		seen = append(seen, normal)
		s.credentials(entry)
		if pull, found := entry.child("pull"); found {
			s.credentials(pull)
		}
	}
	if verify, found := registry.child("verify"); found && verify.isMap() {
		count := func(keys ...string) int {
			n := 0
			for _, key := range keys {
				if verify.has(key) {
					n++
				}
			}
			return n
		}
		identities := count("certificate_identity", "certificate_identity_regexp")
		issuers := count("certificate_oidc_issuer", "certificate_oidc_issuer_regexp")
		byKey := verify.has("key") && identities == 0 && issuers == 0
		byIdentity := !verify.has("key") && identities == 1 && issuers == 1
		if !byKey && !byIdentity {
			s.fault(codeKeyConflict, verify, "a signature policy holds either key, or exactly one of the two identity keys together with exactly one of the two issuer keys")
		}
	}
}

// credentials checks the credentials of one registry: a user name and a
// password are given together, and each secret is declared. It reports
// whether the map holds credentials.
func (s *semantics) credentials(holder value) bool {
	username, _ := holder.child("username")
	password, _ := holder.child("password")
	hasName, hasPassword := holder.has("username"), holder.has("password")
	switch {
	case hasName && !hasPassword:
		s.missing(holder, "password", "username and password are given together")
	case hasPassword && !hasName:
		s.missing(holder, "username", "username and password are given together")
	}
	s.secretReference(username)
	s.secretReference(password)
	return hasName || hasPassword
}

// builds checks the build settings of the project (IMG-006, IMG-013 to
// IMG-021). Those of a service are checked with the service.
func (s *semantics) builds() {
	build, found := s.top.child(keyBuild)
	if !found {
		return
	}
	if text, isScalar := build.word(); isScalar && text == wordFalse && s.projectRegistry() == "" && s.registryKnown() {
		s.fault(codeKeyConflict, build, "the project image is never built and has no registry; set registry.server, or name the registry in image")
	}
	s.build(build)
}

// build checks one build map: that of the project or that of a service.
func (s *semantics) build(build value) {
	if !build.isMap() {
		return
	}
	labels, _ := build.child("labels")
	for _, label := range labels.children() {
		if isReservedLabel(label.name()) || slices.Contains(imageLabels(), label.name()) {
			s.faultKey(codeNameReserved, label, "the label is set by starshift and cannot be set in the configuration")
		}
	}
	arguments, _ := build.child("args")
	for _, argument := range arguments.children() {
		upper := strings.ToUpper(argument.name())
		for _, word := range []string{"PASSWORD", "SECRET", "TOKEN", "KEY"} {
			if strings.Contains(upper, word) {
				s.report.add(SeverityWarning, codeArgumentName, argument,
					"the name of the build argument suggests a secret, and build arguments are recorded in the image history",
					"pass the value as a build secret with build.secrets")
				break
			}
		}
	}
	secrets, _ := build.child("secrets")
	for _, name := range secrets.elements() {
		s.secretName(name)
	}
	platforms, _ := build.child("platforms")
	s.unique(platforms.elements(), "platform")
	for _, key := range []string{"cache_from", "cache_to"} {
		entries, _ := build.child(key)
		for _, entry := range entries.elements() {
			s.cacheEntry(entry)
		}
	}
	if build.wordAt("provenance") == "max" && len(arguments.children()) > 0 {
		provenance, _ := build.child("provenance")
		s.warn(codeProvenance, provenance, "the provenance mode max records the values of the build arguments", "use build secrets for values that are not public")
	}
}

// imageLabels returns the labels that starshift adds to every image it
// builds.
func imageLabels() []string {
	return []string{"org.opencontainers.image.version", "org.opencontainers.image.revision"}
}

// isReservedLabel reports whether a label key is in the namespace of
// starshift.
func isReservedLabel(key string) bool {
	return strings.HasPrefix(key, reservedLabel)
}

// cacheEntry checks that a cache entry of the type registry does not name
// the repository of a versioned image of the project (IMG-020).
func (s *semantics) cacheEntry(entry value) {
	text, ok := entry.word()
	if !ok {
		return
	}
	kind, reference := "registry", ""
	for field := range strings.SplitSeq(text, ",") {
		if name, content, found := strings.Cut(field, "="); found {
			switch name {
			case "type":
				kind = content
			case "ref":
				reference = content
			}
		} else if reference == "" {
			reference = field
		}
	}
	if kind != "registry" || reference == "" {
		return
	}
	if slices.Contains(s.versioned(), normalRepository(reference)) {
		s.fault(codeKeyConflict, entry, "the cache entry names the repository of a versioned image of the project; a cache has a repository of its own")
	}
}

// versioned returns the repositories of the versioned images of the
// project in their form for a comparison: the project image, and the
// image of each service with the key build.
func (s *semantics) versioned() []string {
	repositories := []string{normalRepository(s.projectRepository())}
	services, _ := s.top.child(keyServices)
	for _, definition := range services.children() {
		if definition.has(keyBuild) {
			repositories = append(repositories, normalRepository(s.repositoryOf(definition)))
		}
	}
	return repositories
}

// repositoryOf returns the repository of the versioned image of a service
// with the key build: its image, or the repository of the project image
// with the name of the service.
func (s *semantics) repositoryOf(definition value) string {
	if repository := definition.wordAt(keyImage); repository != "" {
		if registryOf(repository) == "" {
			registry, _ := s.top.child("registry")
			if server := registry.wordAt("server"); server != "" {
				return server + "/" + repository
			}
		}
		return repository
	}
	return versionedRepository(s.projectRepository(), definition.name())
}

// unique reports each item of a list of scalars that the list holds
// twice.
func (s *semantics) unique(items []value, what string) {
	seen := map[string]bool{}
	for _, item := range items {
		text, ok := item.word()
		if !ok {
			continue
		}
		if seen[text] {
			s.fault(codeNameDuplicate, item, "the list holds "+the(what, item)+" twice")
			continue
		}
		seen[text] = true
	}
}
