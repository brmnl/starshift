package script

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/script/scripttest"
)

// testScript returns a script for a test of the runner: the prelude and a
// function main with the given body.
func testScript(body string) Script {
	return Script{name: "test", text: prelude + "\nmain() {\n" + body + "\n}\n" + epilogue}
}

// Spec: HST-036, SEC-015
func TestShell(t *testing.T) {
	want := []string{"bash", "--noprofile", "--norc", "-s"}
	if got := Shell(); !slices.Equal(got, want) {
		t.Errorf("Shell: got %q, want %q", got, want)
	}
}

// The environment of a script holds the search path and the locale, and
// nothing of the environment of the caller. The shell reads no start-up
// file.
//
// Spec: HST-036
func TestLocalRunner_Environment(t *testing.T) {
	scripttest.Require(t)
	startup := t.TempDir() + "/startup"
	if err := os.WriteFile(startup, []byte("echo start-up file was read\n"), 0o600); err != nil {
		t.Fatalf("write the start-up file: got %v, want no error", err)
	}
	t.Setenv("BASH_ENV", startup)
	t.Setenv("ENV", startup)
	t.Setenv("STARSHIFT_CANARY", "canary")

	path := os.Getenv("PATH")
	out, err := LocalRunner{Path: path}.Run(t.Context(), testScript("\tpwd\n\tenv\n\texit 0"), nil)
	if err != nil || out.Status != 0 {
		t.Fatalf("got status %d and %v, want status 0 and no error", out.Status, err)
	}
	lines := strings.Split(strings.TrimSuffix(string(out.Stdout), "\n"), "\n")
	if lines[0] != "/" {
		t.Errorf("working directory: got %q, want %q", lines[0], "/")
	}
	// The shell itself adds the last four.
	allowed := map[string]bool{"PATH": true, "LC_ALL": true, "PWD": true, "OLDPWD": true, "SHLVL": true, "_": true}
	found := map[string]string{}
	for _, line := range lines[1:] {
		name, value, _ := strings.Cut(line, "=")
		found[name] = value
		if !allowed[name] {
			t.Errorf("got the variable %q in the environment, want only the search path and the locale", name)
		}
	}
	if found["PATH"] != path || found["LC_ALL"] != "C" {
		t.Errorf("got PATH %q and LC_ALL %q, want %q and %q", found["PATH"], found["LC_ALL"], path, "C")
	}
}

func TestLocalRunner_Run(t *testing.T) {
	scripttest.Require(t)
	runner := LocalRunner{Path: os.Getenv("PATH")}

	t.Run("exit_status_is_no_error", func(t *testing.T) {
		out, err := runner.Run(t.Context(), testScript("\techo out\n\techo diagnostics >&2\n\texit 3"), nil)
		if err != nil || out.Status != 3 || string(out.Stdout) != "out\n" || string(out.Stderr) != "diagnostics\n" {
			t.Errorf("got status %d, %q, %q and %v, want status 3, both outputs and no error", out.Status, out.Stdout, out.Stderr, err)
		}
	})
	t.Run("signal_is_an_error", func(t *testing.T) {
		out, err := runner.Run(t.Context(), testScript("\tkill -KILL $$"), nil)
		if err == nil {
			t.Errorf("got status %d and no error, want an error for a shell that a signal ended", out.Status)
		}
	})
	t.Run("output_is_bounded", func(t *testing.T) {
		out, err := runner.Run(t.Context(), testScript("\thead -c 200000 /dev/zero\n\texit 0"), nil)
		if err != nil || len(out.Stdout) != maxOutput {
			t.Errorf("got %d bytes and %v, want %d bytes and no error", len(out.Stdout), err, maxOutput)
		}
	})
	t.Run("values_follow_the_text", func(t *testing.T) {
		out, err := runner.Run(t.Context(), testScript("\tlocal value\n\tread_value value\n\tprintf '%s' \"$value\"\n\texit 0"), []byte("the value\x00"))
		if err != nil || string(out.Stdout) != "the value" {
			t.Errorf("got %q and %v, want the value and no error", out.Stdout, err)
		}
	})
	t.Run("shell_not_found", func(t *testing.T) {
		for _, path := range []string{t.TempDir(), "relative/bin:.", ":"} {
			_, err := LocalRunner{Path: path}.Run(t.Context(), testScript("\texit 0"), nil)
			if !errors.Is(err, exec.ErrNotFound) {
				t.Errorf("search path %q: got %v, want the error of a program that is not found", path, err)
			}
		}
	})
}

