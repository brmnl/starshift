package static

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// SchemaInit identifies the document of the command init.
const SchemaInit output.Schema = "init/v1"

// InitDocument is the JSON document of the command init.
type InitDocument struct {
	output.Document
	// File is the path of the file that was created.
	File string `json:"file"`
	// ProjectSource states where the project name came from, and
	// ImageSource where the image comes from. Image is null where the
	// option names none.
	ProjectSource InitSource `json:"project_source"`
	Image         *string    `json:"image"`
	ImageSource   InitSource `json:"image_source"`
	// Servers holds the servers of the file, in the order given.
	Servers []InitServer `json:"servers"`
	// ToFillIn names the values that the file still needs.
	ToFillIn []string `json:"to_fill_in"`
	// NotRead names the Docker Compose files of the directory, which the
	// command does not read.
	NotRead []string `json:"not_read"`
}

// InitServer is a server of the file that init created.
type InitServer struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// InitSource states where a value of the file that init created came from.
type InitSource string

// The sources of a value. FromNowhere is that of an image that is still to
// be filled in.
const (
	FromOption     InitSource = "option"
	FromDirectory  InitSource = "directory"
	FromDockerfile InitSource = "dockerfile"
	FromNowhere    InitSource = "none"
)

// InitSources returns every source of a value.
func InitSources() []InitSource {
	return []InitSource{FromOption, FromDirectory, FromDockerfile, FromNowhere}
}

// InitOptions holds the options of the command init. An option that was
// not given is nil or empty.
type InitOptions struct {
	Project   *string
	Addresses []string
	Image     *string
}

// composeNames returns the names of a Docker Compose file.
func composeNames() []string {
	return []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}
}

// Init runs the command init: it creates a starter configuration file
// (CFG-040). It writes that one file, never over an existing one, and
// reads no content of any file. It
// returns the path of the file, or an empty path when it created none.
func Init(ctx context.Context, c *Call, opts InitOptions) (string, error) {
	path := c.ConfigFile
	if path == "" {
		path = config.DefaultName
	}
	switch {
	case c.EmptyConfigOption || strings.HasSuffix(path, string(filepath.Separator)):
		return "", c.invalidOption("the path "+strconv.Quote(c.ConfigFile)+" names no file to create", "the option --config and the variable STARSHIFT_CONFIG take the path of a file")
	case config.IsTemplateName(path):
		return "", c.invalidOption("init creates no template file: "+strconv.Quote(path), "the name of the file to create does not end in .tmpl")
	}
	starter, projectSource, err := c.starter(opts)
	if err != nil {
		return "", err
	}
	doc := InitDocument{File: filepath.Clean(path), ProjectSource: projectSource, ToFillIn: []string{}, Servers: []InitServer{}}
	for i, address := range starter.Addresses {
		doc.Servers = append(doc.Servers, InitServer{Name: starter.ServerName(i), Address: address})
	}

	// Every file is reached through the directory that holds the new one,
	// so no name leads out of it.
	directory, name := filepath.Dir(path), filepath.Base(path)
	root, err := os.OpenRoot(directory)
	if err != nil {
		return "", writeFailed(path, err)
	}
	defer func() { _ = root.Close() }()
	existing, err := present(root, append([]string{name}, config.Candidates()...), true)
	if err != nil {
		return "", writeFailed(path, err)
	}
	if len(existing) > 0 {
		return "", alreadyExists(filepath.Join(directory, existing[0]))
	}
	dockerfile, err := present(root, []string{"Dockerfile"}, false)
	if err != nil {
		return "", writeFailed(path, err)
	}
	if doc.NotRead, err = present(root, composeNames(), false); err != nil {
		return "", writeFailed(path, err)
	}
	switch {
	case starter.Image != "":
		doc.Image = &starter.Image
		doc.ImageSource = FromOption
	case len(dockerfile) > 0:
		doc.ImageSource = FromDockerfile
	default:
		doc.ImageSource = FromNowhere
		doc.ToFillIn = append(doc.ToFillIn, "image")
	}
	if len(starter.Addresses) == 0 {
		doc.ToFillIn = append(doc.ToFillIn, "servers")
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := create(root, name, starter.Text()); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", alreadyExists(path)
		}
		return "", writeFailed(path, err)
	}
	if c.JSON {
		doc.Document = c.Document(SchemaInit, nil)
		doc.Project = output.Optional(starter.Project)
		return doc.File, output.WriteDocument(c.Stdout, doc)
	}
	return doc.File, c.writeCreated(doc, starter, len(dockerfile) > 0)
}

