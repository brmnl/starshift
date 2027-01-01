package config

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// The codes of the diagnostics about variable references.
const (
	codeVariableUnset      = "variable.unset"
	codeVariableEncoding   = "variable.encoding"
	codeVariableRequired   = "variable.required"
	codeVariableMalformed  = "variable.malformed"
	codeVariableNotAllowed = "variable.not_allowed"
	codeVariableSensitive  = "variable.sensitive"
)

// referenceStart starts a variable reference.
const referenceStart = "${"

// referenceForms ends the diagnostic of a malformed reference.
const referenceForms = "the forms are ${NAME}, ${NAME:-text}, ${NAME-text}, ${NAME:?message} and ${NAME?message}; write $$ for a literal $"

// problem is one finding about the references of a scalar.
type problem struct {
	code    string
	message string
	hint    string
}

// expansion is the result of replacing the references of one scalar.
type expansion struct {
	// text is the scalar with its references replaced. It is the text as
	// written when a problem was found.
	text string
	// variables holds the names of the variables that the scalar refers to,
	// each once, in the order of their first reference.
	variables []string
	problems  []problem
}

// expand replaces the variable references of the text of one scalar:
//
//	${VAR}           the value; an error when VAR is not set
//	${VAR:-text}     the value; text when VAR is not set or empty
//	${VAR-text}      the value; text when VAR is not set
//	${VAR:?message}  the value; an error with message when VAR is not set or empty
//	${VAR?message}   the value; an error with message when VAR is not set
//	$$               one literal $
//
// VAR matches [A-Za-z_][A-Za-z0-9_]*. text and message end at the first "}"
// and are taken as they are. Every other "$" stays as written, and a "${"
// that starts none of the forms is an error, as is a value that is used
// and is not valid UTF-8. The result is not scanned again. lookup returns
// the value of a variable and whether it is set; it is called once for
// each reference and for nothing else.
func expand(text string, lookup func(string) (string, bool)) expansion {
	var result expansion
	var out strings.Builder
	rest := text
	for {
		dollar := strings.IndexByte(rest, '$')
		if dollar < 0 || dollar == len(rest)-1 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:dollar])
		switch rest[dollar+1] {
		case '$':
			out.WriteByte('$')
			rest = rest[dollar+2:]
		case '{':
			var replaced string
			replaced, rest = result.reference(rest[dollar+2:], lookup)
			out.WriteString(replaced)
		default:
			out.WriteByte('$')
			rest = rest[dollar+1:]
		}
	}
	result.text = out.String()
	if len(result.problems) > 0 {
		result.text = text
	}
	return result
}

// reference reads one reference. body is the text after its "${". It
// returns what replaces the reference and the text after it.
func (x *expansion) reference(body string, lookup func(string) (string, bool)) (replaced, rest string) {
	end := strings.IndexByte(body, '}')
	if end < 0 {
		x.malformed("a ${ has no closing }")
		return "", ""
	}
	inner, rest := body[:end], body[end+1:]
	length := nameLength(inner)
	name, form := inner[:length], inner[length:]
	if length == 0 {
		if inner == "" {
			x.malformed("a ${ is followed by no name")
		} else {
			x.malformed("the name of a variable starts with a letter or an underscore, and holds letters, digits and underscores")
		}
		return "", rest
	}
	operator, operand := "", ""
	for _, candidate := range []string{":-", ":?", "-", "?"} {
		if strings.HasPrefix(form, candidate) {
			operator, operand = candidate, form[len(candidate):]
			break
		}
	}
	if operator == "" && form != "" {
		x.malformed("the name " + name + " is followed by none of }, :-, -, :? and ?")
		return "", rest
	}
	if !slices.Contains(x.variables, name) {
		x.variables = append(x.variables, name)
	}

	value, set := lookup(name)
	filled := set && value != ""
	switch {
	case operator == "" && !set:
		x.problems = append(x.problems, problem{
			code:    codeVariableUnset,
			message: "the variable " + name + " is not set",
			hint:    "set " + name + ", or give the reference a default: ${" + name + ":-text}",
		})
	case operator == ":-" && !filled, operator == "-" && !set:
		return operand, rest
	case operator == ":?" && !filled, operator == "?" && !set:
		message := "the variable " + name + " is not set"
		if set {
			message = "the variable " + name + " is empty"
		}
		if operand != "" {
			message += ": " + operand
		}
		x.problems = append(x.problems, problem{code: codeVariableRequired, message: message})
	case !utf8.ValidString(value):
		x.problems = append(x.problems, problem{
			code:    codeVariableEncoding,
			message: "the value of the variable " + name + " is not valid UTF-8",
			hint:    "set " + name + " to a text in UTF-8",
		})
	}
	return value, rest
}

