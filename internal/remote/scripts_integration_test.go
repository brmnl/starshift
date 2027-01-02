//go:build integration

package remote

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// hostileValues are values that a shell would act on if a script used
// them outside a quoted expansion, and bytes that a careless transfer
// would change. They are the values of the local tests of package script.
// None holds a NUL byte or a slash, and none starts with a dot.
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

// allBytes returns content of the given size that holds every byte.
func allBytes(size int) string {
	content := make([]byte, size)
	for i := range content {
		content[i] = byte(i)
	}
	return string(content)
}

// noMarker fails the test when a value was run as a command somewhere on
// the server.
func (p *place) noMarker(ctx context.Context) {
	p.t.Helper()
	if found, status := probe(ctx, p.t, p.connection, markersProbe, framed(p.root)); status != 0 || found != "" {
		p.t.Errorf("%s: files named marker: got %q with the status %d, want none: no value is run as a command", p.name, found, status)
	}
}

// Every byte of a value arrives on the server as it was sent: the session
// has no terminal, and neither the client nor the SSH service nor the
// login shell of the account changes what follows the constant command.
//
// Spec: HST-036, SEC-015
func (w *world) testValues(t *testing.T) {
	t.Parallel()
	ctx := within(t, 2*time.Minute)
	s := w.newSite(t, w.direct(web1, 0))
	p := newPlace(ctx, t, s, web1)

	hostile := hostileValues()
	hostile["slash"] = "/etc/passwd /../.. //"
	hostile["empty"] = ""
	names := slices.Sorted(maps.Keys(hostile))
	values := []string{strconv.Itoa(len(names))}
	var want strings.Builder
	for _, name := range names {
		values = append(values, hostile[name])
		want.WriteString(hostile[name] + "\x00")
	}
	got, status := probe(ctx, t, p.connection, echoProbe, framed(values...))
	if status != 0 || got != want.String() {
		t.Errorf("values that the server read: got the status %d and %q, want the status 0 and %q", status, got, want.String())
	}
	p.noMarker(ctx)
}

