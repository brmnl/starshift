package script

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// StreamRunner starts a fixed script whose shell stays open: lines go to
// the script and come back from it while it runs. The lock session is of
// this kind. The reader of the audit log is started the same way, because
// its output is larger than a Runner keeps.
type StreamRunner interface {
	// Start starts the shell of Shell, sends s.Input(values) to its
	// standard input and leaves that input open. The shell runs until it
	// ends by itself or is killed. When ctx is cancelled, the shell is
	// ended as by Kill. An error means that no shell was started.
	Start(ctx context.Context, s Script, values []byte) (Stream, error)
}

// Stream is a started shell whose standard input is open. Write and Read
// may be used by two goroutines at the same time; CloseInput and Kill may
// be called at any time and more than once.
type Stream interface {
	// Write sends bytes to the standard input of the shell.
	io.Writer
	// Read returns what the shell wrote to its standard output. It returns
	// io.EOF when the shell and every process it left behind have closed
	// the output, and no later than shortly after Kill.
	io.Reader
	// CloseInput closes the standard input, so that the shell reads the
	// end of its input.
	CloseInput() error
	// Kill ends the shell at once, without a further line to it.
	Kill() error
	// Wait waits for the shell to end and returns its exit status and what
	// it wrote to standard error; the standard output was read through
	// Read. It is called once, after Read has returned io.EOF. An error
	// means that the shell did not end by itself with a status.
	Wait() (Output, error)
}

// The exit statuses of the last lines of a lock session, besides those of
// the other scripts.
const (
	statusHeld   = 86
	statusFrozen = 87
	statusStale  = 88
)

// maxSessionLine is the number of bytes of the longest line that a lock
// session writes, with room to spare, and maxReport the number of bytes of
// a file that it reports after a line.
const (
	maxSessionLine = 256
	maxReport      = 65536
)

// The limits of the values of a lock session.
const (
	maxSessionSeconds = 9999
	maxSessionInfo    = 4096
	maxSessionDirs    = 16
)

// LockSession returns the script of the lock session.
func LockSession() Script { return Script{name: "lock-session", text: sessionText} }

// SessionRequest states which lock a session takes and for whom.
type SessionRequest struct {
	// Root is the absolute path of the state directory.
	Root string
	// Operation is the operation identifier, the first line of the holder
	// file.
	Operation string
	// Info holds the further lines of the holder file, each without a
	// line feed.
	Info []string
	// Lock names the lock file, the step lock and the holder file.
	Lock Lock
	// EvictFile is the file through which an eviction of the holder is
	// requested.
	EvictFile string
	// FreezeFile is the freeze of the lock, and ServerFreezeFile the
	// freeze of the whole server. Either is empty where there is none.
	FreezeFile       string
	ServerFreezeFile string
	// IgnoreFreeze makes the session take the lock also when a freeze
	// applies, as the lock commands do.
	IgnoreFreeze bool
	// Dirs are the directories that the session flushes after it took the
	// lock. A directory that does not exist is passed over.
	Dirs []string
	// Lifetime is the time without a heartbeat after which the session
	// ends. Repeat is the time for which the session tries a held lock
	// again, once a second; zero means one attempt. StepWait and EndWait
	// are the times to wait for the step lock at the acquisition and at
	// the end. Each is a number of whole seconds.
	Lifetime time.Duration
	Repeat   time.Duration
	StepWait time.Duration
	EndWait  time.Duration
}

