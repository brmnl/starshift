package transport

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/stop"
)

const (
	// clientProgram is the name under which the OpenSSH client is looked up.
	clientProgram = "ssh"

	// The oldest version of the OpenSSH client that is accepted.
	minimumMajor = 8
	minimumMinor = 9

	// versionPrefix begins the version text of every OpenSSH client.
	versionPrefix = "OpenSSH_"

	// versionTimeout limits the time the client has to print its version.
	versionTimeout = 10 * time.Second
	// versionOutputLimit is the number of bytes kept of that output.
	versionOutputLimit = 4096
	// waitDelay limits the wait for the output of a process that was
	// stopped at its deadline.
	waitDelay = time.Second
)

// Version is a version of OpenSSH: the two numbers that every release
// carries. A portable release with a suffix such as "p1" has the version
// of the release it is based on.
type Version struct {
	Major int
	Minor int
}

// MinimumVersion returns the oldest version of the OpenSSH client that
// starshift accepts.
func MinimumVersion() Version {
	return Version{Major: minimumMajor, Minor: minimumMinor}
}

// String returns the version in the form "8.9".
func (v Version) String() string {
	return fmt.Sprintf("%d.%d", v.Major, v.Minor)
}

// AtLeast reports whether v is the version minimum or a later one.
func (v Version) AtLeast(minimum Version) bool {
	if v.Major != minimum.Major {
		return v.Major > minimum.Major
	}
	return v.Minor >= minimum.Minor
}

// Client is the OpenSSH client of the operator machine.
type Client struct {
	// Path is the absolute path of the program.
	Path string
	// Version is the version that the program reports.
	Version Version
}

// FindClient looks up the program ssh in the absolute entries of PATH and
// reads its version. It opens no connection.
//
// A missing program is the error ssh.client_missing. A program that is
// not OpenSSH, that is older than the minimum version or that does not
// report a version is the error ssh.client_unsupported. Both have the
// exit class 4. An error that wraps the error of ctx means that the
// caller ended the check.
func FindClient(ctx context.Context, env Environment) (Client, error) {
	return findClient(ctx, env, versionTimeout)
}

func findClient(ctx context.Context, env Environment, timeout time.Duration) (Client, error) {
	path, found := lookPath(env.searchPath(), clientProgram)
	if !found {
		return Client{}, &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.SSHClientMissing,
			Message:  fmt.Sprintf("the program %s was not found", clientProgram),
			Cause:    fmt.Sprintf("no absolute entry of PATH holds an executable file named %s; relative and empty entries of PATH are not searched", clientProgram),
			Observed: notStarted,
			Next:     []exit.Action{{Action: fmt.Sprintf("install the OpenSSH client, version %s or later, or add its folder to PATH", MinimumVersion())}},
		}
	}
	output, err := readVersion(ctx, path, env, timeout)
	if err != nil {
		if ctx.Err() != nil {
			return Client{}, fmt.Errorf("reading the version of the OpenSSH client: %w", ctx.Err())
		}
		return Client{}, clientUnsupported(
			fmt.Sprintf("the program %s reported no version: OpenSSH %s or later is needed", clientProgram, MinimumVersion()),
			fmt.Sprintf("%s -V did not run to its end: %s", visible(path), visible(err.Error())),
		)
	}
	version, ok := ParseVersion(output)
	if !ok {
		line, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
		return Client{}, clientUnsupported(
			fmt.Sprintf("the program %s is not the OpenSSH client: OpenSSH %s or later is needed", clientProgram, MinimumVersion()),
			fmt.Sprintf("%s -V printed %s, which names no version of OpenSSH", visible(path), visible(line)),
		)
	}
	if !version.AtLeast(MinimumVersion()) {
		return Client{}, clientUnsupported(
			fmt.Sprintf("the OpenSSH client is too old: version %s was found, version %s or later is needed", version, MinimumVersion()),
			fmt.Sprintf("%s reports OpenSSH %s", visible(path), version),
		)
	}
	return Client{Path: path, Version: version}, nil
}

