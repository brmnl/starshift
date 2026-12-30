package config

import (
	"fmt"
	"strconv"
	"strings"
)

// segment is one step of a key path: a key, or an index of a list.
type segment struct {
	key     string
	index   int
	isIndex bool
}

// formatPath writes a key path, such as "services.web.command[1]".
func formatPath(segments []segment) string {
	var path strings.Builder
	for _, s := range segments {
		if s.isIndex {
			path.WriteString("[" + strconv.Itoa(s.index) + "]")
			continue
		}
		if path.Len() > 0 {
			path.WriteByte('.')
		}
		path.WriteString(s.key)
	}
	return path.String()
}

// step is one segment of the key path of a value, linked to the segments
// before it. A path is never changed, so values share the steps above them.
type step struct {
	parent *step
	segment
}

// segments returns the path from the top-level map down to s.
func (s *step) segments() []segment {
	length := 0
	for at := s; at != nil; at = at.parent {
		length++
	}
	segments := make([]segment, length)
	for at := s; at != nil; at = at.parent {
		length--
		segments[length] = at.segment
	}
	return segments
}

// value is a value of a document together with its place: its key path
// and, for a value that was reached through an alias, that alias and the
// anchor it refers to. Checks walk a document from top through member and
// item, and name the value in their diagnostics.
type value struct {
	node *Node
	path *step
	// alias is the place of the outermost alias through which the value
	// was reached, and anchor the place of the anchored value that this
	// alias refers to. Both are zero for a value that is written in place.
	alias  Position
	anchor Position
}

// top returns the top-level map of a document as a value.
func top(root *Node) value {
	return value{node: root}
}

// member returns the value of an entry of the map v.
func (v value) member(e Entry) value {
	child := value{
		node:   e.Value,
		path:   &step{parent: v.path, segment: segment{key: e.Key}},
		alias:  v.alias,
		anchor: v.anchor,
	}
	if child.alias == (Position{}) {
		child.alias, child.anchor = e.Merge, e.Anchor
	}
	child.reached()
	return child
}

// item returns the value of the item with the given index of the list v.
func (v value) item(index int) value {
	child := value{
		node:   v.node.Items[index],
		path:   &step{parent: v.path, segment: segment{index: index, isIndex: true}},
		alias:  v.alias,
		anchor: v.anchor,
	}
	child.reached()
	return child
}

// reached notes the alias that v itself stands for, unless v was reached
// through an alias further out.
func (v *value) reached() {
	if v.alias == (Position{}) && v.node.Anchor != (Position{}) {
		v.alias, v.anchor = v.node.Pos, v.node.Anchor
	}
}

// keyPath returns the key path of the value, such as
// "services.web.health.interval".
func (v value) keyPath() string {
	return formatPath(v.path.segments())
}

// inList reports whether the value is an item of a list.
func (v value) inList() bool {
	return v.path != nil && v.path.isIndex
}

// name returns the key that holds the value, or an empty string for an item
// of a list and for the top-level map.
func (v value) name() string {
	if v.path == nil || v.path.isIndex {
		return ""
	}
	return v.path.key
}

// report collects the diagnostics about the values of one file.
type report struct {
	file  string
	diags Diagnostics
}

// add collects a diagnostic about a value.
func (r *report) add(severity Severity, code string, v value, message, hint string) {
	d := r.diagnostic(severity, code, v, message)
	d.Hint = hint
	r.diags = append(r.diags, d)
}

// fault collects an error about a value.
func (r *report) fault(code string, v value, message, hint string) {
	r.add(SeverityError, code, v, message, hint)
}

// diagnostic returns a diagnostic about a value. Its position is that of
// the value. For a value that was reached through an alias it is the
// position of the alias, and the message names the line of the alias, the
// line of the anchor and the line on which the value is written.
func (r *report) diagnostic(severity Severity, code string, v value, message string) Diagnostic {
	at := v.node.Pos
	if v.alias != (Position{}) {
		at = v.alias
		message += fmt.Sprintf("; the alias on line %d refers to the anchor on line %d", v.alias.Line, v.anchor.Line)
		if written := v.node.Pos; written != v.alias {
			message += fmt.Sprintf(", and the value is written on line %d", written.Line)
		}
	}
	return Diagnostic{
		Severity: severity,
		Code:     code,
		File:     r.file,
		Line:     at.Line,
		Column:   at.Column,
		Path:     v.keyPath(),
		Message:  message,
	}
}