// values returns the values of the session in the order that its text
// states.
func (r SessionRequest) values() ([]string, error) {
	if !validOperation(r.Operation) {
		return nil, &ValueError{Name: "operation"}
	}
	var info strings.Builder
	for _, line := range r.Info {
		if strings.ContainsRune(line, '\n') {
			return nil, &ValueError{Name: "info"}
		}
		info.WriteString(line)
		info.WriteByte('\n')
	}
	if info.Len() > maxSessionInfo {
		return nil, &ValueError{Name: "info"}
	}
	if len(r.Dirs) > maxSessionDirs {
		return nil, &ValueError{Name: "directories"}
	}
	seconds := make([]string, 0, 4)
	for i, d := range []time.Duration{r.Lifetime, r.Repeat, r.StepWait, r.EndWait} {
		// Only the time for a repeated acquisition may be zero.
		lowest := time.Second
		if i == 1 {
			lowest = 0
		}
		if d < lowest || d > maxSessionSeconds*time.Second || d%time.Second != 0 {
			return nil, &ValueError{Name: "seconds"}
		}
		seconds = append(seconds, strconv.FormatInt(int64(d/time.Second), 10))
	}
	heed := "1"
	if r.IgnoreFreeze {
		heed = "0"
	}
	all := []string{r.Root, r.Operation, info.String()}
	all = append(all, seconds...)
	all = append(all, heed, r.Lock.File, r.Lock.StepFile, r.Lock.HolderFile, r.EvictFile,
		r.FreezeFile, r.ServerFreezeFile, strconv.Itoa(len(r.Dirs)))
	return append(all, r.Dirs...), nil
}

// sessionLine is one line of a lock session: its words after the word
// "starshift" and, for a held lock and a freeze, the reported file.
type sessionLine struct {
	words  []string
	report []byte
}

func (l sessionLine) word() string {
	if len(l.words) == 0 {
		return ""
	}
	return l.words[0]
}

// Session is a running lock session. Its methods are called by one
// goroutine at a time.
type Session struct {
	stream  Stream
	request SessionRequest

	// lines carries the lines of the session to the caller. The goroutine
	// of receive closes it when no further line follows, and closes
	// finished when the output has ended.
	lines    chan sessionLine
	finished chan struct{}
	// quit is closed when the session is killed: no line is then waited
	// for any more.
	quit     chan struct{}
	quitOnce sync.Once

	beats uint64

	// over is true when the session has ended, and result states how.
	over   bool
	result error
}

// StartSession starts a lock session on the server of the runner. The
// session lives until Release or Close has returned; the caller calls one
// of them in every case. When ctx is cancelled before that, the session is
// killed: the kernel frees the lock, and the holder file is stale.
func StartSession(ctx context.Context, runner StreamRunner, request SessionRequest) (*Session, error) {
	values, err := request.values()
	if err != nil {
		return nil, err
	}
	framed, err := frame(values...)
	if err != nil {
		return nil, err
	}
	stream, err := runner.Start(ctx, LockSession(), framed)
	if err != nil {
		return nil, fmt.Errorf("start the lock session: %w", err)
	}
	return newSession(stream, request), nil
}

// newSession returns the session of a started shell and starts the
// goroutine that reads its output. The goroutine ends with the output.
func newSession(stream Stream, request SessionRequest) *Session {
	s := &Session{
		stream:   stream,
		request:  request,
		lines:    make(chan sessionLine, 4),
		finished: make(chan struct{}),
		quit:     make(chan struct{}),
	}
	go s.receive()
	return s
}

// receive reads the output of the session to its end and passes on every
// line. It ends when the output ends, which Kill brings about.
func (s *Session) receive() {
	defer close(s.finished)
	reader := bufio.NewReaderSize(s.stream, maxSessionLine)
	for {
		line, found := readSessionLine(reader)
		if found != lineRead {
			close(s.lines)
			if found == lineForeign {
				// What follows is no line of a session. The shell is ended,
				// and its output is read to the end so that it never waits
				// for a reader.
				// The rest is dropped, and so is the reason for which it ends.
				s.kill()
				_, _ = io.Copy(io.Discard, reader)
			}
			return
		}
		select {
		case s.lines <- line:
		case <-s.quit:
		}
	}
}

// What readSessionLine found: a line, the end of the output, or output
// that is no line of a session.
const (
	lineRead = iota
	lineEnd
	lineForeign
)

