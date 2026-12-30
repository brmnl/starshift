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
		return nil, &exit.StructuredError{
			Class:    exit.InvalidConfiguration,
			Code:     exit.ConfigInvalid,
			Message:  "the path of the configuration file, given with --config, is empty",
			Cause:    "an empty path names no file",
			Observed: "no configuration was loaded and nothing was changed",
			Next:     []exit.Action{{Action: "give --config the path of the configuration file, or leave the option out"}},
		}
	}
	return config.Load(ctx, config.Options{Path: c.ConfigFile, ToolVersion: c.Build.Version})
}

// sourceFailure returns the structured error of a configuration file that
// cannot be found, is ambiguous or cannot be read.
func sourceFailure(e *config.SourceError) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.InvalidConfiguration,
		Code:     exit.ConfigInvalid,
		Message:  e.Message,
		Cause:    e.Cause,
		Observed: e.Observed,
		Next:     []exit.Action{{Action: e.Next}},
	}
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
		p.printf("%s\n", d.String())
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

// variableReader reads the environment variables that a configuration
// refers to, and keeps the values that it returned, so that no diagnostic
// shows one of them.
type variableReader struct {
	lookup func(name string) (string, bool)
	// values holds the values of at least minRedactedLength characters,
	// each once.
	values []string
}

// get returns the value of a variable and whether the variable is set.
func (r *variableReader) get(name string) (string, bool) {
	value, set := r.lookup(name)
	if set && utf8.RuneCountInString(value) >= minRedactedLength && !slices.Contains(r.values, value) {
		r.values = append(r.values, value)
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
	// A longer value is replaced first, so that a value that is part of
	// another leaves no rest of the longer one.
	values := slices.Clone(r.values)
	slices.SortStableFunc(values, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	pairs := make([]string, 0, 2*len(values))
	for _, value := range values {
		pairs = append(pairs, value, config.Redacted)
	}
	replacer := strings.NewReplacer(pairs...)
	cleaned := make(config.Diagnostics, 0, len(diags))
	for _, d := range diags {
		d.Message = replacer.Replace(d.Message)
		d.Hint = replacer.Replace(d.Hint)
		cleaned = append(cleaned, d)
	}
	return cleaned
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

// invalidConfiguration reports the diagnostics of a configuration that is
// not valid on standard error, and returns the error with which a command
// that needs a valid configuration ends. environment is the environment
// whose effective configuration was validated, or empty when the file
// gave none.
func (c *Call) invalidConfiguration(source config.Source, diags config.Diagnostics, environment string, unsupportedVersion bool) error {
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeDiagnostics(c.Stderr, diags)
	var validated []string
	if environment != "" {
		validated = []string{environment}
	}
	return invalidFailure(source, diags, validated, unsupportedVersion, false)
}

// everyDiagnostic returns the diagnostics of a file that is not valid
// together with those of the environment that the command would act on,
// as far as the structure of the file is valid, so that one run reports
// every problem. It returns that environment as well. Where the file gives
// no such environment, the diagnostics are those of the file, and the
// environment is empty.
func (c *Call) everyDiagnostic(invalid *config.InvalidError) (diags config.Diagnostics, environment string) {
	if invalid.Partial == nil {
		return invalid.Diagnostics, ""
	}
	environment, err := c.selectEnvironment(invalid.Partial)
	if err != nil {
		return invalid.Diagnostics, ""
	}
	reader := &variableReader{lookup: c.LookupEnv}
	var further *config.InvalidError
	if _, err := invalid.Partial.Resolve(environment, reader.get); !errors.As(err, &further) {
		return invalid.Diagnostics, ""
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
	cfg, err := c.loadConfiguration(ctx)
	var source *config.SourceError
	var invalid *config.InvalidError
	switch {
	case errors.As(err, &source):
		return nil, sourceFailure(source)
	case errors.As(err, &invalid):
		diags, validated := c.everyDiagnostic(invalid)
		return nil, c.invalidConfiguration(invalid.Source, diags, validated, invalid.UnsupportedVersion())
	case err != nil:
		return nil, err
	}
	environment, err := c.selectEnvironment(cfg)
	if err != nil {
		return nil, err
	}

	reader := &variableReader{lookup: c.LookupEnv}
	effective, err := cfg.Resolve(environment, reader.get)
	switch {
	case errors.As(err, &invalid):
		diags := reader.redact(mergeDiagnostics(cfg.Warnings, invalid.Diagnostics))
		return nil, c.invalidConfiguration(invalid.Source, diags, environment, invalid.UnsupportedVersion())
	case errors.As(err, &source):
		return nil, sourceFailure(source)
	case err != nil:
		return nil, fmt.Errorf("resolve the environment %s: %w", environment, err)
	}
	return &Loaded{
		Config:      cfg,
		Environment: environment,
		Effective:   effective,
		Warnings:    reader.redact(mergeDiagnostics(cfg.Warnings, effective.Warnings)),
	}, nil
}

// WriteWarnings writes the warnings of the configuration to standard
// error, once.
func (l *Loaded) WriteWarnings(c *Call) {
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeDiagnostics(c.Stderr, l.Warnings)
}