// Spec: HST-036, STA-003
func (w *world) testChanges(t *testing.T) {
	t.Parallel()
	ctx := within(t, 3*time.Minute)
	s := w.newSite(t, w.direct(web1, 0))
	p := newPlace(ctx, t, s, web1)
	request := requestOf(t, newOperation(t))
	namespace := request.Namespace
	set := take(ctx, t, request, p.server())
	guard := set.Guards()[0]

	services := namespace.ServicesDir()
	if err := guard.MakeDir(ctx, services); err != nil {
		t.Fatalf("MakeDir %s: got %v, want no error", services, err)
	}
	// A directory that exists is left as it is.
	if err := guard.MakeDir(ctx, services); err != nil {
		t.Errorf("second MakeDir %s: got %v, want no error", services, err)
	}

	files := []struct {
		name    string
		path    string
		before  string
		content string
	}{
		{name: "new_file", path: services + "/web.json", content: "{\"format\": 1}\n"},
		{name: "replaced_file", path: services + "/worker.json", before: "old content, longer than the new one", content: "new"},
		{name: "replaced_by_longer", path: services + "/api.json", before: "old", content: strings.Repeat("new ", 5000)},
		{name: "empty_content", path: services + "/empty.json", before: "old", content: ""},
		{name: "no_line_feed_at_the_end", path: services + "/cut.json", content: "no line feed"},
		{name: "only_line_feeds", path: services + "/blank.json", content: "\n\n\n"},
		{name: "every_byte", path: services + "/binary.json", content: allBytes(70000)},
		{name: "larger_than_a_pipe", path: services + "/large.json", content: allBytes(3 << 20)},
		{name: "shell_syntax", path: services + "/shell.json", content: "$(touch marker); `touch marker`\n'\"\\\n-rf\n"},
	}
	want := map[string]entry{}
	for _, tt := range files {
		t.Run(tt.name, func(t *testing.T) {
			if tt.before != "" {
				if err := guard.WriteFile(ctx, tt.path, []byte(tt.before)); err != nil {
					t.Fatalf("first WriteFile: got %v, want no error", err)
				}
				if got, _ := p.read(ctx, tt.path); got != tt.before {
					t.Errorf("content after the first write: got %d bytes, want the %d bytes written", len(got), len(tt.before))
				}
			}
			if err := guard.WriteFile(ctx, tt.path, []byte(tt.content)); err != nil {
				t.Fatalf("WriteFile: got %v, want no error", err)
			}
			if got, exists := p.read(ctx, tt.path); !exists || got != tt.content {
				t.Errorf("content: got %d bytes (exists: %t), want the %d bytes written", len(got), exists, len(tt.content))
			}
		})
		want[tt.path] = entry{kind: "file", mode: "660", content: tt.content}
	}

	// A deletion, also of a file that is missing.
	removed := services + "/removed.json"
	if err := guard.WriteFile(ctx, removed, []byte("content")); err != nil {
		t.Fatalf("WriteFile %s: got %v, want no error", removed, err)
	}
	for _, attempt := range []string{"first", "second"} {
		if err := guard.RemoveFile(ctx, removed); err != nil {
			t.Errorf("%s RemoveFile %s: got %v, want no error", attempt, removed, err)
		}
	}
	if _, exists := p.read(ctx, removed); exists {
		t.Errorf("%s: got the file after RemoveFile, want it deleted", removed)
	}

	// The ingress configuration is changed under the server-wide lock and
	// has modes of its own.
	if err := guard.WriteFile(ctx, state.LiveFile, []byte("# starshift generation 1\n")); err == nil {
		t.Errorf("WriteFile %s without the server-wide lock: got no error, want a refusal", state.LiveFile)
	}
	if err := guard.TakeServerWide(ctx); err != nil {
		t.Fatalf("TakeServerWide: got %v, want the lock", err)
	}
	generation := state.Generation(1)
	if err := guard.MakeDir(ctx, generation.SitesDir()); err != nil {
		t.Fatalf("MakeDir %s: got %v, want no error", generation.SitesDir(), err)
	}
	if err := guard.WriteFile(ctx, state.LiveFile, []byte("# starshift generation 1\n")); err != nil {
		t.Fatalf("WriteFile %s: got %v, want no error", state.LiveFile, err)
	}
	want[state.LiveFile] = entry{kind: "file", mode: "664", content: "# starshift generation 1\n"}
	if err := guard.ReleaseServerWide(ctx); err != nil {
		t.Errorf("ReleaseServerWide: got %v, want no error", err)
	}

	lockFiles := namespace.Lock()
	server := state.ServerLock()
	directory := entry{kind: "directory", mode: "2770"}
	ingress := entry{kind: "directory", mode: "2775"}
	empty := entry{kind: "file", mode: "660"}
	maps.Copy(want, map[string]entry{
		state.LocksDir:              directory,
		state.LocksDir + "/shop":    directory,
		namespace.LockDir():         directory,
		lockFiles.File:              empty,
		lockFiles.StepFile:          empty,
		server.File:                 empty,
		server.StepFile:             empty,
		server.HolderFile:           empty,
		state.ProjectsDir:           directory,
		state.ProjectsDir + "/shop": directory,
		namespace.Dir():             directory,
		services:                    directory,
		lockFiles.HolderFile:        {kind: "file", mode: "660", content: holderOf(request.Operation)},
		state.IngressDir:            ingress,
		state.GenerationsDir:        ingress,
		generation.Dir():            ingress,
		generation.SitesDir():       ingress,
	})

	// Nothing else is left: no temporary file, and no file with a mode
	// that permits execution.
	got := p.snapshot(ctx)
	for path, e := range want {
		if found, exists := got[path]; !exists || found != e {
			t.Errorf("%q: got the kind %q, the mode %s and %d bytes (exists: %t), want the kind %q, the mode %s and %d bytes",
				path, found.kind, found.mode, len(found.content), exists, e.kind, e.mode, len(e.content))
		}
	}
	for path, found := range got {
		if _, wanted := want[path]; !wanted {
			t.Errorf("%q: got an entry of the kind %q, want none besides the files and directories of the test", path, found.kind)
		}
	}
	p.noMarker(ctx)

	if err := set.Release(ctx); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
	p.wantFree(ctx, lockFiles)
	p.wantFree(ctx, server)
}

