package script

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// clock is the time that the stand-in of date reports: the time on the
// clock of the server of a test.
const clock = "2031-02-03T04:05:06Z"

// standIn returns a directory that holds one executable file with the
// given name and text: a program that takes the place of a utility on the
// search path of a test.
func standIn(t *testing.T, name, text string) string {
	t.Helper()
	directory := t.TempDir()
	files, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatalf("open the directory of the stand-in: got %v, want no error", err)
	}
	defer func() {
		if err := files.Close(); err != nil {
			t.Errorf("close the directory of the stand-in: got %v, want no error", err)
		}
	}()
	if err := files.WriteFile(name, []byte(text), 0o600); err != nil {
		t.Fatalf("write the stand-in: got %v, want no error", err)
	}
	if err := files.Chmod(name, 0o700); err != nil {
		t.Fatalf("make the stand-in executable: got %v, want no error", err)
	}
	return directory
}

// searchPath returns a search path on which the given directories come
// before the programs of this machine.
func searchPath(directories ...string) string {
	return strings.Join(append(directories, os.Getenv("PATH")), string(os.PathListSeparator))
}

// fixedClock returns a runner whose date reports the time of the constant
// clock, so that a test knows every byte of an appended line.
func fixedClock(t *testing.T) LocalRunner {
	t.Helper()
	return LocalRunner{Path: searchPath(standIn(t, "date", "#!/bin/sh\necho "+clock+"\n"))}
}

// auditLine returns the line of an entry of the project "shop" as it is
// sent to the script that appends: with the zero time.
func auditLine(t *testing.T, event, operation string) []byte {
	t.Helper()
	return auditLineOf(t, event, operation, "shop")
}

// auditLineOf returns the line of an entry of the given project.
func auditLineOf(t *testing.T, event, operation, project string) []byte {
	t.Helper()
	entry := state.AuditEntry{
		Event: event, Operation: operation, Kind: "deploy", Project: project, Environment: "production",
		Servers: []string{"web1"}, Services: []string{"web"},
		Account: "deploy", Operator: "ana@laptop", ToolVersion: "1.0.0",
	}
	line, err := entry.Line()
	if err != nil {
		t.Fatalf("encode the entry: got %v, want no error", err)
	}
	return line
}

// stamped returns a line as the script appends it: with the time of the
// constant clock in the place of the zero time.
func stamped(line []byte) string {
	return `{"time":"` + clock + `",` + strings.TrimPrefix(string(line), AuditZeroTime)
}

// filler returns a content of exactly the given size that consists of
// whole lines.
func filler(size int) string {
	if size == 0 {
		return ""
	}
	const line = "an earlier entry, which stands for a line of the audit log....\n"
	content := strings.Repeat(line, size/len(line))
	if rest := size - len(content); rest > 0 {
		content += strings.Repeat("x", rest-1) + "\n"
	}
	return content
}

// operationNumber returns an operation identifier that differs for every
// number.
func operationNumber(n int) string {
	return fmt.Sprintf("%032x", n+1)
}

// A first entry creates the lock file and the audit log, each with the
// mode of a file of the state directory. An entry carries the time on the
// clock of the server in the place of the zero time, and is otherwise the
// line that was sent, byte for byte.
//
// Spec: STA-025, STA-003
func TestAuditLog_Append(t *testing.T) {
	f := bareFixture(t)
	log := AuditLog{Root: f.root}
	runner := fixedClock(t)
	start, end := auditLine(t, state.EventStart, operation), auditLine(t, state.EventEnd, operation)

	if err := log.Append(t.Context(), runner, start); err != nil {
		t.Fatalf("Append of the start entry: got %v, want no error", err)
	}
	if got, _ := f.read(state.AuditFile); got != stamped(start) {
		t.Errorf("audit log: got %q, want %q", got, stamped(start))
	}
	for _, file := range []string{state.AuditFile, state.AuditLockFile} {
		if got := f.mode(file); got != state.FileMode {
			t.Errorf("mode of %s: got %s, want %s", file, got, state.FileMode)
		}
	}

	if err := log.Append(t.Context(), runner, end); err != nil {
		t.Fatalf("Append of the end entry: got %v, want no error", err)
	}
	want := map[string]string{
		state.LocksDir:      "directory",
		state.AuditLockFile: "file:",
		state.AuditFile:     "file:" + stamped(start) + stamped(end),
	}
	if got := f.snapshot(); !mapsEqual(got, want) {
		t.Errorf("state directory: got %q, want %q", got, want)
	}
	if !f.free(state.AuditLockFile) {
		t.Errorf("got an audit lock that is still held, want it free after the script")
	}

	t.Run("time_of_this_machine", func(t *testing.T) {
		f := bareFixture(t)
		before := time.Now().UTC().Truncate(time.Second)
		if err := (AuditLog{Root: f.root}).Append(t.Context(), LocalRunner{Path: os.Getenv("PATH")}, start); err != nil {
			t.Fatalf("Append: got %v, want no error", err)
		}
		content, _ := f.read(state.AuditFile)
		entry, err := state.DecodeAuditEntry(state.AuditFile, []byte(content))
		if err != nil {
			t.Fatalf("decode %q: got %v, want no error", content, err)
		}
		if entry.Time.Before(before) || entry.Time.After(time.Now().Add(time.Second)) || entry.Time.Location() != time.UTC {
			t.Errorf("time: got %s, want the time of the append in UTC, not before %s", entry.Time, before)
		}
		if len(content) != len(start) {
			t.Errorf("got a line of %d bytes, want the %d bytes of the line that was sent", len(content), len(start))
		}
	})
}

func mapsEqual(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for key, value := range want {
		if found, ok := got[key]; !ok || found != value {
			return false
		}
	}
	return true
}

