package config

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// codeKeyUnknown is the code of the diagnostic about a key that is not in
// the index of keys.
const codeKeyUnknown = "key.unknown"

// unknownKey is the message of that diagnostic.
const unknownKey = "unknown key"

// maxDistance is the largest number of characters by which an unknown key
// differs from the known key that is suggested for it.
const maxDistance = 2

// composeHint is added once to the diagnostics of a file that has no
// project name and holds top-level keys of Docker Compose.
const composeHint = "the file looks like a Docker Compose file, which is no configuration of starshift; " +
	"the documentation has a guide for the migration from Docker Compose"

// composeKeys returns the top-level keys of Docker Compose that no
// configuration of starshift has.
func composeKeys() []string {
	return []string{"name", "networks", "volumes", "configs"}
}

// structure checks a document against the index of keys: every key is in
// the index and stands where it is permitted, and every value has the type
// of its key and is within the allowed values, the range or the pattern
// that the owning requirement states. It reports everything that it finds.
//
// The document of a file is checked before the environments are merged:
// the base configuration and the entry of every environment. In an entry a
// null value removes a key and is no value to check. A scalar that the
// substitution changes, because it holds a variable reference or a "$$",
// is not checked there: its text is not the one that the key receives. It
// is checked in the effective configuration of the selected environment,
// after the substitution.
type structure struct {
	report *report
	schema *schema
	// effective is true for the effective configuration of an environment.
	// Only the scalars that the substitution changed are checked in it;
	// everything else was checked in the document of the file.
	effective bool
	// partial is true for the effective configuration of a file whose
	// structure is not valid. What the check of the file reported is not
	// reported again.
	partial bool
	// compose is true while the hint about Docker Compose is still to be
	// given.
	compose bool
	// visit is called for every key of the index that the document holds.
	// It is nil outside tests.
	visit func(k *key)
}

// file checks the document of a file: step 4 of the order of evaluation.
// root is the top-level map with its extension keys.
func (s *structure) file(root value) {
	_, hasProject := root.node.Entry(keyProject)
	s.compose = !hasProject
	s.mapping(root, s.schema.top)
}

// document checks the effective configuration of an environment after the
// substitution: the second part of step 6.
func (s *structure) document(root value, partial bool) {
	s.effective, s.partial = true, partial
	s.mapping(root, s.schema.top)
}

// seen notes that the document holds a key of the index.
func (s *structure) seen(f *form) {
	if s.visit != nil && f != nil && f.key != nil {
		s.visit(f.key)
	}
}

// value checks one value against the form of its key.
func (s *structure) value(v value, f *form) {
	s.seen(f)
	n := v.node
	switch {
	case f.kind == formAny:
		return
	case s.effective && n.invalid:
		// The check of the file reported the value.
		return
	case isNull(n):
		// In the entry of an environment a null value removes the key.
		// An effective configuration holds a null value only where the
		// merge has reported it.
		if s.effective || v.environment != "" {
			return
		}
	case n.Kind != KindScalar:
	case s.effective:
		if !n.substituted {
			return
		}
	case isDeferred(v):
		return
	}
	if f.narrow != nil {
		if narrowed := f.narrow(v.effectivePath()); narrowed != nil {
			f = narrowed
		}
	}
	first := len(s.report.diags)
	s.check(v, f)
	if len(s.report.diags) > first {
		s.mark(v, s.report.diags[first:])
	}
	if f.advice == "" {
		return
	}
	for i := first; i < len(s.report.diags); i++ {
		if d := &s.report.diags[i]; d.Code == codeValueType && d.Hint == "" {
			d.Hint = f.advice
		}
	}
}

// mark notes on a value that it is not of the form of its key, when one of
// the diagnostics concerns the value itself and not something inside it.
// The rules about the relationships of the configuration then leave the
// value out. The document of a file is marked while it is loaded, and a
// substituted scalar is the copy that the substitution made for one
// effective configuration, so no mark reaches a document that is in use.
func (s *structure) mark(v value, diags Diagnostics) {
	path := v.keyPath()
	for _, d := range diags {
		if d.Path == path && (d.Code == codeValueType || d.Code == codeValueInvalid) {
			v.node.invalid = true
			return
		}
	}
}

