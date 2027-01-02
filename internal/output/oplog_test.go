package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// loggedEvent is an event as a line of the operation log holds it.
type loggedEvent struct {
	Seq       int64           `json:"seq"`
	Time      string          `json:"time"`
	Type      string          `json:"type"`
	Level     string          `json:"level"`
	Operation string          `json:"operation"`
	Phase     *string         `json:"phase"`
	Server    *string         `json:"server"`
	Service   *string         `json:"service"`
	Release   *string         `json:"release"`
	Step      *string         `json:"step"`
	ElapsedMS int64           `json:"elapsed_ms"`
	Message   string          `json:"message"`
	Data      json.RawMessage `json:"data"`
}

// data returns the data of the event.
func (e loggedEvent) data(t *testing.T) map[string]any {
	t.Helper()
	var data map[string]any
	if err := json.Unmarshal(e.Data, &data); err != nil {
		t.Fatalf("data of the event %d: got error %v, want a JSON object", e.Seq, err)
	}
	return data
}

// eventMembers returns the members of every event, in their order.
func eventMembers() []string {
	return []string{"seq", "time", "type", "level", "operation", "phase", "server", "service", "release", "step", "elapsed_ms", "message", "data"}
}

// decodeLog reads an operation log. Every line must be one JSON object
// with exactly the members of an event, in their order.
func decodeLog(t *testing.T, text string) []loggedEvent {
	t.Helper()
	if text != "" && !strings.HasSuffix(text, "\n") {
		t.Fatalf("operation log: got an incomplete last line, want every line complete")
	}
	var events []loggedEvent
	for line := range strings.Lines(text) {
		decoder := json.NewDecoder(strings.NewReader(line))
		decoder.DisallowUnknownFields()
		var event loggedEvent
		if err := decoder.Decode(&event); err != nil {
			t.Fatalf("line %q: got error %v, want one JSON object with the members of an event", line, err)
		}
		at := 0
		for _, member := range eventMembers() {
			next := strings.Index(line[at:], `"`+member+`":`)
			if next < 0 {
				t.Fatalf("line %q: got no member %q after the members before it, want every member in the order of the table", line, member)
			}
			at += next
		}
		events = append(events, event)
	}
	return events
}

// eventTypes returns the types of the events of an operation log.
func eventTypes(t *testing.T, text string) []string {
	t.Helper()
	var types []string
	for _, event := range decodeLog(t, text) {
		types = append(types, event.Type)
	}
	return types
}

// dataMembers returns the members of the data of each event type. The
// data of the debug type is not specified.
func dataMembers() map[string][]string {
	span := []string{"outcome", "duration_ms"}
	step := []string{"outcome", "duration_ms", "detail"}
	hook := []string{"hook_point", "entry", "status", "exit_code", "duration_ms", "line"}
	return map[string][]string{
		logHeader:            {"schema", "tool_version", "command", "arguments", "alias", "project", "environment", "platform"},
		logOperationStarted:  {"servers", "services", "release", "version"},
		logPhaseStarted:      span,
		logPhaseFinished:     span,
		logServerStarted:     span,
		logServerFinished:    span,
		logServiceStarted:    span,
		logServiceFinished:   span,
		logStepStarted:       step,
		logStepProgress:      step,
		logStepOutput:        {"line"},
		logStepFinished:      step,
		logHookStarted:       hook,
		logHookOutput:        hook,
		logHookFinished:      hook,
		logContainerOutput:   {"container", "stream", "line"},
		logConfirmation:      {"question", "answer"},
		logSignal:            {"signal", "count"},
		logNotice:            {},
		logWarning:           {"code"},
		logError:             {"class", "code", "message", "scope", "cause", "observed", "next"},
		logOperationFinished: {"outcome", "exit_class", "state_after", "duration_ms", "omitted_events"},
	}
}

// The operation log is in JSON-lines form: every line is one JSON object
// with the members of an event, the first has the type log.header with
// the schema identifier, the last the type operation.finished, the
// position increases by 1 from 1, and every event has one of the types
// with the data of its type.
//
// Spec: CLI-025, CLI-024
func TestOperationLog_Form(t *testing.T) {
	timeForm := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)
	members := dataMembers()
	for _, s := range scenarios() {
		t.Run(s.name, func(t *testing.T) {
			events := decodeLog(t, play(t, s, Settings{Progress: PlainLines}, wideTerminal).log)
			if len(events) < 3 {
				t.Fatalf("operation log: got %d events, want those of the sequence", len(events))
			}
			if first := events[0]; first.Type != logHeader || first.data(t)["schema"] != "operation-log/v1" {
				t.Errorf("first event: got the type %q and the schema %v, want log.header and operation-log/v1", first.Type, first.data(t)["schema"])
			}
			if last := events[len(events)-1]; last.Type != logOperationFinished {
				t.Errorf("last event: got the type %q, want operation.finished", last.Type)
			}
			elapsed := int64(0)
			for i, event := range events {
				if event.Seq != int64(i+1) {
					t.Fatalf("event %d: got the position %d, want %d", i+1, event.Seq, i+1)
				}
				if !timeForm.MatchString(event.Time) {
					t.Errorf("event %d: got the time %q, want a timestamp in UTC with milliseconds", event.Seq, event.Time)
				}
				if event.ElapsedMS < elapsed {
					t.Errorf("event %d: got %dms since the start after %dms, want a time that does not go back", event.Seq, event.ElapsedMS, elapsed)
				}
				elapsed = event.ElapsedMS
				if !slices.Contains([]string{levelDebug, levelInfo, levelWarn, levelError}, event.Level) {
					t.Errorf("event %d: got the level %q, want debug, info, warn or error", event.Seq, event.Level)
				}
				if event.Operation != sampleOperation {
					t.Errorf("event %d: got the operation %q, want %q", event.Seq, event.Operation, sampleOperation)
				}
				if event.Type == logDebug {
					if event.Level != levelDebug {
						t.Errorf("event %d of the type debug: got the level %q, want debug", event.Seq, event.Level)
					}
					continue
				}
				want, known := members[event.Type]
				if !known {
					t.Errorf("event %d: got the type %q, want one of the types of the operation log", event.Seq, event.Type)
					continue
				}
				data := event.data(t)
				if len(data) != len(want) {
					t.Errorf("event %d of the type %s: got the data %s, want exactly the members %v", event.Seq, event.Type, event.Data, want)
				}
				for _, member := range want {
					if _, present := data[member]; !present {
						t.Errorf("event %d of the type %s: got no member %q in the data %s", event.Seq, event.Type, member, event.Data)
					}
				}
			}
		})
	}
}

