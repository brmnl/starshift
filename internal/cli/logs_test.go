package cli

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
)

// The tests of this file check what the command logs does without a
// Docker Engine: its command line, the choice of the containers from a
// survey, the handling of the lines, and the kept log tails, which are
// read from the state directory. The command against servers with an
// engine is the subject of TestIntegrationStatusLogsAndRemove.

// Spec: OPR-016, OPR-017, OPR-019, OPR-022, CLI-003, CLI-008
func TestLogs_UsageErrors(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode exit.Code
	}{
		// Case OPR-017-3.
		{"since_later_than_until", []string{"logs", "--since", "2026-12-29T10:00:00Z", "--until", "2026-12-29T09:00:00Z"}, exit.UsageConflictingOptions},
		{"since_later_than_until_as_durations", []string{"logs", "--since", "5m", "--until", "10m"}, exit.UsageConflictingOptions},
		{"until_with_follow", []string{"logs", "--until", "5m", "--follow"}, exit.UsageConflictingOptions},
		{"since_that_is_no_time", []string{"logs", "--since", "yesterday"}, exit.UsageInvalidValue},
		{"until_that_is_no_time", []string{"logs", "--until", "29.12.2026"}, exit.UsageInvalidValue},
		{"tail_that_is_no_number", []string{"logs", "--tail", "-1"}, exit.UsageInvalidValue},
		{"tail_that_is_a_word", []string{"logs", "--tail", "some"}, exit.UsageInvalidValue},
		{"release_that_is_none", []string{"logs", "--release", "latest"}, exit.UsageInvalidValue},
		// Case OPR-016-8.
		{"kept_with_follow", []string{"logs", "web", "--kept", "--follow"}, exit.UsageConflictingOptions},
		{"kept_with_services", []string{"logs", "web", "--kept", "--services", "web"}, exit.UsageConflictingOptions},
		{"kept_with_tail", []string{"logs", "web", "--kept", "--tail", "5"}, exit.UsageConflictingOptions},
		{"kept_without_a_service", []string{"logs", "--kept"}, exit.UsageMissingArgument},
		{"service_without_kept", []string{"logs", "web"}, exit.UsageUnexpectedArgument},
		{"two_services", []string{"logs", "web", "worker", "--kept"}, exit.UsageUnexpectedArgument},
		// The JSON form of log lines belongs to Release 1: before it the
		// command does not accept --output.
		{"output", []string{"logs", "--output", "json"}, exit.UsageOptionNotApplicable},
		{"yes", []string{"logs", "--yes"}, exit.UsageOptionNotApplicable},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": inventoryConfiguration}, nil)
			got := s.run(invocation{args: test.args, env: isolated()})
			if got.class != exit.Usage || codeOf(got.err) != string(test.wantCode) {
				t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), exit.Usage, test.wantCode, got.stderr)
			}
			if contacted := s.contacted(); len(contacted) != 0 {
				t.Errorf("servers contacted: got %q, want none", contacted)
			}
		})
	}
}