// isDeferred reports whether a scalar of the document of a file is checked
// after the substitution: it stands where variables are substituted, and
// it holds a variable reference or a "$$", so that the substitution
// changes its text.
func isDeferred(v value) bool {
	text := v.node.Text
	if !strings.Contains(text, referenceStart) && !strings.Contains(text, "$$") {
		return false
	}
	path := v.effectivePath()
	// The key confirm of an entry is no part of an effective
	// configuration, so its value is never substituted.
	if v.environment != "" && len(path) == 1 && path[0] == (segment{key: keyConfirm}) {
		return false
	}
	return !neverSubstituted(path)
}

// check reports what is wrong with a value that is to be checked.
func (s *structure) check(v value, f *form) {
	accepted := f.requires()
	switch n := v.node; {
	case isNull(n):
		s.missing(v, f, accepted)
	case n.Kind == KindMap:
		if m := f.alternative(formMap); m != nil {
			s.mapping(v, m)
		} else if reference := f.alternative(formReference); reference != nil {
			s.reference(v, reference, accepted)
		} else {
			s.report.wrongKind(v, accepted)
		}
	case n.Kind == KindList:
		if list := f.alternative(formList); list != nil {
			s.list(v, list)
		} else {
			s.report.wrongKind(v, accepted)
		}
	default:
		s.scalar(v, f, accepted)
	}
}

// missing reports a null value in the base configuration, with what
// stands for an empty value of the type of the key.
func (s *structure) missing(v value, f *form, accepted string) {
	switch {
	case f.alternative(formMap) != nil:
		s.report.noValue(v, accepted, "{}")
	case f.alternative(formList) != nil:
		s.report.noValue(v, accepted, "[]")
	case f.kind == formString && len(f.words) == 0 && f.rule == nil:
		s.report.text(v, accepted)
	default:
		s.report.noValue(v, accepted, "")
	}
}

// mapping checks the entries of a map: each key is one that the index
// lists for the map, a name where the map takes names, or an extension key
// where the map takes them.
func (s *structure) mapping(v value, f *form) {
	isTop := v.path == nil
	inEntry := v.isEntry()
	for _, e := range v.node.Entries {
		child := v.member(e)
		m := f.member(e.Key)
		switch {
		case m != nil && isTop && m.key != nil && m.key.early:
			// The header of the file was checked before the structure.
			s.seen(m)
		case m != nil && isTop && e.Key == keyEnvironments && !s.effective:
			s.environments(child, m)
		case m != nil:
			s.value(child, m)
		case f.extension != nil && strings.HasPrefix(e.Key, extensionPrefix):
			s.seen(f.extension)
		case f.named != nil:
			s.name(child, f)
			s.value(child, f.named)
		case inEntry && notPerEnvironment(e.Key) != "":
			// The declaration of the environments has reported the key.
		default:
			s.unknown(child, f, isTop)
		}
	}
	s.count(v, f, len(v.node.Entries))
}

// environments checks the entries of the environments. Their declaration
// was checked before: the names, that each entry is a map, and the keys
// that an entry cannot set.
func (s *structure) environments(v value, f *form) {
	s.seen(f)
	if v.node.Kind != KindMap || f.named == nil {
		return
	}
	for _, e := range v.node.Entries {
		entry := v.member(e)
		if entry.node.Kind != KindMap {
			continue
		}
		s.seen(f.named)
		s.mapping(entry, f.named)
	}
}

// name reports a key of a map of names that does not follow the rule of
// the names.
func (s *structure) name(v value, f *form) {
	names := f.names
	if s.effective || names == nil || names.accepts(v.name()) {
		return
	}
	if len(names.known) > 0 {
		s.report.faultKey(codeKeyUnknown, v, unknownKey+"; accepted is "+names.accepted, suggestion(v.name(), names.known))
		return
	}
	s.report.faultKey(codeKeyInvalid, v, "the key is not valid; required is "+names.accepted, "")
}