// When the audit log is larger than 1 MiB, the next entry starts a new
// file and the previous file replaces the earlier generation. A file of
// exactly 1 MiB is not larger.
//
// Spec: STA-026
func TestAuditLog_Append_SizeBound(t *testing.T) {
	if MaxAuditFile != 1<<20 {
		t.Fatalf("MaxAuditFile: got %d, want 1 MiB", MaxAuditFile)
	}
	tests := []struct {
		name string
		// size is the size of the audit log before the append, and earlier
		// the content of the earlier generation; empty for none.
		size    int
		earlier string
		moved   bool
	}{
		{name: "no_audit_log", size: 0},
		{name: "one_byte_below_the_bound", size: MaxAuditFile - 1},
		{name: "at_the_bound", size: MaxAuditFile},
		{name: "at_the_bound_with_an_earlier_generation", size: MaxAuditFile, earlier: "the earlier generation\n"},
		{name: "one_byte_above_the_bound", size: MaxAuditFile + 1, moved: true},
		{name: "one_byte_above_the_bound_with_an_earlier_generation", size: MaxAuditFile + 1, earlier: "the earlier generation\n", moved: true},
		// 1.1 MiB, as the case of the requirement states it.
		{name: "at_1.1_MiB", size: 1153434, moved: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			before := filler(tt.size)
			if tt.size > 0 {
				f.write(state.AuditFile, before)
			}
			if tt.earlier != "" {
				f.write(state.EarlierAuditFile, tt.earlier)
			}
			line := auditLine(t, state.EventStart, operation)
			if err := (AuditLog{Root: f.root}).Append(t.Context(), fixedClock(t), line); err != nil {
				t.Fatalf("Append: got %v, want no error", err)
			}

			current, _ := f.read(state.AuditFile)
			earlier, exists := f.read(state.EarlierAuditFile)
			if tt.moved {
				if current != stamped(line) {
					t.Errorf("audit log: got %d bytes, want the new entry only", len(current))
				}
				if earlier != before {
					t.Errorf("earlier generation: got %d bytes, want the %d bytes of the previous file", len(earlier), len(before))
				}
				if got := f.mode(state.AuditFile); got != state.FileMode {
					t.Errorf("mode of the new file: got %s, want %s", got, state.FileMode)
				}
				return
			}
			if current != before+stamped(line) {
				t.Errorf("audit log: got %d bytes, want the %d bytes of before followed by the entry", len(current), len(before))
			}
			if earlier != tt.earlier || exists != (tt.earlier != "") {
				t.Errorf("earlier generation: got %q (exists: %t), want it as before (%q)", earlier, exists, tt.earlier)
			}
		})
	}
}

// Entries of scripts that run at the same moment are whole lines, each
// once, and none is lost when the file changes: with an audit log just
// above the bound, the file changes exactly once, the new file holds all
// entries, and the earlier generation holds the previous content and none
// of them.
//
// Spec: STA-026
func TestAuditLog_Append_ManyWriters(t *testing.T) {
	tests := []struct {
		name    string
		size    int
		writers int
	}{
		{name: "into_one_file", size: 0, writers: 40},
		{name: "after_whole_lines", size: 4000, writers: 20},
		{name: "when_the_file_changes", size: MaxAuditFile + 1, writers: 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			before := filler(tt.size)
			if tt.size > 0 {
				f.write(state.AuditFile, before)
			}
			log := AuditLog{Root: f.root}
			runner := fixedClock(t)

			var want []string
			var writers sync.WaitGroup
			failures := make(chan error, tt.writers)
			for n := range tt.writers {
				// Operations of different projects.
				line := auditLineOf(t, state.EventStart, operationNumber(n), fmt.Sprintf("project-%d", n))
				want = append(want, strings.TrimSuffix(stamped(line), "\n"))
				writers.Go(func() {
					if err := log.Append(t.Context(), runner, line); err != nil {
						failures <- err
					}
				})
			}
			writers.Wait()
			close(failures)
			for err := range failures {
				t.Errorf("Append: got %v, want no error", err)
			}

			current, _ := f.read(state.AuditFile)
			earlier, _ := f.read(state.EarlierAuditFile)
			if tt.size > MaxAuditFile {
				if earlier != before {
					t.Errorf("earlier generation: got %d bytes, want the %d bytes of the previous file and nothing else", len(earlier), len(before))
				}
			} else {
				var kept bool
				if current, kept = strings.CutPrefix(current, before); !kept || earlier != "" {
					t.Errorf("got an audit log without its previous content, or an earlier generation of %d bytes, want one file that was only appended to", len(earlier))
				}
			}
			if !strings.HasSuffix(current, "\n") {
				t.Errorf("audit log: got a last line without its line feed, want whole lines")
			}
			got := strings.Split(strings.TrimSuffix(current, "\n"), "\n")
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("audit log: got %d lines %q, want each of the %d entries as one whole line, once", len(got), got, len(want))
			}
		})
	}
}

// longestLine returns a line of exactly MaxAuditLine bytes.
func longestLine() []byte {
	head := AuditZeroTime + `"event":"start","operation":"` + operation + `","kind":"deploy","services":["`
	tail := `"]}` + "\n"
	return []byte(head + strings.Repeat("a", MaxAuditLine-len(head)-len(tail)) + tail)
}

// Both files together never exceed about 2 MiB, however many entries are
// appended: no file grows beyond the bound by more than one entry, and
// the earlier generation is replaced, not added to. The test starts with
// two files that are as large as appends can leave them, appends entries
// of the greatest size across the change of the file, and adds between
// the rounds, by itself, what some two hundred further entries would add.
//
// Spec: STA-026
func TestAuditLog_Append_BothFilesStayBounded(t *testing.T) {
	const largest = MaxAuditFile + MaxAuditLine
	if limit := 2100 * (1 << 20) / 1000; 2*largest >= limit {
		t.Fatalf("the two largest files have %d bytes, want less than 2.1 MiB (%d bytes)", 2*largest, limit)
	}
	f := bareFixture(t)
	log := AuditLog{Root: f.root}
	runner := LocalRunner{Path: os.Getenv("PATH")}
	line := longestLine()
	f.write(state.EarlierAuditFile, filler(largest))

	appended := 0
	for round := range 3 {
		// The audit log is three entries below the bound.
		current, _ := f.read(state.AuditFile)
		f.write(state.AuditFile, current+filler(MaxAuditFile-3*MaxAuditLine-len(current)))
		changes := 0
		for range 8 {
			previous, _ := f.read(state.AuditFile)
			if err := log.Append(t.Context(), runner, line); err != nil {
				t.Fatalf("round %d: Append: got %v, want no error", round, err)
			}
			appended++
			current, _ := f.read(state.AuditFile)
			earlier, _ := f.read(state.EarlierAuditFile)
			if len(current) > largest || len(earlier) > largest {
				t.Fatalf("round %d: got files of %d and %d bytes, want neither above %d", round, len(current), len(earlier), largest)
			}
			if len(current) < len(previous) {
				changes++
				if earlier != previous {
					t.Errorf("round %d: got an earlier generation of %d bytes, want the previous file of %d bytes", round, len(earlier), len(previous))
				}
			}
		}
		if changes != 1 {
			t.Errorf("round %d: got %d changes of the file, want exactly one", round, changes)
		}
	}
	if appended != 24 {
		t.Errorf("got %d appends, want 24", appended)
	}
}

