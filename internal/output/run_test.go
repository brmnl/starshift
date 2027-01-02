package output

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// The widths of the terminals of the golden files.
const (
	wideTerminal   = 100
	narrowTerminal = 40
)

// levels returns the four verbosity levels.
func levels() []Level {
	return []Level{Quiet, Normal, Verbose, Debug}
}

// marked returns terminal output with its control characters in a
// visible form, so that a golden file is text: the escape character as
// the symbol for escape and the carriage return as its symbol.
func marked(text string) string {
	return strings.NewReplacer("\x1b", "\u241b", "\r", "\u240d").Replace(text)
}

// The golden files hold every form of output for the recorded sequences:
// plain line output and live progress at the four verbosity levels, live
// progress with colour and on a narrow terminal, the final summary with
// and without colour, and the operation log.
//
// Spec: CLI-016, CLI-017, CLI-018, CLI-020, CLI-021, CLI-022, CLI-025
func TestRun_Golden(t *testing.T) {
	for _, s := range scenarios() {
		t.Run(s.name, func(t *testing.T) {
			for _, level := range levels() {
				plain := play(t, s, Settings{Level: level, Progress: PlainLines}, wideTerminal)
				checkGolden(t, "run/"+s.name+"/plain-"+level.String()+".txt", plain.stderr)
				live := play(t, s, Settings{Level: level, Progress: LiveProgress}, wideTerminal)
				checkGolden(t, "run/"+s.name+"/live-"+level.String()+"-wide.txt", marked(live.stderr))
			}
			narrow := play(t, s, Settings{Level: Normal, Progress: LiveProgress}, narrowTerminal)
			checkGolden(t, "run/"+s.name+"/live-normal-narrow.txt", marked(narrow.stderr))
			color := play(t, s, Settings{Level: Normal, Progress: LiveProgress, StderrColor: true, StdoutColor: true}, wideTerminal)
			checkGolden(t, "run/"+s.name+"/live-normal-wide-color.txt", marked(color.stderr))
			checkGolden(t, "run/"+s.name+"/summary-color.txt", marked(color.stdout))

			normal := play(t, s, Settings{Level: Normal, Progress: PlainLines}, wideTerminal)
			checkGolden(t, "run/"+s.name+"/summary.txt", normal.stdout)
			checkGolden(t, "run/"+s.name+"/log.jsonl", normal.log)
			verbose := play(t, s, Settings{Level: Verbose, Progress: PlainLines}, wideTerminal)
			checkGolden(t, "run/"+s.name+"/summary-verbose.txt", verbose.stdout)
		})
	}
}

// The result goes to standard output and everything else to standard
// error: standard output holds the final summary and nothing else.
//
// Spec: CLI-016
func TestRun_StandardOutputHoldsOnlyTheSummary(t *testing.T) {
	for _, s := range scenarios() {
		for _, progress := range []Progress{PlainLines, LiveProgress} {
			t.Run(s.name+"/"+progress.String(), func(t *testing.T) {
				got := play(t, s, Settings{Level: Debug, Progress: progress}, wideTerminal)
				if want := got.summary.Text(Debug, false); got.stdout != want {
					t.Errorf("standard output:\n got %q\nwant the final summary %q", got.stdout, want)
				}
				if strings.Contains(got.stderr, "Servers:\n") {
					t.Errorf("standard error: got the table of the summary in %q, want it on standard output only", got.stderr)
				}
			})
		}
	}
}

// With a JSON document as the result, the run writes nothing to standard
// output: the command writes the one document.
//
// Spec: CLI-016
func TestRun_NoSummaryTextWithoutStandardOutput(t *testing.T) {
	var stderr bytes.Buffer
	run := NewRun(RunSetup{Header: sampleHeader(), Settings: Settings{Progress: PlainLines}, Stderr: &stderr, Now: sampleStart})
	run.Emit(OperationStarted{Servers: sampleServers()})
	summary, err := run.Finish(Final{Class: exit.Success})
	if err != nil {
		t.Fatalf("Finish: got error %v, want none", err)
	}
	if len(summary.Servers) != 3 || summary.Outcome != OutcomeSucceeded {
		t.Errorf("summary: got %d servers and the outcome %q, want 3 and %q", len(summary.Servers), summary.Outcome, OutcomeSucceeded)
	}
}

