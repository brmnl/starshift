package output

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// sampleLogName returns the name of the log file of the sample
// deployment.
func sampleLogName() LogName {
	return LogName{Started: sampleStart(), Command: "deploy", Operation: sampleOperation}
}

const sampleLogFileName = "20261229T101502Z-deploy-5c1e9a0b.jsonl"

// modeOf returns the permission bits of a file or directory.
func modeOf(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("read the mode of %s: got error %v, want the file", path, err)
	}
	return info.Mode().Perm()
}

// filesIn returns the names in a directory, in ascending order.
func filesIn(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("list %s: got error %v, want the directory", directory, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// openSample creates the log file of the sample deployment and closes it
// when the test ends.
func openSample(t *testing.T, env LogEnvironment, name LogName, now time.Time) (*LogFile, []WarningEntry) {
	t.Helper()
	file, warnings, err := OpenLogFile(env, name, now)
	if err != nil {
		t.Fatalf("OpenLogFile: got error %v, want none", err)
	}
	if file != nil {
		t.Cleanup(func() {
			// A test may have closed the file already.
			if err := file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
				t.Errorf("close the log file: got error %v, want none", err)
			}
		})
	}
	return file, warnings
}

// Spec: CLI-010, CLI-034
func TestReadLogEnvironment(t *testing.T) {
	values := map[string]string{
		"STARSHIFT_LOG_FILES":        "off",
		"STARSHIFT_LOG_DIR":          "/var/log/starshift",
		"STARSHIFT_LOG_MAX_FILES":    "7",
		"STARSHIFT_LOG_MAX_AGE_DAYS": "3",
		"XDG_STATE_HOME":             "/data/state",
		"HOME":                       "/home/op",
	}
	got := ReadLogEnvironment(func(name string) string { return values[name] })
	want := LogEnvironment{Files: "off", Dir: "/var/log/starshift", MaxFiles: "7", MaxAgeDays: "3", StateHome: "/data/state", Home: "/home/op"}
	if got != want {
		t.Errorf("ReadLogEnvironment: got %+v, want %+v", got, want)
	}
	if got.Enabled() || got.maxFiles() != 7 || got.maxAge() != 3*24*time.Hour {
		t.Errorf("values: got enabled %t, %d files and the age %s, want false, 7 and 72h", got.Enabled(), got.maxFiles(), got.maxAge())
	}
	unset := ReadLogEnvironment(func(string) string { return "" })
	if !unset.Enabled() || unset.maxFiles() != 100 || unset.maxAge() != 30*24*time.Hour {
		t.Errorf("defaults: got enabled %t, %d files and the age %s, want true, 100 and 720h", unset.Enabled(), unset.maxFiles(), unset.maxAge())
	}
	if on := (LogEnvironment{Files: "on", MaxFiles: "0", MaxAgeDays: "many"}); !on.Enabled() || on.maxFiles() != 100 || on.maxAge() != 30*24*time.Hour {
		t.Errorf("values that are not valid: got enabled %t, %d files and the age %s, want the defaults", on.Enabled(), on.maxFiles(), on.maxAge())
	}
}

// The directory is STARSHIFT_LOG_DIR if set, otherwise
// $XDG_STATE_HOME/starshift/logs, otherwise ~/.local/state/starshift/logs.
// A value of XDG_STATE_HOME that is not an absolute path is ignored.
//
// Spec: CLI-034
func TestLogEnvironment_Directory(t *testing.T) {
	tests := []struct {
		name string
		env  LogEnvironment
		want string
	}{
		{name: "home", env: LogEnvironment{Home: "/home/op"}, want: "/home/op/.local/state/starshift/logs"},
		{name: "state_home", env: LogEnvironment{StateHome: "/data/state", Home: "/home/op"}, want: "/data/state/starshift/logs"},
		{name: "state_home_that_is_not_absolute", env: LogEnvironment{StateHome: "state", Home: "/home/op"}, want: "/home/op/.local/state/starshift/logs"},
		{name: "log_directory", env: LogEnvironment{Dir: "/var/log/deploys/", StateHome: "/data/state", Home: "/home/op"}, want: "/var/log/deploys"},
		{name: "log_directory_that_is_not_absolute", env: LogEnvironment{Dir: "logs", StateHome: "/data/state"}, want: "/data/state/starshift/logs"},
		{name: "log_directory_that_is_the_root", env: LogEnvironment{Dir: "/", Home: "/home/op"}},
		{name: "home_that_is_not_absolute", env: LogEnvironment{Home: "op"}},
		{name: "nothing_set", env: LogEnvironment{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.env.Directory()
			if got != tt.want || ok != (tt.want != "") {
				t.Errorf("Directory(): got %q, %t, want %q, %t", got, ok, tt.want, tt.want != "")
			}
		})
	}
}

// The name of a file is the start time in UTC, the command and the first
// 8 characters of the operation identifier.
//
// Spec: CLI-034
func TestLogName(t *testing.T) {
	zone := time.FixedZone("east", 2*60*60)
	tests := []struct {
		name string
		log  LogName
		want string
	}{
		{name: "deploy", log: sampleLogName(), want: sampleLogFileName},
		{
			name: "start_in_another_zone",
			log:  LogName{Started: sampleStart().In(zone), Command: "deploy", Operation: sampleOperation},
			want: sampleLogFileName,
		},
		{
			name: "command_of_two_words",
			log:  LogName{Started: sampleStart(), Command: "service restart", Operation: sampleOperation},
			want: "20261229T101502Z-service-restart-5c1e9a0b.jsonl",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.log.File()
			if got != tt.want {
				t.Errorf("File(): got %q, want %q", got, tt.want)
			}
			if started, ok := logNameStart(got); !ok || !started.Equal(sampleStart()) {
				t.Errorf("logNameStart(%q): got %s, %t, want the start time", got, started, ok)
			}
		})
	}
	for _, other := range []string{
		"notes.txt", "20261229T101502Z-deploy-5c1e9a0b.jsonl.bak", "20261229T101502Z-deploy-5c1e9a0b.json", "deploy.jsonl",
		"20261229T101502Z-deploy.jsonl", "20261229T101502Z-5c1e9a0b.jsonl", "20261229T101502Z-deploy-5C1E9A0B.jsonl",
		"20261229T101502Z-deploy-5c1e9a0.jsonl", "20261229T101502Z-Deploy-5c1e9a0b.jsonl", "20261229T101502Z--5c1e9a0b.jsonl",
		"20261329T101502Z-deploy-5c1e9a0b.jsonl", "20261229101502Z-deploy-5c1e9a0b.jsonl", ".jsonl", "",
	} {
		if _, ok := logNameStart(other); ok {
			t.Errorf("logNameStart(%q): got a log file name, want none", other)
		}
	}
}