// The lines of a container are handed on one by one, each with the
// timestamp of the engine apart from its text. A line of more than 64
// KiB is split at that length and its continuation marked. On a terminal
// a control character is shown in an escaped form, except the tab and a
// sequence that only sets colour or style; without a terminal the bytes
// pass unchanged.
//
// Spec: OPR-018, OPR-021
func TestLogStream(t *testing.T) {
	t.Parallel()
	const stamp = "2026-12-29T10:15:02.184302117Z"
	screen := "\x1b[2J\x1b[31mred\x1b[0m\tdone\x07"
	long := strings.Repeat("x", maxLogLine+10)
	tests := []struct {
		name       string
		parts      []string
		terminal   bool
		timestamps bool
		want       []string
	}{
		{name: "lines", parts: []string{stamp + " GET /health 200\n" + stamp + " second\n"}, timestamps: true, want: []string{"web1/web/r | " + stamp + " GET /health 200", "web1/web/r | " + stamp + " second"}},
		{name: "line_in_parts", parts: []string{stamp + " GET /hea", "lth 200\n"}, timestamps: true, want: []string{"web1/web/r | " + stamp + " GET /health 200"}},
		// Case OPR-018-2.
		{name: "without_timestamps", parts: []string{stamp + " GET /health 200\n"}, want: []string{"web1/web/r | GET /health 200"}},
		{name: "last_line_without_an_ending", parts: []string{stamp + " cut"}, timestamps: true, want: []string{"web1/web/r | " + stamp + " cut"}},
		// Case OPR-021-1.
		{name: "control_characters_on_a_terminal", parts: []string{stamp + " " + screen + "\n"}, terminal: true, want: []string{`web1/web/r | \x1b[2J` + "\x1b[31mred\x1b[0m\tdone" + `\x07`}},
		// Case OPR-021-2.
		{name: "control_characters_in_a_pipe", parts: []string{stamp + " " + screen + "\n"}, want: []string{"web1/web/r | " + screen}},
		{name: "long_line", parts: []string{stamp + " " + long + "\n"}, timestamps: true, want: []string{
			"web1/web/r | " + stamp + " " + long[:maxLogLine],
			"web1/web/r | " + stamp + " " + continuationMark + long[maxLogLine:],
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			sink := &logSink{out: &out, terminal: test.terminal, timestamps: test.timestamps}
			stream := &logStream{take: func(line logLine) { sink.write("web1/web/r | ", line.stamp, line.text, line.continued) }}
			for _, part := range test.parts {
				if n, err := stream.Write([]byte(part)); err != nil || n != len(part) {
					t.Fatalf("Write: got %d and error %v, want %d and none", n, err, len(part))
				}
			}
			stream.end()
			got := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
			if !slices.Equal(got, test.want) {
				t.Errorf("lines:\n got %.300q\nwant %.300q", got, test.want)
			}
		})
	}
	t.Run("last_lines", func(t *testing.T) {
		t.Parallel()
		kept := &lastLines{limit: 2}
		for _, text := range []string{"one", "two", "three"} {
			kept.add(logLine{stamp: stamp, text: []byte(text)})
		}
		if len(kept.lines) != 2 || string(kept.lines[0].text) != "two" || string(kept.lines[1].text) != "three" {
			t.Errorf("last lines: got %d of them, want the last two", len(kept.lines))
		}
	})
}

