package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

// Parse reads the text of a configuration file as one YAML document within
// the accepted subset and the limits on size and structure, and expands its
// aliases and merge keys. file is the name that the diagnostics carry.
//
// Parse returns the top-level map and the diagnostics in the order of the
// file. A problem that leaves no usable document is reported alone, and the
// map is then nil: an invalid encoding, a syntax error, a directive, no
// document or more than one, a top level that is no map, an alias to the
// value that contains it, and an exceeded limit. Every other problem is
// collected as an error, and the entry concerned is left out of the map: a
// duplicate key keeps its first entry, and a tag is ignored.
//
// Parse starts no program, opens no file and no connection.
func Parse(file string, data []byte) (*Node, Diagnostics) {
	return parse(file, data, false)
}

// parse is Parse for the text of a file or, with rendered, for the output
// of a template. No diagnostic quotes a value of the latter.
func parse(file string, data []byte, rendered bool) (*Node, Diagnostics) {
	b := &builder{
		file:     file,
		rendered: rendered,
		done:     map[*yaml.Node]*Node{},
		open:     map[*yaml.Node]bool{},
	}
	root := b.document(data)
	if b.stop != nil {
		return nil, Diagnostics{*b.stop}
	}
	b.diags.sortByPosition()
	return root, b.diags
}

// builder turns the node tree of the YAML library into the document. It
// counts what the limits bound and collects the diagnostics.
type builder struct {
	file string
	// rendered states that the text is the output of a template.
	rendered bool

	diags Diagnostics
	// stop is the problem that ended the work. Nothing is built after it
	// is set.
	stop *Diagnostic

	anchors int
	aliases int
	values  int

	// done holds the value of every anchored node that is complete, and
	// open the anchored nodes whose content is being built.
	done map[*yaml.Node]*Node
	open map[*yaml.Node]bool

	path []segment
}

// document checks the text and builds the top-level map.
func (b *builder) document(data []byte) *Node {
	if len(data) > maxSize {
		b.fail(sizeExceeded(b.file, int64(len(data))))
		return nil
	}
	if at, found := invalidUTF8(data); found {
		b.fail(b.diagnostic(codeEncoding, at, "the file is not valid UTF-8: an invalid byte sequence starts here"))
		return nil
	}
	if at, found := leadingDirective(data); found {
		b.fail(b.directive(at))
		return nil
	}

	stream, deep, err := compose(data)
	if err != nil {
		b.fail(b.loadError(err, deep))
		return nil
	}
	if stream.directive != nil {
		b.fail(b.directive(*stream.directive))
		return nil
	}
	switch len(stream.documents) {
	case 0:
		b.fail(b.diagnostic(codeNoDocument, Position{}, "the file holds no YAML document; a configuration is one map"))
		return nil
	case 1:
	default:
		b.fail(b.diagnostic(codeSecondDocument, position(stream.documents[1]),
			"a second YAML document starts here; a configuration file holds exactly one document"))
		return nil
	}

	document := stream.documents[0]
	if len(document.Content) != 1 {
		b.fail(b.diagnostic(codeSyntax, position(document), "YAML syntax error: the document has no single top-level value"))
		return nil
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		b.fail(b.diagnostic(codeTopLevel, position(root), "the top level of a configuration file must be a map"))
		return nil
	}
	b.census(root)
	return b.value(root, 1)
}

// stream is what the YAML library read: at most the first two documents,
// and the place of a directive when one was found.
type stream struct {
	documents []*yaml.Node
	directive *Position
}

// depthGuard stops the YAML library as soon as flow collections or block
// indentation nest deeper than the limit. Each of the two counts is at most
// the nesting depth of the document, so the guard never stops a document
// within the limit. The exact depth is checked when the document is built.
type depthGuard struct {
	exceeded bool
}

// CheckDepth implements yaml.LoaderLimitsPlugin.
func (g *depthGuard) CheckDepth(depth int, _ *yaml.DepthContext) error {
	if depth > maxDepth {
		g.exceeded = true
		return errors.New("nested deeper than " + strconv.Itoa(maxDepth) + " levels")
	}
	return nil
}

// CheckAlias implements yaml.LoaderLimitsPlugin. The library calls it only
// when it expands aliases into Go values, which loading into nodes never
// does.
func (g *depthGuard) CheckAlias(int, int) error {
	return nil
}

