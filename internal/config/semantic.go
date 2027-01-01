package config

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/duration"
)

// The codes of the diagnostics of semantic validation. A code names the
// kind of rule; the key path and the message name the rule itself.
const (
	// codeKeyConflict reports keys or values that a requirement declares
	// invalid together.
	codeKeyConflict = "key.conflict"
	// codeReference reports a name that refers to nothing that the
	// effective configuration defines.
	codeReference = "reference.undefined"
	// codeReferenceDisabled reports a reference to a service that is
	// disabled in the environment.
	codeReferenceDisabled = "reference.disabled"
	codeNameDuplicate     = "name.duplicate"
	codeNameReserved      = "name.reserved"
	// codeNoServer reports an enabled service that runs on no server.
	codeNoServer = "service.no_server"
	codeCycle    = "service.cycle"
	// The codes of the paths on the operator machine.
	codePathOutside = "path.outside_root"
	codePathKind    = "path.kind"
	codePathMissing = "path.missing"
	codePathUnread  = "path.unchecked"
	// The codes of the warnings.
	codeShellSyntax    = "command.shell_syntax"
	codeArgumentName   = "build.argument_name"
	codeProvenance     = "build.provenance_arguments"
	codeLoopback       = "registry.loopback"
	codeLongStop       = "service.long_stop_timeout"
	codeNoEffect       = "server_environment.no_effect"
	codeExceptionUnset = "exception.unused"
	codeManyServers    = "tls.many_servers"
)

// The names that the rules share.
const (
	reservedAll      = "all"
	reservedVariable = "STARSHIFT_"
	reservedLabel    = "dev.starshift."
	keyServers       = "servers"
	keyServices      = "services"
	keyTasks         = "tasks"
	keyService       = "service"
	keyPort          = "port"
	keyBuild         = "build"
	keyImage         = "image"
	keyCommand       = "command"
	keyEnvironment   = "environment"
	keySource        = "source"
	keyTarget        = "target"
	keyTimeout       = "timeout"
	keyPath          = "path"
	formatBinary     = "binary"
	inRelease        = "release"
	wordTrue         = "true"
	wordFalse        = "false"
)

// The accessors child, has, unusable, children, wordAt and period read
// what the file holds. An entry that a built-in default, a recognised
// environment variable or a command-line option supplied is no entry of
// the file: these accessors do not return it, so a rule that asks whether
// a key is written gets the answer of the file, and no diagnostic points
// at a value that the file does not hold. A rule that needs what a key has
// in effect, written or not, reads it with the methods word, flag and at
// of the rules.

// child returns the value that the file gives a key of a map. It reports
// false when v is no map, when the file gives the map no such key and
// when the value is a null value, which an effective configuration holds
// only where an error was reported.
func (v value) child(key string) (value, bool) {
	if v.node == nil || v.node.Kind != KindMap {
		return value{}, false
	}
	e, found := v.node.Entry(key)
	if !found || e.supplied() || isNull(e.Value) || e.Value.invalid {
		return value{}, false
	}
	return v.member(e), true
}

// effective returns the value under a key of a map as the effective
// configuration holds it: the one that the file gives, or the one that a
// built-in default, a recognised environment variable or a command-line
// option supplied. It reports false where the map holds no value of the
// form of the key.
func (v value) effective(key string) (value, bool) {
	if v.node == nil || v.node.Kind != KindMap {
		return value{}, false
	}
	e, found := v.node.Entry(key)
	if !found || isNull(e.Value) || e.Value.invalid {
		return value{}, false
	}
	return v.member(e), true
}

// has reports whether the file gives a key of a map a value, also a value
// that is not of the form of the key: the key is present, and its error
// was reported.
func (v value) has(key string) bool {
	if v.node == nil || v.node.Kind != KindMap {
		return false
	}
	e, found := v.node.Entry(key)
	return found && !e.supplied() && !isNull(e.Value)
}

// unusable reports whether a map holds a key whose value is not of the
// form of the key. A rule that depends on the value then has nothing to
// go by, and it does not fall back on the default of the key.
func (v value) unusable(key string) bool {
	_, usable := v.child(key)
	return v.has(key) && !usable
}

// children returns the values that the file gives a map, in their order
// and without null values. It returns nothing for a value that is no map.
func (v value) children() []value {
	if v.node == nil || v.node.Kind != KindMap {
		return nil
	}
	children := make([]value, 0, len(v.node.Entries))
	for _, e := range v.node.Entries {
		if !e.supplied() && !isNull(e.Value) && !e.Value.invalid {
			children = append(children, v.member(e))
		}
	}
	return children
}