// An invocation creates one new file with the mode 0600 in the log
// directory, which is created with the mode 0700.
//
// Spec: CLI-034, SEC-026
func TestOpenLogFile_Location(t *testing.T) {
	tests := []struct {
		name string
		env  func(base string) LogEnvironment
		// directory is the log directory below the base, and created
		// names the folders below the base that are folders of starshift.
		directory string
		created   []string
	}{
		{
			name:      "state_home_unset",
			env:       func(base string) LogEnvironment { return LogEnvironment{Home: base} },
			directory: ".local/state/starshift/logs",
			created:   []string{".local/state/starshift", ".local/state/starshift/logs"},
		},
		{
			name: "state_home",
			env: func(base string) LogEnvironment {
				return LogEnvironment{StateHome: filepath.Join(base, "state"), Home: base}
			},
			directory: "state/starshift/logs",
			created:   []string{"state/starshift", "state/starshift/logs"},
		},
		{
			name: "log_directory",
			env: func(base string) LogEnvironment {
				return LogEnvironment{Dir: filepath.Join(base, "deploys", "logs"), Home: base}
			},
			directory: "deploys/logs",
			created:   []string{"deploys/logs"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			file, warnings := openSample(t, tt.env(base), sampleLogName(), sampleStart())
			if file == nil || len(warnings) != 0 {
				t.Fatalf("OpenLogFile: got the file %v and the warnings %v, want a file and no warning", file, warnings)
			}
			want := filepath.Join(base, filepath.FromSlash(tt.directory), sampleLogFileName)
			if file.Path() != want {
				t.Errorf("path: got %q, want %q", file.Path(), want)
			}
			if mode := modeOf(t, want); mode != 0o600 {
				t.Errorf("mode of the file: got %04o, want 0600", mode)
			}
			for _, folder := range tt.created {
				if mode := modeOf(t, filepath.Join(base, filepath.FromSlash(folder))); mode != 0o700 {
					t.Errorf("mode of the folder %s: got %04o, want 0700", folder, mode)
				}
			}
			if got := filesIn(t, filepath.Dir(want)); !slices.Equal(got, []string{sampleLogFileName}) {
				t.Errorf("files in the log directory: got %v, want the one file", got)
			}
		})
	}
}