// compose runs the YAML library on the text. deep reports that the error
// comes from the depth guard.
func compose(data []byte) (result stream, deep bool, err error) {
	guard := &depthGuard{}
	// The library reports its own faults by a panic. The text comes from a
	// file of the project, so such a fault is reported like a text that
	// cannot be parsed and never ends the process.
	defer func() {
		if r := recover(); r != nil {
			result, deep, err = stream{}, false, fmt.Errorf("the YAML parser failed: %v", r)
		}
	}()

	loader, err := yaml.NewLoader(bytes.NewReader(data), yaml.WithStreamNodes(), yaml.WithPlugin(guard))
	if err != nil {
		return stream{}, false, err
	}
	for len(result.documents) < 2 {
		var node yaml.Node
		err := loader.Load(&node)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return stream{}, guard.exceeded, err
		}
		switch node.Kind {
		case yaml.StreamNode:
			if result.directive == nil && node.Stream != nil &&
				(node.Stream.Version != nil || len(node.Stream.TagDirectives) > 0) {
				at := position(&node)
				result.directive = &at
			}
		case yaml.DocumentNode:
			result.documents = append(result.documents, &node)
		default:
		}
	}
	return result, false, nil
}

// loadError turns an error of the YAML library into a diagnostic.
func (b *builder) loadError(err error, deep bool) Diagnostic {
	var at Position
	message := err.Error()
	var failure *yaml.LoadError
	if errors.As(err, &failure) {
		at = Position{Line: failure.Mark.Line, Column: failure.Mark.Column}
		message = failure.Message
		if failure.ContextMsg != "" {
			message += " " + failure.ContextMsg
		}
	}
	if deep {
		return b.depthExceeded(at)
	}
	return b.diagnostic(codeSyntax, at, "YAML syntax error: "+message)
}

// census counts the anchors and the alias references of the document in
// the order of the file.
func (b *builder) census(y *yaml.Node) {
	if b.stop != nil {
		return
	}
	if y.Anchor != "" {
		b.anchors++
		if b.anchors > maxAnchors {
			b.fail(b.diagnostic(codeLimitAnchors, position(y), "the document has more anchors than the limit of 100"))
			return
		}
	}
	if y.Kind == yaml.AliasNode {
		b.aliases++
		if b.aliases > maxAliases {
			b.fail(b.diagnostic(codeLimitAliases, position(y),
				"the document has more alias references than the limit of 1,000, those of merge keys included"))
		}
		return
	}
	for _, child := range y.Content {
		b.census(child)
	}
}

// value builds the value that y stands for. depth is the level that the
// value has if it is a map or a list. The result is nil when the work was
// stopped.
func (b *builder) value(y *yaml.Node, depth int) *Node {
	if b.stop != nil {
		return nil
	}
	if y.Kind == yaml.AliasNode {
		return b.alias(y, depth)
	}
	b.tag(y)
	if y.Anchor != "" {
		b.open[y] = true
	}
	var n *Node
	switch y.Kind {
	case yaml.ScalarNode:
		n = b.scalar(y)
	case yaml.MappingNode:
		n = b.mapping(y, depth)
	case yaml.SequenceNode:
		n = b.list(y, depth)
	default:
		b.fail(b.diagnostic(codeSyntax, position(y), "YAML syntax error: a value is neither a scalar, a map nor a list"))
	}
	if y.Anchor != "" {
		delete(b.open, y)
		if n != nil {
			b.done[y] = n
		}
	}
	return n
}

func (b *builder) scalar(y *yaml.Node) *Node {
	if !b.count(1, position(y)) {
		return nil
	}
	n := &Node{Kind: KindScalar, Pos: position(y), Text: y.Value, Style: StylePlain, rendered: b.rendered, size: 1}
	switch {
	case y.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle) != 0:
		n.Style = StyleQuoted
	case y.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
		n.Style = StyleBlock
	}
	return n
}

// mergeKeyName is the merge key. Only a plain scalar is one: a quoted "<<"
// is an ordinary key.
const mergeKeyName = "<<"

// members is what is known about a map while it is built: the place of
// every key that it holds, and its merge key.
type members struct {
	keys     map[string]Position
	merge    *yaml.Node
	mergeKey Position
}

func (b *builder) mapping(y *yaml.Node, depth int) *Node {
	if !b.enter(y, depth) {
		return nil
	}
	n := &Node{Kind: KindMap, Pos: position(y), rendered: b.rendered, size: 1, height: 1}
	m := &members{keys: make(map[string]Position, len(y.Content)/2)}
	for i := 0; i+1 < len(y.Content); i += 2 {
		k, v := y.Content[i], y.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			message := "a map or a list cannot be a key; a key is a scalar"
			if k.Kind == yaml.AliasNode {
				message = "an alias cannot be a key; a key is a scalar"
			}
			b.report(b.problem(codeKey, position(k), message))
			if b.value(v, depth+1) == nil {
				return nil
			}
			continue
		}
		b.push(segment{key: k.Value})
		child := b.entry(m, k, v, depth)
		b.pop()
		if b.stop != nil {
			return nil
		}
		if child != nil {
			n.add(Entry{Key: k.Value, KeyPos: position(k), Value: child})
		}
	}
	if m.merge != nil {
		b.push(segment{key: mergeKeyName})
		b.merge(n, m, depth)
		b.pop()
		if b.stop != nil {
			return nil
		}
	}
	return n
}

