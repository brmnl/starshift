package static

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
)

// Aliases reads the aliases of the configuration file in the bootstrap
// stage (CFG-030): before an environment is selected, and without a check
// of any other key. Without a configuration file it returns nil and no
// error. Every other error is that of config.LoadAliases.
func (c *Call) Aliases(ctx context.Context) (*config.Aliases, error) {
	if c.EmptyConfigOption {
		return nil, nil
	}
	aliases, err := config.LoadAliases(ctx, c.options())
	var source *config.SourceError
	if errors.As(err, &source) && source.Kind == config.SourceNotFound {
		return nil, nil
	}
	return aliases, err
}

// AliasFailure returns the structured error of a first word of a command
// line that is not a command and for which the aliases, or the alias of
// that name, cannot be used. It writes the diagnostics of a file that is
// not valid to standard error.
func (c *Call) AliasFailure(word string, err error) error {
	var source *config.SourceError
	var invalid *config.InvalidError
	var failure *exit.StructuredError
	switch {
	case errors.As(err, &source):
		failure = sourceFailure(source)
	case errors.As(err, &invalid):
		// Standard error is the last place to report to: a failure to
		// write there cannot be reported anywhere.
		_ = writeDiagnostics(c.Stderr, c.variables().redact(invalid.Diagnostics))
		failure = invalidFailure(invalid.Source, invalid.Diagnostics, nil, invalid.UnsupportedVersion(), false)
	default:
		return err
	}
	failure.Message += "; the word " + strconv.Quote(word) + " is not a command of starshift, so the aliases were looked up"
	return failure
}

// Reason returns why the aliases cannot be read, as one line.
func (c *Call) Reason(err error) string {
	var invalid *config.InvalidError
	if errors.As(err, &invalid) && len(invalid.Diagnostics) > 0 {
		return strings.ReplaceAll(c.variables().redact(invalid.Diagnostics)[0].String(), "\n", " ")
	}
	return strings.ReplaceAll(err.Error(), "\n", " ")
}
