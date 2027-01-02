// Package source prepares the source of a build from Git
// (docs/spec/03-build-and-images.md, IMG-010 to IMG-012): it finds the
// work tree and the commit, lists the paths with uncommitted changes and
// the files whose content a large-file filter provides, and writes a
// snapshot of the commit into a private directory with the archive
// facility of Git, which leaves out the paths with the attribute
// export-ignore.
//
// It is the one package that starts the git program. The program is
// looked up in the absolute entries of the search path and started with
// an argument list, an environment of its own and a deadline, never
// through a shell. Every command only reads the repository: none writes
// the working tree, the index, the Git directory or a reference, and none
// runs a hook. The status is read with optional locks off, so that it
// does not refresh the index, and without the file system monitor, which
// a repository can name as a program to run.
package source

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/stop"
)

// Program is the name under which the git program is looked up.
const Program = "git"

const (
	// timeout limits each command but the archive.
	timeout = 30 * time.Second
	// archiveTimeout limits the archive and its extraction.
	archiveTimeout = 10 * time.Minute
	// outputLimit is the number of bytes kept of the standard output of a
	// command other than the archive, and messageLimit of its standard
	// error.
	outputLimit  = 16 << 20
	messageLimit = 4096
	// shownLimit is the number of paths that a message lists (IMG-011,
	// IMG-012).
	shownLimit = 20
	// submoduleMode is the mode of a submodule in a tree of Git.
	submoduleMode = "160000"
	// usageStatus is the exit status of git for an option that it does not
	// know (F-1118).
	usageStatus = 129
)

// ErrNotFound reports that no absolute entry of the search path holds the
// git program.
var ErrNotFound = errors.New("the program git was not found in an absolute entry of PATH")

// ErrNoWorkTree reports a directory that is not inside a Git work tree.
var ErrNoWorkTree = errors.New("the directory is not inside a Git work tree")

// CommandError reports a command of git that failed, did not start or did
// not end in time. Message is the first line of its standard error, in a
// form that is safe to show, and Status the exit status of a command that
// ended with another status than 0, or 0.
type CommandError struct {
	Command string
	Message string
	Status  int
}

// Error states the command and the message.
func (e *CommandError) Error() string {
	return e.Command + ": " + e.Message
}

// Git starts the git program of the operator machine.
type Git struct {
	// directories holds the absolute entries of the search path.
	directories []string
	env         []string
	// recorder receives every start and end, or is nil.
	recorder Recorder
}

// Find looks the git program up in the absolute entries of the search
// path that getenv("PATH") returns. The program receives the search path,
// the home directory and the variables that select the configuration of
// Git, and nothing else of the environment of starshift.
func Find(getenv func(string) string) (Git, error) {
	var directories []string
	for _, entry := range filepath.SplitList(getenv("PATH")) {
		if filepath.IsAbs(entry) {
			directories = append(directories, entry)
		}
	}
	if _, found := lookPath(directories, Program); !found {
		return Git{}, ErrNotFound
	}
	env := []string{"PATH=" + strings.Join(directories, string(os.PathListSeparator)), "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0"}
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM"} {
		if value := getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	return Git{directories: directories, env: env}, nil
}

// lookPath returns the path of the first executable regular file with the
// given name in the directories.
func lookPath(directories []string, name string) (string, bool) {
	for _, directory := range directories {
		candidate := filepath.Join(directory, name)
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, true
		}
	}
	return "", false
}

// command prepares one start of git in the directory dir: the program by
// the absolute path that the lookup finds, the options that keep the file
// system monitor off, and the arguments. No shell takes part. The error
// is ErrNotFound.
func (g Git) command(ctx context.Context, dir string, arguments []string) (*exec.Cmd, error) {
	program, found := lookPath(g.directories, Program)
	if !found {
		return nil, ErrNotFound
	}
	full := append([]string{"-C", dir, "-c", "core.fsmonitor=false", "-c", "core.quotePath=false"}, arguments...)
	cmd := exec.CommandContext(ctx, program, full...) //nolint:gosec // The program is the one found through the absolute entries of the search path, and every value is one argument of its own.
	cmd.Env = g.env
	cmd.WaitDelay = time.Second
	return cmd, nil
}

