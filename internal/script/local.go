package script

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// DefaultPath is the search path of a LocalRunner that names none.
const DefaultPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// maxOutput is the number of bytes that a runner keeps of each output
// stream of a script. A script writes one line.
const maxOutput = 64 << 10

// LocalRunner runs a fixed script on the machine of the caller, with the
// real shell and utilities. It stands for a server in tests.
type LocalRunner struct {
	// Path is the search path for the shell and for the utilities that a
	// script starts. An empty Path means DefaultPath.
	Path string
}

// Run starts the shell with an argument list and an environment that
// holds the search path and the locale only. Without a deadline in ctx,
// the deadline of a fixed script applies. When the deadline passes or ctx
// is cancelled, the shell and every process it started are killed. The
// error of a passed deadline lists the processes that ran shortly before.
func (r LocalRunner) Run(ctx context.Context, s Script, values []byte) (Output, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, Deadline)
		defer cancel()
	}
	cmd, err := r.command(ctx)
	if err != nil {
		return Output{}, err
	}
	var stdout, stderr limitedBuffer
	cmd.Stdin = s.Input(values)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return Output{}, fmt.Errorf("run the shell: %w", err)
	}
	group := watchGroup(ctx, cmd.Process.Pid)
	err = cmd.Wait()
	group.stop()
	out := Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	var exited *exec.ExitError
	switch {
	case err == nil:
		return out, nil
	case errors.As(err, &exited) && exited.ExitCode() >= 0:
		out.Status = exited.ExitCode()
		return out, nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return out, fmt.Errorf("%w; %s", ctx.Err(), group)
	case ctx.Err() != nil:
		return out, ctx.Err()
	default:
		return out, fmt.Errorf("run the shell: %w", err)
	}
}

// command returns the shell as a command that is ready to start: with an
// argument list, an environment that holds the search path and the locale
// only, and a process group of its own, which is killed when ctx ends.
func (r LocalRunner) command(ctx context.Context) (*exec.Cmd, error) {
	path := r.Path
	if path == "" {
		path = DefaultPath
	}
	shell := Shell()
	program, err := lookPath(shell[0], path)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, program, shell[1:]...) //nolint:gosec // the program is the constant shell, found on the search path of the runner
	cmd.Env = []string{"PATH=" + path, "LC_ALL=C"}
	cmd.Dir = "/"
	// The shell leads a process group of its own, so that the utilities it
	// started end with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd, nil
}

// Start starts the shell as Run does and leaves its standard input open.
// The shell has no deadline: it runs until it ends by itself, until Kill,
// or until ctx is cancelled, which kills it and every process it started.
// The returned Stream is a *LocalStream.
func (r LocalRunner) Start(ctx context.Context, s Script, values []byte) (Stream, error) {
	cmd, err := r.command(ctx)
	if err != nil {
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("open the input of the shell: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("open the output of the shell: %w", err)
	}
	stream := &LocalStream{cmd: cmd, stdin: stdin, stdout: stdout}
	cmd.Stderr = &stream.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the shell: %w", err)
	}
	// The text and the values are shorter than the buffer of a pipe, and
	// the shell reads them as they arrive.
	if _, err := io.Copy(stdin, s.Input(values)); err != nil {
		killErr := stream.Kill()
		_, waitErr := stream.Wait()
		return nil, errors.Join(fmt.Errorf("send the script to the shell: %w", err), killErr, waitErr)
	}
	return stream, nil
}

// LocalStream is a shell that a LocalRunner started with an open standard
// input.
type LocalStream struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.Reader
	stderr limitedBuffer

	closeInput sync.Once
	closeErr   error

	// mu guards ended, which is true when the shell has been waited for:
	// its process group may then belong to other processes.
	mu    sync.Mutex
	ended bool
}

// Pid returns the process identifier of the shell, which is also the
// identifier of its process group.
func (l *LocalStream) Pid() int { return l.cmd.Process.Pid }

// Write sends bytes to the standard input of the shell.
func (l *LocalStream) Write(p []byte) (int, error) { return l.stdin.Write(p) }

// Read reads from the standard output of the shell.
func (l *LocalStream) Read(p []byte) (int, error) { return l.stdout.Read(p) }

// CloseInput closes the standard input of the shell.
func (l *LocalStream) CloseInput() error {
	l.closeInput.Do(func() { l.closeErr = l.stdin.Close() })
	return l.closeErr
}

// Kill kills the shell and every process of its process group. It does
// nothing after Wait has returned.
func (l *LocalStream) Kill() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ended {
		return nil
	}
	if err := syscall.Kill(-l.cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("kill the shell: %w", err)
	}
	return nil
}

// Wait waits for the shell to end. A shell that a signal ended is an
// error.
func (l *LocalStream) Wait() (Output, error) {
	err := l.cmd.Wait()
	l.mu.Lock()
	l.ended = true
	l.mu.Unlock()
	// The input is closed in every case, so that no descriptor stays open.
	// That it may be closed already is no failure.
	_ = l.CloseInput()
	out := Output{Stderr: l.stderr.Bytes()}
	var exited *exec.ExitError
	switch {
	case err == nil:
		return out, nil
	case errors.As(err, &exited) && exited.ExitCode() >= 0:
		out.Status = exited.ExitCode()
		return out, nil
	default:
		return out, fmt.Errorf("run the shell: %w", err)
	}
}

// lookPath returns the first executable file with the name in the
// directories of the search path.
func lookPath(name, path string) (string, error) {
	for _, directory := range filepath.SplitList(path) {
		if !filepath.IsAbs(directory) {
			continue
		}
		candidate := filepath.Join(directory, name)
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s: %w", name, exec.ErrNotFound)
}

// limitedBuffer keeps the first maxOutput bytes that are written to it
// and drops the rest.
type limitedBuffer struct {
	buffer bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := maxOutput - b.buffer.Len(); room > 0 {
		b.buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (b *limitedBuffer) Bytes() []byte { return b.buffer.Bytes() }