// Spec: HST-038
func TestDeadline(t *testing.T) {
	if Deadline != 30*time.Second {
		t.Errorf("Deadline: got %s, want 30s", Deadline)
	}

	// The script waits for the step lock, and the deadline of the caller
	// passes first.
	f := prepared(t)
	f.hold(f.lock.StepFile, syscall.LOCK_EX)
	before := f.snapshot()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := f.dir.WriteFile(ctx, f.namespace.ServicesDir()+"/web.json", []byte("new"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("WriteFile: got %v, want the error of the passed deadline", err)
	}
	if !strings.Contains(err.Error(), writeScript().Name()) {
		t.Errorf("WriteFile: got %q, want the script named", err)
	}
	if waited := time.Since(start); waited > 4*time.Second {
		t.Errorf("waited %s, want the script ended at its deadline of 300ms", waited)
	}
	f.unchanged(before)
}

// toolDir returns a directory that holds links to the named programs of
// this machine and nothing else, for use as a search path.
func toolDir(t *testing.T, tools ...string) string {
	t.Helper()
	directory := t.TempDir()
	for _, tool := range tools {
		found, err := exec.LookPath(tool)
		if err != nil {
			t.Fatalf("find %s: got %v, want no error", tool, err)
		}
		if err := os.Symlink(found, directory+"/"+tool); err != nil {
			t.Fatalf("link %s: got %v, want no error", tool, err)
		}
	}
	return directory
}

// The scripts run with Bash, flock and seven core file utilities on the
// search path, and with nothing else.
//
// Spec: HST-037
func TestScripts_NeedOnlyTheStatedUtilities(t *testing.T) {
	f := prepared(t)
	f.dir.Runner = LocalRunner{Path: toolDir(t, "bash", "flock", "head", "wc", "chmod", "sync", "mv", "rm", "mkdir")}
	path := f.namespace.ReleasesDir() + "/1-20261229-143015-3f9a1c2b.json"

	steps := []struct {
		name string
		run  func() error
	}{
		{name: "make_dir", run: func() error { return f.dir.MakeDir(t.Context(), f.namespace.ReleasesDir()) }},
		{name: "write", run: func() error { return f.dir.WriteFile(t.Context(), path, []byte("{}")) }},
		{name: "replace", run: func() error { return f.dir.WriteFile(t.Context(), path, []byte("{\"format\": 1}")) }},
		{name: "remove", run: func() error { return f.dir.RemoveFile(t.Context(), path) }},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			if err := step.run(); err != nil {
				t.Errorf("got %v, want no error", err)
			}
		})
	}
	t.Run("lost_lock", func(t *testing.T) {
		f.release()
		var lost *LockLostError
		if err := f.dir.WriteFile(t.Context(), path, []byte("{}")); !errors.As(err, &lost) {
			t.Errorf("got %v, want a LockLostError", err)
		}
	})
}

