package transport

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/brmnl/starshift/internal/exit"
)

const (
	// applicationFolder is the folder of starshift below XDG_RUNTIME_DIR.
	applicationFolder = "starshift"
	// temporaryPrefix begins the name of a runtime directory that lies in
	// the temporary directory of the system, beside the files of others.
	temporaryPrefix = "starshift-"
	// defaultTempDir is the temporary directory when TMPDIR names none.
	defaultTempDir = "/tmp"

	// The modes of the folders and files of starshift on the operator
	// machine: no access for the group or for others.
	privateDirMode  fs.FileMode = 0o700
	privateFileMode fs.FileMode = 0o600
	othersMask      fs.FileMode = 0o077

	// randomNameLength is the length of the random part of the name of a
	// runtime directory, which holds 128 bits from the random source of
	// the system.
	randomNameLength = 26
	// createAttempts limits the attempts to create a runtime directory.
	createAttempts = 8
)

// RuntimeDir is the runtime directory of one invocation: a private
// directory with an unpredictable name that holds the generated
// configuration and the control sockets of the SSH connections. It never
// holds private key material.
//
// The directory has the mode 0700 and its files the mode 0600. While the
// invocation lives, it holds a lock on the directory. The lock ends with
// the process, so a later invocation recognises a directory that a killed
// invocation left (RemoveStaleRuntimeDirs).
type RuntimeDir struct {
	path   string
	name   string
	parent *os.Root
	root   *os.Root

	// mu guards lock, which is nil when the directory has been removed.
	mu   sync.Mutex
	lock *os.File
}

// NewRuntimeDir creates the runtime directory of the invocation: below
// $XDG_RUNTIME_DIR/starshift when XDG_RUNTIME_DIR names a usable
// directory, otherwise in the temporary directory of the system. The
// caller removes it with Remove when the invocation ends, also after a
// failure or a signal.
//
// A folder $XDG_RUNTIME_DIR/starshift that exists and grants access to
// the group or to others is refused with exit class 4.
func NewRuntimeDir(env Environment) (*RuntimeDir, error) {
	location, err := locateRuntime(env)
	if err != nil {
		return nil, err
	}
	parent, err := os.OpenRoot(location.folder)
	if err != nil {
		return nil, runtimeFailure(location.folder, err)
	}
	for range createAttempts {
		name := location.prefix + rand.Text()
		if err := parent.Mkdir(name, privateDirMode); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return nil, errors.Join(runtimeFailure(location.folder, err), parent.Close())
		}
		directory, claimed, err := claim(parent, location.folder, name)
		if err != nil {
			return nil, errors.Join(
				runtimeFailure(filepath.Join(location.folder, name), err),
				parent.RemoveAll(name),
				parent.Close(),
			)
		}
		if claimed {
			return directory, nil
		}
	}
	return nil, errors.Join(
		runtimeFailure(location.folder, errors.New("no private directory could be created")),
		parent.Close(),
	)
}

// claim takes the lock of a directory that was just created, sets its
// mode and opens it. It reports false when the directory is no longer the
// one that was created: an invocation that removes stale directories may
// take a directory that is not locked yet.
func claim(parent *os.Root, folder, name string) (*RuntimeDir, bool, error) {
	lock, err := parent.Open(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	claimed := false
	defer func() {
		if !claimed {
			// The directory is not used; the error of closing adds nothing.
			_ = lock.Close()
		}
	}()
	free, err := lockExclusive(lock)
	if err != nil || !free {
		return nil, false, err
	}
	if same, err := sameDirectory(parent, name, lock); err != nil || !same {
		return nil, false, err
	}
	// The mode is set again, because the file mode creation mask of the
	// process may have removed permissions of the owner.
	if err := lock.Chmod(privateDirMode); err != nil {
		return nil, false, err
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, false, err
	}
	claimed = true
	return &RuntimeDir{
		path:   filepath.Join(folder, name),
		name:   name,
		parent: parent,
		root:   root,
		lock:   lock,
	}, true, nil
}

// Path returns the absolute path of the runtime directory.
func (d *RuntimeDir) Path() string {
	return d.path
}

// WriteFile creates a file with the mode 0600 in the runtime directory
// and returns its path. The file is created exclusively: a name that
// exists is an error.
func (d *RuntimeDir) WriteFile(name string, content []byte) (string, error) {
	if !filepath.IsLocal(name) || strings.ContainsRune(name, filepath.Separator) {
		return "", fmt.Errorf("transport: %q is not the name of a file in the runtime directory", name)
	}
	file, err := d.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateFileMode)
	if err != nil {
		return "", runtimeFailure(d.path, err)
	}
	err = file.Chmod(privateFileMode)
	if err == nil {
		_, err = file.Write(content)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", runtimeFailure(d.path, err)
	}
	return filepath.Join(d.path, name), nil
}