// An append waits for the audit lock while another process holds it. It
// appends when the lock becomes free within the wait, and changes nothing
// when it does not. The tests send a short wait in place of the 25 seconds
// of every other caller; the text of the script is the same.
func TestAuditLog_Append_LockHeld(t *testing.T) {
	t.Parallel()
	if AuditLockWait != 25*time.Second || AuditLockWait >= Deadline {
		t.Errorf("got a wait of %s, want 25s, which ends before the deadline of a fixed script (%s)", AuditLockWait, Deadline)
	}
	for _, how := range []struct {
		name string
		mode int
	}{
		{name: "exclusively_for_the_whole_wait", mode: syscall.LOCK_EX},
		// A reader of the audit log holds the lock in shared mode.
		{name: "in_shared_mode_for_the_whole_wait", mode: syscall.LOCK_SH},
	} {
		t.Run(how.name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			f.write(state.AuditLockFile, "")
			f.write(state.AuditFile, filler(200))
			f.hold(state.AuditLockFile, how.mode)
			before := f.snapshot()

			start := time.Now()
			err := (AuditLog{Root: f.root, wait: time.Second}).Append(t.Context(), fixedClock(t), auditLine(t, state.EventStart, operation))
			waited := time.Since(start)

			var busy *AuditLockBusyError
			if !errors.As(err, &busy) || busy.File != state.AuditLockFile || busy.Wait != time.Second {
				t.Errorf("Append: got %v, want an AuditLockBusyError for %s after 1s", err, state.AuditLockFile)
			}
			if waited < 900*time.Millisecond || waited > 15*time.Second {
				t.Errorf("waited %s, want about 1 second", waited)
			}
			f.unchanged(before)
		})
	}

	t.Run("until_it_is_released", func(t *testing.T) {
		t.Parallel()
		f := bareFixture(t)
		f.write(state.AuditLockFile, "")
		f.write(state.AuditFile, filler(200))
		release := f.hold(state.AuditLockFile, syscall.LOCK_EX)
		line := auditLine(t, state.EventStart, operation)
		result := make(chan error, 1)
		go func() {
			result <- (AuditLog{Root: f.root, wait: 20 * time.Second}).Append(t.Context(), fixedClock(t), line)
		}()

		// While the lock is held, nothing is appended.
		time.Sleep(300 * time.Millisecond)
		if got, _ := f.read(state.AuditFile); got != filler(200) {
			t.Errorf("audit log while the lock is held: got %d bytes, want it unchanged", len(got))
		}
		release()
		if err := <-result; err != nil {
			t.Fatalf("Append: got %v, want no error", err)
		}
		if got, _ := f.read(state.AuditFile); got != filler(200)+stamped(line) {
			t.Errorf("audit log: got %d bytes, want the entry after the previous content", len(got))
		}
	})
}

// removeLocksDir removes the directory of the lock files, as a state
// directory is that "server setup" has not completed.
func (f *fixture) removeLocksDir() {
	f.t.Helper()
	if err := f.files.RemoveAll(state.LocksDir); err != nil {
		f.t.Fatalf("remove the directory of the lock files: got %v, want no error", err)
	}
}

// sendAudit runs the script that appends with the given values, without
// the checks that Append makes before it starts a script.
func (f *fixture) sendAudit(values ...string) error {
	f.t.Helper()
	framed, err := frame(values...)
	if err != nil {
		f.t.Fatalf("frame the values: got %v, want no error", err)
	}
	return (AuditLog{Root: f.root}).run(f.t.Context(), fixedClock(f.t), framed)
}

// linesOutsideTheirForm returns lines that are not exactly one entry as
// the script takes it.
func linesOutsideTheirForm(t *testing.T) map[string]string {
	t.Helper()
	valid := string(auditLine(t, state.EventStart, operation))
	object := strings.TrimSuffix(valid, "\n")
	body := strings.TrimPrefix(object, AuditZeroTime)
	longest := string(longestLine())
	return map[string]string{
		"empty":                    "",
		"only_a_line_feed":         "\n",
		"no_line_feed":             object,
		"two_lines":                valid + valid,
		"two_line_feeds":           valid + "\n",
		"line_feed_before":         "\n" + valid,
		"line_feed_inside":         AuditZeroTime + `"event":"start",` + "\n" + `"kind":"deploy"}` + "\n",
		"line_feed_in_a_value":     AuditZeroTime + `"event":"start","operator":"ana` + "\n" + `{}"}` + "\n",
		"carriage_return_at_end":   object + "\r\n",
		"carriage_return_inside":   AuditZeroTime + `"event":"start",` + "\r" + `"kind":"deploy"}` + "\n",
		"tab_inside":               AuditZeroTime + `"event":"start",` + "\t" + `"kind":"deploy"}` + "\n",
		"escape_sequence":          AuditZeroTime + `"event":"start","operator":"` + "\x1b[31m" + `"}` + "\n",
		"low_byte":                 AuditZeroTime + `"event":"start","operator":"` + "\x01" + `"}` + "\n",
		"delete_character":         AuditZeroTime + `"event":"start","operator":"` + "\x7f" + `"}` + "\n",
		"another_time":             `{"time":"2026-12-29T14:30:20Z",` + body + "\n",
		"no_time":                  "{" + body + "\n",
		"time_is_not_first":        `{"event":"start","time":"0001-01-01T00:00:00Z"}` + "\n",
		"space_before":             " " + valid,
		"no_object":                "starshift done\n",
		"no_closing_brace":         AuditZeroTime + `"event":"start"` + "\n",
		"text_after_the_object":    object + " x\n",
		"space_after_the_object":   object + " \n",
		"one_byte_too_long":        longest[:len(longest)-3] + `a"]}` + "\n",
		"very_long":                AuditZeroTime + `"event":"start","services":["` + strings.Repeat("a", 100000) + `"]}` + "\n",
		"a_substitution_as_a_line": "$(touch marker)\n",
	}
}

