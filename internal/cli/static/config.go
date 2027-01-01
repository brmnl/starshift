package static

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

const (
	// maxDiagnosticLines is the largest number of diagnostics that the
	// human-readable format prints. The JSON document of config validate
	// holds all.
	maxDiagnosticLines = 100
	// minRedactedLength is the smallest number of characters of a value of
	// an environment variable that is removed from diagnostics. A shorter
	// value is kept, because its removal would damage unrelated text.
	minRedactedLength = 4
)

// staticStage is what is observed when the static validation ends a
// command.
const staticStage = "only the configuration file was read: no server was contacted, no secret was resolved and nothing was changed"

// loadConfiguration finds, reads and checks the configuration file that
// the invocation names, or the one in the current working directory. An
// error is that of config.Load, or the structured error of a path that is
// given and empty.
func (c *Call) loadConfiguration(ctx context.Context) (*config.Config, error) {
	if c.EmptyConfigOption {
		return nil, emptyConfigOption()
	}
	cfg, err := config.Load(ctx, c.options())
	return c.withCheckedAliases(cfg, err)
}

// withCheckedAliases checks the aliases of a configuration that was read
// against the commands of starshift, as far as the structure of the file
// is valid. This check is no part of config.Load, which knows no command
// (CFG-036). It takes and returns the two results of config.Load.
func (c *Call) withCheckedAliases(cfg *config.Config, err error) (*config.Config, error) {
	var invalid *config.InvalidError
	switch {
	case c.CheckAlias == nil:
	case errors.As(err, &invalid) && invalid.Partial != nil:
		checked := *invalid
		checked.Diagnostics = mergeDiagnostics(invalid.Diagnostics, invalid.Partial.CheckAliases(c.CheckAlias))
		return nil, &checked
	case err == nil:
		if diags := cfg.CheckAliases(c.CheckAlias); diags.HasErrors() {
			return nil, cfg.Refuse(diags)
		}
	}
	return cfg, err
}

// emptyConfigOption returns the error of --config with an empty value.
func emptyConfigOption() *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.InvalidConfiguration,
		Code:     exit.ConfigNotFound,
		Message:  "the path of the configuration file, given with --config, is empty",
		Cause:    "an empty path names no file",
		Observed: "no configuration was loaded and nothing was changed",
		Next:     []exit.Action{{Action: "give --config the path of the configuration file, or leave the option out"}},
	}
}

// sourceFailure returns the structured error of a configuration file that
// cannot be found, is ambiguous or cannot be read.
func sourceFailure(e *config.SourceError) *exit.StructuredError {
	failure := &exit.StructuredError{
		Class:    exit.InvalidConfiguration,
		Code:     exit.ConfigUnreadable,
		Message:  e.Message,
		Cause:    e.Cause,
		Observed: e.Observed,
		Next:     []exit.Action{{Action: e.Next}},
	}
	switch e.Kind {
	case config.SourceNotFound:
		failure.Code = exit.ConfigNotFound
	case config.SourceAmbiguous:
		failure.Code = exit.ConfigAmbiguous
	case config.SourceUnreadable:
	}
	return failure
}

// unknownEnvironment returns the usage error of an environment that was
// named with --environment and is not declared.
func (c *Call) unknownEnvironment(e *config.SelectionError) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageUnknownEnvironment,
		Message:  e.Message,
		Cause:    e.Cause,
		Observed: e.Observed,
		Next:     append([]exit.Action{{Action: e.Next}}, c.Help...),
	}
}

// namedEnvironment returns the environment that --environment names. The
// name must be declared; an error is a *config.SelectionError.
func namedEnvironment(cfg *config.Config, name string) (string, error) {
	if name != "" {
		return cfg.Select(name)
	}
	// An empty name is no environment. Select reads it as an option that
	// was not given, so the error of a name that is not declared is taken
	// from Resolve, which checks the name before anything else.
	_, err := cfg.Resolve(name, nil)
	return "", err
}

