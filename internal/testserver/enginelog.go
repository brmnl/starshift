//go:build integration

package testserver

import (
	"context"
	"testing"
	"time"
)

// engineLogLines is the number of lines of the log of a test server that a
// failed test shows at most.
const engineLogLines = "200"

// Log returns what the Docker Engine and the SSH server of the test server
// wrote since the given moment, each line with its time and at most the
// last 200, or the reason why it cannot be read. A test shows it when a
// command on the server failed: the server is removed with its log when the
// test ends.
func (s *Server) Log(ctx context.Context, since time.Time) string {
	return serverLog(ctx, s.name, "--since", since.UTC().Format(time.RFC3339Nano))
}

// serverLog returns the last lines that the container of a test server
// wrote, limited further by the given options of "docker container logs".
func serverLog(ctx context.Context, name string, options ...string) string {
	args := append([]string{"container", "logs", "--timestamps", "--tail", engineLogLines}, options...)
	stdout, stderr, err := run(context.WithoutCancel(ctx), commandTimeout, "docker", append(args, "--", name)...)
	if err != nil {
		return err.Error()
	}
	return stdout + stderr
}

// logWhenFailed writes the last lines of the log of a test server into the
// log of the test when the test failed. It is registered after the removal
// of the container and so runs before it.
func logWhenFailed(ctx context.Context, t *testing.T, name string) {
	t.Helper()
	ctx = context.WithoutCancel(ctx)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("testserver: the last lines of the log of %s:\n%s", name, serverLog(ctx, name))
		}
	})
}
