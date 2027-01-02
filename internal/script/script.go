// Package script holds the fixed scripts that starshift sends to a server
// and is the one place of the product that uses a shell for them. A
// script changes a file of the state directory durably, after the check of
// every file change of docs/design/locking.md, section 5. One script, the
// lock session of section 3 of that document, takes a lock and holds it;
// Session drives it.
//
// # How a script runs
//
// The command line of a script is constant: the shell of Shell, which
// reads its commands from standard input. The text of the script follows
// on standard input, and after the text its values. The text is a constant
// of the build. No value is ever part of the text, of a command line or of
// the environment.
//
// # Framing of the values
//
// The values follow the last line of the text without a separator, in a
// fixed order that each script states. Every value is followed by one NUL
// byte. A value holds any bytes but NUL: line feeds, quotes, leading
// hyphens and bytes that are no valid text arrive unchanged. The content
// of a file comes last and is the one exception: it is not followed by a
// NUL byte, its size in bytes is a value before it, and it holds any byte.
// A script reads exactly the announced size and changes nothing when the
// content ends early.
//
// A script uses a value only inside quoted expansions. A path reaches a
// utility as one argument after "--"; the size reaches one only after the
// script has found it to be a number.
//
// # Result
//
// A script reports its result as one line on standard output together
// with its exit status. A lost lock, a step lock that was not obtained and
// a refused path each have an error type of their own, so that a caller
// tells them apart from every other failure.
//
// # The lock session
//
// The lock session receives its values in the same framing and then stays
// open: it reads one line for each heartbeat and for the release, and it
// writes one line for the acquisition, for each answer and for its end.
// A StreamRunner starts it, where a Runner runs every other script to its
// end.
//
// # The audit log
//
// Two further scripts belong to the audit log, and AuditLog drives them.
// One appends an entry and one prints the two files. They are the
// exception to the check of every file change: the audit log is appended
// under the audit lock only, which has neither a step lock nor a holder
// file. The script that prints the files writes more than one line and is
// therefore started through a StreamRunner as well; it reads nothing
// after its values.
//
// # Reading the state directory
//
// Two further scripts read the state directory, and Reader drives them.
// One prints a piece of a file and one the names of the entries of a
// directory. They change nothing and make no check of a lock. What one
// run prints follows its result line and is bounded by MaxRead, so that a
// Runner returns the whole of it. A file that is larger than one piece is
// read with one run for each piece: every run states the size and the
// SHA-256 digest of the whole file, and Reader returns a file of at most
// MaxFile bytes only when its pieces, put together, have that digest.
//
// # Reading the locks
//
// One further script reads the status of locks, and Reader.ReadLocks
// drives it: whether each lock is held, which it reads from the lock
// itself, and the holder file, the eviction file and the freeze file. It
// changes nothing, creates nothing and leaves a holder its lock.
//
// # Kept log tails of a task
//
// One further script writes a kept log tail without the check of a lock,
// and Tails drives it. A run of a task holds no lock when it stops its
// container, so the script writes nothing but a file with the ending
// ".log" in the directory logs of a project and environment.
//
// # The clock of the server
//
// One further script prints the time on the clock of the server, and
// ServerTime drives it. It takes no value and reads no file.
//
// # The facts of a server
//
// One further script prints what a server states about itself, for the
// checks of a server, and ReadFacts drives it: the shell and the
// utilities of the fixed scripts, the socket of the engine, the state
// directory with its owner, its group and its mode, and the names of the
// server. It starts stat and no other program, and changes nothing.
//
// # The survey of a server and the probe of a session
//
// Two further scripts serve "server check" and "server setup". One
// prints the survey of a server, and ReadSurvey drives it: the account,
// the platform, the packages that concern Docker Engine and what the
// setup script would find present. One states that its session is open
// and waits for the end of its input, and Probe drives it: it shows what
// a session prints by itself, and a caller that keeps the input open
// counts the sessions that a server permits. Neither changes anything.
//
// # The free space of a server
//
// One further script prints the space that is free on the file system
// that holds a path, and ReadSpace drives it. It starts df and changes
// nothing.
//
// # The available memory of a server
//
// One further script prints the memory that the kernel estimates as
// available for new programs, and ReadMemory drives it. It starts no program
// besides the shell and changes nothing.
//
// # Paths of a server
//
// One further script states whether paths of a server exist and resolves
// their symbolic links, and ReadPaths drives it. It starts no program
// besides the shell, reads no file and changes nothing.
//
// # The addresses of a server
//
// One further script prints the addresses that are assigned to the
// interfaces of the server, and ReadAddresses drives it. It starts no
// program and changes nothing.
//
// # The default routes of a server
//
// One further script prints the IPv6 default routes that come from
// router advertisements, and ReadRoutes drives it. It starts no program
// and changes nothing.
//
// # The shell as root
//
// RootCommand is the one command line that raises rights: the shell of
// the fixed scripts under "sudo -n". Only "server setup --apply" uses
// it, for the setup script and for the probe.
package script

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Deadline is the time that one fixed script may take.
const Deadline = 30 * time.Second