// With STARSHIFT_LOG_FILES=off no file is written in the directory, and
// the directory is not created.
//
// Spec: CLI-034
func TestOpenLogFile_Off(t *testing.T) {
	base := t.TempDir()
	file, warnings, err := OpenLogFile(LogEnvironment{Files: "off", Home: base}, sampleLogName(), sampleStart())
	if file != nil || len(warnings) != 0 || err != nil {
		t.Errorf("OpenLogFile: got the file %v, the warnings %v and the error %v, want none of them", file, warnings, err)
	}
	if got := filesIn(t, base); len(got) != 0 {
		t.Errorf("home directory: got %v, want nothing created", got)
	}
}

// When the directory cannot be created or the file cannot be created,
// the result is one warning and no error: no command fails.
//
// Spec: CLI-034
func TestOpenLogFile_Failures(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the superuser writes to every directory")
	}
	tests := []struct {
		name    string
		prepare func(t *testing.T, base string) LogEnvironment
		want    string
	}{
		{
			name: "log_directory_that_cannot_be_written",
			prepare: func(t *testing.T, base string) LogEnvironment {
				t.Helper()
				makeDirectory(t, filepath.Join(base, "logs"), 0o500)
				return LogEnvironment{Dir: filepath.Join(base, "logs")}
			},
			want: "the file could not be created in",
		},
		{
			name: "state_directory_that_cannot_be_written",
			prepare: func(t *testing.T, base string) LogEnvironment {
				t.Helper()
				makeDirectory(t, filepath.Join(base, "state"), 0o500)
				return LogEnvironment{StateHome: filepath.Join(base, "state")}
			},
			want: "cannot be used",
		},
		{
			name: "base_that_cannot_be_created",
			prepare: func(t *testing.T, base string) LogEnvironment {
				t.Helper()
				makeDirectory(t, filepath.Join(base, "fixed"), 0o500)
				return LogEnvironment{StateHome: filepath.Join(base, "fixed", "state")}
			},
			want: "cannot be used",
		},
		{
			name: "folder_that_is_a_file",
			prepare: func(t *testing.T, base string) LogEnvironment {
				t.Helper()
				if err := os.WriteFile(filepath.Join(base, "starshift"), nil, 0o600); err != nil {
					t.Fatalf("write the file: got error %v, want none", err)
				}
				return LogEnvironment{StateHome: base}
			},
			want: "is not a directory",
		},
		{
			name: "no_directory_named",
			prepare: func(*testing.T, string) LogEnvironment {
				return LogEnvironment{StateHome: "state", Home: "home"}
			},
			want: "neither STARSHIFT_LOG_DIR nor XDG_STATE_HOME nor HOME names a directory",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, warnings, err := OpenLogFile(tt.prepare(t, t.TempDir()), sampleLogName(), sampleStart())
			if file != nil || err != nil {
				t.Fatalf("OpenLogFile: got the file %v and the error %v, want neither: the command goes on", file, err)
			}
			if len(warnings) != 1 || warnings[0].Code != WarningLogNotWritten || !strings.Contains(warnings[0].Message, tt.want) {
				t.Errorf("warnings: got %v, want one with the code %s that says %q", warnings, WarningLogNotWritten, tt.want)
			}
		})
	}
}

// makeDirectory creates a directory with exactly the mode, and lets the
// test remove it at its end.
func makeDirectory(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatalf("create %s: got error %v, want none", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("set the mode of %s: got error %v, want none", path, err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o700); err != nil { //nolint:gosec // a directory of the test, which is removed at its end
			t.Errorf("set the mode of %s back: got error %v, want none", path, err)
		}
	})
}

