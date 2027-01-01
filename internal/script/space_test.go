package script

import (
	"context"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/brmnl/starshift/internal/script/scripttest"
)

// The script states the space that is free on the file system that holds
// a path, as df states it for an account that is not root. It starts df
// and no other program.
//
// Spec: HST-037, HST-044
func TestReadSpace(t *testing.T) {
	scripttest.Require(t)
	local := LocalRunner{Path: os.Getenv("PATH")}
	dir := t.TempDir()

	t.Run("a_directory_of_this_machine", func(t *testing.T) {
		var held syscall.Statfs_t
		if err := syscall.Statfs(dir, &held); err != nil {
			t.Skipf("the file system of the test cannot be read: %v", err)
		}
		free, err := ReadSpace(t.Context(), local, dir)
		if err != nil {
			t.Fatalf("ReadSpace: got %v, want the free space", err)
		}
		// Other programs write while the test runs, so the two readings
		// differ by what they wrote: at most a gibibyte is allowed here.
		// The block size is an int64 on Linux and a uint32 on macOS.
		blockSize := int64(held.Bsize)               //nolint:unconvert // the conversion is needed on macOS
		want := int64(held.Bavail) * blockSize >> 10 //nolint:gosec // the number of free blocks of a file system fits
		if difference := free - want; difference < -(1<<20) || difference > 1<<20 {
			t.Errorf("ReadSpace: got %d KiB, want about the %d KiB that the kernel states", free, want)
		}
	})
	t.Run("only_the_shell_and_df", func(t *testing.T) {
		if free, err := ReadSpace(t.Context(), LocalRunner{Path: toolDir(t, "bash", "df")}, dir); err != nil || free < 0 {
			t.Errorf("ReadSpace with the shell and df alone: got %d and %v, want the free space", free, err)
		}
	})
	t.Run("a_path_that_does_not_exist", func(t *testing.T) {
		_, err := ReadSpace(t.Context(), local, dir+"/absent")
		var failed *FailedError
		if !errors.As(err, &failed) || failed.Stage != StageSpace {
			t.Errorf("ReadSpace: got %v, want a failure of the stage %s", err, StageSpace)
		}
	})
	t.Run("a_path_that_begins_with_a_hyphen_is_no_option", func(t *testing.T) {
		// A relative path is refused before df is started.
		for _, path := range []string{"--help", "relative", "-k"} {
			_, err := ReadSpace(t.Context(), local, path)
			var failed *FailedError
			if !errors.As(err, &failed) || failed.Stage != StageValues {
				t.Errorf("ReadSpace(%q): got %v, want a failure of the stage %s", path, err, StageValues)
			}
		}
		var value *ValueError
		if _, err := ReadSpace(t.Context(), local, ""); !errors.As(err, &value) {
			t.Errorf("ReadSpace without a path: got %v, want a *ValueError", err)
		}
		if _, err := ReadSpace(t.Context(), local, "/a\x00b"); !errors.As(err, &value) {
			t.Errorf("ReadSpace of a path with a NUL byte: got %v, want a *ValueError", err)
		}
	})
	t.Run("the_answers_of_df", func(t *testing.T) {
		tests := []struct {
			name string
			text string
			want int64
			fail bool
		}{
			{name: "a_number_with_blanks_before_it", text: "#!/bin/sh\nprintf 'Avail\\n 4096\\n'\n", want: 4096},
			{name: "a_heading_with_blanks_before_it", text: "#!/bin/sh\nprintf '    Avail\\n123456789\\n'\n", want: 123456789},
			{name: "a_full_file_system", text: "#!/bin/sh\nprintf 'Avail\\n    0\\n'\n", want: 0},
			{name: "df_fails", text: "#!/bin/sh\necho 'df: no such file' >&2\nexit 1\n", fail: true},
			{name: "the_whole_table", text: "#!/bin/sh\nprintf 'Filesystem 1K-blocks Used Available Use%% Mounted on\\noverlay 100 50 50 50%% /\\n'\n", fail: true},
			{name: "another_heading", text: "#!/bin/sh\nprintf 'Free\\n 4096\\n'\n", fail: true},
			{name: "two_file_systems", text: "#!/bin/sh\nprintf 'Avail\\n 4096\\n 4096\\n'\n", fail: true},
			{name: "a_number_with_a_unit", text: "#!/bin/sh\nprintf 'Avail\\n 4.0M\\n'\n", fail: true},
			{name: "a_negative_number", text: "#!/bin/sh\nprintf 'Avail\\n -1\\n'\n", fail: true},
			{name: "a_number_with_a_leading_zero", text: "#!/bin/sh\nprintf 'Avail\\n 04096\\n'\n", fail: true},
			{name: "a_number_of_sixteen_digits", text: "#!/bin/sh\nprintf 'Avail\\n 1234567890123456\\n'\n", fail: true},
			{name: "the_heading_alone", text: "#!/bin/sh\nprintf 'Avail\\n'\n", fail: true},
			{name: "nothing", text: "#!/bin/sh\n", fail: true},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				free, err := ReadSpace(t.Context(), LocalRunner{Path: searchPath(standIn(t, "df", tt.text))}, dir)
				var failed *FailedError
				switch {
				case tt.fail && (!errors.As(err, &failed) || failed.Stage != StageSpace):
					t.Errorf("ReadSpace: got %d and %v, want a failure of the stage %s", free, err, StageSpace)
				case !tt.fail && (err != nil || free != tt.want):
					t.Errorf("ReadSpace: got %d and %v, want %d", free, err, tt.want)
				}
			})
		}
	})
}