// replaceFile writes the content to a file of the runtime directory that
// WriteFile created, in one step: a process that opens the file finds the
// old or the new content.
func (d *RuntimeDir) replaceFile(name string, content []byte) error {
	next := name + ".new"
	if err := d.removeFile(next); err != nil {
		return runtimeFailure(d.path, err)
	}
	if _, err := d.WriteFile(next, content); err != nil {
		return err
	}
	if err := d.root.Rename(next, name); err != nil {
		return runtimeFailure(d.path, err)
	}
	return nil
}

// createFile creates an empty file with the mode 0600 in the runtime
// directory and returns it, open for appending. A name that exists is an
// error. The caller closes the file.
func (d *RuntimeDir) createFile(name string) (*os.File, error) {
	file, err := d.root.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE|os.O_EXCL, privateFileMode)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(privateFileMode); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

// readFile returns the first bytes of a file of the runtime directory, at
// most limit of them. A file that does not exist has no content.
func (d *RuntimeDir) readFile(name string, limit int64) ([]byte, error) {
	file, err := d.root.Open(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	content, err := io.ReadAll(io.LimitReader(file, limit))
	return content, errors.Join(err, file.Close())
}

// removeFile deletes a file of the runtime directory. A file that does
// not exist is no error.
func (d *RuntimeDir) removeFile(name string) error {
	if err := d.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// has reports whether the runtime directory holds something under name.
func (d *RuntimeDir) has(name string) bool {
	_, err := d.root.Lstat(name)
	return err == nil
}

// trimFile empties a file of the runtime directory that has grown beyond
// limit bytes. A process that appends to the file continues at its new
// end.
func (d *RuntimeDir) trimFile(name string, limit int64) error {
	info, err := d.root.Lstat(name)
	if err != nil || info.Size() <= limit {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	file, err := d.root.OpenFile(name, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	return file.Close()
}

// Remove deletes the runtime directory with everything in it and gives
// up its lock. A second call does nothing. It is safe for use by several
// goroutines: an invocation that ends at once removes the directory
// while its work may still run.
func (d *RuntimeDir) Remove() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.lock == nil {
		return nil
	}
	err := errors.Join(
		d.root.Close(),
		d.parent.RemoveAll(d.name),
		d.parent.Close(),
		d.lock.Close(),
	)
	d.lock = nil
	return err
}

// Abandon ends the use of the runtime directory at once, as Remove does,
// except for the entries that keep accepts: those stay in the directory,
// and everything else in it is deleted. The lock is given up, so a later
// invocation finds the directory stale with the kept entries and calls
// its leftover function with them (RemoveStaleRuntimeDirs). Without a
// kept entry the directory is removed. An invocation that ends at once
// calls it in place of Remove, so that a marker of what it leaves outside
// the directory, such as a local registry, survives it
// (docs/spec/03-build-and-images.md, IMG-037). A second call, and a call
// after Remove, does nothing; it is safe for use by several goroutines.
func (d *RuntimeDir) Abandon(keep func(name string) bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.lock == nil {
		return nil
	}
	names, err := d.lock.Readdirnames(-1)
	problems := []error{err}
	kept := false
	for _, name := range names {
		if keep(name) {
			kept = true
			continue
		}
		problems = append(problems, d.root.RemoveAll(name))
	}
	problems = append(problems, d.root.Close())
	if !kept {
		problems = append(problems, d.parent.RemoveAll(d.name))
	}
	problems = append(problems, d.parent.Close(), d.lock.Close())
	d.lock = nil
	return errors.Join(problems...)
}

// Stale is a runtime directory that a killed invocation left, as the
// leftover function of RemoveStaleRuntimeDirs sees it while the lock of
// the directory is held.
type Stale struct {
	// Entries holds the names of the entries of the directory.
	Entries []string
	root    *os.Root
}

// ReadFile returns the first bytes of a file of the directory, at most
// limit of them. The file is opened through a root of the directory.
func (s Stale) ReadFile(name string, limit int64) ([]byte, error) {
	if s.root == nil {
		return nil, fs.ErrNotExist
	}
	file, err := s.root.Open(name)
	if err != nil {
		return nil, err
	}
	content, err := io.ReadAll(io.LimitReader(file, limit))
	return content, errors.Join(err, file.Close())
}

// RemoveStaleRuntimeDirs deletes the runtime directories that killed
// invocations of the same user left: those whose lock is free, which
// means that the process that created them no longer exists. Static
// commands do not call it.
//
// Before a directory is deleted, and while its lock is held, leftover is
// called with the directory and the names of its entries, so that the
// caller removes what
// the killed invocation left outside the directory and the directory
// names (docs/spec/03-build-and-images.md, IMG-037). When leftover
// returns an error the directory stays, and a later invocation calls it
// again; the error is returned. A nil leftover deletes every stale
// directory.
func RemoveStaleRuntimeDirs(env Environment, leftover func(stale Stale) error) error {
	location, err := locateRuntime(env)
	if err != nil {
		return err
	}
	parent, err := os.OpenRoot(location.folder)
	if err != nil {
		return fmt.Errorf("opening %s: %w", location.folder, err)
	}
	directory, err := parent.Open(".")
	if err != nil {
		return errors.Join(fmt.Errorf("opening %s: %w", location.folder, err), parent.Close())
	}
	names, err := directory.Readdirnames(-1)
	problems := []error{err, directory.Close()}
	for _, name := range names {
		if isRuntimeName(name, location.prefix) {
			problems = append(problems, removeIfStale(parent, name, leftover))
		}
	}
	return errors.Join(append(problems, parent.Close())...)
}

// removeIfStale deletes one directory of the user when no process holds
// its lock, after leftover accepted its entries. The lock is held during
// the removal, so an invocation that has just created a directory with
// this name notices the removal.
func removeIfStale(parent *os.Root, name string, leftover func(Stale) error) error {
	info, err := parent.Lstat(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if !info.IsDir() || !ownedByUser(info) {
		return nil
	}
	lock, err := parent.Open(name)
	if err != nil {
		return err
	}
	free, err := lockExclusive(lock)
	if err == nil && free {
		var same bool
		if same, err = sameDirectory(parent, name, lock); err == nil && same {
			err = leftoverOf(parent, name, lock, leftover)
			if err == nil {
				err = parent.RemoveAll(name)
			}
		}
	}
	return errors.Join(err, lock.Close())
}

// leftoverOf calls leftover with the stale directory name of parent,
// which is open as directory. A nil leftover accepts every directory.
func leftoverOf(parent *os.Root, name string, directory *os.File, leftover func(Stale) error) error {
	if leftover == nil {
		return nil
	}
	names, err := directory.Readdirnames(-1)
	if err != nil {
		return err
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return err
	}
	err = leftover(Stale{Entries: names, root: root})
	return errors.Join(err, root.Close())
}

// runtimeLocation is the folder in which runtime directories are created
// and the fixed start of their names.
type runtimeLocation struct {
	folder string
	prefix string
}

// locateRuntime returns the folder of the runtime directories and creates
// $XDG_RUNTIME_DIR/starshift when it is missing.
func locateRuntime(env Environment) (runtimeLocation, error) {
	if !usableRuntimeDir(env.RuntimeDir) {
		return runtimeLocation{folder: temporaryFolder(env.TempDir), prefix: temporaryPrefix}, nil
	}
	folder := filepath.Join(env.RuntimeDir, applicationFolder)
	base, err := os.OpenRoot(env.RuntimeDir)
	if err != nil {
		return runtimeLocation{}, runtimeFailure(folder, err)
	}
	info, err := privateFolder(base, applicationFolder)
	if err = errors.Join(err, base.Close()); err != nil {
		return runtimeLocation{}, runtimeFailure(folder, err)
	}
	if !info.IsDir() || !ownedByUser(info) || info.Mode().Perm()&othersMask != 0 {
		return runtimeLocation{}, &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.RuntimeDirectory,
			Message:  fmt.Sprintf("the folder %s is not private: it must be a directory of the user with the mode %04o", visible(folder), privateDirMode),
			Cause:    fmt.Sprintf("the folder exists with the mode %04o, or it is no directory or belongs to another user", info.Mode().Perm()),
			Observed: notStarted,
			Next:     []exit.Action{{Action: fmt.Sprintf("set the mode of the folder to %04o, or remove it so that it is created again", privateDirMode)}},
		}
	}
	return runtimeLocation{folder: folder}, nil
}

// temporaryFolder returns the temporary directory of the system from the
// value of TMPDIR: the value when it is an absolute path, otherwise /tmp.
// It reads and creates nothing.
func temporaryFolder(value string) string {
	if !filepath.IsAbs(value) {
		return defaultTempDir
	}
	return filepath.Clean(value)
}

// privateFolder creates the folder with the private mode when it is
// missing, and returns what exists under its name.
func privateFolder(base *os.Root, name string) (fs.FileInfo, error) {
	err := base.Mkdir(name, privateDirMode)
	switch {
	case err == nil:
		// The mode is set again, because the file mode creation mask of
		// the process may have removed permissions of the owner.
		if err := base.Chmod(name, privateDirMode); err != nil {
			return nil, err
		}
	case !errors.Is(err, fs.ErrExist):
		return nil, err
	}
	return base.Lstat(name)
}

// usableRuntimeDir reports whether the value of XDG_RUNTIME_DIR names a
// directory that can hold private files: an absolute path of a directory
// that belongs to the user and grants no access to the group or to
// others.
func usableRuntimeDir(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	if err != nil {
		// A value that names nothing usable selects the temporary
		// directory; it is no failure.
		return false
	}
	return info.IsDir() && ownedByUser(info) && info.Mode().Perm()&othersMask == 0
}

// isRuntimeName reports whether name has the form of the name of a
// runtime directory: the prefix and the random part.
func isRuntimeName(name, prefix string) bool {
	random, ok := strings.CutPrefix(name, prefix)
	if !ok || len(random) != randomNameLength {
		return false
	}
	for i := range len(random) {
		c := random[i]
		if (c < 'A' || c > 'Z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

// ownedByUser reports whether the file belongs to the user that runs
// starshift.
func ownedByUser(info fs.FileInfo) bool {
	status, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(status.Uid) == os.Getuid()
}

// lockExclusive takes the exclusive lock of an open file or directory
// without waiting. It reports false when another open file holds the
// lock. The lock ends when the file is closed and when its process ends.
func lockExclusive(file *os.File) (bool, error) {
	connection, err := file.SyscallConn()
	if err != nil {
		return false, err
	}
	var lockErr error
	err = connection.Control(func(descriptor uintptr) {
		lockErr = syscall.Flock(int(descriptor), syscall.LOCK_EX|syscall.LOCK_NB)
	})
	switch {
	case err != nil:
		return false, err
	case errors.Is(lockErr, syscall.EWOULDBLOCK):
		return false, nil
	case lockErr != nil:
		return false, lockErr
	}
	return true, nil
}

// sameDirectory reports whether name in parent still is the open
// directory, and not a file that took its place.
func sameDirectory(parent *os.Root, name string, open *os.File) (bool, error) {
	current, err := parent.Lstat(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	held, err := open.Stat()
	if err != nil {
		return false, err
	}
	return held.IsDir() && ownedByUser(held) && os.SameFile(current, held), nil
}

func runtimeFailure(path string, err error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.RuntimeDirectory,
		Message:  fmt.Sprintf("the runtime directory in %s could not be prepared", visible(path)),
		Cause:    visible(err.Error()),
		Observed: notStarted,
		Next:     []exit.Action{{Action: "make sure that XDG_RUNTIME_DIR or the temporary directory of the system can be written to and has free space"}},
	}
}