// entry handles one scalar key of a map and its value. It returns the
// value of an entry of the map, and nil for a merge key and for an entry
// that is reported and left out. The value of an entry that is left out is
// built all the same: it counts as a value of the document, its own
// problems are reported, and its anchors can be referred to.
func (b *builder) entry(m *members, k, v *yaml.Node, depth int) *Node {
	b.tag(k)
	plain := k.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) == 0
	if plain && k.Value == mergeKeyName {
		if m.merge != nil {
			b.report(b.problem(codeMergeKey, position(k),
				fmt.Sprintf("a map holds at most one merge key; another one is on line %d", m.mergeKey.Line)))
			b.value(v, depth+1)
			return nil
		}
		m.merge, m.mergeKey = v, position(k)
		return nil
	}
	if first, duplicate := m.keys[k.Value]; duplicate {
		b.report(b.problem(codeDuplicateKey, position(k),
			fmt.Sprintf("duplicate key: %s is defined on line %d and again on line %d", strconv.Quote(k.Value), first.Line, k.Line)))
		b.value(v, depth+1)
		return nil
	}
	m.keys[k.Value] = position(k)
	return b.value(v, depth+1)
}

// merge copies into n the entries of the maps that the value of its merge
// key refers to. A key that n holds already is kept, so a key written in
// the map takes precedence over a merged one, and an earlier map of a list
// over a later one. The copy is not recursive.
func (b *builder) merge(n *Node, m *members, depth int) {
	const accepted = "the value of a merge key is an alias to a map or a list of aliases to maps"
	var sources []*yaml.Node
	switch m.merge.Kind {
	case yaml.AliasNode:
		sources = append(sources, m.merge)
	case yaml.SequenceNode:
		b.tag(m.merge)
		for _, item := range m.merge.Content {
			if item.Kind == yaml.AliasNode {
				sources = append(sources, item)
				continue
			}
			b.report(b.problem(codeMergeKey, position(item), accepted))
			if b.value(item, depth+2) == nil {
				return
			}
		}
	default:
		b.report(b.problem(codeMergeKey, position(m.merge), accepted))
		b.value(m.merge, depth+1)
		return
	}
	// A map that is named twice adds nothing the second time. Skipping it
	// keeps the work in proportion to what the limits allow.
	merged := map[*Node]bool{}
	for _, source := range sources {
		at := position(source)
		target := b.target(source, depth+1)
		if target == nil {
			return
		}
		if target.Kind != KindMap {
			b.report(b.problem(codeMergeKey, at, accepted))
			continue
		}
		if merged[target] {
			continue
		}
		merged[target] = true
		for _, e := range target.Entries {
			if _, held := m.keys[e.Key]; held {
				continue
			}
			m.keys[e.Key] = e.KeyPos
			if depth+e.Value.height > maxDepth {
				b.fail(b.depthExceeded(at))
				return
			}
			if !b.count(e.Value.size, at) {
				return
			}
			n.add(Entry{Key: e.Key, KeyPos: e.KeyPos, Value: e.Value, Merge: at, Anchor: target.Pos})
		}
	}
}

func (b *builder) list(y *yaml.Node, depth int) *Node {
	if !b.enter(y, depth) {
		return nil
	}
	n := &Node{Kind: KindList, Pos: position(y), rendered: b.rendered, size: 1, height: 1}
	for i, item := range y.Content {
		b.push(segment{index: i, isIndex: true})
		child := b.value(item, depth+1)
		b.pop()
		if child == nil {
			return nil
		}
		n.Items = append(n.Items, child)
		n.grow(child)
	}
	return n
}

// alias builds the value that the alias y stands for. The value shares its
// content with the anchored value: the limits are checked with the size
// and the height of that value, and nothing is copied.
func (b *builder) alias(y *yaml.Node, depth int) *Node {
	target := b.target(y, depth)
	if target == nil {
		return nil
	}
	if target.height > 0 && depth+target.height-1 > maxDepth {
		b.fail(b.depthExceeded(position(y)))
		return nil
	}
	if !b.count(target.size, position(y)) {
		return nil
	}
	n := *target
	n.Pos = position(y)
	n.Anchor = target.Pos
	return &n
}

