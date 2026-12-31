package transport

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/exit"
)

const (
	// The folder of starshift in the project root and its files for the
	// trust in servers. The paths are constants: no value of the
	// configuration names them.
	projectFolder     = ".starshift"
	projectKnownHosts = "known_hosts"
	projectTrustLock  = "trust.lock"

	// projectKnownHostsPath names the project file in messages.
	projectKnownHostsPath = projectFolder + "/" + projectKnownHosts

	// The start and the end of the name of the file in which a new content
	// of the project file is written before it replaces the file.
	replacementStart = "." + projectKnownHosts + "."
	replacementEnd   = ".tmp"

	// trustLockWait is the time a writer waits for the lock of the project
	// file, and trustLockPause the time between two attempts to take it.
	trustLockWait  = 30 * time.Second
	trustLockPause = 100 * time.Millisecond

	// The modes of the folder and of the files when starshift creates
	// them, before the file mode creation mask of the process applies.
	// The files hold public data and are meant to be committed.
	projectDirMode  fs.FileMode = 0o755
	projectFileMode fs.FileMode = 0o644
)

// ProjectTrust is the record of trusted host keys of a project: the file
// .starshift/known_hosts in the project root, with its lock file
// .starshift/trust.lock. The file has the format of the known hosts files
// of OpenSSH and holds public data.
//
// Every access goes through the project root, so that no link can lead it
// outside the project. A change replaces the file in one step, under an
// exclusive lock on the lock file.
type ProjectTrust struct {
	root string
	// wait and pause are the times of the lock, which tests shorten.
	wait  time.Duration
	pause time.Duration
	// sleep waits between two attempts to take the lock.
	sleep func(ctx context.Context, wait time.Duration) error
}

// NewProjectTrust returns the record of the project whose root is the
// given directory, the one that contains the configuration file. It reads
// and creates nothing.
func NewProjectTrust(root string) (*ProjectTrust, error) {
	if !filepath.IsAbs(root) || !utf8.ValidString(root) || strings.ContainsFunc(root, unicode.IsControl) {
		return nil, errors.New("transport: the project root is not an absolute path without control characters")
	}
	return &ProjectTrust{root: filepath.Clean(root), wait: trustLockWait, pause: trustLockPause, sleep: sleep}, nil
}

// WithSleep returns the record of the same project with another way to
// wait between two attempts to take its lock: a function that waits for
// the duration, or until ctx ends, which is an error. The time that a
// writer waits for the lock is counted in these waits. A nil function
// leaves the wait on the clock.
func (p *ProjectTrust) WithSleep(wait func(ctx context.Context, wait time.Duration) error) *ProjectTrust {
	if wait == nil {
		return p
	}
	other := *p
	other.sleep = wait
	return &other
}

// File returns the absolute path of the project file. The file need not
// exist.
func (p *ProjectTrust) File() string {
	return filepath.Join(p.root, projectFolder, projectKnownHosts)
}

// TrustRecord is one record of the project file: a key under a lookup
// name in clear text.
type TrustRecord struct {
	// Name is the lookup name: the address, or "[address]:port" for a
	// port other than 22.
	Name string
	// Key is the recorded key.
	Key HostKey
	// Comment is the comment of the line, the server name for a line that
	// starshift wrote.
	Comment string
	// Line is the number of the line in the file, from 1.
	Line int
}

// RecordedKeysError reports that the project file holds, under a lookup
// name, a key that is none of the keys to be recorded. Nothing was
// written. Such keys are replaced only on request.
type RecordedKeysError struct {
	// Name is the lookup name.
	Name string
	// Recorded holds the records of the file under that name.
	Recorded []TrustRecord
}

// Error names the lookup name.
func (e *RecordedKeysError) Error() string {
	return fmt.Sprintf("the project file %s holds other keys for %s", projectKnownHostsPath, e.Name)
}

// Records returns the records of the project file, in the order of their
// lines. Lines of other kinds, such as lines with a marker, a pattern or
// a hashed name, are not returned. A file that does not exist has no
// records.
func (p *ProjectTrust) Records() ([]TrustRecord, error) {
	content, err := p.read()
	if err != nil {
		return nil, err
	}
	return records(parseKnownHosts(content)), nil
}

// Holds reports, for each lookup name, whether the project file holds a
// key for it: a line with a host key, or with the key of a certificate
// authority, whose names hold the lookup name as the OpenSSH client
// decides it. A line that revokes a key holds none. A file that does not
// exist holds no key. The file is read once, and nothing is written.
func (p *ProjectTrust) Holds(names []string) ([]bool, error) {
	content, err := p.read()
	if err != nil {
		return nil, err
	}
	lines := parseKnownHosts(content)
	held := make([]bool, len(names))
	for i, name := range names {
		for _, line := range lines {
			if line.marker != markerRevoked && line.names(name) {
				held[i] = true
				break
			}
		}
	}
	return held, nil
}

