package config

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/version"
)

// FormatVersion is the newest version of the configuration format that
// this version of starshift reads. It is also the only one.
const FormatVersion = 1

// The top-level keys that are checked before every other key.
const (
	keyVersion            = "version"
	keyMinimumToolVersion = "minimum_tool_version"
	keyProject            = "project"
)

// maxProjectName is the largest number of characters of a project name.
const maxProjectName = 32

// reservedProjectName is the project name that no project can have.
const reservedProjectName = "starshift"

// The codes of the diagnostics about keys and their values. The code of
// an unsupported format version has the text of the error code that a
// command reports for it.
const (
	codeKeyMissing         = "key.missing"
	codeValueType          = "value.type"
	codeValueInvalid       = "value.invalid"
	codeToolTooOld         = "tool.too_old"
	codeToolNotEvaluated   = "tool.development_build"
	codeUnsupportedVersion = "config.unsupported_version"
	codeNotValid           = "config.invalid"
)

// header checks the three keys that state what the file is: the minimum
// tool version, the format version and the project name.
type header struct {
	file string
	root *Node
	// tool is the version of the running starshift.
	tool  string
	diags Diagnostics
}

// minimumToolVersion checks the key minimum_tool_version. It returns the
// diagnostic that is reported alone when the running starshift is older
// than the file requires.
func (h *header) minimumToolVersion() *Diagnostic {
	e, ok := h.root.Entry(keyMinimumToolVersion)
	if !ok {
		return nil
	}
	const form = "the form MAJOR.MINOR or MAJOR.MINOR.PATCH, each part a decimal integer without leading zeros"
	text, ok := h.scalar(e, "a version of "+form)
	if !ok {
		return nil
	}
	required, ok := parseRelease(text)
	if !ok {
		h.report(SeverityError, codeValueInvalid, e, "the value is no version; required is "+form)
		return nil
	}
	running, ok := parseRunning(h.tool)
	if !ok {
		h.report(SeverityWarning, codeToolNotEvaluated, e, fmt.Sprintf(
			"this build of starshift has no release version (%s), so the minimum version %s is not checked", h.tool, required))
		return nil
	}
	if !running.before(required) {
		return nil
	}
	d := h.diagnostic(SeverityError, codeToolTooOld, e, fmt.Sprintf(
		"this file requires starshift %s or newer; the running version is %s", required, h.tool))
	d.Hint = fmt.Sprintf("upgrade starshift to %s or newer", required)
	return &d
}

// formatVersion checks the key version and returns the format version by
// whose rules the file is validated. A missing or invalid version is an
// error, and validation continues as for the newest supported version. A
// version that is newer than the supported ones is reported alone.
func (h *header) formatVersion() (int, *Diagnostic) {
	e, ok := h.root.Entry(keyVersion)
	if !ok {
		h.missing(keyVersion, fmt.Sprintf("add \"version: %d\"", FormatVersion))
		return FormatVersion, nil
	}
	accepted := fmt.Sprintf("the format version %d", FormatVersion)
	text, ok := h.scalar(e, "an integer: "+accepted)
	if !ok {
		return FormatVersion, nil
	}
	if !isInteger(text) {
		h.report(SeverityError, codeValueType, e, "the value is no integer; accepted is "+accepted)
		return FormatVersion, nil
	}
	// An integer beyond the range of int is larger than every supported
	// format version or smaller than the first one.
	number, err := strconv.Atoi(text)
	if (err != nil && !strings.HasPrefix(text, "-")) || number > FormatVersion {
		d := h.diagnostic(SeverityError, codeUnsupportedVersion, e, fmt.Sprintf(
			"the file has the format version %s; the newest format version that starshift %s supports is %d; a newer starshift is needed",
			text, h.tool, FormatVersion))
		d.Hint = "install a newer version of starshift"
		return FormatVersion, &d
	}
	if err != nil || number < 1 {
		h.report(SeverityError, codeValueInvalid, e, fmt.Sprintf("there is no format version %s; accepted is %s", text, accepted))
		return FormatVersion, nil
	}
	return number, nil
}

// project checks the key project and returns the project name, or an
// empty string when the file has no valid one.
func (h *header) project() string {
	e, ok := h.root.Entry(keyProject)
	if !ok {
		h.missing(keyProject, "add \"project: <name>\"")
		return ""
	}
	const accepted = "1 to 32 characters: lower-case letters a to z, digits and hyphens; " +
		"the name starts with a letter and ends with a letter or a digit"
	name, ok := h.scalar(e, "a string of "+accepted)
	if !ok {
		return ""
	}
	if !isName(name) {
		h.report(SeverityError, codeValueInvalid, e, "the project name is not valid; accepted are "+accepted)
		return ""
	}
	if name == reservedProjectName {
		h.report(SeverityError, codeValueInvalid, e, "the project name "+reservedProjectName+" is reserved")
		return ""
	}
	return name
}

