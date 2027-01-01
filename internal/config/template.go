package config

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"text/template"
	syntax "text/template/parse"
	"time"
	"unicode/utf8"
)

const (
	// renderTime is the time that the rendering of a template may take.
	renderTime = 5 * time.Second
	// maxRenderDepth is the number of levels to which the blocks and the
	// calls of a template may be nested while it is rendered. The
	// language itself bounds only the calls, and a program whose stack is
	// full is ended by its runtime, which no code can turn into an error.
	maxRenderDepth = 10000
	// templateName is the name of the template of the file inside the
	// template language, which puts it into its messages. Every template
	// of that name is the one of the file.
	templateName = "starshift template"
	// enterFunction and leaveFunction are the names of the functions that
	// count the depth. No template can call them: the names are not
	// defined when a template is parsed.
	enterFunction = "starshift_enter"
	leaveFunction = "starshift_leave"
)

// renderedSuffix marks the name of a template file in a diagnostic whose
// position is one in the rendered output.
const renderedSuffix = " (rendered)"

// shown returns the name of the file as the diagnostics about its content
// show it. For a template file that content is the rendered output.
func (s Source) shown() string {
	if s.Template {
		return s.Name + renderedSuffix
	}
	return s.Name
}

// rendering is the rendering of one template.
type rendering struct {
	// stop guards stopped and every call of lookup, so that nothing calls
	// lookup after the rendering was given up.
	stop    sync.Mutex
	stopped error
	lookup  func(name string) (value string, set bool)
	// sensitive holds the values of variables with a sensitive name that
	// the template read.
	sensitive []string

	out   strings.Builder
	depth int
}

// limitError is the error of a limit on rendering.
type limitError struct {
	code    string
	message string
	// line is the line of the template, or zero.
	line int
}

func (e *limitError) Error() string { return e.message }

// failure is an error that a function of a template returns. Its text
// says everything, so that the place inside the template language is left
// out of the message.
type failure string

func (f failure) Error() string { return string(f) }

// render renders the text of a template file (CFG-019 to CFG-022) and
// returns the output with the values of sensitive variables that the
// template read. An error of the template is a diagnostic; err is that of
// a context that ended.
//
// The template runs in this process, without any function that reaches a
// file, the network or another program. It is given up when limit has
// passed. The language has no way to end a running template from outside,
// so what is still running then is ended with the process; it can write
// no more output and read no more variables.
func render(ctx context.Context, file, text string, lookup func(name string) (value string, set bool), limit time.Duration) (output string, sensitive []string, problem *Diagnostic, err error) {
	if lookup == nil {
		lookup = func(string) (string, bool) { return "", false }
	}
	r := &rendering{lookup: lookup}
	done := make(chan error, 1)
	go func() {
		done <- r.run(text)
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case err = <-done:
	case <-timer.C:
		err = &limitError{code: codeLimitRenderTime, message: fmt.Sprintf("rendering the template took longer than the limit of %s", limit)}
		r.end(err)
	case <-ctx.Done():
		r.end(ctx.Err())
		return "", nil, nil, ctx.Err()
	}
	if err != nil {
		d := templateProblem(file, err)
		return "", nil, &d, nil
	}
	return r.out.String(), r.sensitive, nil, nil
}

// end makes every function that reads a variable and every further output
// of the template fail.
func (r *rendering) end(reason error) {
	r.stop.Lock()
	defer r.stop.Unlock()
	r.stopped = reason
}

// Write takes output of the template.
func (r *rendering) Write(p []byte) (int, error) {
	r.stop.Lock()
	defer r.stop.Unlock()
	if r.stopped != nil {
		return 0, r.stopped
	}
	if r.out.Len()+len(p) > maxSize {
		return 0, &limitError{code: codeLimitSize, message: "the rendered output is larger than the limit of 1 MiB on a configuration"}
	}
	return r.out.Write(p)
}

// run parses and renders the template.
func (r *rendering) run(text string) (err error) {
	defer func() {
		// The template language turns a panic of a function into an error.
		// One of its own would end the program without a message.
		if p := recover(); p != nil {
			err = failure(fmt.Sprintf("the template cannot be rendered: %v", p))
		}
	}()
	// The functions that a template may call are given to the parser
	// alone: the method Parse of a template would add every built-in function.
	functions := r.functions()
	known := map[string]any{"and": true, "or": true, "not": true, "eq": true, "ne": true, "lt": true, "le": true, "gt": true, "ge": true, "len": true, "index": true}
	for name := range functions {
		known[name] = true
	}
	trees, err := syntax.Parse(templateName, text, "{{", "}}", known)
	if err != nil {
		return err
	}
	functions[enterFunction], functions[leaveFunction] = r.enter, r.leave
	root := template.New(templateName).Funcs(functions)
	for name, tree := range trees {
		if tree.Root == nil {
			continue
		}
		if err := count(tree, text); err != nil {
			return err
		}
		if _, err := root.AddParseTree(name, tree); err != nil {
			return err
		}
	}
	return root.Execute(r, nil)
}