// The first event identifies the invocation: the version, the command,
// the arguments, the alias, the project, the environment and the
// platform.
//
// Spec: CLI-025, CLI-038
func TestOperationLog_Header(t *testing.T) {
	var log bytes.Buffer
	header := sampleHeader()
	header.Alias = "ship"
	NewRun(RunSetup{Header: header, Stderr: &bytes.Buffer{}, Now: sampleStart, Logs: []LogSink{{Name: "log", Writer: &log}}})
	want := `{"seq":1,"time":"2026-12-29T10:15:02.000Z","type":"log.header","level":"info","operation":"5c1e9a0b7d3f4e2a8b6c1d0e9f7a5b3c",` +
		`"phase":null,"server":null,"service":null,"release":null,"step":null,"elapsed_ms":0,"message":"starshift 1.4.0: deploy",` +
		`"data":{"schema":"operation-log/v1","tool_version":"1.4.0","command":"deploy","arguments":["deploy","--version","3f9a1c2b"],` +
		`"alias":"ship","project":"shop","environment":"production","platform":"linux/amd64"}}` + "\n"
	if got := log.String(); got != want {
		t.Errorf("first line:\n got %s\nwant %s", got, want)
	}
}

// A command that decides its release after its targets are known reports
// it when it is decided: the events before name no release, the events
// after it and the final summary name it.
//
// Spec: CLI-025, CLI-020
func TestOperationLog_ReleaseDecidedLater(t *testing.T) {
	var log, stderr bytes.Buffer
	run := NewRun(RunSetup{
		Header: sampleHeader(), Settings: Settings{Progress: PlainLines}, Stderr: &stderr,
		Logs: []LogSink{{Name: "log", Writer: &log}}, Now: sampleStart,
	})
	run.Emit(OperationStarted{Servers: []string{"web-2"}, Services: []string{"web"}, Version: sampleVersion})
	run.Emit(PhaseStarted{Phase: PhaseLock})
	run.Emit(ReleaseDecided{Release: sampleRelease})
	run.Emit(PhaseFinished{Phase: PhaseLock, State: StateDone})
	summary, err := run.Finish(Final{Class: exit.Success})
	if err != nil {
		t.Fatalf("Finish: got error %v, want none", err)
	}
	if summary.Release != sampleRelease || summary.Version != sampleVersion {
		t.Errorf("summary: got the release %q and the version %q, want %q and %q", summary.Release, summary.Version, sampleRelease, sampleVersion)
	}
	lines := strings.Split(strings.TrimSuffix(log.String(), "\n"), "\n")
	for i, want := range map[int]string{
		1: `"type":"operation.started","level":"info","operation":"5c1e9a0b7d3f4e2a8b6c1d0e9f7a5b3c","phase":null,"server":null,"service":null,"release":null`,
		2: `"type":"phase.started","level":"info","operation":"5c1e9a0b7d3f4e2a8b6c1d0e9f7a5b3c","phase":"lock","server":null,"service":null,"release":null`,
		3: `"type":"debug","level":"debug","operation":"5c1e9a0b7d3f4e2a8b6c1d0e9f7a5b3c","phase":null,"server":null,"service":null,"release":"` + sampleRelease + `"`,
		4: `"type":"phase.finished","level":"info","operation":"5c1e9a0b7d3f4e2a8b6c1d0e9f7a5b3c","phase":"lock","server":null,"service":null,"release":"` + sampleRelease + `"`,
	} {
		if !strings.Contains(lines[i], want) {
			t.Errorf("line %d:\n got %s\nwant it to hold %s", i+1, lines[i], want)
		}
	}
	if want := "release " + sampleRelease; !strings.Contains(stderr.String(), want) {
		t.Errorf("standard error: got %q, want a line that holds %q", stderr.String(), want)
	}
}