// records returns the records among the lines of a known hosts file.
func records(lines []knownHostsLine) []TrustRecord {
	var found []TrustRecord
	for i, line := range lines {
		if line.isRecord() {
			found = append(found, TrustRecord{Name: line.hosts, Key: line.key, Comment: line.comment, Line: i + 1})
		}
	}
	return found
}

// Add records the keys under the lookup name, with the server name as the
// comment of each line, and reports whether the file was changed. A key
// that the file holds under that name is not written again.
//
// When the file holds under that name a key that is none of the given
// keys, nothing is written and the error is a *RecordedKeysError: Add
// never adds to and never replaces the keys of a host that the file
// knows by other keys.
func (p *ProjectTrust) Add(ctx context.Context, name string, keys []HostKey, server string) (bool, error) {
	return p.change(ctx, name, keys, server, false)
}

// Replace records the keys under the lookup name and removes every other
// record under that name, and reports whether the file was changed. Lines
// with a marker, lines with a pattern or a hashed name and the lines of
// other names stay as they are.
func (p *ProjectTrust) Replace(ctx context.Context, name string, keys []HostKey, server string) (bool, error) {
	return p.change(ctx, name, keys, server, true)
}

// change makes one change of the project file: it takes the lock, reads
// the file again, and replaces it in one step when its content changes.
// The folder, the lock file and the file are created when missing.
//
// A context that has ended begins no change, and a context that ends
// while the lock is awaited ends the wait: nothing is created or written
// then, and the error wraps the cause of the context. From the lock on
// the change is completed whatever becomes of the context, so that a
// signal leaves the file as it was or with the whole change.
func (p *ProjectTrust) change(ctx context.Context, name string, keys []HostKey, server string, replace bool) (changed bool, err error) {
	if ctx.Err() != nil {
		return false, fmt.Errorf("recording host keys in the project file: %w", context.Cause(ctx))
	}
	switch {
	case !validLookupName(name):
		return false, errors.New("transport: the lookup name is neither an address nor an address in brackets with a port")
	case !validName(server):
		return false, errors.New("transport: the comment of a record is not the name of a server")
	case len(keys) == 0 || slices.ContainsFunc(keys, HostKey.IsZero):
		return false, errors.New("transport: a record needs one or more keys")
	}
	root, err := os.OpenRoot(p.root)
	if err != nil {
		return false, p.failure("the project root cannot be opened", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	if err := root.MkdirAll(projectFolder, projectDirMode); err != nil {
		return false, p.failure("the folder "+projectFolder+" cannot be created", err)
	}
	lock, err := p.lock(ctx, root)
	if err != nil {
		return false, err
	}
	// Closing the lock file gives the lock up. The file itself stays.
	defer func() { err = errors.Join(err, lock.Close()) }()

	content, mode, err := p.readIn(root)
	if err != nil {
		return false, err
	}
	next, changed, err := merge(parseKnownHosts(content), name, keys, server, replace)
	if err != nil {
		return false, err
	}
	// A file that an invocation left when it was killed is not in use:
	// this invocation holds the lock.
	if err := p.removeReplacements(root); err != nil {
		return false, p.failure("a file that an earlier change left cannot be removed", err)
	}
	if !changed {
		return false, nil
	}
	if err := p.replaceFile(root, formatKnownHosts(next), mode); err != nil {
		return false, p.failure("the file "+projectKnownHostsPath+" cannot be replaced", err)
	}
	return true, nil
}

// merge returns the lines of the file after the keys were recorded under
// the name, and whether they differ from the lines given. Every line that
// is not removed stays as it stands. Names are compared without regard to
// case, as OpenSSH compares them.
func merge(lines []knownHostsLine, name string, keys []HostKey, comment string, replace bool) ([]knownHostsLine, bool, error) {
	var kept []knownHostsLine
	var held []HostKey
	var others []TrustRecord
	changed := false
	for i, line := range lines {
		if !line.isRecord() || !strings.EqualFold(line.hosts, name) {
			kept = append(kept, line)
			continue
		}
		if slices.Contains(keys, line.key) {
			kept = append(kept, line)
			held = append(held, line.key)
			continue
		}
		if !replace {
			others = append(others, TrustRecord{Name: line.hosts, Key: line.key, Comment: line.comment, Line: i + 1})
		}
		changed = true
	}
	if len(others) > 0 {
		return nil, false, &RecordedKeysError{Name: name, Recorded: others}
	}
	for _, key := range keys {
		if slices.Contains(held, key) {
			continue
		}
		held = append(held, key)
		kept = append(kept, parseKnownHostsLine(recordLine(name, key, comment)))
		changed = true
	}
	return kept, changed, nil
}

// lock takes the exclusive lock on the lock file and returns the open
// file, which holds the lock until it is closed. The lock file is created
// when missing and is never written to, deleted or replaced. A writer
// that does not obtain the lock within the wait records nothing.
func (p *ProjectTrust) lock(ctx context.Context, root *os.Root) (*os.File, error) {
	name := path.Join(projectFolder, projectTrustLock)
	file, err := root.OpenFile(name, os.O_RDONLY|os.O_CREATE, projectFileMode)
	if err != nil {
		return nil, p.failure("the lock file "+name+" cannot be opened", err)
	}
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		if err == nil {
			err = errors.New("it is no regular file")
		}
		return nil, errors.Join(p.failure("the lock file "+name+" cannot be used", err), file.Close())
	}
	for waited := time.Duration(0); ; waited += p.pause {
		free, err := lockExclusive(file)
		if err != nil {
			return nil, errors.Join(p.failure("the lock file "+name+" cannot be locked", err), file.Close())
		}
		if free {
			return file, nil
		}
		if waited >= p.wait {
			return nil, errors.Join(&exit.StructuredError{
				Class:    exit.Refused,
				Code:     exit.TrustLock,
				Message:  fmt.Sprintf("the lock of the file %s was not obtained within %s", projectKnownHostsPath, spell(p.wait)),
				Cause:    fmt.Sprintf("another invocation holds the lock on %s while it records trust in this project", name),
				Observed: "nothing was recorded, and the files of the project are unchanged",
				Next:     []exit.Action{{Action: "run the command again when the other invocation has ended"}},
			}, file.Close())
		}
		if err := p.sleep(ctx, p.pause); err != nil {
			if cause := context.Cause(ctx); cause != nil {
				err = cause
			}
			return nil, errors.Join(fmt.Errorf("waiting for the lock of the project file: %w", err), file.Close())
		}
	}
}

// read returns the content of the project file. A file that does not
// exist has no content.
func (p *ProjectTrust) read() ([]byte, error) {
	root, err := os.OpenRoot(p.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, p.failure("the project root cannot be opened", err)
	}
	content, _, err := p.readIn(root)
	return content, errors.Join(err, root.Close())
}

// readIn returns the content of the project file and its permission
// bits, through the open project root. A file that does not exist has no
// content and the mode zero.
func (p *ProjectTrust) readIn(root *os.Root) ([]byte, fs.FileMode, error) {
	file, err := root.Open(path.Join(projectFolder, projectKnownHosts))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, 0, nil
		}
		return nil, 0, p.failure("the file "+projectKnownHostsPath+" cannot be opened below the project root", err)
	}
	content, mode, err := readRegular(file, maxKnownHostsSize)
	if err = errors.Join(err, file.Close()); err != nil {
		return nil, 0, p.failure("the file "+projectKnownHostsPath+" cannot be read", err)
	}
	return content, mode, nil
}

