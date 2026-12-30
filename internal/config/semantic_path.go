package config

import (
	"errors"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
)

// The rules of this file concern the paths on the operator machine
// (CFG-038). A relative path is resolved against the project root and
// stays inside it. Of a project file only the existence, the kind and the
// links are looked at, through the project root; no file is opened.

// paths checks every path of the effective configuration that names a
// file or a directory of the project.
func (s *semantics) paths() {
	// The build paths are looked up in the source that is built, so they
	// are checked for their form only.
	build, _ := s.top.child(keyBuild)
	s.buildPaths(build)
	registry, _ := s.top.child("registry")
	verify, _ := registry.child("verify")
	s.projectFile(verify, "key")
	s.projectFile(verify, "trusted_root")
	ingress, _ := s.top.child("ingress")
	acme, _ := ingress.child("acme")
	s.projectFile(acme, "ca_root")

	services, _ := s.top.child(keyServices)
	tasks, _ := s.top.child(keyTasks)
	for _, holder := range append(services.children(), tasks.children()...) {
		definition, _ := holder.child(keyBuild)
		s.buildPaths(definition)
		files, _ := holder.child("files")
		for _, file := range files.elements() {
			s.projectFile(file, keySource)
		}
		routes, _ := holder.child("routes")
		for _, r := range routes.elements() {
			certificates, _ := r.child("client_certificates")
			s.projectFile(certificates, "ca")
		}
	}
	// The file of a secret source has its own rule for a missing file and
	// for its kind: a failed resolution. Only a relative path is a path of
	// the project.
	secrets, _ := s.top.child(keySecrets)
	for _, definition := range secrets.children() {
		file, found := definition.child("file")
		if name, ok := file.word(); found && ok && !strings.HasPrefix(name, "/") && !strings.HasPrefix(name, "~/") {
			if s.staysInside(file, name) {
				s.examine(file, name, false)
			}
		}
	}
}

// buildPaths checks the build context and the build file of one build
// map: the context is relative to the project root, the build file to the
// context, and neither leaves the project root.
func (s *semantics) buildPaths(build value) {
	if !build.isMap() {
		return
	}
	context := s.word(build, "context")
	if c, found := build.child("context"); found {
		if text, ok := c.word(); ok {
			s.staysInside(c, text)
		}
	}
	if file, found := build.child("dockerfile"); found {
		if text, ok := file.word(); ok {
			s.staysInside(file, path.Join(context, text))
		}
	}
}

// projectFile checks a key that names a file of the project.
func (s *semantics) projectFile(holder value, key string) {
	file, found := holder.child(key)
	name, ok := file.word()
	if !found || !ok {
		return
	}
	if s.staysInside(file, name) {
		s.examine(file, name, true)
	}
}

// staysInside reports a relative path that leaves the project root by its
// ".." components. It returns whether the path stays inside.
func (s *semantics) staysInside(v value, name string) bool {
	if filepath.IsLocal(filepath.FromSlash(name)) {
		return true
	}
	s.fault(codePathOutside, v, "the path"+quoted(v)+" leaves the project root; a relative path is resolved against the folder of the configuration file and stays inside it")
	return false
}

// examine looks at a path of the project that stays inside the project
// root by its form: a symbolic link that leads out of the project root is
// an error, a path that exists is a regular file, and with warn a path
// that does not exist is a warning.
func (s *semantics) examine(v value, name string, warn bool) {
	if s.files == nil {
		return
	}
	// The path is taken in its shortest form, as it is resolved against
	// the project root: a ".." takes back the component before it.
	name = path.Clean(name)
	info, err := s.files.Stat(filepath.FromSlash(name))
	switch {
	case err == nil && !info.Mode().IsRegular():
		s.fault(codePathKind, v, "the path"+quoted(v)+" names "+kindOf(info.Mode())+"; required is a regular file")
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		if warn {
			s.warn(codePathMissing, v, "the file"+quoted(v)+" does not exist in the project", "a command that uses the file needs it")
		}
	default:
		if link, target, found := s.leadingOut(name); found {
			message := "the path" + quoted(v) + " leaves the project root through a symbolic link"
			if quoted(v) != "" {
				message += ": " + link + " leads to " + target
			}
			s.fault(codePathOutside, v, message)
			return
		}
		s.warn(codePathUnread, v, "the path"+quoted(v)+" cannot be examined: "+reason(err), "")
	}
}

// leadingOut returns the first part of a path that is a symbolic link
// which does not resolve inside the project root, and where the link
// leads.
func (s *semantics) leadingOut(name string) (link, target string, found bool) {
	parts := strings.Split(name, "/")
	for i := range parts {
		prefix := filepath.FromSlash(strings.Join(parts[:i+1], "/"))
		info, err := s.files.Lstat(prefix)
		if err != nil {
			return "", "", false
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		if _, err := s.files.Stat(prefix); err == nil || errors.Is(err, fs.ErrNotExist) {
			continue
		}
		target, err := s.files.Readlink(prefix)
		if err != nil {
			return "", "", false
		}
		return filepath.ToSlash(prefix), target, true
	}
	return "", "", false
}

// kindOf names what a path is that is no regular file.
func kindOf(mode fs.FileMode) string {
	switch {
	case mode.IsDir():
		return "a directory"
	case mode&fs.ModeNamedPipe != 0:
		return "a named pipe"
	case mode&fs.ModeSocket != 0:
		return "a socket"
	case mode&fs.ModeDevice != 0:
		return "a device"
	}
	return "no regular file"
}

// reason returns the cause of an error of the file system without the
// path, which the diagnostic names itself.
func reason(err error) string {
	var pathError *fs.PathError
	if errors.As(err, &pathError) {
		return pathError.Err.Error()
	}
	return err.Error()
}