// An existing folder of starshift that grants access to the group or to
// others is refused with exit class 4, and the message names the folder
// and the mode 0700. Nothing is written.
//
// Spec: CLI-034, SEC-026
func TestOpenLogFile_FolderThatIsNotPrivate(t *testing.T) {
	tests := []struct {
		name   string
		folder string
		mode   fs.FileMode
		env    func(base string) LogEnvironment
	}{
		{
			name: "log_directory_for_all", folder: ".local/state/starshift/logs", mode: 0o755,
			env: func(base string) LogEnvironment { return LogEnvironment{Home: base} },
		},
		{
			name: "log_directory_for_the_group", folder: "state/starshift/logs", mode: 0o750,
			env: func(base string) LogEnvironment { return LogEnvironment{StateHome: filepath.Join(base, "state")} },
		},
		{
			name: "folder_of_starshift", folder: "state/starshift", mode: 0o701,
			env: func(base string) LogEnvironment { return LogEnvironment{StateHome: filepath.Join(base, "state")} },
		},
		{
			name: "directory_of_the_variable", folder: "deploys", mode: 0o775,
			env: func(base string) LogEnvironment { return LogEnvironment{Dir: filepath.Join(base, "deploys")} },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			folder := filepath.Join(base, filepath.FromSlash(tt.folder))
			makeDirectory(t, folder, tt.mode)
			file, warnings, err := OpenLogFile(tt.env(base), sampleLogName(), sampleStart())
			if file != nil || len(warnings) != 0 {
				t.Errorf("OpenLogFile: got the file %v and the warnings %v, want neither", file, warnings)
			}
			var structured *exit.StructuredError
			if !errors.As(err, &structured) {
				t.Fatalf("OpenLogFile: got error %v, want a structured error", err)
			}
			if structured.Class != exit.Refused || structured.Code != exit.LogDirectoryNotPrivate {
				t.Errorf("error: got the class %d and the code %q, want 4 and %q", structured.Class, structured.Code, exit.LogDirectoryNotPrivate)
			}
			if !strings.Contains(structured.Message, folder) || !strings.Contains(structured.Message, "0700") {
				t.Errorf("message: got %q, want the folder %s and the mode 0700", structured.Message, folder)
			}
			if want := fmt.Sprintf("%04o", tt.mode); !strings.Contains(structured.Cause, want) || structured.Observed == "" || len(structured.Next) == 0 {
				t.Errorf("error: got the cause %q, the observed state %q and %d next actions, want the mode %s and all three", structured.Cause, structured.Observed, len(structured.Next), want)
			}
			if got := filesIn(t, folder); len(got) != 0 {
				t.Errorf("folder: got %v, want nothing written", got)
			}
			if mode := modeOf(t, folder); mode != tt.mode {
				t.Errorf("mode of the folder: got %04o, want it unchanged %04o", mode, tt.mode)
			}
		})
	}

	// The base directory is of the operator and no folder of starshift:
	// its mode is not judged.
	t.Run("state_directory_of_the_operator", func(t *testing.T) {
		base := t.TempDir()
		makeDirectory(t, filepath.Join(base, "state"), 0o755)
		file, warnings := openSample(t, LogEnvironment{StateHome: filepath.Join(base, "state")}, sampleLogName(), sampleStart())
		if file == nil || len(warnings) != 0 {
			t.Errorf("OpenLogFile: got the file %v and the warnings %v, want a file and no warning", file, warnings)
		}
	})
}

// A later invocation never appends to a file: a name that exists gives a
// warning, and the file is left as it is.
//
// Spec: CLI-034
func TestOpenLogFile_OneFilePerInvocation(t *testing.T) {
	env := LogEnvironment{Dir: filepath.Join(t.TempDir(), "logs")}
	first, _ := openSample(t, env, sampleLogName(), sampleStart())
	if _, err := first.Write([]byte("the first invocation\n")); err != nil {
		t.Fatalf("write: got error %v, want none", err)
	}
	second, warnings := openSample(t, env, sampleLogName(), sampleStart())
	if second != nil || len(warnings) != 1 || warnings[0].Code != WarningLogNotWritten {
		t.Fatalf("second OpenLogFile: got the file %v and the warnings %v, want no file and one warning", second, warnings)
	}
	content, err := os.ReadFile(first.Path())
	if err != nil || string(content) != "the first invocation\n" {
		t.Errorf("file: got %q and the error %v, want the content of the first invocation", content, err)
	}
}

// Every write reaches the file at once, so that the file holds every
// event when its process dies. A write that would pass the size limit is
// refused whole.
//
// Spec: CLI-035, CLI-036
func TestLogFile_Write(t *testing.T) {
	file, _ := openSample(t, LogEnvironment{Dir: filepath.Join(t.TempDir(), "logs")}, sampleLogName(), sampleStart())
	if file.limit != 50<<20 {
		t.Errorf("limit of a log file: got %d bytes, want 50 MiB", file.limit)
	}
	file.limit = 24
	for i, line := range []string{"first line\n", "second line\n"} {
		if n, err := file.Write([]byte(line)); n != len(line) || err != nil {
			t.Fatalf("write %d: got %d and the error %v, want %d and none", i+1, n, err, len(line))
		}
		// The file is read while it is open, as after a kill.
		content, err := os.ReadFile(file.Path())
		if err != nil || !strings.HasSuffix(string(content), line) {
			t.Errorf("file after the write %d: got %q and the error %v, want the line at its end", i+1, content, err)
		}
	}
	if n, err := file.Write([]byte("x\n")); n != 0 || !errors.Is(err, errLogFileFull) {
		t.Errorf("write beyond the limit: got %d and the error %v, want 0 and the refusal", n, err)
	}
	content, err := os.ReadFile(file.Path())
	if err != nil || string(content) != "first line\nsecond line\n" {
		t.Errorf("file: got %q and the error %v, want the two lines and nothing of the refused write", content, err)
	}
}