// The scope of an event names the phase, the server, the service, the
// release and the step, and the data what the type states: the outcome
// and the duration of an end, the exit code of a hook entry, the answer
// to a confirmation, the structured error.
//
// Spec: CLI-025
func TestOperationLog_ScopeAndData(t *testing.T) {
	var log bytes.Buffer
	clock := sampleStart()
	run := NewRun(RunSetup{
		Header: sampleHeader(), Stderr: &bytes.Buffer{}, Logs: []LogSink{{Name: "log", Writer: &log}},
		Now: func() time.Time { return clock },
	})
	place := Place{Phase: PhaseRollout, Server: "web-2", Service: "web"}
	run.Emit(OperationStarted{Servers: []string{"web-2"}, Services: []string{"web"}, Release: sampleRelease, Version: sampleVersion})
	run.Emit(StepStarted{Place: place, Step: StepWaitReady, Waits: "readiness", Limit: 30 * time.Second})
	run.Emit(HookStarted{Place: Place{Phase: PhaseRollout}, Point: "pre-switch", Entry: "migrate"})
	clock = clock.Add(1500 * time.Millisecond)
	run.Emit(StepFinished{Place: place, Step: StepWaitReady, State: StateFailed, Detail: "GET /up returned 503"})
	run.Emit(HookFinished{Place: Place{Phase: PhaseRollout}, Point: "pre-switch", Entry: "migrate", State: StateFailed, Exited: true, ExitCode: 3})
	run.Emit(Confirmed{Question: "Remove the service cron?", Answer: AnswerPreset})
	run.Emit(Errored{Err: notReady("web-2")})
	if _, err := run.Finish(Final{Class: exit.Failed, StateAfter: AfterUnchanged}); err != nil {
		t.Fatalf("Finish: got error %v, want none", err)
	}
	lines := strings.Split(strings.TrimSuffix(log.String(), "\n"), "\n")
	scope := `"phase":"rollout","server":"web-2","service":"web","release":"20261229-101502-8b1f4e7a","step":"wait_ready"`
	for i, want := range map[int]string{
		1: `"type":"operation.started","level":"info"`,
		2: scope + `,"elapsed_ms":0,"message":"waiting for readiness (limit 30s)","data":{"outcome":null,"duration_ms":null,"detail":"waiting for readiness (limit 30s)"}`,
		3: `"type":"hook.started","level":"info","operation":"5c1e9a0b7d3f4e2a8b6c1d0e9f7a5b3c","phase":"rollout","server":null,"service":null,` +
			`"release":"20261229-101502-8b1f4e7a","step":null,"elapsed_ms":0,"message":"hook pre-switch migrate: started",` +
			`"data":{"hook_point":"pre-switch","entry":"migrate","status":null,"exit_code":null,"duration_ms":null,"line":null}`,
		4: `"type":"step.finished","level":"error","operation":"5c1e9a0b7d3f4e2a8b6c1d0e9f7a5b3c",` + scope +
			`,"elapsed_ms":1500,"message":"wait_ready: failed (1.5s): GET /up returned 503","data":{"outcome":"failed","duration_ms":1500,"detail":"GET /up returned 503"}`,
		5: `"type":"hook.finished","level":"error"`,
		6: `"type":"confirmation","level":"info"`,
		7: `"type":"error","level":"error","operation":"5c1e9a0b7d3f4e2a8b6c1d0e9f7a5b3c","phase":"rollout","server":"web-2","service":"web"`,
		8: `"data":{"outcome":"failed","exit_class":1,"state_after":"unchanged","duration_ms":1500,"omitted_events":0}`,
	} {
		if !strings.Contains(lines[i], want) {
			t.Errorf("line %d:\n got %s\nwant it to hold %s", i+1, lines[i], want)
		}
	}
	for i, want := range map[int]string{
		5: `"data":{"hook_point":"pre-switch","entry":"migrate","status":"failed","exit_code":3,"duration_ms":1500,"line":null}`,
		6: `"data":{"question":"Remove the service cron?","answer":"preset"}`,
		7: `"data":{"class":1,"code":"rollout.not_ready","message":"the new container of web did not become ready","scope":{"server":"web-2","service":"web",`,
	} {
		if !strings.Contains(lines[i], want) {
			t.Errorf("line %d:\n got %s\nwant it to hold %s", i+1, lines[i], want)
		}
	}
}

// writes records every write to a sink.
type writes struct {
	all []string
}

func (w *writes) Write(p []byte) (int, error) {
	w.all = append(w.all, string(p))
	return len(p), nil
}

// Every event is written when it occurs, as one write of one complete
// line, and nothing is collected until the end. After the death of the
// process at any point, the log holds every event up to that point, and
// a step in progress has its start without its end.
//
// Spec: CLI-036, CLI-025
func TestOperationLog_WrittenAsEventsOccur(t *testing.T) {
	for _, s := range scenarios() {
		t.Run(s.name, func(t *testing.T) {
			sink := &writes{}
			clock := sampleStart()
			run := NewRun(RunSetup{
				Header: sampleHeader(), Settings: Settings{Level: Quiet}, Stderr: &bytes.Buffer{},
				Logs: []LogSink{{Name: "log", Writer: sink}},
				Now:  func() time.Time { return clock },
			})
			if len(sink.all) != 1 {
				t.Fatalf("writes before the first event: got %d, want the one of the first line", len(sink.all))
			}
			full := play(t, s, Settings{Level: Quiet}, wideTerminal).log
			// open holds the steps in progress by the sequence, and
			// logged those by the log.
			open, logged := map[string]bool{}, map[string]bool{}
			for i, m := range s.script {
				clock = sampleStart().Add(m.at)
				if m.event == nil {
					run.Tick()
					continue
				}
				before := len(sink.all)
				run.Emit(m.event)
				if len(sink.all) != before+1 {
					t.Fatalf("writes for the entry %d (%T): got %d, want one when the event occurs", i, m.event, len(sink.all)-before)
				}
				// The process dies here: the log holds every event so far.
				written := strings.Join(sink.all, "")
				if !strings.HasPrefix(full, written) {
					t.Fatalf("log after the entry %d: got a content that is no beginning of the complete log", i)
				}
				events := decodeLog(t, sink.all[len(sink.all)-1])
				if len(events) != 1 {
					t.Fatalf("write for the entry %d: got %d lines, want one complete line", i, len(events))
				}
				switch e := m.event.(type) {
				case StepStarted:
					open[stepSource(e.Place, e.Step)] = true
				case StepFinished:
					delete(open, stepSource(e.Place, e.Step))
				}
				noteStep(logged, events[0])
				if len(logged) != len(open) {
					t.Fatalf("log after the entry %d: got %d steps that are started and not finished, want %d", i, len(logged), len(open))
				}
			}
			if len(open) != 0 {
				t.Fatalf("steps in progress at the end of the sequence: got %d, want none", len(open))
			}
		})
	}
}

// noteStep takes an event of a log into the set of the steps that have
// a start and no end.
func noteStep(open map[string]bool, event loggedEvent) {
	text := func(member *string) string {
		if member == nil {
			return ""
		}
		return *member
	}
	key := stepSource(Place{Phase: Phase(text(event.Phase)), Server: text(event.Server), Service: text(event.Service)}, Step(text(event.Step)))
	switch event.Type {
	case logStepStarted:
		open[key] = true
	case logStepFinished:
		delete(open, key)
	}
}

// smallLimits returns the limits of a log file divided by 1024: 41 KiB
// with every event, 49 KiB for the other levels, 50 KiB in all, and a
// kept end of 1 KiB for an output that was cut.
func smallLimits() logLimits {
	return logLimits{full: 41 << 10, cut: 49 << 10, total: 50 << 10, end: 512, tail: 1 << 10}
}

// limitedRun returns a run whose log has the limits, and the buffer that
// holds the log.
func limitedRun(limits logLimits) (*Run, *bytes.Buffer, *bytes.Buffer) {
	var log, stderr bytes.Buffer
	run := newRun(RunSetup{
		Header: sampleHeader(), Settings: Settings{Progress: PlainLines, Level: Quiet}, Stderr: &stderr, Now: sampleStart,
		Logs: []LogSink{{Name: "log", Writer: &log}},
	}, limits)
	return run, &log, &stderr
}

