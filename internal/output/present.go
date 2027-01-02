package output

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/exit"
)

// beatInterval is the time after which a step that wrote no line writes
// one with plain line output.
const beatInterval = 30 * time.Second

// line is something that an event shows on standard error. Its text is
// before, the word and after; the word is styled where colour is used.
type line struct {
	category Category
	// always states that the line is shown at every level.
	always bool
	// transient states that live progress shows the content in the lines
	// that change, so that no ordinary line is written for it.
	transient bool
	place     Place
	before    string
	word      Word
	hasWord   bool
	after     string
}

// logDebugData is the data of an event of the debug type. Its form is no
// stable interface.
type logDebugData struct {
	Kind       string   `json:"kind"`
	Arguments  []string `json:"arguments,omitempty"`
	Outcome    string   `json:"outcome,omitempty"`
	DurationMS *int64   `json:"duration_ms,omitempty"`
}

// apply takes an event into the state of the run, records it in the
// operation log and returns what it shows.
func (r *Run) apply(e Event, at time.Time) []line {
	switch e := e.(type) {
	case OperationStarted:
		return r.operationStarted(e, at)
	case ReleaseDecided:
		r.release = e.Release
		text := "release " + e.Release
		r.debug(at, Place{}, text, logDebugData{Kind: "release.decided"})
		return []line{{category: Notices, after: text}}
	case PhaseStarted:
		return r.phaseStarted(e, at)
	case PhaseFinished:
		return r.phaseFinished(e, at)
	case ServerStarted:
		return r.serverStarted(e, at)
	case ServerFinished:
		return r.serverFinished(e, at)
	case ServiceStarted:
		r.begin(&workItem{kind: workService, place: e.Place, started: at, reported: at})
		ev := r.logEvent(at, logServiceStarted, levelInfo, e.Place, "", "the work on the service started")
		ev.Data = logSpanData{}
		r.log.add(kindNormal, ev)
		return nil
	case ServiceFinished:
		return r.serviceFinished(e, at)
	case StatefulFinished:
		r.stateful = append(r.stateful, StatefulResult{Server: e.Server, Service: e.Service, Outcome: e.Outcome})
		text := "stateful service: " + e.Outcome
		ev := r.logEvent(at, logServiceFinished, levelInfo, e.Place, "", text)
		ev.Data = logSpanData{Outcome: Optional(e.Outcome)}
		r.log.add(kindNormal, ev)
		return []line{{category: Notices, place: e.Place, after: text}}
	case StepStarted:
		return r.stepStarted(e, at)
	case StepProgress:
		return r.stepProgress(e, at)
	case StepOutput:
		return r.stepOutput(e, at)
	case StepFinished:
		return r.stepFinished(e, at)
	case HookStarted:
		return r.hookStarted(e, at)
	case HookOutput:
		return r.hookOutput(e, at)
	case HookFinished:
		return r.hookFinished(e, at)
	case ContainerOutput:
		ev := r.logEvent(at, logContainerOutput, levelInfo, e.Place, "", "output of the container")
		ev.Data = logContainerData{Container: e.Container, Stream: e.Stream, Line: e.Line}
		r.log.add(kindOutput, ev)
		return []line{{category: ProcessOutput, place: e.Place, after: "container " + e.Container + ": " + e.Line}}
	case Confirmed:
		ev := r.logEvent(at, logConfirmation, levelInfo, Place{}, "", "confirmation: "+string(e.Answer))
		ev.Data = logConfirmationData(e)
		r.log.add(kindNormal, ev)
		return nil
	case SignalReceived:
		return r.signalReceived(e, at)
	case StopLimitReached:
		text := stopLimitText(e, r.header.Operation, true)
		r.debug(at, Place{}, text, logDebugData{Kind: "stop.limit"})
		return []line{{always: true, after: text}}
	case Warned:
		return r.warn(e, at, true)
	case Errored:
		return r.errored(e, at)
	case Notice:
		r.log.add(kindNormal, r.logEvent(at, logNotice, levelInfo, e.Place, "", e.Text))
		return []line{{category: Notices, place: e.Place, after: e.Text}}
	case CommandRun:
		text := "command: " + commandText(e.Arguments)
		r.debug(at, e.Place, text, logDebugData{Kind: "command", Arguments: e.Arguments})
		return []line{{category: Commands, place: e.Place, after: text}}
	case CommandEnded:
		text := "command ended: " + commandText(e.Arguments) + ": " + e.Outcome + " (" + spanText(e.Duration) + ")"
		r.debug(at, e.Place, text, logDebugData{Kind: "command.ended", Arguments: e.Arguments, Outcome: e.Outcome, DurationMS: milliseconds(e.Duration)})
		return []line{{category: Diagnostics, place: e.Place, after: text}}
	case Diagnostic:
		r.debug(at, e.Place, e.Text, logDebugData{Kind: "diagnostic"})
		return []line{{category: Diagnostics, place: e.Place, after: e.Text}}
	default:
		return nil
	}
}

