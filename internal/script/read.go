package script

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
)

// MaxRead is the greatest number of bytes of a file that Reader.ReadFile
// returns, and the greatest number of bytes that the names of a directory
// take for Reader.ReadDir, each name with the NUL byte that follows it.
// The texts of the scripts hold the same number. With the lines of a
// script, its answer stays below the 65536 bytes that a Runner keeps of
// the output of a script.
const MaxRead = 60 << 10

// The exit statuses of the result lines that only the reading scripts
// write.
const (
	statusMissing  = 91
	statusTooLarge = 92
)

// StateRead returns the script that prints one file of the state
// directory.
func StateRead() Script { return Script{name: "state-read", text: readText} }

// StateList returns the script that prints the names of the entries of
// one directory of the state directory.
func StateList() Script { return Script{name: "state-list", text: listText} }

// readScripts returns the scripts that read the state directory and
// change nothing.
func readScripts() []Script {
	return []Script{StateRead(), StateList()}
}

// MissingError reports a file or a directory of the state directory that
// does not exist. It wraps fs.ErrNotExist.
type MissingError struct {
	// Path is the path, relative to the state directory.
	Path string
}

// Error names the path in quoted form.
func (e *MissingError) Error() string {
	return fmt.Sprintf("%q does not exist in the state directory", e.Path)
}

// Unwrap returns fs.ErrNotExist.
func (e *MissingError) Unwrap() error { return fs.ErrNotExist }

// TooLargeError reports a file that has more than MaxRead bytes, or a
// directory whose names take more. Nothing of it was returned.
type TooLargeError struct {
	// Path is the path, relative to the state directory.
	Path string
	// Limit is MaxRead.
	Limit int
}

// Error names the path in quoted form and the limit.
func (e *TooLargeError) Error() string {
	return fmt.Sprintf("%q exceeds the %d bytes that are read of a file or of the names of a directory of the state directory", e.Path, e.Limit)
}

// Reader reads one state directory through the fixed scripts. It changes
// nothing, creates nothing and needs no lock: a file of the state
// directory is replaced as a whole, so a read returns the former content
// or the new one, never a part.
type Reader struct {
	// Runner runs the scripts on the server of the state directory.
	Runner Runner
	// Root is the absolute path of the state directory.
	Root string

	// wait replaces stepLockWait in ReadLocks when it is not zero. Only
	// the tests of this package set it, so that a test of a held step
	// lock is short; the text of the script is the same.
	wait int
}

// ReadFile returns the content of the file at path, which is relative to
// the state directory. The content comes from a server and is data.
//
// A *MissingError, which wraps fs.ErrNotExist, means that the file or a
// directory on the way to it does not exist, a *TooLargeError that the
// file has more than MaxRead bytes, a *RefusedError that the state
// directory or the path is not what it must be, and a *FailedError that
// the script failed or that its answer was not understood. Every other
// error means that the script did not run to its end.
func (r Reader) ReadFile(ctx context.Context, path string) ([]byte, error) {
	s := StateRead()
	out, err := r.run(ctx, s, path)
	if err != nil {
		return nil, err
	}
	content, ok := parseContent(out)
	switch {
	case !ok:
		return nil, r.failure(s, path, out)
	case len(content) > MaxRead:
		return nil, &TooLargeError{Path: path, Limit: MaxRead}
	}
	return content, nil
}

// ReadDir returns the names of the entries of the directory at path,
// which is relative to the state directory, in the ascending order of
// their bytes. A name that starts with a dot is left out: it is the
// temporary file of a write that was interrupted. The names come from a
// server and are data.
//
// The errors are those of ReadFile; a *TooLargeError means that the names
// take more than MaxRead bytes.
func (r Reader) ReadDir(ctx context.Context, path string) ([]string, error) {
	s := StateList()
	out, err := r.run(ctx, s, path)
	if err != nil {
		return nil, err
	}
	if names, ok := parseNames(out); ok {
		return names, nil
	}
	return nil, r.failure(s, path, out)
}