// The local log file of a run holds the operation log, with every event
// present when the process dies at any point.
//
// Spec: CLI-036, CLI-038
func TestLogFile_HoldsTheOperationLog(t *testing.T) {
	file, _ := openSample(t, LogEnvironment{Home: t.TempDir()}, sampleLogName(), sampleStart())
	s := failedOnOne()
	clock := sampleStart()
	run := NewRun(RunSetup{
		Header: sampleHeader(), Settings: Settings{Level: Quiet}, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
		Logs: []LogSink{{Name: file.Path(), Writer: file}}, LogFile: sampleLogFile,
		Now: func() time.Time { return clock },
	})
	want := play(t, s, Settings{Level: Quiet}, wideTerminal).log
	events := 1
	for _, m := range s.script {
		clock = sampleStart().Add(m.at)
		if m.event == nil {
			run.Tick()
			continue
		}
		run.Emit(m.event)
		events++
		// The process dies here: nothing is closed or flushed.
		content, err := os.ReadFile(file.Path())
		if err != nil {
			t.Fatalf("read the log file: got error %v, want none", err)
		}
		if got := len(decodeLog(t, string(content))); got != events || !strings.HasPrefix(want, string(content)) {
			t.Fatalf("log file after %d events: got %d complete lines, want every event so far", events, got)
		}
	}
	clock = sampleStart().Add(s.finalAt)
	if _, err := run.Finish(s.final); err != nil {
		t.Fatalf("Finish: got error %v, want none", err)
	}
	content, err := os.ReadFile(file.Path())
	if err != nil || string(content) != want {
		t.Errorf("log file at the end: got another content than the operation log, and the error %v", err)
	}
	// The first line is enough to identify the invocation.
	header := decodeLog(t, string(content))[0].data(t)
	if header["tool_version"] != "1.4.0" || header["command"] != "deploy" || header["platform"] != "linux/amd64" {
		t.Errorf("first line: got the data %v, want the version, the command and the platform", header)
	}
}

// writeOldLogs creates log files of earlier invocations, one for each
// age, and returns their names from the newest to the oldest.
func writeOldLogs(t *testing.T, directory string, now time.Time, ages ...time.Duration) []string {
	t.Helper()
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatalf("create %s: got error %v, want none", directory, err)
	}
	names := make([]string, 0, len(ages))
	for i, age := range ages {
		name := LogName{Started: now.Add(-age), Command: "deploy", Operation: fmt.Sprintf("%08x", i)}.File()
		if err := os.WriteFile(filepath.Join(directory, name), []byte("{}\n"), 0o600); err != nil {
			t.Fatalf("write %s: got error %v, want none", name, err)
		}
		names = append(names, name)
	}
	return names
}

