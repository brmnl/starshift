package output

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// Names of the environment variables that concern the local log files.
const (
	variableLogFiles      = "STARSHIFT_LOG_FILES"
	variableLogDir        = "STARSHIFT_LOG_DIR"
	variableLogMaxFiles   = "STARSHIFT_LOG_MAX_FILES"
	variableLogMaxAgeDays = "STARSHIFT_LOG_MAX_AGE_DAYS"
	variableStateHome     = "XDG_STATE_HOME"
	variableHome          = "HOME"
)

const (
	// logFilesOff is the value of STARSHIFT_LOG_FILES that turns the
	// local log files off.
	logFilesOff = "off"
	// defaultLogMaxFiles and defaultLogMaxAgeDays are the limits of the
	// retention when the variables set none.
	defaultLogMaxFiles   = 100
	defaultLogMaxAgeDays = 30

	// The folder of starshift below the state directory of the user, and
	// its folder of log files.
	stateFolder = "starshift"
	logsFolder  = "logs"

	// The modes of the folders and files: no access for the group or for
	// others.
	logDirMode  fs.FileMode = 0o700
	logFileMode fs.FileMode = 0o600
	othersMask  fs.FileMode = 0o077

	// logNameTime is the form of the start time in the name of a log
	// file, and logNameSuffix the end of the name.
	logNameTime   = "20060102T150405Z"
	logNameSuffix = ".jsonl"
	// logNameOperation is the number of characters of the operation
	// identifier in the name.
	logNameOperation = 8

	// createAttempts limits the attempts to create the log file.
	createAttempts = 3
)

// LogEnvironment holds the values of the environment variables that
// decide where the local log files lie and how many are kept. An empty
// value means that the variable is not set.
type LogEnvironment struct {
	// Files is the value of STARSHIFT_LOG_FILES.
	Files string
	// Dir is the value of STARSHIFT_LOG_DIR.
	Dir string
	// MaxFiles is the value of STARSHIFT_LOG_MAX_FILES.
	MaxFiles string
	// MaxAgeDays is the value of STARSHIFT_LOG_MAX_AGE_DAYS.
	MaxAgeDays string
	// StateHome is the value of XDG_STATE_HOME.
	StateHome string
	// Home is the value of HOME.
	Home string
}

// ReadLogEnvironment reads the variables of LogEnvironment through
// getenv, which returns the empty string for a variable that is not set.
func ReadLogEnvironment(getenv func(name string) string) LogEnvironment {
	return LogEnvironment{
		Files:      getenv(variableLogFiles),
		Dir:        getenv(variableLogDir),
		MaxFiles:   getenv(variableLogMaxFiles),
		MaxAgeDays: getenv(variableLogMaxAgeDays),
		StateHome:  getenv(variableStateHome),
		Home:       getenv(variableHome),
	}
}

// Enabled reports whether local log files are written: always, unless
// STARSHIFT_LOG_FILES is "off".
func (e LogEnvironment) Enabled() bool {
	return e.Files != logFilesOff
}

// Directory returns the directory of the local log files:
// STARSHIFT_LOG_DIR if it is set, otherwise $XDG_STATE_HOME/starshift/logs,
// otherwise ~/.local/state/starshift/logs. A value that is not an
// absolute path is ignored. It reports false when no value names a
// directory.
func (e LogEnvironment) Directory() (string, bool) {
	location, ok := e.location()
	if !ok {
		return "", false
	}
	return location.path(), true
}

// logLocation is the directory of the log files as it is reached: a base
// directory, which is of the operator, and the folders of starshift
// below it.
type logLocation struct {
	base    string
	folders []string
}

func (l logLocation) path() string {
	return filepath.Join(append([]string{l.base}, l.folders...)...)
}

func (e LogEnvironment) location() (logLocation, bool) {
	switch {
	case filepath.IsAbs(e.Dir):
		directory := filepath.Clean(e.Dir)
		if directory == filepath.Dir(directory) {
			// The root of the file system is no folder of starshift.
			return logLocation{}, false
		}
		return logLocation{base: filepath.Dir(directory), folders: []string{filepath.Base(directory)}}, true
	case filepath.IsAbs(e.StateHome):
		return logLocation{base: filepath.Clean(e.StateHome), folders: []string{stateFolder, logsFolder}}, true
	case filepath.IsAbs(e.Home):
		return logLocation{base: filepath.Join(e.Home, ".local", "state"), folders: []string{stateFolder, logsFolder}}, true
	default:
		return logLocation{}, false
	}
}