func (r *Run) operationStarted(e OperationStarted, at time.Time) []line {
	r.release, r.version, r.services = e.Release, e.Version, e.Services
	for _, name := range e.Servers {
		r.server(name)
	}
	text := r.header.Command + ": " + r.targets()
	ev := r.logEvent(at, logOperationStarted, levelInfo, Place{}, "", text)
	ev.Data = logStartedData{
		Servers:  append([]string{}, e.Servers...),
		Services: append([]string{}, e.Services...),
		Release:  Optional(e.Release),
		Version:  Optional(e.Version),
	}
	r.log.add(kindNormal, ev)
	return []line{{category: Notices, after: text}}
}

// targets names what the command acts on: the project, the environment,
// the servers and the services, and the release and the version where
// they are known.
func (r *Run) targets() string {
	var parts []string
	for _, part := range []struct{ label, value string }{
		{"project", r.header.Project},
		{"environment", r.header.Environment},
		{"servers", strings.Join(r.servers, ", ")},
		{"services", strings.Join(r.services, ", ")},
		{"release", r.release},
		{"version", r.version},
	} {
		if part.value != "" {
			parts = append(parts, part.label+" "+part.value)
		}
	}
	return strings.Join(parts, "; ")
}

func (r *Run) phaseStarted(e PhaseStarted, at time.Time) []line {
	p := r.phase(e.Phase)
	p.running, p.started = true, at
	place := Place{Phase: e.Phase}
	ev := r.logEvent(at, logPhaseStarted, levelInfo, place, "", "started")
	ev.Data = logSpanData{}
	r.log.add(kindNormal, ev)
	return []line{{category: ProgressLines, transient: true, place: place, after: "started"}}
}

func (r *Run) phaseFinished(e PhaseFinished, at time.Time) []line {
	p := r.phase(e.Phase)
	if p.running {
		p.spent = at.Sub(p.started)
	}
	p.running, p.state = false, e.State
	place := Place{Phase: e.Phase}
	word := e.State.word()

	spent := ""
	if e.State != StateSkipped {
		spent = spanText(p.spent)
	}
	message := word.String()
	if spent != "" {
		message += " (" + spent + ")"
	}
	ev := r.logEvent(at, logPhaseFinished, levelOf(e.State), place, "", message)
	ev.Data = logSpanData{Outcome: Optional(word.String()), DurationMS: milliseconds(p.spent)}
	r.log.add(kindNormal, ev)

	if r.live {
		// The final state and the duration remain as an ordinary line.
		return []line{{
			category: ProgressLines,
			before:   pad(string(e.Phase), phaseColumn),
			word:     word,
			hasWord:  true,
			after:    strings.TrimRight(strings.Repeat(" ", stateColumn-len(word.String()))+spent, " "),
		}}
	}
	return []line{{category: ProgressLines, place: place, word: word, hasWord: true, after: strings.TrimPrefix(message, word.String())}}
}

func (r *Run) serverStarted(e ServerStarted, at time.Time) []line {
	s := r.server(e.Server)
	s.started, s.running, s.batch, s.batches = at, true, e.Batch, e.Batches
	text := "started"
	if e.Batch > 0 {
		text += fmt.Sprintf(" (batch %d of %d)", e.Batch, e.Batches)
	}
	ev := r.logEvent(at, logServerStarted, levelInfo, e.Place, "", text)
	ev.Data = logSpanData{}
	r.log.add(kindNormal, ev)
	return []line{{category: ProgressLines, transient: true, place: e.Place, after: text}}
}

