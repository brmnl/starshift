package systrace

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// actVariable makes the test binary act in one way in place of running the
// tests.
const actVariable = "SYSTRACE_TEST_ACT"

func TestMain(m *testing.M) {
	if way := os.Getenv(actVariable); way != "" {
		if err := act(way); err != nil {
			_, _ = os.Stderr.WriteString(err.Error() + "\n")
			syscall.Exit(1)
		}
		syscall.Exit(7)
	}
	m.Run()
}

// act does one thing that a trace must show. The refused connection and
// the program that does not exist fail, and are events all the same.
func act(way string) error {
	switch way {
	case "nothing":
		return nil
	case "start":
		var out bytes.Buffer
		cmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", "echo text >made-by-a-child; exec /bin/sh -c 'exit 0'")
		cmd.Stdout = &out
		return cmd.Run()
	case "start_what_does_not_exist":
		if err := exec.CommandContext(context.Background(), "/no/such/program").Run(); err == nil {
			return errors.New("the program was started")
		}
		return syscall.Exec("/no/such/replacement", []string{"program"}, nil)
	case "connect":
		connection, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", "127.0.0.1:1")
		if err == nil {
			return connection.Close()
		}
		return nil
	case "change":
		if err := os.Mkdir("folder", 0o700); err != nil {
			return err
		}
		if err := os.Rename("folder", "renamed"); err != nil {
			return err
		}
		return os.Remove("renamed")
	case "read":
		_, err := os.ReadFile("given")
		return err
	}
	return errors.New("unknown way " + way)
}

// traced runs the test binary in one way and returns its events and the
// folder in which it ran.
func traced(t *testing.T, way string) (events []Event, folder string) {
	t.Helper()
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve the folder: got error %v, want none", err)
	}
	if err := os.WriteFile(filepath.Join(folder, "given"), nil, 0o600); err != nil {
		t.Fatalf("write a file: got error %v, want none", err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: got error %v, want none", err)
	}
	cmd := exec.CommandContext(t.Context(), binary) //nolint:gosec // The program is the test binary itself.
	cmd.Dir = folder
	cmd.Env = []string{actVariable + "=" + way}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	events, exit, err := Run(cmd)
	if err != nil {
		t.Fatalf("Run: got error %v, want none", err)
	}
	want := 7
	if way == "start_what_does_not_exist" {
		want = 1
	}
	if exit != want {
		t.Fatalf("status: got %d, want %d\nstandard error: %s", exit, want, stderr.String())
	}
	return events, folder
}

// The trace shows each thing that a program does and that the tests of the
// security properties forbid, also in a program that the program started,
// and it shows none of them for a program that does nothing.
//
// Spec: SEC-027
func TestRun(t *testing.T) {
	tests := []struct {
		way string
		// want holds events, as Event.String writes them without the
		// program. FOLDER stands for the current folder.
		want []string
	}{
		{way: "nothing"},
		{way: "start", want: []string{"process", "start /bin/sh", "change FOLDER/made-by-a-child", "start /bin/sh"}},
		{way: "start_what_does_not_exist", want: []string{"process", "start /no/such/program", "start /no/such/replacement"}},
		{way: "connect", want: []string{"socket inet", "connect inet 127.0.0.1:1"}},
		{way: "change", want: []string{"change FOLDER/folder", "change FOLDER/renamed"}},
		{way: "read", want: []string{"read FOLDER/given"}},
	}
	for _, tt := range tests {
		t.Run(tt.way, func(t *testing.T) {
			t.Parallel()
			events, folder := traced(t, tt.way)
			var got []string
			for _, event := range events {
				text := strings.TrimSpace(string(event.Kind) + " " + event.Name)
				// What a program reads and opens outside the folder when it
				// starts depends on the machine, such as the terminal that
				// a shell looks for.
				if (event.Kind == Read || event.Kind == Change) && !strings.HasPrefix(event.Name, folder) {
					continue
				}
				got = append(got, strings.ReplaceAll(text, folder, "FOLDER"))
			}
			got = slices.DeleteFunc(got, func(text string) bool { return text == "read FOLDER" })
			// The Go library may create a process only to learn whether the
			// kernel can, before it creates the one of the program. And
			// os.Remove asks first as for a file, then as for a folder.
			got = slices.Compact(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("events: got %q, want %q", got, tt.want)
			}
		})
	}
}
