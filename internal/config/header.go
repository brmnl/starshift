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

// maxName is the largest number of characters of a name.
const maxName = 32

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
	report *report
	root   value
	// tool is the version of the running starshift.
	tool string
}

// minimumToolVersion checks the key minimum_tool_version. It returns the
// diagnostic that is reported alone when the running starshift is older
// than the file requires.
func (h *header) minimumToolVersion() *Diagnostic {
	e, ok := h.root.node.Entry(keyMinimumToolVersion)
	if !ok {
		return nil
	}
	v := h.root.member(e)
	const form = "the form MAJOR.MINOR or MAJOR.MINOR.PATCH, each part a decimal integer without leading zeros"
	if h.reference(v) {
		return nil
	}
	text, ok := h.report.text(v, "a version of "+form)
	if !ok {
		return nil
	}
	required, ok := parseRelease(text)
	if !ok {
		h.report.fault(codeValueInvalid, v, "the value is no version; required is "+form, "")
		return nil
	}
	running, ok := parseRunning(h.tool)
	if !ok {
		h.report.add(SeverityWarning, codeToolNotEvaluated, v, fmt.Sprintf(
			"this build of starshift has no release version (%s), so the minimum version%s is not checked", h.tool, literal(v, required.String())), "")
		return nil
	}
	if !running.before(required) {
		return nil
	}
	if v.node.unquoted() {
		d := h.report.diagnostic(SeverityError, codeToolTooOld, v, fmt.Sprintf(
			"this file requires a newer version of starshift than the running version %s", h.tool))
		d.Hint = "upgrade starshift to the version that the key states"
		return &d
	}
	d := h.report.diagnostic(SeverityError, codeToolTooOld, v, fmt.Sprintf(
		"this file requires starshift %s or newer; the running version is %s", required, h.tool))
	d.Hint = fmt.Sprintf("upgrade starshift to %s or newer", required)
	return &d
}

// formatVersion checks the key version and returns the format version by
// whose rules the file is validated. A missing or invalid version is an
// error, and validation continues as for the newest supported version. A
// version that is newer than the supported ones is reported alone.
func (h *header) formatVersion() (int, *Diagnostic) {
	e, ok := h.root.node.Entry(keyVersion)
	if !ok {
		h.missing(keyVersion, fmt.Sprintf("add \"version: %d\"", FormatVersion))
		return FormatVersion, nil
	}
	v := h.root.member(e)
	accepted := fmt.Sprintf("an integer: the format version %d", FormatVersion)
	if h.reference(v) {
		return FormatVersion, nil
	}
	text, ok := h.report.scalar(v, accepted)
	if !ok {
		return FormatVersion, nil
	}
	if fault := integerFault(text); fault != "" {
		h.report.mistyped(v, "integer", fault, accepted)
		return FormatVersion, nil
	}
	// An integer beyond the range of int is larger than every supported
	// format version or smaller than the first one.
	number, err := strconv.Atoi(text)
	if (err != nil && !strings.HasPrefix(text, "-")) || number > FormatVersion {
		what := "the format version " + text
		if v.node.unquoted() {
			what = "a newer format version"
		}
		d := h.report.diagnostic(SeverityError, codeUnsupportedVersion, v, fmt.Sprintf(
			"the file has %s; the newest format version that starshift %s supports is %d; a newer starshift is needed",
			what, h.tool, FormatVersion))
		d.Hint = "install a newer version of starshift"
		return FormatVersion, &d
	}
	if err != nil || number < 1 {
		h.report.fault(codeValueInvalid, v, fmt.Sprintf("the format version%s does not exist; accepted is the format version %d", literal(v, text), FormatVersion), "")
		return FormatVersion, nil
	}
	return number, nil
}

// literal returns the text of a value after a space, or an empty string
// for a value that no diagnostic quotes.
func literal(v value, text string) string {
	if v.node.unquoted() {
		return ""
	}
	return " " + text
}

// project checks the key project and returns the project name, or an
// empty string when the file has no valid one.
func (h *header) project() string {
	e, ok := h.root.node.Entry(keyProject)
	if !ok {
		h.missing(keyProject, "add \"project: <name>\"")
		return ""
	}
	v := h.root.member(e)
	if h.reference(v) {
		return ""
	}
	name, ok := h.report.text(v, "a string of "+nameRule)
	if !ok {
		return ""
	}
	if !isName(name) {
		h.report.fault(codeValueInvalid, v, "the project name is not valid; accepted are "+nameRule, "")
		return ""
	}
	if name == reservedProjectName {
		h.report.fault(codeValueInvalid, v, "the project name "+reservedProjectName+" is reserved", "")
		return ""
	}
	return name
}

// reference reports a variable reference in the value of one of the three
// keys. Their values are never substituted, and a "${" in them is an
// error.
func (h *header) reference(v value) bool {
	if v.node.Kind != KindScalar || !strings.Contains(v.node.Text, referenceStart) {
		return false
	}
	h.report.fault(codeVariableNotAllowed, v, "variable substitution is not allowed in "+v.name(), "write the value itself")
	return true
}

// missing reports a required key that the file does not hold. The
// position is that of the top-level map.
func (h *header) missing(key, hint string) {
	h.report.diags = append(h.report.diags, Diagnostic{
		Severity: SeverityError,
		Code:     codeKeyMissing,
		File:     h.report.file,
		Line:     h.root.node.Pos.Line,
		Column:   h.root.node.Pos.Column,
		Path:     key,
		Message:  "the required key is missing",
		Hint:     hint,
	})
}

// nameRule states what a name is.
const nameRule = "1 to 32 characters: lower-case letters a to z, digits and hyphens; " +
	"the name starts with a letter and ends with a letter or a digit"

// isName reports whether text is a name: 1 to 32 characters, lower-case
// letters a to z, digits and hyphens, starting with a letter and ending
// with a letter or a digit.
func isName(text string) bool {
	if text == "" || len(text) > maxName {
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