// count returns the number of events of a log that match.
func count(events []loggedEvent, match func(loggedEvent) bool) int {
	n := 0
	for _, event := range events {
		if match(event) {
			n++
		}
	}
	return n
}

// isWarning returns a match for the warnings with a code.
func isWarning(t *testing.T, code WarningCode) func(loggedEvent) bool {
	t.Helper()
	return func(event loggedEvent) bool {
		return event.Type == logWarning && event.data(t)["code"] == string(code)
	}
}

// checkCutOutput checks the log of a hook entry that printed lines of
// one length, far more than a log file holds, and then the line "done":
// the file is not larger than its limit and holds one log.truncated
// event, one log.output_cut event with the number of bytes left out, the
// kept end of the output with the line "done", and operation.finished as
// its last line. A line of the log that is longer than 1 KiB is taken for
// an event of the output without reading it.
func checkCutOutput(t *testing.T, log string, limits logLimits, lines, length int) {
	t.Helper()
	if int64(len(log)) > limits.total {
		t.Errorf("size of the log: got %d bytes, want at most %d", len(log), limits.total)
	}
	var events []loggedEvent
	for line := range strings.Lines(log) {
		if len(line) > 1024 {
			events = append(events, loggedEvent{Seq: int64(len(events) + 1), Type: logHookOutput, Data: nil})
			continue
		}
		events = append(events, decodeLog(t, line)...)
	}
	for i, event := range events {
		if event.Seq != int64(i+1) {
			t.Fatalf("event %d: got the position %d, want %d", i+1, event.Seq, i+1)
		}
	}
	if got := count(events, isWarning(t, WarningLogTruncated)); got != 1 {
		t.Errorf("log.truncated events: got %d, want 1", got)
	}
	cut := slices.IndexFunc(events, isWarning(t, WarningLogOutputCut))
	if cut < 0 || count(events, isWarning(t, WarningLogOutputCut)) != 1 {
		t.Fatalf("log.output_cut events: got %d, want 1", count(events, isWarning(t, WarningLogOutputCut)))
	}
	// Before the cut the file holds the output up to the first limit,
	// and after it the kept end, up to the end of the hook entry.
	end := slices.IndexFunc(events, func(e loggedEvent) bool { return e.Type == logHookFinished })
	if end < cut {
		t.Fatalf("hook.finished: got it at the position %d before log.output_cut at %d, want it after the kept end", end+1, cut+1)
	}
	kept, written := int64(0), int64(0)
	for i, event := range events {
		if event.Type != logHookOutput {
			continue
		}
		size := int64(length) + 1
		if event.Data != nil {
			size = int64(len(event.data(t)["line"].(string))) + 1
		}
		written += size
		if i > cut {
			kept += size
		}
	}
	if kept == 0 || kept > int64(limits.tail) {
		t.Errorf("kept end of the output: got %d bytes, want some and at most %d", kept, limits.tail)
	}
	if last := events[end-1]; last.Type != logHookOutput || last.Data == nil || last.data(t)["line"] != "done" {
		t.Errorf("last line of the kept end: got the event %s with the data %s, want the line \"done\"", last.Type, last.Data)
	}
	printed := int64(lines)*int64(length+1) + int64(len("done\n"))
	if got, want := events[cut].data(t)["omitted_bytes"], float64(printed-written); got != want {
		t.Errorf("log.output_cut: got %v bytes left out, want %v: what was printed and is not in the file", got, want)
	}
	last := events[len(events)-1]
	if last.Type != logOperationFinished || last.data(t)["omitted_events"] != float64(0) {
		t.Errorf("last line: got %s with the data %s, want operation.finished with no omitted event", last.Type, last.Data)
	}
}

// A hook entry prints far more than a log file holds: the file stays
// within its limit, and the end of the output is kept.
//
// Spec: CLI-035
func TestOperationLog_OutputCut(t *testing.T) {
	tests := []struct {
		name   string
		limits logLimits
		line   string
		lines  int
	}{
		// 200 KiB of output with the limits divided by 1024.
		{name: "scaled", limits: smallLimits(), line: strings.Repeat("x", 99), lines: 2048},
		// 200 MiB of output with the limits of a log file.
		{name: "full_size", limits: defaultLogLimits(), line: strings.Repeat("x", 16383), lines: 12800},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run, log, _ := limitedRun(tt.limits)
			place := Place{Phase: PhasePreflight}
			run.Emit(HookStarted{Place: place, Point: "pre-deploy", Entry: "pre-deploy[1]"})
			for range tt.lines {
				run.Emit(HookOutput{Place: place, Point: "pre-deploy", Entry: "pre-deploy[1]", Line: tt.line})
			}
			run.Emit(HookOutput{Place: place, Point: "pre-deploy", Entry: "pre-deploy[1]", Line: "done"})
			run.Emit(HookFinished{Place: place, Point: "pre-deploy", Entry: "pre-deploy[1]", State: StateDone, Exited: true})
			if _, err := run.Finish(Final{Class: exit.Success}); err != nil {
				t.Fatalf("Finish: got error %v, want none", err)
			}
			checkCutOutput(t, log.String(), tt.limits, tt.lines, len(tt.line))
		})
	}
}

