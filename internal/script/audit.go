package script

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// The bounds of the audit log. They are constants of the product: no
// option, file or environment variable changes them, and the texts of the
// scripts hold the same numbers.
const (
	// AuditLockWait is the time for which a script of the audit log waits
	// for the audit lock. It is shorter than Deadline, the time that the
	// script may take, so that a script which did not obtain the lock ends
	// by itself and says so.
	AuditLockWait = 25 * time.Second
	// MaxAuditLine is the greatest number of bytes of one line of the
	// audit log, its line feed included.
	MaxAuditLine = 4096
	// MaxAuditFile is the size of the audit log in bytes above which the
	// next entry starts a new file.
	MaxAuditFile = 1 << 20
	// MaxAuditRead is the greatest number of bytes that a reader takes of
	// each of the two files.
	MaxAuditRead = 2 << 20
)

// AuditZeroTime is the first member of a line as it is sent to the
// script that appends: the zero time, in whose place the script writes
// the time on the clock of the server.
const AuditZeroTime = `{"time":"0001-01-01T00:00:00Z",`

// The files of the audit log, relative to the state directory, as the
// texts of the scripts name them.
const (
	auditLockFile    = "locks/audit.lock"
	auditFile        = "audit.jsonl"
	auditEarlierFile = "audit.jsonl.1"
)

// statusAuditBusy is the exit status of the result line audit-lock-busy.
const statusAuditBusy = 89

// The stages at which only a script of the audit log can fail.
const (
	// StageRead means that the size or the last byte of the audit log
	// could not be read. Nothing was appended.
	StageRead = "read"
	// StageClock means that the time on the clock of the server could not
	// be read. Nothing was appended.
	StageClock = "clock"
	// StageAppend means that the write of the entry failed. The audit log
	// holds nothing of the entry or a part of it, which a reader skips.
	StageAppend = "append"
)

// The reasons for which a line cannot be sent to the audit log.
const (
	// LineLong means that the line has more than MaxAuditLine bytes.
	LineLong = "long"
	// LineForm means that the line is not one JSON object that starts with
	// the zero time and is followed by one line feed, or that it holds a
	// control character.
	LineForm = "form"
)

// AuditLineError reports a line that cannot be sent to the script that
// appends. No script was started. The message quotes nothing of the line.
type AuditLineError struct {
	// Reason is LineLong or LineForm.
	Reason string
}

// Error states what is wrong with the line.
func (e *AuditLineError) Error() string {
	if e.Reason == LineLong {
		return "the line for the audit log has more than " + strconv.Itoa(MaxAuditLine) + " bytes"
	}
	return "the line for the audit log is not one entry that starts with the zero time and ends with one line feed"
}

// AuditLockBusyError reports that a script of the audit log did not
// obtain the audit lock within its wait. Nothing was changed.
type AuditLockBusyError struct {
	// File is the lock file of the audit lock.
	File string
	// Wait is the time for which the script waited.
	Wait time.Duration
}

// Error names the lock file and the wait.
func (e *AuditLockBusyError) Error() string {
	return fmt.Sprintf("the audit lock %q was not obtained within %s; nothing was changed", e.File, e.Wait)
}

// AuditAppend returns the script that appends one entry to the audit log.
func AuditAppend() Script { return Script{name: "audit-append", text: auditAppendText} }

// AuditRead returns the script that prints the two files of the audit
// log.
func AuditRead() Script { return Script{name: "audit-read", text: auditReadText} }

// AuditLog is the audit log of one state directory. It is appended and
// read under the audit lock only: neither needs the lock of a project and
// environment, the server-wide lock or a holder file.
type AuditLog struct {
	// Root is the absolute path of the state directory.
	Root string

	// wait replaces AuditLockWait when it is not zero. Only the tests of
	// this package set it, so that a test of a held audit lock is short;
	// the texts of the scripts are the same.
	wait time.Duration
}

// lockWait returns the time to wait for the audit lock.
func (a AuditLog) lockWait() time.Duration {
	if a.wait != 0 {
		return a.wait
	}
	return AuditLockWait
}

