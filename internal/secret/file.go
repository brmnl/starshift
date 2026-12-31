package secret

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/brmnl/starshift/internal/exit"
)

// homePrefix starts a path below the home directory of the user who runs
// starshift. No other expansion takes place (SCT-003).
const homePrefix = "~/"

// opener gives access to a file by its name: an *os.Root for a path of
// the project, and unconfined for a path that SCT-003 permits outside it.
type opener interface {
	Stat(name string) (fs.FileInfo, error)
	OpenFile(name string, flag int, perm fs.FileMode) (*os.File, error)
}

// unconfined reaches a file by an absolute path. SCT-003 permits an
// absolute path and a leading "~/" for the file of a secret, so such a
// file can lie outside the project root, and a symbolic link in its path
// is followed.
type unconfined struct{}

func (unconfined) Stat(name string) (fs.FileInfo, error) {
	return os.Stat(name)
}

func (unconfined) OpenFile(name string, flag int, perm fs.FileMode) (*os.File, error) {
	return os.OpenFile(name, flag, perm) //nolint:gosec // SCT-003 permits an absolute path for the file of a secret; the path comes from the configuration of the operator machine only (SCT-015).
}

// location is where the file of a secret lies.
type location struct {
	// project is true for a relative path, which is resolved against the
	// folder of the configuration file and stays inside the project
	// root. name is then the path below that folder.
	project bool
	// name is the path that is opened.
	name string
	// shown is the path for the command that corrects the mode of the
	// file: a path that the user can give to a program.
	shown string
}

// locate resolves the path of a file source as SCT-003 and CFG-038 state.
// It looks at no file.
func (r *Resolver) locate(definition Definition) (location, *fault) {
	written := definition.Source
	switch {
	case strings.HasPrefix(written, homePrefix):
		if !filepath.IsAbs(r.options.Home) {
			return location{}, &fault{
				code:   exit.SecretSourceMissing,
				reason: definition.origin() + " cannot be read: the home directory of the user is not known",
				cause:  "a leading ~/ stands for the home directory of the user who runs starshift",
				next:   []exit.Action{{Action: "set HOME to the home directory, or name the file by an absolute path"}},
			}
		}
		name := filepath.Join(r.options.Home, filepath.FromSlash(strings.TrimPrefix(written, homePrefix)))
		return location{name: name, shown: name}, nil
	case path.IsAbs(written):
		name := filepath.Clean(filepath.FromSlash(written))
		return location{name: name, shown: name}, nil
	}
	name := filepath.FromSlash(written)
	if !filepath.IsLocal(name) {
		return location{}, outsideRoot(definition)
	}
	name = filepath.Clean(name)
	return location{project: true, name: name, shown: filepath.Join(r.options.Root, name)}, nil
}

// identity returns the text by which two file sources are the same: the
// path that they resolve to (SCT-008). A path that cannot be resolved is
// identical to itself only.
func (r *Resolver) identity(definition Definition) string {
	where, failed := r.locate(definition)
	if failed != nil {
		return "unresolved\x00" + definition.Source
	}
	if where.project {
		return "project\x00" + where.name
	}
	return "absolute\x00" + where.name
}

// readFile reads the source file under the rules of the table of SCT-003:
// the path refers to a regular file, directly or through symbolic links,
// its permission bits grant no access to the group or to others, and it
// has at most 1 MiB. A relative path is opened through the project root,
// which it does not leave, also not through a symbolic link.
func (r *Resolver) readFile(definition Definition) ([]byte, *fault) {
	file, failed := r.openFile(definition)
	if failed != nil {
		return nil, failed
	}
	defer func() { _ = file.Close() }()
	content, err := io.ReadAll(io.LimitReader(file, maxContent+1))
	switch {
	case err != nil:
		clear(content)
		return nil, unreadable(definition, err)
	case len(content) > maxContent:
		clear(content)
		return nil, tooLarge(definition)
	}
	return content, nil
}