// Without --release the containers that are read are the running
// containers of each selected service and, where none runs, the
// container of the service that was created last; with --release the
// containers with that label, whatever their state. A task container is
// none of them. Each line names its server, its service and its release,
// and the name of its container where several containers of one service
// and release are selected on one server.
//
// Spec: OPR-016, OPR-018
func TestLogs_Sources(t *testing.T) {
	t.Parallel()
	exited := heldContainer{release: statusP, role: deploy.RoleLeftover, state: engine.StateExited}
	tests := []struct {
		name    string
		build   func() *serverSight
		release string
		shown   shownServices
		want    []string
	}{
		{
			// Case OPR-016-1: the services are read in the order of the
			// configuration.
			name: "running_containers",
			build: func() *serverSight {
				return newSight("web1").service("worker", "running", statusQ, false, runningOf(statusQ)).service("web", "running", statusQ, false, exited, runningOf(statusQ)).s
			},
			shown: shownServices{all: true},
			want:  []string{"web1/web/" + statusQ + " | ", "web1/worker/" + statusQ + " | "},
		},
		{
			// Cases OPR-016-2 and OPR-016-6: the kept container of a
			// service that is stopped on purpose.
			name: "no_running_container",
			build: func() *serverSight {
				return newSight("web1").service("worker", "stopped", statusP, false, exited, heldContainer{release: statusQ, role: deploy.RoleCurrent, state: engine.StateExited}).s
			},
			shown: shownServices{all: true},
			want:  []string{"web1/worker/" + statusQ + " | "},
		},
		{
			name: "one_release",
			build: func() *serverSight {
				return newSight("web1").service("web", "running", statusQ, false, exited, runningOf(statusQ)).s
			},
			release: statusP, shown: shownServices{all: true},
			want: []string{"web1/web/" + statusP + " | "},
		},
		{
			// Case OPR-016-3.
			name: "release_without_a_container",
			build: func() *serverSight {
				return newSight("web1").service("web", "running", statusQ, false, runningOf(statusQ)).s
			},
			release: "20261201-093012-8b1f4e7a", shown: shownServices{all: true},
		},
		{
			name: "several_containers_of_one_release",
			build: func() *serverSight {
				leftover := heldContainer{release: statusQ, role: deploy.RoleLeftover, state: engine.StateRunning}
				return newSight("web1").service("web", "running", statusQ, false, runningOf(statusQ), leftover).s
			},
			shown: shownServices{all: true},
			want:  []string{"web1/myapp-default-web-b/" + statusQ + " | ", "web1/myapp-default-web-c/" + statusQ + " | "},
		},
		{
			// Case OPR-016-5.
			name: "selected_service_that_is_not_declared",
			build: func() *serverSight {
				return newSight("web1").service("legacy", "running", statusP, false, runningOf(statusP)).service("web", "running", statusQ, false, runningOf(statusQ)).s
			},
			shown: shownServices{names: []string{"legacy"}, undeclared: []string{"legacy"}},
			want:  []string{"web1/legacy/" + statusP + " | "},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			s := test.build()
			// A task container of the service is not read.
			task := (&sightBuilder{s: s, next: 20}).container(heldContainer{service: "web", release: statusQ, state: engine.StateRunning}).ContainerSummary
			task.Labels[deploy.LabelRun] = "0123456789ab"
			s.survey.Tasks = append(s.survey.Tasks, task)
			l := &logsRun{r: &remote{inventory: statusInventory()}, options: logsOptions{release: test.release}}
			var got []string
			for _, src := range l.sources(s.watched, s.survey, test.shown) {
				got = append(got, src.prefix)
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("containers that are read: got %q, want %q", got, test.want)
			}
		})
	}
}

// What the engine is asked for: the range and the line limit of the
// command line, and with --until every line of the range, of which the
// last ones are kept on the operator machine, because the engine counts
// the last lines before it applies the upper bound (F-1034).
//
// Spec: OPR-017
func TestLogs_Selection(t *testing.T) {
	t.Parallel()
	since, until := statusTime().Add(-10*time.Minute), statusTime().Add(-time.Minute)
	tests := []struct {
		name    string
		options logsOptions
		want    engine.LogSelection
		keep    int
	}{
		{"default", logsOptions{tail: defaultTail}, engine.LogSelection{Tail: defaultTail}, engine.AllLines},
		// Case OPR-017-1.
		{"since", logsOptions{since: since, tail: engine.AllLines}, engine.LogSelection{Since: since, Tail: engine.AllLines}, engine.AllLines},
		// Case OPR-017-2.
		{"since_with_a_limit", logsOptions{since: since, tail: 20}, engine.LogSelection{Since: since, Tail: 20}, engine.AllLines},
		{"until_with_a_limit", logsOptions{until: until, tail: 20}, engine.LogSelection{Until: until.Add(-time.Nanosecond), Tail: engine.AllLines}, 20},
		// Case OPR-017-4.
		{"follow_without_an_earlier_line", logsOptions{tail: 0, follow: true}, engine.LogSelection{Tail: 0, Follow: true}, engine.AllLines},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, keep := (&logsRun{options: test.options}).selection()
			if got != test.want || keep != test.keep {
				t.Errorf("selection: got %+v and %d kept lines, want %+v and %d", got, keep, test.want, test.keep)
			}
		})
	}
}