func (r *Run) serverFinished(e ServerFinished, at time.Time) []line {
	s := r.server(e.Server)
	text := string(e.Outcome)
	if s.running {
		s.spent = at.Sub(s.started)
		text += " (" + spanText(s.spent) + ")"
	}
	s.running, s.finished, s.result = false, true, e
	// No service of the server is worked on any more.
	kept := r.work[:0]
	for _, item := range r.work {
		if item.kind != workService || item.place.Server != e.Server {
			kept = append(kept, item)
		}
	}
	r.work = kept

	if e.Detail != "" {
		text += ": " + e.Detail
	}
	level := levelError
	if e.Outcome == ServerSucceeded || e.Outcome == ServerUnchanged {
		level = levelInfo
	}
	ev := r.logEvent(at, logServerFinished, level, e.Place, "", text)
	ev.Data = logSpanData{Outcome: Optional(string(e.Outcome)), DurationMS: milliseconds(s.spent)}
	r.log.add(kindNormal, ev)

	if len(r.servers) > 1 {
		text += fmt.Sprintf("; %d of %d servers finished", r.finishedServers(), len(r.servers))
	}
	return []line{{category: ProgressLines, place: e.Place, after: text}}
}

func (r *Run) serviceFinished(e ServiceFinished, at time.Time) []line {
	spent := r.end(workService, e.Place, "", at)
	s := r.server(e.Server)
	s.services = append(s.services, ServiceResult{Name: e.Service, Outcome: e.Outcome, Duration: spent})
	text := "service " + string(e.Outcome) + " (" + spanText(spent) + ")"
	ev := r.logEvent(at, logServiceFinished, levelInfo, e.Place, "", text)
	ev.Data = logSpanData{Outcome: Optional(string(e.Outcome)), DurationMS: milliseconds(spent)}
	r.log.add(kindNormal, ev)
	return []line{{category: Steps, place: e.Place, after: text}}
}

func (r *Run) stepStarted(e StepStarted, at time.Time) []line {
	item := &workItem{kind: workStep, place: e.Place, name: string(e.Step), started: at, reported: at, waits: e.Waits, limit: e.Limit}
	r.begin(item)
	text := string(e.Step) + ": started"
	var detail *string
	if e.Waits != "" {
		text = "waiting for " + e.Waits
		if e.Limit > 0 {
			text += " (limit " + duration.Format(e.Limit) + ")"
		}
		detail = &text
	}
	ev := r.logEvent(at, logStepStarted, levelInfo, e.Place, e.Step, text)
	ev.Data = logStepData{Detail: detail}
	r.log.add(kindNormal, ev)
	return []line{{category: ProgressLines, transient: true, place: e.Place, after: text}}
}

func (r *Run) stepProgress(e StepProgress, at time.Time) []line {
	detail := e.Detail
	if e.Bytes > 0 || e.Total > 0 {
		amount := amountText(e.Bytes)
		if e.Total > 0 {
			amount += " of " + amountText(e.Total)
		}
		if detail != "" {
			detail += ", "
		}
		detail += amount
	}
	if i := r.find(workStep, e.Place, string(e.Step)); i >= 0 {
		r.work[i].detail = detail
	}
	// Progress is frequent, so it has the level debug.
	ev := r.logEvent(at, logStepProgress, levelDebug, e.Place, e.Step, detail)
	ev.Data = logStepData{Detail: &detail}
	r.log.add(kindDebug, ev)
	return nil
}

func (r *Run) stepOutput(e StepOutput, at time.Time) []line {
	base := r.logEvent(at, logStepOutput, levelInfo, e.Place, e.Step, "output of the step")
	r.log.output(stepSource(e.Place, e.Step), e.Line, func(text string) logEvent {
		ev := base
		ev.Data = logLineData{Line: text}
		return ev
	})
	return []line{{category: ProcessOutput, place: e.Place, after: e.Line}}
}

