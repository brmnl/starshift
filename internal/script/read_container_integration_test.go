//go:build integration

package script

import (
	"context"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The script that reads a file starts wc, sha256sum, tail and head, and
// it opens the file of a descriptor once more through /dev/fd. The test
// of this file runs it on the distributions of Tier 1 (DST-019), in the
// containers of the tests of the setup script: with GNU coreutils on
// Debian 13 and Ubuntu 24.04, and with the core utilities that Ubuntu
// 26.04 ships in their place (docs/design/assumptions.md, F-757, F-913
// and F-914).

// readTestRoot is the state directory of the test in a container.
const readTestRoot = setupTestDir + "/state"

// containerRunner runs a fixed script in a container, as root, with the
// shell of Shell and the script on its standard input.
type containerRunner struct {
	c *setupContainer
	// env holds variables of the form NAME=value for the shell.
	env []string
}

func (r containerRunner) Run(ctx context.Context, s Script, values []byte) (Output, error) {
	input, err := io.ReadAll(s.Input(values))
	if err != nil {
		return Output{}, err
	}
	shell := Shell()
	out := r.c.exec(ctx, execOptions{stdin: input, env: r.env}, shell[0], shell[1:]...)
	if len(out.stdout) >= maxOutput {
		r.c.t.Errorf("output of %s: got %d bytes, want fewer than the %d bytes that a runner keeps", s.name, len(out.stdout), maxOutput)
	}
	return Output{Status: out.status, Stdout: []byte(out.stdout), Stderr: []byte(out.stderr)}, nil
}

// Case HST-037-6, for the script that reads a file: on every
// distribution of Tier 1 it gives the same results, byte for byte.
//
// Spec: HST-037, STA-001
func TestReadIntegration_TierOne(t *testing.T) {
	ctx := setupWithin(t, 20*time.Minute)
	for _, image := range tierOneImages(t) {
		t.Run(image.name, func(t *testing.T) {
			t.Parallel()
			c := startSetupContainer(ctx, t, image)
			for _, utility := range []string{"bash", "wc", "sha256sum", "tail", "head"} {
				t.Logf("%s: %s", utility, firstLineOf(c.run(ctx, utility, "--version")))
			}
			runner := containerRunner{c: c}
			reader := Reader{Runner: runner, Root: readTestRoot}

			contents := map[string]string{
				"empty":     "",
				"small":     "{\"format\": 1}\n",
				"one-piece": allBytes(MaxRead),
				"more":      allBytes(MaxRead + 1),
				"three":     allBytes(2*MaxRead + 1000),
				"lines":     "starshift end\n\n\n",
			}
			for name, content := range contents {
				c.write(ctx, readTestRoot+"/records/"+name, "0660", content)
			}
			c.run(ctx, "ln", "-s", "small", readTestRoot+"/records/link")
			c.run(ctx, "truncate", "-s", strconv.Itoa(MaxFile), readTestRoot+"/records/bound")
			c.run(ctx, "truncate", "-s", strconv.Itoa(MaxFile+1), readTestRoot+"/records/above")
			c.run(ctx, "truncate", "-s", strconv.Itoa(64<<30), readTestRoot+"/records/far")

			for name, content := range contents {
				got, err := reader.ReadFile(ctx, "records/"+name)
				if err != nil || string(got) != content {
					t.Errorf("ReadFile of %s: got %d bytes and %v, want its %d bytes and no error", name, len(got), err, len(content))
				}
			}

			// Single runs: the output is exactly what the result line,
			// the piece and the last line give, for every offset.
			zeros := strings.Repeat("\x00", MaxFile)
			pieces := []struct {
				name   string
				offset int
				length int
				want   string
			}{
				{name: "three", offset: 0, length: MaxRead, want: pieceOutput(len(contents["three"]), digestOfContent(contents["three"]), contents["three"][:MaxRead])},
				{name: "three", offset: 777, length: 1000, want: pieceOutput(len(contents["three"]), digestOfContent(contents["three"]), contents["three"][777:1777])},
				{name: "three", offset: 2 * MaxRead, length: MaxRead, want: pieceOutput(len(contents["three"]), digestOfContent(contents["three"]), contents["three"][2*MaxRead:])},
				{name: "three", offset: 2*MaxRead + 1000, length: MaxRead, want: pieceOutput(len(contents["three"]), digestOfContent(contents["three"]), "")},
				{name: "three", offset: 99999999, length: 1, want: pieceOutput(len(contents["three"]), digestOfContent(contents["three"]), "")},
				{name: "empty", offset: 0, length: MaxRead, want: wholeOutput("")},
				{name: "lines", offset: 0, length: MaxRead, want: wholeOutput(contents["lines"])},
				{name: "bound", offset: 0, length: MaxRead, want: pieceOutput(MaxFile, digestOfContent(zeros), zeros[:MaxRead])},
				{name: "bound", offset: MaxFile - 100, length: MaxRead, want: pieceOutput(MaxFile, digestOfContent(zeros), zeros[:100])},
			}
			for _, tt := range pieces {
				out := runRead(ctx, t, runner, "records/"+tt.name, strconv.Itoa(tt.offset), strconv.Itoa(tt.length))
				if out.Status != 0 || string(out.Stdout) != tt.want {
					t.Errorf("piece of %s at %d: got the status %d and %d bytes %.100q (%q), want 0 and %d bytes %.100q", tt.name, tt.offset, out.Status, len(out.Stdout), out.Stdout, out.Stderr, len(tt.want), tt.want)
				}
			}

			// The other answers of the script.
			answers := []struct {
				name   string
				path   string
				offset string
				length string
				status int
				want   string
			}{
				{name: "above_the_bound", path: "records/above", offset: "0", length: "61440", status: statusTooLarge, want: "starshift too-large\n"},
				{name: "missing_file", path: "records/missing", offset: "0", length: "61440", status: statusMissing, want: "starshift missing\n"},
				{name: "missing_directory", path: "other/small", offset: "0", length: "61440", status: statusMissing, want: "starshift missing\n"},
				{name: "symbolic_link", path: "records/link", offset: "0", length: "61440", status: statusRefused, want: "starshift refused file\n"},
				{name: "directory", path: "records", offset: "0", length: "61440", status: statusRefused, want: "starshift refused file\n"},
				{name: "path_that_leaves", path: "../state/records/small", offset: "0", length: "61440", status: statusRefused, want: "starshift refused path\n"},
				{name: "length_above_a_piece", path: "records/small", offset: "0", length: "61441", status: statusMalformed, want: "starshift malformed\n"},
				{name: "offset_that_is_an_expression", path: "records/small", offset: "a[$(touch /marker)]", length: "61440", status: statusMalformed, want: "starshift malformed\n"},
			}
			for _, tt := range answers {
				out := runRead(ctx, t, runner, tt.path, tt.offset, tt.length)
				if out.Status != tt.status || string(out.Stdout) != tt.want {
					t.Errorf("%s: got the status %d and %.100q (%q), want %d and %q", tt.name, out.Status, out.Stdout, out.Stderr, tt.status, tt.want)
				}
			}
			if c.exists(ctx, "/marker") {
				t.Errorf("got the file /marker, want no value evaluated")
			}

			// A file far above the bound is refused by its size: nothing of
			// it is read, which would take longer than this run may.
			brief, cancel := context.WithTimeout(ctx, 10*time.Second)
			out := runRead(brief, t, runner, "records/far", "0", strconv.Itoa(MaxRead))
			cancel()
			if out.Status != statusTooLarge || string(out.Stdout) != "starshift too-large\n" {
				t.Errorf("file of 64 GiB: got the status %d and %.100q (%q), want %d and the line too-large", out.Status, out.Stdout, out.Stderr, statusTooLarge)
			}

			// F-913: the size, the digest and the piece of one run belong
			// to the file that the script opened, also when the file is
			// replaced by a rename before each of the three is read. The
			// stand-in of a utility replaces the file and runs the real
			// program.
			former, next := contents["more"], "the file that replaced it"
			for _, utility := range []string{"wc", "sha256sum", "tail"} {
				found := strings.TrimSpace(c.sh(ctx, `command -v -- "$1"`, utility))
				directory := setupTestDir + "/replacing-" + utility
				c.write(ctx, directory+"/"+utility, "0755", "#!/bin/sh\nif [ -e next ]; then mv -f -- next replaced || exit 1; fi\nexec "+found+" \"$@\"\n")
				c.write(ctx, readTestRoot+"/replaced", "0660", former)
				c.write(ctx, readTestRoot+"/next", "0660", next)
				replacing := containerRunner{c: c, env: []string{"PATH=" + directory + ":" + DefaultPath}}
				out := runRead(ctx, t, replacing, "replaced", "0", strconv.Itoa(MaxRead))
				if want := pieceOutput(len(former), digestOfContent(former), former[:MaxRead]); out.Status != 0 || string(out.Stdout) != want {
					t.Errorf("run during which %s found the file replaced: got the status %d and %d bytes %.100q (%q), want the size, the digest and the first piece of the former file", utility, out.Status, len(out.Stdout), out.Stdout, out.Stderr)
				}
				if now := c.read(ctx, readTestRoot+"/replaced"); now != next {
					t.Errorf("file after the run with the stand-in of %s: got %d bytes, want the file that replaced it", utility, len(now))
				}
			}
		})
	}
}

// runRead runs the script that reads a file once in a container, with an
// offset and a length as they are.
func runRead(ctx context.Context, t *testing.T, runner Runner, path, offset, length string) Output {
	t.Helper()
	values, err := frame(readTestRoot, path, offset, length)
	if err != nil {
		t.Fatalf("frame the values: got %v, want no error", err)
	}
	out, err := runner.Run(ctx, StateRead(), values)
	if err != nil {
		t.Fatalf("run the script: got %v, want a script that runs to its end", err)
	}
	return out
}

// firstLineOf returns the first line of a text.
func firstLineOf(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}