// Many hook entries print more than a log file holds: the file stays
// within its limit, and its last line is operation.finished with the
// number of events that were left out.
//
// Spec: CLI-035
func TestOperationLog_ManyOutputs(t *testing.T) {
	tests := []struct {
		name   string
		limits logLimits
		line   string
		lines  int
	}{
		// 1,000 hook entries print 1 KiB each, with the limits divided by 1024.
		{name: "scaled", limits: smallLimits(), line: strings.Repeat("x", 127), lines: 8},
		// 1,000 hook entries print 1 MiB each, with the limits of a log file.
		{name: "full_size", limits: defaultLogLimits(), line: strings.Repeat("x", 65535), lines: 16},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run, log, stderr := limitedRun(tt.limits)
			place := Place{Phase: PhasePreflight}
			for i := range 1000 {
				entry := "entry-" + string(rune('a'+i%26)) + "-" + strings.Repeat("i", i/26)
				run.Emit(HookStarted{Place: place, Point: "pre-deploy", Entry: entry})
				for range tt.lines {
					run.Emit(HookOutput{Place: place, Point: "pre-deploy", Entry: entry, Line: tt.line})
				}
				run.Emit(HookFinished{Place: place, Point: "pre-deploy", Entry: entry, State: StateDone, Exited: true})
			}
			summary, err := run.Finish(Final{Class: exit.Success})
			if err != nil {
				t.Fatalf("Finish: got error %v, want none", err)
			}
			if int64(log.Len()) > tt.limits.total {
				t.Errorf("size of the log: got %d bytes, want at most %d", log.Len(), tt.limits.total)
			}
			text := log.String()
			lines := strings.Count(text, "\n")
			last := decodeLog(t, text[strings.LastIndex(strings.TrimSuffix(text, "\n"), "\n")+1:])[0]
			omitted, _ := last.data(t)["omitted_events"].(float64)
			if last.Type != logOperationFinished || omitted <= 0 {
				t.Errorf("last line: got %s with the data %s, want operation.finished with omitted events", last.Type, last.Data)
			}
			if last.Seq != int64(lines) {
				t.Errorf("position of the last line: got %d, want %d: the positions have no gap", last.Seq, lines)
			}
			// The warning that the file reached its limit is shown once.
			want := "Warning: the local log file reached its size limit: debug events and the output of builds, hooks and containers are left out from here on (log.truncated)\n"
			if got := stderr.String(); !strings.HasSuffix(got, want) || strings.Count(got, "\n") != 1 {
				t.Errorf("standard error: got %q, want the one warning %q", got, want)
			}
			if len(summary.Warnings) != 1 || summary.Warnings[0].Code != WarningLogTruncated {
				t.Errorf("warnings of the summary: got %v, want the one warning log.truncated", summary.Warnings)
			}
		})
	}
}

// The parts of a log file: up to the first limit every event is written;
// from there on debug events and output are not; events of the other
// levels are written up to the second limit; the last part holds only
// the errors that fit and operation.finished, which is always written.
//
// Spec: CLI-035
func TestOperationLog_Parts(t *testing.T) {
	// The last part is wider than that of smallLimits, so that it holds
	// some of the errors of the test and not all.
	limits := logLimits{full: 41 << 10, cut: 49 << 10, total: 53 << 10, end: 512, tail: 1 << 10}
	run, log, _ := limitedRun(limits)
	place := Place{Phase: PhaseRollout, Server: "web-1"}
	text := strings.Repeat("d", 800)
	failure := func(n int) *exit.StructuredError {
		return &exit.StructuredError{Class: exit.Failed, Code: "sample.error", Message: "failure " + strings.Repeat("e", n), Cause: "cause", Observed: "observed"}
	}

	// The first part: every event, the debug events among them.
	for log.Len() < int(limits.full)-2048 {
		run.Emit(Diagnostic{Place: place, Text: text})
	}
	first := len(decodeLog(t, log.String()))
	// The file reaches the first limit.
	for range 4 {
		run.Emit(Diagnostic{Place: place, Text: text})
		run.Emit(ContainerOutput{Place: place, Container: "web", Stream: "stdout", Line: text})
	}
	events := decodeLog(t, log.String())
	if last := events[len(events)-1]; !isWarning(t, WarningLogTruncated)(last) || log.Len() > int(limits.full)+512 {
		t.Fatalf("event at the first limit: got %s at %d bytes, want the warning log.truncated at about %d", last.Type, log.Len(), limits.full)
	}
	for _, event := range events[first : len(events)-1] {
		if event.Type != logDebug && event.Type != logContainerOutput {
			t.Errorf("event before the first limit: got the type %s, want the debug events and the output that fit", event.Type)
		}
	}

	// The second part: no debug event and no output, the other events. A
	// notice is one of the other events.
	run.Emit(Diagnostic{Place: place, Text: text})
	run.Emit(Notice{Place: place, Text: text})
	run.Emit(StepProgress{Place: place, Step: StepPullImage, Detail: text})
	run.Emit(ContainerOutput{Place: place, Container: "web", Stream: "stdout", Line: text})
	run.Emit(StepOutput{Place: place, Step: "build_image", Line: text})
	run.Emit(StepStarted{Place: place, Step: StepPullImage})
	run.Emit(Warned{Place: place, Code: "sample.warning", Message: text})
	after := decodeLog(t, log.String())[len(events):]
	if len(after) != 3 || after[0].Type != logNotice || after[1].Type != logStepStarted || after[2].Type != logWarning {
		t.Fatalf("events after the first limit: got %d, want the notice, the start of the step and the warning only", len(after))
	}
	written := len(events) + 3
	for log.Len() < int(limits.cut)-1200 {
		run.Emit(Warned{Place: place, Code: "sample.warning", Message: text})
		written++
	}
	// The file reaches the second limit: these do not fit.
	run.Emit(Warned{Place: place, Code: "sample.warning", Message: strings.Repeat("w", 1300)})
	run.Emit(StepFinished{Place: place, Step: StepPullImage, State: StateDone, Detail: strings.Repeat("s", 1300)})
	if got := len(decodeLog(t, log.String())); got != written {
		t.Fatalf("events at the second limit: got %d, want %d: an event that does not fit is left out", got, written)
	}

	// The last part: an error that fits is written, also beyond the
	// second limit, and one that does not fit is left out.
	for range 5 {
		run.Emit(Errored{Err: failure(900)})
	}
	final := decodeLog(t, log.String())
	errorsWritten := count(final, func(e loggedEvent) bool { return e.Type == logError })
	if errorsWritten == 0 || errorsWritten == 5 || log.Len() <= int(limits.cut) || log.Len() > int(limits.total-limits.end) {
		t.Fatalf("errors in the last part: got %d of 5 written and %d bytes, want some, and a size between %d and %d", errorsWritten, log.Len(), limits.cut, limits.total-limits.end)
	}
	run.Emit(Warned{Place: place, Code: "sample.warning", Message: "a short warning"})
	if got := len(decodeLog(t, log.String())); got != len(final) {
		t.Errorf("warning in the last part: got it written, want only errors and the last event there")
	}
	if _, err := run.Finish(Final{Class: exit.Failed}); err != nil {
		t.Fatalf("Finish: got error %v, want none", err)
	}
	if log.Len() > int(limits.total) {
		t.Errorf("size of the log: got %d bytes, want at most %d", log.Len(), limits.total)
	}
	all := decodeLog(t, log.String())
	last := all[len(all)-1]
	// Left out and counted: two events at the second limit, the errors
	// that did not fit and the warning in the last part.
	if want := float64(2 + (5 - errorsWritten) + 1); last.Type != logOperationFinished || last.data(t)["omitted_events"] != want {
		t.Errorf("last line: got %s with the data %s, want operation.finished with %v omitted events", last.Type, last.Data, want)
	}
	if last.Message != "the command ended; the final summary does not fit into the log file" {
		t.Errorf("message of the last line: got %q, want the short text, because the summary with its errors does not fit", last.Message)
	}
	for i, event := range all {
		if event.Seq != int64(i+1) {
			t.Fatalf("event %d: got the position %d, want %d", i+1, event.Seq, i+1)
		}
	}
}

