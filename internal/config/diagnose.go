package config

import (
	"errors"
	"slices"
	"strings"
)

// filled is the value that Diagnose gives a variable that is not set when
// it finds the errors that such variables cause. It appears in no output.
const filled = "set"

// Diagnose validates the effective configuration of one environment and
// returns all its diagnostics, errors and warnings, in the order of the
// file. It is what the command config validate reports for an environment:
// a command that acts on an environment calls Resolve, which returns the
// effective configuration or the same diagnostics as an *InvalidError.
//
// With allowUnset, a reference to a variable that is not set is reported
// as a warning and not as an error, in every form in which it is one:
// ${VAR}, ${VAR:?message} and ${VAR?message}. A variable that is set to
// the empty string counts as set: ${VAR:?message} with an empty variable
// stays an error. The field that holds such a reference is checked for its
// structure and not for its value: the scalar stays as it is written, so
// it is not checked against the type and the allowed values of its key,
// and an error of the rules about the relationships of the configuration
// at that field or below it is left out, because the rules found no value
// there. A rule that relates the field to another one can still report an
// error at the other field.
//
// environment and lookup are those of Resolve, and so are the errors: a
// *SelectionError for an environment that is not declared, and a
// *SourceError when the project root cannot be opened. Diagnose changes
// neither c nor its document, and it changes no file.
func (c *Config) Diagnose(environment string, lookup func(name string) (value string, set bool), allowUnset bool) (Diagnostics, error) {
	if lookup == nil {
		lookup = func(string) (string, bool) { return "", false }
	}
	diags, err := c.diagnostics(environment, lookup)
	if err != nil || !allowUnset {
		return diags, err
	}

	// The diagnostics of the merge and of the substitution, as they are
	// and with a value for every variable that is not set. An error about
	// a reference is caused by a variable that is not set exactly when it
	// is gone once every such variable has a value. The messages of the
	// diagnostics hold no value, so the diagnostics of the two runs are
	// compared as they are.
	early, withValues := &report{file: c.Source.shown()}, &report{file: c.Source.shown()}
	c.substituted(environment, lookup, early)
	c.substituted(environment, func(name string) (string, bool) {
		if value, set := lookup(name); set {
			return value, true
		}
		return filled, true
	}, withValues)
	isEarly, remaining := map[Diagnostic]int{}, map[Diagnostic]int{}
	for _, d := range early.diags {
		isEarly[d]++
	}
	for _, d := range withValues.diags {
		remaining[d]++
	}

	// The references to variables that are not set become warnings, and
	// the fields that hold them are noted.
	var fields []string
	late := make([]bool, len(diags))
	for i, d := range diags {
		if isEarly[d] == 0 {
			late[i] = true
			continue
		}
		isEarly[d]--
		if d.Severity != SeverityError || (d.Code != codeVariableUnset && d.Code != codeVariableRequired) {
			continue
		}
		if remaining[d] > 0 {
			remaining[d]--
			continue
		}
		diags[i].Severity = SeverityWarning
		fields = append(fields, fieldOf(d))
	}

	// The rules about the relationships found no value at these fields.
	// What they report there is no finding about the configuration.
	kept := diags[:0]
	for i, d := range diags {
		if late[i] && d.Severity == SeverityError && slices.ContainsFunc(fields, func(field string) bool { return isAtOrBelow(effectivePathOf(d), field) }) {
			continue
		}
		kept = append(kept, d)
	}
	return kept, nil
}

// effectivePathOf returns the key path of a diagnostic in the effective
// configuration: the path without the environments.<name> of a value that
// the entry of an environment holds.
func effectivePathOf(d Diagnostic) string {
	if d.Environment == "" {
		return d.Path
	}
	if path, found := strings.CutPrefix(d.Path, keyEnvironments+"."+d.Environment+"."); found {
		return path
	}
	return d.Path
}

// fieldOf returns the key path of the field that holds the scalar of a
// diagnostic: the path of the scalar itself, or of the list that holds it
// as an item.
func fieldOf(d Diagnostic) string {
	path := effectivePathOf(d)
	for strings.HasSuffix(path, "]") {
		open := strings.LastIndexByte(path, '[')
		if open < 0 {
			break
		}
		path = path[:open]
	}
	return path
}

// isAtOrBelow reports whether a key path names a field or a value below
// it.
func isAtOrBelow(path, field string) bool {
	if field == "" {
		return false
	}
	rest, found := strings.CutPrefix(path, field)
	return found && (rest == "" || rest[0] == '.' || rest[0] == '[')
}

// diagnostics resolves one environment and returns the diagnostics of the
// result: those of an effective configuration that is not valid, or the
// warnings of one that is. The list is a copy.
func (c *Config) diagnostics(environment string, lookup func(name string) (string, bool)) (Diagnostics, error) {
	effective, err := c.Resolve(environment, lookup)
	var invalid *InvalidError
	if errors.As(err, &invalid) {
		return slices.Clone(invalid.Diagnostics), nil
	}
	if err != nil {
		return nil, err
	}
	return slices.Clone(effective.Warnings), nil
}
