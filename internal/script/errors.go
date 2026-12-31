package script

import "fmt"

// The reasons for which a script reports a lock as lost.
const (
	// LostHolder means that the first line of the holder file is not the
	// operation: another operation took the lock, or the holder released
	// it.
	LostHolder = "holder"
	// LostFree means that nobody holds the lock file: the session of the
	// holder has ended, although the holder file still names it.
	LostFree = "free"
	// LostMissing means that a lock file does not exist.
	LostMissing = "missing"
)

// LockLostError reports that the check of every file change found a lock
// lost. The script changed nothing. The operation makes no further change
// on the server.
type LockLostError struct {
	// Lock is the lock that is lost.
	Lock Lock
	// Reason is LostHolder, LostFree or LostMissing.
	Reason string
}

// Error names the lock file and the reason.
func (e *LockLostError) Error() string {
	return fmt.Sprintf("the lock %q is lost (%s); nothing was changed", e.Lock.File, e.Reason)
}

// StepLockBusyError reports that a script did not obtain the step lock.
// For a fixed script that changes a file, the shared step lock was not
// obtained within 5 seconds: an acquisition or the end of a lock session
// holds it, and whether the lock is still held is not known. For a lock
// session, the exclusive step lock was not obtained within 60 seconds: a
// file change of an earlier operation is still in progress. For the script
// that reads the status of locks, the shared step lock was not obtained
// within 5 seconds, and no lock was tried. In every case nothing was
// changed.
type StepLockBusyError struct {
	// Lock is the lock whose step lock was not obtained.
	Lock Lock
}

// Error names the step lock.
func (e *StepLockBusyError) Error() string {
	return fmt.Sprintf("the step lock %q was not obtained; nothing was changed", e.Lock.StepFile)
}

// The reasons for which a script refuses a path.
const (
	// RefusedRoot means that the state directory is no absolute path to a
	// directory, or is a symbolic link.
	RefusedRoot = "root"
	// RefusedPath means that the path could leave the state directory: it
	// is empty or absolute, or has an empty component or one that starts
	// with a dot.
	RefusedPath = "path"
	// RefusedLocks means that the path lies below the directory of the
	// lock files, where nothing is deleted, renamed or replaced.
	RefusedLocks = "locks"
	// RefusedDirectory means that a component of the path that must be a
	// directory is a symbolic link, is no directory or is missing.
	RefusedDirectory = "directory"
	// RefusedFile means that the target exists and is no regular file.
	RefusedFile = "file"
	// RefusedSetup means that the directory of the lock files is missing:
	// the state directory was not set up.
	RefusedSetup = "setup"
)

// RefusedError reports a path that a script refused. The script changed
// nothing.
type RefusedError struct {
	// Path is the refused path: the state directory, the path of the
	// change, or the part of it up to the refused directory.
	Path string
	// Reason is one of the reasons RefusedRoot to RefusedFile.
	Reason string
}

// Error names the path in quoted form and the reason.
func (e *RefusedError) Error() string {
	return fmt.Sprintf("the path %q was refused (%s); nothing was changed", e.Path, e.Reason)
}

// HeldError reports that a lock session did not take its lock, because
// another session holds it. Nothing was changed.
type HeldError struct {
	// Lock is the lock that is held.
	Lock Lock
	// Holder is the content of the holder file, cut after 65536 bytes or
	// at its first NUL byte. It comes from a server and is data.
	Holder []byte
}

// Error names the lock file.
func (e *HeldError) Error() string {
	return fmt.Sprintf("the lock %q is held by another operation", e.Lock.File)
}

// FrozenError reports that a lock session did not take its lock, because
// a freeze applies. Nothing was changed.
type FrozenError struct {
	// File is the freeze file that applies.
	File string
	// ServerWide is true for the freeze of the whole server.
	ServerWide bool
	// Content is the content of the freeze file, cut as the holder file
	// of a HeldError. It comes from a server and is data, and it is empty
	// for a file that cannot be read.
	Content []byte
}

