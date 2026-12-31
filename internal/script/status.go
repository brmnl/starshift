package script

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// MaxStatusFile is the greatest number of bytes that Reader.ReadLocks
// returns of the holder file, the eviction file and the freeze file of a
// lock. The text of the script holds the same number. With two locks the
// answer of the script stays below the 65536 bytes that a Runner keeps of
// the output of a script.
const MaxStatusFile = 8192

// LockStatus returns the script that reads the status of locks: whether
// each is held, and its holder file, eviction file and freeze file.
func LockStatus() Script { return Script{name: "lock-status", text: statusText} }

// StatusLock names the files from which the status of one lock is read,
// as paths relative to the state directory.
type StatusLock struct {
	// Lock names the lock file, the step lock and the holder file.
	Lock Lock
	// EvictFile is the file through which an eviction of the holder is
	// requested.
	EvictFile string
	// FreezeFile is the freeze of the lock.
	FreezeFile string
}

// StatusFile is what the script found of one file of a lock.
type StatusFile struct {
	// Exists is false for a file that does not exist.
	Exists bool
	// Readable is false for a file that exists and cannot be read as a
	// regular file: a symbolic link, a directory, a file behind a
	// directory that is none, or a file that the account may not read.
	Readable bool
	// Content holds the file, cut after MaxStatusFile bytes or at its
	// first NUL byte. It comes from a server and is data.
	Content []byte
}

// LockState is the status of one lock on a server at one moment.
type LockState struct {
	// Held states whether a session holds the kernel lock on the lock
	// file. It is read from the lock itself, never from the holder file
	// or from a time. A lock file that does not exist is free.
	Held bool
	// Holder, Evict and Freeze are the holder file, the eviction file and
	// the freeze file. The holder file belongs to the state that Held
	// states: both were read under the shared step lock.
	Holder StatusFile
	Evict  StatusFile
	Freeze StatusFile
}

// NoStateDirError reports that the state directory of a server does not
// exist: the server was not set up. It does not wrap fs.ErrNotExist,
// which stands for a file or a directory that is missing in a state
// directory: a caller that reads a missing file as "nothing recorded"
// must not read a server without a state directory the same way.
type NoStateDirError struct {
	// Root is the absolute path of the state directory.
	Root string
}

// Error names the state directory in quoted form.
func (e *NoStateDirError) Error() string {
	return fmt.Sprintf("the state directory %q does not exist", e.Root)
}

// ReadLocks returns the status of one lock or of two, in the order given.
// It changes nothing and creates nothing, and it takes no lock for longer
// than the test of one: under the shared step lock of each lock it tries
// a shared lock on the lock file without waiting, which a holder refuses,
// and gives it up at once. A holder keeps its lock whatever the outcome.
//
// A *NoStateDirError means that the state directory does not exist, a
// *RefusedError that the state directory or a lock file is not what it
// must be, a *StepLockBusyError that the step lock of a lock was not
// obtained within 5 seconds, in which case no lock was tried, and a
// *FailedError that the script failed or that its answer was not
// understood. Every other error means that the script did not run to its
// end.
func (r Reader) ReadLocks(ctx context.Context, locks []StatusLock) ([]LockState, error) {
	if len(locks) < 1 || len(locks) > 2 {
		return nil, &ValueError{Name: "locks"}
	}
	wait := stepLockWait
	if r.wait != 0 {
		wait = r.wait
	}
	all := []string{r.Root, strconv.Itoa(wait), strconv.Itoa(len(locks))}
	for _, lock := range locks {
		all = append(all, lock.Lock.File, lock.Lock.StepFile, lock.Lock.HolderFile, lock.EvictFile, lock.FreezeFile)
	}
	values, err := frame(all...)
	if err != nil {
		return nil, err
	}
	s := LockStatus()
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := r.Runner.Run(ctx, s, values)
	if err != nil {
		return nil, fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	if states, ok := parseStatus(out, len(locks)); ok {
		return states, nil
	}
	return nil, r.statusFailure(s, locks, out)
}

// parseStatus returns the status of count locks that the output of the
// script holds. It reports false unless the exit status is zero, the
// result line states a state and three files for each lock, and exactly
// the announced bytes follow it.
func parseStatus(out Output, count int) ([]LockState, bool) {
	words, rest, ok := resultLine(out.Stdout)
	if !ok || out.Status != statusDone || len(words) != 1+4*count || words[0] != "status" {
		return nil, false
	}
	states := make([]LockState, 0, count)
	for i := range count {
		of := words[1+4*i : 5+4*i]
		var state LockState
		switch of[0] {
		case "held":
			state.Held = true
		case "free":
		default:
			return nil, false
		}
		for j, file := range []*StatusFile{&state.Holder, &state.Evict, &state.Freeze} {
			switch word := of[1+j]; word {
			case "-":
			case "x":
				file.Exists = true
			default:
				size, valid := sizeOf(word)
				if !valid || size > MaxStatusFile || size > len(rest) {
					return nil, false
				}
				file.Exists, file.Readable = true, true
				file.Content = append([]byte{}, rest[:size]...)
				rest = rest[size:]
			}
		}
		states = append(states, state)
	}
	if len(rest) != 0 {
		return nil, false
	}
	return states, true
}

// statusFailure returns the error that the output of the script states,
// for an output that holds no status. The exit status and the result line
// must agree; anything else is a failure of the script.
func (r Reader) statusFailure(s Script, locks []StatusLock, out Output) error {
	failed := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	words, rest, ok := resultLine(out.Stdout)
	if !ok || len(rest) != 0 {
		return failed
	}
	line := strings.Join(words, " ")
	// lockOf returns the lock with the number that a result line states.
	lockOf := func(number string) (Lock, bool) {
		for i, lock := range locks {
			if number == strconv.Itoa(i+1) {
				return lock.Lock, true
			}
		}
		return Lock{}, false
	}
	switch {
	case out.Status == statusMissing && line == "missing":
		return &NoStateDirError{Root: r.Root}
	case out.Status == statusRefused && line == "refused "+RefusedRoot:
		return &RefusedError{Path: r.Root, Reason: RefusedRoot}
	case out.Status == statusRefused && len(words) == 3 && words[0] == "refused" && words[1] == RefusedFile:
		if lock, known := lockOf(words[2]); known {
			return &RefusedError{Path: lock.File, Reason: RefusedFile}
		}
	case out.Status == statusStepLock && len(words) == 2 && words[0] == "step-lock-busy":
		if lock, known := lockOf(words[1]); known {
			return &StepLockBusyError{Lock: lock}
		}
	case out.Status == statusMalformed && line == "malformed":
		failed.Stage = StageValues
	case out.Status == statusFailed && len(words) == 2 && words[0] == "failed" && oneOf(words[1], StageOpen, StageLock):
		failed.Stage = words[1]
	}
	return failed
}