// unknown reports a key that the map does not take: a key that is not
// permitted where it stands, a key that is known under another name, or a
// key that is not in the index, with the closest key of the map as a
// suggestion.
func (s *structure) unknown(v value, f *form, isTop bool) {
	if s.effective {
		// The keys were checked in the document of the file.
		return
	}
	if refused, found := f.refused[v.name()]; found {
		s.report.faultKey(refused.code, v, refused.message, refused.hint)
		return
	}
	hint := suggestion(v.name(), f.memberNames())
	if isTop && s.compose && hint == "" && slices.Contains(composeKeys(), v.name()) {
		hint, s.compose = composeHint, false
	}
	s.report.faultKey(codeKeyUnknown, v, unknownKey, hint)
}

// list checks the number of items of a list and each item.
func (s *structure) list(v value, f *form) {
	s.count(v, f, len(v.node.Items))
	if f.element == nil {
		return
	}
	for i := range v.node.Items {
		s.value(v.item(i), f.element)
	}
}

// count reports a list or map whose number of items or entries is outside
// the range of its key.
func (s *structure) count(v value, f *form, number int) {
	if s.partial || (number >= f.least && (f.most == 0 || number <= f.most)) {
		return
	}
	what, units := "list", "entries"
	if f.kind == formMap {
		what = "map"
	}
	if number == 1 {
		units = "entry"
	}
	s.report.fault(codeValueInvalid, v, "the "+what+" has "+strconv.Itoa(number)+" "+units+"; required is "+f.requires(), "")
}

// reference checks a secret reference: a map with the one key secret,
// whose value is the name of a secret.
func (s *structure) reference(v value, f *form, accepted string) {
	entries := v.node.Entries
	if len(entries) != 1 || entries[0].Key != keySecret {
		s.report.fault(codeValueType, v, "the map is no secret reference; required is "+accepted, "")
		return
	}
	s.value(v.member(entries[0]), f.element)
}

// scalar checks a scalar against the forms that take one. Where several
// do, the value is of the first that takes it as it is; when none does,
// the diagnostic is that of the form that the text resembles.
func (s *structure) scalar(v value, f *form, accepted string) {
	var scalars []*form
	for _, alternative := range f.alternatives() {
		if alternative.isScalar() {
			scalars = append(scalars, alternative)
		}
	}
	switch len(scalars) {
	case 0:
		if len(v.node.Variables) > 0 {
			s.report.fault(codeValueType, v, subject(v, "value")+" is one scalar, which is not accepted; required is "+accepted, "")
			return
		}
		s.report.wrongKind(v, accepted)
	case 1:
		s.report.typed(v, scalars[0], accepted)
	default:
		for _, alternative := range scalars {
			trial := &report{file: s.report.file}
			if trial.typed(v, alternative, accepted); len(trial.diags) == 0 {
				return
			}
		}
		s.report.typed(v, resembled(scalars, v.node.Text), accepted)
	}
}

// resembled returns the form that a text resembles most: that of a boolean
// for true and false in any letter case, that of an integer for a text
// that starts like a number, and otherwise the last one, which is that of
// a string where there is one.
func resembled(scalars []*form, text string) *form {
	for _, f := range scalars {
		switch f.kind {
		case formBoolean:
			if strings.EqualFold(text, "true") || strings.EqualFold(text, "false") {
				return f
			}
		case formInteger:
			if text != "" && (isDecimalDigit(text[0]) || text[0] == '-' || text[0] == '+') {
				return f
			}
		case formString, formDecimal, formDuration, formSize, formMap, formList, formReference, formAny, formEither:
		}
	}
	return scalars[len(scalars)-1]
}