// The script refuses a line that is not exactly one entry: it appends
// nothing and creates nothing, not even the lock file. Append refuses the
// same lines before it starts a script.
//
// Spec: STA-025, SEC-015
func TestAuditLog_Append_RefusesLinesOutsideTheirForm(t *testing.T) {
	f := bareFixture(t)
	f.write(state.AuditFile, filler(200))
	before := f.snapshot()
	for name, line := range linesOutsideTheirForm(t) {
		t.Run(name, func(t *testing.T) {
			var failed *FailedError
			if err := f.sendAudit(f.root, "5", line); !errors.As(err, &failed) || failed.Stage != StageValues {
				t.Errorf("the script: got %v, want a FailedError at the stage %q", err, StageValues)
			}
			var refused *AuditLineError
			err := (AuditLog{Root: f.root}).Append(t.Context(), noRunner{t: t}, []byte(line))
			if !errors.As(err, &refused) {
				t.Fatalf("Append: got %v, want an AuditLineError", err)
			}
			if want := len(line) > MaxAuditLine; (refused.Reason == LineLong) != want {
				t.Errorf("Append: got the reason %q for a line of %d bytes, want %q only above %d bytes", refused.Reason, len(line), LineLong, MaxAuditLine)
			}
			if len(line) > 8 && strings.Contains(err.Error(), line[:8]) {
				t.Errorf("Append: got the message %q, want none that repeats the line", err)
			}
		})
	}
	f.unchanged(before)

	t.Run("nul_byte", func(t *testing.T) {
		line := AuditZeroTime + `"event":"start","operator":"` + "\x00" + `"}` + "\n"
		var refused *AuditLineError
		if err := (AuditLog{Root: f.root}).Append(t.Context(), noRunner{t: t}, []byte(line)); !errors.As(err, &refused) {
			t.Errorf("Append: got %v, want an AuditLineError", err)
		}
		var value *ValueError
		if err := (AuditLog{Root: "/var\x00"}).Append(t.Context(), noRunner{t: t}, auditLine(t, state.EventStart, operation)); !errors.As(err, &value) {
			t.Errorf("Append with a NUL byte in the state directory: got %v, want a ValueError", err)
		}
	})
}

// A line that holds what a shell would act on, bytes that are no valid
// text and the greatest length is appended byte for byte, and nothing
// else happens.
//
// Spec: SEC-015, HST-036
func TestAuditLog_Append_HostileContent(t *testing.T) {
	f := bareFixture(t)
	log := AuditLog{Root: f.root}
	runner := fixedClock(t)
	hostile := []string{
		`$(touch marker)`, "`touch marker`", `a; touch marker`, `a && touch marker &`, `a | touch marker`,
		`a > marker < marker`, `* ? [a-z] {a,b} ~`, `$HOME ${PATH} $0 $1 $$`, `$((1+1)) a[$(touch marker)]`,
		`a\\b\\\\c`, `\\n\\t\\0\\x41`, `%s %d %n %%`, `# a`, `!! !$`, `'"'"'`, `\"`, `-rf`, `--help`,
		"\xff\xfe\x80\xc0", "caf\xc3", `{ main; exit 70; }`, `finish() { touch marker; }; finish`, `}`, `{"time":"0001-01-01T00:00:00Z",`,
	}
	var want strings.Builder
	for n, value := range hostile {
		line := []byte(AuditZeroTime + `"event":"start","operation":"` + operationNumber(n) + `","kind":"deploy","operator":"` + value + `"}` + "\n")
		if err := log.Append(t.Context(), runner, line); err != nil {
			t.Fatalf("Append of %q: got %v, want no error", value, err)
		}
		want.WriteString(stamped(line))
	}
	longest := longestLine()
	if err := log.Append(t.Context(), runner, longest); err != nil {
		t.Fatalf("Append of a line of %d bytes: got %v, want no error", len(longest), err)
	}
	want.WriteString(stamped(longest))

	if got, _ := f.read(state.AuditFile); got != want.String() {
		t.Errorf("audit log: got %q, want every line as it was sent: %q", got, want.String())
	}
	for found := range f.snapshot() {
		if !slices.Contains([]string{state.LocksDir, state.AuditLockFile, state.AuditFile}, found) {
			t.Errorf("got the entry %q in the state directory, want only the lock file and the audit log", found)
		}
	}
}

// Spec: SEC-015, SEC-018, STA-002
func TestAuditScripts_RefuseValuesOutsideTheirForm(t *testing.T) {
	f := bareFixture(t)
	f.write(state.AuditLockFile, "")
	f.write(state.AuditFile, filler(200))
	f.write(state.VersionFile, "{\"format\": 1}\n")
	if err := os.Symlink(f.root, f.root+"-link"); err != nil {
		t.Fatalf("create a symbolic link: got %v, want no error", err)
	}
	t.Cleanup(func() {
		if err := os.Remove(f.root + "-link"); err != nil {
			t.Errorf("remove the symbolic link: got %v, want no error", err)
		}
	})
	line := string(auditLine(t, state.EventStart, operation))
	before := f.snapshot()

	roots := map[string]string{
		"relative":                "relative/root",
		"empty":                   "",
		"missing":                 f.root + "/missing",
		"a_file":                  f.root + "/VERSION",
		"a_symbolic_link":         f.root + "-link",
		"with_a_slash_at_end":     f.root + "/",
		"the_root_directory":      "/",
		"an_option":               "-P",
		"a_substitution":          "$(touch marker)",
		"with_a_line_feed_at_end": f.root + "\n",
	}
	for name, root := range roots {
		t.Run("root_"+name, func(t *testing.T) {
			var refused *RefusedError
			if err := f.sendAudit(root, "5", line); !errors.As(err, &refused) || refused.Reason != RefusedRoot || refused.Path != f.root {
				t.Errorf("append: got %v, want a RefusedError for the state directory", err)
			}
			_, err := f.readAudit(root, "5")
			if !errors.As(err, &refused) || refused.Reason != RefusedRoot {
				t.Errorf("read: got %v, want a RefusedError for the state directory", err)
			}
		})
	}
	waits := map[string]string{
		"empty": "", "zero": "0", "with_a_leading_zero": "05", "with_three_digits": "100", "negative": "-1",
		"with_a_fraction": "1.5", "an_option": "-n", "an_expression": "a[$(touch marker)]", "with_a_space": "5 ",
	}
	for name, wait := range waits {
		t.Run("wait_"+name, func(t *testing.T) {
			var failed *FailedError
			if err := f.sendAudit(f.root, wait, line); !errors.As(err, &failed) || failed.Stage != StageValues {
				t.Errorf("append: got %v, want a FailedError at the stage %q", err, StageValues)
			}
			_, err := f.readAudit(f.root, wait)
			if !errors.As(err, &failed) || failed.Stage != StageValues {
				t.Errorf("read: got %v, want a FailedError at the stage %q", err, StageValues)
			}
		})
	}
	t.Run("a_value_is_missing", func(t *testing.T) {
		var failed *FailedError
		if err := f.sendAudit(f.root, "5"); !errors.As(err, &failed) || failed.Stage != StageValues {
			t.Errorf("append: got %v, want a FailedError at the stage %q", err, StageValues)
		}
		if _, err := f.readAudit(f.root); !errors.As(err, &failed) || failed.Stage != StageValues {
			t.Errorf("read: got %v, want a FailedError at the stage %q", err, StageValues)
		}
	})
	f.unchanged(before)
}

