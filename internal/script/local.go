package script

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
// is cancelled, the shell and every process it started are killed.
func (r LocalRunner) Run(ctx context.Context, s Script, values []byte) (Output, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, Deadline)
		defer cancel()
	}
	path := r.Path
	if path == "" {
		path = DefaultPath
	}
	shell := Shell()
	program, err := lookPath(shell[0], path)
	if err != nil {
		return Output{}, err
	}

	var stdout, stderr limitedBuffer
	cmd := exec.CommandContext(ctx, program, shell[1:]...) //nolint:gosec // the program is the constant shell, found on the search path of the runner
	cmd.Env = []string{"PATH=" + path, "LC_ALL=C"}
	cmd.Dir = "/"
	cmd.Stdin = s.Input(values)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// The shell leads a process group of its own, so that the utilities it
	// started end with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 5 * time.Second

	err = cmd.Run()
	out := Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	var exited *exec.ExitError
	switch {
	case err == nil:
		return out, nil
	case errors.As(err, &exited) && exited.ExitCode() >= 0:
		out.Status = exited.ExitCode()
		return out, nil
	case ctx.Err() != nil:
		return out, ctx.Err()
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