// Where the kept end of an output does not fit, only its log.output_cut
// event is written, with every byte counted as left out.
//
// Spec: CLI-035
func TestOperationLog_KeptEndThatDoesNotFit(t *testing.T) {
	limits := smallLimits()
	run, log, _ := limitedRun(limits)
	place := Place{Phase: PhasePreflight}
	line := strings.Repeat("x", 99)
	hook := func(entry string) {
		run.Emit(HookStarted{Place: place, Point: "pre-deploy", Entry: entry})
		for range 500 {
			run.Emit(HookOutput{Place: place, Point: "pre-deploy", Entry: entry, Line: line})
		}
	}
	hook("first")
	// The file is filled up to the second limit with events of another level.
	for log.Len() < int(limits.cut)-1500 {
		run.Emit(Warned{Place: place, Code: "sample.warning", Message: strings.Repeat("w", 300)})
	}
	before := len(decodeLog(t, log.String()))
	run.Emit(HookFinished{Place: place, Point: "pre-deploy", Entry: "first", State: StateDone, Exited: true})
	after := decodeLog(t, log.String())[before:]
	if len(after) != 2 || !isWarning(t, WarningLogOutputCut)(after[0]) || after[1].Type != logHookFinished {
		t.Fatalf("events at the end of the hook entry: got %d, want log.output_cut and hook.finished without the kept end", len(after))
	}
	written := int64(0)
	for _, event := range decodeLog(t, log.String()) {
		if event.Type == logHookOutput {
			written += int64(len(line)) + 1
		}
	}
	if got, want := after[0].data(t)["omitted_bytes"], float64(500*int64(len(line)+1)-written); got != want {
		t.Errorf("log.output_cut: got %v bytes left out, want %v", got, want)
	}
}

// An output line that is longer than the kept end is kept by its end.
//
// Spec: CLI-035
func TestOperationLog_LongLastLine(t *testing.T) {
	limits := smallLimits()
	run, log, _ := limitedRun(limits)
	place := Place{Phase: PhaseBuild}
	run.Emit(StepStarted{Place: place, Step: "build_image"})
	for range 500 {
		run.Emit(StepOutput{Place: place, Step: "build_image", Line: strings.Repeat("x", 99)})
	}
	run.Emit(StepOutput{Place: place, Step: "build_image", Line: strings.Repeat("y", 4000) + "the end"})
	run.Emit(StepFinished{Place: place, Step: "build_image", State: StateDone})
	events := decodeLog(t, log.String())
	cut := slices.IndexFunc(events, isWarning(t, WarningLogOutputCut))
	if cut < 0 || len(events) != cut+3 {
		t.Fatalf("events at the end of the step: got %d after log.output_cut, want the kept end and step.finished", len(events)-cut-1)
	}
	kept, _ := events[cut+1].data(t)["line"].(string)
	if len(kept) != limits.tail-1 || !strings.HasSuffix(kept, "the end") {
		t.Errorf("kept end: got %d bytes that end in %q, want %d bytes that end in \"the end\"", len(kept), kept[max(len(kept)-7, 0):], limits.tail-1)
	}
	if events[cut+2].Type != logStepFinished {
		t.Errorf("event after the kept end: got %s, want step.finished", events[cut+2].Type)
	}
}

// A destination of the log that cannot be written gets nothing further,
// one warning names it, the command goes on, and the other destination
// holds every event.
//
// Spec: CLI-034
func TestOperationLog_DestinationThatFails(t *testing.T) {
	var log, stderr, stdout bytes.Buffer
	broken := &breakingWriter{after: 2, err: errors.New("no space left on device")}
	run := NewRun(RunSetup{
		Header: sampleHeader(), Settings: Settings{Progress: PlainLines, Level: Quiet}, Stdout: &stdout, Stderr: &stderr, Now: sampleStart,
		Logs: []LogSink{{Name: "/var/log/deploy.jsonl", Writer: broken}, {Name: "log", Writer: &log}},
	})
	for range 5 {
		run.Emit(Notice{Text: "a notice"})
	}
	summary, err := run.Finish(Final{Class: exit.Success})
	if err != nil {
		t.Fatalf("Finish: got error %v, want none", err)
	}
	want := "2026-12-29T10:15:02Z Warning: the log file /var/log/deploy.jsonl could not be written, and nothing further is written to it: no space left on device (log.not_written)\n"
	if got := stderr.String(); got != want {
		t.Errorf("standard error: got %q, want the one warning %q", got, want)
	}
	if broken.calls != 3 {
		t.Errorf("writes to the destination that failed: got %d, want none after the failure", broken.calls)
	}
	if summary.Class != exit.Success || len(summary.Warnings) != 1 || summary.Warnings[0].Code != WarningLogNotWritten {
		t.Errorf("summary: got the class %d and the warnings %v, want the class 0 and the one warning", summary.Class, summary.Warnings)
	}
	types := strings.Join(eventTypes(t, log.String()), " ")
	if want := "log.header notice notice warning notice notice notice operation.finished"; types != want {
		t.Errorf("other destination: got the events %q, want %q", types, want)
	}
}

