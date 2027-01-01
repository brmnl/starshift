package output

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// streams is a Detector for tests: it states which streams are terminals.
type streams map[Stream]bool

func (s streams) IsTerminal(stream Stream) bool {
	return s[stream]
}

// terminalCases returns every combination of the three standard streams
// being terminals or not.
func terminalCases() []struct {
	name string
	t    Terminals
} {
	return []struct {
		name string
		t    Terminals
	}{
		{name: "no_terminal", t: Terminals{}},
		{name: "stdin", t: Terminals{Stdin: true}},
		{name: "stdout", t: Terminals{Stdout: true}},
		{name: "stderr", t: Terminals{Stderr: true}},
		{name: "stdin_and_stdout", t: Terminals{Stdin: true, Stdout: true}},
		{name: "stdin_and_stderr", t: Terminals{Stdin: true, Stderr: true}},
		{name: "stdout_and_stderr", t: Terminals{Stdout: true, Stderr: true}},
		{name: "all_terminals", t: Terminals{Stdin: true, Stdout: true, Stderr: true}},
	}
}

// Spec: CLI-013
func TestDetect(t *testing.T) {
	for _, tt := range terminalCases() {
		t.Run(tt.name, func(t *testing.T) {
			detector := streams{Stdin: tt.t.Stdin, Stdout: tt.t.Stdout, Stderr: tt.t.Stderr}
			if got := Detect(detector); got != tt.t {
				t.Errorf("Detect(%v): got %+v, want %+v", detector, got, tt.t)
			}
		})
	}
}

// Spec: CLI-013
func TestTerminals_Interactive(t *testing.T) {
	tests := []struct {
		name string
		t    Terminals
		want bool
	}{
		{name: "no_terminal", t: Terminals{}, want: false},
		{name: "stdin", t: Terminals{Stdin: true}, want: false},
		{name: "stdout", t: Terminals{Stdout: true}, want: false},
		{name: "stderr", t: Terminals{Stderr: true}, want: false},
		{name: "stdin_and_stdout", t: Terminals{Stdin: true, Stdout: true}, want: false},
		{name: "stdin_and_stderr", t: Terminals{Stdin: true, Stderr: true}, want: true},
		{name: "stdout_and_stderr", t: Terminals{Stdout: true, Stderr: true}, want: false},
		{name: "all_terminals", t: Terminals{Stdin: true, Stdout: true, Stderr: true}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.t.Interactive(); got != tt.want {
				t.Errorf("%+v.Interactive(): got %t, want %t", tt.t, got, tt.want)
			}
		})
	}
}

// Spec: CLI-013
func TestFiles_IsTerminal(t *testing.T) {
	regular, err := os.Create(filepath.Join(t.TempDir(), "stream"))
	if err != nil {
		t.Fatalf("create a regular file: got error %v, want none", err)
	}
	pipeReader, pipeWriter, err := os.Pipe()
	if err != nil {
		t.Fatalf("create a pipe: got error %v, want none", err)
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: got error %v, want none", os.DevNull, err)
	}
	t.Cleanup(func() {
		for _, file := range []*os.File{regular, pipeReader, pipeWriter, null} {
			if err := file.Close(); err != nil {
				t.Errorf("close %s: got error %v, want none", file.Name(), err)
			}
		}
	})

	tests := []struct {
		name string
		file *os.File
	}{
		{name: "no_file", file: nil},
		{name: "regular_file", file: regular},
		{name: "read_end_of_a_pipe", file: pipeReader},
		{name: "write_end_of_a_pipe", file: pipeWriter},
		{name: "null_device", file: null},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := Files{Stdin: tt.file, Stdout: tt.file, Stderr: tt.file}
			for _, stream := range []Stream{Stdin, Stdout, Stderr} {
				if got := files.IsTerminal(stream); got {
					t.Errorf("IsTerminal(%s): got %t, want false", stream, got)
				}
			}
		})
	}

	t.Run("stream_that_is_not_a_standard_stream", func(t *testing.T) {
		files := Files{Stdin: regular, Stdout: regular, Stderr: regular}
		if got := files.IsTerminal(Stream(7)); got {
			t.Errorf("IsTerminal(Stream(7)): got %t, want false", got)
		}
	})
}

// Spec: CLI-013
func TestFiles_IsTerminal_PseudoTerminal(t *testing.T) {
	// The device that opens a new pseudo-terminal. Its file is a terminal
	// for the purposes of the detection.
	const device = "/dev/ptmx"
	if runtime.GOOS != "linux" {
		// On macOS the new device answers no question about its terminal
		// until its other side has been granted and unlocked, which the
		// test does not do.
		t.Skipf("the test opens %s, which is a terminal at once on Linux only", device)
	}
	terminal, err := os.OpenFile(device, os.O_RDWR, 0)
	if err != nil {
		t.Skipf("open %s: %v; the test needs a pseudo-terminal", device, err)
	}
	t.Cleanup(func() {
		if err := terminal.Close(); err != nil {
			t.Errorf("close %s: got error %v, want none", device, err)
		}
	})

	tests := []struct {
		name  string
		files Files
		want  Terminals
	}{
		{name: "stdin", files: Files{Stdin: terminal}, want: Terminals{Stdin: true}},
		{name: "stdout", files: Files{Stdout: terminal}, want: Terminals{Stdout: true}},
		{name: "stderr", files: Files{Stderr: terminal}, want: Terminals{Stderr: true}},
		{name: "all_streams", files: Files{Stdin: terminal, Stdout: terminal, Stderr: terminal}, want: Terminals{Stdin: true, Stdout: true, Stderr: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Detect(tt.files); got != tt.want {
				t.Errorf("Detect: got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestStream_String(t *testing.T) {
	tests := []struct {
		name   string
		stream Stream
		want   string
	}{
		{name: "stdin", stream: Stdin, want: "standard input"},
		{name: "stdout", stream: Stdout, want: "standard output"},
		{name: "stderr", stream: Stderr, want: "standard error"},
		{name: "undefined", stream: Stream(7), want: "no standard stream"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.stream.String(); got != tt.want {
				t.Errorf("Stream(%d).String(): got %q, want %q", int(tt.stream), got, tt.want)
			}
		})
	}
}