// run runs git with the arguments in dir and returns its standard output.
// A failure is a *CommandError.
func (g Git) run(ctx context.Context, dir string, arguments ...string) ([]byte, error) {
	return g.runWith(ctx, dir, nil, arguments)
}

// runWith is run with the standard input stdin, or none where it is nil.
func (g Git) runWith(ctx context.Context, dir string, stdin []byte, arguments []string) ([]byte, error) {
	limited, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, err := g.command(limited, dir, arguments)
	if err != nil {
		return nil, err
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	stdout, stderr := &limitedBuffer{limit: outputLimit}, &limitedBuffer{limit: messageLimit}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	forget, err := g.start(limited, cmd)
	if err != nil {
		return nil, err
	}
	defer forget()
	err = cmd.Wait()
	shown := "git " + strings.Join(arguments, " ")
	switch {
	case ctx.Err() != nil:
		return nil, fmt.Errorf("%s: %w", shown, context.Cause(ctx))
	case limited.Err() != nil:
		return nil, &CommandError{Command: shown, Message: "no answer within " + timeout.String()}
	case stdout.dropped:
		return nil, &CommandError{Command: shown, Message: "more than " + strconv.Itoa(outputLimit) + " bytes of output"}
	case err != nil:
		failure := &CommandError{Command: shown, Message: firstLine(stderr.String(), err)}
		var status *exec.ExitError
		if errors.As(err, &status) && status.Exited() {
			failure.Status = status.ExitCode()
		}
		return nil, failure
	}
	return stdout.data, nil
}

// start starts a command as a child process of the invocation and hands
// its start to the recorder. The caller calls forget once the process has
// been collected, which hands its end to the recorder.
func (g Git) start(ctx context.Context, cmd *exec.Cmd) (func(), error) {
	record := g.record(append([]string{Program}, cmd.Args[1:]...))
	collected, err := stop.Start(ctx, func() (*os.Process, error) {
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd.Process, nil
	})
	if err != nil {
		if errors.Is(err, stop.ErrEnded) {
			record("not started: the invocation has ended")
			return nil, err
		}
		message := "the program could not be started: " + strconv.Quote(err.Error())
		record("not started: " + message)
		return nil, &CommandError{Command: "git", Message: message}
	}
	return func() {
		collected()
		outcome := "ended"
		if cmd.ProcessState != nil {
			outcome = cmd.ProcessState.String()
		}
		record(outcome)
	}, nil
}

// Recorder receives each start of git and its end, so that the
// invocation records every command that it ran in its operation log
// (docs/spec/15-cli-and-output.md, CLI-035). It receives the argument
// list alone. A Recorder is called from the goroutine that called the
// method of Git.
type Recorder interface {
	// Started is called before the program starts, with the program name
	// and its arguments.
	Started(command []string)
	// Ended is called once the program has ended, or could not be
	// started, with the same command, how it ended in words and the
	// time since it was started.
	Ended(command []string, outcome string, spent time.Duration)
}

// Recording returns a copy of g that hands every start of git and its end
// to the recorder.
func (g Git) Recording(recorder Recorder) Git {
	g.recorder = recorder
	return g
}

// record hands the start of a command to the recorder and returns the
// function that hands on its end. Without a recorder both do nothing.
func (g Git) record(command []string) func(outcome string) {
	if g.recorder == nil {
		return func(string) {}
	}
	started := time.Now()
	g.recorder.Started(command)
	return func(outcome string) {
		g.recorder.Ended(command, outcome, time.Since(started))
	}
}

// WorkTree returns the top directory of the Git work tree that holds dir.
// The error is ErrNoWorkTree for a directory outside every work tree.
func (g Git) WorkTree(ctx context.Context, dir string) (string, error) {
	out, err := g.run(ctx, dir, "rev-parse", "--is-inside-work-tree", "--show-toplevel")
	var failed *CommandError
	if errors.As(err, &failed) && strings.Contains(failed.Message, "not a git repository") {
		return "", ErrNoWorkTree
	}
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) != 2 || lines[0] != "true" || !filepath.IsAbs(lines[1]) {
		return "", ErrNoWorkTree
	}
	return lines[1], nil
}

