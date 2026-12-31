package subprocess

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// inheritedHelper names the variable that turns a run of the test binary
// into the process of TestMarkInherited. Its value says whether the
// process marks its descriptors and how.
const inheritedHelper = "STARSHIFT_TEST_INHERITED"

// probe is a program that states whether the descriptor 3 is open in it.
const probe = `if (: >&3) 2>/dev/null; then echo open; else echo closed; fi`

// TestMain lets the test binary run as the process whose descriptors
// TestMarkInherited looks at: a program that inherited an open file from
// its parent and then starts a program of its own.
func TestMain(m *testing.M) {
	mode, helper := os.LookupEnv(inheritedHelper)
	if !helper {
		m.Run()
		return
	}
	switch mode {
	case "marked":
		MarkInherited()
	case "scanned":
		markUpTo(scanLimit())
	}
	// The command is started as every product package starts one: with
	// its standard streams and no further file.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "--", probe)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.Stdout = os.Stdout
	if err := cmd.Run(); err != nil {
		panic(err)
	}
}

// SEC-011-8: a file that was open when the program was started is open in
// no program that it starts. Without the mark the started program holds
// the file, which is what the first case shows.
//
// Spec: SEC-011, SEC-027
func TestMarkInherited(t *testing.T) {
	tests := []struct {
		name string
		mode string
		want string
	}{
		{name: "without_the_mark_the_file_is_inherited", mode: "unmarked", want: "open"},
		{name: "marked_from_the_list_of_the_system", mode: "marked", want: "closed"},
		{name: "marked_by_number", mode: "scanned", want: "closed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatalf("create a pipe: got error %v, want none", err)
			}
			defer func() { _ = reader.Close() }()
			defer func() { _ = writer.Close() }()

			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			helper := exec.CommandContext(ctx, os.Args[0]) //nolint:gosec // The program is the test binary itself.
			helper.Env = []string{inheritedHelper + "=" + tt.mode}
			// The helper receives the pipe as its descriptor 3, without the
			// close-on-exec mark, as a terminal or a CI system leaves a file.
			helper.ExtraFiles = []*os.File{writer}
			output, err := helper.Output()
			if err != nil {
				t.Fatalf("run the helper: got error %v, want none", err)
			}
			if got := strings.TrimSpace(string(output)); got != tt.want {
				t.Errorf("descriptor 3 in a program that the helper started: got %q, want %q", got, tt.want)
			}
		})
	}
}

// The mark leaves the standard streams as they are, and the limit of the
// scan is a number that the scan can reach.
//
// Spec: SEC-011
func TestScanLimit(t *testing.T) {
	if got := scanLimit(); got < firstInherited || got > maxScanned {
		t.Errorf("scanLimit: got %d, want a number from %d to %d", got, firstInherited, maxScanned)
	}
}