// The texts use no feature of Bash that came after version 4.0. Of flock
// they use the options -s, -x, -n, -w with whole seconds and -E, and none
// that came later. Of date they use the option -u and a format, and of
// head and tail the option -c. The list holds the features that a script
// of this kind could come to use; it is a guard, no proof.
//
// Spec: HST-037
func TestScripts_UseNothingNewer(t *testing.T) {
	newer := []struct {
		feature string
		pattern string
		// example is a line that uses the feature.
		example string
	}{
		{"descriptor in a variable (Bash 4.1)", `\{[A-Za-z_][A-Za-z0-9_]*\}[<>]`, `exec {fd}<"$step"`},
		{"read -N (Bash 4.1)", `\bread\b[^\n]*\s-[A-Za-z]*N`, `read -r -N 5 value`},
		{"test -v (Bash 4.2)", `\[\[?[^\n\]]*\s-v\s`, `if [[ -v value ]]; then`},
		{"declare -g or -n (Bash 4.2, 4.3)", `\b(declare|local|typeset)\s+-[A-Za-z]*[gn]`, `local -n target=$1`},
		{"printf with a time format (Bash 4.2)", `printf[^\n]*%\(`, `printf '%(%s)T' -1`},
		{"negative length of a substring (Bash 4.2)", `\$\{[^}\n]*:[^}\n]*:\s*-`, `echo "${value:0:-1}"`},
		{"negative index (Bash 4.3)", `\$\{[^}\n]*\[-[0-9]`, `echo "${list[-1]}"`},
		{"shell option of a later version", `\bshopt\b[^\n]*(lastpipe|globasciiranges|inherit_errexit|localvar)`, `shopt -s lastpipe`},
		{"wait -n, -f or -p (Bash 4.3 and later)", `\bwait\s+-[A-Za-z]*[nfp]`, `wait -n`},
		{"local - (Bash 4.4)", `\blocal\s+-\s`, "local - \n"},
		{"parameter transformation (Bash 4.4)", `\$\{[^}\n]*@[A-Za-z]\}`, `echo "${value@Q}"`},
		{"mapfile with a delimiter (Bash 4.4)", `\b(mapfile|readarray)\b[^\n]*\s-[A-Za-z]*d`, `mapfile -d '' list`},
		{"variable of Bash 5", `EPOCHSECONDS|EPOCHREALTIME|SRANDOM|BASH_ARGV0|BASH_MONOSECONDS|BASH_TRAPSIG`, `now=$EPOCHSECONDS`},
		{"command substitution in the same shell (Bash 5.3)", `\$\{[ |]`, `value=${ printf x; }`},
		{"loadable built-in, which not every installation has", `\benable\s+-f\b`, `enable -f sleep sleep`},
		{"read -E (Bash 5.3)", `\bread\b[^\n]*\s-[A-Za-z]*E`, `read -E -r line`},
		{"trap -P (Bash 5.3)", `\btrap\s+-[A-Za-z]*P`, `trap -P EXIT`},
		{"whole array, unset under -u before Bash 4.4 if empty", `\$\{[A-Za-z_][A-Za-z0-9_]*\[[@*]\]\}`, `rm -- "${list[@]}"`},
		{"long option of flock (util-linux 2.24 and later)", `flock[^\n]*--(fcntl|verbose|no-fork)`, `flock --verbose -s 8`},
		{"fractional timeout of flock (not in every util-linux)", `flock[^\n]*-w\s*[0-9]*\.`, `flock -s -w 0.5 8`},
		{"here-document or here-string, which a shell may keep in a temporary file", `<<`, `read -r line <<<"$value"`},
		{"option of date other than -u", `\bdate\b[^\n]*\s--?[A-Za-tv-z]`, `stamp=$(date -u --iso-8601=seconds)`},
		{"fraction of a second from date, which not every date has", `\bdate\b[^\n]*%[0-9]*N`, `stamp=$(date -u +%s.%N)`},
		{"option of tail other than -c", `\btail\b[^\n]*\s--?[A-Zabd-z]`, `last=$(tail -n 1 <"$log")`},
		{"option of head other than -c", `\bhead\b[^\n]*\s--?[A-Zabd-z]`, `head --bytes=-1 <"$log"`},
	}
	for _, n := range newer {
		if !regexp.MustCompile(n.pattern).MatchString(n.example) {
			t.Errorf("%s: the pattern does not find %q, want it found", n.feature, n.example)
		}
	}
	for _, s := range Scripts() {
		t.Run(s.Name(), func(t *testing.T) {
			for _, n := range newer {
				if found := regexp.MustCompile(n.pattern).FindString(s.Text()); found != "" {
					t.Errorf("got %q in the text, want no use of: %s", found, n.feature)
				}
			}
		})
	}
}
