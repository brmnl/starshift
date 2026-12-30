package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/exit"
)

// What this version of starshift supports.
const (
	// minimumEngineVersion is the minimum Docker Engine version on servers.
	minimumEngineVersion = "29.8.2"
	// configurationFormat is the configuration format version that is read.
	configurationFormat = 1
	// stateFormat is the state format version that is read and written.
	stateFormat = 1
)

const optionShort = "short"

func versionCommand() command {
	return command{
		name:     "version",
		group:    groupTool,
		purpose:  "Print version information",
		synopsis: "starshift version [--short] [--output text|json]",
		description: "Prints the version of the program, the revision and commit time of its\n" +
			"source, its platform, the formats and schemas that it supports, and the\n" +
			"versions of the components on servers that it requires. The command\n" +
			"changes no server and asks for no confirmation. It reads no configuration,\n" +
			"writes no file and contacts nothing.",
		options: []option{
			{name: optionShort, kind: kindSwitch, def: "off", meaning: "Print only the version number"},
		},
		globals:  []string{optionOutput, optionVerbose, optionQuiet, optionNoColor},
		examples: []string{"starshift version", "starshift version --short", "starshift version --output json"},
		classes: []classNote{
			{class: exit.Success, when: "The information was printed"},
			{class: exit.Usage, when: "The command line is not valid"},
		},
		run: runVersion,
	}
}

// versionDocument is the JSON document of the version command.
type versionDocument struct {
	document
	Version              string   `json:"version"`
	Revision             *string  `json:"revision"`
	BuiltAt              *string  `json:"built_at"`
	Platform             string   `json:"platform"`
	ConfigurationFormats []int    `json:"configuration_formats"`
	StateFormats         []int    `json:"state_formats"`
	Schemas              []string `json:"schemas"`
	MinimumEngineVersion string   `json:"minimum_engine_version"`
	// Ingress is null until a Caddy version and the digest of its image
	// are pinned.
	Ingress *struct{} `json:"ingress"`
}

func runVersion(a *app, cmd *cobra.Command) error {
	short, err := cmd.Flags().GetBool(optionShort)
	if err != nil {
		return fmt.Errorf("read the option --%s: %w", optionShort, err)
	}
	verbose, err := cmd.Flags().GetCount(optionVerbose)
	if err != nil {
		return fmt.Errorf("read the option --%s: %w", optionVerbose, err)
	}
	self := a.line.command
	build := a.inv.Build

	if short && a.output == outputJSON {
		cause := "--short prints the version number alone, and --output json prints one JSON document"
		if a.outputFromEnvironment {
			cause += "; JSON output is selected by the environment variable " + environmentOutput
		}
		return conflictingOptions(self, "--short and JSON output contradict each other", cause)
	}
	if verbose > 0 && a.outputFromEnvironment {
		// A note on standard error; a failure to write it changes nothing.
		_, _ = fmt.Fprintf(a.inv.Stderr, "The form of the result, %s, is set by the environment variable %s.\n", a.output, environmentOutput)
	}

	if short {
		if _, err := fmt.Fprintln(a.inv.Stdout, build.Version); err != nil {
			return fmt.Errorf("write the version: %w", err)
		}
		return nil
	}

	if a.output == outputJSON {
		doc := versionDocument{
			document:             a.newDocument(schemaVersion, self, nil),
			Version:              build.Version,
			Platform:             build.Platform,
			ConfigurationFormats: []int{configurationFormat},
			StateFormats:         []int{stateFormat},
			Schemas:              schemas(),
			MinimumEngineVersion: minimumEngineVersion,
		}
		if build.Revision != "" {
			doc.Revision = &build.Revision
		}
		if !build.Time.IsZero() {
			builtAt := timestamp(build.Time)
			doc.BuiltAt = &builtAt
		}
		return writeDocument(a.inv.Stdout, doc)
	}

	revision, builtAt := "not recorded", "not recorded"
	if build.Revision != "" {
		revision = build.Revision
	}
	if !build.Time.IsZero() {
		builtAt = timestamp(build.Time)
	}
	p := &printer{w: a.inv.Stdout}
	for _, row := range []struct{ label, value string }{
		{"Version:", build.Version},
		{"Revision:", revision},
		{"Built:", builtAt},
		{"Platform:", build.Platform},
		{"Configuration format:", strconv.Itoa(configurationFormat)},
		{"State format:", strconv.Itoa(stateFormat)},
		{"Schemas:", strings.Join(schemas(), ", ")},
		{"Docker Engine:", minimumEngineVersion + " or later"},
		{"Ingress:", "not set"},
	} {
		p.printf("%-21s  %s\n", row.label, row.value)
	}
	if p.err != nil {
		return fmt.Errorf("write the version: %w", p.err)
	}
	return nil
}