// A hostile value in place of a validated name reaches every utility as
// one argument: the directory and the file with exactly that name are
// created, the file is replaced and deleted, and nothing else happens. On
// the test server no utility refuses a name, also none that is no valid
// text.
//
// Spec: HST-036, SEC-015
func (w *world) testHostileNames(t *testing.T) {
	t.Parallel()
	ctx := within(t, 5*time.Minute)
	s := w.newSite(t, w.direct(web1, 0))
	p := newPlace(ctx, t, s, web1)
	request := requestOf(t, newOperation(t))
	set := take(ctx, t, request, p.server())
	guard := set.Guards()[0]
	services := request.Namespace.ServicesDir()
	if err := guard.MakeDir(ctx, services); err != nil {
		t.Fatalf("MakeDir %s: got %v, want no error", services, err)
	}

	hostile := hostileValues()
	for _, name := range slices.Sorted(maps.Keys(hostile)) {
		value := hostile[name]
		t.Run(name, func(t *testing.T) {
			before := p.snapshot(ctx)
			directory := services + "/" + value
			path := directory + "/" + value
			content := "content of " + value + "\n"
			err := guard.MakeDir(ctx, directory)
			if w.servers[0].Distribution == testserver.Ubuntu2604 && !utf8.ValidString(value) {
				// The sync of this distribution refuses a name that is no
				// valid text (F-3203), and the script says that it failed.
				var failed *script.FailedError
				if !errors.As(err, &failed) || failed.Stage == script.StageShell {
					t.Errorf("MakeDir with a name that is no valid text: got %v, want the failure of a utility", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("MakeDir: got %v, want no error", err)
			}
			if err := guard.WriteFile(ctx, path, []byte(content)); err != nil {
				t.Fatalf("WriteFile: got %v, want no error", err)
			}
			if err := guard.WriteFile(ctx, path, []byte(value)); err != nil {
				t.Fatalf("second WriteFile: got %v, want no error", err)
			}

			// Nothing but the directory and the file exists, under their
			// names.
			after := p.snapshot(ctx)
			for found := range after {
				if _, existed := before[found]; !existed && found != directory && found != path {
					t.Errorf("got the entry %q, want only %q and %q", found, directory, path)
				}
			}
			if got, want := after[directory], (entry{kind: "directory", mode: "2770"}); got != want {
				t.Errorf("directory: got %+v, want %+v", got, want)
			}
			if got, want := after[path], (entry{kind: "file", mode: "660", content: value}); got != want {
				t.Errorf("file: got %+v, want %+v", got, want)
			}
			if err := guard.RemoveFile(ctx, path); err != nil {
				t.Errorf("RemoveFile: got %v, want no error", err)
			}
			if _, exists := p.read(ctx, path); exists {
				t.Errorf("got the file after RemoveFile, want it deleted")
			}
		})
	}
	p.noMarker(ctx)
	if got := guard.State(); got != lock.Locked {
		t.Errorf("state of the server after the changes: got %s, want locked", got)
	}
}

// A script that changes nothing says why in its result line and with its
// exit status, and both arrive over the connection.
//
// Spec: HST-036, SEC-018, REL-004, TSK-011
func (w *world) testResultLines(t *testing.T) {
	t.Parallel()
	ctx := within(t, 3*time.Minute)
	s := w.newSite(t, w.direct(web1, 0))
	p := newPlace(ctx, t, s, web1)
	request := requestOf(t, newOperation(t))
	namespace := request.Namespace
	set := take(ctx, t, request, p.server())
	guard := set.Guards()[0]
	services := namespace.ServicesDir()
	if err := guard.MakeDir(ctx, services); err != nil {
		t.Fatalf("MakeDir %s: got %v, want no error", services, err)
	}
	if err := guard.WriteFile(ctx, services+"/web.json", []byte("kept")); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}
	p.store(ctx, namespace.Dir()+"/link/target", "outside")
	if _, status := probe(ctx, t, p.connection, linkProbe, framed(p.root, namespace.Dir()+"/link", namespace.Dir()+"/linked")); status != 0 {
		t.Fatalf("create a symbolic link: got the status %d, want 0", status)
	}
	before := p.snapshot(ctx)

	directory := script.Directory{
		Runner:    p.runner,
		Root:      p.root,
		Operation: request.Operation,
		Locks:     []script.Lock{lockOf(namespace.Lock())},
	}
	elsewhere := directory
	elsewhere.Root = p.root + "-missing"
	tests := []struct {
		name   string
		dir    script.Directory
		path   string
		reason string
		// refused is the path that the error names.
		refused string
	}{
		{name: "path_leaves_the_state_directory", dir: directory, path: "../escape", reason: script.RefusedPath, refused: "../escape"},
		{name: "absolute_path", dir: directory, path: "/tmp/escape", reason: script.RefusedPath, refused: "/tmp/escape"},
		{name: "temporary_name", dir: directory, path: services + "/.web.json.tmp", reason: script.RefusedPath, refused: services + "/.web.json.tmp"},
		{name: "lock_files", dir: directory, path: namespace.Lock().File, reason: script.RefusedLocks, refused: namespace.Lock().File},
		{name: "missing_directory", dir: directory, path: namespace.Dir() + "/missing/web.json", reason: script.RefusedDirectory, refused: namespace.Dir() + "/missing"},
		{name: "symbolic_link_in_the_way", dir: directory, path: namespace.Dir() + "/linked/target", reason: script.RefusedDirectory, refused: namespace.Dir() + "/linked"},
		{name: "target_is_a_directory", dir: directory, path: services, reason: script.RefusedFile, refused: services},
		{name: "state_directory_is_missing", dir: elsewhere, path: services + "/web.json", reason: script.RefusedRoot, refused: elsewhere.Root},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := map[string]error{
				"WriteFile":  tt.dir.WriteFile(ctx, tt.path, []byte("content")),
				"RemoveFile": tt.dir.RemoveFile(ctx, tt.path),
			}
			for name, err := range calls {
				var refused *script.RefusedError
				if !errors.As(err, &refused) || refused.Reason != tt.reason || refused.Path != tt.refused {
					t.Errorf("%s: got %v, want the path %q refused for the reason %q", name, err, tt.refused, tt.reason)
				}
			}
		})
	}

	t.Run("step_lock_is_busy", func(t *testing.T) {
		release := p.hold(ctx, namespace.Lock().StepFile, "exclusive")
		begin := time.Now()
		err := directory.WriteFile(ctx, services+"/web.json", []byte("content"))
		elapsed := time.Since(begin)
		release()
		var busy *script.StepLockBusyError
		if !errors.As(err, &busy) || busy.Lock.StepFile != namespace.Lock().StepFile {
			t.Errorf("WriteFile while the step lock is held: got %v, want the step lock %s reported as busy", err, namespace.Lock().StepFile)
		}
		if elapsed < 4*time.Second || elapsed > 20*time.Second {
			t.Errorf("WriteFile while the step lock is held: got an answer after %s, want one after about 5s", elapsed.Round(100*time.Millisecond))
		}
	})

	t.Run("content_ends_early", func(t *testing.T) {
		// The size announces more bytes than follow. No Directory sends
		// such input; the session of the test does.
		values := framed(p.root, request.Operation, services+"/web.json", "100", "5", "1",
			namespace.Lock().File, namespace.Lock().StepFile, namespace.Lock().HolderFile)
		out, err := p.runner.Run(ctx, writeScript(t), append(values, "short"...))
		if err != nil || out.Status != 85 || string(out.Stdout) != "starshift incomplete\n" {
			t.Errorf("content that ends early: got the status %d, the line %q and %v, want 85 and \"starshift incomplete\\n\"", out.Status, out.Stdout, err)
		}
	})

	t.Run("reading_without_a_state_directory", func(t *testing.T) {
		// The scripts that read tell a state directory that does not
		// exist from one that is refused, and the server is never taken
		// for one on which a file is missing.
		reader := script.Reader{Runner: p.runner, Root: elsewhere.Root}
		_, fileErr := reader.ReadFile(ctx, services+"/web.json")
		_, dirErr := reader.ReadDir(ctx, services)
		for name, err := range map[string]error{"ReadFile": fileErr, "ReadDir": dirErr} {
			var missing *script.NoStateDirError
			if !errors.As(err, &missing) || missing.Root != elsewhere.Root || errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s: got %v, want the error of a state directory that does not exist", name, err)
			}
		}
	})

	t.Run("kept_log_tail_outside_the_directory_of_logs", func(t *testing.T) {
		// The script that writes without the check of a lock writes a
		// kept log tail and nothing else.
		err := script.Tails{Runner: p.runner, Root: p.root}.WriteFile(ctx, services+"/web.json", []byte("content"))
		var refused *script.RefusedError
		if !errors.As(err, &refused) || refused.Reason != script.RefusedPath || refused.Path != services+"/web.json" {
			t.Errorf("WriteFile: got %v, want the path refused", err)
		}
	})

	p.unchanged(ctx, before)
	if got := guard.State(); got != lock.Locked {
		t.Errorf("state of the server after the refusals: got %s, want locked", got)
	}

	t.Run("kept_log_tail_while_the_lock_is_held", func(t *testing.T) {
		// A run of a task keeps the log tail of its container while
		// another operation, here the one of this test, holds the lock.
		logs := namespace.LogsDir()
		if err := guard.MakeDir(ctx, logs); err != nil {
			t.Fatalf("MakeDir %s: got %v, want no error", logs, err)
		}
		file := logs + "/20261229T143015Z-web-4f1c2b3a5d6e.log"
		if err := (script.Tails{Runner: p.runner, Root: p.root}).WriteFile(ctx, file, []byte("the last lines\n")); err != nil {
			t.Fatalf("WriteFile: got %v, want no error", err)
		}
		if got, exists := p.read(ctx, file); !exists || got != "the last lines\n" {
			t.Errorf("kept log tail: got %q (exists: %t), want the content that was given", got, exists)
		}
		if got := guard.State(); got != lock.Locked {
			t.Errorf("state of the server after the write: got %s, want locked", got)
		}
	})

	t.Run("clock_of_the_server", func(t *testing.T) {
		// The server of the test shares the clock of this machine.
		got, err := script.ServerTime(ctx, p.runner)
		if now := time.Now(); err != nil || got.Before(now.Add(-time.Minute)) || got.After(now.Add(time.Minute)) {
			t.Errorf("ServerTime: got %s and %v, want the time of the server, which is %s", got, err, now.UTC())
		}
	})
}