// The script appends only to a state directory that is set up and to
// files that are regular files: a missing directory of the lock files, a
// symbolic link and a directory in the place of a file are refused, and
// nothing is changed.
//
// Spec: SEC-018, STA-002
func TestAuditLog_Append_RefusesPathsThatAreNotSafe(t *testing.T) {
	link := func(target, name string) func(f *fixture) {
		return func(f *fixture) {
			if err := f.files.Symlink(target, name); err != nil {
				f.t.Fatalf("create a symbolic link: got %v, want no error", err)
			}
		}
	}
	tests := []struct {
		name    string
		prepare func(f *fixture)
		// noLock is true for a case that has no directory of the lock files.
		noLock bool
		path   string
		reason string
	}{
		{name: "no_directory_of_the_lock_files", prepare: func(f *fixture) { f.removeLocksDir() }, noLock: true, path: state.LocksDir, reason: RefusedSetup},
		{
			name: "directory_of_the_lock_files_is_a_symbolic_link", noLock: true, path: state.LocksDir, reason: RefusedSetup,
			prepare: func(f *fixture) {
				f.removeLocksDir()
				f.mkdir("real")
				link("real", state.LocksDir)(f)
			},
		},
		{
			name: "directory_of_the_lock_files_is_a_file", noLock: true, path: state.LocksDir, reason: RefusedSetup,
			prepare: func(f *fixture) {
				f.removeLocksDir()
				f.write(state.LocksDir, "")
			},
		},
		{
			name: "lock_file_is_a_symbolic_link", noLock: true, path: state.AuditLockFile, reason: RefusedFile,
			prepare: func(f *fixture) {
				f.write("elsewhere", "")
				link("../elsewhere", state.AuditLockFile)(f)
			},
		},
		{
			name: "lock_file_is_a_dangling_symbolic_link", noLock: true, path: state.AuditLockFile, reason: RefusedFile,
			prepare: link("../created", state.AuditLockFile),
		},
		{name: "lock_file_is_a_directory", prepare: func(f *fixture) { f.mkdir(state.AuditLockFile) }, noLock: true, path: state.AuditLockFile, reason: RefusedFile},
		{
			name: "audit_log_is_a_symbolic_link", path: state.AuditFile, reason: RefusedFile,
			prepare: func(f *fixture) {
				f.write("elsewhere", "content\n")
				link("elsewhere", state.AuditFile)(f)
			},
		},
		{name: "audit_log_is_a_dangling_symbolic_link", prepare: link("created", state.AuditFile), path: state.AuditFile, reason: RefusedFile},
		{name: "audit_log_is_a_directory", prepare: func(f *fixture) { f.mkdir(state.AuditFile) }, path: state.AuditFile, reason: RefusedFile},
		{
			name: "earlier_generation_is_a_symbolic_link", path: state.EarlierAuditFile, reason: RefusedFile,
			prepare: func(f *fixture) {
				f.write(state.AuditFile, filler(MaxAuditFile+1))
				f.write("elsewhere", "content\n")
				link("elsewhere", state.EarlierAuditFile)(f)
			},
		},
		{
			name: "earlier_generation_is_a_directory", path: state.EarlierAuditFile, reason: RefusedFile,
			prepare: func(f *fixture) {
				f.write(state.AuditFile, filler(MaxAuditFile+1))
				f.mkdir(state.EarlierAuditFile)
			},
		},
		{
			name: "earlier_generation_is_a_directory_while_no_change_is_due", path: state.EarlierAuditFile, reason: RefusedFile,
			prepare: func(f *fixture) { f.mkdir(state.EarlierAuditFile) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := bareFixture(t)
			if !tt.noLock {
				f.write(state.AuditLockFile, "")
			}
			tt.prepare(f)
			before := f.snapshot()
			err := (AuditLog{Root: f.root}).Append(t.Context(), fixedClock(t), auditLine(t, state.EventStart, operation))
			var refused *RefusedError
			if !errors.As(err, &refused) || refused.Path != tt.path || refused.Reason != tt.reason {
				t.Errorf("Append: got %v, want a RefusedError for %q with the reason %q", err, tt.path, tt.reason)
			}
			f.unchanged(before)
		})
	}

	t.Run("no_state_directory", func(t *testing.T) {
		f := bareFixture(t)
		log := AuditLog{Root: f.root + "/missing"}
		var refused *RefusedError
		if err := log.Append(t.Context(), fixedClock(t), auditLine(t, state.EventStart, operation)); !errors.As(err, &refused) || refused.Path != log.Root || refused.Reason != RefusedRoot {
			t.Errorf("Append: got %v, want a RefusedError for the state directory", err)
		}
		if _, exists := f.read("missing"); exists {
			t.Errorf("got the state directory created, want only \"server setup\" to create it")
		}
	})
}