// At the start of an invocation that writes a local log file, the files
// that are older than the age limit or not among the newest files are
// deleted. Files that do not have the form of the name are not touched.
//
// Spec: CLI-037
func TestOpenLogFile_Retention(t *testing.T) {
	now := sampleStart()
	day := 24 * time.Hour

	t.Run("hundred_files", func(t *testing.T) {
		directory := filepath.Join(t.TempDir(), "logs")
		ages := make([]time.Duration, 100)
		for i := range ages {
			ages[i] = time.Duration(i+1) * time.Hour
		}
		old := writeOldLogs(t, directory, now, ages...)
		_, warnings := openSample(t, LogEnvironment{Dir: directory}, sampleLogName(), now)
		if len(warnings) != 0 {
			t.Errorf("warnings: got %v, want none", warnings)
		}
		got := filesIn(t, directory)
		if len(got) != 100 {
			t.Errorf("files after the run: got %d, want 100", len(got))
		}
		if slices.Contains(got, old[99]) || !slices.Contains(got, old[98]) || !slices.Contains(got, sampleLogFileName) {
			t.Errorf("files after the run: got %v, want the oldest file deleted and the new file present", got)
		}
	})

	t.Run("age", func(t *testing.T) {
		directory := filepath.Join(t.TempDir(), "logs")
		old := writeOldLogs(t, directory, now, 29*day, 30*day, 30*day+time.Second, 45*day)
		openSample(t, LogEnvironment{Dir: directory}, sampleLogName(), now)
		want := []string{old[1], old[0], sampleLogFileName}
		slices.Sort(want)
		if got := filesIn(t, directory); !slices.Equal(got, want) {
			t.Errorf("files after the run: got %v, want %v: the files older than 30 days deleted", got, want)
		}
	})

	t.Run("limits_of_the_environment", func(t *testing.T) {
		directory := filepath.Join(t.TempDir(), "logs")
		old := writeOldLogs(t, directory, now, time.Hour, 2*time.Hour, 3*time.Hour, 2*day, 3*day)
		openSample(t, LogEnvironment{Dir: directory, MaxFiles: "3", MaxAgeDays: "1"}, sampleLogName(), now)
		want := []string{old[1], old[0], sampleLogFileName}
		slices.Sort(want)
		if got := filesIn(t, directory); !slices.Equal(got, want) {
			t.Errorf("files after the run: got %v, want %v: the two newest files and the new one", got, want)
		}
	})

	t.Run("other_files_are_not_touched", func(t *testing.T) {
		directory := filepath.Join(t.TempDir(), "logs")
		writeOldLogs(t, directory, now, 90*day)
		others := []string{"notes.txt", "20260101T000000Z-deploy-5c1e9a0b.jsonl.bak", "deploy.jsonl", "20260101T000000Z-deploy.jsonl"}
		for _, name := range others {
			if err := os.WriteFile(filepath.Join(directory, name), []byte("kept\n"), 0o644); err != nil { //nolint:gosec // the test checks that the mode stays as it is
				t.Fatalf("write %s: got error %v, want none", name, err)
			}
		}
		// A directory with the name of an old log file is no log file.
		if err := os.Mkdir(filepath.Join(directory, "20260101T000000Z-deploy-00000000.jsonl"), 0o700); err != nil {
			t.Fatalf("create the directory: got error %v, want none", err)
		}
		_, warnings := openSample(t, LogEnvironment{Dir: directory, MaxFiles: "1"}, sampleLogName(), now)
		if len(warnings) != 0 {
			t.Errorf("warnings: got %v, want none", warnings)
		}
		want := append([]string{"20260101T000000Z-deploy-00000000.jsonl", sampleLogFileName}, others...)
		slices.Sort(want)
		if got := filesIn(t, directory); !slices.Equal(got, want) {
			t.Errorf("files after the run: got %v, want %v", got, want)
		}
		for _, name := range others {
			content, err := os.ReadFile(filepath.Join(directory, name)) //nolint:gosec // The file lies in a temporary directory of the test.
			if err != nil || string(content) != "kept\n" || modeOf(t, filepath.Join(directory, name)) != 0o644 {
				t.Errorf("file %s: got %q and the error %v, want it unchanged", name, content, err)
			}
		}
	})

	t.Run("no_retention_when_log_files_are_off", func(t *testing.T) {
		directory := filepath.Join(t.TempDir(), "logs")
		old := writeOldLogs(t, directory, now, 90*day)
		if _, _, err := OpenLogFile(LogEnvironment{Files: "off", Dir: directory}, sampleLogName(), now); err != nil {
			t.Fatalf("OpenLogFile: got error %v, want none", err)
		}
		if got := filesIn(t, directory); !slices.Equal(got, old) {
			t.Errorf("files: got %v, want the old file kept: an invocation that writes no file deletes none", got)
		}
	})
}