// scalar returns the text of the scalar value of an entry. A map, a list
// and a null value are errors; accepted states what the key requires.
func (h *header) scalar(e Entry, accepted string) (string, bool) {
	if e.Value.Kind != KindScalar {
		h.report(SeverityError, codeValueType, e, "a map or a list is not accepted; required is "+accepted)
		return "", false
	}
	if isNull(e.Value) {
		h.report(SeverityError, codeValueType, e, "the key has no value; required is "+accepted)
		return "", false
	}
	return e.Value.Text, true
}

// missing reports a required key that the file does not hold. The
// position is that of the top-level map.
func (h *header) missing(key, hint string) {
	h.diags = append(h.diags, Diagnostic{
		Severity: SeverityError,
		Code:     codeKeyMissing,
		File:     h.file,
		Line:     h.root.Pos.Line,
		Column:   h.root.Pos.Column,
		Path:     key,
		Message:  "the required key is missing",
		Hint:     hint,
	})
}

// report collects a diagnostic about the value of an entry.
func (h *header) report(severity Severity, code string, e Entry, message string) {
	h.diags = append(h.diags, h.diagnostic(severity, code, e, message))
}

// diagnostic returns a diagnostic about the value of a top-level entry.
func (h *header) diagnostic(severity Severity, code string, e Entry, message string) Diagnostic {
	return Diagnostic{
		Severity: severity,
		Code:     code,
		File:     h.file,
		Line:     e.Value.Pos.Line,
		Column:   e.Value.Pos.Column,
		Path:     e.Key,
		Message:  message,
	}
}

// isNull reports whether a scalar is a null value: a key without a value,
// "~" or "null", written without quotes.
func isNull(n *Node) bool {
	if n.Style != StylePlain {
		return false
	}
	return n.Text == "" || n.Text == "~" || strings.EqualFold(n.Text, "null")
}

// isInteger reports whether text is an integer as a configuration writes
// it: decimal digits with an optional leading "-" and without leading
// zeros.
func isInteger(text string) bool {
	return isNumber(strings.TrimPrefix(text, "-"))
}

// isNumber reports whether text consists of decimal digits without a
// leading zero.
func isNumber(text string) bool {
	if text == "" || (len(text) > 1 && text[0] == '0') {
		return false
	}
	for i := range len(text) {
		if text[i] < '0' || text[i] > '9' {
			return false
		}
	}
	return true
}

// isName reports whether text is a name: 1 to 32 characters, lower-case
// letters a to z, digits and hyphens, starting with a letter and ending
// with a letter or a digit.
func isName(text string) bool {
	if text == "" || len(text) > maxProjectName {
		return false
	}
	for i := range len(text) {
		c := text[i]
		letter := c >= 'a' && c <= 'z'
		digit := c >= '0' && c <= '9'
		switch {
		case letter:
		case digit && i > 0:
		case c == '-' && i > 0 && i < len(text)-1:
		default:
			return false
		}
	}
	return true
}

// release is a version of starshift: MAJOR.MINOR.PATCH, and whether it is
// a pre-release of that version.
type release struct {
	major, minor, patch int
	prerelease          bool
}

// String returns the version without a pre-release part.
func (r release) String() string {
	return fmt.Sprintf("%d.%d.%d", r.major, r.minor, r.patch)
}

// before reports whether r has a lower precedence than other, by the rules
// of semantic versioning. other is no pre-release.
func (r release) before(other release) bool {
	switch {
	case r.major != other.major:
		return r.major < other.major
	case r.minor != other.minor:
		return r.minor < other.minor
	case r.patch != other.patch:
		return r.patch < other.patch
	default:
		return r.prerelease
	}
}

// parseRelease reads a version of the form MAJOR.MINOR or
// MAJOR.MINOR.PATCH. MAJOR.MINOR means MAJOR.MINOR.0.
func parseRelease(text string) (release, bool) {
	parts := strings.Split(text, ".")
	if len(parts) != 2 && len(parts) != 3 {
		return release{}, false
	}
	numbers := make([]int, 3)
	for i, part := range parts {
		if !isNumber(part) {
			return release{}, false
		}
		number, err := strconv.Atoi(part)
		if err != nil {
			return release{}, false
		}
		numbers[i] = number
	}
	return release{major: numbers[0], minor: numbers[1], patch: numbers[2]}, true
}

// parseRunning reads the version of the running starshift. It reports
// false for a development build and for a text that is no version: such a
// build cannot evaluate a minimum tool version.
func parseRunning(tool string) (release, bool) {
	if tool == version.Development {
		return release{}, false
	}
	core, _, _ := strings.Cut(tool, "+")
	core, pre, prerelease := strings.Cut(core, "-")
	if prerelease && pre == "" {
		return release{}, false
	}
	r, ok := parseRelease(core)
	if !ok || strings.Count(core, ".") != 2 {
		return release{}, false
	}
	r.prerelease = prerelease
	return r, true
}
