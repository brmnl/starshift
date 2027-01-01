package static

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/ingress/line"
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

// SchemaVersion identifies the document of the version command.
const SchemaVersion output.Schema = "version/v1"

// VersionDocument is the JSON document of the version command.
type VersionDocument struct {
	output.Document
	Version              string            `json:"version"`
	Revision             *string           `json:"revision"`
	BuiltAt              *output.Timestamp `json:"built_at"`
	Platform             string            `json:"platform"`
	ConfigurationFormats []int             `json:"configuration_formats"`
	StateFormats         []int             `json:"state_formats"`
	Schemas              []output.Schema   `json:"schemas"`
	MinimumEngineVersion string            `json:"minimum_engine_version"`
	// Ingress states the image of the ingress that this version creates
	// an ingress from, or null in a version that names none.
	Ingress *IngressImage `json:"ingress"`
}

// IngressImage is what a version states about the image of the ingress
// (docs/spec/06-ingress.md, ING-002): the repository of the image, the
// lines that the version supports, and the minimum supported version of
// Caddy. A version holds no version and no digest of an image.
type IngressImage struct {
	Repository          string `json:"repository"`
	Lines               []int  `json:"lines"`
	MinimumCaddyVersion string `json:"minimum_caddy_version"`
}

// Version runs the command version: it prints what the program reports
// about itself. With short it prints the version number alone. schemas
// holds the schema identifiers of the JSON documents that this version
// writes, in ascending order.
func Version(c *Call, short bool, schemas []output.Schema) error {
	ingress := &IngressImage{Repository: line.Repository, Lines: line.Supported(), MinimumCaddyVersion: line.MinimumCaddy}
	build := c.Build
	if short {
		if _, err := fmt.Fprintln(c.Stdout, build.Version); err != nil {
			return fmt.Errorf("write the version: %w", err)
		}
		return nil
	}

	if c.JSON {
		return output.WriteDocument(c.Stdout, VersionDocument{
			Document:             c.Document(SchemaVersion, nil),
			Version:              build.Version,
			Revision:             output.Optional(build.Revision),
			BuiltAt:              output.OptionalTimestamp(build.Time),
			Platform:             build.Platform,
			ConfigurationFormats: []int{configurationFormat},
			StateFormats:         []int{stateFormat},
			Schemas:              schemas,
			MinimumEngineVersion: minimumEngineVersion,
			Ingress:              ingress,
		})
	}

	revision, builtAt := "not recorded", "not recorded"
	if build.Revision != "" {
		revision = build.Revision
	}
	if !build.Time.IsZero() {
		builtAt = string(output.TimestampOf(build.Time))
	}
	listed := make([]string, 0, len(schemas))
	for _, schema := range schemas {
		listed = append(listed, string(schema))
	}
	lines := make([]string, 0, len(ingress.Lines))
	for _, supported := range ingress.Lines {
		lines = append(lines, strconv.Itoa(supported))
	}
	shared := ingress.Repository + ", line " + strings.Join(lines, ", ") + ", Caddy " + ingress.MinimumCaddyVersion + " or later"
	p := &printer{w: c.Stdout}
	for _, row := range []struct{ label, value string }{
		{"Version:", build.Version},
		{"Revision:", revision},
		{"Built:", builtAt},
		{"Platform:", build.Platform},
		{"Configuration format:", strconv.Itoa(configurationFormat)},
		{"State format:", strconv.Itoa(stateFormat)},
		{"Schemas:", strings.Join(listed, ", ")},
		{"Docker Engine:", minimumEngineVersion + " or later"},
		{"Ingress:", shared},
	} {
		p.printf("%-21s  %s\n", row.label, row.value)
	}
	if p.err != nil {
		return fmt.Errorf("write the version: %w", p.err)
	}
	return nil
}
