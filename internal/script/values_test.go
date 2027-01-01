package script

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/script/scripttest"
)

// hostileValues are values that a shell would act on if a script used
// them outside a quoted expansion, and bytes that a careless transfer
// would change. None holds a NUL byte or a slash, and none starts with a
// dot.
func hostileValues() map[string]string {
	var low, high []byte
	for b := 1; b < 128; b++ {
		if b != '/' {
			low = append(low, byte(b))
		}
	}
	for b := 128; b < 256; b++ {
		high = append(high, byte(b))
	}
	return map[string]string{
		"option":               "-rf",
		"long_option":          "--help",
		"hyphen":               "-",
		"double_hyphen":        "--",
		"space":                "a b",
		"spaces_around":        "  a  ",
		"tab":                  "a\tb",
		"line_feed":            "a\nb",
		"line_feed_at_the_end": "a\n",
		"only_line_feeds":      "\n\n",
		"carriage_return":      "a\r\nb",
		"double_quote":         `a"b`,
		"single_quote":         "a'b",
		"both_quotes":          `'"'"`,
		"substitution":         "$(touch marker)",
		"backquotes":           "`touch marker`",
		"variable":             "$HOME ${PATH} $0 $1 $$",
		"arithmetic":           "$((1+1)) a[$(touch marker)]",
		"semicolon":            "a; touch marker",
		"ampersand":            "a && touch marker &",
		"pipe":                 "a | touch marker",
		"redirection":          "a > marker < marker",
		"glob":                 "* ? [a-z] {a,b} ~",
		"backslash":            `a\b\\c\`,
		"backslash_letters":    `\n\t\0\x41\101`,
		"format":               "%s %d %n %%",
		"comment":              "# a",
		"history":              "!! !$",
		"escape_sequence":      "a\x1b[31mb\x07",
		"low_bytes":            "\x01\x02\x03\x7f",
		"high_bytes":           "\xff\xfe\x80\xc0",
		"cut_character":        "caf\xc3",
		"every_low_byte":       string(low),
		"every_high_byte":      string(high),
		"long":                 strings.Repeat("a", 200),
		"here_document":        "<<EOF\ntouch marker\nEOF",
		"the_last_line":        "{ main; exit 70; }",
		"function":             "finish() { touch marker; }; finish",
	}
}

// echoScript reads a number and that many values, and writes each value
// followed by a NUL byte to standard output. It exists for the tests of
// the framing: what a script reads is what was sent.
func echoScript() Script {
	return Script{name: "test-echo", text: prelude + `
main() {
	local count value number=0
	read_value count
	while [[ $number -lt $count ]]; do
		number=$((number + 1))
		read_value value
		printf '%s\0' "$value"
	done
	exit 0
}
` + epilogue}
}

// echo sends values through the echo script and returns its output.
func echo(ctx context.Context, t *testing.T, values ...string) Output {
	t.Helper()
	framed, err := frame(append([]string{strconv.Itoa(len(values))}, values...)...)
	if err != nil {
		t.Fatalf("frame the values: got %v, want no error", err)
	}
	out, err := LocalRunner{Path: os.Getenv("PATH")}.Run(ctx, echoScript(), framed)
	if err != nil {
		t.Fatalf("run the echo script: got %v, want no error", err)
	}
	return out
}

// Spec: HST-036, SEC-015
func TestFraming_ValuesArriveUnchanged(t *testing.T) {
	scripttest.Require(t)
	hostile := hostileValues()
	hostile["slash"] = "/etc/passwd /../.. //"
	hostile["empty"] = ""

	for name, value := range hostile {
		t.Run(name, func(t *testing.T) {
			out := echo(t.Context(), t, value)
			if want := value + "\x00"; out.Status != 0 || string(out.Stdout) != want {
				t.Errorf("got status %d and %q, want status 0 and %q", out.Status, out.Stdout, want)
			}
		})
	}

	t.Run("all_in_one_run", func(t *testing.T) {
		var values []string
		var want strings.Builder
		for _, value := range hostile {
			values = append(values, value)
			want.WriteString(value + "\x00")
		}
		out := echo(t.Context(), t, values...)
		if out.Status != 0 || string(out.Stdout) != want.String() {
			t.Errorf("got status %d and %q, want status 0 and %q", out.Status, out.Stdout, want.String())
		}
	})
}

// Spec: HST-036, SEC-015, SEC-032
func FuzzFraming(f *testing.F) {
	scripttest.Require(f)
	for _, value := range hostileValues() {
		f.Add(value, "second")
	}
	f.Fuzz(func(t *testing.T, first, second string) {
		if strings.ContainsRune(first, 0) || strings.ContainsRune(second, 0) {
			if _, err := frame(first, second); err == nil {
				t.Fatalf("frame: got no error for a value with a NUL byte, want one")
			}
			return
		}
		out := echo(t.Context(), t, first, second)
		if want := first + "\x00" + second + "\x00"; out.Status != 0 || string(out.Stdout) != want {
			t.Fatalf("got status %d and %q, want status 0 and %q", out.Status, out.Stdout, want)
		}
	})
}

// noRunner fails the test when a script is started.
type noRunner struct {
	t *testing.T
}

func (r noRunner) Run(context.Context, Script, []byte) (Output, error) {
	r.t.Errorf("got a script started, want none")
	return Output{}, errors.New("no script may start")
}

// Spec: HST-036, SEC-015
func TestDirectory_RefusesValuesItCannotSend(t *testing.T) {
	lock := Lock{File: "locks/server.lock", StepFile: "locks/server.step.lock", HolderFile: "server.holder"}
	valid := Directory{Root: "/var/lib/starshift", Operation: operation, Locks: []Lock{lock}}
	tests := []struct {
		name   string
		change func(d *Directory) string
		want   string
	}{
		{name: "nul_in_the_path", change: func(*Directory) string { return "a\x00b" }, want: "value"},
		{name: "nul_in_the_root", change: func(d *Directory) string { d.Root = "/var\x00"; return "freeze" }, want: "value"},
		{
			name: "nul_in_a_lock_file",
			change: func(d *Directory) string {
				d.Locks = []Lock{{File: "a\x00", StepFile: "b", HolderFile: "c"}}
				return "freeze"
			},
			want: "value",
		},
		{name: "operation_empty", change: func(d *Directory) string { d.Operation = ""; return "freeze" }, want: "operation"},
		{name: "operation_short", change: func(d *Directory) string { d.Operation = operation[:31]; return "freeze" }, want: "operation"},
		{name: "operation_upper_case", change: func(d *Directory) string { d.Operation = strings.ToUpper(operation); return "freeze" }, want: "operation"},
		{name: "operation_with_line_feed", change: func(d *Directory) string { d.Operation = operation[:31] + "\n"; return "freeze" }, want: "operation"},
		{name: "no_lock", change: func(d *Directory) string { d.Locks = nil; return "freeze" }, want: "locks"},
		{name: "three_locks", change: func(d *Directory) string { d.Locks = []Lock{lock, lock, lock}; return "freeze" }, want: "locks"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := valid
			d.Runner = noRunner{t: t}
			path := tt.change(&d)
			calls := map[string]func() error{
				"WriteFile":  func() error { return d.WriteFile(t.Context(), path, []byte("content")) },
				"MakeDir":    func() error { return d.MakeDir(t.Context(), path) },
				"RemoveFile": func() error { return d.RemoveFile(t.Context(), path) },
			}
			for name, call := range calls {
				var refused *ValueError
				if err := call(); !errors.As(err, &refused) || refused.Name != tt.want {
					t.Errorf("%s: got %v, want a ValueError for %q", name, err, tt.want)
				}
			}
		})
	}
}

// A hostile value in place of a validated name reaches every utility as
// one argument: the file with exactly that name is written, replaced and
// deleted, and nothing else happens. A utility may refuse a name that is
// no valid text, as the sync of some systems does; the script then fails,
// and still nothing but that name was touched.
//
// Spec: SEC-015
func TestDirectory_HostileNames(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	services := f.namespace.ServicesDir()
	f.mkdir(services)
	before := f.snapshot()

	for name, value := range hostileValues() {
		t.Run(name, func(t *testing.T) {
			directory := services + "/" + value
			path := directory + "/" + value
			defer func() {
				if err := f.files.RemoveAll(directory); err != nil {
					t.Errorf("remove the directory: got %v, want no error", err)
				}
				f.unchanged(before)
			}()
			// done reports whether a step succeeded. Only a name that is
			// no valid text may make a utility fail.
			done := func(step string, err error) bool {
				t.Helper()
				var failed *FailedError
				switch {
				case err == nil:
					return true
				case !utf8.ValidString(value) && errors.As(err, &failed) && failed.Stage != StageShell:
					t.Logf("%s: a utility of this machine refused the name: %v", step, err)
					return false
				default:
					t.Errorf("%s: got %v, want no error", step, err)
					return false
				}
			}

			content := "content of " + value + "\n"
			written := done("MakeDir", f.dir.MakeDir(t.Context(), directory)) &&
				done("WriteFile", f.dir.WriteFile(t.Context(), path, []byte(content)))
			if written {
				if got, _ := f.read(path); got != content {
					t.Errorf("content: got %q, want %q", got, content)
				}
				written = done("second WriteFile", f.dir.WriteFile(t.Context(), path, []byte(value)))
			}

			// Nothing but the directory and the file exists, under their
			// names, whether the steps succeeded or a utility refused.
			after := f.snapshot()
			for found := range after {
				if _, existed := before[found]; !existed && found != directory && found != path {
					t.Errorf("got the entry %q, want only %q and %q", found, directory, path)
				}
			}
			if !written {
				return
			}
			if after[directory] != "directory" || after[path] != "file:"+value {
				t.Errorf("got %q and %q, want the directory and the file", after[directory], after[path])
			}
			if done("RemoveFile", f.dir.RemoveFile(t.Context(), path)) {
				if _, exists := f.read(path); exists {
					t.Errorf("got the file after RemoveFile, want it deleted")
				}
			}
		})
	}
}

// send runs a script of the fixture with the given values, without the
// checks that a Directory makes before it starts a script.
func (f *fixture) send(s Script, path string, values []string, content string) error {
	f.t.Helper()
	framed, err := frame(values...)
	if err != nil {
		f.t.Fatalf("frame the values: got %v, want no error", err)
	}
	return f.dir.run(f.t.Context(), s, path, append(framed, content...))
}

// targetOf returns the path that the tests of the values change with a
// script: the file "freeze", a new directory for the script that creates
// one, or the directory of the project and environment of the lock for the
// script that deletes it.
func targetOf(s Script) string {
	switch s.name {
	case makeDirScript().name:
		return "created"
	case removeDirScript().name:
		return "projects/shop/production"
	}
	return "freeze"
}

// valuesOf returns the values of a change of targetOf in the order of the
// framing, for a test that replaces one of them. The content of the write
// script has 7 bytes.
func (f *fixture) valuesOf(s Script) []string {
	values := []string{f.root, operation, targetOf(s)}
	if s.name == writeScript().name {
		values = append(values, "7")
	}
	return append(values, "5", "1", f.lock.File, f.lock.StepFile, f.lock.HolderFile)
}

// Spec: SEC-015, SEC-018, STA-002
func TestScripts_RefuseValuesOutsideTheirForm(t *testing.T) {
	f := prepared(t)
	f.write("freeze", "old")
	f.mkdir("projects/real")
	f.write("projects/real/file", "content")
	if err := f.files.Symlink("real", "projects/link"); err != nil {
		t.Fatalf("create a symbolic link: got %v, want no error", err)
	}
	if err := f.files.Symlink("../VERSION", "projects/file-link"); err != nil {
		t.Fatalf("create a symbolic link: got %v, want no error", err)
	}
	if err := os.Symlink(f.root, f.root+"-link"); err != nil {
		t.Fatalf("create a symbolic link: got %v, want no error", err)
	}
	t.Cleanup(func() {
		if err := os.Remove(f.root + "-link"); err != nil {
			t.Errorf("remove the symbolic link: got %v, want no error", err)
		}
	})
	// A holder file and a lock that an empty operation would match.
	f.mkdir("empty")
	f.write("empty/lock", "")
	f.write("empty/step.lock", "")
	f.write("empty/holder", "")
	f.hold("empty/lock", syscall.LOCK_EX)

	// The positions of the values that a case replaces. Those after the
	// path are counted from the end, because only the write script has a
	// size.
	const (
		root           = 0
		operationValue = 1
		path           = 2
		size           = -1
		wait           = -6
		count          = -2
		lockFile       = -3
		stepFile       = -4
		holderFile     = -5
	)
	position := func(values []string, which int) int {
		switch which {
		case size:
			return 3
		case wait:
			return len(values) - 5
		case count:
			return len(values) - 4
		case lockFile:
			return len(values) - 3
		case stepFile:
			return len(values) - 2
		case holderFile:
			return len(values) - 1
		default:
			return which
		}
	}
	tests := []struct {
		name string
		// position is the value that the case replaces.
		position int
		value    string
		// stage is the stage of the FailedError, or empty for a
		// RefusedError with the reason and the path below.
		stage  string
		reason string
		named  string
		// only names the one script of the case, or is empty for all.
		only string
	}{
		{name: "root_relative", position: root, value: "relative/root", reason: RefusedRoot, named: f.root},
		{name: "root_empty", position: root, value: "", reason: RefusedRoot, named: f.root},
		{name: "root_missing", position: root, value: f.root + "/missing", reason: RefusedRoot, named: f.root},
		{name: "root_is_a_file", position: root, value: f.root + "/VERSION", reason: RefusedRoot, named: f.root},
		{name: "root_is_a_symbolic_link", position: root, value: f.root + "-link", reason: RefusedRoot, named: f.root},
		{name: "root_with_a_slash_at_the_end", position: root, value: f.root + "/", reason: RefusedRoot, named: f.root},
		{name: "root_is_the_root_directory", position: root, value: "/", reason: RefusedRoot, named: f.root},
		{name: "root_is_an_option", position: root, value: "-P", reason: RefusedRoot, named: f.root},
		{name: "root_is_a_substitution", position: root, value: "$(touch marker)", reason: RefusedRoot, named: f.root},

		{name: "operation_empty", position: operationValue, value: "", stage: StageValues},
		{name: "operation_short", position: operationValue, value: operation[:31], stage: StageValues},
		{name: "operation_long", position: operationValue, value: operation + "0", stage: StageValues},
		{name: "operation_upper_case", position: operationValue, value: strings.ToUpper(operation), stage: StageValues},
		{name: "operation_with_a_line_feed", position: operationValue, value: operation[:31] + "\n", stage: StageValues},
		{name: "operation_is_a_pattern", position: operationValue, value: strings.Repeat("?", 32), stage: StageValues},
		{name: "operation_is_a_substitution", position: operationValue, value: "$(touch marker)aaaaaaaaaaaaaaaaa", stage: StageValues},

		{name: "path_empty", position: path, value: "", reason: RefusedPath, named: ""},
		{name: "path_absolute", position: path, value: "/etc/passwd", reason: RefusedPath, named: "/etc/passwd"},
		{name: "path_parent", position: path, value: "../outside", reason: RefusedPath, named: "../outside"},
		{name: "path_parent_inside", position: path, value: "projects/../../outside", reason: RefusedPath, named: "projects/../../outside"},
		{name: "path_parent_at_the_end", position: path, value: "projects/..", reason: RefusedPath, named: "projects/.."},
		{name: "path_current", position: path, value: "./freeze", reason: RefusedPath, named: "./freeze"},
		{name: "path_empty_component", position: path, value: "projects//freeze", reason: RefusedPath, named: "projects//freeze"},
		{name: "path_slash_at_the_end", position: path, value: "projects/", reason: RefusedPath, named: "projects/"},
		{name: "path_temporary_name", position: path, value: "projects/.freeze.tmp", reason: RefusedPath, named: "projects/.freeze.tmp"},
		{name: "path_hidden_directory", position: path, value: ".hidden/freeze", reason: RefusedPath, named: ".hidden/freeze"},
		{name: "path_lock_file", position: path, value: f.lock.File, reason: RefusedLocks, named: f.lock.File},
		{name: "path_new_lock_file", position: path, value: "locks/new.lock", reason: RefusedLocks, named: "locks/new.lock"},
		{name: "path_lock_directory", position: path, value: "locks", reason: RefusedLocks, named: "locks"},
		{name: "path_through_a_symbolic_link", position: path, value: "projects/link/file", reason: RefusedDirectory, named: "projects/link"},
		{name: "path_below_a_symbolic_link", position: path, value: "projects/link/a/b", reason: RefusedDirectory, named: "projects/link"},
		{name: "path_through_a_file", position: path, value: "VERSION/file", reason: RefusedDirectory, named: "VERSION"},
		{name: "path_in_a_missing_directory", position: path, value: "projects/real/missing/file", reason: RefusedDirectory, named: "projects/real/missing", only: "not-mkdir"},
		{name: "target_is_a_symbolic_link", position: path, value: "projects/file-link", reason: RefusedFile, named: "projects/file-link", only: "not-mkdir"},
		{name: "target_is_a_directory", position: path, value: "projects/real", reason: RefusedFile, named: "projects/real", only: "file"},
		{name: "directory_of_another_lock", position: path, value: "projects/shop/staging", reason: RefusedPath, named: "projects/shop/staging", only: removeDirScript().name},
		{name: "directory_of_a_project", position: path, value: "projects/real", reason: RefusedPath, named: "projects/real", only: removeDirScript().name},
		{name: "directory_below_the_directory", position: path, value: "projects/shop/production/services", reason: RefusedPath, named: "projects/shop/production/services", only: removeDirScript().name},
		{name: "directory_is_a_symbolic_link", position: path, value: "projects/link", reason: RefusedDirectory, named: "projects/link", only: makeDirScript().name},
		{name: "directory_is_a_file", position: path, value: "projects/real/file", reason: RefusedDirectory, named: "projects/real/file", only: makeDirScript().name},

		{name: "size_empty", position: size, value: "", stage: StageValues},
		{name: "size_negative", position: size, value: "-1", stage: StageValues},
		{name: "size_with_a_leading_zero", position: size, value: "07", stage: StageValues},
		{name: "size_with_a_sign", position: size, value: "+7", stage: StageValues},
		{name: "size_hexadecimal", position: size, value: "0x7", stage: StageValues},
		{name: "size_with_a_space", position: size, value: "7 ", stage: StageValues},
		{name: "size_with_eleven_digits", position: size, value: "10000000000", stage: StageValues},
		{name: "size_is_an_expression", position: size, value: "a[$(touch marker)]", stage: StageValues},
		{name: "size_larger_than_the_content", position: size, value: "8", stage: StageContent},

		{name: "wait_empty", position: wait, value: "", stage: StageValues},
		{name: "wait_zero", position: wait, value: "0", stage: StageValues},
		{name: "wait_with_a_leading_zero", position: wait, value: "05", stage: StageValues},
		{name: "wait_with_three_digits", position: wait, value: "100", stage: StageValues},
		{name: "wait_negative", position: wait, value: "-1", stage: StageValues},
		{name: "wait_with_a_fraction", position: wait, value: "1.5", stage: StageValues},
		{name: "wait_is_an_option", position: wait, value: "-n", stage: StageValues},
		{name: "wait_is_an_expression", position: wait, value: "a[$(touch marker)]", stage: StageValues},

		{name: "no_lock", position: count, value: "0", stage: StageValues},
		{name: "three_locks", position: count, value: "3", stage: StageValues},
		{name: "number_of_locks_empty", position: count, value: "", stage: StageValues},
		{name: "number_of_locks_with_a_zero", position: count, value: "01", stage: StageValues},
		{name: "number_of_locks_is_an_expression", position: count, value: "a[$(touch marker)]", stage: StageValues},
		{name: "more_locks_than_values", position: count, value: "2", stage: StageValues},

		{name: "lock_file_absolute", position: lockFile, value: "/etc/passwd", stage: StageValues},
		{name: "lock_file_parent", position: lockFile, value: "../lock", stage: StageValues},
		{name: "lock_file_empty", position: lockFile, value: "", stage: StageValues},
		{name: "step_lock_absolute", position: stepFile, value: "/dev/null", stage: StageValues},
		{name: "holder_file_parent", position: holderFile, value: "../../holder", stage: StageValues},
	}
	for _, tt := range tests {
		for _, s := range changeScripts() {
			file := s.name == writeScript().name || s.name == removeScript().name
			switch {
			case tt.only == "not-mkdir" && s.name == makeDirScript().name, tt.only == "file" && !file:
				continue
			case tt.only != "" && tt.only != "not-mkdir" && tt.only != "file" && tt.only != s.name:
				continue
			}
			isWrite := s.name == writeScript().name
			if tt.position == size && !isWrite {
				continue
			}
			t.Run(tt.name+"/"+s.name, func(t *testing.T) {
				values := f.valuesOf(s)
				values[position(values, tt.position)] = tt.value
				before := f.snapshot()
				err := f.send(s, values[path], values, "content")

				var failed *FailedError
				var refused *RefusedError
				switch {
				case tt.stage != "":
					if !errors.As(err, &failed) || failed.Stage != tt.stage {
						t.Errorf("got %v, want a FailedError at the stage %q", err, tt.stage)
					}
				case !errors.As(err, &refused) || refused.Reason != tt.reason:
					t.Errorf("got %v, want a RefusedError with the reason %q", err, tt.reason)
				case tt.position == root && refused.Path != f.root, tt.position != root && refused.Path != tt.named:
					t.Errorf("got the path %q, want %q named", refused.Path, tt.named)
				}
				f.unchanged(before)
			})
		}
	}

	// With an empty operation, an empty holder file would be equal to it.
	t.Run("empty_operation_and_empty_holder_file", func(t *testing.T) {
		before := f.snapshot()
		for _, s := range changeScripts() {
			values := f.valuesOf(s)
			values[operationValue] = ""
			values[len(values)-3], values[len(values)-2], values[len(values)-1] = "empty/lock", "empty/step.lock", "empty/holder"
			var failed *FailedError
			if err := f.send(s, targetOf(s), values, "content"); !errors.As(err, &failed) || failed.Stage != StageValues {
				t.Errorf("%s: got %v, want a FailedError at the stage %q", s.name, err, StageValues)
			}
		}
		f.unchanged(before)
	})
}

// A script whose text or values arrive cut changes nothing, at whatever
// byte the input ends.
//
// Spec: HST-036
func TestScripts_CutInput(t *testing.T) {
	t.Parallel()
	for _, s := range changeScripts() {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			f := prepared(t)
			f.write("freeze", "old")
			values, err := frame(f.valuesOf(s)...)
			if err != nil {
				t.Fatalf("frame the values: got %v, want no error", err)
			}
			if s.name == writeScript().name {
				values = append(values, "content"...)
			}
			input := s.text + string(values)
			before := f.snapshot()

			// Every cut in the values and in the last lines of the text,
			// and a sample of the cuts in the rest of the text.
			var cuts []int
			for cut := 0; cut < len(s.text)-200; cut += 23 {
				cuts = append(cuts, cut)
			}
			for cut := len(s.text) - 200; cut < len(input); cut++ {
				cuts = append(cuts, cut)
			}
			for _, cut := range cuts {
				text, rest := input[:min(cut, len(s.text))], ""
				if cut > len(s.text) {
					rest = input[len(s.text):cut]
				}
				if err := f.dir.run(t.Context(), Script{name: s.name, text: text}, targetOf(s), []byte(rest)); err == nil {
					t.Errorf("cut at byte %d of %d: got no error, want one", cut, len(input))
				}
			}
			f.unchanged(before)

			// The whole input makes the change.
			if err := f.dir.run(t.Context(), s, targetOf(s), values); err != nil {
				t.Errorf("whole input: got %v, want no error", err)
			}
		})
	}
}

// Bytes that follow the values are never read as commands.
//
// Spec: HST-036, SEC-015
func TestScripts_BytesAfterTheValues(t *testing.T) {
	f := prepared(t)
	trailing := "\ntouch marker\n: >marker\n{ touch marker; }\n"
	for _, s := range changeScripts() {
		t.Run(s.name, func(t *testing.T) {
			if err := f.send(s, targetOf(s), f.valuesOf(s), "content"+trailing); err != nil {
				t.Fatalf("got %v, want no error", err)
			}
			for found := range f.snapshot() {
				if strings.HasSuffix(found, "marker") {
					t.Errorf("got the file %q, want no command read from the bytes after the values", found)
				}
			}
			if s.name == writeScript().name {
				if got, _ := f.read("freeze"); got != "content" {
					t.Errorf("content: got %q, want exactly the announced 7 bytes", got)
				}
			}
		})
	}
}