// breakingWriter fails every write after a number of writes.
type breakingWriter struct {
	after int
	calls int
	err   error
}

func (w *breakingWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls > w.after {
		return 0, w.err
	}
	return len(p), nil
}

// A run without a destination writes no log and shows everything else.
func TestOperationLog_NoDestination(t *testing.T) {
	var stderr bytes.Buffer
	run := NewRun(RunSetup{Header: sampleHeader(), Settings: Settings{Progress: PlainLines}, Stderr: &stderr, Now: sampleStart})
	run.Emit(HookOutput{Place: Place{Phase: PhaseCheck}, Point: "post-build", Entry: "post-build[1]", Line: "checked"})
	if _, err := run.Finish(Final{Class: exit.Success}); err != nil {
		t.Fatalf("Finish: got error %v, want none", err)
	}
	if want := "2026-12-29T10:15:02Z check: post-build[1]: checked\n"; stderr.String() != want {
		t.Errorf("standard error: got %q, want %q", stderr.String(), want)
	}
}

// The event of the end of a hook entry states the status of the entry in
// the words of HKS-016, and its line shows an entry that timed out or was
// cancelled as such and not as failed (case HKS-022-4). An event without
// a status has the status that its state gives.
//
// Spec: CLI-025, HKS-022
func TestOperationLog_StatusOfAHookEntry(t *testing.T) {
	tests := []struct {
		name       string
		event      HookFinished
		wantStatus string
		wantText   string
		wantLevel  string
	}{
		{name: "succeeded", event: HookFinished{State: StateDone, Status: HookSucceeded, Exited: true}, wantStatus: "succeeded", wantText: "hook pre-deploy check: succeeded (2.0s, exit code 0)", wantLevel: levelInfo},
		{name: "failed", event: HookFinished{State: StateFailed, Status: HookFailed, Exited: true, ExitCode: 3}, wantStatus: "failed", wantText: "hook pre-deploy check: failed (2.0s, exit code 3)", wantLevel: levelError},
		{name: "timed_out", event: HookFinished{State: StateFailed, Status: HookTimedOut}, wantStatus: "timed_out", wantText: "hook pre-deploy check: timed out (2.0s)", wantLevel: levelError},
		{name: "cancelled", event: HookFinished{State: StateFailed, Status: HookCancelled}, wantStatus: "cancelled", wantText: "hook pre-deploy check: cancelled (2.0s)", wantLevel: levelWarn},
		{name: "not_run", event: HookFinished{State: StateFailed, Status: HookNotRun}, wantStatus: "not_run", wantText: "hook pre-deploy check: not run (2.0s)", wantLevel: levelWarn},
		{name: "done_without_a_status", event: HookFinished{State: StateDone, Exited: true}, wantStatus: "succeeded", wantText: "hook pre-deploy check: succeeded (2.0s, exit code 0)", wantLevel: levelInfo},
		{name: "failed_without_a_status", event: HookFinished{State: StateFailed}, wantStatus: "failed", wantText: "hook pre-deploy check: failed (2.0s)", wantLevel: levelError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var log, stderr bytes.Buffer
			clock := sampleStart()
			run := NewRun(RunSetup{
				Header: sampleHeader(), Stderr: &stderr, Logs: []LogSink{{Name: "log", Writer: &log}},
				Now: func() time.Time { return clock },
			})
			place := Place{Phase: PhasePreflight}
			run.Emit(HookStarted{Place: place, Point: "pre-deploy", Entry: "check"})
			clock = clock.Add(2 * time.Second)
			event := tt.event
			event.Place, event.Point, event.Entry = place, "pre-deploy", "check"
			run.Emit(event)

			var finished *loggedEvent
			for _, record := range decodeLog(t, log.String()) {
				if record.Type == logHookFinished {
					finished = &record
				}
			}
			if finished == nil {
				t.Fatalf("operation log: got no event of the type %s, want one", logHookFinished)
			}
			if got := finished.data(t)["status"]; got != tt.wantStatus {
				t.Errorf("status of the event: got %v, want %q", got, tt.wantStatus)
			}
			if finished.Level != tt.wantLevel || finished.Message != tt.wantText {
				t.Errorf("event: got the level %q and the message %q, want %q and %q", finished.Level, finished.Message, tt.wantLevel, tt.wantText)
			}
			if !strings.Contains(stderr.String(), tt.wantText) {
				t.Errorf("standard error: got %q, want a line that holds %q", stderr.String(), tt.wantText)
			}
		})
	}
}

// The line of the start of a hook entry names the hook point, the entry
// and where the entry runs. At the quiet verbosity the output of an entry
// is shown only when the entry does not succeed: its last 100 lines (case
// HKS-022-3). The operation log holds every line at every verbosity (case
// HKS-022-2).
//
// Spec: HKS-022
func TestRun_OutputOfAHookEntry(t *testing.T) {
	for _, tt := range []struct {
		name   string
		level  Level
		end    HookFinished
		first  string
		absent string
		lines  int
	}{
		{name: "normal", level: Normal, end: HookFinished{State: StateDone, Status: HookSucceeded, Exited: true}, first: "hook post-build scan: started on the operator machine", lines: 502},
		{name: "quiet_succeeded", level: Quiet, end: HookFinished{State: StateDone, Status: HookSucceeded, Exited: true}},
		{name: "quiet_failed", level: Quiet, end: HookFinished{State: StateFailed, Status: HookFailed, Exited: true, ExitCode: 1}, first: "post-build scan: finding 401", absent: "finding 400\n", lines: 100},
		{name: "quiet_timed_out", level: Quiet, end: HookFinished{State: StateFailed, Status: HookTimedOut}, first: "post-build scan: finding 401", absent: "finding 400\n", lines: 100},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var log, stderr bytes.Buffer
			run := NewRun(RunSetup{
				Header: sampleHeader(), Settings: Settings{Level: tt.level}, Stderr: &stderr, Logs: []LogSink{{Name: "log", Writer: &log}}, Now: sampleStart,
			})
			place := Place{Phase: PhaseCheck}
			run.Emit(HookStarted{Place: place, Point: "post-build", Entry: "scan", In: HookLocal})
			for number := 1; number <= 500; number++ {
				run.Emit(HookOutput{Place: place, Point: "post-build", Entry: "scan", Line: fmt.Sprintf("finding %d", number)})
			}
			end := tt.end
			end.Place, end.Point, end.Entry = place, "post-build", "scan"
			run.Emit(end)
			got := stderr.String()
			if count := strings.Count(got, "\n"); count != tt.lines {
				t.Errorf("standard error: got %d lines, want %d", count, tt.lines)
			}
			if line, _, _ := strings.Cut(got, "\n"); !strings.HasSuffix(line, tt.first) {
				t.Errorf("first line of standard error: got %q, want one that ends with %q", line, tt.first)
			}
			if tt.absent != "" && strings.Contains(got, tt.absent) {
				t.Errorf("standard error: got %q among its lines, want the last 100 lines only", tt.absent)
			}
			written := 0
			for _, record := range decodeLog(t, log.String()) {
				if record.Type == logHookOutput {
					written++
				}
			}
			if written != 500 {
				t.Errorf("operation log: got %d lines of output, want 500", written)
			}
		})
	}
}

