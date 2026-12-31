package script

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
)

// MaxRead is the greatest number of bytes that one run of a reading
// script returns besides its lines: of one piece of a file, and of the
// names of a directory for Reader.ReadDir, each name with the NUL byte
// that follows it. The texts of the scripts hold the same number. With
// the lines of a script, its answer stays below the 65536 bytes that a
// Runner keeps of the output of a script.
const MaxRead = 60 << 10

// MaxFile is the greatest number of bytes of a file that Reader.ReadFile
// returns, and so the greatest size of a file of the state directory that
// can be read again. Reader.ReadFile reads a file of that size in 274
// pieces and holds it in memory once. The text of the script that reads a
// file holds the same number.
const MaxFile = 16 << 20

// readAttempts is the number of times that Reader.ReadFile reads a file
// from its start before it gives up, when the file is replaced between
// two of its pieces each time.
const readAttempts = 3

// The exit statuses of the result lines that only the reading scripts
// write.
const (
	statusMissing  = 91
	statusTooLarge = 92
	statusNoRoot   = 93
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

// TooLargeError reports a file that has more than MaxFile bytes, or a
// directory whose names take more than MaxRead bytes. Nothing of it was
// returned.
type TooLargeError struct {
	// Path is the path, relative to the state directory.
	Path string
	// Limit is MaxFile for a file and MaxRead for a directory.
	Limit int
}

// Error names the path in quoted form and the limit.
func (e *TooLargeError) Error() string {
	return fmt.Sprintf("%q exceeds the %d bytes that are read of a file or of the names of a directory of the state directory", e.Path, e.Limit)
}

// ChangedError reports a file that was replaced between two of its
// pieces in every attempt to read it. Nothing of it was returned.
type ChangedError struct {
	// Path is the path, relative to the state directory.
	Path string
	// Attempts is the number of times that the file was read from its
	// start.
	Attempts int
}

// Error names the path in quoted form and the number of attempts.
func (e *ChangedError) Error() string {
	return fmt.Sprintf("%q was replaced while it was read, in each of %d attempts", e.Path, e.Attempts)
}

// DigestError reports a file whose pieces, put together, do not have the
// digest that the script stated for the file. Nothing of it was returned.
type DigestError struct {
	// Path is the path, relative to the state directory.
	Path string
	// Stated is the SHA-256 digest that the script stated, and Read the
	// digest of what was read, both in hexadecimal form.
	Stated string
	Read   string
}

// Error names the path in quoted form and the two digests, which hold
// hexadecimal characters only.
func (e *DigestError) Error() string {
	return fmt.Sprintf("the content that was read of %q has the SHA-256 digest %s, and the server stated %s for the file", e.Path, e.Read, e.Stated)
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
// One run of the script returns one piece of at most MaxRead bytes with
// the size and the SHA-256 digest of the whole file. A file that is
// larger is read with one run for each further piece, one after another.
// Every piece must state the size and the digest of the first one and
// have exactly the length that the size leaves for it, and the pieces put
// together must have the stated digest: what is returned is the file as
// it was at one moment. A file that was replaced between two pieces is
// read again from its start, at most readAttempts times in all.
//
// A *MissingError, which wraps fs.ErrNotExist, means that the file or a
// directory on the way to it does not exist, a *NoStateDirError that the
// state directory itself does not exist, a *TooLargeError that the file
// has more than MaxFile bytes, a *RefusedError that the state directory
// or the path is not what it must be, a *ChangedError that the file was
// replaced during every attempt, a *DigestError that what was read is
// not the file that the script stated, and a *FailedError that the
// script failed or that its answer was not understood. Every other error
// means that the script did not run to its end.
func (r Reader) ReadFile(ctx context.Context, path string) ([]byte, error) {
	for range readAttempts {
		content, err := r.readPieces(ctx, path)
		if !errors.Is(err, errReplaced) {
			return content, err
		}
	}
	return nil, &ChangedError{Path: path, Attempts: readAttempts}
}

// errReplaced is the error of a file whose pieces state different sizes
// or digests: the file was replaced between two runs of the script.
var errReplaced = errors.New("the file was replaced between two of its pieces")

// readPieces reads the file at path once, piece by piece. It returns
// errReplaced when a piece states another size or another digest than the
// first one.
func (r Reader) readPieces(ctx context.Context, path string) ([]byte, error) {
	first, err := r.readPiece(ctx, path, 0)
	if err != nil {
		return nil, err
	}
	// The size is at most MaxFile, so a server decides about no more
	// memory than that.
	content := make([]byte, 0, first.size)
	content = append(content, first.data...)
	for len(content) < first.size {
		next, err := r.readPiece(ctx, path, len(content))
		if err != nil {
			return nil, err
		}
		if next.size != first.size || next.digest != first.digest {
			return nil, errReplaced
		}
		content = append(content, next.data...)
	}
	sum := sha256.Sum256(content)
	if read := hex.EncodeToString(sum[:]); read != first.digest {
		return nil, &DigestError{Path: path, Stated: first.digest, Read: read}
	}
	return content, nil
}

// piece is what one run of the script that reads a file answers: the
// size and the SHA-256 digest of the whole file, and the bytes of the
// file from the offset of the run on.
type piece struct {
	size   int
	digest string
	data   []byte
}

// readPiece runs the script that reads a file once, for the piece at an
// offset. The piece that it returns has exactly the length that the
// stated size leaves from the offset on, and at most MaxRead bytes.
func (r Reader) readPiece(ctx context.Context, path string, offset int) (piece, error) {
	s := StateRead()
	out, err := r.run(ctx, s, path, strconv.Itoa(offset), strconv.Itoa(MaxRead))
	if err != nil {
		return piece{}, err
	}
	got, ok := parsePiece(out)
	switch {
	case !ok:
		return piece{}, r.failure(s, path, out)
	case got.size > MaxFile:
		return piece{}, &TooLargeError{Path: path, Limit: MaxFile}
	case len(got.data) != min(MaxRead, max(0, got.size-offset)):
		// A piece that is shorter or longer than its result line allows
		// is no answer of the script.
		return piece{}, &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	}
	return got, nil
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

// run runs a reading script under the deadline of a fixed script, with
// the state directory, the path and the further values of the script.
func (r Reader) run(ctx context.Context, s Script, path string, further ...string) (Output, error) {
	values, err := frame(append([]string{r.Root, path}, further...)...)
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
	size, ok := numberOf(word)
	if !ok || size > MaxRead {
		return 0, false
	}
	return size, true
}

// numberOf returns the number that a word of a result line states: a
// decimal number without a leading zero and with at most 15 digits.
func numberOf(word string) (int, bool) {
	if word == "" || len(word) > 15 || (len(word) > 1 && word[0] == '0') {
		return 0, false
	}
	for i := range len(word) {
		if word[i] < '0' || word[i] > '9' {
			return 0, false
		}
	}
	number, err := strconv.Atoi(word)
	if err != nil {
		return 0, false
	}
	return number, true
}

// digestOf reports whether a word of a result line has the form of a
// SHA-256 digest: 64 lower-case hexadecimal characters.
func digestOf(word string) bool {
	if len(word) != 2*sha256.Size {
		return false
	}
	for i := range len(word) {
		c := word[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// pieceEnd is the line that follows the piece in the output of the
// script that reads a file.
const pieceEnd = "starshift end\n"

// parsePiece returns what the output of the script that reads a file
// holds. It reports false unless the exit status is zero, the output
// begins with a result line that states a size and a digest, ends with
// the line that follows the piece, and holds at most MaxRead bytes
// between the two.
func parsePiece(out Output) (piece, bool) {
	words, rest, ok := resultLine(out.Stdout)
	if !ok || out.Status != statusDone || len(words) != 3 || words[0] != "piece" {
		return piece{}, false
	}
	size, sized := numberOf(words[1])
	data, whole := bytes.CutSuffix(rest, []byte(pieceEnd))
	if !sized || !digestOf(words[2]) || !whole || len(data) > MaxRead {
		return piece{}, false
	}
	return piece{size: size, digest: words[2], data: data}, true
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
	case out.Status == statusNoRoot && line == "no-root":
		return &NoStateDirError{Root: r.Root}
	case out.Status == statusTooLarge && line == "too-large" && s.name == StateRead().name:
		return &TooLargeError{Path: path, Limit: MaxFile}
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