// Commit returns the full identifier of the commit that is checked out in
// the work tree.
func (g Git) Commit(ctx context.Context, top string) (string, error) {
	out, err := g.run(ctx, top, "rev-parse", "--verify", "--end-of-options", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	commit := strings.TrimSpace(string(out))
	if len(commit) != 40 && len(commit) != 64 {
		return "", &CommandError{Command: "git rev-parse", Message: "the commit " + strconv.Quote(commit) + " has not the form of an identifier"}
	}
	for _, c := range commit {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", &CommandError{Command: "git rev-parse", Message: "the commit " + strconv.Quote(commit) + " has not the form of an identifier"}
		}
	}
	return commit, nil
}

// Changes returns the paths of the work tree with uncommitted changes and
// the untracked paths, relative to its top directory, in the order of
// Git. Ignored paths are not listed.
func (g Git) Changes(ctx context.Context, top string) ([]string, error) {
	out, err := g.run(ctx, top, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return nil, err
	}
	var paths []string
	records := bytes.Split(out, []byte{0})
	for i := 0; i < len(records); i++ {
		record := records[i]
		if len(record) < 4 {
			continue
		}
		paths = append(paths, string(record[3:]))
		// A rename or a copy is followed by its source path.
		if record[0] == 'R' || record[0] == 'C' {
			i++
		}
	}
	return paths, nil
}

// Submodules returns the paths of the submodules of the commit below the
// directory prefix of the work tree, relative to its top directory; an
// empty prefix stands for the whole tree.
func (g Git) Submodules(ctx context.Context, top, commit, prefix string) ([]string, error) {
	arguments := []string{"ls-tree", "-r", "-z", "--full-tree", "--end-of-options", commit}
	if prefix != "" && prefix != "." {
		arguments = append(arguments, "--", prefix)
	}
	out, err := g.run(ctx, top, arguments...)
	if err != nil {
		return nil, err
	}
	var paths []string
	for record := range bytes.SplitSeq(out, []byte{0}) {
		meta, path, found := bytes.Cut(record, []byte{'\t'})
		if found && bytes.HasPrefix(meta, []byte(submoduleMode+" ")) {
			paths = append(paths, string(path))
		}
	}
	return paths, nil
}

// largeFileFilter is the value of the attribute filter that the Git
// extension for large files sets (IMG-011).
const largeFileFilter = "lfs"

// LargeFiles returns the paths of the files of the commit below the
// directory prefix of the work tree, relative to its top directory, that
// have the attribute filter=lfs; an empty prefix stands for the whole
// tree. The archive facility of Git passes such a file through the filter
// that the configuration of the user names for it (F-1119), so its
// content in a snapshot depends on what that filter provides on the
// operator machine (IMG-011).
//
// The attributes are those of the commit, as the archive reads them
// (F-1118). A git older than 2.40.0, which cannot read the attributes of
// a commit, gives those of the index.
func (g Git) LargeFiles(ctx context.Context, top, commit, prefix string) ([]string, error) {
	arguments := []string{"ls-tree", "-r", "-z", "--name-only", "--full-tree", "--end-of-options", commit}
	if prefix != "" && prefix != "." {
		arguments = append(arguments, "--", prefix)
	}
	paths, err := g.run(ctx, top, arguments...)
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	out, err := g.runWith(ctx, top, paths, []string{"check-attr", "-z", "--stdin", "--source", commit, "filter"})
	var failed *CommandError
	if errors.As(err, &failed) && failed.Status == usageStatus {
		out, err = g.runWith(ctx, top, paths, []string{"check-attr", "-z", "--stdin", "--cached", "filter"})
	}
	if err != nil {
		return nil, err
	}
	// Each path is stated in three fields: the path, the attribute and
	// its value.
	fields := bytes.Split(bytes.TrimSuffix(out, []byte{0}), []byte{0})
	var large []string
	for i := 0; i+2 < len(fields); i += 3 {
		if string(fields[i+2]) == largeFileFilter {
			large = append(large, string(fields[i]))
		}
	}
	return large, nil
}