// The file of an invocation that still runs is never deleted and not
// counted. The file of an invocation that was killed is subject to the
// retention like any other.
//
// Spec: CLI-037
func TestOpenLogFile_RetentionAndRunningInvocations(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "logs")
	env := LogEnvironment{Dir: directory, MaxFiles: "1"}
	start := sampleStart()

	// A deployment has run for an hour.
	deployment, _ := openSample(t, env, sampleLogName(), start)
	// A second invocation starts and ends.
	later := LogName{Started: start.Add(time.Hour), Command: "status", Operation: "11111111aaaaaaaa"}
	second, warnings := openSample(t, env, later, start.Add(time.Hour))
	if second == nil || len(warnings) != 0 {
		t.Fatalf("second invocation: got the file %v and the warnings %v, want a file and no warning", second, warnings)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close the file of the second invocation: got error %v, want none", err)
	}
	if got := filesIn(t, directory); !slices.Equal(got, []string{sampleLogFileName, later.File()}) {
		t.Fatalf("files while the deployment runs: got %v, want its file and the file of the second invocation", got)
	}
	// The deployment keeps writing to its file.
	if _, err := deployment.Write([]byte("an event\n")); err != nil {
		t.Errorf("write of the deployment: got error %v, want none", err)
	}
	content, err := os.ReadFile(filepath.Join(directory, sampleLogFileName)) //nolint:gosec // The file lies in a temporary directory of the test.
	if err != nil || string(content) != "an event\n" {
		t.Errorf("file of the deployment: got %q and the error %v, want the event", content, err)
	}

	// A third invocation: the file of the second, which has ended, is
	// beyond the limit of one file and is deleted. The file of the
	// deployment is older and stays, because the deployment runs.
	third := LogName{Started: start.Add(2 * time.Hour), Command: "status", Operation: "22222222aaaaaaaa"}
	if file, _ := openSample(t, env, third, start.Add(2*time.Hour)); file != nil {
		if err := file.Close(); err != nil {
			t.Fatalf("close the file of the third invocation: got error %v, want none", err)
		}
	}
	if got := filesIn(t, directory); !slices.Equal(got, []string{sampleLogFileName, third.File()}) {
		t.Fatalf("files after the third invocation: got %v, want the file of the deployment and the new file", got)
	}

	// The deployment is killed: its lock ends with its process. The next
	// invocation treats its file like any other.
	if err := deployment.Close(); err != nil {
		t.Fatalf("close the file of the deployment: got error %v, want none", err)
	}
	fourth := LogName{Started: start.Add(3 * time.Hour), Command: "status", Operation: "33333333aaaaaaaa"}
	openSample(t, env, fourth, start.Add(3*time.Hour))
	if got := filesIn(t, directory); !slices.Equal(got, []string{fourth.File()}) {
		t.Errorf("files after the deployment was killed: got %v, want only the new file", got)
	}
}

// A file that could not be deleted is reported once as a warning, and
// the log file of the invocation is written all the same.
//
// Spec: CLI-037
func TestOpenLogFile_RetentionFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the superuser deletes from every directory")
	}
	directory := filepath.Join(t.TempDir(), "logs")
	now := sampleStart()
	old := writeOldLogs(t, directory, now, 40*24*time.Hour, 50*24*time.Hour)
	// Without the permission to write to the directory, no file can be
	// deleted and none created.
	makeDirectory(t, directory, 0o500)
	file, warnings, err := OpenLogFile(LogEnvironment{Dir: directory}, sampleLogName(), now)
	if err != nil || file != nil {
		t.Fatalf("OpenLogFile: got the file %v and the error %v, want neither", file, err)
	}
	// One warning for the two files that could not be deleted, and one
	// for the log file that could not be created.
	if len(warnings) != 2 || warnings[0].Code != WarningLogNotDeleted || warnings[1].Code != WarningLogNotWritten {
		t.Fatalf("warnings: got %v, want one for the old files and one for the new file", warnings)
	}
	if !strings.Contains(warnings[0].Message, old[0]) || strings.Contains(warnings[0].Message, old[1]) {
		t.Errorf("warning: got %q, want it to name the first file that could not be deleted, once", warnings[0].Message)
	}
	if got := filesIn(t, directory); len(got) != 2 {
		t.Errorf("files: got %v, want the two old files unchanged", got)
	}
}

