package config

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// Alias is one entry of the key aliases: a name for the arguments of one
// starshift command line.
type Alias struct {
	Name string
	// Value is the value as the file holds it.
	Value string
}

// AliasProblem is one reason for which an alias is not valid.
type AliasProblem struct {
	// Name states that the problem is the name of the alias and not its
	// value.
	Name    bool
	Message string
	Hint    string
}

// AliasCheck checks an alias against the commands of starshift, which
// this package does not know. words holds the words of the value. It is
// nil for a value that this package found not valid: only the name is
// then left to check.
type AliasCheck func(name string, words []string) []AliasProblem

// CheckAliases returns the diagnostics of the aliases that need knowledge
// of the commands of starshift. Every command that loads the
// configuration makes this check after loading, because Load knows no
// command. The aliases whose structure is not valid are left out.
func (c *Config) CheckAliases(check AliasCheck) Diagnostics {
	r := &report{file: c.Source.shown()}
	declared, _ := top(c.Document).child(keyAliases)
	for _, alias := range declared.children() {
		text, ok := alias.word()
		if !ok {
			continue
		}
		words, problems := divideAlias(alias.name(), text)
		if len(problems) > 0 {
			// Resolve reports them.
			words = nil
		}
		r.aliasProblems(alias, check(alias.name(), words))
	}
	return r.diags
}

// Refuse returns the error of a configuration that Load accepted and in
// which a check after loading found errors. The error holds the warnings
// of the file and the given diagnostics, and the configuration as its
// Partial.
func (c *Config) Refuse(diags Diagnostics) *InvalidError {
	partial := *c
	partial.partial = true
	all := slices.Concat(c.Warnings, diags)
	all.sortByPosition()
	return &InvalidError{Source: c.Source, Diagnostics: all, Partial: &partial}
}

// Aliases holds the aliases of a configuration file that was read in the
// bootstrap stage: before an environment is selected, and without a check
// of any other key.
type Aliases struct {
	// Source is the file that the aliases were read from.
	Source  Source
	entries []value
	// sensitive holds the values of variables with a sensitive name that
	// the template file read.
	sensitive []string
}

// LoadAliases finds and reads the configuration file as Load does, and
// returns the aliases that it declares. The text must be a document
// within the accepted subset and the limits, and the key aliases must have
// its form. No other key is looked at: its problems are reported when a
// command loads the configuration. An error is that of Load, and loading
// has no side effects here either.
func LoadAliases(ctx context.Context, opts Options) (*Aliases, error) {
	text, err := content(ctx, opts)
	if err != nil {
		return nil, err
	}
	source := text.Source
	root, diags := parse(source.shown(), text.Data, source.Template)
	if root == nil {
		return nil, &InvalidError{Source: source, Diagnostics: diags}
	}
	r := &report{file: source.shown()}
	for _, d := range diags {
		if isAtOrBelow(d.Path, keyAliases) {
			r.diags = append(r.diags, d)
		}
	}
	aliases := &Aliases{Source: source, sensitive: text.sensitive}
	if entry, found := root.Entry(keyAliases); found {
		index := newSchema()
		declared := top(root).member(entry)
		(&structure{report: r, schema: index}).value(declared, index.top.member(keyAliases))
		aliases.entries = declared.children()
	}
	r.diags.sortByPosition()
	if r.diags.HasErrors() {
		return nil, &InvalidError{Source: source, Diagnostics: r.diags}
	}
	return aliases, nil
}

// List returns the aliases in the order of the file.
func (a *Aliases) List() []Alias {
	list := make([]Alias, 0, len(a.entries))
	for _, entry := range a.entries {
		if text, ok := entry.word(); ok {
			list = append(list, Alias{Name: entry.name(), Value: text})
		}
	}
	return list
}

// Shown returns a text that holds the value of an alias as output shows
// it: without the password of a URL, and Redacted as a whole when it holds
// the value of a variable with a sensitive name that the template file
// read.
func (a *Aliases) Shown(text string) string {
	if holdsOne(text, a.sensitive) {
		return Redacted
	}
	return WithoutPasswords(text)
}