// maxFiles returns the number of log files that are kept.
func (e LogEnvironment) maxFiles() int {
	return numberFromOne(e.MaxFiles, defaultLogMaxFiles)
}

// maxAge returns the age after which a log file is deleted.
func (e LogEnvironment) maxAge() time.Duration {
	return time.Duration(numberFromOne(e.MaxAgeDays, defaultLogMaxAgeDays)) * 24 * time.Hour
}

// numberFromOne reads a whole number from 1. Another value gives the
// default: the command line refuses it before a log file is opened.
func numberFromOne(value string, fallback int) int {
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		return fallback
	}
	return n
}

// LogName is what the name of a local log file is made from.
type LogName struct {
	// Started is the start of the invocation.
	Started time.Time
	// Command is the command, such as "deploy" or "service restart".
	Command string
	// Operation is the operation identifier.
	Operation string
}

// File returns the name of the file: the start time in UTC, the command
// with hyphens for spaces, and the first 8 characters of the operation
// identifier, such as "20261229T101502Z-deploy-5c1e9a0b.jsonl".
func (n LogName) File() string {
	operation := n.Operation
	if len(operation) > logNameOperation {
		operation = operation[:logNameOperation]
	}
	return n.Started.UTC().Format(logNameTime) + "-" + strings.ReplaceAll(n.Command, " ", "-") + "-" + operation + logNameSuffix
}

// logNameStart returns the start time in the name of a local log file.
// It reports false for a name that does not have the form of such a
// name: retention touches no other file.
func logNameStart(name string) (time.Time, bool) {
	rest, ok := strings.CutSuffix(name, logNameSuffix)
	if !ok || len(rest) < len(logNameTime)+1 || rest[len(logNameTime)] != '-' {
		return time.Time{}, false
	}
	started, err := time.Parse(logNameTime, rest[:len(logNameTime)])
	if err != nil {
		return time.Time{}, false
	}
	words := strings.Split(rest[len(logNameTime)+1:], "-")
	if len(words) < 2 {
		return time.Time{}, false
	}
	operation := words[len(words)-1]
	if len(operation) != logNameOperation || strings.Trim(operation, "0123456789abcdef") != "" {
		return time.Time{}, false
	}
	for _, word := range words[:len(words)-1] {
		if word == "" || strings.Trim(word, "abcdefghijklmnopqrstuvwxyz") != "" {
			return time.Time{}, false
		}
	}
	return started, true
}

// LogFile is a file that holds the operation log of an invocation. It is
// an io.Writer: each write appends to the file at once, without a buffer,
// so the file holds every event that was written when its process ends.
// A caller can wrap it, for example to redact.
//
// A file never grows beyond 50 MiB: a write that would pass the limit is
// refused whole.
type LogFile struct {
	path    string
	file    *os.File
	written int64
	limit   int64
}

// errLogFileFull is the error of a write that would pass the size limit.
var errLogFileFull = errors.New("the log file has reached its size limit")

// Path returns the path of the file.
func (f *LogFile) Path() string {
	return f.path
}

// Write appends to the file.
func (f *LogFile) Write(p []byte) (int, error) {
	if f.written+int64(len(p)) > f.limit {
		return 0, errLogFileFull
	}
	n, err := f.file.Write(p)
	f.written += int64(n)
	return n, err
}

// Close closes the file and gives up the lock that marks the file of an
// invocation that still runs.
func (f *LogFile) Close() error {
	return f.file.Close()
}