// openFile opens the source file for reading, after the checks of
// readFile that need no content: the path, the kind, the permission bits
// and the size of the file. It reads nothing. The caller closes the file.
func (r *Resolver) openFile(definition Definition) (*os.File, *fault) {
	where, failed := r.locate(definition)
	if failed != nil {
		return nil, failed
	}
	var files opener = unconfined{}
	if where.project {
		root, err := os.OpenRoot(r.options.Root)
		if err != nil {
			return nil, unreadable(definition, err)
		}
		// Nothing was written through the root, so the error of Close
		// reports no lost data.
		defer func() { _ = root.Close() }()
		files = root
	}
	info, err := files.Stat(where.name)
	if err != nil {
		if where.project && leavesRoot(files, where.name) {
			return nil, outsideRoot(definition)
		}
		return nil, unreadable(definition, err)
	}
	if failed := checkFile(definition, where, info); failed != nil {
		return nil, failed
	}
	// The file is opened without blocking and without becoming the
	// terminal of the process, and what was opened is checked again: the
	// path can name another file by now.
	file, err := files.OpenFile(where.name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, unreadable(definition, err)
	}
	info, err = file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, unreadable(definition, err)
	}
	if failed := checkFile(definition, where, info); failed != nil {
		_ = file.Close()
		return nil, failed
	}
	return file, nil
}

// checkFile checks the kind, the permission bits and the size of the file
// of a secret.
func checkFile(definition Definition, where location, info fs.FileInfo) *fault {
	mode := info.Mode()
	switch {
	case !mode.IsRegular():
		return &fault{
			code:   exit.SecretSourceInvalid,
			reason: definition.origin() + " is " + kindOf(mode) + ", not a regular file",
			cause:  "the file of a secret is a regular file, named directly or through symbolic links",
			next:   []exit.Action{{Action: "let file of the secret name a regular file"}},
		}
	case mode.Perm()&0o077 != 0:
		return &fault{
			code:   exit.SecretFilePermissions,
			reason: fmt.Sprintf("%s has the mode %04o, which grants access to the group or to others", definition.origin(), mode.Perm()),
			cause:  "the permission bits of the file of a secret grant access to its owner only",
			next:   []exit.Action{{Action: "remove the access of the group and of others", Command: "chmod 600 -- " + shellWord(where.shown)}},
		}
	case info.Size() > maxContent:
		return tooLarge(definition)
	}
	return nil
}

// leavesRoot reports whether a path below the project root leaves it
// through a symbolic link: a part of the path is a link that does not
// resolve inside the root, while the place that it names can exist.
func leavesRoot(files opener, name string) bool {
	root, ok := files.(*os.Root)
	if !ok {
		return false
	}
	parts := strings.Split(name, string(filepath.Separator))
	for i := range parts {
		prefix := filepath.Join(parts[:i+1]...)
		info, err := root.Lstat(prefix)
		if err != nil {
			return false
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		if _, err := root.Stat(prefix); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission) {
			return true
		}
	}
	return false
}

// outsideRoot returns the fault of a relative path that leaves the
// project root.
func outsideRoot(definition Definition) *fault {
	return &fault{
		code:   exit.SecretSourceInvalid,
		reason: definition.origin() + " lies outside the project root",
		cause: "a relative path is resolved against the folder of the configuration file and stays inside the project root, " +
			"also where a part of it is a symbolic link",
		next: []exit.Action{{Action: "name a file inside the project root, or name the file by an absolute path"}},
	}
}

// unreadable returns the fault of a file that does not exist or cannot be
// read. The cause is the message of the operating system without the
// path, which the reason names.
func unreadable(definition Definition, err error) *fault {
	reason := definition.origin() + " cannot be read"
	if errors.Is(err, fs.ErrNotExist) {
		reason = definition.origin() + " does not exist"
	}
	cause := err.Error()
	var pathError *fs.PathError
	if errors.As(err, &pathError) {
		cause = pathError.Err.Error()
	}
	return &fault{
		code:   exit.SecretSourceMissing,
		reason: reason,
		cause:  cause,
		next:   []exit.Action{{Action: "create the file and make it readable for the user who runs starshift, or correct file of the secret"}},
	}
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

// shellWord writes a path as one word of a command line that a message
// shows to the user. The word is never run by starshift.
func shellWord(text string) string {
	plain := text != ""
	for i := 0; i < len(text) && plain; i++ {
		c := text[i]
		plain = c == '/' || c == '.' || c == '_' || c == '-' || c == '+' || c == ':' || c == '@' || c == '%' ||
			(c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
	}
	if plain {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}
