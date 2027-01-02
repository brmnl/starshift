package static

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
)

// FormatVersions returns the supported versions of the configuration
// format as the command line writes them, the newest one last.
func FormatVersions() []string {
	var names []string
	for _, number := range config.PublishedVersions() {
		names = append(names, strconv.Itoa(number))
	}
	return names
}

// ConfigSchema runs the command config schema: it prints the published
// schema of a version of the configuration format (CFG-046). A version is
// one of FormatVersions, and another spelling of its number is none.
func ConfigSchema(c *Call, version string) error {
	index := slices.Index(FormatVersions(), version)
	if index < 0 {
		return unsupportedFormat(c, version)
	}
	schema, _, err := config.PublishedSchema(config.PublishedVersions()[index])
	if err != nil {
		return fmt.Errorf("print the schema: %w", err)
	}
	if _, err := c.Stdout.Write(schema); err != nil {
		return fmt.Errorf("write the schema: %w", err)
	}
	return nil
}

// unsupportedFormat returns the error of a value of --format-version that
// is no supported version of the format.
func unsupportedFormat(c *Call, version string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageInvalidValue,
		Message:  fmt.Sprintf("%q is no supported version of the configuration format", version),
		Cause:    "this version of starshift supports the format version " + strings.Join(FormatVersions(), ", "),
		Observed: staticStage,
		Next:     c.Help,
	}
}