// stepLockWait is the number of seconds that a script waits for the
// shared step lock before it gives up and changes nothing.
const stepLockWait = 5

// Shell returns the constant command line of every fixed script: Bash
// that reads no start-up file and takes its commands from standard input.
func Shell() []string {
	return []string{"bash", "--noprofile", "--norc", "-s"}
}

// RemoteCommand is the remote command that starts the shell of a fixed
// script on a server: the words of Shell, joined by single spaces as the
// OpenSSH client joins the words of a remote command. It is a constant,
// because the transport accepts no other text; a test compares it with
// Shell.
const RemoteCommand = "bash --noprofile --norc -s"

// Script is a fixed script: a stable name and a constant text.
type Script struct {
	name string
	text string
}

// Name returns the stable name of the script, for the debug log.
func (s Script) Name() string { return s.name }

// Text returns the text of the script.
func (s Script) Text() string { return s.text }

// Digest returns the SHA-256 digest of the text in hexadecimal form.
func (s Script) Digest() string {
	sum := sha256.Sum256([]byte(s.text))
	return hex.EncodeToString(sum[:])
}

// Input returns what the shell of Shell receives on standard input to run
// the script: the text, then the values.
func (s Script) Input(values []byte) io.Reader {
	return io.MultiReader(strings.NewReader(s.text), bytes.NewReader(values))
}

// Scripts returns every fixed script of this package.
func Scripts() []Script {
	all := append(changeScripts(), LockSession(), AuditAppend(), AuditRead(), SetupScript(AllSetupSteps()))
	return append(append(all, readScripts()...), LockStatus(), TailWrite(), ServerClock(), ServerFacts(), ServerSurvey(), SessionProbe(), ServerSpace(), ServerListeners(), ServerPaths(), ServerAddresses(), ServerRoutes(), ServerMemory())
}

// changeScripts returns the scripts that change a file of the state
// directory after the check of every file change.
func changeScripts() []Script {
	return []Script{writeScript(), makeDirScript(), removeScript(), removeDirScript()}
}

func writeScript() Script     { return Script{name: "state-write", text: writeText} }
func makeDirScript() Script   { return Script{name: "state-mkdir", text: makeDirText} }
func removeScript() Script    { return Script{name: "state-remove", text: removeText} }
func removeDirScript() Script { return Script{name: "state-rmdir", text: removeDirText} }

// Output is what a script left behind: its exit status and what it wrote.
// Both texts come from a server and are data.
type Output struct {
	Status int
	Stdout []byte
	Stderr []byte
}