func (r *Run) stepFinished(e StepFinished, at time.Time) []line {
	spent := r.end(workStep, e.Place, string(e.Step), at)
	word := e.State.word()
	text := string(e.Step) + ": " + word.String()
	if e.State != StateSkipped {
		text += " (" + spanText(spent) + ")"
	}
	if e.Detail != "" {
		text += ": " + e.Detail
	}

	// A step whose result was not received is recorded as started and
	// not as finished: the log states what is known as progress.
	typ := logStepFinished
	if e.State == StateNotKnown {
		typ = logStepProgress
	}
	ev := r.logEvent(at, typ, levelOf(e.State), e.Place, e.Step, text)
	r.log.endOutput(stepSource(e.Place, e.Step), ev)
	ev.Data = logStepData{Outcome: Optional(word.String()), DurationMS: milliseconds(spent), Detail: Optional(e.Detail)}
	r.log.add(kindNormal, ev)

	category := ProgressLines
	if r.live && (e.State == StateDone || e.State == StateSkipped) {
		// Live progress showed the step while it ran.
		category = Steps
	}
	return []line{{category: category, place: e.Place, after: text}}
}

func (r *Run) hookStarted(e HookStarted, at time.Time) []line {
	label := hookLabel(e.Point, e.Entry)
	r.begin(&workItem{kind: workHook, place: e.Place, name: label, started: at, reported: at})
	text := label + ": started"
	switch e.In {
	case HookLocal:
		text += " on the operator machine"
	case HookRelease:
		text += " in a container of the new release"
	}
	ev := r.logEvent(at, logHookStarted, levelInfo, e.Place, "", text)
	ev.Data = logHookData{HookPoint: e.Point, Entry: e.Entry}
	r.log.add(kindNormal, ev)
	return []line{{category: ProgressLines, transient: true, place: e.Place, after: text}}
}

func (r *Run) hookOutput(e HookOutput, at time.Time) []line {
	base := r.logEvent(at, logHookOutput, levelInfo, e.Place, "", "output of the hook entry")
	r.log.output(hookSource(e.Place, e.Point, e.Entry), e.Line, func(text string) logEvent {
		ev := base
		ev.Data = logHookData{HookPoint: e.Point, Entry: e.Entry, Line: &text}
		return ev
	})
	if i := r.find(workHook, e.Place, hookLabel(e.Point, e.Entry)); i >= 0 {
		item := r.work[i]
		item.last = append(item.last, e.Line)
		if len(item.last) > hookTail {
			item.last = item.last[1:]
		}
	}
	return []line{{category: ProcessOutput, place: e.Place, after: hookLineOf(e.Point, e.Entry, e.Line)}}
}

// hookTail is the number of the last lines of a hook entry that are shown
// when the entry fails and its output was not shown (HKS-022).
const hookTail = 100

// hookLineOf returns a line of output of a hook entry with the identifier
// of the entry.
func hookLineOf(point, entry, line string) string {
	return strings.TrimPrefix(hookLabel(point, entry), "hook ") + ": " + line
}

func (r *Run) hookFinished(e HookFinished, at time.Time) []line {
	label := hookLabel(e.Point, e.Entry)
	var shown []line
	if i := r.find(workHook, e.Place, label); i >= 0 && e.State != StateDone && !r.settings.Level.Shows(ProcessOutput) {
		// The output was left out while the entry ran.
		for _, text := range r.work[i].last {
			shown = append(shown, line{category: Errors, place: e.Place, after: hookLineOf(e.Point, e.Entry, text)})
		}
	}
	spent := r.end(workHook, e.Place, label, at)
	status, word, level := hookEnd(e)
	text := label + ": " + word + " (" + spanText(spent)
	var code *int
	if e.Exited {
		text += ", exit code " + strconv.Itoa(e.ExitCode)
		code = &e.ExitCode
	}
	text += ")"
	ev := r.logEvent(at, logHookFinished, level, e.Place, "", text)
	r.log.endOutput(hookSource(e.Place, e.Point, e.Entry), ev)
	named := string(status)
	ev.Data = logHookData{HookPoint: e.Point, Entry: e.Entry, Status: &named, ExitCode: code, DurationMS: milliseconds(spent)}
	r.log.add(kindNormal, ev)
	return append(shown, line{category: ProgressLines, place: e.Place, after: text})
}

// hookEnd returns the status of a hook entry that has ended, the word
// that its line shows and the level of its event. An entry that timed out
// has failed and is shown as timed out. An entry that was cancelled, or
// that was not started, did not fail by
// itself: its event is a warning.
func hookEnd(e HookFinished) (status HookStatus, word, level string) {
	switch e.Status {
	case HookTimedOut:
		return e.Status, "timed out", levelError
	case HookCancelled:
		return e.Status, "cancelled", levelWarn
	case HookNotRun:
		return e.Status, "not run", levelWarn
	case HookAlreadyCompleted:
		return e.Status, "already completed", levelInfo
	case HookSucceeded, HookFailed:
		return e.Status, string(e.Status), levelOf(e.State)
	}
	status = HookFailed
	if e.State == StateDone {
		status = HookSucceeded
	}
	return status, string(status), levelOf(e.State)
}