// writeScript returns the fixed script that writes a file.
func writeScript(t *testing.T) script.Script {
	t.Helper()
	for _, s := range script.Scripts() {
		if s.Name() == "state-write" {
			return s
		}
	}
	t.Fatalf("got no fixed script named state-write, want one")
	return script.Script{}
}

// linkProbe creates a symbolic link. Values: state directory, target,
// name.
const linkProbe = probePrelude + `main() {
	local root target name
	value root
	value target
	value name
	ln -s -- "$root/$target" "$root/$name" || exit 1
}
` + probeEpilogue

// A fixed script that finds its lock lost changes nothing and says so,
// and the Guard that learns it refuses every further change.
//
// Spec: STA-012
func (w *world) testLostLock(t *testing.T) {
	t.Parallel()
	ctx := within(t, 3*time.Minute)
	s := w.newSite(t, w.direct(web1, 0))
	p := newPlace(ctx, t, s, web1)
	request := requestOf(t, newOperation(t))
	namespace := request.Namespace
	files := namespace.Lock()
	path := namespace.ServicesDir() + "/web.json"
	directory := script.Directory{
		Runner:    p.runner,
		Root:      p.root,
		Operation: request.Operation,
		Locks:     []script.Lock{lockOf(files)},
	}
	wantLost := func(t *testing.T, err error, reason string) {
		t.Helper()
		var lost *script.LockLostError
		if !errors.As(err, &lost) || lost.Reason != reason || lost.Lock.File != files.File {
			t.Errorf("got %v, want the lock %s reported as lost for the reason %q", err, files.File, reason)
		}
	}

	t.Run("no_lock_file", func(t *testing.T) {
		before := p.snapshot(ctx)
		wantLost(t, directory.WriteFile(ctx, path, []byte("content")), script.LostMissing)
		p.unchanged(ctx, before)
	})

	set := take(ctx, t, request, p.server())
	guard := set.Guards()[0]
	if err := guard.MakeDir(ctx, namespace.ServicesDir()); err != nil {
		t.Fatalf("MakeDir: got %v, want no error", err)
	}
	if err := guard.WriteFile(ctx, path, []byte("kept")); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}

	t.Run("another_operation_holds_the_lock", func(t *testing.T) {
		before := p.snapshot(ctx)
		other := directory
		other.Operation = newOperation(t)
		wantLost(t, other.WriteFile(ctx, path, []byte("content")), script.LostHolder)
		wantLost(t, other.RemoveFile(ctx, path), script.LostHolder)
		wantLost(t, other.MakeDir(ctx, namespace.ReleasesDir()), script.LostHolder)
		p.unchanged(ctx, before)
	})

	t.Run("session_of_the_holder_was_killed", func(t *testing.T) {
		// The session is killed on the server: the kernel frees the lock,
		// and the holder file still names the operation.
		if _, status := probe(ctx, t, p.connection, killProbe, framed(p.root)); status != 0 {
			t.Fatalf("kill the lock session: got the status %d, want 0", status)
		}
		await(t, "free kernel lock after the session was killed", 10*time.Second, func() bool { return p.free(ctx, files.File) })
		if got, _ := p.read(ctx, files.HolderFile); got != holderOf(request.Operation) {
			t.Errorf("holder file after the session was killed: got %q, want it stale: %q", got, holderOf(request.Operation))
		}
		before := p.snapshot(ctx)

		// The Guard has not sent its next heartbeat yet. The fixed script
		// finds the loss, and the Guard learns it from the script.
		err := guard.WriteFile(ctx, path, []byte("content"))
		var lost *lock.LostError
		var cause *script.LockLostError
		if !errors.As(err, &lost) || lost.Server != web1 {
			t.Fatalf("WriteFile after the session was killed: got %v, want a lost lock on %s", err, web1)
		}
		if errors.As(err, &cause) && cause.Reason != script.LostFree {
			t.Errorf("cause of the loss: got the reason %q, want %q", cause.Reason, script.LostFree)
		}
		if got := guard.State(); got != lock.Lost {
			t.Errorf("state of the server: got %s, want lost", got)
		}
		refused := map[string]error{
			"Check":      guard.Check(ctx),
			"WriteFile":  guard.WriteFile(ctx, path, []byte("content")),
			"MakeDir":    guard.MakeDir(ctx, namespace.ReleasesDir()),
			"RemoveFile": guard.RemoveFile(ctx, path),
		}
		for name, err := range refused {
			if !errors.As(err, &lost) {
				t.Errorf("%s on the lost server: got %v, want a lost lock", name, err)
			}
		}
		p.unchanged(ctx, before)
		if err := set.Release(ctx); err != nil {
			t.Errorf("Release of a lost lock: got %v, want no error", err)
		}
	})
}