// Every line of plain line output is complete, starts with a UTC
// timestamp in RFC 3339 form and holds no control sequence, at every
// level and also where a program wrote one.
//
// Spec: CLI-018
func TestRun_PlainLines(t *testing.T) {
	form := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z \S`)
	for _, s := range scenarios() {
		for _, level := range levels() {
			t.Run(s.name+"/"+level.String(), func(t *testing.T) {
				got := play(t, s, Settings{Level: level, Progress: PlainLines, StderrColor: true}, wideTerminal).stderr
				if got != "" && !strings.HasSuffix(got, "\n") {
					t.Errorf("standard error: got an incomplete last line in %q, want every line complete", got)
				}
				for line := range strings.Lines(got) {
					if !form.MatchString(line) {
						t.Errorf("line: got %q, want a timestamp at its start", line)
					}
					if strings.ContainsAny(line, "\x1b\r") {
						t.Errorf("line: got a control sequence in %q, want none", line)
					}
				}
			})
		}
	}

	t.Run("output_of_a_program_with_control_sequences", func(t *testing.T) {
		var stderr bytes.Buffer
		run := NewRun(RunSetup{Header: sampleHeader(), Settings: Settings{Progress: PlainLines}, Stderr: &stderr, Now: sampleStart})
		run.Emit(StepOutput{Place: Place{Phase: PhaseBuild}, Step: "build_image", Line: "\x1b[32mdone\x1b[0m\r50%\x07"})
		want := "2026-12-29T10:15:02Z build: \\x1b[32mdone\\x1b[0m\\x0d50%\\x07\n"
		if got := stderr.String(); got != want {
			t.Errorf("standard error: got %q, want %q", got, want)
		}
	})
}

// The start and the end of each phase and of each step on each server
// are one line each, the end line with the duration.
//
// Spec: CLI-018
func TestRun_PlainLines_StartAndEnd(t *testing.T) {
	got := play(t, succeeded(), Settings{Level: Normal, Progress: PlainLines}, wideTerminal).stderr
	for _, want := range []string{
		"2026-12-29T10:15:02Z validate: started\n",
		"2026-12-29T10:15:02Z validate: done (0.2s)\n",
		"2026-12-29T10:15:54Z lock web-2: take_lock: started\n",
		"2026-12-29T10:15:54Z lock web-2: take_lock: done (0.4s)\n",
		"2026-12-29T10:15:56Z rollout web-1/web: create_container: started\n",
		"2026-12-29T10:15:57Z rollout web-1/web: create_container: done (1.0s)\n",
		"2026-12-29T10:15:57Z rollout web-1/web: waiting for readiness (limit 1m)\n",
		"2026-12-29T10:16:10Z rollout web-1/web: wait_ready: done (12.5s)\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("standard error: got no line %q in\n%s", want, got)
		}
	}
}

// A step that lasts longer than 30s writes a further line at least every
// 30s that states what it waits for and the elapsed time. A build that
// runs for 2 minutes without output writes at least 3 lines in that
// time.
//
// Spec: CLI-018
func TestRun_PlainLines_LongStep(t *testing.T) {
	var stderr bytes.Buffer
	clock := sampleStart()
	run := NewRun(RunSetup{
		Header: sampleHeader(), Settings: Settings{Progress: PlainLines}, Stderr: &stderr,
		Now: func() time.Time { return clock },
	})
	build := Place{Phase: PhaseBuild}
	wait := Place{Phase: PhaseRollout, Server: "web-1", Service: "web"}
	run.Emit(StepStarted{Place: build, Step: "build_image"})
	run.Emit(StepStarted{Place: wait, Step: StepWaitReady, Waits: "readiness", Limit: 3 * time.Minute})
	for range 120 {
		clock = clock.Add(time.Second)
		run.Tick()
	}
	want := `2026-12-29T10:15:02Z build: build_image: started
2026-12-29T10:15:02Z rollout web-1/web: waiting for readiness (limit 3m)
2026-12-29T10:15:32Z build: waiting for build_image (30s elapsed)
2026-12-29T10:15:32Z rollout web-1/web: waiting for readiness (30s elapsed, limit 3m)
2026-12-29T10:16:02Z build: waiting for build_image (1m elapsed)
2026-12-29T10:16:02Z rollout web-1/web: waiting for readiness (1m elapsed, limit 3m)
2026-12-29T10:16:32Z build: waiting for build_image (1m30s elapsed)
2026-12-29T10:16:32Z rollout web-1/web: waiting for readiness (1m30s elapsed, limit 3m)
2026-12-29T10:17:02Z build: waiting for build_image (2m elapsed)
2026-12-29T10:17:02Z rollout web-1/web: waiting for readiness (2m elapsed, limit 3m)
`
	if got := stderr.String(); got != want {
		t.Errorf("standard error:\n got %s\nwant %s", got, want)
	}

	t.Run("without_a_tick_the_next_event_writes_the_line", func(t *testing.T) {
		stderr.Reset()
		clock = clock.Add(45 * time.Second)
		run.Emit(StepFinished{Place: wait, Step: StepWaitReady, State: StateDone})
		// The step that ends writes its end, and the other one its line.
		want := "2026-12-29T10:17:47Z build: waiting for build_image (2m45s elapsed)\n" +
			"2026-12-29T10:17:47Z rollout web-1/web: wait_ready: done (2m45s)\n"
		if got := stderr.String(); got != want {
			t.Errorf("standard error:\n got %s\nwant %s", got, want)
		}
	})
}

// screen is a terminal as far as live progress uses one: lines, a cursor
// that moves up and to the start of the line, and the erasing of
// everything below the cursor. Colours are left out.
type screen struct {
	lines []string
	row   int
	width int
	// wrapped states that a line was longer than the terminal is wide.
	wrapped bool
}

var sequenceForm = regexp.MustCompile(`^\x1b\[(\d*)([AJm])`)

// write applies terminal output to the screen.
func (s *screen) write(t *testing.T, text string) {
	t.Helper()
	for len(text) > 0 {
		for s.row >= len(s.lines) {
			s.lines = append(s.lines, "")
		}
		switch text[0] {
		case '\n':
			s.row++
			text = text[1:]
		case '\r':
			text = text[1:]
		case '\x1b':
			m := sequenceForm.FindStringSubmatch(text)
			if m == nil {
				t.Fatalf("terminal output: got a control sequence at %q that live progress does not use", text[:min(len(text), 12)])
			}
			switch m[2] {
			case "A":
				n := 0
				for _, digit := range m[1] {
					n = n*10 + int(digit-'0')
				}
				s.row -= n
				if s.row < 0 {
					t.Fatalf("terminal output: got a cursor above the first line")
				}
			case "J":
				s.lines = s.lines[:s.row]
			}
			text = text[len(m[0]):]
		default:
			end := strings.IndexAny(text, "\n\r\x1b")
			if end < 0 {
				end = len(text)
			}
			s.lines[s.row] += text[:end]
			if len([]rune(s.lines[s.row])) > s.width {
				s.wrapped = true
			}
			text = text[end:]
		}
	}
}

// shown returns what the screen shows, with a line feed after each line.
func (s *screen) shown() string {
	var text strings.Builder
	for _, line := range s.lines {
		text.WriteString(line + "\n")
	}
	return text.String()
}

// liveRun is a run with live progress on a screen.
type liveRun struct {
	run    *Run
	screen *screen
	stderr *bytes.Buffer
	clock  time.Time
}

func newLiveRun(level Level, width int) *liveRun {
	l := &liveRun{screen: &screen{width: width}, stderr: &bytes.Buffer{}, clock: sampleStart()}
	l.run = NewRun(RunSetup{
		Header: sampleHeader(), Settings: Settings{Level: level, Progress: LiveProgress}, Stderr: l.stderr,
		Now: func() time.Time { return l.clock }, Width: func() int { return width },
	})
	return l
}

// emit lets time pass, gives the events to the run and returns what the
// screen shows then.
func (l *liveRun) emit(t *testing.T, d time.Duration, events ...Event) string {
	t.Helper()
	l.clock = l.clock.Add(d)
	if len(events) == 0 {
		l.run.Tick()
	}
	for _, e := range events {
		l.run.Emit(e)
	}
	l.screen.write(t, l.stderr.String())
	l.stderr.Reset()
	return l.screen.shown()
}

// In the rollout phase of a deployment to two servers, one line for each
// service that is being replaced shows the server, the service, the
// current step and the time elapsed in that step; a wait shows what is
// waited for and the limit. The lines are redrawn in place.
//
// Spec: CLI-017
func TestRun_Live_WorkOnServers(t *testing.T) {
	l := newLiveRun(Normal, wideTerminal)
	web1 := Place{Phase: PhaseRollout, Server: "web-1", Service: "web"}
	web2 := Place{Phase: PhaseRollout, Server: "web-2", Service: "worker"}
	l.emit(t, 0,
		OperationStarted{Servers: []string{"web-1", "web-2"}, Services: []string{"web", "worker"}},
		PhaseStarted{Phase: PhaseRollout},
		ServerStarted{Place: Place{Phase: PhaseRollout, Server: "web-1"}, Batch: 1, Batches: 1},
		ServerStarted{Place: Place{Phase: PhaseRollout, Server: "web-2"}, Batch: 1, Batches: 1},
		ServiceStarted{Place: web1}, StepStarted{Place: web1, Step: StepCreateContainer},
		ServiceStarted{Place: web2}, StepStarted{Place: web2, Step: StepPullImage},
	)
	l.emit(t, 2*time.Second,
		StepFinished{Place: web1, Step: StepCreateContainer, State: StateDone},
		StepStarted{Place: web1, Step: StepWaitReady, Waits: "readiness", Limit: 30 * time.Second},
		StepProgress{Place: web2, Step: StepPullImage, Bytes: 35 << 20, Total: 120 << 20},
	)
	got := l.emit(t, 12*time.Second)
	want := `deploy: project shop; environment production; servers web-1, web-2; services web, worker
rollout    running  14s
  batch 1 of 1: 0 of 2 servers finished
  web-1/web     wait_ready  waiting for readiness, 12s of 30s
  web-2/worker  pull_image  14s, 35.0 MiB of 120.0 MiB
`
	if got != want {
		t.Errorf("screen:\n got %s\nwant %s", got, want)
	}
	if l.screen.wrapped {
		t.Errorf("screen: got a line that is longer than the terminal is wide, want none")
	}

	t.Run("a_finished_server_is_counted", func(t *testing.T) {
		got := l.emit(t, time.Second,
			StepFinished{Place: web1, Step: StepWaitReady, State: StateDone},
			ServiceFinished{Place: web1, Outcome: ServiceDone},
			ServerFinished{Place: Place{Phase: PhaseRollout, Server: "web-1"}, Outcome: ServerSucceeded},
		)
		want := `deploy: project shop; environment production; servers web-1, web-2; services web, worker
rollout web-1: succeeded (15.0s); 1 of 2 servers finished
rollout    running  15s
  batch 1 of 1: 1 of 2 servers finished
  web-2/worker  pull_image  15s, 35.0 MiB of 120.0 MiB
`
		if got != want {
			t.Errorf("screen:\n got %s\nwant %s", got, want)
		}
	})
}

// When a phase ends, its final state and its duration remain as an
// ordinary line while later phases run.
//
// Spec: CLI-017
func TestRun_Live_FinishedPhaseRemains(t *testing.T) {
	l := newLiveRun(Normal, wideTerminal)
	l.emit(t, 0, PhaseStarted{Phase: PhaseValidate})
	l.emit(t, 200*time.Millisecond, PhaseFinished{Phase: PhaseValidate, State: StateDone}, PhaseFinished{Phase: PhaseBuild, State: StateSkipped})
	l.emit(t, 0, PhaseStarted{Phase: PhaseLock})
	l.emit(t, 3*time.Second, PhaseFinished{Phase: PhaseLock, State: StateFailed}, PhaseStarted{Phase: PhaseFinalise})
	got := l.emit(t, 2*time.Second)
	want := `validate   done     0.2s
build      skipped
lock       failed   3.0s
finalise   running  2s
`
	if got != want {
		t.Errorf("screen:\n got %s\nwant %s", got, want)
	}
}

// Output of a build and of hooks is shown as it arrives, as ordinary
// lines, and the lines that change stay below it.
//
// Spec: CLI-017
func TestRun_Live_Output(t *testing.T) {
	l := newLiveRun(Normal, wideTerminal)
	build := Place{Phase: PhaseBuild}
	l.emit(t, 0, PhaseStarted{Phase: PhaseBuild}, StepStarted{Place: build, Step: "build_image"})
	l.emit(t, time.Second, StepOutput{Place: build, Step: "build_image", Line: "#5 [2/4] RUN make build"})
	got := l.emit(t, time.Second, HookOutput{Place: build, Point: "pre-build", Entry: "lint", Line: "no findings"})
	want := `build: #5 [2/4] RUN make build
build: pre-build lint: no findings
build      running  2s
  build_image  2s
`
	if got != want {
		t.Errorf("screen:\n got %s\nwant %s", got, want)
	}
}

// On every terminal the lines that change are redrawn in place: at the
// end only ordinary lines remain, no line that changes is longer than
// the terminal is wide, and the same ordinary lines are written whatever
// the width is.
//
// Spec: CLI-017
func TestRun_Live_Screen(t *testing.T) {
	for _, s := range scenarios() {
		for _, level := range levels() {
			t.Run(s.name+"/"+level.String(), func(t *testing.T) {
				var ends []string
				for _, width := range []int{narrowTerminal, wideTerminal, 0} {
					got := play(t, s, Settings{Level: level, Progress: LiveProgress}, width).stderr
					terminal := &screen{width: 1 << 20}
					terminal.write(t, got)
					ends = append(ends, terminal.shown())
					if strings.Contains(terminal.shown(), "running") {
						t.Errorf("width %d: got a line that changes on the screen at the end:\n%s", width, terminal.shown())
					}
				}
				if ends[0] != ends[1] || ends[1] != ends[2] {
					t.Errorf("screen at the end: got different ordinary lines for the widths:\n%s\n\n%s\n\n%s", ends[0], ends[1], ends[2])
				}

				// Each line that changes fits the width of the terminal.
				clock := sampleStart()
				run := NewRun(RunSetup{
					Header: sampleHeader(), Settings: Settings{Level: level, Progress: LiveProgress}, Stderr: &bytes.Buffer{},
					Now: func() time.Time { return clock }, Width: func() int { return narrowTerminal },
				})
				for i, m := range s.script {
					clock = sampleStart().Add(m.at)
					if m.event == nil {
						run.Tick()
					} else {
						run.Emit(m.event)
					}
					for _, line := range run.region {
						if len([]rune(line)) >= narrowTerminal {
							t.Errorf("line that changes after the entry %d: got %d columns in %q, want fewer than %d", i, len([]rune(line)), line, narrowTerminal)
						}
					}
				}
			})
		}
	}
}

// Progress reports only what is known: no percentage, no progress bar
// and no remaining time. Counts of real units and amounts that a
// component reported are shown.
//
// Spec: CLI-019
func TestRun_HonestProgress(t *testing.T) {
	estimate := regexp.MustCompile(`(?i)%|remaining|estimat|\beta\b|\bleft\b|[#=]{4,}>?`)
	for _, s := range scenarios() {
		for _, progress := range []Progress{PlainLines, LiveProgress} {
			t.Run(s.name+"/"+progress.String(), func(t *testing.T) {
				// What was written up to the end holds the output of
				// every state before it.
				got := play(t, s, Settings{Level: Debug, Progress: progress}, wideTerminal).stderr
				if found := estimate.FindString(got); found != "" {
					t.Fatalf("progress: got %q, which reads as an estimate, in\n%s", found, got)
				}
			})
		}
	}

	t.Run("servers_finished_out_of_the_number_targeted", func(t *testing.T) {
		var stderr bytes.Buffer
		run := NewRun(RunSetup{Header: sampleHeader(), Settings: Settings{Progress: PlainLines}, Stderr: &stderr, Now: sampleStart})
		run.Emit(OperationStarted{Servers: []string{"web-1", "web-2", "web-3", "web-4", "web-5"}})
		run.Emit(ServerFinished{Place: Place{Phase: PhaseRollout, Server: "web-1"}, Outcome: ServerSucceeded})
		run.Emit(ServerFinished{Place: Place{Phase: PhaseRollout, Server: "web-2"}, Outcome: ServerSucceeded})
		if got := stderr.String(); !strings.Contains(got, "rollout web-2: succeeded; 2 of 5 servers finished\n") {
			t.Errorf("standard error: got %q, want the count \"2 of 5 servers\"", got)
		}
	})

	t.Run("amount_reported_by_the_component", func(t *testing.T) {
		tests := []struct {
			bytes int64
			want  string
		}{
			{0, "0 B"},
			{1023, "1023 B"},
			{1024, "1.0 KiB"},
			{1535, "1.4 KiB"},
			{35 << 20, "35.0 MiB"},
			{1<<30 - 1, "1023.9 MiB"},
			{3 << 40, "3.0 TiB"},
			{5000 << 40, "5000.0 TiB"},
		}
		for _, tt := range tests {
			if got := amountText(tt.bytes); got != tt.want {
				t.Errorf("amountText(%d): got %q, want %q", tt.bytes, got, tt.want)
			}
		}
	})
}

// A step whose result is not known is shown as unknown and not as done,
// in every form, and the operation log records it as started and not as
// finished.
//
// Spec: CLI-019, CLI-036
func TestRun_StepWithUnknownResult(t *testing.T) {
	place := Place{Phase: PhaseRollout, Server: "web-2", Service: "web"}
	events := []Event{
		PhaseStarted{Phase: PhaseRollout},
		StepStarted{Place: place, Step: StepStopContainer},
		StepFinished{Place: place, Step: StepStopContainer, Detail: "the connection to web-2 was lost"},
	}
	for _, progress := range []Progress{PlainLines, LiveProgress} {
		t.Run(progress.String(), func(t *testing.T) {
			var stderr, log bytes.Buffer
			run := NewRun(RunSetup{
				Header: sampleHeader(), Settings: Settings{Progress: progress}, Stderr: &stderr, Now: sampleStart,
				Logs: []LogSink{{Name: "log", Writer: &log}},
			})
			for _, e := range events {
				run.Emit(e)
			}
			got := stderr.String()
			if want := "rollout web-2/web: stop_container: unknown (0.0s): the connection to web-2 was lost\n"; !strings.Contains(got, want) {
				t.Errorf("standard error: got %q, want the line %q", got, want)
			}
			if strings.Contains(got, "done") {
				t.Errorf("standard error: got the word done in %q, want the step shown as unknown only", got)
			}
			types := eventTypes(t, log.String())
			if want := "log.header phase.started step.started step.progress"; strings.Join(types, " ") != want {
				t.Errorf("operation log: got the events %q, want %q", strings.Join(types, " "), want)
			}
			last := decodeLog(t, log.String())[3]
			if outcome := last.data(t)["outcome"]; outcome != "unknown" || last.Level != levelWarn {
				t.Errorf("last event: got the outcome %v at the level %q, want unknown at warn", outcome, last.Level)
			}
		})
	}
}

// The verbosity level decides what standard error shows: quiet shows
// warnings and errors only, verbose adds every step with its duration
// and each command, and debug adds the diagnostics. The result on
// standard output and the operation log do not change with the level.
//
// Spec: CLI-021, CLI-035
func TestRun_Verbosity(t *testing.T) {
	s := succeeded()
	for _, progress := range []Progress{PlainLines, LiveProgress} {
		t.Run(progress.String(), func(t *testing.T) {
			outputs := map[Level]played{}
			for _, level := range levels() {
				outputs[level] = play(t, s, Settings{Level: level, Progress: progress}, wideTerminal)
			}
			// A deployment that succeeds without warnings writes nothing
			// to standard error at the level quiet.
			if got := outputs[Quiet].stderr; got != "" {
				t.Errorf("quiet: got %q on standard error, want nothing", got)
			}
			shows := []struct {
				name   string
				text   string
				lowest Level
			}{
				{"progress", "validate", Normal},
				{"output of the build", "#5 [2/4] RUN make build", Normal},
				{"output of a hook", "post-build[1]: the image has 3 layers", Normal},
				{"notice", "web-3: web replace", Normal},
				{"step with its duration", "rollout web-3/web: apply_route: done (0.3s)", Verbose},
				{"command", "command: docker buildx build --tag registry.example/shop:3f9a1c2b .", Verbose},
				{"diagnostic", "the connection to web-1 is shared by 2 sessions", Debug},
			}
			if progress == PlainLines {
				// Plain line output writes the end of every step at the
				// level normal already.
				shows[4].lowest = Normal
			}
			for _, show := range shows {
				for _, level := range levels() {
					if got, want := strings.Contains(outputs[level].stderr, show.text), level >= show.lowest; got != want {
						t.Errorf("%s at the level %s: got shown %t, want %t", show.name, level, got, want)
					}
				}
			}
			for _, level := range levels() {
				if got, want := outputs[level].stdout, outputs[Quiet].stdout; strings.TrimSuffix(got, "\nLog file: "+sampleLogFile+"\n") != want {
					t.Errorf("standard output at the level %s:\n got %q\nwant the result of the level quiet %q", level, got, want)
				}
				if got, want := outputs[level].log, outputs[Quiet].log; got != want {
					t.Errorf("operation log at the level %s: got another content than at the level quiet", level)
				}
			}
			if !strings.Contains(outputs[Quiet].log, `"level":"debug"`) || !strings.Contains(outputs[Quiet].log, "#5 [2/4] RUN make build") {
				t.Errorf("operation log at the level quiet: got no debug events or no output of the build, want both")
			}
		})
	}

	t.Run("quiet_shows_warnings_and_errors", func(t *testing.T) {
		got := play(t, failedOnOne(), Settings{Level: Quiet, Progress: PlainLines}, wideTerminal).stderr
		want := `2026-12-29T10:15:44Z rollout web-2/web: Error: the new container of web did not become ready (rollout.not_ready)
2026-12-29T10:15:44Z rollout web-2/web:   Scope:     server web-2, service web, release 20261229-101502-8b1f4e7a, operation 5c1e9a0b7d3f4e2a8b6c1d0e9f7a5b3c, phase rollout
2026-12-29T10:15:44Z rollout web-2/web:   Cause:     the readiness check failed 6 times in 30s: GET /up returned 503
2026-12-29T10:15:44Z rollout web-2/web:   Observed:  the new container was removed and its log tail kept; release 20261228-170233-0d4e5f6c is still serving
2026-12-29T10:15:44Z rollout web-2/web:   Next:      fix the cause and deploy again
2026-12-29T10:15:44Z rollout web-2/web:                starshift deploy
`
		if got != want {
			t.Errorf("standard error:\n got %s\nwant %s", got, want)
		}
		warned := play(t, withWarnings(), Settings{Level: Quiet, Progress: LiveProgress}, wideTerminal).stderr
		want = "preflight web: Warning: the image of web declares the volume path /var/cache, which no volume covers (image.uncovered_volume)\n" +
			"finalise web-2: Warning: an image beyond the retention limit could not be removed: it is in use (retention.image_not_removed)\n"
		if warned != want {
			t.Errorf("standard error:\n got %s\nwant %s", warned, want)
		}
	})
}

// Colour is used only where the settings state it, never with plain line
// output, and every state is also a word.
//
// Spec: CLI-022
func TestRun_Color(t *testing.T) {
	s := failedOnOne()
	plain := play(t, s, Settings{Level: Debug, Progress: PlainLines, StderrColor: true}, wideTerminal)
	if strings.Contains(plain.stderr, "\x1b") {
		t.Errorf("plain line output: got a control sequence, want none")
	}
	if strings.Contains(plain.stdout, "\x1b") {
		t.Errorf("summary without colour: got a control sequence, want none")
	}
	without := play(t, s, Settings{Level: Debug, Progress: LiveProgress}, wideTerminal)
	strip := regexp.MustCompile(`\x1b\[\d+m`)
	if strip.MatchString(without.stderr) {
		t.Errorf("live progress without colour: got a colour sequence, want none")
	}
	with := play(t, s, Settings{Level: Debug, Progress: LiveProgress, StderrColor: true, StdoutColor: true}, wideTerminal)
	for _, want := range []string{
		"rollout    " + sequenceRed + "failed" + sequenceReset + "   ",
		"validate   " + sequenceGreen + "done" + sequenceReset,
		"rollout    " + sequenceCyan + "running" + sequenceReset,
		sequenceRed + "Error" + sequenceReset + ": the new container of web did not become ready",
	} {
		if !strings.Contains(with.stderr, want) {
			t.Errorf("live progress with colour: got no %q", want)
		}
	}
	for _, want := range []string{
		"Outcome:      " + sequenceRed + "partial" + sequenceReset,
		"  " + sequenceRed + "failed" + sequenceReset + "       ",
		sequenceGreen + "succeeded" + sequenceReset,
		"  rollout    " + sequenceRed + "failed" + sequenceReset,
		sequenceRed + "Error" + sequenceReset + ": ",
	} {
		if !strings.Contains(with.stdout, want) {
			t.Errorf("summary with colour: got no %q in\n%s", want, with.stdout)
		}
	}
	// Without the colour sequences, the text is the text without colour.
	if got := strip.ReplaceAllString(with.stdout, ""); got != without.stdout {
		t.Errorf("summary with the colour sequences removed:\n got %q\nwant the summary without colour %q", got, without.stdout)
	}
	if got := strip.ReplaceAllString(with.stderr, ""); got != without.stderr {
		t.Errorf("live progress with the colour sequences removed: got another text than without colour")
	}
}

// The first signal is stated on standard error with the note that a
// second signal ends starshift at once, at every level.
//
// Spec: CLI-032
func TestRun_FirstSignal(t *testing.T) {
	for _, level := range levels() {
		t.Run(level.String(), func(t *testing.T) {
			var stderr, log bytes.Buffer
			run := NewRun(RunSetup{
				Header: sampleHeader(), Settings: Settings{Level: level, Progress: PlainLines}, Stderr: &stderr, Now: sampleStart,
				Logs: []LogSink{{Name: "log", Writer: &log}},
			})
			run.Emit(SignalReceived{Signal: "SIGTERM", Count: 1})
			want := "2026-12-29T10:15:02Z SIGTERM received: stopping in an orderly way; a second signal ends starshift at once\n"
			if got := stderr.String(); got != want {
				t.Errorf("standard error: got %q, want %q", got, want)
			}
			event := decodeLog(t, log.String())[1]
			if event.Type != logSignal || event.data(t)["signal"] != "SIGTERM" || event.data(t)["count"] != float64(1) {
				t.Errorf("operation log: got the event %q with the data %v, want the signal SIGTERM with the count 1", event.Type, event.data(t))
			}
		})
	}
}

// After an interruption the final summary states the outcome of every
// targeted server, and the last events of the operation log are written.
//
// Spec: CLI-032, CLI-020
func TestRun_InterruptedSummary(t *testing.T) {
	got := play(t, interrupted(), Settings{Progress: PlainLines}, wideTerminal)
	for _, want := range []string{
		"deploy: interrupted by a signal\n",
		"  Duration:     12.9s\n",
		"  Outcome:      interrupted (exit class 130)\n",
		"  State after:  unchanged: what is being served did not change\n",
		"  web-1   1      failed   20261228-170233-0d4e5f6c  20261228-170233-0d4e5f6c  9.6s      web: interrupted before the new container was ready\n",
		"  web-3   1      failed   ",
		"Error: the deployment was interrupted by SIGINT (interrupted.signal)\n",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("summary: got no %q in\n%s", want, got.stdout)
		}
	}
	events := decodeLog(t, got.log)
	last := events[len(events)-1]
	if last.Type != logOperationFinished || last.data(t)["outcome"] != "interrupted" || last.data(t)["exit_class"] != float64(130) || last.data(t)["state_after"] != "unchanged" {
		t.Errorf("last event of the operation log: got %q with the data %v, want operation.finished with the outcome interrupted, the class 130 and the state unchanged", last.Type, last.data(t))
	}
}

// The second signal is stated in one line on standard error that says
// that the state on servers can be incomplete and names the operation
// identifier, status, recover and running the command again.
//
// Spec: CLI-033
func TestRun_SecondSignal(t *testing.T) {
	for _, progress := range []Progress{PlainLines, LiveProgress} {
		t.Run(progress.String(), func(t *testing.T) {
			var stderr bytes.Buffer
			run := NewRun(RunSetup{Header: sampleHeader(), Settings: Settings{Level: Quiet, Progress: progress}, Stderr: &stderr, Now: sampleStart})
			run.Emit(SignalReceived{Signal: "SIGINT", Count: 1})
			stderr.Reset()
			run.Emit(SignalReceived{Signal: "SIGINT", Count: 2})
			got := stderr.String()
			if strings.Count(got, "\n") != 1 {
				t.Errorf("standard error: got %q, want one line", got)
			}
			for _, want := range []string{"the state on servers can be incomplete", sampleOperation, "starshift status", "starshift recover", "run the command again"} {
				if !strings.Contains(got, want) {
					t.Errorf("standard error: got %q, want it to name %q", got, want)
				}
			}
		})
	}
}

// The line of the end at once goes to the writer that is given for it, and
// nothing of it to the standard error of the run, which is shut for the
// command. The operation log records the signal. The line is also written
// when the run has finished and the process ends at once all the same.
//
// Spec: CLI-033, CLI-025
func TestRun_EmitLast(t *testing.T) {
	for _, event := range []Event{SignalReceived{Signal: "SIGTERM", Count: 2}, StopLimitReached{Limit: time.Minute}} {
		for _, finished := range []bool{false, true} {
			t.Run(fmt.Sprintf("%T_finished_%t", event, finished), func(t *testing.T) {
				var stderr, past, log bytes.Buffer
				run := NewRun(RunSetup{
					Header: sampleHeader(), Settings: Settings{Level: Quiet, Progress: PlainLines}, Stderr: &stderr, Now: sampleStart,
					Logs: []LogSink{{Name: "log", Writer: &log}},
				})
				if finished {
					if _, err := run.Finish(Final{Class: exit.Success}); err != nil {
						t.Fatalf("Finish: got error %v, want none", err)
					}
				}
				stderr.Reset()
				log.Reset()
				run.EmitLast(event, &past)
				if got := past.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "ending at once") || !strings.Contains(got, sampleOperation) {
					t.Errorf("line of the end at once: got %q, want one line with the operation identifier", got)
				}
				if stderr.Len() != 0 {
					t.Errorf("standard error of the run: got %q, want nothing", stderr.String())
				}
				if _, signal := event.(SignalReceived); signal && (log.Len() == 0) != finished {
					t.Errorf("operation log: got %q, want the signal exactly before the end of the run", log.String())
				}
			})
		}
	}
}