func clientUnsupported(message, cause string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.SSHClientUnsupported,
		Message:  message,
		Cause:    cause,
		Observed: notStarted,
		Next:     []exit.Action{{Action: fmt.Sprintf("install the OpenSSH client, version %s or later, and place its folder first in PATH", MinimumVersion())}},
	}
}

// ParseVersion reads the version from the text that "ssh -V" prints, for
// example "OpenSSH_9.6p1 Ubuntu-3ubuntu13, OpenSSL 3.0.13 30 Jan 2024".
// It reports false when no line begins with the name OpenSSH followed by
// two numbers.
func ParseVersion(output string) (Version, bool) {
	for line := range strings.Lines(output) {
		rest, ok := strings.CutPrefix(line, versionPrefix)
		if !ok {
			continue
		}
		major, rest, ok := leadingNumber(rest)
		if !ok || !strings.HasPrefix(rest, ".") {
			return Version{}, false
		}
		minor, _, ok := leadingNumber(rest[1:])
		if !ok {
			return Version{}, false
		}
		return Version{Major: major, Minor: minor}, true
	}
	return Version{}, false
}

// leadingNumber reads the decimal number of one to four digits at the
// start of s and returns it with the text after it.
func leadingNumber(s string) (int, string, bool) {
	const maxDigits = 4
	n, i := 0, 0
	for i < len(s) && isDigit(s[i]) {
		if i == maxDigits {
			return 0, "", false
		}
		n = n*10 + int(s[i]-'0')
		i++
	}
	if i == 0 {
		return 0, "", false
	}
	return n, s[i:], true
}

// lookPath returns the path of the first executable regular file with the
// given name in the directories. The directories are absolute, so the
// result never depends on the current directory.
func lookPath(directories []string, name string) (string, bool) {
	for _, directory := range directories {
		candidate := filepath.Join(directory, name)
		info, err := os.Stat(candidate)
		if err != nil {
			// An entry of PATH that does not hold the program, or that
			// cannot be read, is passed over as a shell does.
			continue
		}
		if info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, true
		}
	}
	return "", false
}

// readVersion runs the client with -V, which prints the version and
// contacts nothing, and returns what it wrote to both output streams.
func readVersion(ctx context.Context, path string, env Environment, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	output := &limitedBuffer{limit: versionOutputLimit}
	cmd := command(ctx, path, []string{"-V"}, env.Client(false, false))
	cmd.Stdout = output
	cmd.Stderr = output
	if err := run(ctx, cmd); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("no answer within %s", timeout)
		}
		return "", err
	}
	return output.String(), nil
}

// command prepares one start of the client: the program by its absolute
// path, an argument list and an explicit environment. No shell takes
// part. The caller gives ctx its deadline.
func command(ctx context.Context, path string, arguments, environment []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, arguments...) //nolint:gosec // The program is the client found through the absolute entries of PATH, and the arguments are an argument list that this package built.
	if environment == nil {
		// A nil environment would make the process inherit every variable.
		environment = []string{}
	}
	cmd.Env = environment
	cmd.WaitDelay = waitDelay
	return cmd
}

// start starts the client process that cmd describes as a child process
// of the invocation, so that it is ended when the invocation ends at
// once. The caller calls the returned function when it has waited for the
// process. After the invocation has ended at once, nothing is started.
func start(ctx context.Context, cmd *exec.Cmd) (forget func(), err error) {
	return stop.Start(ctx, func() (*os.Process, error) {
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd.Process, nil
	})
}

// run starts the client process that cmd describes, as start does, and
// waits for it.
func run(ctx context.Context, cmd *exec.Cmd) error {
	forget, err := start(ctx, cmd)
	if err != nil {
		return err
	}
	defer forget()
	return cmd.Wait()
}

// limitedBuffer keeps the first bytes written to it, up to its limit, and
// accepts and drops the rest.
type limitedBuffer struct {
	limit int
	data  []byte
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - len(b.data); room > 0 {
		b.data = append(b.data, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return string(b.data)
}