// run runs a reading script under the deadline of a fixed script.
func (r Reader) run(ctx context.Context, s Script, path string) (Output, error) {
	values, err := frame(r.Root, path)
	if err != nil {
		return Output{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := r.Runner.Run(ctx, s, values)
	if err != nil {
		return Output{}, fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	return out, nil
}

// resultLine returns the words of the result line that an output begins
// with, without the word "starshift", and what follows the line. It
// reports false for an output that begins with no result line.
func resultLine(stdout []byte) (words []string, rest []byte, ok bool) {
	line, rest, found := bytes.Cut(stdout, []byte("\n"))
	text, isResult := strings.CutPrefix(string(line), "starshift ")
	if !found || !isResult || text == "" {
		return nil, nil, false
	}
	return strings.Split(text, " "), rest, true
}

// sizeOf returns the number that a word of a result line states: a
// decimal number without a leading zero and of at most MaxRead.
func sizeOf(word string) (int, bool) {
	if word == "" || len(word) > 5 || (len(word) > 1 && word[0] == '0') {
		return 0, false
	}
	for i := range len(word) {
		if word[i] < '0' || word[i] > '9' {
			return 0, false
		}
	}
	size, err := strconv.Atoi(word)
	if err != nil || size > MaxRead {
		return 0, false
	}
	return size, true
}

// contentEnd is the line that follows the file in the output of the
// script that reads a file.
const contentEnd = "starshift end\n"

// parseContent returns the file that the output of the script that reads
// a file holds. It reports false unless the exit status is zero, the
// output begins with the result line and ends with the line that follows
// the file. The file has one byte more than MaxRead when it exceeds what
// is read.
func parseContent(out Output) ([]byte, bool) {
	words, rest, ok := resultLine(out.Stdout)
	if !ok || out.Status != statusDone || len(words) != 1 || words[0] != "content" {
		return nil, false
	}
	content, whole := bytes.CutSuffix(rest, []byte(contentEnd))
	if !whole || len(content) > MaxRead+1 {
		return nil, false
	}
	return bytes.Clone(content), true
}

// parseNames returns the names that the output of the script that lists a
// directory holds. It reports false unless the exit status is zero, the
// result line states the number of names and their size, and exactly
// these names follow it, each with its NUL byte and none of them empty.
func parseNames(out Output) ([]string, bool) {
	words, rest, ok := resultLine(out.Stdout)
	if !ok || out.Status != statusDone || len(words) != 3 || words[0] != "names" {
		return nil, false
	}
	count, countOK := sizeOf(words[1])
	size, sizeOK := sizeOf(words[2])
	if !countOK || !sizeOK || len(rest) != size {
		return nil, false
	}
	names := make([]string, 0, count)
	for len(rest) > 0 {
		name, after, found := bytes.Cut(rest, []byte{0})
		if !found || len(name) == 0 {
			return nil, false
		}
		names = append(names, string(name))
		rest = after
	}
	if len(names) != count {
		return nil, false
	}
	return names, true
}

// failure returns the error that the output of a reading script states,
// for an output that holds no content and no names. The exit status and
// the result line must agree; anything else is a failure of the script.
func (r Reader) failure(s Script, path string, out Output) error {
	failed := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	words, rest, ok := resultLine(out.Stdout)
	if !ok || len(rest) != 0 {
		return failed
	}
	line := strings.Join(words, " ")
	switch {
	case out.Status == statusMissing && line == "missing":
		return &MissingError{Path: path}
	case out.Status == statusTooLarge && line == "too-large":
		return &TooLargeError{Path: path, Limit: MaxRead}
	case out.Status == statusRefused && len(words) >= 2 && words[0] == "refused":
		return Directory{Root: r.Root}.refusal(path, words[1:], failed)
	case out.Status == statusMalformed && line == "malformed":
		failed.Stage = StageValues
	case out.Status == statusFailed && len(words) == 2 && words[0] == "failed" && oneOf(words[1], StageOpen, StageRead):
		failed.Stage = words[1]
	}
	return failed
}