// A signal that arrives after the work of the command has finished
// changes nothing: an event after the end has no effect.
//
// Spec: CLI-032
func TestRun_EventAfterTheEnd(t *testing.T) {
	var stdout, stderr, log bytes.Buffer
	run := NewRun(RunSetup{
		Header: sampleHeader(), Settings: Settings{Progress: PlainLines}, Stdout: &stdout, Stderr: &stderr, Now: sampleStart,
		Logs: []LogSink{{Name: "log", Writer: &log}},
	})
	first, err := run.Finish(Final{Class: exit.Success})
	if err != nil {
		t.Fatalf("Finish: got error %v, want none", err)
	}
	before := []string{stdout.String(), stderr.String(), log.String()}
	run.Emit(SignalReceived{Signal: "SIGINT", Count: 1})
	run.Tick()
	second, err := run.Finish(Final{Class: exit.Success})
	if err != nil {
		t.Fatalf("second Finish: got error %v, want none", err)
	}
	after := []string{stdout.String(), stderr.String(), log.String()}
	for i, name := range []string{"standard output", "standard error", "operation log"} {
		if before[i] != after[i] {
			t.Errorf("%s after the end: got %q, want it unchanged %q", name, after[i], before[i])
		}
	}
	if first.Outcome != second.Outcome || first.Class != second.Class {
		t.Errorf("second summary: got the outcome %q and the class %d, want those of the first", second.Outcome, second.Class)
	}
}

