package config

import (
	"slices"
	"strings"
)

// Setting is a value that an invocation gives one key of the configuration
// from outside the file: step 9 of the order of evaluation. Only a setting
// for which its owning document states a recognised environment variable
// or a command-line option has one, such as --working-tree for
// build.source. The value counts for the invocation; no file is changed.
type Setting struct {
	// Path holds the keys of the key path in the effective configuration,
	// such as "build" and "source". The key takes a scalar, and the map
	// that holds it is part of the effective configuration.
	Path []string
	// Text is the value, as the file writes a scalar of the key.
	Text string
	// Variable names the recognised environment variable that supplies
	// the value, and Option the command-line option. Exactly one of them
	// is set. A value of an option takes precedence over one of a
	// variable.
	Variable string
	Option   string
}

// SettingError reports a setting of an invocation that cannot be applied
// to the effective configuration. The command that built the setting
// reports it; it is no problem of the configuration file.
type SettingError struct {
	// Setting is the setting concerned.
	Setting Setting
	// Reason states what is wrong with it.
	Reason string
}

// Error returns the origin of the setting, its key path and the reason.
func (e *SettingError) Error() string {
	origin := e.Setting.Option
	if origin == "" {
		origin = e.Setting.Variable
	}
	return "the setting " + strings.Join(e.Setting.Path, ".") + " of " + origin + " cannot be applied: " + e.Reason
}

// apply returns the document with the settings of an invocation: those of
// recognised environment variables first, then those of command-line
// options, each in the order given, so that an option takes precedence
// over a variable. The value of a setting replaces that of its key, or is
// added, and the entry names the variable or the option. Nothing is
// changed in place.
func (d *defaulter) apply(document *Node, given []Setting) (*Node, error) {
	for _, ofOptions := range []bool{false, true} {
		for _, setting := range given {
			if (setting.Option != "") != ofOptions {
				continue
			}
			changed, reason := d.set(document, setting)
			if reason != "" {
				return nil, &SettingError{Setting: setting, Reason: reason}
			}
			document = changed
		}
	}
	return document, nil
}

// set returns the document with one setting, or the reason why the
// setting cannot be applied.
func (d *defaulter) set(document *Node, setting Setting) (changed *Node, reason string) {
	if (setting.Variable == "") == (setting.Option == "") {
		return nil, "it names not exactly one of a variable and an option"
	}
	if len(setting.Path) == 0 {
		return nil, "it names no key"
	}
	path := make([]segment, len(setting.Path))
	for i, key := range setting.Path {
		path[i] = segment{key: key}
	}
	f := d.formAt(path)
	if f == nil || !slices.ContainsFunc(f.alternatives(), (*form).isScalar) {
		return nil, "the index of keys has no key of that path that takes a scalar"
	}

	// The value is checked like a scalar of the file. Quotes do not decide
	// the type of a value, so the text is taken as a quoted scalar: a
	// string field then takes every word.
	supplied := &Node{Kind: KindScalar, Text: setting.Text, Style: StyleQuoted}
	holder := top(document)
	chain := []*Node{document}
	for _, key := range setting.Path[:len(setting.Path)-1] {
		next, found := holder.effective(key)
		if !found || next.node.Kind != KindMap {
			return nil, "the effective configuration holds no map at " + formatPath(append(holder.effectivePath(), segment{key: key}))
		}
		holder = next
		chain = append(chain, next.node)
	}
	last := setting.Path[len(setting.Path)-1]
	if f.narrow != nil {
		if narrowed := f.narrow(path); narrowed != nil {
			f = narrowed
		}
	}
	trial := &report{}
	(&structure{report: trial, schema: d.schema}).check(holder.member(Entry{Key: last, Value: supplied}), f)
	if len(trial.diags) > 0 {
		return nil, "the value is not accepted; required is " + f.requires()
	}

	// The maps on the way to the key are copied, from the key upwards.
	entry := Entry{Key: last, Value: supplied, Variable: setting.Variable, Option: setting.Option}
	for at := len(chain) - 1; at >= 0; at-- {
		copied := clone(chain[at])
		copied.Entries = slices.Clone(chain[at].Entries)
		if place := slices.IndexFunc(copied.Entries, func(e Entry) bool { return e.Key == entry.Key }); place >= 0 {
			copied.Entries[place] = entry
		} else {
			copied.Entries = append(copied.Entries, entry)
		}
		if at > 0 {
			// The map keeps the entry of the map above it, with its origin.
			above := chain[at-1]
			held, _ := above.Entry(setting.Path[at-1])
			held.Value = copied
			entry = held
		} else {
			document = copied
		}
	}
	return document, ""
}