// typed reads a scalar with the reader of its type and reports a value
// outside the allowed values, the range or the pattern of its key.
func (r *report) typed(v value, f *form, accepted string) {
	switch f.kind {
	case formString:
		// A value that is written in quotes only, such as a file mode, is
		// reported with the quoted form to write. A value that a variable
		// supplies has no quotes of its own to check.
		if n := v.node; f.inQuotes && n.Kind == KindScalar && n.Style == StylePlain && len(n.Variables) == 0 && !isNull(n) {
			word, hint := n.Text, "write "+strconv.Quote(n.Text)
			if n.unquoted() {
				word, hint = "it", "the template function quote writes a value in quotes"
			}
			r.fault(codeValueType, v, "quote this value: without quotes, readers of YAML take "+word+" as a number, and not all as the same one; required is "+accepted, hint)
			return
		}
		// A word that a string field takes only in quotes is reported as
		// such where the key takes the word. Where it does not, quotes
		// would not help.
		if n := v.node; n.Style == StylePlain && len(n.Variables) == 0 && needsQuotes(n.Text) && !f.takes(n.Text) {
			r.unfit(v, accepted)
			return
		}
		text, ok := r.text(v, accepted)
		switch {
		case !ok || f.takes(text):
		case f.rule != nil && f.rule.why != nil && !v.node.unquoted():
			r.fault(codeValueInvalid, v, "the value is not accepted: "+f.rule.why(text)+"; required is "+accepted, "")
		default:
			r.unfit(v, accepted)
		}
	case formBoolean:
		value, ok := r.boolean(v, accepted)
		if ok && len(f.words) > 0 && !slices.Contains(f.words, strconv.FormatBool(value)) {
			r.unfit(v, accepted)
		}
	case formInteger:
		number, ok := r.integer(v, accepted)
		if ok && f.ranged && (number < f.low || (f.high != 0 && number > f.high)) {
			r.unfit(v, accepted)
		}
	case formDecimal:
		text, ok := r.decimal(v, accepted)
		if ok && f.rule != nil && !f.rule.accepts(text) {
			r.unfit(v, accepted)
		}
	case formDuration:
		d, ok := r.duration(v, f.span, accepted)
		if ok && f.wholeSeconds && d%time.Second != 0 {
			r.unfit(v, accepted)
		}
	case formSize:
		number, ok := r.size(v, accepted)
		if ok && f.ranged && (number < f.low || (f.high != 0 && number > f.high)) {
			r.unfit(v, accepted)
		}
	case formMap, formList, formReference, formAny, formEither:
	}
}

// unfit reports a value of the type of its key that is outside the allowed
// values, the range or the pattern. The message does not hold the value.
func (r *report) unfit(v value, accepted string) {
	r.fault(codeValueInvalid, v, subject(v, "value")+" is not accepted; required is "+accepted, "")
}

// suggestion returns the hint that names the known key which is closest to
// an unknown key, or an empty string when none differs by at most two
// characters. Of several keys at the same distance it names the first.
func suggestion(unknown string, known []string) string {
	best, bestDistance := "", maxDistance+1
	var rows []int
	for _, candidate := range known {
		if len(unknown)-len(candidate) > maxDistance || len(candidate)-len(unknown) > maxDistance {
			continue
		}
		if need := 2 * (len(candidate) + 1); len(rows) < need {
			rows = make([]int, need)
		}
		if d := distance(unknown, candidate, rows); d < bestDistance {
			best, bestDistance = candidate, d
		}
	}
	if best == "" {
		return ""
	}
	return "did you mean " + strconv.Quote(best) + "?"
}

// distance returns the number of characters that are inserted, removed or
// replaced to turn a into b. rows holds at least two rows of len(b)+1
// numbers for the computation.
func distance(a, b string, rows []int) int {
	width := len(b) + 1
	previous, current := rows[:width], rows[width:2*width]
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(a); i++ {
		current[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			current[j] = min(previous[j]+1, current[j-1]+1, previous[j-1]+cost)
		}
		previous, current = current, previous
	}
	return previous[len(b)]
}