// When a stream cannot be written, the command goes on to its end: the
// operation log holds every event, and Finish states what failed.
//
// Spec: CLI-016
func TestRun_ClosedStreams(t *testing.T) {
	closed := errors.New("the pipe is closed")
	for _, progress := range []Progress{PlainLines, LiveProgress} {
		t.Run(progress.String(), func(t *testing.T) {
			var log bytes.Buffer
			s := failedOnOne()
			clock := sampleStart()
			run := NewRun(RunSetup{
				Header: sampleHeader(), Settings: Settings{Progress: progress},
				Stdout: failingWriter{closed}, Stderr: failingWriter{closed},
				Logs: []LogSink{{Name: sampleLogFile, Writer: &log}}, LogFile: sampleLogFile,
				Now: func() time.Time { return clock },
			})
			for _, m := range s.script {
				clock = sampleStart().Add(m.at)
				if m.event == nil {
					run.Tick()
					continue
				}
				run.Emit(m.event)
			}
			clock = sampleStart().Add(s.finalAt)
			summary, err := run.Finish(s.final)
			if !errors.Is(err, closed) || !strings.Contains(err.Error(), "standard output") || !strings.Contains(err.Error(), "standard error") {
				t.Errorf("Finish: got error %v, want one that names both streams", err)
			}
			if summary.Class != exit.Partial || len(summary.Servers) != 3 {
				t.Errorf("summary: got the class %d and %d servers, want the result of the command", summary.Class, len(summary.Servers))
			}
			// The result remains in the operation log.
			want := play(t, s, Settings{Progress: progress}, wideTerminal).log
			if log.String() != want {
				t.Errorf("operation log: got another content than with streams that can be written")
			}
			events := decodeLog(t, log.String())
			if last := events[len(events)-1]; !strings.Contains(last.Message, "Servers:\n") {
				t.Errorf("last event of the operation log: got the message %q, want the final summary", last.Message)
			}
		})
	}
}