// OpenLogFile creates the local log file of an invocation: one new file
// with the mode 0600 in the log directory, which is created with the
// mode 0700 where it is missing. Before that, it deletes the log files
// that are older than the age limit or not among the newest files, as
// the environment states. now is the time of the operator machine.
//
// The invocation holds a lock on its file until the file is closed or
// the process ends, so that no other invocation deletes the file of one
// that still runs.
//
// The result is one of four:
//
//   - no file, no warning and no error, when local log files are turned
//     off;
//   - the file, perhaps with a warning for an old file that could not be
//     deleted;
//   - no file and a warning, when the directory cannot be created or the
//     file cannot be created: this fails no command;
//   - an error with exit class 4, when a folder of starshift on the way
//     exists and grants access to the group or to others: the command
//     ends before it does anything else.
func OpenLogFile(env LogEnvironment, name LogName, now time.Time) (*LogFile, []WarningEntry, error) {
	if !env.Enabled() {
		return nil, nil, nil
	}
	location, ok := env.location()
	if !ok {
		return nil, []WarningEntry{logWarningEntry(WarningLogNotWritten,
			"no local log file is written: neither STARSHIFT_LOG_DIR nor XDG_STATE_HOME nor HOME names a directory by an absolute path")}, nil
	}
	root, err := openLogDirectory(location)
	if err != nil {
		var refusal *exit.StructuredError
		if errors.As(err, &refusal) {
			return nil, nil, refusal
		}
		return nil, []WarningEntry{logWarningEntry(WarningLogNotWritten,
			fmt.Sprintf("no local log file is written: the directory %s cannot be used: %v", location.path(), err))}, nil
	}
	var warnings []WarningEntry
	if err := removeOldLogFiles(root, env, now); err != nil {
		warnings = append(warnings, logWarningEntry(WarningLogNotDeleted,
			fmt.Sprintf("an old log file in %s could not be checked or deleted: %v", location.path(), err)))
	}
	file, err := createLogFile(root, name.File())
	if err = errors.Join(err, root.Close()); err != nil {
		if file != nil {
			err = errors.Join(err, file.Close())
		}
		return nil, append(warnings, logWarningEntry(WarningLogNotWritten,
			fmt.Sprintf("no local log file is written: the file could not be created in %s: %v", location.path(), err))), nil
	}
	return &LogFile{path: filepath.Join(location.path(), name.File()), file: file, limit: defaultLogLimits().total}, warnings, nil
}

// OpenNamedLogFile creates the file that --log-file names, with the mode
// 0600. An existing file is replaced. The file is not subject to the
// retention. When it cannot be created, the result is no file and a
// warning: this fails no command.
func OpenNamedLogFile(path string) (*LogFile, []WarningEntry) {
	directory, name := filepath.Split(path)
	if directory == "" {
		directory = "."
	}
	file, err := createNamedLogFile(directory, name)
	if err != nil {
		return nil, []WarningEntry{logWarningEntry(WarningLogNotWritten,
			fmt.Sprintf("the log file %s is not written: it could not be created: %v", path, err))}
	}
	return &LogFile{path: path, file: file, limit: defaultLogLimits().total}, nil
}

// createNamedLogFile creates or empties a file in a directory and gives
// it the mode 0600.
func createNamedLogFile(directory, name string) (*os.File, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE|os.O_TRUNC, logFileMode)
	if err = errors.Join(err, root.Close()); err != nil {
		if file != nil {
			err = errors.Join(err, file.Close())
		}
		return nil, err
	}
	// The mode is set again: an existing file keeps its mode when it is
	// emptied. What is no regular file, such as a terminal, keeps it.
	info, err := file.Stat()
	if err == nil && info.Mode().IsRegular() {
		err = file.Chmod(logFileMode)
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

// openLogDirectory returns the log directory as a root. It creates what
// is missing. A folder of starshift that exists and grants access to the
// group or to others is refused with a structured error.
func openLogDirectory(location logLocation) (*os.Root, error) {
	// The base is a directory of the operator: the state directory of
	// the user, or the parent of the directory that STARSHIFT_LOG_DIR
	// names. Everything below it is reached through a root.
	if err := os.MkdirAll(location.base, logDirMode); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(location.base)
	if err != nil {
		return nil, err
	}
	path := location.base
	for _, folder := range location.folders {
		path = filepath.Join(path, folder)
		next, err := privateFolder(root, folder, path)
		if err = errors.Join(err, root.Close()); err != nil {
			if next != nil {
				err = errors.Join(err, next.Close())
			}
			return nil, err
		}
		root = next
	}
	return root, nil
}

// privateFolder opens a folder of starshift below a root. It creates the
// folder with the mode 0700 when it is missing, and refuses one that
// exists with access for the group or for others.
func privateFolder(parent *os.Root, name, path string) (*os.Root, error) {
	err := parent.Mkdir(name, logDirMode)
	switch {
	case err == nil:
		// The mode is set again, because the file mode creation mask of
		// the process may have removed permissions of the owner.
		if err := parent.Chmod(name, logDirMode); err != nil {
			return nil, err
		}
	case !errors.Is(err, fs.ErrExist):
		return nil, err
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", path)
	}
	if mode := info.Mode().Perm(); mode&othersMask != 0 {
		return nil, &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.LogDirectoryNotPrivate,
			Message:  fmt.Sprintf("the folder %s is not private: it must have the mode %04o", path, logDirMode),
			Cause:    fmt.Sprintf("the folder exists with the mode %04o, which grants access to the group or to others", mode),
			Observed: "the command ended before it did anything else; nothing was changed",
			Next:     []exit.Action{{Action: fmt.Sprintf("set the mode of the folder to %04o, then run the command again", logDirMode)}},
		}
	}
	return parent.OpenRoot(name)
}