// An audit log that does not end with a line feed holds what an
// interrupted append or a change by hand left. The next entry is a line of
// its own after it, and no byte that the file held is changed.
//
// Spec: STA-026, STA-005
func TestAuditLog_Append_AfterAnInterruptedAppend(t *testing.T) {
	whole := stamped(auditLine(t, state.EventEnd, otherOperation))
	tests := []struct {
		name string
		left string
		// lead is what the script writes before the entry.
		lead string
	}{
		{name: "whole_lines", left: whole, lead: ""},
		{name: "half_an_entry", left: whole[:60], lead: "\n"},
		{name: "a_line_and_half_an_entry", left: whole + whole[:60], lead: "\n"},
		{name: "an_entry_without_its_line_feed", left: strings.TrimSuffix(whole, "\n"), lead: "\n"},
		{name: "one_byte", left: "{", lead: "\n"},
		{name: "nul_bytes", left: whole + "\x00\x00\x00", lead: "\n"},
		{name: "a_carriage_return", left: whole[:60] + "\r", lead: "\n"},
		{name: "a_space", left: whole + " ", lead: "\n"},
		{name: "only_line_feeds", left: "\n\n", lead: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := bareFixture(t)
			f.write(state.AuditFile, tt.left)
			line := auditLine(t, state.EventStart, operation)
			if err := (AuditLog{Root: f.root}).Append(t.Context(), fixedClock(t), line); err != nil {
				t.Fatalf("Append: got %v, want no error", err)
			}
			want := tt.left + tt.lead + stamped(line)
			if got, _ := f.read(state.AuditFile); got != want {
				t.Errorf("audit log: got %q, want %q", got, want)
			}
		})
	}
}

// blocked is a runner whose scripts stop at one utility, and the means to
// wait for that point. The test kills the script there by cancelling its
// context: nothing else can stop a script between two of its commands.
type blocked struct {
	t         *testing.T
	runner    LocalRunner
	directory string
}

// blockAt returns a runner on whose search path a program that never ends
// takes the place of the named utility. Its date is that of fixedClock.
func blockAt(t *testing.T, utility string) *blocked {
	t.Helper()
	directory := standIn(t, utility, "#!/bin/sh\n: >\"${0%/*}/reached\"\nexec sleep 600\n")
	path := searchPath(directory, standIn(t, "date", "#!/bin/sh\necho "+clock+"\n"))
	return &blocked{t: t, runner: LocalRunner{Path: path}, directory: directory}
}

// wait returns when a script has reached the utility at which it stops.
func (b *blocked) wait() {
	b.t.Helper()
	await(b.t, "script at the utility at which it stops", func() bool {
		_, err := os.Stat(b.directory + "/reached")
		return err == nil
	})
}

// A script that is killed leaves the audit log with every byte that it
// held and with whole lines only, at whatever utility it is killed: the
// entry is either absent or one whole line. The kernel frees the audit
// lock, and the next append succeeds.
//
// Spec: STA-026, SEC-025
func TestAuditLog_Append_Killed(t *testing.T) {
	t.Parallel()
	small, large := filler(300), filler(MaxAuditFile+1)
	first, second := auditLine(t, state.EventStart, operation), auditLine(t, state.EventEnd, operation)
	tests := []struct {
		name    string
		utility string
		// noLockFile is true for a state directory without the lock file.
		noLockFile bool
		before     string
		// current and earlier are the two files at the kill, and after the
		// next append.
		current, earlier         string
		nextCurrent, nextEarlier string
	}{
		{
			name: "while_it_creates_the_lock_file", utility: "sync", noLockFile: true, before: small,
			current: small, nextCurrent: small + stamped(second),
		},
		{
			name: "while_it_waits_for_the_lock", utility: "flock", before: small,
			current: small, nextCurrent: small + stamped(second),
		},
		{
			name: "while_it_reads_the_size", utility: "wc", before: small,
			current: small, nextCurrent: small + stamped(second),
		},
		{
			name: "at_the_change_of_the_file", utility: "mv", before: large,
			current: large, nextCurrent: stamped(second), nextEarlier: large,
		},
		{
			name: "between_the_change_of_the_file_and_the_entry", utility: "date", before: large,
			earlier: large, nextCurrent: stamped(second), nextEarlier: large,
		},
		{
			name: "while_it_reads_the_last_byte", utility: "tail", before: small,
			current: small, nextCurrent: small + stamped(second),
		},
		{
			name: "before_the_entry", utility: "date", before: small,
			current: small, nextCurrent: small + stamped(second),
		},
		{
			name: "between_the_entry_and_the_flush", utility: "sync", before: small,
			current: small + stamped(first), nextCurrent: small + stamped(first) + stamped(second),
		},
		{
			name: "between_the_first_entry_of_a_file_and_the_flush", utility: "sync", before: large,
			current: stamped(first), earlier: large, nextCurrent: stamped(first) + stamped(second), nextEarlier: large,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			if !tt.noLockFile {
				f.write(state.AuditLockFile, "")
			}
			f.write(state.AuditFile, tt.before)
			log := AuditLog{Root: f.root}
			stopped := blockAt(t, tt.utility)
			ctx, kill := context.WithCancel(t.Context())
			defer kill()
			result := make(chan error, 1)
			go func() { result <- log.Append(ctx, stopped.runner, first) }()
			stopped.wait()
			kill()
			if err := <-result; !errors.Is(err, context.Canceled) {
				t.Errorf("Append: got %v, want the error of the cancelled context", err)
			}

			check := func(when, current, earlier string) {
				t.Helper()
				if got, _ := f.read(state.AuditFile); got != current {
					t.Errorf("%s: got an audit log of %d bytes that ends with %q, want %d bytes", when, len(got), got[max(0, len(got)-80):], len(current))
				}
				if got, _ := f.read(state.EarlierAuditFile); got != earlier {
					t.Errorf("%s: got an earlier generation of %d bytes, want %d bytes", when, len(got), len(earlier))
				}
			}
			check("after the kill", tt.current, tt.earlier)
			if _, exists := f.read(state.AuditLockFile); exists {
				await(t, "free audit lock after the kill", func() bool { return f.free(state.AuditLockFile) })
			}

			if err := log.Append(t.Context(), fixedClock(t), second); err != nil {
				t.Fatalf("the next Append: got %v, want no error", err)
			}
			check("after the next append", tt.nextCurrent, tt.nextEarlier)
		})
	}
}

