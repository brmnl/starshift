package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// templateSuffix ends the name of a template file.
const templateSuffix = ".tmpl"

// candidates returns the names under which the configuration file is
// looked for in the current working directory.
func candidates() []string {
	return []string{"starshift.yaml", "starshift.yml", "starshift.yaml.tmpl", "starshift.yml.tmpl"}
}

// Source identifies the configuration file of a project.
type Source struct {
	// Name is the path of the file as diagnostics show it: relative to
	// the current working directory.
	Name string
	// Path is the path that the file is read from.
	Path string
	// Root is the project root: the directory that contains the file.
	// Relative paths of the configuration are resolved against it.
	Root string
	// Template reports whether the file is a template file: its name ends
	// in ".tmpl".
	Template bool
}

// Locate finds the configuration file. dir is the current working
// directory, and an empty dir is that of the process. explicit is the path
// given with --config or STARSHIFT_CONFIG; a relative one is resolved
// against dir. Without it, exactly one candidate name must exist in dir: no
// parent directory is searched and no other file is read.
//
// An error of Locate is a *SourceError.
func Locate(dir, explicit string) (Source, error) {
	if dir == "" {
		dir = "."
	}
	if explicit != "" {
		return locateExplicit(dir, explicit)
	}
	var found []string
	for _, name := range candidates() {
		path := filepath.Join(dir, name)
		_, err := os.Lstat(path)
		switch {
		case err == nil:
			found = append(found, name)
		case errors.Is(err, fs.ErrNotExist):
		default:
			return Source{}, sourceError(
				fmt.Sprintf("the configuration file %s cannot be read", path),
				err.Error(),
				"check the permissions of the directory",
			)
		}
	}
	switch len(found) {
	case 0:
		return Source{}, notFound(dir)
	case 1:
		return Source{
			Name:     found[0],
			Path:     filepath.Join(dir, found[0]),
			Root:     dir,
			Template: strings.HasSuffix(found[0], templateSuffix),
		}, nil
	default:
		ambiguous := sourceError(
			fmt.Sprintf("the configuration file is ambiguous: %s holds %s", absolute(dir), list(found)),
			"a project root holds exactly one of "+list(candidates()),
			"remove all but one of the files, or name one with --config",
		)
		ambiguous.Kind = SourceAmbiguous
		return Source{}, ambiguous
	}
}

// locateExplicit returns the source of a path that was given explicitly.
// No candidate is considered.
func locateExplicit(dir, explicit string) (Source, error) {
	path := explicit
	name := filepath.Clean(explicit)
	if filepath.IsAbs(explicit) {
		if rel, err := filepath.Rel(absolute(dir), explicit); err == nil {
			name = rel
		}
	} else {
		path = filepath.Join(dir, explicit)
	}
	const next = "check the path given with --config or STARSHIFT_CONFIG"
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		missing := sourceError(fmt.Sprintf("the configuration file %s does not exist", explicit), err.Error(), next)
		missing.Kind = SourceNotFound
		return Source{}, missing
	case err != nil:
		return Source{}, sourceError(fmt.Sprintf("the configuration file %s cannot be read", explicit), err.Error(), next)
	case info.IsDir():
		return Source{}, sourceError(
			fmt.Sprintf("the path %s of the configuration file is a directory", explicit),
			"a configuration is one file",
			next,
		)
	}
	return Source{
		Name:     name,
		Path:     path,
		Root:     filepath.Dir(path),
		Template: strings.HasSuffix(path, templateSuffix),
	}, nil
}

// notFound returns the error for a directory without a candidate. A
// candidate in a parent directory is named as a hint and never used.
func notFound(dir string) *SourceError {
	err := sourceError(
		"no configuration file was found in "+absolute(dir),
		"the directory holds none of "+list(candidates())+"; parent directories are not searched",
		"run the command in the project root, or name the file with --config or STARSHIFT_CONFIG",
	)
	err.Kind = SourceNotFound
	if hint := inParent(dir); hint != "" {
		err.Observed = "a parent directory holds " + hint + ", which was not used; " + err.Observed
	}
	return err
}

// inParent returns the path of the nearest candidate in a parent directory
// of dir, or an empty string.
func inParent(dir string) string {
	current := absolute(dir)
	for {
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
		for _, name := range candidates() {
			path := filepath.Join(current, name)
			if _, err := os.Lstat(path); err == nil {
				return path
			}
		}
	}
}

// read returns the content of the configuration file. The file is opened
// through its project root, so a name that leads out of the root through a
// symbolic link is not read. A file larger than the size limit is not read
// either: the result is then the diagnostic of the limit.
func read(source Source) ([]byte, *Diagnostic, error) {
	fail := func(cause string) ([]byte, *Diagnostic, error) {
		return nil, nil, sourceError(
			fmt.Sprintf("the configuration file %s cannot be read", source.Name),
			cause,
			"check the path and the permissions of the file",
		)
	}
	name := filepath.Base(source.Path)
	if !filepath.IsLocal(name) {
		return fail("the path names no file")
	}
	root, err := os.OpenRoot(source.Root)
	if err != nil {
		return fail(err.Error())
	}
	data, size, err := readRegular(root, name)
	if closeErr := root.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fail(err.Error())
	}
	if size > maxSize {
		d := sizeExceeded(source.Name, size)
		return nil, &d, nil
	}
	return data, nil, nil
}

// readRegular reads a regular file of at most the size limit below root. It
// returns the size of a larger file without its content. Anything but a
// regular file is an error, so that reading never waits for a pipe or a
// device.
func readRegular(root *os.Root, name string) (data []byte, size int64, err error) {
	info, err := root.Stat(name)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a regular file", name)
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, 0, err
	}
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}()
	if info, err = file.Stat(); err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a regular file", name)
	}
	if info.Size() > maxSize {
		return nil, info.Size(), nil
	}
	data, err = io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil {
		return nil, 0, err
	}
	return data, int64(len(data)), nil
}

// nothingLoaded is what is observed when the configuration file cannot be
// found or read.
const nothingLoaded = "no configuration was loaded and nothing was changed"

// sourceError returns the error for a configuration file that cannot be
// found or read.
func sourceError(message, cause, next string) *SourceError {
	return &SourceError{Message: message, Cause: cause, Observed: nothingLoaded, Next: next}
}

// absolute returns dir as an absolute path, or dir itself when the
// working directory of the process cannot be determined.
func absolute(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	return abs
}

// list joins names for a sentence: "a, b and c".
func list(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