// target returns the value of the anchor that the alias y refers to. The
// YAML library has resolved the name: an anchor that is not defined before
// the alias is a syntax error.
func (b *builder) target(y *yaml.Node, depth int) *Node {
	anchored := y.Alias
	if anchored == nil {
		b.fail(b.diagnostic(codeSyntax, position(y), "YAML syntax error: the alias refers to no anchor"))
		return nil
	}
	if b.open[anchored] {
		b.fail(b.problem(codeAlias, position(y), "the alias refers to the value that contains it"))
		return nil
	}
	if n, built := b.done[anchored]; built {
		return n
	}
	// The anchor is on a key or inside a key, or on the list of a merge
	// key. Its value is built here. What it holds counts where an alias
	// stands for it, and its own problems are not reported a second time.
	values, diags := b.values, len(b.diags)
	n := b.value(anchored, depth)
	b.values, b.diags = values, b.diags[:diags]
	return n
}

// tag reports an explicit tag.
func (b *builder) tag(y *yaml.Node) {
	if y.Style&yaml.TaggedStyle == 0 && y.Tag != "!" {
		return
	}
	d := b.problem(codeTag, position(y), "the explicit tag "+y.Tag+" is not accepted; the type of a value follows from its key")
	d.Hint = "remove the tag"
	b.report(d)
}

// enter counts a map or a list at the given level.
func (b *builder) enter(y *yaml.Node, depth int) bool {
	if depth > maxDepth {
		b.fail(b.depthExceeded(position(y)))
		return false
	}
	return b.count(1, position(y))
}

// count adds n values to the document. It reports false when the limit on
// values is exceeded.
func (b *builder) count(n int, at Position) bool {
	b.values += n
	if b.values > maxValues {
		b.fail(b.diagnostic(codeLimitValues, at,
			"the document has more values than the limit of 100,000 after the expansion of aliases and merge keys"))
		return false
	}
	return true
}

// sizeExceeded returns the diagnostic for a file of the given size in
// bytes, which is larger than the limit.
func sizeExceeded(file string, size int64) Diagnostic {
	return Diagnostic{
		Severity: SeverityError,
		Code:     codeLimitSize,
		File:     file,
		Message:  fmt.Sprintf("the file has %d bytes; the limit on the size of a configuration file is 1 MiB", size),
	}
}

func (b *builder) depthExceeded(at Position) Diagnostic {
	return b.diagnostic(codeLimitDepth, at, "maps and lists are nested deeper than the limit of 32 levels")
}

func (b *builder) directive(at Position) Diagnostic {
	d := b.diagnostic(codeDirective, at, "directives such as %YAML and %TAG are not accepted")
	d.Hint = "remove the line"
	return d
}

// diagnostic returns an error about the file as a whole.
func (b *builder) diagnostic(code string, at Position, message string) Diagnostic {
	return Diagnostic{
		Severity: SeverityError,
		Code:     code,
		File:     b.file,
		Line:     at.Line,
		Column:   at.Column,
		Message:  message,
	}
}

// problem returns an error about the key or value that is being built.
func (b *builder) problem(code string, at Position, message string) Diagnostic {
	d := b.diagnostic(code, at, message)
	d.Path = b.keyPath()
	return d
}

// report collects a problem that leaves the rest of the document usable.
func (b *builder) report(d Diagnostic) {
	b.diags = append(b.diags, d)
}

// fail records the problem that ends the work. Only the first one counts.
func (b *builder) fail(d Diagnostic) {
	if b.stop == nil {
		b.stop = &d
	}
}

func (b *builder) push(s segment) {
	b.path = append(b.path, s)
}

func (b *builder) pop() {
	b.path = b.path[:len(b.path)-1]
}

// keyPath returns the key path of the value that is being built, such as
// "services.web.command[1]".
func (b *builder) keyPath() string {
	return formatPath(b.path)
}

func position(y *yaml.Node) Position {
	return Position{Line: y.Line, Column: y.Column}
}

// invalidUTF8 returns the place of the first byte sequence that is not
// valid UTF-8.
func invalidUTF8(data []byte) (Position, bool) {
	if utf8.Valid(data) {
		return Position{}, false
	}
	at := Position{Line: 1, Column: 1}
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			return at, true
		}
		if r == '\n' {
			at.Line++
			at.Column = 1
		} else {
			at.Column++
		}
		data = data[size:]
	}
	return Position{}, false
}

// leadingDirective returns the place of a directive before the first
// document. Only empty lines and comment lines can come before one, and a
// "%" at the start of such a line always starts a directive.
func leadingDirective(data []byte) (Position, bool) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	for line := 1; len(data) > 0; line++ {
		text, rest := data, []byte(nil)
		if end := bytes.IndexAny(data, "\r\n"); end >= 0 {
			text, rest = data[:end], data[end+1:]
			if data[end] == '\r' && len(rest) > 0 && rest[0] == '\n' {
				rest = rest[1:]
			}
		}
		if len(text) > 0 && text[0] == '%' {
			return Position{Line: line, Column: 1}, true
		}
		if content := bytes.TrimLeft(text, " \t"); len(content) > 0 && content[0] != '#' {
			return Position{}, false
		}
		data = rest
	}
	return Position{}, false
}