// readSessionLine reads one line of a session and the file that follows
// it.
func readSessionLine(reader *bufio.Reader) (sessionLine, int) {
	raw, err := reader.ReadSlice('\n')
	if errors.Is(err, io.EOF) && len(raw) == 0 {
		return sessionLine{}, lineEnd
	}
	if err != nil {
		return sessionLine{}, lineForeign
	}
	text, found := strings.CutPrefix(strings.TrimSuffix(string(raw), "\n"), "starshift ")
	if !found {
		return sessionLine{}, lineForeign
	}
	line := sessionLine{words: strings.Split(text, " ")}
	var size string
	switch {
	case line.word() == "held" && len(line.words) == 2:
		size = line.words[1]
	case line.word() == "frozen" && len(line.words) == 3:
		size = line.words[2]
	default:
		return line, lineRead
	}
	n, err := strconv.Atoi(size)
	if err != nil || n < 0 || n > maxReport {
		return sessionLine{}, lineForeign
	}
	line.report = make([]byte, n)
	if _, err := io.ReadFull(reader, line.report); err != nil {
		return sessionLine{}, lineForeign
	}
	return line, lineRead
}

// kill ends the shell at once and stops the waiting for its lines.
func (s *Session) kill() {
	s.quitOnce.Do(func() {
		close(s.quit)
		// A shell that has ended cannot be killed, which is no failure.
		_ = s.stream.Kill()
	})
}

// next returns the next line of the session. It reports false when the
// output has ended.
func (s *Session) next(ctx context.Context) (sessionLine, bool, error) {
	select {
	case line, ok := <-s.lines:
		return line, ok, nil
	case <-ctx.Done():
		return sessionLine{}, false, ctx.Err()
	}
}

// Acquire waits for the outcome of the acquisition. It returns nil when
// the session holds the lock. A *HeldError, a *FrozenError and a
// *StepLockBusyError state why the lock was not taken; the session has
// then ended. When ctx ends first, the caller ends the session with Close.
func (s *Session) Acquire(ctx context.Context) error {
	line, ok, err := s.next(ctx)
	if err != nil {
		return err
	}
	if ok && line.word() == "acquired" && len(line.words) == 1 {
		return nil
	}
	return s.ended(ctx, line, ok)
}

// Beat sends one heartbeat and waits for its answer. It returns nil when
// the session answered, a *SessionEndedError when the session has ended,
// for example after an eviction, and the error of ctx when no answer came
// in time.
func (s *Session) Beat(ctx context.Context) error {
	s.beats++
	number := strconv.FormatUint(s.beats, 10)
	// A heartbeat that cannot be written means that the session has ended:
	// its last line, which is read below, says why.
	_, _ = io.WriteString(s.stream, "beat "+number+"\n")
	for {
		line, ok, err := s.next(ctx)
		if err != nil {
			return err
		}
		if ok && line.word() == "alive" && len(line.words) == 2 {
			if line.words[1] == number {
				return nil
			}
			// The answer to an earlier heartbeat, which was not waited for.
			continue
		}
		return s.ended(ctx, line, ok)
	}
}

// Release makes the session give the lock up and waits for its end. It
// returns nil when the session wrote the holder file empty and ended. When
// ctx ends first, the session is killed: the kernel frees the lock, and
// the holder file is stale.
func (s *Session) Release(ctx context.Context) error {
	// A line that cannot be written means that the session has ended: its
	// last line, which is read below, says why.
	_, _ = io.WriteString(s.stream, "release\n")
	err := s.end(ctx)
	var ended *SessionEndedError
	if errors.As(err, &ended) && ended.Reason == EndReleased && !ended.Stale {
		return nil
	}
	return err
}

// Close ends the session by the end of its input and waits for its end.
// A session that holds the lock then writes the holder file empty. When
// ctx ends first, the session is killed. Close returns the error that
// states how the session ended: a *SessionEndedError in the ordinary case.
// After Release or Close, a further Close does nothing and returns the
// same.
func (s *Session) Close(ctx context.Context) error {
	// An input that is closed already is the wanted state.
	_ = s.stream.CloseInput()
	return s.end(ctx)
}

// end waits for the last line of the session and for the end of the
// shell.
func (s *Session) end(ctx context.Context) error {
	var last sessionLine
	got := false
	for !s.over {
		line, ok, err := s.next(ctx)
		if err != nil {
			s.kill()
			<-s.finished
			// The shell was killed; the error below says so.
			_, _ = s.stream.Wait()
			s.over, s.result = true, fmt.Errorf("the lock session did not end and was killed: %w", err)
			break
		}
		if !ok {
			return s.ended(ctx, last, got)
		}
		if w := line.word(); w != "alive" && w != "acquired" {
			last, got = line, true
		}
	}
	return s.result
}