// Words returns the words of the value of the alias with the given name.
// It reports false when the file declares no such alias. The alias is
// checked as Resolve and CheckAliases check every alias; an alias that is
// not valid is an *InvalidError.
func (a *Aliases) Words(name string, check AliasCheck) (words []string, found bool, err error) {
	at := slices.IndexFunc(a.entries, func(entry value) bool { return entry.name() == name })
	if at < 0 {
		return nil, false, nil
	}
	alias := a.entries[at]
	text, ok := alias.word()
	if !ok {
		return nil, true, errors.New("the value of the alias " + name + " is no text")
	}
	words, problems := divideAlias(name, text)
	if len(problems) == 0 {
		problems = check(name, words)
	}
	if len(problems) > 0 {
		r := &report{file: a.Source.shown()}
		r.aliasProblems(alias, problems)
		return nil, true, &InvalidError{Source: a.Source, Diagnostics: r.diags}
	}
	return words, true, nil
}

// aliasProblems reports what is wrong with an alias.
func (r *report) aliasProblems(alias value, problems []AliasProblem) {
	for _, p := range problems {
		if p.Name {
			r.faultKey(codeNameReserved, alias, p.Message, p.Hint)
			continue
		}
		r.fault(codeValueInvalid, alias, p.Message, p.Hint)
	}
}

// aliases checks the values of the command aliases (HKS-025, HKS-026): the
// division into words, and the options that only a person types. What
// needs knowledge of the commands is left to CheckAliases.
func (s *semantics) aliases() {
	declared, _ := s.top.child(keyAliases)
	for _, alias := range declared.children() {
		if text, ok := alias.word(); ok {
			_, problems := divideAlias(alias.name(), text)
			s.report.aliasProblems(alias, problems)
		}
	}
}

// divideAlias divides the value of an alias into words and reports the
// problems that are seen without knowledge of the commands.
func divideAlias(name, text string) ([]string, []AliasProblem) {
	words, balanced := splitWords(text)
	if !balanced {
		return nil, []AliasProblem{{Message: "the value of the alias " + name + " has a quote that is not closed"}}
	}
	var problems []AliasProblem
	for _, word := range words {
		if word == "--" {
			break
		}
		if option := excludedOption(word); option != "" {
			problems = append(problems, AliasProblem{
				Message: "the value of the alias " + name + " holds the option " + option + ", which has effect only when it is typed on the command line",
			})
		}
	}
	return words, problems
}

// excludedOption returns the option in a word that the value of an alias
// does not hold (HKS-025), or an empty string. A word such as "-qy" is a
// group of short options and holds each of them.
func excludedOption(word string) string {
	option, _, _ := strings.Cut(word, "=")
	switch {
	case slices.Contains([]string{"--yes", "--accept-new", "--fingerprint", "--replace", "--hooks"}, option),
		strings.HasPrefix(option, "--allow-"), strings.HasPrefix(option, "--skip-"):
		return option
	case len(option) > 1 && option[0] == '-' && option[1] != '-' && strings.Contains(option, "y"):
		return "-y"
	}
	return ""
}

// splitWords divides the value of an alias into words at spaces and tabs.
// Single and double quotes group characters into one word, and a backslash
// outside single quotes makes the next character literal. It reports false
// for a quote that is not closed. A text without a word gives an empty list,
// not nil.
func splitWords(text string) ([]string, bool) {
	words := []string{}
	var word strings.Builder
	inWord := false
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote == '\'' && c != '\'':
			word.WriteByte(c)
		case quote != '\'' && c == '\\' && i+1 < len(text):
			i++
			word.WriteByte(text[i])
			inWord = true
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			word.WriteByte(c)
		case c == '\'' || c == '"':
			quote, inWord = c, true
		case c == ' ' || c == '\t':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, quote == 0
}