func (r *Run) signalReceived(e SignalReceived, at time.Time) []line {
	text := signalText(e, r.header.Operation, true)
	ev := r.logEvent(at, logSignal, levelWarn, Place{}, "", text)
	ev.Data = logSignalData(e)
	r.log.add(kindNormal, ev)
	return []line{{always: true, after: text}}
}

// signalText returns the line that states a signal. For the first signal
// it says that starshift is stopping and that a second signal ends it at
// once. For the second it says what the end at once leaves behind, as
// atOnceText states it. changes is true for a command that changes
// servers.
func signalText(e SignalReceived, operation string, changes bool) string {
	if e.Count <= 1 {
		return e.Signal + " received: stopping in an orderly way; a second signal ends starshift at once"
	}
	return e.Signal + " received again: " + atOnceText(operation, changes)
}

// stopLimitText returns the line that states that the orderly stop
// reached its limit, after which starshift ends as after a second signal.
func stopLimitText(e StopLimitReached, operation string, changes bool) string {
	limit := duration.Format(e.Limit)
	if e.Limit%time.Second == 0 {
		// The limit is stated in seconds, as the documents state it.
		limit = strconv.FormatInt(int64(e.Limit/time.Second), 10) + "s"
	}
	return "the orderly stop did not end within " + limit + ": " + atOnceText(operation, changes)
}

// atOnceText states that starshift ends at once and what follows from
// that. For a command that changes servers it says that the state on
// servers can be incomplete, and it names the operation identifier, where
// the invocation has one, and the next actions. A command that changes
// no server leaves nothing incomplete there: its line says so and names
// the one next action.
func atOnceText(operation string, changes bool) string {
	if !changes {
		return "ending at once; the command changes no server; next: run the command again"
	}
	text := "ending at once; the state on servers can be incomplete"
	if operation != "" {
		text += "; operation " + operation
	}
	return text + "; next: starshift status, starshift recover, or run the command again"
}

// warn keeps a warning for the summary and shows it. With record, the
// warning is written to the operation log.
func (r *Run) warn(e Warned, at time.Time, record bool) []line {
	r.warnings = append(r.warnings, WarningEntry{
		Code:    e.Code,
		Message: e.Message,
		Scope:   ScopeOf(exit.Scope{Server: e.Server, Service: e.Service, Phase: string(e.Phase)}),
	})
	if record {
		ev := r.logEvent(at, logWarning, levelWarn, e.Place, "", e.Message)
		ev.Data = logWarningData{Code: e.Code}
		r.log.add(kindNormal, ev)
	}
	return []line{{category: Warnings, place: e.Place, word: WordWarning, hasWord: true, after: ": " + warningText(e.Message, e.Code)}}
}

func (r *Run) errored(e Errored, at time.Time) []line {
	if e.Err == nil {
		return nil
	}
	r.failures = append(r.failures, e.Err)
	place := Place{Phase: Phase(e.Err.Scope.Phase), Server: e.Err.Scope.Server, Service: e.Err.Scope.Service}
	ev := r.logEvent(at, logError, levelError, place, "", e.Err.Message)
	ev.Data = ErrorOf(e.Err)
	r.log.add(kindError, ev)
	if r.live {
		// The layout of an error names its scope in a line of its own.
		place = Place{}
	}
	return []line{{
		category: Errors,
		place:    place,
		word:     WordError,
		hasWord:  true,
		after:    strings.TrimPrefix(ErrorText(e.Err, false), WordError.String()),
	}}
}

// debug records an event that has no type of its own.
func (r *Run) debug(at time.Time, place Place, message string, data logDebugData) {
	ev := r.logEvent(at, logDebug, levelDebug, place, "", message)
	ev.Data = data
	r.log.add(kindDebug, ev)
}