// Every form of output is written through the writers that the caller
// passes in, so that a writer that redacts covers all of them: the
// progress, the errors, the final summary and the operation log.
//
// Spec: CLI-026
func TestRun_EveryFormPassesThroughTheWritersOfTheCaller(t *testing.T) {
	const value, marker = "hunter2-token", "[redacted]"
	for _, progress := range []Progress{PlainLines, LiveProgress} {
		t.Run(progress.String(), func(t *testing.T) {
			var stdout, stderr, log bytes.Buffer
			run := NewRun(RunSetup{
				Header:   sampleHeader(),
				Settings: Settings{Level: Debug, Progress: progress},
				Stdout:   replacingWriter{&stdout, value, marker},
				Stderr:   replacingWriter{&stderr, value, marker},
				Logs:     []LogSink{{Name: "log", Writer: replacingWriter{&log, value, marker}}},
				Now:      sampleStart,
			})
			place := Place{Phase: PhaseCheck}
			run.Emit(HookOutput{Place: place, Point: "post-build", Entry: "post-build[1]", Line: "token=" + value})
			run.Emit(StepOutput{Place: place, Step: "build_image", Line: "ARG TOKEN=" + value})
			run.Emit(ContainerOutput{Place: place, Container: "web", Stream: "stderr", Line: value})
			run.Emit(CommandRun{Place: place, Arguments: []string{"env", "TOKEN=" + value}})
			run.Emit(Diagnostic{Place: place, Text: "header " + value})
			run.Emit(Notice{Place: place, Text: "plan with " + value})
			run.Emit(Warned{Place: place, Code: "sample.warning", Message: "warning with " + value})
			run.Emit(Errored{Err: &exit.StructuredError{Class: exit.Failed, Code: "sample.error", Message: "failed with " + value, Cause: value, Observed: value}})
			if _, err := run.Finish(Final{Class: exit.Failed}); err != nil {
				t.Fatalf("Finish: got error %v, want none", err)
			}
			for name, got := range map[string]string{"standard output": stdout.String(), "standard error": stderr.String(), "operation log": log.String()} {
				if strings.Contains(got, value) {
					t.Errorf("%s: got the value in %q, want only the marker", name, got)
				}
				if !strings.Contains(got, marker) {
					t.Errorf("%s: got no marker in %q, want the text of the events", name, got)
				}
			}
		})
	}
}