// The output of a step, a notice and the outcome of a service each have an
// event type of their own, at the level info, so that a reader of the log
// finds them by their type and the size limits keep the notice and the
// outcome.
//
// Spec: CLI-025
func TestOperationLog_TypesOfOutputNoticesAndServices(t *testing.T) {
	var log bytes.Buffer
	run := NewRun(RunSetup{
		Header: sampleHeader(), Settings: Settings{Level: Quiet, Progress: PlainLines}, Now: sampleStart,
		Logs: []LogSink{{Name: "log", Writer: &log}},
	})
	build := Place{Phase: PhaseBuild}
	web := Place{Phase: PhaseRollout, Server: "web-1", Service: "web"}
	db := Place{Phase: PhaseRollout, Server: "web-1", Service: "db"}
	run.Emit(Notice{Text: "the plan holds 2 services"})
	run.Emit(StepStarted{Place: build, Step: "build_image"})
	run.Emit(StepOutput{Place: build, Step: "build_image", Line: "#5 DONE 1.2s"})
	run.Emit(StepFinished{Place: build, Step: "build_image", State: StateDone})
	run.Emit(ServiceStarted{Place: web})
	run.Emit(ServiceFinished{Place: web, Outcome: ServiceDone})
	run.Emit(StatefulFinished{Place: db, Outcome: "created"})

	events := decodeLog(t, log.String())
	found := map[string]loggedEvent{}
	outcomes := map[string]bool{}
	for _, event := range events {
		if _, seen := found[event.Type]; !seen {
			found[event.Type] = event
		}
		if event.Type == logServiceFinished {
			outcome, _ := event.data(t)["outcome"].(string)
			outcomes[outcome] = true
		}
	}
	for _, typ := range []string{logNotice, logStepOutput, logServiceStarted, logServiceFinished} {
		event, written := found[typ]
		if !written {
			t.Errorf("event of the type %s: got none, want one", typ)
			continue
		}
		if event.Level != levelInfo {
			t.Errorf("level of %s: got %s, want info", typ, event.Level)
		}
	}
	if got := found[logNotice].Message; got != "the plan holds 2 services" {
		t.Errorf("message of the notice: got %q, want the text of the notice", got)
	}
	if got := found[logStepOutput].data(t)["line"]; got != "#5 DONE 1.2s" {
		t.Errorf("line of step.output: got %v, want the line of the build", got)
	}
	if !outcomes[string(ServiceDone)] || !outcomes["created"] {
		t.Errorf("outcomes of service.finished: got %v, want done for web and created for the stateful service", outcomes)
	}
}

// A command that starshift ran is recorded in the log at every
// verbosity: a debug event when it starts, with its arguments, and one
// when it ends, with how it ended and its duration. Standard error shows
// the start with --verbose and the end at the debug level alone.
//
// Spec: CLI-021, CLI-025, CLI-035
func TestOperationLog_CommandsThatRan(t *testing.T) {
	command := []string{"docker", "image", "push", "--", "127.0.0.1:15050/shop/app:1.4.0"}
	for _, level := range []Level{Quiet, Normal, Verbose, Debug} {
		t.Run(strconv.Itoa(int(level)), func(t *testing.T) {
			var log, stderr bytes.Buffer
			run := NewRun(RunSetup{
				Header: sampleHeader(), Settings: Settings{Level: level, Progress: PlainLines}, Now: sampleStart,
				Stderr: &stderr, Logs: []LogSink{{Name: "log", Writer: &log}},
			})
			publish := Place{Phase: PhasePublish}
			run.Emit(CommandRun{Place: publish, Arguments: command})
			run.Emit(CommandEnded{Place: publish, Arguments: command, Outcome: "exit status 1: \"denied\"", Duration: 1500 * time.Millisecond})
			var kinds []string
			for _, event := range decodeLog(t, log.String()) {
				if event.Type != logDebug {
					continue
				}
				data := event.data(t)
				kind, _ := data["kind"].(string)
				kinds = append(kinds, kind)
				if arguments, _ := data["arguments"].([]any); len(arguments) != len(command) || arguments[2] != "push" {
					t.Errorf("arguments of %s: got %v, want %q", kind, data["arguments"], command)
				}
				if kind == "command.ended" && (data["outcome"] != "exit status 1: \"denied\"" || data["duration_ms"] != float64(1500)) {
					t.Errorf("end of the command: got the outcome %v and the duration %v, want the exit status and 1500", data["outcome"], data["duration_ms"])
				}
			}
			if want := []string{"command", "command.ended"}; !slices.Equal(kinds, want) {
				t.Errorf("debug events: got %q, want %q", kinds, want)
			}
			shown := stderr.String()
			if got, want := strings.Contains(shown, "command: docker image push"), level >= Verbose; got != want {
				t.Errorf("standard error at the level %d: got the start shown %t, want %t\n%s", level, got, want, shown)
			}
			if got, want := strings.Contains(shown, "command ended: docker image push -- 127.0.0.1:15050/shop/app:1.4.0: exit status 1"), level >= Debug; got != want {
				t.Errorf("standard error at the level %d: got the end shown %t, want %t\n%s", level, got, want, shown)
			}
		})
	}
}
