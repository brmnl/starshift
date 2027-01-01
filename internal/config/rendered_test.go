package config

import (
	"errors"
	"regexp"
	"slices"
	"testing"
)

// scalarsOf returns the texts of the scalars of a document, and its keys.
func scalarsOf(n *Node, texts, keys map[string]bool) {
	if n.Kind == KindScalar {
		texts[n.Text] = true
	}
	for _, e := range n.Entries {
		keys[e.Key] = true
		scalarsOf(e.Value, texts, keys)
	}
	for _, item := range n.Items {
		scalarsOf(item, texts, keys)
	}
}

// isFixedWord reports whether a word stands in the messages themselves,
// so that a message with it need not quote the value.
func isFixedWord(word string) bool {
	return slices.Contains([]string{"all", "auto", "binary", "check", "files", "internal", "off", "overlap", "release", "stop-first", "true", "false", "Cookie", "SIGKILL", "SYS_NICE"}, word)
}

// checkRendered validates a text as the output of a template. It expects
// the diagnostics of a plain file with the same content, at the same
// places, and none of them may quote a value.
func checkRendered(t *testing.T, text, environment string, set map[string]string, want Diagnostics) {
	t.Helper()
	source := Source{Name: testFile + templateSuffix, Template: true}
	root, _ := Parse(testFile, []byte(text))
	got, err := decodeAll(source, text, environment, set)
	if err != nil {
		t.Fatalf("validate the output of a template: got error %v, want diagnostics", err)
	}
	if len(got) != len(want) {
		t.Fatalf("diagnostics of the output of a template: got %v, want as many as for a plain file, %v", got, want)
	}
	texts, keys := map[string]bool{}, map[string]bool{}
	if root != nil {
		scalarsOf(root, texts, keys)
	}
	for i, d := range got {
		if d.File != source.Name+" (rendered)" || d.Code != want[i].Code || d.Line != want[i].Line || d.Column != want[i].Column || d.Path != want[i].Path {
			t.Errorf("diagnostic of the output of a template: got %q, want the code and the place of %q in the rendered file", d, want[i])
		}
		for value := range texts {
			if len(value) < 2 || keys[value] || isFixedWord(value) {
				continue
			}
			if regexp.MustCompile(`(^|[^\w.-])` + regexp.QuoteMeta(value) + `($|[^\w.-])`).MatchString(d.Message + " | " + d.Hint) {
				t.Errorf("diagnostic of the output of a template: got %q, want it without the value %q", d.Message+" | "+d.Hint, value)
			}
		}
	}
}

func decodeAll(source Source, text, environment string, set map[string]string) (Diagnostics, error) {
	cfg, err := decode(source, []byte(text), "1.4.0")
	var invalid *InvalidError
	if errors.As(err, &invalid) {
		return invalid.Diagnostics, nil
	}
	if err != nil || environment == "" {
		return nil, err
	}
	effective, err := cfg.Resolve(environment, variables(set))
	if errors.As(err, &invalid) {
		return invalid.Diagnostics, nil
	}
	if err != nil {
		return nil, err
	}
	return effective.Warnings, nil
}