// logHeader writes the first event of the operation log.
func (r *Run) logHeader(at time.Time) {
	ev := r.logEvent(at, logHeader, levelInfo, Place{}, "", "starshift "+r.header.ToolVersion+": "+r.header.Command)
	ev.Data = logHeaderData{
		Schema:      SchemaOperationLog,
		ToolVersion: r.header.ToolVersion,
		Command:     r.header.Command,
		Arguments:   append([]string{}, r.header.Arguments...),
		Alias:       Optional(r.header.Alias),
		Project:     Optional(r.header.Project),
		Environment: Optional(r.header.Environment),
		Platform:    r.header.Platform,
	}
	r.log.add(kindNormal, ev)
}

// logEvent returns an event of the operation log with the members that
// every event has.
func (r *Run) logEvent(at time.Time, typ, level string, place Place, step Step, message string) logEvent {
	return logEvent{
		Time:      logTime(at),
		Type:      typ,
		Level:     level,
		Operation: r.header.Operation,
		Phase:     Optional(string(place.Phase)),
		Server:    Optional(place.Server),
		Service:   Optional(place.Service),
		Release:   Optional(r.release),
		Step:      Optional(string(step)),
		ElapsedMS: at.Sub(r.started).Milliseconds(),
		Message:   message,
		Data:      struct{}{},
	}
}

// beats returns the lines of the steps and hook entries that have written
// no line for 30s. Only plain line output writes them: live progress
// shows the elapsed time in place.
func (r *Run) beats(at time.Time) []line {
	if r.live {
		return nil
	}
	var lines []line
	for _, item := range r.work {
		if item.kind == workService || at.Sub(item.reported) < beatInterval {
			continue
		}
		item.reported = at
		elapsed := elapsedText(at.Sub(item.started)) + " elapsed"
		what := item.name
		if item.waits != "" {
			what = item.waits
			if item.limit > 0 {
				elapsed += ", limit " + duration.Format(item.limit)
			}
		}
		text := "waiting for " + what + " (" + elapsed + ")"
		if item.detail != "" {
			text += ": " + item.detail
		}
		lines = append(lines, line{category: ProgressLines, place: item.place, after: text})
	}
	return lines
}

// show writes what the level shows of the lines: as complete lines with
// a timestamp, or as ordinary lines above the lines that change.
func (r *Run) show(lines []line, at time.Time) {
	var texts []string
	for _, l := range lines {
		if !l.always && !r.settings.Level.Shows(l.category) {
			continue
		}
		if r.live && l.transient {
			continue
		}
		texts = append(texts, r.render(l, at)...)
	}
	if r.live {
		r.draw(texts, at)
		return
	}
	if len(texts) > 0 {
		r.writeStderr(strings.Join(texts, "\n") + "\n")
	}
}

// render returns the lines of text of a line. With plain line output
// each starts with a timestamp, and no control sequence is written.
func (r *Run) render(l line, at time.Time) []string {
	text := visible(l.before)
	if l.hasWord {
		text += l.word.Styled(r.live && r.settings.StderrColor)
	}
	text += visible(l.after)

	prefix := ""
	if !r.live {
		prefix = string(TimestampOf(at)) + " "
	}
	if scope := scopeOf(l.place); scope != "" {
		prefix += visible(scope) + ": "
	}
	parts := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i, part := range parts {
		parts[i] = prefix + part
	}
	return parts
}

// writeStderr writes to standard error. After a failed write nothing
// further is written there, and the command goes on.
func (r *Run) writeStderr(text string) {
	if r.stderrErr != nil || r.stderr == nil {
		return
	}
	if _, err := io.WriteString(r.stderr, text); err != nil {
		r.stderrErr = fmt.Errorf("write to standard error: %w", err)
	}
}

// scopeOf returns the scope of a line: the phase, and the server and the
// service where they apply.
func scopeOf(p Place) string {
	return strings.TrimSpace(string(p.Phase) + " " + targetOf(p))
}

// targetOf returns the server and the service of a place as "web-1/web",
// or the one of the two that the place names.
func targetOf(p Place) string {
	if p.Server == "" || p.Service == "" {
		return p.Server + p.Service
	}
	return p.Server + "/" + p.Service
}

// stepSource and hookSource identify the step or the hook entry that
// writes an output, for the limits of the operation log.
func stepSource(p Place, step Step) string {
	return strings.Join([]string{"step", string(p.Phase), p.Server, p.Service, string(step)}, "\x00")
}

