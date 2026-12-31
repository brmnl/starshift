// Package pointer reads the pointer files of the switch module.
//
// A pointer file holds the upstream alias of the current container of one
// service, followed by one line feed, and nothing else. The files of a
// server lie below one directory, as <application>/<service>: the
// application is the name of a project and an environment, so that the
// services of two projects never share a file.
//
// A file is named by these two names and never by a path. Each name is
// checked, the file is opened through an os.Root of the directory, which no
// name and no link leaves, and neither the directory of the application nor
// the file may be a symbolic link. A read takes at most MaxSize bytes.
package pointer

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	// MaxSize is the largest size of a pointer file in bytes: a host name of
	// 253 characters and the line feed fit into it.
	MaxSize = 256
	// maxAlias is the largest length of an upstream alias: that of a host
	// name.
	maxAlias = 253
	// maxLabel is the largest length of one label of a host name.
	maxLabel = 63
	// maxName is the largest length of the name of an application or of a
	// service.
	maxName = 128
)

// The codes of the faults of a pointer file. They are part of the answers of
// the switch module and do not change within a line of the module.
const (
	// CodeMissing: the directory of the pointer files, the directory of the
	// application or the file does not exist.
	CodeMissing = "pointer_missing"
	// CodeNotRegular: the file is no regular file, the directory of the
	// application is no directory, or one of them is a symbolic link.
	CodeNotRegular = "pointer_not_regular"
	// CodeTooLarge: the file holds more than MaxSize bytes.
	CodeTooLarge = "pointer_too_large"
	// CodeMalformed: the content is not one upstream alias and one line
	// feed.
	CodeMalformed = "pointer_malformed"
	// CodeUnreadable: the file could not be read for another reason.
	CodeUnreadable = "pointer_unreadable"
)

// Error is the fault of a pointer file: a stable code and a description that
// names the file by its two names. It carries no content of the file.
type Error struct {
	// Code is one of the codes of this package.
	Code string
	// Detail says what was found.
	Detail string
}

// Error returns the description of the fault.
func (e *Error) Error() string {
	return e.Detail
}

// File names the pointer file of one service.
type File struct {
	directory   string
	application string
	service     string
}

// New returns the pointer file of a service below the directory. The
// directory is an absolute path in its shortest form. The names of the
// application and of the service are checked by CheckName.
func New(directory, application, service string) (File, error) {
	if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
		return File{}, errors.New("the directory of the pointer files is not an absolute path in its shortest form")
	}
	if err := CheckName(application); err != nil {
		return File{}, fmt.Errorf("name of the application: %w", err)
	}
	if err := CheckName(service); err != nil {
		return File{}, fmt.Errorf("name of the service: %w", err)
	}
	return File{directory: directory, application: application, service: service}, nil
}

// Directory returns the directory of the pointer files.
func (f File) Directory() string {
	return f.directory
}

// Name returns the path of the file below the directory of the pointer
// files, with a slash between the two names.
func (f File) Name() string {
	return f.application + "/" + f.service
}

// CheckName accepts the name of an application or of a service: 1 to 128
// lower-case letters, digits and hyphens, with a letter or a digit at its
// start and at its end. Such a name holds no path separator and no dot, so
// it names one entry of a directory and nothing above it.
func CheckName(name string) error {
	if name == "" {
		return errors.New("empty")
	}
	if len(name) > maxName {
		return fmt.Errorf("longer than %d characters", maxName)
	}
	for i := range len(name) {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' && i > 0 && i < len(name)-1:
		default:
			return errors.New("not lower-case letters, digits and hyphens with a letter or a digit at the start and at the end")
		}
	}
	return nil
}