// removeOldLogFiles deletes the log files that are older than the age
// limit or not among the newest files. The file of the invocation that
// calls it counts as one of the newest. A file whose lock is held belongs
// to an invocation that still runs: it is never deleted and not counted.
// A file whose name has not the form of a log file is not touched. The
// error states the first file that could not be checked or deleted.
func removeOldLogFiles(root *os.Root, env LogEnvironment, now time.Time) error {
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	names, err := directory.Readdirnames(-1)
	if err = errors.Join(err, directory.Close()); err != nil {
		return err
	}
	type candidate struct {
		name    string
		started time.Time
	}
	var files []candidate
	for _, name := range names {
		if started, ok := logNameStart(name); ok {
			files = append(files, candidate{name: name, started: started})
		}
	}
	// The newest file comes first.
	slices.SortFunc(files, func(a, b candidate) int {
		return cmp.Or(b.started.Compare(a.started), cmp.Compare(b.name, a.name))
	})
	var first error
	kept := 0
	for _, file := range files {
		keep := now.Sub(file.started) <= env.maxAge() && kept < env.maxFiles()-1
		counted, err := settleLogFile(root, file.name, keep)
		if err != nil && first == nil {
			first = fmt.Errorf("%s: %w", file.name, err)
		}
		if counted {
			kept++
		}
	}
	return first
}

// settleLogFile keeps or deletes one log file of an earlier invocation.
// It reports whether the file counts as a kept file: a file that is
// deleted, that is no regular file or whose invocation still runs does
// not.
func settleLogFile(root *os.Root, name string, keep bool) (counted bool, err error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		// Another invocation deleted it meanwhile, or it is no file.
		return false, nil
	}
	if err != nil {
		return keep, err
	}
	file, err := root.Open(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return keep, err
	}
	free, err := lockExclusive(file, false)
	if err == nil && free && !keep {
		// The lock is held during the removal, so an invocation that has
		// just created the file notices the removal.
		err = root.Remove(name)
	}
	// The lock of the probe ends when the file is closed.
	err = errors.Join(err, file.Close())
	return keep && (free || err != nil), err
}

// createLogFile creates the log file exclusively, so that no invocation
// appends to the file of another, and takes its lock. Another invocation
// that deletes old files may hold the lock for a moment, so the lock is
// waited for; when that invocation deleted the file, it is created again.
func createLogFile(root *os.Root, name string) (*os.File, error) {
	for range createAttempts {
		file, err := root.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE|os.O_EXCL, logFileMode)
		if err != nil {
			return nil, err
		}
		// The mode is set again, because the file mode creation mask of
		// the process may have removed permissions of the owner.
		err = file.Chmod(logFileMode)
		if err == nil {
			_, err = lockExclusive(file, true)
		}
		current := false
		if err == nil {
			current, err = sameFile(root, name, file)
		}
		if err == nil && current {
			return file, nil
		}
		if err = errors.Join(err, file.Close()); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("the file was deleted each time it was created")
}

// sameFile reports whether name in the root still is the open file.
func sameFile(root *os.Root, name string, open *os.File) (bool, error) {
	current, err := root.Lstat(name)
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
	return os.SameFile(current, held), nil
}

// lockExclusive takes the exclusive lock of an open file. With wait, it
// waits until the lock is free; without, it reports false when another
// open file holds the lock. The lock ends when the file is closed and
// when its process ends.
func lockExclusive(file *os.File, wait bool) (bool, error) {
	connection, err := file.SyscallConn()
	if err != nil {
		return false, err
	}
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	var lockErr error
	err = connection.Control(func(descriptor uintptr) {
		for {
			lockErr = syscall.Flock(int(descriptor), how)
			if !errors.Is(lockErr, syscall.EINTR) {
				return
			}
		}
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

// logWarningEntry returns a warning that concerns no single server,
// service or phase.
func logWarningEntry(code WarningCode, message string) WarningEntry {
	return WarningEntry{Code: code, Message: message, Scope: ScopeOf(exit.Scope{})}
}