// The scripts of the audit log run with Bash, flock and the utilities
// that their texts state on the search path, and with nothing else.
//
// Spec: HST-037
func TestAuditScripts_NeedOnlyTheStatedUtilities(t *testing.T) {
	f := bareFixture(t)
	previous := filler(MaxAuditFile + 1)
	f.write(state.AuditFile, previous)
	log := AuditLog{Root: f.root}
	appending := LocalRunner{Path: toolDir(t, "bash", "flock", "wc", "tail", "date", "mv", "sync")}
	reading := LocalRunner{Path: toolDir(t, "bash", "flock", "wc", "head")}

	// The first append creates the lock file and changes the file, and the
	// second one reads the last byte.
	for _, event := range []string{state.EventStart, state.EventEnd} {
		if err := log.Append(t.Context(), appending, auditLine(t, event, operation)); err != nil {
			t.Fatalf("Append of the %s entry: got %v, want no error", event, err)
		}
	}
	content, err := log.Read(t.Context(), reading)
	if err != nil {
		t.Fatalf("Read: got %v, want no error", err)
	}
	if string(content.Earlier) != previous || strings.Count(string(content.Current), "\n") != 2 {
		t.Errorf("Read: got %d and %d bytes, want the previous file and two entries", len(content.Earlier), len(content.Current))
	}
}

// A flock that fails, that is missing or that reports a held lock never
// makes the script append: only the granted lock does.
func TestAuditLog_Append_FlockThatFails(t *testing.T) {
	tests := []struct {
		name string
		// flock is the text of the stand-in; empty for a search path
		// without flock.
		flock string
		// want is the stage of a FailedError, or "busy".
		want string
	}{
		{name: "always_status_1", flock: "#!/bin/sh\nexit 1\n", want: StageLock},
		{name: "always_a_usage_error", flock: "#!/bin/sh\nexit 64\n", want: StageLock},
		{name: "always_the_status_of_a_held_lock", flock: "#!/bin/sh\nexit 90\n", want: "busy"},
		{name: "killed_by_a_signal", flock: "#!/bin/sh\nkill -KILL $$\n", want: StageLock},
		{name: "missing", want: StageLock},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := bareFixture(t)
			f.write(state.AuditLockFile, "")
			f.write(state.AuditFile, filler(MaxAuditFile+1))
			path := toolDir(t, "bash", "wc", "tail", "date", "mv", "sync")
			if tt.flock != "" {
				path = searchPath(standIn(t, "flock", tt.flock))
			}
			before := f.snapshot()
			err := (AuditLog{Root: f.root}).Append(t.Context(), LocalRunner{Path: path}, auditLine(t, state.EventStart, operation))
			var failed *FailedError
			var busy *AuditLockBusyError
			got := "no error"
			switch {
			case errors.As(err, &failed):
				got = failed.Stage
			case errors.As(err, &busy):
				got = "busy"
			}
			if got != tt.want {
				t.Errorf("Append: got %s (%v), want %s", got, err, tt.want)
			}
			f.unchanged(before)
		})
	}
}

// A utility that fails ends the script with the stage of the failure, and
// the audit log keeps every byte.
func TestAuditLog_Append_UtilityThatFails(t *testing.T) {
	tests := []struct {
		utility string
		text    string
		size    int
		want    string
	}{
		{utility: "wc", text: "#!/bin/sh\nexit 1\n", size: 300, want: StageRead},
		{utility: "wc", text: "#!/bin/sh\necho many\n", size: 300, want: StageRead},
		{utility: "wc", text: "#!/bin/sh\necho 0300\n", size: 300, want: StageRead},
		{utility: "tail", text: "#!/bin/sh\nexit 1\n", size: 300, want: StageRead},
		{utility: "mv", text: "#!/bin/sh\nexit 1\n", size: MaxAuditFile + 1, want: StageRename},
		{utility: "date", text: "#!/bin/sh\nexit 1\n", size: 300, want: StageClock},
		{utility: "date", text: "#!/bin/sh\necho now\n", size: 300, want: StageClock},
		{utility: "date", text: "#!/bin/sh\necho '2031-02-03 04:05:06'\n", size: 300, want: StageClock},
		{utility: "date", text: "#!/bin/sh\necho '2031-02-03T04:05:06Z\",\"event\":\"end'\n", size: 300, want: StageClock},
		{utility: "date", text: "#!/bin/sh\nprintf '2031-02-03T04:05:06Z\\n2031-02-03T04:05:06Z\\n'\n", size: 300, want: StageClock},
	}
	for n, tt := range tests {
		t.Run(strconv.Itoa(n)+"_"+tt.utility, func(t *testing.T) {
			f := bareFixture(t)
			f.write(state.AuditLockFile, "")
			f.write(state.AuditFile, filler(tt.size))
			before := f.snapshot()
			runner := LocalRunner{Path: searchPath(standIn(t, tt.utility, tt.text))}
			err := (AuditLog{Root: f.root}).Append(t.Context(), runner, auditLine(t, state.EventStart, operation))
			var failed *FailedError
			if !errors.As(err, &failed) || failed.Stage != tt.want {
				t.Errorf("Append: got %v, want a FailedError at the stage %q", err, tt.want)
			}
			f.unchanged(before)
			if !f.free(state.AuditLockFile) {
				t.Errorf("got an audit lock that is still held, want it free after the script")
			}
		})
	}

	// A flush that fails leaves the entry in the audit log: it is in place
	// and may not be durable.
	t.Run("sync", func(t *testing.T) {
		f := bareFixture(t)
		f.write(state.AuditLockFile, "")
		runner := LocalRunner{Path: searchPath(standIn(t, "sync", "#!/bin/sh\nexit 1\n"), standIn(t, "date", "#!/bin/sh\necho "+clock+"\n"))}
		line := auditLine(t, state.EventStart, operation)
		err := (AuditLog{Root: f.root}).Append(t.Context(), runner, line)
		var failed *FailedError
		if !errors.As(err, &failed) || failed.Stage != StageFlush {
			t.Errorf("Append: got %v, want a FailedError at the stage %q", err, StageFlush)
		}
		if got, _ := f.read(state.AuditFile); got != stamped(line) {
			t.Errorf("audit log: got %q, want the entry in place", got)
		}
	})
}