// Read reads the file and returns the upstream alias that it holds. Every
// failure is an *Error.
func (f File) Read() (alias string, err error) {
	root, err := os.OpenRoot(f.directory)
	if err != nil {
		return "", f.fault(err, "the directory of the pointer files")
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil && err == nil {
			alias, err = "", f.fault(closeErr, "the directory of the pointer files")
		}
	}()

	// Lstat follows no link in the last element of a name, and the names
	// hold one element each.
	directory, err := root.Lstat(f.application)
	if err != nil {
		return "", f.fault(err, "the directory of the application")
	}
	if !directory.IsDir() {
		return "", &Error{Code: CodeNotRegular, Detail: fmt.Sprintf("pointer file %s: the directory of the application is no directory", f.Name())}
	}
	name := filepath.Join(f.application, f.service)
	listed, err := root.Lstat(name)
	if err != nil {
		return "", f.fault(err, "the file")
	}
	if !listed.Mode().IsRegular() {
		return "", &Error{Code: CodeNotRegular, Detail: fmt.Sprintf("pointer file %s: no regular file", f.Name())}
	}

	file, err := root.Open(name)
	if err != nil {
		return "", f.fault(err, "the file")
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && err == nil {
			alias, err = "", f.fault(closeErr, "the file")
		}
	}()
	// The file that was opened must be the regular file that was listed: a
	// link that took its place in between is refused.
	opened, err := file.Stat()
	if err != nil {
		return "", f.fault(err, "the file")
	}
	if !os.SameFile(listed, opened) {
		return "", &Error{Code: CodeNotRegular, Detail: fmt.Sprintf("pointer file %s: replaced by another file while it was opened", f.Name())}
	}

	content, err := io.ReadAll(io.LimitReader(file, MaxSize+1))
	if err != nil {
		return "", f.fault(err, "the file")
	}
	if len(content) > MaxSize {
		return "", &Error{Code: CodeTooLarge, Detail: fmt.Sprintf("pointer file %s: larger than %d bytes", f.Name(), MaxSize)}
	}
	alias, err = Parse(content)
	if err != nil {
		return "", &Error{Code: CodeMalformed, Detail: fmt.Sprintf("pointer file %s: %v", f.Name(), err)}
	}
	return alias, nil
}

// fault describes a failure of the operating system. The description names
// the file by its two names and the kind of the failure, and not the path
// that the operating system reported.
func (f File) fault(err error, what string) *Error {
	if errors.Is(err, fs.ErrNotExist) {
		return &Error{Code: CodeMissing, Detail: fmt.Sprintf("pointer file %s: %s does not exist", f.Name(), what)}
	}
	reason := "cannot be read"
	if errors.Is(err, fs.ErrPermission) {
		reason = "may not be read"
	}
	return &Error{Code: CodeUnreadable, Detail: fmt.Sprintf("pointer file %s: %s %s", f.Name(), what, reason)}
}

// Parse returns the upstream alias that the content of a pointer file holds.
// The content is the alias and one line feed: a file without the line feed
// was cut short. The alias is a host name of at most 253 characters, so the
// content can name a container on a network and nothing else.
func Parse(content []byte) (string, error) {
	if len(content) > MaxSize {
		return "", fmt.Errorf("larger than %d bytes", MaxSize)
	}
	alias, ended := strings.CutSuffix(string(content), "\n")
	if !ended {
		return "", errors.New("no line feed at the end")
	}
	if err := CheckAlias(alias); err != nil {
		return "", err
	}
	return alias, nil
}

// CheckAlias accepts a host name: labels of 1 to 63 letters, digits and
// hyphens, none with a hyphen at its start or at its end, joined by dots,
// with at most 253 characters in all.
func CheckAlias(alias string) error {
	if alias == "" {
		return errors.New("no upstream alias")
	}
	if len(alias) > maxAlias {
		return fmt.Errorf("upstream alias longer than %d characters", maxAlias)
	}
	for label := range strings.SplitSeq(alias, ".") {
		if label == "" || len(label) > maxLabel || label[0] == '-' || label[len(label)-1] == '-' {
			return errors.New("the upstream alias is no host name")
		}
		for i := range len(label) {
			c := label[i]
			letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
			if !letter && (c < '0' || c > '9') && c != '-' {
				return errors.New("the upstream alias is no host name")
			}
		}
	}
	return nil
}