// invalidFailure returns the structured error of a configuration that the
// static validation found not valid: with errors, or with warnings that
// --strict treats as errors. environments holds the environments whose
// effective configuration was validated; the error names them, so that a
// diagnostic need not.
func invalidFailure(source config.Source, diags config.Diagnostics, environments []string, unsupportedVersion, strict bool) *exit.StructuredError {
	errs, warnings := countDiagnostics(diags)
	validated := "the static validation"
	switch len(environments) {
	case 0:
	case 1:
		validated += " of the environment " + environments[0]
	default:
		validated += " of the environments " + strings.Join(environments[:len(environments)-1], ", ") + " and " + environments[len(environments)-1]
	}
	e := &exit.StructuredError{
		Class:    exit.InvalidConfiguration,
		Code:     exit.ConfigInvalid,
		Message:  fmt.Sprintf("the configuration file %s is not valid", source.Name),
		Cause:    validated + " found " + summary(errs, warnings),
		Observed: staticStage,
		Next:     []exit.Action{{Action: "correct what the diagnostics name, then check the file again", Command: "starshift config validate"}},
	}
	switch {
	case unsupportedVersion:
		e.Code = exit.ConfigUnsupportedVersion
		e.Message = fmt.Sprintf("the format version of the configuration file %s is not supported", source.Name)
		e.Cause = "the static validation found a format version that this version of starshift does not read"
		e.Next = []exit.Action{{Action: "use a version of starshift that reads the format version, as the diagnostic states"}}
	case errs == 0 && strict:
		e.Cause += "; --strict treats a warning as an error"
	}
	return e
}

// countDiagnostics returns the number of errors and of warnings.
func countDiagnostics(diags config.Diagnostics) (errs, warnings int) {
	for _, d := range diags {
		if d.Severity == config.SeverityError {
			errs++
		} else {
			warnings++
		}
	}
	return errs, warnings
}

// summary returns the summary line of diagnostics, such as "1 error, 0
// warnings".
func summary(errs, warnings int) string {
	return counted(errs, "error") + ", " + counted(warnings, "warning")
}

// writeDiagnostics writes diagnostics in the human-readable format: one
// line for each, at most maxDiagnosticLines of them, then the number of
// further ones, and the summary line. It writes nothing for no diagnostic.
func writeDiagnostics(w io.Writer, diags config.Diagnostics) error {
	if len(diags) == 0 {
		return nil
	}
	p := &printer{w: w}
	for i, d := range diags {
		if i == maxDiagnosticLines {
			p.printf("%s not shown; the JSON output of \"starshift config validate\" holds all\n", further(len(diags)-maxDiagnosticLines))
			break
		}
		p.printf("%s\n", output.Line(d.String()))
	}
	p.printf("%s\n", summary(countDiagnostics(diags)))
	return p.err
}

// further states a number of diagnostics that are left out.
func further(number int) string {
	if number == 1 {
		return "1 further diagnostic is"
	}
	return fmt.Sprintf("%d further diagnostics are", number)
}

// mergeDiagnostics returns several lists of diagnostics of one file as one
// list, each diagnostic once, ordered by its position in the file.
func mergeDiagnostics(lists ...config.Diagnostics) config.Diagnostics {
	merged := config.Diagnostics{}
	seen := map[config.Diagnostic]bool{}
	for _, list := range lists {
		for _, d := range list {
			if !seen[d] {
				seen[d] = true
				merged = append(merged, d)
			}
		}
	}
	slices.SortStableFunc(merged, func(a, b config.Diagnostic) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
	})
	return merged
}

// combineDiagnostics returns the diagnostics of a file and of the effective
// configuration of each validated environment as one list, each diagnostic
// once, ordered by its position in the file. perEnvironment holds the
// diagnostics of each of the environments, in their order.
//
// A diagnostic of an effective configuration names its environment when
// the value is written in the entry of the environment. A problem of a
// value of the base configuration that occurs in some of the validated
// environments and not in all is one of those environments: it is reported
// for each of them, with the environment named. A problem that occurs in
// every validated environment is reported once, as one of the base.
func combineDiagnostics(file config.Diagnostics, environments []string, perEnvironment []config.Diagnostics) config.Diagnostics {
	occurs := map[config.Diagnostic]int{}
	for _, list := range perEnvironment {
		counted := map[config.Diagnostic]bool{}
		for _, d := range list {
			if !counted[d] {
				counted[d] = true
				occurs[d]++
			}
		}
	}
	lists := []config.Diagnostics{file}
	for i, list := range perEnvironment {
		named := make(config.Diagnostics, 0, len(list))
		for _, d := range list {
			if d.Environment == "" && occurs[d] < len(perEnvironment) {
				d.Environment = environments[i]
				d.Message += "; this concerns the effective configuration of the environment " + environments[i]
			}
			named = append(named, d)
		}
		lists = append(lists, named)
	}
	return mergeDiagnostics(lists...)
}

// variableReader reads the environment variables that a configuration or
// its template file refers to, and keeps the values that it returned, so
// that no diagnostic shows one of them.
type variableReader struct {
	lookup func(name string) (string, bool)
	// values holds the values of at least minRedactedLength characters,
	// each once, also as they are without the white space around them: a
	// message can hold a value that lost it.
	values []string
}

