package static

import (
	"context"
	"fmt"
	"strconv"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/output"
)

// SchemaConfigShow identifies the document of the command config show.
const SchemaConfigShow output.Schema = "config-show/v1"

// ConfigShowDocument is the JSON document of the command config show.
type ConfigShowDocument struct {
	output.Document
	// File is the path of the configuration file as diagnostics show it.
	File     string `json:"file"`
	Template bool   `json:"template"`
	// Server is the server whose view of the configuration is shown, or
	// null without the option --servers.
	Server *string `json:"server"`
	// Config is the effective configuration as a JSON object, or the part
	// of it at the key path that the command line names.
	Config ShownJSON `json:"config"`
	// Provenance maps the key path of every scalar, every list and every
	// empty map of Config to its origin, or is null without the option
	// --provenance.
	Provenance ProvenanceJSON `json:"provenance"`
}

// unknownKeyPath returns the usage error of a key path that names no part
// of the effective configuration.
func (c *Call) unknownKeyPath(path, environment string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:   exit.Usage,
		Code:    exit.UsageInvalidValue,
		Message: fmt.Sprintf("%s is not a key path of the effective configuration", strconv.Quote(path)),
		Cause: fmt.Sprintf("the effective configuration of the environment %s holds no value at that key path; "+
			"a key path is written like services.web.command[0]", environment),
		Observed: "the configuration was loaded and nothing was printed; no server was contacted and nothing was changed",
		Next: append([]exit.Action{{
			Action:  "print the whole effective configuration to see its key paths",
			Command: "starshift config show",
		}}, c.Help...),
	}
}

// ConfigShow runs the command config show: it prints the effective
// configuration of the selected environment, or the part of it at the key
// path that the command line names as its argument. provenance adds the
// origin of every value (CFG-044).
func ConfigShow(ctx context.Context, c *Call, provenance bool) error {
	loaded, err := Load(ctx, c)
	if err != nil {
		return err
	}
	cfg, environment := loaded.Config, loaded.Environment

	// With --servers the configuration is shown as it applies to the one
	// server that the selection gives. No server is contacted.
	effective, server := loaded.Effective, ""
	if len(c.Servers) > 0 {
		inv, err := inventory.New(effective)
		if err != nil {
			return fmt.Errorf("build the inventory: %w", err)
		}
		selected, err := inv.OneServer(c.Servers)
		if err != nil {
			return err
		}
		applied, found := effective.OnServer(selected.Name)
		if !found {
			return fmt.Errorf("apply the configuration to the server %s: the effective configuration does not hold it", selected.Name)
		}
		effective, server = applied, selected.Name
	}

	shown := cfg.Display(effective)
	path := ""
	if len(c.Arguments) > 0 {
		path = c.Arguments[0]
		part, found := shown.Lookup(path)
		if !found || path == "" {
			return c.unknownKeyPath(path, environment)
		}
		shown = part
	}

	// The warnings of the configuration are printed once, on standard
	// error.
	loaded.WriteWarnings(c)

	if c.JSON {
		doc := ConfigShowDocument{
			Document: c.Document(SchemaConfigShow, nil),
			File:     cfg.Source.Name,
			Template: cfg.Source.Template,
			Config:   ShownJSON{value: shown},

			Provenance: ProvenanceJSON{value: shown, path: path, asked: provenance},
		}
		doc.Project = output.Optional(cfg.Project)
		doc.Environment = output.Optional(environment)
		doc.Server = output.Optional(server)
		for _, d := range loaded.Warnings {
			doc.Warnings = append(doc.Warnings, output.WarningEntry{
				Code:    output.WarningCode(d.Code),
				Message: d.String(),
				Scope:   output.ScopeOf(exit.Scope{}),
			})
		}
		return output.WriteDocument(c.Stdout, doc)
	}

	p := &printer{w: c.Stdout}
	p.printf("# Project: %s\n", yamlString(cfg.Project))
	p.printf("# Environment: %s\n", yamlString(environment))
	p.printf("# Configuration file: %s\n", yamlString(cfg.Source.Name))
	if server != "" {
		p.printf("# Server: %s\n", yamlString(server))
	}
	if path != "" {
		p.printf("# Key path: %s\n", yamlString(path))
	}
	if provenance && shown.Kind == config.KindList && len(shown.Items) > 0 {
		// No line of the output holds the list itself.
		p.printf("# Origin: %s\n", shown.Origin)
	}
	(&yamlWriter{printer: p, origins: provenance}).document(shown)
	if p.err != nil {
		return fmt.Errorf("write the effective configuration: %w", p.err)
	}
	return nil
}
