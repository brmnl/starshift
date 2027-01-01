package config

import (
	"sort"
	"strconv"
	"strings"
)

// Severity is the severity of a diagnostic.
type Severity int

// The severities. An error makes the configuration invalid; a warning does
// not.
const (
	SeverityError Severity = iota + 1
	SeverityWarning
)

// String returns the name of the severity as output shows it.
func (s Severity) String() string {
	switch s {
	case SeverityError:
		return "error"
	case SeverityWarning:
		return "warning"
	default:
		return "severity(" + strconv.Itoa(int(s)) + ")"
	}
}

// The codes of the diagnostics. A code identifies one rule and never
// changes its meaning.
const (
	codeEncoding       = "yaml.encoding"
	codeSyntax         = "yaml.syntax"
	codeDirective      = "yaml.directive"
	codeNoDocument     = "yaml.no_document"
	codeSecondDocument = "yaml.second_document"
	codeTopLevel       = "yaml.top_level"
	codeKey            = "yaml.key"
	codeDuplicateKey   = "yaml.duplicate_key"
	codeTag            = "yaml.tag"
	codeAlias          = "yaml.alias"
	codeMergeKey       = "yaml.merge_key"
	codeLimitSize      = "limit.size"
	codeLimitDepth     = "limit.depth"
	codeLimitAnchors   = "limit.anchors"
	codeLimitAliases   = "limit.aliases"
	codeLimitValues    = "limit.values"

	codeTemplate         = "template.error"
	codeLimitRenderTime  = "limit.render_time"
	codeLimitRenderDepth = "limit.render_depth"
)

// Diagnostic is one finding about a configuration file.
type Diagnostic struct {
	Severity Severity
	// Code is the stable identifier of the rule.
	Code string
	// File is the path of the configuration file as output shows it.
	File string
	// Line and Column give the position of the key or value, counted
	// from 1. They are zero when the finding has no position.
	Line   int
	Column int
	// Path is the key path, such as "services.web.health.interval". It is
	// empty when the finding concerns no key.
	Path string
	// Environment names the environment in whose effective configuration
	// the problem occurs. It is empty for a problem of the base.
	Environment string
	// Message states what is wrong and what is accepted.
	Message string
	// Hint is a suggestion. It is empty when there is none.
	Hint string
}

// String returns the diagnostic as one line of the human-readable format,
// for example
//
//	starshift.yaml:14:5: error: services.web.helth: unknown key (did you mean "health"?)
func (d Diagnostic) String() string {
	var b strings.Builder
	b.WriteString(d.File)
	if d.Line > 0 {
		b.WriteString(":" + strconv.Itoa(d.Line))
		if d.Column > 0 {
			b.WriteString(":" + strconv.Itoa(d.Column))
		}
	}
	b.WriteString(": " + d.Severity.String() + ": ")
	if d.Path != "" {
		b.WriteString(d.Path + ": ")
	}
	b.WriteString(d.Message)
	if d.Hint != "" {
		b.WriteString(" (" + d.Hint + ")")
	}
	return b.String()
}

// Diagnostics is a list of diagnostics.
type Diagnostics []Diagnostic

// HasErrors reports whether the list holds a diagnostic of the severity
// error.
func (ds Diagnostics) HasErrors() bool {
	for _, d := range ds {
		if d.Severity == SeverityError {
			return true
		}
	}
	return false
}

// sortByPosition orders the diagnostics by their position in the file.
// Diagnostics of the same position keep their order.
func (ds Diagnostics) sortByPosition() {
	sort.SliceStable(ds, func(i, j int) bool {
		if ds[i].Line != ds[j].Line {
			return ds[i].Line < ds[j].Line
		}
		return ds[i].Column < ds[j].Column
	})
}