// ended waits for the end of the shell and returns the error that its
// last line and its exit status state. Without a last line, got is false.
func (s *Session) ended(ctx context.Context, last sessionLine, got bool) error {
	if s.over {
		return s.result
	}
	select {
	case <-s.finished:
	case <-ctx.Done():
		s.kill()
		<-s.finished
	}
	output, err := s.stream.Wait()
	s.over, s.result = true, s.interpret(last, got && err == nil, output)
	return s.result
}

// interpret returns the error that the last line of a session and the
// exit status of its shell state. The two must agree; anything else is a
// failure of the session.
func (s *Session) interpret(last sessionLine, got bool, output Output) error {
	lock, status := s.request.Lock, output.Status
	failure := &FailedError{Script: LockSession().name, Stage: StageShell, Status: status, Stderr: string(output.Stderr)}
	if !got {
		return failure
	}
	words := last.words
	switch {
	case status == statusHeld && len(words) == 2 && words[0] == "held":
		return &HeldError{Lock: lock, Holder: last.report}
	case status == statusFrozen && len(words) == 3 && words[0] == "frozen" && words[1] == "1" && s.request.FreezeFile != "":
		return &FrozenError{File: s.request.FreezeFile, Content: last.report}
	case status == statusFrozen && len(words) == 3 && words[0] == "frozen" && words[1] == "2" && s.request.ServerFreezeFile != "":
		return &FrozenError{File: s.request.ServerFreezeFile, ServerWide: true, Content: last.report}
	case status == statusStepLock && len(words) == 1 && words[0] == "step-lock-busy":
		return &StepLockBusyError{Lock: lock}
	case status == statusDone && len(words) == 2 && words[0] == "ended" && validEnd(words[1]):
		return &SessionEndedError{Lock: lock, Reason: words[1]}
	case status == statusStale && len(words) == 2 && words[0] == "stale" && validEnd(words[1]):
		return &SessionEndedError{Lock: lock, Reason: words[1], Stale: true}
	case status == statusRefused && len(words) >= 2 && words[0] == "refused":
		if refused := s.refusal(words[1:]); refused != nil {
			return refused
		}
	case status == statusMalformed && len(words) == 1 && words[0] == "malformed":
		failure.Stage = StageValues
	case status == statusFailed && len(words) == 2 && words[0] == "failed" &&
		oneOf(words[1], StageOpen, StageLock, StageTemporary, StageRename, StageCreate, StageFlush):
		failure.Stage = words[1]
	}
	return failure
}

func validEnd(reason string) bool {
	return oneOf(reason, EndReleased, EndInput, EndExpired, EndEvicted, EndProtocol)
}

// refusal returns the error for a last line that refuses a path, and nil
// for a line that names none of the paths of a session.
func (s *Session) refusal(words []string) *RefusedError {
	lock := s.request.Lock
	directory := func(file string) string {
		if i := strings.LastIndexByte(file, '/'); i >= 0 {
			return file[:i]
		}
		return "."
	}
	switch strings.Join(words, " ") {
	case RefusedRoot:
		return &RefusedError{Path: s.request.Root, Reason: RefusedRoot}
	case RefusedSetup:
		return &RefusedError{Path: "locks", Reason: RefusedSetup}
	case RefusedDirectory + " lock":
		return &RefusedError{Path: directory(lock.File), Reason: RefusedDirectory}
	case RefusedDirectory + " holder":
		return &RefusedError{Path: directory(lock.HolderFile), Reason: RefusedDirectory}
	case RefusedFile + " lock":
		return &RefusedError{Path: lock.File, Reason: RefusedFile}
	case RefusedFile + " step":
		return &RefusedError{Path: lock.StepFile, Reason: RefusedFile}
	case RefusedFile + " holder":
		return &RefusedError{Path: lock.HolderFile, Reason: RefusedFile}
	}
	return nil
}