// Spec: HST-036
func TestReadSpace_Answers(t *testing.T) {
	tests := []struct {
		name   string
		status int
		stdout string
		want   string
		free   int64
	}{
		{name: "space", status: 0, stdout: "starshift space 2097152\n", free: 2097152},
		{name: "no_space", status: 0, stdout: "starshift space 0\n"},
		{name: "failed", status: 84, stdout: "starshift failed space\n", want: "failed space"},
		{name: "malformed", status: 83, stdout: "starshift malformed\n", want: "failed values"},
		{name: "a_number_that_is_none", status: 0, stdout: "starshift space much\n", want: "failed shell"},
		{name: "a_number_with_a_leading_zero", status: 0, stdout: "starshift space 0123\n", want: "failed shell"},
		{name: "a_second_word", status: 0, stdout: "starshift space 1 2\n", want: "failed shell"},
		{name: "a_second_line", status: 0, stdout: "starshift space 1\nmore\n", want: "failed shell"},
		{name: "another_status", status: 1, stdout: "starshift space 1\n", want: "failed shell"},
		{name: "output_of_a_start_up_file", status: 0, stdout: "welcome\nstarshift space 1\n", want: "failed shell"},
		{name: "no_output", status: 0, stdout: "", want: "failed shell"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			free, err := ReadSpace(t.Context(), answered{out: Output{Status: tt.status, Stdout: []byte(tt.stdout)}}, "/var/lib/docker")
			if got := describe(err); (err == nil && tt.want != "") || (err != nil && got != tt.want) || free != tt.free {
				t.Errorf("ReadSpace: got %d and %q, want %d and %q", free, got, tt.free, tt.want)
			}
		})
	}
	if _, err := ReadSpace(t.Context(), probeRunner{err: context.DeadlineExceeded}, "/var/lib/docker"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("ReadSpace of a script that did not end: got %v, want the error of the runner", err)
	}
	if ServerSpace().Name() != "server-space" || !slices.Contains(Scripts(), ServerSpace()) {
		t.Errorf("Scripts: got no script server-space, want one")
	}
}

// The fixed scripts start stat and df in the forms that HST-037 names and
// in no other: stat with the format of the owner, the group and the mode,
// with and without the option that follows a link, and df with the unit
// of 1024 bytes and the one column of the free space. The setup script is
// the one exception: it runs as root on a distribution of Tier 1 and
// states its own uses (docs/design/assumptions.md, F-757).
//
// Spec: HST-037
func TestScripts_StatAndDf(t *testing.T) {
	const (
		statForm   = `stat -c '%u %g %a %U %G' -- "$1"`
		followForm = `stat -L -c '%u %g %a %U %G' -- "$1"`
		dfForm     = `df -k --output=avail -- "$1"`
	)
	allowed := map[string][]string{
		ServerFacts().Name():  {followForm, statForm},
		ServerSurvey().Name(): {followForm, statForm, dfForm},
		ServerSpace().Name():  {dfForm},
		SetupScript(AllSetupSteps()).Name(): {
			`stat -L -c %G -- /var/run/docker.sock`,
			`stat -f -c %T -- "$holder"`,
			`stat -c '%U %G %a' -- "$directory"`,
		},
	}
	// A use is the name of the utility as a command, up to the end of its
	// words: after the opening of a command substitution, or at the start
	// of a line.
	use := regexp.MustCompile(`(?m)(?:\$\(|^\s*)((?:stat|df) [^\n)|;&]*[^\n)|;& ])`)
	for _, s := range Scripts() {
		t.Run(s.Name(), func(t *testing.T) {
			var found []string
			for line := range strings.SplitSeq(s.Text(), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "#") {
					continue
				}
				for _, match := range use.FindAllStringSubmatch(line, -1) {
					found = append(found, strings.TrimSuffix(match[1], " 2>/dev/null"))
				}
			}
			want := allowed[s.Name()]
			for _, form := range found {
				if !slices.Contains(want, form) {
					t.Errorf("got the use %q, want only the forms %q", form, want)
				}
			}
			for _, form := range want {
				if !slices.Contains(found, form) {
					t.Errorf("got no use %q, want it in the text", form)
				}
			}
		})
	}
	// The guard finds a use in another form.
	for _, line := range []string{`	line=$(stat --format=%a -- "$1")`, `	df -h -- "$1"`, `	stat -c %y -- "$1" >/dev/null`} {
		if !use.MatchString(line) {
			t.Errorf("the pattern does not find the use in %q, want it found", line)
		}
	}
}