// Runner runs a fixed script on one server.
type Runner interface {
	// Run starts the shell of Shell, sends s.Input(values) to its standard
	// input, closes it and waits for the shell to end. A script that ends
	// with a status other than zero is no error. An error means that the
	// script did not run to its end: the shell could not be started, the
	// deadline of ctx passed, or a signal ended the shell.
	Run(ctx context.Context, s Script, values []byte) (Output, error)
}

// Lock names the files of one lock, as paths relative to the state
// directory.
type Lock struct {
	// File is the lock file, which the session of the holder locks.
	File string
	// StepFile is the lock file of the step lock.
	StepFile string
	// HolderFile names the operation that holds the lock in its first line.
	HolderFile string
}

// Directory changes the files of one state directory for one operation.
// Every change is durable, and every change is made only after the check
// that the operation still holds each of its locks.
type Directory struct {
	// Runner runs the scripts on the server of the state directory.
	Runner Runner
	// Root is the absolute path of the state directory.
	Root string
	// Operation is the operation identifier of the caller.
	Operation string
	// Locks are the locks under which the files are changed: the lock of
	// the project and environment or the server-wide lock, or the first
	// followed by the second for a project operation that changes the
	// ingress configuration.
	Locks []Lock

	// wait replaces stepLockWait when it is not zero. Only the tests of
	// this package set it, so that a test of a held step lock is short;
	// the text of the script is the same.
	wait int
}

// WriteFile writes content to the file at path, which is relative to the
// state directory. It creates the file or replaces it as a whole: a reader
// finds the former content or the new one, never a part. The directory of
// the file must exist.
func (d Directory) WriteFile(ctx context.Context, path string, content []byte) error {
	values, err := d.values(path, strconv.Itoa(len(content)))
	if err != nil {
		return err
	}
	return d.run(ctx, writeScript(), path, append(values, content...))
}

// MakeDir creates the directory at path and every missing directory on
// the way to it. A directory that exists is left as it is.
func (d Directory) MakeDir(ctx context.Context, path string) error {
	values, err := d.values(path)
	if err != nil {
		return err
	}
	return d.run(ctx, makeDirScript(), path, values)
}

// RemoveFile deletes the file at path. A file that is missing counts as
// deleted.
func (d Directory) RemoveFile(ctx context.Context, path string) error {
	values, err := d.values(path)
	if err != nil {
		return err
	}
	return d.run(ctx, removeScript(), path, values)
}

// RemoveDirectory deletes the directory of the state of a project and
// environment at path, with everything in it, the holder file of its lock
// among them (docs/design/design.md, section 9.2). path has the form
// projects/<project>/<environment>; the script refuses every other path.
// A directory that is missing counts as deleted. After the deletion the
// check of every file change no longer passes for the operation, because
// its holder file is gone: the deletion is the last change of the
// operation in that directory.
func (d Directory) RemoveDirectory(ctx context.Context, path string) error {
	values, err := d.values(path)
	if err != nil {
		return err
	}
	return d.run(ctx, removeDirScript(), path, values)
}

// values frames the values that every script of a Directory takes: the
// state directory, the operation, the path, the further values of the
// script, the seconds to wait for a step lock, the number of locks and the
// three files of each lock.
func (d Directory) values(path string, further ...string) ([]byte, error) {
	if !validOperation(d.Operation) {
		return nil, &ValueError{Name: "operation"}
	}
	if len(d.Locks) < 1 || len(d.Locks) > 2 {
		return nil, &ValueError{Name: "locks"}
	}
	all := append([]string{d.Root, d.Operation, path}, further...)
	wait := stepLockWait
	if d.wait != 0 {
		wait = d.wait
	}
	all = append(all, strconv.Itoa(wait), strconv.Itoa(len(d.Locks)))
	for _, lock := range d.Locks {
		all = append(all, lock.File, lock.StepFile, lock.HolderFile)
	}
	return frame(all...)
}