// Spec: HST-038, HST-041
func (w *world) testDeadline(t *testing.T) {
	t.Parallel()
	ctx := within(t, 3*time.Minute)
	s := w.newSite(t, w.direct(web1, 0))
	p := newPlace(ctx, t, s, web1)
	request := requestOf(t, newOperation(t))
	namespace := request.Namespace
	files := namespace.Lock()
	set := take(ctx, t, request, p.server())
	guard := set.Guards()[0]
	path := namespace.ServicesDir() + "/web.json"
	if err := guard.MakeDir(ctx, namespace.ServicesDir()); err != nil {
		t.Fatalf("MakeDir: got %v, want no error", err)
	}
	if err := guard.WriteFile(ctx, path, []byte("old")); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}

	// The script waits for the step lock, which the test holds, for longer
	// than its deadline.
	release := p.hold(ctx, files.StepFile, "exclusive")
	limited, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	begin := time.Now()
	err := guard.WriteFile(limited, path, []byte("new"))
	elapsed := time.Since(begin)

	var deadline *DeadlineError
	if !errors.As(err, &deadline) {
		t.Fatalf("WriteFile with a deadline of 1s: got %v, want a DeadlineError", err)
	}
	if deadline.Server != web1 || deadline.Script != "state-write" || deadline.Limit < 900*time.Millisecond || deadline.Limit > time.Second {
		t.Errorf("DeadlineError: got %+v, want the server %s, the script state-write and a deadline of 1s", deadline, web1)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("WriteFile with a deadline of 1s: got %v, want an error that wraps context.DeadlineExceeded", err)
	}
	var lost *transport.ConnectionLostError
	if errors.As(err, &lost) {
		t.Errorf("WriteFile with a deadline of 1s: got a lost connection, want none")
	}
	if elapsed < 900*time.Millisecond || elapsed > 10*time.Second {
		t.Errorf("end of the script: got %s after its start, want about 1s, its deadline", elapsed.Round(time.Millisecond))
	}

	// The deadline ended the session and not the script: the script still
	// waits on the server. When the step lock becomes free within its wait
	// of 5 seconds, it may complete the change after its deadline.
	release()
	p.quiet(ctx, files)
	got, _ := p.read(ctx, path)
	switch got {
	case "old":
		t.Logf("the script whose deadline passed left the old content")
	case "new":
		t.Logf("the script whose deadline passed wrote the new content afterwards: an expired deadline does not prove that the script had no effect")
	default:
		t.Errorf("content after the deadline: got %q, want the old or the new content as a whole", got)
	}
	if _, exists := p.read(ctx, namespace.ServicesDir()+"/.web.json.tmp"); exists {
		t.Errorf("temporary file: got one after the script has ended, want none")
	}

	// A deadline of one script loses neither the connection nor the lock.
	if err := guard.WriteFile(ctx, path, []byte("later")); err != nil {
		t.Errorf("WriteFile after the deadline of another script: got %v, want no error", err)
	}
	if got, _ := p.read(ctx, path); got != "later" {
		t.Errorf("content: got %q, want \"later\"", got)
	}

	// Without a deadline of the caller, a Directory gives its scripts the
	// deadline of a fixed script.
	if script.Deadline != 30*time.Second {
		t.Errorf("deadline of a fixed script: got %s, want 30s", script.Deadline)
	}
}