// readRegular returns the content and the permission bits of an open
// file. A file that is no regular file, or that holds more than limit
// bytes, is an error.
func readRegular(file *os.File, limit int64) ([]byte, fs.FileMode, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, errors.New("it is no regular file")
	}
	content, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, 0, err
	}
	if int64(len(content)) > limit {
		return nil, 0, fmt.Errorf("it holds more than %d bytes", limit)
	}
	return content, info.Mode().Perm(), nil
}

// replaceFile writes the content to a new file beside the project file
// and renames it over the project file, so that an interrupted write
// leaves the previous content. A file that existed keeps its permission
// bits.
func (p *ProjectTrust) replaceFile(root *os.Root, content []byte, mode fs.FileMode) (err error) {
	replacement := path.Join(projectFolder, replacementStart+rand.Text()+replacementEnd)
	file, err := root.OpenFile(replacement, os.O_WRONLY|os.O_CREATE|os.O_EXCL, projectFileMode)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			// The project file is unchanged. A replacement that stays is
			// removed by the next change.
			err = errors.Join(err, removeIfPresent(root, replacement))
		}
	}()
	if mode != 0 {
		err = file.Chmod(mode)
	}
	if err == nil {
		_, err = file.Write(content)
	}
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := root.Rename(replacement, path.Join(projectFolder, projectKnownHosts)); err != nil {
		return err
	}
	folder, err := root.Open(projectFolder)
	if err != nil {
		return err
	}
	return errors.Join(folder.Sync(), folder.Close())
}

// removeReplacements deletes the files that interrupted changes left
// beside the project file.
func (p *ProjectTrust) removeReplacements(root *os.Root) error {
	folder, err := root.Open(projectFolder)
	if err != nil {
		return err
	}
	names, err := folder.Readdirnames(-1)
	if err = errors.Join(err, folder.Close()); err != nil {
		return err
	}
	for _, name := range names {
		if strings.HasPrefix(name, replacementStart) && strings.HasSuffix(name, replacementEnd) {
			if err := removeIfPresent(root, path.Join(projectFolder, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func removeIfPresent(root *os.Root, name string) error {
	if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// failure reports that a trust file of the project cannot be used.
func (p *ProjectTrust) failure(what string, err error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.TrustFile,
		Message:  fmt.Sprintf("the trust records of the project cannot be used: %s", what),
		Cause:    visible(err.Error()),
		Observed: "nothing was recorded, and no server was changed",
		Next:     []exit.Action{{Action: fmt.Sprintf("make sure that the folder %s of the project can be written to and that %s and %s in it are regular files below the project root", projectFolder, projectKnownHosts, projectTrustLock)}},
	}
}