// Error names the freeze file.
func (e *FrozenError) Error() string {
	return fmt.Sprintf("the freeze %q applies", e.File)
}

// The reasons for which a lock session ends.
const (
	// EndReleased means that the session was told to release the lock.
	EndReleased = "released"
	// EndInput means that the input of the session ended, or that it could
	// not write a line.
	EndInput = "input"
	// EndExpired means that no heartbeat arrived for the lifetime.
	EndExpired = "expired"
	// EndEvicted means that the eviction file named the operation.
	EndEvicted = "evicted"
	// EndProtocol means that the session read a line that it does not
	// know.
	EndProtocol = "protocol"
)

// SessionEndedError reports that a lock session has ended in an orderly
// way. The lock is free.
type SessionEndedError struct {
	// Lock is the lock of the session.
	Lock Lock
	// Reason is one of the reasons EndReleased to EndProtocol.
	Reason string
	// Stale is true when the session did not obtain the step lock at its
	// end: the holder file still names the operation.
	Stale bool
}

// Error names the lock file and the reason.
func (e *SessionEndedError) Error() string {
	if e.Stale {
		return fmt.Sprintf("the session of the lock %q has ended (%s) and left a stale holder file", e.Lock.File, e.Reason)
	}
	return fmt.Sprintf("the session of the lock %q has ended (%s)", e.Lock.File, e.Reason)
}

// The stages at which a script can fail.
const (
	// StageShell means that the shell ended without a result line that
	// fits its exit status. Whether anything was changed is not known.
	StageShell = "shell"
	// StageValues means that the values did not have their form. Nothing
	// was changed.
	StageValues = "values"
	// StageContent means that the content ended before its announced
	// size. Nothing was changed.
	StageContent = "content"
	// StageOpen and StageLock mean that a lock file could not be opened or
	// locked. Nothing was changed.
	StageOpen = "open"
	StageLock = "flock"
	// StageTemporary and StageRename mean that the temporary file could
	// not be written, flushed or renamed. The target is unchanged.
	StageTemporary = "temporary"
	StageRename    = "rename"
	// StageCreate and StageRemove mean that a directory could not be
	// created or a file not be deleted.
	StageCreate = "create"
	StageRemove = "remove"
	// StageFlush means that the change is in place and its flush failed:
	// it is visible and may not be durable.
	StageFlush = "flush"
)

// FailedError reports a script that failed for another reason than a lost
// lock, a busy step lock or a refused path.
type FailedError struct {
	// Script is the name of the script.
	Script string
	// Stage is one of the stages StageShell to StageFlush.
	Stage string
	// Status is the exit status of the shell.
	Status int
	// Stderr is what the script wrote to standard error. It comes from a
	// server and is data.
	Stderr string
}

// Error names the script, the stage and the exit status, and quotes the
// diagnostics so that no control character reaches a message.
func (e *FailedError) Error() string {
	return fmt.Sprintf("fixed script %s failed (%s, exit status %d): %q", e.Script, e.Stage, e.Status, e.Stderr)
}

// ValueError reports a value that cannot be sent to a script. No script
// was started.
type ValueError struct {
	// Name is "operation" for an operation identifier that has not its
	// form, "locks" for a number of locks other than one or two, "info"
	// for lines of a holder file that hold a line feed or are too long,
	// "seconds" for a time of a lock session that is no number of whole
	// seconds in its range, "directories" for too many directories to
	// flush, and "value" for a value that holds a NUL byte.
	Name string
}

// Error names what is wrong.
func (e *ValueError) Error() string {
	switch e.Name {
	case "operation":
		return "the operation identifier does not have 32 lower-case hexadecimal characters"
	case "locks":
		return "a change needs one lock or two"
	case "info":
		return "the lines of the holder file hold a line feed or more than 4096 bytes"
	case "seconds":
		return "a time of the lock session is no number of whole seconds in its range"
	case "directories":
		return "a lock session flushes at most 16 directories"
	default:
		return "a value holds a NUL byte, which the framing cannot carry"
	}
}