// A script that stays open is one session: lines go to it and come back,
// the end of its input ends it in order, and Kill ends the session at any
// time.
//
// Spec: HST-036, STA-011
func (w *world) testStream(t *testing.T) {
	t.Parallel()
	ctx := within(t, 3*time.Minute)
	s := w.newSite(t, w.direct(web1, 0))
	p := newPlace(ctx, t, s, web1)
	namespace := shop(t)
	files := namespace.Lock()
	values := func(operation string) []byte {
		return framed(p.root, operation, "kind=deploy\n", "30", "0", "5", "5", "1",
			files.File, files.StepFile, files.HolderFile, files.EvictFile, files.FreezeFile, state.ServerLock().FreezeFile, "0")
	}
	line := func(t *testing.T, stream script.Stream) string {
		t.Helper()
		var text []byte
		buffer := make([]byte, 1)
		for {
			n, err := stream.Read(buffer)
			text = append(text, buffer[:n]...)
			if err != nil || (n == 1 && buffer[0] == '\n') {
				return string(text)
			}
		}
	}

	t.Run("lines_and_the_end_of_the_input", func(t *testing.T) {
		operation := newOperation(t)
		stream, err := p.runner.Start(ctx, script.LockSession(), values(operation))
		if err != nil {
			t.Fatalf("Start: got %v, want a stream", err)
		}
		if got := line(t, stream); got != "starshift acquired\n" {
			t.Fatalf("first line: got %q, want \"starshift acquired\\n\"", got)
		}
		p.wantHeld(ctx, files, operation+"\nkind=deploy\n")
		for _, number := range []string{"1", "2", "3"} {
			if _, err := io.WriteString(stream, "beat "+number+"\n"); err != nil {
				t.Fatalf("Write: got %v, want no error", err)
			}
			if got := line(t, stream); got != "starshift alive "+number+"\n" {
				t.Fatalf("answer to the heartbeat %s: got %q, want \"starshift alive %s\\n\"", number, got, number)
			}
		}
		for _, attempt := range []string{"first", "second"} {
			if err := stream.CloseInput(); err != nil {
				t.Errorf("%s CloseInput: got %v, want no error", attempt, err)
			}
		}
		if got := line(t, stream); got != "starshift ended input\n" {
			t.Errorf("last line: got %q, want \"starshift ended input\\n\"", got)
		}
		if n, err := stream.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
			t.Errorf("Read after the last line: got %d bytes and %v, want io.EOF", n, err)
		}
		out, err := stream.Wait()
		if err != nil || out.Status != 0 || len(out.Stderr) != 0 {
			t.Errorf("Wait: got the status %d, the error output %q and %v, want the status 0 and nothing else", out.Status, out.Stderr, err)
		}
		// The session ended in order: the lock is free, and the holder file
		// names nobody.
		p.wantFree(ctx, files)
		if err := stream.Kill(); err != nil {
			t.Errorf("Kill after Wait: got %v, want no error", err)
		}
	})

	t.Run("kill", func(t *testing.T) {
		operation := newOperation(t)
		stream, err := p.runner.Start(ctx, script.LockSession(), values(operation))
		if err != nil {
			t.Fatalf("Start: got %v, want a stream", err)
		}
		if got := line(t, stream); got != "starshift acquired\n" {
			t.Fatalf("first line: got %q, want \"starshift acquired\\n\"", got)
		}
		begin := time.Now()
		for _, attempt := range []string{"first", "second"} {
			if err := stream.Kill(); err != nil {
				t.Errorf("%s Kill: got %v, want no error", attempt, err)
			}
		}
		if n, err := stream.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
			t.Errorf("Read after Kill: got %d bytes and %v, want io.EOF", n, err)
		}
		if _, err := stream.Wait(); err == nil || !errors.Is(err, context.Canceled) {
			t.Errorf("Wait after Kill: got %v, want an error that wraps context.Canceled: the shell did not end with a status", err)
		}
		if elapsed := time.Since(begin); elapsed > 10*time.Second {
			t.Errorf("Kill, Read and Wait: got %s, want an end at once", elapsed.Round(time.Millisecond))
		}
		// No signal reaches the shell on the server. It reads the end of
		// its input, and the session ends in order.
		freed := await(t, "free lock after Kill", 15*time.Second, func() bool { return p.free(ctx, files.File) })
		t.Logf("the lock was free %s after Kill (%s after the test began to look)", time.Since(begin).Round(10*time.Millisecond), freed.Round(10*time.Millisecond))
		if got, _ := p.read(ctx, files.HolderFile); got != "" {
			t.Errorf("holder file after Kill: got %q, want it empty: the session on the server ended by the end of its input", got)
		}
	})

	t.Run("context_of_the_start_ends", func(t *testing.T) {
		operation := newOperation(t)
		limited, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := p.runner.Start(limited, script.LockSession(), values(operation))
		if err != nil {
			t.Fatalf("Start: got %v, want a stream", err)
		}
		if got := line(t, stream); got != "starshift acquired\n" {
			t.Fatalf("first line: got %q, want \"starshift acquired\\n\"", got)
		}
		cancel()
		if _, err := io.Copy(io.Discard, stream); err != nil {
			t.Errorf("Read after the context ended: got %v, want the end of the output", err)
		}
		if _, err := stream.Wait(); !errors.Is(err, context.Canceled) {
			t.Errorf("Wait after the context ended: got %v, want an error that wraps context.Canceled", err)
		}
		await(t, "free lock after the context ended", 15*time.Second, func() bool { return p.free(ctx, files.File) })
	})

	t.Run("connection_is_closed", func(t *testing.T) {
		other := w.newSite(t, w.direct(web1, 0))
		connection := other.connect(ctx, web1)
		r := runner(t, connection)
		if err := connection.Close(ctx); err != nil {
			t.Fatalf("Close of the connection: got %v, want no error", err)
		}
		if _, err := r.Start(ctx, script.LockSession(), values(newOperation(t))); !errors.Is(err, transport.ErrConnectionClosed) {
			t.Errorf("Start on a closed connection: got %v, want ErrConnectionClosed", err)
		}
		if _, err := r.Run(ctx, script.LockSession(), values(newOperation(t))); !errors.Is(err, transport.ErrConnectionClosed) {
			t.Errorf("Run on a closed connection: got %v, want ErrConnectionClosed", err)
		}
	})
}