// malformed notes a "${" that starts none of the forms.
func (x *expansion) malformed(reason string) {
	x.problems = append(x.problems, problem{
		code:    codeVariableMalformed,
		message: "the variable reference is malformed: " + reason,
		hint:    referenceForms,
	})
}

// nameLength returns the length of the variable name at the start of text,
// or zero when text starts with none.
func nameLength(text string) int {
	for i := range len(text) {
		c := text[i]
		letter := c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_'
		digit := c >= '0' && c <= '9'
		if !letter && (!digit || i == 0) {
			return i
		}
	}
	return len(text)
}

// isSensitive reports whether a name is sensitive: without regard to
// letter case, it contains one of the words that name a credential.
func isSensitive(name string) bool {
	lower := strings.ToLower(name)
	for _, word := range []string{
		"password", "passwd", "secret", "token", "api_key", "apikey", "access_key", "private_key", "credential",
	} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

// substitution replaces the variable references in the scalar values of an
// effective configuration.
type substitution struct {
	report *report
	lookup func(string) (string, bool)
}

// apply returns the value with the references of its scalars replaced.
// Nothing is changed in place: a map, a list or a scalar that holds a
// reference is copied, and everything else is shared with the document
// that was read. A key is never substituted, and the result of a
// substitution is always the one scalar that held the reference.
func (s *substitution) apply(v value) *Node {
	n := v.node
	switch n.Kind {
	case KindScalar:
		if !strings.Contains(n.Text, "$") || neverSubstituted(v.effectivePath()) {
			return n
		}
		return s.scalar(v)
	case KindMap:
		var changed *Node
		for i, e := range n.Entries {
			child := s.apply(v.member(e))
			if child == e.Value {
				continue
			}
			if changed == nil {
				changed = clone(n)
				changed.Entries = slices.Clone(n.Entries)
			}
			changed.Entries[i].Value = child
		}
		if changed != nil {
			return changed
		}
	case KindList:
		var changed *Node
		for i, item := range n.Items {
			child := s.apply(v.item(i))
			if child == item {
				continue
			}
			if changed == nil {
				changed = clone(n)
				changed.Items = slices.Clone(n.Items)
			}
			changed.Items[i] = child
		}
		if changed != nil {
			return changed
		}
	}
	return n
}

// scalar replaces the references of one scalar and reports what is wrong
// with them. No diagnostic holds the value of a variable.
func (s *substitution) scalar(v value) *Node {
	result := expand(v.node.Text, s.lookup)
	for _, p := range result.problems {
		s.report.fault(p.code, v, p.message, p.hint)
	}
	for _, name := range result.variables {
		if isSensitive(name) {
			s.report.add(SeverityWarning, codeVariableSensitive, v,
				"the variable "+name+" has a sensitive name, and its value becomes part of the effective configuration and of every record made from it",
				"declare a secret under secrets and refer to it")
		}
	}
	if len(result.problems) > 0 || (len(result.variables) == 0 && result.text == v.node.Text) {
		return v.node
	}
	replaced := clone(v.node)
	replaced.Text = result.text
	replaced.Variables = result.variables
	replaced.substituted = true
	return replaced
}

// neverSubstituted reports whether the scalar at a key path of the
// effective configuration is never substituted: a "${" or a "$$" in it
// stays as written. These are the values of version, minimum_tool_version
// and project, the values under aliases, the command of a secret, and the
// command of a hook entry and of a pre_update entry, whether the entry is
// written as a string or as a map with the key run.
func neverSubstituted(path []segment) bool {
	const (
		anyKey   = "*"
		anyIndex = "#"
	)
	// A value at one of these paths or below it is never substituted.
	prefixes := [][]string{
		{keyVersion},
		{keyMinimumToolVersion},
		{keyProject},
		{keyAliases},
		{keySecrets, anyKey, "command"},
		{"hooks", anyKey, anyIndex, "run"},
		{"services", anyKey, "pre_update", anyIndex, "run"},
	}
	// An entry that is written as a string is its command.
	entries := [][]string{
		{"hooks", anyKey, anyIndex},
		{"services", anyKey, "pre_update", anyIndex},
	}
	matches := func(pattern []string) bool {
		if len(path) < len(pattern) {
			return false
		}
		for i, want := range pattern {
			s := path[i]
			switch want {
			case anyIndex:
				if !s.isIndex {
					return false
				}
			case anyKey:
				if s.isIndex {
					return false
				}
			default:
				if s.isIndex || s.key != want {
					return false
				}
			}
		}
		return true
	}
	if slices.ContainsFunc(prefixes, matches) {
		return true
	}
	return slices.ContainsFunc(entries, func(pattern []string) bool {
		return len(path) == len(pattern) && matches(pattern)
	})
}

// clone returns a copy of a node that shares the content of the node.
func clone(n *Node) *Node {
	copied := *n
	return &copied
}
