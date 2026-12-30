package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// DefaultEnvironment is the one environment of a configuration that
// declares none. It equals the base configuration.
const DefaultEnvironment = "default"

// productionEnvironment is the environment that is never used without a
// selection.
const productionEnvironment = "production"

// The keys that the rules of environments name.
const (
	// keyEnvironments is the top-level key that holds the entries of the
	// environments. What is outside it is the base configuration.
	keyEnvironments = "environments"
	// keyConfirm is the one key of an entry that is no override.
	keyConfirm = "confirm"
	// keyAliases is the top-level key of the command aliases.
	keyAliases = "aliases"
	// keySecrets is the top-level key of the secret definitions.
	keySecrets = "secrets"
)

// The codes of the diagnostics about environments.
const (
	codeKeyInvalid      = "key.invalid"
	codeKeyNotPermitted = "key.not_permitted"
	codeNothingToRemove = "key.nothing_to_remove"
)

// Parts of the errors about the selection of an environment.
const (
	nothingSelected  = "no environment was selected and nothing was changed"
	selectWithOption = "select an environment with --environment <name>"
)

// environments checks the declaration of the environments in the document
// of a file and returns their names in the order of the file. Each name is
// a name as the project name is one, each entry is a map, and an entry
// holds none of the keys that cannot be set per environment.
func (r *report) environments(root value) []string {
	e, declared := root.node.Entry(keyEnvironments)
	if !declared {
		return nil
	}
	entries, ok := r.members(root.member(e), "a map from the name of an environment to its entry")
	if !ok {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.name())
		if !isName(entry.name()) {
			r.faultKey(codeKeyInvalid, entry, "the name of the environment is not valid; accepted are "+nameRule, "")
		}
		overrides, ok := r.members(entry, "a map with the keys that the environment overrides")
		if !ok {
			continue
		}
		for _, override := range overrides {
			if reason := notPerEnvironment(override.name()); reason != "" {
				r.faultKey(codeKeyNotPermitted, override, override.name()+" cannot be set per environment: "+reason, "remove the key from the entry")
			}
		}
	}
	return names
}

// notPerEnvironment states why a top-level key cannot stand in the entry
// of an environment. It returns an empty string for a key that can.
func notPerEnvironment(key string) string {
	switch {
	case key == keyVersion, key == keyMinimumToolVersion:
		return "it states what the file is"
	case key == keyProject:
		return "all environments of a file belong to one project"
	case key == keyEnvironments:
		return "an entry cannot hold or inherit from another"
	case key == keyAliases:
		return "aliases are read before an environment is selected"
	case strings.HasPrefix(key, extensionPrefix):
		return "an extension key is accepted at the top level of the file only"
	}
	return ""
}

// SelectionError reports that a command has no environment to act on: none
// was selected where the configuration requires a selection, or the
// selected one is not declared. Its fields are those of the error that a
// command reports for it, as a usage error with the exit class 2. Nothing
// was contacted, resolved or run.
type SelectionError struct {
	// Message is one sentence that summarises the error and lists the
	// declared names.
	Message string
	// Cause states why it happened.
	Cause string
	// Observed states what was found and what was done.
	Observed string
	// Next is the next action.
	Next string
	// Declared holds the names of the declared environments in the order
	// of the file. It is empty for a configuration that declares none.
	Declared []string
}

// Error returns the message.
func (e *SelectionError) Error() string {
	return e.Message
}

// Select returns the environment that a command acts on. name is the value
// of the option --environment, and an empty name means that the option was
// not given. No environment variable selects an environment, and Select
// reads none.
//
//   - A configuration that declares no environment has the one environment
//     default: it is used without the option, and it is the only name that
//     is accepted.
//   - With exactly one declared environment that is not named production,
//     that environment is used without the option.
//   - With more than one, the option is required.
//   - production is never used without the option.
//   - A name that is given must be declared.
//
// An error is a *SelectionError. The caller passes a name only when it
// was given on the command line. A command that validates every
// environment does not call Select; it passes each name of Environments,
// or DefaultEnvironment, to Resolve.
func (c *Config) Select(name string) (string, error) {
	declared := c.Environments
	if name != "" {
		if c.declares(name) {
			return name, nil
		}
		return "", c.undeclared(name)
	}
	switch {
	case len(declared) == 0:
		return DefaultEnvironment, nil
	case len(declared) == 1 && declared[0] != productionEnvironment:
		return declared[0], nil
	case len(declared) == 1:
		return "", &SelectionError{
			Message:  "no environment is selected: the configuration declares " + productionEnvironment + ", which is never used without a selection",
			Cause:    "the environment " + productionEnvironment + " is used only when it is named on the command line",
			Observed: nothingSelected,
			Next:     "run the command with --environment " + productionEnvironment,
			Declared: slices.Clone(declared),
		}
	default:
		cause := "a configuration with more than one environment has none that is used without a selection"
		if slices.Contains(declared, productionEnvironment) {
			cause += ", and " + productionEnvironment + " is never used without one"
		}
		return "", &SelectionError{
			Message:  "no environment is selected: the configuration declares " + list(declared),
			Cause:    cause,
			Observed: nothingSelected,
			Next:     selectWithOption,
			Declared: slices.Clone(declared),
		}
	}
}

// declares reports whether the configuration has the environment: a
// declared one, or default when none is declared.
func (c *Config) declares(name string) bool {
	if len(c.Environments) == 0 {
		return name == DefaultEnvironment
	}
	return slices.Contains(c.Environments, name)
}

