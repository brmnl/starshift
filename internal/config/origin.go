package config

import (
	"strconv"
	"strings"
)

// OriginKind is where a value of an effective configuration comes from.
type OriginKind string

// The origins, as the table of CFG-044 lists them
// (docs/spec/01-configuration.md).
const (
	// OriginDefault is the built-in default of a key.
	OriginDefault OriginKind = "default"
	// OriginBase is the base configuration.
	OriginBase OriginKind = "base"
	// OriginEnvironment is the entry of an environment.
	OriginEnvironment OriginKind = "environment"
	// OriginServerEnvironment is an entry of server_environment that was
	// merged into the environment of a service.
	OriginServerEnvironment OriginKind = "server_environment"
	// OriginVariable is a recognised environment variable.
	OriginVariable OriginKind = "variable"
	// OriginOption is a command-line option.
	OriginOption OriginKind = "option"
)

// Origin states where a value of an effective configuration comes from. It
// holds no value.
type Origin struct {
	Kind OriginKind
	// File is the name of the configuration file as diagnostics show it,
	// which marks the output of a template, and Line the line on which the
	// value is written. For a value that was reached through an alias, Line
	// is that of the alias and Anchor that of the anchored value. They are
	// empty for a value that the file does not hold.
	File   string
	Line   int
	Anchor int
	// Environment names the environment whose entry holds the value.
	Environment string
	// Selector names the server or the group of the entry of
	// server_environment.
	Selector string
	// Variables names the variables that the value refers to, or the
	// recognised environment variable that supplied it.
	Variables []string
	// Option names the command-line option that supplied the value.
	Option string
}

// below returns what the values under an entry take over from it: the
// origin that is no place in the file, or the entry of server_environment.
// The nearest entry that states one decides.
func (o Origin) below(e Entry) Origin {
	switch {
	case e.Option != "":
		return Origin{Kind: OriginOption, Option: e.Option}
	case e.Variable != "":
		return Origin{Kind: OriginVariable, Variables: []string{e.Variable}}
	case e.Default:
		return Origin{Kind: OriginDefault}
	case e.Selector != "":
		return Origin{Kind: OriginServerEnvironment, Selector: e.Selector, Environment: e.Environment}
	}
	return o
}

// of returns the origin of a value of the file, or o itself where an entry
// above the value states that the file does not hold it.
func (o Origin) of(v value, file string) Origin {
	switch o.Kind {
	case OriginDefault, OriginVariable, OriginOption:
		return o
	case OriginServerEnvironment:
	default:
		o = Origin{Kind: OriginBase, Environment: v.environment}
		if v.environment != "" {
			o.Kind = OriginEnvironment
		}
	}
	o.File, o.Line, o.Variables = file, v.node.Pos.Line, v.node.Variables
	if v.alias != (Position{}) {
		o.Line, o.Anchor = v.alias.Line, v.anchor.Line
	}
	return o
}

// String returns the origin as the comment of a line states it, such as
// "environment staging, starshift.yaml:19".
func (o Origin) String() string {
	var parts []string
	switch o.Kind {
	case OriginDefault:
		return string(OriginDefault)
	case OriginOption:
		return "option " + o.Option
	case OriginServerEnvironment:
		place := "server_environment " + o.Selector
		if o.Environment != "" {
			place += " of the environment " + o.Environment
		}
		parts = append(parts, place)
	case OriginEnvironment:
		parts = append(parts, "environment "+o.Environment)
	case OriginBase, OriginVariable:
	}
	if o.File != "" {
		parts = append(parts, printable(o.File)+":"+strconv.Itoa(o.Line))
	}
	if o.Anchor != 0 {
		parts = append(parts, "anchor on line "+strconv.Itoa(o.Anchor))
	}
	switch len(o.Variables) {
	case 0:
	case 1:
		parts = append(parts, "variable "+o.Variables[0])
	default:
		parts = append(parts, "variables "+strings.Join(o.Variables, " "))
	}
	return strings.Join(parts, ", ")
}

// printable returns a file name that stays on its line: as it is, or quoted
// where it holds a character that does not print.
func printable(name string) string {
	if quoted := strconv.Quote(name); quoted != `"`+name+`"` {
		return quoted
	}
	return name
}