// frame joins values in the framing of the package: each value is
// followed by one NUL byte. It refuses a value that holds a NUL byte.
func frame(values ...string) ([]byte, error) {
	var framed []byte
	for _, value := range values {
		if strings.ContainsRune(value, 0) {
			return nil, &ValueError{Name: "value"}
		}
		framed = append(framed, value...)
		framed = append(framed, 0)
	}
	return framed, nil
}

// validOperation reports whether s has the form of an operation
// identifier: 32 lower-case hexadecimal characters.
func validOperation(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// run runs a script with framed values under the deadline of a fixed
// script and turns its result into an error.
func (d Directory) run(ctx context.Context, s Script, path string, values []byte) error {
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := d.Runner.Run(ctx, s, values)
	if err != nil {
		return fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	return d.interpret(s, path, out)
}

// The exit statuses of the result lines.
const (
	statusDone       = 0
	statusLockLost   = 80
	statusStepLock   = 81
	statusRefused    = 82
	statusMalformed  = 83
	statusFailed     = 84
	statusIncomplete = 85
)

// interpret turns the output of a script into nil or an error. The exit
// status and the result line must agree; anything else is a failure of
// the script.
func (d Directory) interpret(s Script, path string, out Output) error {
	failure := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	line, ok := strings.CutPrefix(string(out.Stdout), "starshift ")
	if !ok {
		return failure
	}
	line, ok = strings.CutSuffix(line, "\n")
	if !ok || strings.Contains(line, "\n") {
		return failure
	}
	words := strings.Split(line, " ")
	switch {
	case out.Status == statusDone && line == "done":
		return nil
	case out.Status == statusLockLost && len(words) == 3 && words[0] == "lock-lost":
		lock, ok := d.lock(words[1])
		if !ok || !oneOf(words[2], LostHolder, LostFree, LostMissing) {
			return failure
		}
		return &LockLostError{Lock: lock, Reason: words[2]}
	case out.Status == statusStepLock && len(words) == 2 && words[0] == "step-lock-busy":
		lock, ok := d.lock(words[1])
		if !ok {
			return failure
		}
		return &StepLockBusyError{Lock: lock}
	case out.Status == statusRefused && len(words) >= 2 && words[0] == "refused":
		return d.refusal(path, words[1:], failure)
	case out.Status == statusMalformed && line == "malformed":
		failure.Stage = StageValues
		return failure
	case out.Status == statusIncomplete && line == "incomplete":
		failure.Stage = StageContent
		return failure
	case out.Status == statusFailed && len(words) == 2 && words[0] == "failed" &&
		oneOf(words[1], StageOpen, StageLock, StageTemporary, StageRename, StageCreate, StageRemove, StageFlush):
		failure.Stage = words[1]
		return failure
	}
	return failure
}

// lock returns the lock with the number that a result line states.
func (d Directory) lock(number string) (Lock, bool) {
	switch {
	case number == "1" && len(d.Locks) >= 1:
		return d.Locks[0], true
	case number == "2" && len(d.Locks) >= 2:
		return d.Locks[1], true
	}
	return Lock{}, false
}

// refusal returns the error for a result line that refuses a path.
func (d Directory) refusal(path string, words []string, failure *FailedError) error {
	switch {
	case len(words) == 1 && words[0] == RefusedRoot:
		return &RefusedError{Path: d.Root, Reason: RefusedRoot}
	case len(words) == 1 && oneOf(words[0], RefusedPath, RefusedLocks, RefusedFile):
		return &RefusedError{Path: path, Reason: words[0]}
	case len(words) == 2 && words[0] == RefusedDirectory:
		components := strings.Split(path, "/")
		depth, err := strconv.Atoi(words[1])
		if err != nil || depth < 1 || depth > len(components) {
			return failure
		}
		return &RefusedError{Path: strings.Join(components[:depth], "/"), Reason: RefusedDirectory}
	}
	return failure
}

func oneOf(value string, allowed ...string) bool {
	for _, a := range allowed {
		if value == a {
			return true
		}
	}
	return false
}