// enter counts the levels of a template that starts, and leave those of
// one that ended. Neither writes anything.
func (r *rendering) enter(levels, line int) (string, error) {
	r.depth += levels
	if r.depth > maxRenderDepth {
		return "", depthExceeded(line)
	}
	return "", nil
}

func (r *rendering) leave(levels int) string {
	r.depth -= levels
	return ""
}

func depthExceeded(line int) error {
	return &limitError{code: codeLimitRenderDepth, line: line, message: "the template is nested deeper than the limit of 10,000 levels, calls of a template by itself included"}
}

// count puts the calls of enter and leave around the body of a template.
func count(tree *syntax.Tree, text string) error {
	line := 1 + strings.Count(text[:min(int(tree.Root.Pos), len(text))], "\n")
	levels := 1 + nesting(tree.Root)
	if levels > maxRenderDepth {
		return depthExceeded(line)
	}
	calls, err := syntax.Parse(templateName, fmt.Sprintf("{{%s %d %d}}{{%s %d}}", enterFunction, levels, line, leaveFunction, levels), "{{", "}}",
		map[string]any{enterFunction: true, leaveFunction: true})
	if err != nil {
		return err
	}
	added := calls[templateName].Root.Nodes
	nodes := append([]syntax.Node{added[0]}, tree.Root.Nodes...)
	tree.Root.Nodes = append(nodes, added[1])
	return nil
}

// nesting returns the number of levels to which the blocks of a template
// are nested.
func nesting(list *syntax.ListNode) int {
	if list == nil {
		return 0
	}
	deepest := 0
	for _, node := range list.Nodes {
		var branch *syntax.BranchNode
		switch n := node.(type) {
		case *syntax.IfNode:
			branch = &n.BranchNode
		case *syntax.RangeNode:
			branch = &n.BranchNode
		case *syntax.WithNode:
			branch = &n.BranchNode
		default:
			continue
		}
		deepest = max(deepest, 1+nesting(branch.List), 1+nesting(branch.ElseList))
	}
	return deepest
}

// templatePlace matches the place at the start of a message of the template
// language: the name of the template, the line and, for an error of the
// rendering, the column.
var templatePlace = regexp.MustCompile(`^template: ` + templateName + `:([0-9]+):(?:([0-9]+):)? `)

// templateProblem returns the diagnostic of an error in a template file.
// Its position is one in the template (CFG-022). The message can hold
// what the template read from an environment variable: the caller, which
// knows the values, removes them.
func templateProblem(file string, err error) Diagnostic {
	var limit *limitError
	if errors.As(err, &limit) {
		return Diagnostic{Severity: SeverityError, Code: limit.code, File: file, Line: limit.line, Message: limit.message}
	}
	d := Diagnostic{Severity: SeverityError, Code: codeTemplate, File: file, Message: err.Error()}
	if at := templatePlace.FindStringSubmatch(d.Message); at != nil {
		d.Message = d.Message[len(at[0]):]
		// The expression matches digits only. A number that is too large
		// gives no position.
		d.Line, _ = strconv.Atoi(at[1])
		if at[2] != "" {
			// The language counts the bytes before the action.
			column, _ := strconv.Atoi(at[2])
			d.Column = column + 1
		}
	}
	d.Message = strings.ReplaceAll(d.Message, templateName+":", "line ")
	var own failure
	if errors.As(err, &own) {
		d.Message = own.Error()
	}
	return d
}

// variable returns the value of an environment variable for a template.
func (r *rendering) variable(name string) (value string, set bool, err error) {
	r.stop.Lock()
	defer r.stop.Unlock()
	if r.stopped != nil {
		return "", false, r.stopped
	}
	value, set = r.lookup(name)
	if !set {
		return "", false, nil
	}
	if !utf8.ValidString(value) {
		return "", false, failure("the value of the variable " + name + " is not valid UTF-8")
	}
	if isSensitive(name) {
		r.sensitive = append(r.sensitive, value)
	}
	return value, true, nil
}