// replacingWriter stands for a writer that redacts: it replaces a value
// in each write.
type replacingWriter struct {
	w             *bytes.Buffer
	value, marker string
}

func (r replacingWriter) Write(p []byte) (int, error) {
	if _, err := r.w.WriteString(strings.ReplaceAll(string(p), r.value, r.marker)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Events arrive from several goroutines when the servers of a batch are
// worked on at the same time.
func TestRun_ConcurrentEvents(t *testing.T) {
	for _, progress := range []Progress{PlainLines, LiveProgress} {
		t.Run(progress.String(), func(t *testing.T) {
			var stdout, stderr, log bytes.Buffer
			run := NewRun(RunSetup{
				Header: sampleHeader(), Settings: Settings{Level: Debug, Progress: progress}, Stdout: &stdout, Stderr: &stderr,
				Logs: []LogSink{{Name: "log", Writer: &log}},
			})
			servers := []string{"web-1", "web-2", "web-3", "web-4"}
			run.Emit(OperationStarted{Servers: servers})
			var group sync.WaitGroup
			for _, server := range servers {
				group.Go(func() {
					place := Place{Phase: PhaseRollout, Server: server, Service: "web"}
					run.Emit(ServerStarted{Place: Place{Phase: PhaseRollout, Server: server}})
					for range 50 {
						run.Emit(StepStarted{Place: place, Step: StepCreateContainer})
						run.Tick()
						run.Emit(StepFinished{Place: place, Step: StepCreateContainer, State: StateDone})
					}
					run.Emit(ServerFinished{Place: Place{Phase: PhaseRollout, Server: server}, Outcome: ServerSucceeded})
				})
			}
			group.Wait()
			summary, err := run.Finish(Final{Class: exit.Success})
			if err != nil {
				t.Fatalf("Finish: got error %v, want none", err)
			}
			for _, server := range summary.Servers {
				if server.Outcome != ServerSucceeded {
					t.Errorf("server %s: got the outcome %q, want %q", server.Name, server.Outcome, ServerSucceeded)
				}
			}
			events := decodeLog(t, log.String())
			if want := 1 + 1 + 4*(2+100) + 1; len(events) != want {
				t.Errorf("operation log: got %d events, want %d", len(events), want)
			}
			for i, event := range events {
				if event.Seq != int64(i+1) {
					t.Fatalf("event %d: got the position %d, want %d", i+1, event.Seq, i+1)
				}
			}
		})
	}
}