// appendStatement is the command of the text that appends an entry.
const appendStatement = `printf '%s' "${lead}{\"time\":\"$stamp\",$body"$'\n' >>"$log"`

// The command that appends an entry hands a line of the greatest size to
// the kernel with one write. The test runs the command of the text with a
// pipe in the place of the audit log: one write of at most 4096 bytes
// arrives in a pipe as a whole, so a line that a reader of the pipe
// receives in parts was written in parts.
//
// Spec: STA-026
func TestAuditAppend_OneWrite(t *testing.T) {
	scripttest.Require(t)
	if !strings.Contains(auditAppendText, "\tif ! "+appendStatement+"; then\n") {
		t.Fatalf("got a text without the command %q, want the test to run the command of the text", appendStatement)
	}
	appending := Script{name: "test-append", text: prelude + `
main() {
	local lead='' stamp body log
	read_value stamp
	read_value body
	read_value log
	` + appendStatement + ` || exit 1
	exit 0
}
` + epilogue}
	body := strings.TrimSuffix(strings.TrimPrefix(string(longestLine()), AuditZeroTime), "\n")

	for attempt := range 10 {
		pipe := t.TempDir() + "/pipe"
		if err := syscall.Mkfifo(pipe, 0o600); err != nil {
			t.Fatalf("create the pipe: got %v, want no error", err)
		}
		// The test holds both ends of the pipe, so that neither its reader
		// nor the shell waits for the other end. The reader waits in its
		// read before the shell writes, and ends when it has the line or
		// when its time has passed.
		reader, err := os.OpenFile(pipe, os.O_RDWR, 0) //nolint:gosec // the pipe of this test, in its temporary directory
		if err != nil {
			t.Fatalf("open the pipe: got %v, want no error", err)
		}
		if err := reader.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
			t.Fatalf("limit the time of the reader: got %v, want no error", err)
		}
		reads := make(chan []int, 1)
		go func() {
			var sizes []int
			buffer := make([]byte, 16*MaxAuditLine)
			for total := 0; total < MaxAuditLine; {
				n, err := reader.Read(buffer)
				if n > 0 {
					sizes = append(sizes, n)
					total += n
				}
				if err != nil {
					break
				}
			}
			reads <- sizes
		}()

		values, err := frame(clock, body, pipe)
		if err != nil {
			t.Fatalf("frame the values: got %v, want no error", err)
		}
		out, err := LocalRunner{Path: os.Getenv("PATH")}.Run(t.Context(), appending, values)
		sizes := <-reads
		if closeErr := reader.Close(); closeErr != nil {
			t.Errorf("close the pipe: got %v, want no error", closeErr)
		}
		if err != nil || out.Status != 0 {
			t.Fatalf("attempt %d: got status %d, %q and %v, want the line written", attempt, out.Status, out.Stderr, err)
		}
		if len(sizes) != 1 || sizes[0] != MaxAuditLine {
			t.Fatalf("attempt %d: got reads of %v bytes, want one read of %d bytes: the line is written with one write", attempt, sizes, MaxAuditLine)
		}
	}
}

// The texts hold the names of the layout and the bounds of the package.
//
// Spec: STA-026, HST-036
func TestAuditScripts_Texts(t *testing.T) {
	if auditLockFile != state.AuditLockFile || auditFile != state.AuditFile || auditEarlierFile != state.EarlierAuditFile {
		t.Errorf("got the files %q, %q and %q, want those of the layout", auditLockFile, auditFile, auditEarlierFile)
	}
	names := "local lock=./" + state.AuditLockFile + " log=./" + state.AuditFile + " earlier=./" + state.EarlierAuditFile + "\n"
	tests := []struct {
		script Script
		name   string
		holds  []string
	}{
		{script: AuditAppend(), name: "audit-append", holds: []string{
			names,
			"if [[ ${#line} -gt " + strconv.Itoa(MaxAuditLine) + " ]]; then",
			"if [[ ${line:0:" + strconv.Itoa(len(AuditZeroTime)) + "} != '" + AuditZeroTime + "' ]]; then",
			"body=${line:" + strconv.Itoa(len(AuditZeroTime)) + "}",
			"if [[ $size -gt " + strconv.Itoa(MaxAuditFile) + " ]]; then",
			"flock -x -w \"$wait\" -E 90 9",
		}},
		{script: AuditRead(), name: "audit-read", holds: []string{
			names,
			"if [[ $first -gt " + strconv.Itoa(MaxAuditRead) + " ]]; then\n\t\tfirst=" + strconv.Itoa(MaxAuditRead) + "\n",
			"if [[ $second -gt " + strconv.Itoa(MaxAuditRead) + " ]]; then\n\t\tsecond=" + strconv.Itoa(MaxAuditRead) + "\n",
			"flock -s -w \"$wait\" -E 90 9",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.script.Name() != tt.name || !slices.ContainsFunc(Scripts(), func(s Script) bool { return s == tt.script }) {
				t.Errorf("got the name %q, want %q for a script that Scripts returns", tt.script.Name(), tt.name)
			}
			for _, want := range tt.holds {
				if !strings.Contains(tt.script.Text(), want) {
					t.Errorf("text: got none of %q, want it", want)
				}
			}
			// The script that reads changes nothing: it starts no program
			// that writes a file.
			if tt.name == "audit-read" {
				for _, never := range []string{"mv ", "sync ", "rm ", "mkdir ", "chmod ", ">>", "umask 0117"} {
					if strings.Contains(strings.TrimPrefix(tt.script.Text(), prelude), never) {
						t.Errorf("text: got %q, want nothing that changes a file", never)
					}
				}
			}
		})
	}
	// The zero time is the first member of the line of an entry.
	if line := auditLine(t, state.EventStart, operation); !strings.HasPrefix(string(line), AuditZeroTime) {
		t.Errorf("got the line %q of an entry with the zero time, want it to start with %q", line, AuditZeroTime)
	}
	if got := (AuditLog{Root: "/var/lib/starshift"}).seconds(); got != "25" {
		t.Errorf("seconds to wait for the audit lock: got %q, want %q", got, "25")
	}
}