// get returns the value of a variable and whether the variable is set.
func (r *variableReader) get(name string) (string, bool) {
	value, set := r.lookup(name)
	if !set {
		return value, set
	}
	for _, form := range []string{value, strings.TrimSpace(value)} {
		if utf8.RuneCountInString(form) >= minRedactedLength && !slices.Contains(r.values, form) {
			r.values = append(r.values, form)
		}
	}
	return value, set
}

// redact returns the diagnostics with every occurrence of a value that was
// read from an environment variable replaced in the message and in the
// hint. The file, the position and the key path are written in the file
// and hold no value of a variable.
func (r *variableReader) redact(diags config.Diagnostics) config.Diagnostics {
	if len(r.values) == 0 {
		return diags
	}
	cleaned := make(config.Diagnostics, 0, len(diags))
	for _, d := range diags {
		d.Message = r.replace(d.Message)
		d.Hint = r.replace(d.Hint)
		cleaned = append(cleaned, d)
	}
	return cleaned
}

// replace returns a text with every occurrence of a value that was read
// from an environment variable replaced.
func (r *variableReader) replace(text string) string {
	if len(r.values) == 0 {
		return text
	}
	// A longer value is replaced first, so that a value that is part of
	// another leaves no rest of the longer one.
	values := slices.Clone(r.values)
	slices.SortStableFunc(values, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	pairs := make([]string, 0, 2*len(values))
	for _, value := range values {
		pairs = append(pairs, value, config.Redacted)
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

// environmentRequired returns the usage error of a command without
// --environment where the configuration requires a selection.
func (c *Call) environmentRequired(e *config.SelectionError) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageEnvironmentRequired,
		Message:  e.Message,
		Cause:    e.Cause,
		Observed: e.Observed,
		Next:     append([]exit.Action{{Action: e.Next}}, c.Help...),
	}
}

// everyDiagnostic returns the diagnostics of a file that is not valid
// together with those of the environment that the command would act on,
// as far as the structure of the file is valid, so that one run reports
// every problem. It returns that environment as well. Where the file gives
// no such environment, the diagnostics are those of the file, and the
// environment is empty.
func (c *Call) everyDiagnostic(invalid *config.InvalidError) (diags config.Diagnostics, environment string) {
	reader := c.variables()
	if invalid.Partial == nil {
		return reader.redact(invalid.Diagnostics), ""
	}
	environment, err := c.selectEnvironment(invalid.Partial)
	if err != nil {
		return reader.redact(invalid.Diagnostics), ""
	}
	var further *config.InvalidError
	if _, err := invalid.Partial.Resolve(environment, reader.get); !errors.As(err, &further) {
		return reader.redact(invalid.Diagnostics), ""
	}
	return reader.redact(mergeDiagnostics(invalid.Diagnostics, further.Diagnostics)), environment
}

// selectEnvironment returns the environment that a command acts on: the
// one that --environment names, or without the option the one that the
// configuration gives. An error is the usage error of a selection that
// gives none.
func (c *Call) selectEnvironment(cfg *config.Config) (string, error) {
	var environment string
	var err error
	if c.EnvironmentGiven {
		environment, err = namedEnvironment(cfg, c.Environment)
	} else {
		environment, err = cfg.Select("")
	}
	var selection *config.SelectionError
	switch {
	case errors.As(err, &selection) && c.EnvironmentGiven:
		return "", c.unknownEnvironment(selection)
	case errors.As(err, &selection):
		return "", c.environmentRequired(selection)
	}
	return environment, err
}

// Loaded is the configuration that a command acts on: the file, and the
// effective configuration of the selected environment.
type Loaded struct {
	// Config is the configuration as the file holds it.
	Config *config.Config
	// Environment is the name of the selected environment.
	Environment string
	// Effective is the effective configuration of that environment. It is
	// valid.
	Effective *config.Effective
	// Warnings holds the warnings of the file and of the effective
	// configuration, without a value of an environment variable.
	Warnings config.Diagnostics

	// reader holds the values of the environment variables that the
	// configuration referred to.
	reader *variableReader
}

// Redact returns a text that quotes the configuration without a value
// that was read from an environment variable, as a diagnostic of the
// static validation is written.
func (l *Loaded) Redact(text string) string {
	if l.reader == nil {
		return text
	}
	return l.reader.replace(text)
}

// Inspection is what the static validation finds about the configuration
// of an invocation. Exactly one of its three states holds: the file
// cannot be used, the configuration is not valid, or it is loaded.
type Inspection struct {
	// Unusable is the error of a configuration file that cannot be found,
	// is ambiguous or cannot be read. Found then states whether exactly
	// one file was found at the expected or given path.
	Unusable *exit.StructuredError
	Found    bool
	// Source is the file that was read. It is the zero value for a file
	// that cannot be used.
	Source config.Source
	// Environment is the environment whose effective configuration was
	// validated. It is empty when the file gave none.
	Environment string
	// Diagnostics holds the errors and the warnings of the file and of
	// that environment, in the order of their positions, without a value
	// of an environment variable.
	Diagnostics config.Diagnostics
	// UnsupportedVersion states that the file has a format version that
	// this version of starshift does not read.
	UnsupportedVersion bool
	// Loaded is the configuration of the selected environment. It is nil
	// unless the configuration is valid.
	Loaded *Loaded
}

// Failure returns the error with which a command that needs a valid
// configuration ends, or nil for a configuration that is loaded.
func (i *Inspection) Failure() *exit.StructuredError {
	switch {
	case i.Unusable != nil:
		return i.Unusable
	case i.Loaded != nil:
		return nil
	}
	var validated []string
	if i.Environment != "" {
		validated = []string{i.Environment}
	}
	return invalidFailure(i.Source, i.Diagnostics, validated, i.UnsupportedVersion, false)
}

// Inspect finds, reads and checks the configuration file, selects the
// environment that the command acts on and resolves its effective
// configuration, as Load does, and writes nothing: the result holds what
// was found. It contacts no server, resolves no secret and runs nothing.
//
// An error is the usage error of a selection that gives no environment,
// or an error that is none of the configuration.
func Inspect(ctx context.Context, c *Call) (*Inspection, error) {
	cfg, err := c.loadConfiguration(ctx)
	var source *config.SourceError
	var invalid *config.InvalidError
	var empty *exit.StructuredError
	switch {
	case errors.As(err, &source):
		// The file is found when it can be located: it could not be read
		// then.
		_, located := config.Locate("", c.ConfigFile)
		return &Inspection{Unusable: sourceFailure(source), Found: located == nil}, nil
	case errors.As(err, &empty):
		return &Inspection{Unusable: empty}, nil
	case errors.As(err, &invalid):
		diags, validated := c.everyDiagnostic(invalid)
		return &Inspection{Found: true, Source: invalid.Source, Environment: validated, Diagnostics: diags, UnsupportedVersion: invalid.UnsupportedVersion()}, nil
	case err != nil:
		return nil, err
	}
	environment, err := c.selectEnvironment(cfg)
	if err != nil {
		return nil, err
	}

	reader := c.variables()
	effective, err := cfg.Resolve(environment, reader.get)
	switch {
	case errors.As(err, &invalid):
		diags := reader.redact(mergeDiagnostics(cfg.Warnings, invalid.Diagnostics))
		return &Inspection{Found: true, Source: invalid.Source, Environment: environment, Diagnostics: diags, UnsupportedVersion: invalid.UnsupportedVersion()}, nil
	case errors.As(err, &source):
		return &Inspection{Unusable: sourceFailure(source), Found: true}, nil
	case err != nil:
		return nil, fmt.Errorf("resolve the environment %s: %w", environment, err)
	}
	warnings := reader.redact(mergeDiagnostics(cfg.Warnings, effective.Warnings))
	return &Inspection{
		Found:       true,
		Source:      cfg.Source,
		Environment: environment,
		Diagnostics: warnings,
		Loaded:      &Loaded{Config: cfg, Environment: environment, Effective: effective, Warnings: warnings, reader: reader},
	}, nil
}

// Load finds, reads and checks the configuration file, selects the
// environment that the command acts on and resolves its effective
// configuration. It contacts no server, resolves no secret and runs
// nothing.
//
// For a configuration that is not valid, Load writes the diagnostics to
// standard error and returns the error config.invalid or
// config.unsupported_version. A file that cannot be found or read, and a
// selection that gives no environment, are structured errors as well. The
// caller writes the warnings of a valid configuration with WriteWarnings.
func Load(ctx context.Context, c *Call) (*Loaded, error) {
	inspection, err := Inspect(ctx, c)
	if err != nil {
		return nil, err
	}
	failure := inspection.Failure()
	if failure != nil && inspection.Unusable == nil {
		// Standard error is the last place to report to: a failure to
		// write there cannot be reported anywhere.
		_ = writeDiagnostics(c.Stderr, inspection.Diagnostics)
	}
	if failure != nil {
		return nil, failure
	}
	return inspection.Loaded, nil
}

// WriteWarnings writes the warnings of the configuration to standard
// error, once.
func (l *Loaded) WriteWarnings(c *Call) {
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeDiagnostics(c.Stderr, l.Warnings)
}