// Append appends one entry to the audit log and makes it durable. The
// line is the entry as one JSON object whose first member is the zero
// time, AuditZeroTime, followed by one line feed. The script writes the
// time on the clock of the server in the place of the zero time, so the
// appended line has the length of the given one.
//
// When the audit log is larger than MaxAuditFile, the entry starts a new
// file and the previous file replaces the earlier generation. Entries of
// scripts that run at the same moment are whole lines: the audit lock
// admits one append at a time.
//
// The script may take the time of a fixed script, Deadline, of which it
// waits for the audit lock for at most AuditLockWait.
//
// An *AuditLineError means that the line was not sent, an
// *AuditLockBusyError that the audit lock was held for the whole wait, a
// *RefusedError that the state directory or one of the files is not what
// it must be, and a *FailedError that a step failed.
func (a AuditLog) Append(ctx context.Context, runner Runner, line []byte) error {
	if reason := checkAuditLine(line); reason != "" {
		return &AuditLineError{Reason: reason}
	}
	values, err := frame(a.Root, a.seconds(), string(line))
	if err != nil {
		return err
	}
	return a.run(ctx, runner, values)
}

// run runs the script that appends with framed values and turns its
// result into an error.
func (a AuditLog) run(ctx context.Context, runner Runner, values []byte) error {
	s := AuditAppend()
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := runner.Run(ctx, s, values)
	if err != nil {
		return fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	return a.interpret(s, out)
}

// seconds returns the wait for the audit lock as the value of a script.
func (a AuditLog) seconds() string {
	return strconv.FormatInt(int64(a.lockWait()/time.Second), 10)
}

// checkAuditLine returns the reason for which a line cannot be sent, or
// the empty text. The script that appends makes the same checks.
func checkAuditLine(line []byte) string {
	if len(line) > MaxAuditLine {
		return LineLong
	}
	body, found := bytes.CutPrefix(line, []byte(AuditZeroTime))
	if !found {
		return LineForm
	}
	body, found = bytes.CutSuffix(body, []byte("}\n"))
	if !found {
		return LineForm
	}
	for _, c := range body {
		if c < 0x20 || c == 0x7f {
			return LineForm
		}
	}
	return ""
}

// interpret turns the output of the script that appends into nil or an
// error. The exit status and the result line must agree; anything else
// is a failure of the script.
func (a AuditLog) interpret(s Script, out Output) error {
	if out.Status == statusDone && string(out.Stdout) == "starshift done\n" {
		return nil
	}
	line, found := strings.CutPrefix(string(out.Stdout), "starshift ")
	if found {
		line, found = strings.CutSuffix(line, "\n")
	}
	if !found {
		line = ""
	}
	return a.failure(s, line, out)
}

// failure returns the error that a result line other than that of a
// success states together with the exit status. The line comes without
// the word "starshift" and without its line feed.
func (a AuditLog) failure(s Script, line string, out Output) error {
	failed := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	words := strings.Split(line, " ")
	switch {
	case out.Status == statusAuditBusy && line == "audit-lock-busy":
		return &AuditLockBusyError{File: auditLockFile, Wait: a.lockWait()}
	case out.Status == statusRefused && len(words) >= 2 && words[0] == "refused":
		switch strings.Join(words[1:], " ") {
		case RefusedRoot:
			return &RefusedError{Path: a.Root, Reason: RefusedRoot}
		case RefusedSetup:
			return &RefusedError{Path: "locks", Reason: RefusedSetup}
		case RefusedFile + " lock":
			return &RefusedError{Path: auditLockFile, Reason: RefusedFile}
		case RefusedFile + " log":
			return &RefusedError{Path: auditFile, Reason: RefusedFile}
		case RefusedFile + " earlier":
			return &RefusedError{Path: auditEarlierFile, Reason: RefusedFile}
		}
	case out.Status == statusMalformed && line == "malformed":
		failed.Stage = StageValues
	case out.Status == statusFailed && len(words) == 2 && words[0] == "failed" &&
		oneOf(words[1], StageOpen, StageLock, StageCreate, StageRead, StageClock, StageRename, StageAppend, StageFlush):
		failed.Stage = words[1]
	}
	return failed
}

// AuditContent is what the two files of the audit log hold. Both texts
// come from a server and are data.
type AuditContent struct {
	// Earlier is the content of the earlier generation, and Current that
	// of the audit log. A file that is missing is empty. Of a file that is
	// larger than MaxAuditRead, the first MaxAuditRead bytes are given.
	Earlier []byte
	Current []byte
}

// Read returns the content of the two files of the audit log as they
// were at one moment. It changes nothing on the server and creates no
// file. The script holds the audit lock in shared mode only while it
// opens the files, so a reader never keeps an operation from its entry
// for longer than that.
//
// The script is started through a StreamRunner, because it writes more
// than the one line of the other scripts; its input is closed at once.
// It may take the time of a fixed script, Deadline. When that time has
// passed or ctx ends, the runner ends the script, and Read returns the
// error of the context.
func (a AuditLog) Read(ctx context.Context, runner StreamRunner) (AuditContent, error) {
	values, err := frame(a.Root, a.seconds())
	if err != nil {
		return AuditContent{}, err
	}
	return a.read(ctx, runner, values)
}

// read starts the script that reads with framed values and returns what
// it printed.
func (a AuditLog) read(ctx context.Context, runner StreamRunner, values []byte) (AuditContent, error) {
	s := AuditRead()
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	stream, err := runner.Start(ctx, s, values)
	if err != nil {
		return AuditContent{}, fmt.Errorf("start the fixed script %s: %w", s.name, err)
	}
	// The script reads nothing after its values. An input that is closed
	// already is the wanted state.
	_ = stream.CloseInput()

	content, line, understood := readAuditOutput(stream)
	if !understood {
		// What the shell wrote is no output of the script. The shell is
		// ended, and its output is read to the end so that it never waits
		// for a reader. A shell that has ended cannot be killed, which is
		// no failure, and what is dropped is no part of a result.
		_ = stream.Kill()
		_, _ = io.Copy(io.Discard, stream)
	}
	out, err := stream.Wait()
	switch {
	case ctx.Err() != nil:
		return AuditContent{}, fmt.Errorf("fixed script %s: %w", s.name, ctx.Err())
	case err != nil:
		return AuditContent{}, fmt.Errorf("fixed script %s: %w", s.name, err)
	case understood && line == "" && out.Status == statusDone:
		return content, nil
	case understood && line != "":
		return AuditContent{}, a.failure(s, line, out)
	default:
		return AuditContent{}, &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	}
}

// readAuditOutput reads the output of the script that reads to its end.
// It returns the content after the result line "audit", or the other
// result line without the word "starshift" and its line feed. It reports
// false for output that is neither.
func readAuditOutput(stream io.Reader) (AuditContent, string, bool) {
	reader := bufio.NewReaderSize(stream, maxSessionLine)
	raw, err := reader.ReadSlice('\n')
	if err != nil {
		return AuditContent{}, "", false
	}
	line, found := strings.CutPrefix(strings.TrimSuffix(string(raw), "\n"), "starshift ")
	if !found || line == "" {
		return AuditContent{}, "", false
	}
	var content AuditContent
	words := strings.Split(line, " ")
	if words[0] == "audit" {
		if len(words) != 3 {
			return AuditContent{}, "", false
		}
		for i, part := range []*[]byte{&content.Earlier, &content.Current} {
			size, ok := auditSize(words[i+1])
			if !ok {
				return AuditContent{}, "", false
			}
			*part = make([]byte, size)
			if _, err := io.ReadFull(reader, *part); err != nil {
				return AuditContent{}, "", false
			}
		}
		line = ""
	}
	// Nothing follows the files or another result line.
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		return AuditContent{}, "", false
	}
	return content, line, true
}

// auditSize returns the size that a word of the result line states: a
// decimal number without a leading zero and of at most MaxAuditRead.
func auditSize(word string) (int, bool) {
	if word == "" || len(word) > 7 || (len(word) > 1 && word[0] == '0') {
		return 0, false
	}
	for i := range len(word) {
		if word[i] < '0' || word[i] > '9' {
			return 0, false
		}
	}
	size, err := strconv.Atoi(word)
	if err != nil || size > MaxAuditRead {
		return 0, false
	}
	return size, true
}