// undeclared returns the error for a name that is no environment of the
// configuration.
func (c *Config) undeclared(name string) *SelectionError {
	if len(c.Environments) == 0 {
		return &SelectionError{
			Message:  fmt.Sprintf("the environment %s is not declared: the configuration declares no environment, so only %s is accepted", strconv.Quote(name), DefaultEnvironment),
			Cause:    "a configuration without the key " + keyEnvironments + " has the one environment " + DefaultEnvironment,
			Observed: nothingSelected,
			Next:     "leave the option --environment out, or declare the environment under " + keyEnvironments,
		}
	}
	return &SelectionError{
		Message:  fmt.Sprintf("the environment %s is not declared: the configuration declares %s", strconv.Quote(name), list(c.Environments)),
		Cause:    "only a declared environment can be selected",
		Observed: nothingSelected,
		Next:     selectWithOption,
		Declared: slices.Clone(c.Environments),
	}
}

// entry returns the entry of a declared environment as a value of the
// document of the file. found is false for the environment default of a
// configuration that declares none: it has no entry and equals the base.
func (c *Config) entry(name string) (entry value, found bool) {
	environments, declared := c.Document.Entry(keyEnvironments)
	if !declared {
		return value{}, false
	}
	holder := top(c.Document).member(environments)
	e, declared := environments.Value.Entry(name)
	if !declared {
		return value{}, false
	}
	return holder.member(e), true
}

// Removal is a key that the entry of an environment removed from the base
// configuration with a null value.
type Removal struct {
	// Path is the key path of the removed key in the effective
	// configuration, such as "services.web.environment.FEATURE_BETA".
	Path string
	// Pos is the place of the key in the entry of the environment.
	Pos Position
}

// merger merges the entry of one environment over the base configuration.
type merger struct {
	report      *report
	environment string
	removed     []Removal
}

// maps merges the map over of the entry onto the map base of the base
// configuration, at every level:
//
//   - a key that both hold as maps is merged by these rules;
//   - any other key of the entry replaces the value of the base as a whole,
//     a list included, or is added;
//   - a null value in the entry removes the key, and is an error when the
//     base does not hold the key;
//   - a definition secrets.<name> replaces that of the base as a whole.
//
// The result has the keys of the base in their order, followed by the
// added keys in the order of the entry. Neither map is changed. Every
// value keeps the place where it is written, and an entry that came from
// the entry of the environment names the environment.
func (m *merger) maps(base, over value) *Node {
	merged := &Node{Kind: KindMap, Pos: base.node.Pos, size: 1, height: 1}
	overrides := make(map[string]Entry, len(over.node.Entries))
	for _, e := range over.node.Entries {
		overrides[e.Key] = e
	}
	held := make(map[string]bool, len(base.node.Entries))
	for _, e := range base.node.Entries {
		held[e.Key] = true
		kept := base.member(e)
		override, overridden := overrides[e.Key]
		if !overridden {
			merged.add(reachedAs(e, kept))
			continue
		}
		supplied := over.member(override)
		switch {
		case isNull(supplied.node):
			m.removed = append(m.removed, Removal{Path: formatPath(kept.effectivePath()), Pos: override.KeyPos})
		case kept.node.Kind == KindMap && supplied.node.Kind == KindMap && !replacedAsAWhole(kept.effectivePath()):
			merged.add(Entry{Key: e.Key, KeyPos: e.KeyPos, Value: m.maps(kept, supplied)})
		default:
			merged.add(m.supply(override, supplied))
		}
	}
	for _, override := range over.node.Entries {
		if held[override.Key] {
			continue
		}
		supplied := over.member(override)
		if isNull(supplied.node) {
			m.report.faultKey(codeNothingToRemove, supplied,
				"there is nothing to remove: the base configuration has no key "+formatPath(supplied.effectivePath()),
				"remove the key from the entry of the environment")
			continue
		}
		merged.add(m.supply(override, supplied))
	}
	return merged
}

// supply returns an entry of the effective configuration whose value the
// entry of the environment supplies as a whole. Nothing of the base is
// below such a value, so a null value below it has nothing to remove.
func (m *merger) supply(e Entry, supplied value) Entry {
	m.nothingBelow(supplied, supplied)
	e = reachedAs(e, supplied)
	e.Environment = m.environment
	return e
}

// nothingBelow reports every null value below v, which is a value that
// the entry of the environment supplies as a whole under the key of whole.
func (m *merger) nothingBelow(v, whole value) {
	check := func(child value) {
		switch {
		case !isNull(child.node):
			m.nothingBelow(child, whole)
		case child.inList():
			m.report.fault(codeNothingToRemove, child,
				"there is nothing to remove: an entry of a list cannot be removed, and a list is replaced as a whole",
				"write the list without the entry")
		default:
			m.report.faultKey(codeNothingToRemove, child,
				"there is nothing to remove: the entry of the environment sets "+formatPath(whole.effectivePath())+
					" as a whole, and nothing of the base configuration is below it",
				"remove the key from the entry of the environment")
		}
	}
	switch v.node.Kind {
	case KindMap:
		for _, e := range v.node.Entries {
			check(v.member(e))
		}
	case KindList:
		for i := range v.node.Items {
			check(v.item(i))
		}
	case KindScalar:
	}
}

// reachedAs returns the entry with the alias through which its value was
// reached. A map of the effective configuration is built anew, so each of
// its entries carries the alias through which the map that held it was
// reached.
func reachedAs(e Entry, v value) Entry {
	e.Merge, e.Anchor = v.alias, v.anchor
	return e
}

// replacedAsAWhole reports whether the map at a key path of the effective
// configuration is never merged by key: a secret definition of the entry
// replaces that of the base.
func replacedAsAWhole(path []segment) bool {
	return len(path) == 2 && path[0] == segment{key: keySecrets} && !path[1].isIndex
}