// elements returns the items of a list. It returns nothing for a value
// that is no list.
func (v value) elements() []value {
	if v.node == nil || v.node.Kind != KindList {
		return nil
	}
	elements := make([]value, 0, len(v.node.Items))
	for i, item := range v.node.Items {
		if !isNull(item) && !item.invalid {
			elements = append(elements, v.item(i))
		}
	}
	return elements
}

// word returns the text of a scalar. It reports false for a map, a list
// and a null value.
func (v value) word() (string, bool) {
	if v.node == nil || v.node.Kind != KindScalar || isNull(v.node) || v.node.invalid {
		return "", false
	}
	// A reference that could not be replaced was reported, and its text is
	// no value.
	if !v.node.substituted && strings.Contains(v.node.Text, referenceStart) && !neverSubstituted(v.effectivePath()) {
		return "", false
	}
	return v.node.Text, true
}

// wordAt returns the text of the scalar that the file gives a key of a
// map, or an empty string when there is none.
func (v value) wordAt(key string) string {
	if c, found := v.child(key); found {
		if text, ok := c.word(); ok {
			return text
		}
	}
	return ""
}

// written returns the number of entries that the file gives a map.
func (v value) written() int {
	number := 0
	for _, e := range v.node.Entries {
		if !e.supplied() {
			number++
		}
	}
	return number
}

// words returns the texts of the scalars of a list, or the text of a
// scalar as a list of one, for a key that takes one value or several.
func (v value) words() []value {
	if _, ok := v.word(); ok {
		return []value{v}
	}
	var words []value
	for _, element := range v.elements() {
		if _, ok := element.word(); ok {
			words = append(words, element)
		}
	}
	return words
}

// isMap reports whether the value is a map.
func (v value) isMap() bool {
	return v.node != nil && v.node.Kind == KindMap
}

// period returns the duration under a key of a map.
func (v value) period(key string) (time.Duration, bool) {
	d, err := duration.Parse(v.wordAt(key))
	return d, err == nil && v.wordAt(key) != ""
}

// serviceView is a service of the effective configuration as the rules see it.
type serviceView struct {
	name string
	v    value
	// enabled is false for a service that is disabled in the environment.
	enabled  bool
	stateful bool
	// placed holds the servers on which the service runs, in the order of
	// the inventory. It is nil when the placement names something that the
	// inventory does not hold.
	placed serverSet
	routes []ingressRoute
	mounts []mount
}

// routed reports whether the service receives requests from the ingress.
func (svc *serviceView) routed() bool {
	return len(svc.routes) > 0
}

// secret is a secret definition as the rules see it.
type secret struct {
	v      value
	format string
	// variable is the environment variable that is the source of the
	// secret, or an empty string for another source.
	variable string
}

// semantics validates the relationships within the effective
// configuration of one environment: step 10 of the order of evaluation. It
// runs after the structure of the file and of the substituted values was
// checked, and it looks only at parts whose structure is valid: a value of
// another kind than its key takes counts as absent.
//
// Every rule needs nothing but the effective configuration and, for the
// paths on the operator machine, the existence and the kind of project
// files. Nothing is resolved, contacted or run, and no file is read.
type semantics struct {
	report      *report
	project     string
	environment string
	top         value
	// removed holds the place of each key that the entry of the
	// environment removed, by its key path.
	removed map[string]Position
	// files is the project root, or nil for a configuration that was not
	// read from a file.
	files *os.Root
	// defaults gives what a key has in effect where the file gives it no
	// valid value: its built-in default.
	defaults *defaulter

	// servers holds the names of the servers in the order of the
	// inventory, order the place of each server in it, and groups the
	// servers of each group. groupNames holds the names of the groups in
	// the order in which the inventory first names them.
	servers    []string
	order      map[string]int
	groups     map[string]serverSet
	groupNames []string
	services   []*serviceView
	byName     map[string]*serviceView
	secrets    map[string]secret
	// sources holds each variable that is the source of a secret, with the
	// name of the secret, in ascending order.
	sources [][2]string
}

// check runs every rule. A diagnostic names the environment only for a
// value that is written in the entry of the environment, as every
// diagnostic of an effective configuration does; a command knows which
// environment it validates.
func (s *semantics) check() {
	s.groups = map[string]serverSet{}
	s.order = map[string]int{}
	s.byName = map[string]*serviceView{}
	s.secrets = map[string]secret{}

	s.secretSources()
	s.inventory()
	s.registry()
	s.builds()
	s.loadServices()
	for _, svc := range s.services {
		s.serviceRules(svc)
	}
	s.acrossServices()
	s.tasks()
	s.hooks()
	s.aliases()
	s.ingress()
	s.collisions()
	s.paths()
}