// Snapshot writes the files of the commit, as the archive facility of Git
// produces them, into the directory dest, which exists and is empty.
// Paths with the attribute export-ignore are left out; nothing of the
// work tree is read. Every entry is written through an os.Root of dest,
// so that no entry reaches outside it.
func (g Git) Snapshot(ctx context.Context, top, commit, dest string) error {
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }() // Nothing was written through the root once it is closed.
	limited, cancel := context.WithTimeout(ctx, archiveTimeout)
	defer cancel()
	cmd, err := g.command(limited, top, []string{"archive", "--format=tar", "--end-of-options", commit})
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr := &limitedBuffer{limit: messageLimit}
	cmd.Stderr = stderr
	forget, err := g.start(limited, cmd)
	if err != nil {
		return err
	}
	defer forget()
	extracted := extract(root, stdout)
	// The rest of the archive is read, so that git ends.
	_, _ = io.Copy(io.Discard, stdout)
	waited := cmd.Wait()
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("git archive: %w", context.Cause(ctx))
	case limited.Err() != nil:
		return &CommandError{Command: "git archive", Message: "not complete within " + archiveTimeout.String()}
	case waited != nil:
		return &CommandError{Command: "git archive", Message: firstLine(stderr.String(), waited)}
	case extracted != nil:
		return fmt.Errorf("extract the archive of the commit: %w", extracted)
	}
	return nil
}

// extract writes the entries of a tar archive of git archive into root:
// directories, regular files with the execute bits of their mode, and
// symbolic links. Another kind of entry, and a name that is not local,
// is an error.
func extract(root *os.Root, archive io.Reader) error {
	reader := tar.NewReader(archive)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(header.Name, "/")
		if header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if !filepath.IsLocal(name) {
			return fmt.Errorf("the entry %q has no local name", header.Name)
		}
		if dir := filepath.Dir(name); dir != "." {
			if err := root.MkdirAll(dir, 0o700); err != nil {
				return err
			}
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			mode := fs.FileMode(0o600)
			if header.Mode&0o100 != 0 {
				mode = 0o700
			}
			file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(file, reader) //nolint:gosec // The archive is the one that git makes of a commit of the project, which the user builds; its size is what the commit holds.
			if closeErr := file.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := root.Symlink(header.Linkname, name); err != nil {
				return err
			}
		default:
			return fmt.Errorf("the entry %q has the type %q, which a snapshot does not hold", header.Name, header.Typeflag)
		}
	}
}

// Listed returns up to 20 paths of a list for a message, and the number
// of the others.
func Listed(paths []string) (shown []string, more int) {
	if len(paths) <= shownLimit {
		return paths, 0
	}
	return paths[:shownLimit], len(paths) - shownLimit
}

// limitedBuffer keeps the first bytes written to it, up to its limit.
type limitedBuffer struct {
	limit   int
	data    []byte
	dropped bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	room := b.limit - len(b.data)
	if room < len(p) {
		b.dropped = true
	}
	if room > 0 {
		b.data = append(b.data, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return string(b.data) }

// firstLine returns the first line of a text of git that is not empty,
// quoted, or the error of the process.
func firstLine(text string, err error) string {
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" {
			if len(line) > 200 {
				line = line[:200] + "..."
			}
			return strconv.Quote(line)
		}
	}
	return strconv.Quote(err.Error())
}