// starter returns the content of the file from the options, and where the
// project name came from.
func (c *Call) starter(opts InitOptions) (config.Starter, InitSource, error) {
	starter, source := config.Starter{Addresses: opts.Addresses}, FromOption
	if opts.Project != nil {
		starter.Project = *opts.Project
		if reason := config.CheckProject(starter.Project); reason != "" {
			return starter, source, c.invalidOption(strconv.Quote(starter.Project)+" is not a value of --project", reason)
		}
	} else {
		directory, err := os.Getwd()
		if err != nil {
			return starter, source, fmt.Errorf("read the name of the current working directory: %w", err)
		}
		source = FromDirectory
		name := filepath.Base(directory)
		starter.Project = config.ProjectName(name)
		if reason := config.CheckProject(starter.Project); reason != "" {
			e := c.invalidOption("no project name results from the name of the current directory, "+strconv.Quote(name), "it gives "+strconv.Quote(starter.Project)+"; "+reason)
			e.Next = append([]exit.Action{{Action: "name the project with --project", Command: "starshift init --project <name>"}}, e.Next...)
			return starter, source, e
		}
	}
	for i, address := range opts.Addresses {
		if reason := config.CheckAddress(address); reason != "" {
			return starter, source, c.invalidOption(strconv.Quote(address)+" is not a value of --address", reason)
		}
		if slices.Contains(opts.Addresses[:i], address) {
			return starter, source, c.invalidOption("--address names "+strconv.Quote(address)+" twice", "two servers of a project have different addresses")
		}
	}
	if opts.Image != nil {
		starter.Image = *opts.Image
		if reason := config.CheckImage(starter.Image); reason != "" {
			return starter, source, c.invalidOption(strconv.Quote(starter.Image)+" is not a value of --image", reason)
		}
	}
	return starter, source, nil
}

// invalidOption returns the usage error of an option value with which init
// creates nothing.
func (c *Call) invalidOption(message, cause string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageInvalidValue,
		Message:  message,
		Cause:    cause,
		Observed: "no file was created and nothing was changed",
		Next:     slices.Clone(c.Help),
	}
}

func alreadyExists(path string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ConfigExists,
		Message:  "the configuration file " + path + " exists already",
		Cause:    "init never overwrites a file, and creates none beside a configuration file",
		Observed: "no file was created and nothing was changed",
		Next:     []exit.Action{{Action: "check the existing file", Command: "starshift config validate"}, {Action: "or remove it, then run init again"}},
	}
}

func writeFailed(path string, err error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.ConfigWriteFailed,
		Message:  "the configuration file " + path + " cannot be written",
		Cause:    err.Error(),
		Observed: "no configuration file was left and nothing else was changed",
		Next:     []exit.Action{{Action: "check that the directory exists and that the account may write to it, then run the command again"}},
	}
}

// present returns the names that exist in a directory, each once and in
// the order given. The name of a directory counts only with directories.
func present(root *os.Root, names []string, directories bool) ([]string, error) {
	found := []string{}
	for _, name := range names {
		info, err := root.Lstat(name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return nil, err
		case !directories && info.IsDir():
		case !slices.Contains(found, name):
			found = append(found, name)
		}
	}
	return found, nil
}

// create writes a new file. It fails when the name exists, whatever the
// name is that of, and leaves no part of a file that could not be written.
func create(root *os.Root, name, text string) error {
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = file.WriteString(text)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return errors.Join(err, root.Remove(name))
	}
	return nil
}

// writeCreated writes the result as text: each value with its source, and
// what the file still needs.
func (c *Call) writeCreated(doc InitDocument, starter config.Starter, hasDockerfile bool) error {
	p := &printer{w: c.Stdout}
	p.printf("Created %s\n", output.Line(doc.File))
	source := "from --project"
	if doc.ProjectSource == FromDirectory {
		source = "from the name of the current directory"
	}
	p.printf("  Project: %s (%s)\n", starter.Project, source)
	switch {
	case starter.Image != "" && hasDockerfile:
		p.printf("  Image:   %s (from --image), built from the Dockerfile that was found\n", starter.Image)
	case starter.Image != "":
		p.printf("  Image:   %s (from --image); no Dockerfile was found\n", starter.Image)
	case hasDockerfile:
		p.printf("  Image:   built from the project (a Dockerfile was found)\n")
	default:
		p.printf("  Image:   no Dockerfile was found; give --image or add a build setting\n")
	}
	for _, server := range doc.Servers {
		p.printf("  Server:  %s at %s (from --address)\n", server.Name, server.Address)
	}
	if len(doc.Servers) == 0 {
		p.printf("  Servers: none; fill in the key servers\n")
	}
	p.printf("  Service: web\n")
	p.printf("No public exposure is configured: the file holds no route, no published port and no readiness check.\n")
	if len(doc.NotRead) > 0 {
		p.printf("Not read: %s. The guide for the migration from Docker Compose in the documentation describes the steps.\n", strings.Join(doc.NotRead, ", "))
	}
	next := "starshift config validate"
	if doc.File != config.DefaultName {
		next = output.CommandLine([]string{"starshift", "config", "validate", "--config", doc.File})
	}
	p.printf("Next: complete the file, then check it: %s\n", next)
	if p.err != nil {
		return fmt.Errorf("write the result: %w", p.err)
	}
	return nil
}