// word returns the scalar that a key of a map has in the effective
// configuration: the value of the file where it is valid, and otherwise
// the built-in default of the key. It returns an empty string for a key
// that has neither. No diagnostic is located at what it returns.
func (s *semantics) word(holder value, key string) string {
	return s.defaults.word(holder, key)
}

// flag returns the boolean that a key of a map has in the effective
// configuration.
func (s *semantics) flag(holder value, key string) bool {
	return s.defaults.word(holder, key) == wordTrue
}

// at returns the value that a key of a map has in the effective
// configuration, for a key that takes a scalar or a list. The value has no
// node where the key has neither a valid value nor a default.
func (s *semantics) at(holder value, key string) value {
	effective, _ := s.defaults.value(holder, key)
	return effective
}

// fault reports an error about a value.
func (s *semantics) fault(code string, v value, message string) {
	s.report.fault(code, v, message, "")
}

// faultKey reports an error about the key that holds a value.
func (s *semantics) faultKey(code string, v value, message string) {
	s.report.faultKey(code, v, message, "")
}

// warn reports a warning about a value.
func (s *semantics) warn(code string, v value, message, hint string) {
	s.report.add(SeverityWarning, code, v, message, hint)
}

// missing reports a required key that a map does not hold. The position
// is that of the map, or that of the removal when the entry of the
// environment removed the key.
func (s *semantics) missing(holder value, key, message string) {
	d := s.report.diagnostic(SeverityError, codeKeyMissing, holder, message)
	path := append(holder.effectivePath(), segment{key: key})
	if d.Path == "" {
		d.Path = key
	} else {
		d.Path += "." + key
	}
	if at, removed := s.removed[formatPath(path)]; removed {
		d.Line, d.Column = at.Line, at.Column
		d.Path = keyEnvironments + "." + s.environment + "." + formatPath(path)
		d.Environment = s.environment
		d.Message += "; the entry of the environment " + s.environment + " removes the key on line " + strconv.Itoa(at.Line)
	}
	s.report.diags = append(s.report.diags, d)
}

// require reports a key of a map that is required and absent, and returns
// its value when it is present and of the form of the key.
func (s *semantics) require(holder value, key string) (value, bool) {
	if !holder.has(key) {
		s.missing(holder, key, "the required key is missing")
	}
	return holder.child(key)
}

// the names what a scalar refers to for a message: "the secret token" for a
// name that is written in the file, and for a scalar that a substitution
// gave the variables and not the name. For the output of a template the
// name is left out.
func the(what string, v value) string {
	text, _ := v.word()
	if v.node.unquoted() {
		return subject(v, what)
	}
	return "the " + what + " " + text
}

// secretName checks that a scalar names a defined secret, and returns the
// secret.
func (s *semantics) secretName(v value) (secret, bool) {
	name, ok := v.word()
	if !ok {
		return secret{}, false
	}
	found, defined := s.secrets[name]
	if !defined {
		s.fault(codeReference, v, the("secret", v)+" is not declared under secrets")
	}
	return found, defined
}

// secretReference checks a value that may be a secret reference of the
// form { secret: <name> }, and returns the secret that it names.
func (s *semantics) secretReference(v value) (secret, bool) {
	name, isReference := v.child(keySecret)
	if !isReference {
		return secret{}, false
	}
	return s.secretName(name)
}

// isServerOrGroup reports whether the inventory holds a server or a group
// of the name.
func (s *semantics) isServerOrGroup(name string) bool {
	_, isGroup := s.groups[name]
	return isGroup || s.isServer(name)
}

// isServer reports whether the inventory holds a server of the name.
func (s *semantics) isServer(name string) bool {
	_, found := s.order[name]
	return found
}

// expand returns the servers that a name of a server or group stands for.
func (s *semantics) expand(name string) serverSet {
	if place, isServer := s.order[name]; isServer {
		one := newServerSet(len(s.servers))
		one.add(place)
		return one
	}
	return s.groups[name]
}

// runsOn reports whether a service is placed on a server.
func (s *semantics) runsOn(svc *serviceView, server string) bool {
	place, isServer := s.order[server]
	return isServer && svc.placed.has(place)
}

// named returns the names of the first servers of a set for a message, in
// the order of the inventory.
func (s *semantics) named(set serverSet) string {
	const most = 8
	var names []string
	for place := range set.all() {
		if len(names) == most {
			names = append(names, strconv.Itoa(set.count()-most)+" more")
			break
		}
		names = append(names, s.servers[place])
	}
	return list(names)
}

// quoted returns the text of a value in quotes for a message, or an empty
// string for a value that a substitution or a template gave, which no
// diagnostic holds.
func quoted(v value) string {
	text, ok := v.word()
	if !ok || v.node.unquoted() || v.node.substituted {
		return ""
	}
	return " " + strconv.Quote(text)
}
