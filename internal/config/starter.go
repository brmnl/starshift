package config

import (
	"fmt"
	"strings"
)

// SchemaURL is the address of the published schema of the format version
// that this version of starshift writes (CFG-046). It is the same for
// every release, so a file that names it stays valid. Nothing of starshift
// opens it: an editor reads it from the first line of a configuration.
const SchemaURL = "https://github.com/brmnl/starshift/releases/latest/download/config-v1.schema.json"

// DefaultName is the name of the configuration file that the command init
// creates.
const DefaultName = "starshift.yaml"

// Candidates returns the names under which the configuration file is
// looked for.
func Candidates() []string {
	return candidates()
}

// IsTemplateName reports whether a path names a template file.
func IsTemplateName(path string) bool {
	return strings.HasSuffix(path, templateSuffix)
}

// Starter is the content of a configuration file that the command init
// creates (CFG-040).
type Starter struct {
	Project string
	// Addresses holds the addresses of the servers in the order given.
	Addresses []string
	// Image is the repository of the image, or empty.
	Image string
}

// ServerName returns the name of the server with the given index, counted
// from 0.
func (s Starter) ServerName(index int) string {
	return fmt.Sprintf("server-%d", index+1)
}

// ProjectName derives a project name from the name of a directory: in
// lower case, and with a hyphen for every character that a project name
// does not hold. The result is not a valid name for every directory.
func ProjectName(directory string) string {
	return strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' {
			return c
		}
		return '-'
	}, strings.ToLower(directory))
}

// CheckProject returns why a text is no project name, or an empty string.
func CheckProject(name string) string {
	switch {
	case !isName(name):
		return "a project name has " + nameRule
	case name == reservedProjectName:
		return "the project name " + reservedProjectName + " is reserved"
	}
	return ""
}

// CheckAddress returns why a text is no address of a server, or an empty
// string.
func CheckAddress(address string) string {
	return whyNot(newSchema().top.member("servers").named.alternative(formMap).member("host"), address)
}

// CheckImage returns why a text is no repository of the project image, or
// an empty string.
func CheckImage(repository string) string {
	return whyNot(newSchema().top.member(keyImage), repository)
}

// whyNot returns why a key does not take a text, or an empty string.
func whyNot(f *form, text string) string {
	if f.takes(text) {
		return ""
	}
	return "required is " + f.requires()
}

// Text returns the text of the file. It holds nothing that was not given:
// no route, no published port and no readiness check.
func (s Starter) Text() string {
	var b strings.Builder
	b.WriteString("# yaml-language-server: $schema=" + SchemaURL + "\n")
	fmt.Fprintf(&b, "version: %d\n", FormatVersion)
	project := s.Project
	if needsQuotes(project) || project == "null" {
		project = quoteJSON(project)
	}
	b.WriteString("project: " + project + "\n")
	if s.Image != "" {
		b.WriteString("image: " + quoteJSON(s.Image) + "\n")
	}
	b.WriteString("\n")
	if len(s.Addresses) == 0 {
		b.WriteString("# Add at least one server, for example:\n#   server-1:\n#     host: <address>\nservers: {}\n")
	} else {
		b.WriteString("servers:\n")
		for i, address := range s.Addresses {
			fmt.Fprintf(&b, "  %s:\n    host: %s\n", s.ServerName(i), quoteJSON(address))
		}
	}
	// A service states where it runs as soon as there is a choice.
	service := "  web: {}\n"
	if len(s.Addresses) > 1 {
		names := make([]string, len(s.Addresses))
		for i := range names {
			names[i] = s.ServerName(i)
		}
		service = "  web:\n    servers: [" + strings.Join(names, ", ") + "]\n"
	}
	b.WriteString("\nservices:\n" + service + "\n" +
		"# Further keys, each with its type, default and meaning, are in the\n" +
		"# configuration reference:\n" +
		"#   registry, build     where the image is published and how it is built\n" +
		"#   services.web        port, routes, environment, health, resources\n" +
		"#   secrets             values that are kept out of this file\n" +
		"#   tasks, hooks        commands of the project and when they run\n" +
		"#   environments        what differs between staging and production\n")
	return b.String()
}