// The file that --log-file names is created with the mode 0600, and an
// existing file is replaced. It is not subject to the retention.
//
// Spec: CLI-034
func TestOpenNamedLogFile(t *testing.T) {
	t.Run("new_file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "deploy.jsonl")
		file, warnings := OpenNamedLogFile(path)
		if file == nil || len(warnings) != 0 {
			t.Fatalf("OpenNamedLogFile: got the file %v and the warnings %v, want a file and no warning", file, warnings)
		}
		if _, err := file.Write([]byte("an event\n")); err != nil {
			t.Fatalf("write: got error %v, want none", err)
		}
		content, err := os.ReadFile(path) //nolint:gosec // The file lies in a temporary directory of the test.
		if err != nil || string(content) != "an event\n" || modeOf(t, path) != 0o600 || file.Path() != path {
			t.Errorf("file: got %q, the mode %04o and the error %v, want the event and the mode 0600", content, modeOf(t, path), err)
		}
		if err := file.Close(); err != nil {
			t.Errorf("Close: got error %v, want none", err)
		}
	})

	t.Run("existing_file_is_replaced", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "20200101T000000Z-deploy-5c1e9a0b.jsonl")
		if err := os.WriteFile(path, []byte("the log of an earlier invocation\n"), 0o644); err != nil { //nolint:gosec // the test checks that the mode becomes 0600
			t.Fatalf("write the file: got error %v, want none", err)
		}
		file, warnings := OpenNamedLogFile(path)
		if file == nil || len(warnings) != 0 {
			t.Fatalf("OpenNamedLogFile: got the file %v and the warnings %v, want a file and no warning", file, warnings)
		}
		if _, err := file.Write([]byte("new\n")); err != nil {
			t.Fatalf("write: got error %v, want none", err)
		}
		content, err := os.ReadFile(path) //nolint:gosec // The file lies in a temporary directory of the test.
		if err != nil || string(content) != "new\n" || modeOf(t, path) != 0o600 {
			t.Errorf("file: got %q, the mode %04o and the error %v, want only the new content and the mode 0600", content, modeOf(t, path), err)
		}
		if err := file.Close(); err != nil {
			t.Errorf("Close: got error %v, want none", err)
		}
	})

	t.Run("path_without_a_directory", func(t *testing.T) {
		directory := t.TempDir()
		t.Chdir(directory)
		file, warnings := OpenNamedLogFile("deploy.jsonl")
		if file == nil || len(warnings) != 0 {
			t.Fatalf("OpenNamedLogFile: got the file %v and the warnings %v, want a file and no warning", file, warnings)
		}
		if err := file.Close(); err != nil {
			t.Errorf("Close: got error %v, want none", err)
		}
		if got := filesIn(t, directory); !slices.Equal(got, []string{"deploy.jsonl"}) {
			t.Errorf("current directory: got %v, want the file", got)
		}
	})

	t.Run("directory_that_does_not_exist", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing", "deploy.jsonl")
		file, warnings := OpenNamedLogFile(path)
		if file != nil || len(warnings) != 1 || warnings[0].Code != WarningLogNotWritten || !strings.Contains(warnings[0].Message, path) {
			t.Errorf("OpenNamedLogFile: got the file %v and the warnings %v, want no file and one warning that names the path", file, warnings)
		}
	})

	// With the local log files turned off, --log-file still works.
	t.Run("log_files_off", func(t *testing.T) {
		base := t.TempDir()
		if file, _, err := OpenLogFile(LogEnvironment{Files: "off", Home: base}, sampleLogName(), sampleStart()); file != nil || err != nil {
			t.Fatalf("OpenLogFile: got the file %v and the error %v, want neither", file, err)
		}
		file, warnings := OpenNamedLogFile(filepath.Join(base, "deploy.jsonl"))
		if file == nil || len(warnings) != 0 {
			t.Fatalf("OpenNamedLogFile: got the file %v and the warnings %v, want a file and no warning", file, warnings)
		}
		if err := file.Close(); err != nil {
			t.Errorf("Close: got error %v, want none", err)
		}
	})
}

// The operation log is written to the local log file and to the file
// that --log-file names, with the same content.
//
// Spec: CLI-034, CLI-025
func TestLogFiles_SameContent(t *testing.T) {
	base := t.TempDir()
	local, _ := openSample(t, LogEnvironment{Home: base}, sampleLogName(), sampleStart())
	named, warnings := OpenNamedLogFile(filepath.Join(base, "deploy.jsonl"))
	if named == nil {
		t.Fatalf("OpenNamedLogFile: got the warnings %v, want a file", warnings)
	}
	run := NewRun(RunSetup{
		Header: sampleHeader(), Settings: Settings{Level: Quiet}, Stderr: &bytes.Buffer{}, Now: sampleStart,
		Logs: []LogSink{{Name: local.Path(), Writer: local}, {Name: named.Path(), Writer: named}}, LogFile: local.Path(),
	})
	run.Emit(OperationStarted{Servers: sampleServers()})
	summary, err := run.Finish(Final{Class: exit.Success})
	if err = errors.Join(err, named.Close()); err != nil {
		t.Fatalf("Finish and Close: got error %v, want none", err)
	}
	if summary.LogFile != local.Path() {
		t.Errorf("log file of the summary: got %q, want the local log file %q", summary.LogFile, local.Path())
	}
	first, err := os.ReadFile(local.Path())
	if err != nil {
		t.Fatalf("read the local log file: got error %v, want none", err)
	}
	second, err := os.ReadFile(named.Path())
	if err != nil {
		t.Fatalf("read the named log file: got error %v, want none", err)
	}
	if !bytes.Equal(first, second) || len(decodeLog(t, string(first))) != 3 {
		t.Errorf("files: got %q and %q, want the same three events in both", first, second)
	}
}
