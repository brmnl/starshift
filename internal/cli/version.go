package cli

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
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

const (
	commandVersion = "version"
	optionShort    = "short"
)

// schemaVersion identifies the document of the version command.
const schemaVersion output.Schema = "version/v1"

func versionCommand() command {
	return command{
		name:     commandVersion,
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
		examples: []string{"starshift version", "starshift version --short", "starshift version --output json"},
		classes: []classNote{
			{class: exit.Success, when: "The information was printed"},
			{class: exit.Usage, when: "The command line is not valid"},
		},
		documents: []output.Declaration{{
			Schema:      schemaVersion,
			Description: "What the command version reports about the program itself.",
			Type:        reflect.TypeFor[versionDocument](),
		}},
		run: runVersion,
	}
}

// versionDocument is the JSON document of the version command.
type versionDocument struct {
	output.Document
	Version              string            `json:"version"`
	Revision             *string           `json:"revision"`
	BuiltAt              *output.Timestamp `json:"built_at"`
	Platform             string            `json:"platform"`
	ConfigurationFormats []int             `json:"configuration_formats"`
	StateFormats         []int             `json:"state_formats"`
	Schemas              []output.Schema   `json:"schemas"`
	MinimumEngineVersion string            `json:"minimum_engine_version"`
	// Ingress is null until a Caddy version and the digest of its image
	// are pinned.
	Ingress *struct{} `json:"ingress"`
}

func runVersion(a *app, cmd *cobra.Command) error {
	short, err := cmd.Flags().GetBool(optionShort)
	if err != nil {
		return fmt.Errorf("read the option --%s: %w", optionShort, err)
	}
	self := a.line.command
	build := a.inv.Build

	if short && a.form == outputJSON {
		cause := "--short prints the version number alone, and --output json prints one JSON document"
		if a.formFromEnvironment {
			cause += "; JSON output is selected by the environment variable " + environmentOutput
		}
		return conflictingOptions(self, "--short and JSON output contradict each other", cause)
	}
	if short {
		if _, err := fmt.Fprintln(a.inv.Stdout, build.Version); err != nil {
			return fmt.Errorf("write the version: %w", err)
		}
		return nil
	}

	if a.form == outputJSON {
		return output.WriteDocument(a.inv.Stdout, versionDocument{
			Document:             a.newDocument(schemaVersion, self, nil),
			Version:              build.Version,
			Revision:             output.Optional(build.Revision),
			BuiltAt:              output.OptionalTimestamp(build.Time),
			Platform:             build.Platform,
			ConfigurationFormats: []int{configurationFormat},
			StateFormats:         []int{stateFormat},
			Schemas:              schemas(),
			MinimumEngineVersion: minimumEngineVersion,
		})
	}

	revision, builtAt := "not recorded", "not recorded"
	if build.Revision != "" {
		revision = build.Revision
	}
	if !build.Time.IsZero() {
		builtAt = string(output.TimestampOf(build.Time))
	}
	var listed []string
	for _, schema := range schemas() {
		listed = append(listed, string(schema))
	}
	p := &printer{w: a.inv.Stdout}
	for _, row := range []struct{ label, value string }{
		{"Version:", build.Version},
		{"Revision:", revision},
		{"Built:", builtAt},
		{"Platform:", build.Platform},
		{"Configuration format:", strconv.Itoa(configurationFormat)},
		{"State format:", strconv.Itoa(stateFormat)},
		{"Schemas:", strings.Join(listed, ", ")},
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