// keptState returns the state directory of a server that holds the given
// kept log tails of the project and environment of the tests, each with
// the time at which it was kept and its content.
func keptState(t *testing.T, tails map[string]string) standInHost {
	t.Helper()
	host := recording(t, releaseRecord(t, 1, releaseP, state.StatusSucceeded))
	namespace := releasesNamespace(t)
	for name, content := range tails {
		host.State[namespace.LogsDir()+"/"+name] = content
	}
	return host
}

// With --kept the command prints, for each selected server that has one,
// the newest kept log tail of the service as it was stored, after a
// notice with the server, the time and the file. It ends with exit class
// 1 when no selected server has one, and a name that nothing knows is a
// usage error.
//
// Spec: OPR-016, OPR-028, CLI-007
func TestLogs_KeptTail(t *testing.T) {
	const older, newer = "20261228T101502Z-web-0123456789ab.log", "20261229T093012Z-web-ba9876543210.log"
	hosts := func(t *testing.T) map[string]standInHost {
		t.Helper()
		return map[string]standInHost{
			"192.0.2.11": keptState(t, map[string]string{
				older: "2026-12-28T10:15:01.000000001Z an older line\n",
				newer: "2026-12-29T09:30:11.184302117Z missing DATABASE_URL\n2026-12-29T09:30:11.284302117Z token=canary-kept-51c2\n",
			}),
			"192.0.2.12": recording(t),
		}
	}
	tests := []struct {
		name       string
		args       []string
		wantClass  exit.Class
		wantCode   exit.Code
		wantStdout string
		wantStderr []string
	}{
		{
			// Cases OPR-016-7 and OPR-028-7: the newer of the two tails, as
			// it was stored.
			name: "newest_tail", args: []string{"logs", "web", "--kept", "--servers", "web"},
			wantStdout: "web1/web | 2026-12-29T09:30:11.184302117Z missing DATABASE_URL\nweb1/web | 2026-12-29T09:30:11.284302117Z token=canary-kept-51c2\n",
			wantStderr: []string{"Kept log tail of web on web1, kept at 2026-12-29T09:30:12Z: /var/lib/starshift/projects/myapp/default/logs/" + newer + "."},
		},
		{
			// Case OPR-016-9.
			name: "server_without_a_tail", args: []string{"logs", "web", "--kept", "--servers", "web2"},
			wantClass: exit.Failed, wantCode: exit.LogsNoKeptTail, wantStderr: []string{"no selected server has a kept log tail of web"},
		},
		{
			name: "name_that_nothing_knows", args: []string{"logs", "nosuch", "--kept", "--servers", "web"},
			wantClass: exit.Usage, wantCode: exit.UsageUnknownTarget,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": inventoryConfiguration}, hosts(t))
			got := s.run(invocation{args: test.args, env: isolated()})
			if got.class != test.wantClass || codeOf(got.err) != string(test.wantCode) {
				t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), test.wantClass, test.wantCode, got.stderr)
			}
			if got.stdout != test.wantStdout {
				t.Errorf("standard output: got %q, want %q", got.stdout, test.wantStdout)
			}
			for _, want := range test.wantStderr {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error: got %q, want %q in it", got.stderr, want)
				}
			}
			if left := s.leftovers(); len(left) != 0 {
				t.Errorf("after the run: got %q, want no runtime directory", left)
			}
		})
	}
}

// A server without a Docker Engine cannot be read: the command names it
// on standard error and ends with exit class 1.
//
// Spec: OPR-016
func TestLogs_ServerWithoutAnEngine(t *testing.T) {
	s := statusSite(t)
	got := s.run(invocation{args: []string{"logs", "--servers", "web1", "--services", "web"}, env: isolated()})
	if got.class != exit.Failed || codeOf(got.err) != string(exit.LogsReadFailed) || got.stdout != "" || !strings.Contains(got.stderr, "server web1") {
		t.Errorf("run: got the exit class %d, the code %q and the standard output %q, want %d, %q and no line\nstandard error: %s", got.class, codeOf(got.err), got.stdout, exit.Failed, exit.LogsReadFailed, got.stderr)
	}
}