func hookSource(p Place, point, entry string) string {
	return strings.Join([]string{"hook", string(p.Phase), p.Server, p.Service, point, entry}, "\x00")
}

// levelOf returns the level of the event that reports an end.
func levelOf(s State) string {
	switch s {
	case StateFailed:
		return levelError
	case StateNotKnown:
		return levelWarn
	default:
		return levelInfo
	}
}

// warningText returns a warning as a line states it after the word
// "Warning": the message and the code.
func warningText(message string, code WarningCode) string {
	if code == "" {
		return message
	}
	return message + " (" + string(code) + ")"
}

// commandText returns a command as a line shows it. An argument that is
// empty or holds a space, a quote or a control character is quoted.
func commandText(arguments []string) string {
	parts := make([]string, 0, len(arguments))
	for _, argument := range arguments {
		if argument == "" || strings.ContainsFunc(argument, func(c rune) bool {
			return c <= ' ' || c == '"' || c == '\'' || c == '\\' || c == 0x7f
		}) {
			argument = strconv.Quote(argument)
		}
		parts = append(parts, argument)
	}
	return strings.Join(parts, " ")
}

// CommandLine returns the words of a command line as one line of text for
// a person: a word with white space, a quote or a backslash stands in
// double quotes, and control characters are in a visible escaped form.
func CommandLine(words []string) string {
	return visible(commandText(words))
}

// Line returns a text of a file of the project as one line for a person:
// line feeds and tabs are in a visible escaped form, as every other
// control character is.
func Line(text string) string {
	return strings.NewReplacer("\n", "\\n", "\t", "\\t").Replace(visible(text))
}

// visible returns a text with every control character other than the
// line feed and the tab in a visible escaped form, and every byte that
// is no valid UTF-8 likewise. Text of other programs is shown through it,
// so that it writes no control sequence.
func visible(text string) string {
	clean := true
	for i := 0; i < len(text) && clean; i++ {
		c := text[i]
		clean = c >= 0x20 && c < 0x7f || c == '\n' || c == '\t'
	}
	if clean {
		return text
	}
	var escaped strings.Builder
	for len(text) > 0 {
		c, size := utf8.DecodeRuneInString(text)
		switch {
		case c == utf8.RuneError && size == 1:
			fmt.Fprintf(&escaped, "\\x%02x", text[0])
		case c == '\n' || c == '\t':
			escaped.WriteRune(c)
		case c < 0x20 || c == 0x7f:
			fmt.Fprintf(&escaped, "\\x%02x", c)
		case c >= 0x80 && c < 0xa0:
			fmt.Fprintf(&escaped, "\\u%04x", c)
		default:
			escaped.WriteRune(c)
		}
		text = text[size:]
	}
	return escaped.String()
}

// spanText returns a measured duration as a line states it: with tenths
// of a second below one minute, and in whole seconds from there on. The
// value is cut, not rounded.
func spanText(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		tenths := d / (100 * time.Millisecond)
		return fmt.Sprintf("%d.%ds", tenths/10, tenths%10)
	}
	return duration.Format(d.Truncate(time.Second))
}

// elapsedText returns the time that has passed in whole seconds.
func elapsedText(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	return duration.Format(d.Truncate(time.Second))
}

// amountText returns a number of bytes with a binary unit and one
// decimal. The value is cut, not rounded, so it never states more than
// was reported.
func amountText(bytes int64) string {
	if bytes < 0 {
		bytes = 0
	}
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	if bytes < 1<<10 {
		return strconv.FormatInt(bytes, 10) + " B"
	}
	unit, length := units[0], int64(1<<10)
	for _, next := range units[1:] {
		if bytes < length<<10 {
			break
		}
		unit, length = next, length<<10
	}
	// A binary unit is no multiple of ten: the tenths are computed from
	// the whole units and the rest.
	tenths := bytes/length*10 + bytes%length*10/length
	return fmt.Sprintf("%d.%d %s", tenths/10, tenths%10, unit)
}

// milliseconds returns a duration as a document writes it.
func milliseconds(d time.Duration) *int64 {
	ms := d.Milliseconds()
	return &ms
}

// pad returns a text followed by spaces up to a width, and by one space
// at least.
func pad(text string, width int) string {
	if n := width - utf8.RuneCountInString(text); n > 0 {
		return text + strings.Repeat(" ", n)
	}
	return text + " "
}
