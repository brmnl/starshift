//go:build integration

package testserver

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// errorLines is the number of lines of the error output of a failed
// program that its error shows.
const errorLines = 60

// docker runs one command of the docker program and returns its standard
// output.
func docker(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	stdout, _, err := run(ctx, timeout, "docker", args...)
	return stdout, err
}

// run starts a program with the arguments, an environment of its own and a
// deadline, and returns what it wrote. No shell is involved: each argument
// reaches the program as it is.
func run(ctx context.Context, timeout time.Duration, program string, args ...string) (stdout, stderr string, err error) {
	return runInput(ctx, timeout, "", program, args...)
}

// runInput is run with a standard input for the program: the text of a
// fixed script, or the content of a file that the program writes.
func runInput(ctx context.Context, timeout time.Duration, input, program string, args ...string) (stdout, stderr string, err error) {
	return runHolding(ctx, timeout, nil, input, program, args...)
}

// runHolding is runInput for a program that inherits the open file held,
// unless it is nil, and so keeps its lock until the program ends.
func runHolding(ctx context.Context, timeout time.Duration, held *os.File, input, program string, args ...string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // The program is one of two fixed names. The arguments are constants, names that this package generates, paths of temporary directories and what a test passes to the docker program of its test server.
	cmd.Env = environment()
	if held != nil {
		cmd.ExtraFiles = []*os.File{held}
	}
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	var stdoutBuffer, stderrBuffer bytes.Buffer
	cmd.Stdout = &stdoutBuffer
	cmd.Stderr = &stderrBuffer
	// A program that ignores the end of its deadline does not block the
	// test for ever.
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		subject := program
		if len(args) > 0 {
			subject += " " + args[0]
		}
		if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
			subject += " " + args[1]
		}
		return "", "", fmt.Errorf("%s: %w\n%s", subject, err, lastLines(stderrBuffer.String(), errorLines))
	}
	return stdoutBuffer.String(), stderrBuffer.String(), nil
}

// environment returns the environment of the programs that the package
// starts: the search path, the home directory, and the variables that tell
// the docker program where its engine and its configuration are. Nothing
// else of the environment of the test is passed on.
func environment() []string {
	environment := []string{
		// The image needs BuildKit, and no attestation is wanted for an
		// image that never leaves the machine.
		"DOCKER_BUILDKIT=1",
		"BUILDX_NO_DEFAULT_ATTESTATIONS=1",
	}
	for _, name := range []string{
		"PATH",
		"HOME",
		"XDG_RUNTIME_DIR",
		"DOCKER_HOST",
		"DOCKER_CONTEXT",
		"DOCKER_CONFIG",
		"DOCKER_TLS_VERIFY",
		"DOCKER_CERT_PATH",
	} {
		if value, ok := os.LookupEnv(name); ok {
			environment = append(environment, name+"="+value)
		}
	}
	return environment
}

// lastLines returns at most the last count lines of the text.
func lastLines(text string, count int) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > count {
		lines = lines[len(lines)-count:]
	}
	return strings.Join(lines, "\n")
}
