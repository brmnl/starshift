package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// SchemaOperationLog identifies the operation log: a stream in JSON-lines
// form with one JSON object per event.
const SchemaOperationLog Schema = "operation-log/v1"

// The warning codes that concern the operation log and its files.
const (
	// WarningLogTruncated: a log file reached the size from which debug
	// events and output are left out.
	WarningLogTruncated WarningCode = "log.truncated"
	// WarningLogOutputCut: the output of a hook entry or of a build was
	// cut in a log file.
	WarningLogOutputCut WarningCode = "log.output_cut"
	// WarningLogNotWritten: a log file could not be created or written.
	WarningLogNotWritten WarningCode = "log.not_written"
	// WarningLogNotDeleted: an old log file could not be deleted.
	WarningLogNotDeleted WarningCode = "log.not_deleted"
)

// The types of the events of the operation log. The debug type holds
// everything that has no type of its own.
const (
	logHeader            = "log.header"
	logOperationStarted  = "operation.started"
	logPhaseStarted      = "phase.started"
	logPhaseFinished     = "phase.finished"
	logServerStarted     = "server.started"
	logServerFinished    = "server.finished"
	logServiceStarted    = "service.started"
	logServiceFinished   = "service.finished"
	logStepStarted       = "step.started"
	logStepProgress      = "step.progress"
	logStepOutput        = "step.output"
	logStepFinished      = "step.finished"
	logHookStarted       = "hook.started"
	logHookOutput        = "hook.output"
	logHookFinished      = "hook.finished"
	logContainerOutput   = "container.output"
	logConfirmation      = "confirmation"
	logSignal            = "signal"
	logNotice            = "notice"
	logWarning           = "warning"
	logError             = "error"
	logDebug             = "debug"
	logOperationFinished = "operation.finished"
)

// The levels of the events of the operation log.
const (
	levelDebug = "debug"
	levelInfo  = "info"
	levelWarn  = "warn"
	levelError = "error"
)

// logTimeLayout writes a time with milliseconds.
const logTimeLayout = "2006-01-02T15:04:05.000Z07:00"

// logEvent is one event of the operation log, with its members in the
// order in which a line holds them. Every member is present in every
// line; a scope that does not apply is null.
type logEvent struct {
	Seq       int64   `json:"seq"`
	Time      string  `json:"time"`
	Type      string  `json:"type"`
	Level     string  `json:"level"`
	Operation string  `json:"operation"`
	Phase     *string `json:"phase"`
	Server    *string `json:"server"`
	Service   *string `json:"service"`
	Release   *string `json:"release"`
	Step      *string `json:"step"`
	ElapsedMS int64   `json:"elapsed_ms"`
	Message   string  `json:"message"`
	Data      any     `json:"data"`
}

// The data of the event types. Every member of a type is present in every
// event of the type; a value that does not exist is null.
type (
	logHeaderData struct {
		Schema      Schema   `json:"schema"`
		ToolVersion string   `json:"tool_version"`
		Command     string   `json:"command"`
		Arguments   []string `json:"arguments"`
		Alias       *string  `json:"alias"`
		Project     *string  `json:"project"`
		Environment *string  `json:"environment"`
		Platform    string   `json:"platform"`
	}
	logStartedData struct {
		Servers  []string `json:"servers"`
		Services []string `json:"services"`
		Release  *string  `json:"release"`
		Version  *string  `json:"version"`
	}
	logSpanData struct {
		Outcome    *string `json:"outcome"`
		DurationMS *int64  `json:"duration_ms"`
	}
	logStepData struct {
		Outcome    *string `json:"outcome"`
		DurationMS *int64  `json:"duration_ms"`
		Detail     *string `json:"detail"`
	}
	logLineData struct {
		Line string `json:"line"`
	}
	logHookData struct {
		HookPoint string `json:"hook_point"`
		Entry     string `json:"entry"`
		// Status is the status of an entry that has ended, in the words
		// of HKS-016, and null in the other events of an entry.
		Status     *string `json:"status"`
		ExitCode   *int    `json:"exit_code"`
		DurationMS *int64  `json:"duration_ms"`
		Line       *string `json:"line"`
	}
	logContainerData struct {
		Container string `json:"container"`
		Stream    string `json:"stream"`
		Line      string `json:"line"`
	}
	logConfirmationData struct {
		Question string `json:"question"`
		Answer   Answer `json:"answer"`
	}
	logSignalData struct {
		Signal string `json:"signal"`
		Count  int    `json:"count"`
	}
	logWarningData struct {
		Code WarningCode `json:"code"`
	}
	logCutData struct {
		Code         WarningCode `json:"code"`
		OmittedBytes int64       `json:"omitted_bytes"`
	}
	logFinishedData struct {
		Outcome       Outcome    `json:"outcome"`
		ExitClass     exit.Class `json:"exit_class"`
		StateAfter    StateAfter `json:"state_after"`
		DurationMS    int64      `json:"duration_ms"`
		OmittedEvents int64      `json:"omitted_events"`
	}
)

// logKind states how the size limits treat an event.
type logKind int

const (
	// kindNormal is an event of a level other than debug that is no
	// output and no error.
	kindNormal logKind = iota
	// kindDebug is an event of the level debug.
	kindDebug
	// kindOutput is a line of output of a build, a hook entry or a
	// container.
	kindOutput
	// kindError is an error, which may use the part of a file that is
	// reserved for the final status.
	kindError
)

// logLimits holds the sizes that bound a log file.
type logLimits struct {
	// full is the size up to which every event is written.
	full int64
	// cut is the size up to which events other than debug events and
	// output are written.
	cut int64
	// total is the size beyond which a file never grows.
	total int64
	// end is the part of total that is kept free for the last event.
	end int64
	// tail is the size of the kept end of an output that was cut.
	tail int
}

// defaultLogLimits returns the limits of a log file: 41 MiB with every
// event, events of the other levels up to 49 MiB, and 50 MiB in all.
func defaultLogLimits() logLimits {
	const mebibyte = 1 << 20
	return logLimits{
		full:  41 * mebibyte,
		cut:   49 * mebibyte,
		total: 50 * mebibyte,
		end:   4 << 10,
		tail:  64 << 10,
	}
}

// LogSink is one destination of the operation log. The writer receives
// every event as one write of one complete line, when the event occurs.
// A caller can wrap the writer of a file, for example to redact.
type LogSink struct {
	// Name is how a warning names the destination: the path of its file.
	Name   string
	Writer io.Writer
}

// cutOutput is the output of one hook entry or step that the limit cut.
type cutOutput struct {
	// remake returns the event of a line of the output.
	remake func(line string) logEvent
	// bytes counts the bytes of the lines that were left out.
	bytes int64
	// tail holds the last lines, and kept their size.
	tail []string
	kept int
}

// operationLog writes the events of the operation log to its sinks and
// applies the size limits. Each event is written when it is added: the
// log holds no event back, so a file holds every event up to the moment
// at which its process ends. The sinks receive the same lines.
//
// The sizes are counted over the lines as the log writes them. A writer
// that changes the length of a line, as a redacting writer may, is not
// seen here; the file of a LogFile refuses what would pass its limit.
type operationLog struct {
	sinks  []LogSink
	failed []bool
	limits logLimits

	seq       int64
	size      int64
	truncated bool
	omitted   int64
	closed    bool
	cuts      map[string]*cutOutput

	// raised holds the warnings that the log raised and that the run
	// has not shown yet.
	raised []raisedWarning
}

// raisedWarning is a warning that the log raised. logged states that the
// log has written its event already.
type raisedWarning struct {
	code    WarningCode
	message string
	logged  bool
}

// newOperationLog returns a log that writes to the sinks. Without a sink
// it writes nothing.
func newOperationLog(sinks []LogSink, limits logLimits) *operationLog {
	return &operationLog{
		sinks:  sinks,
		failed: make([]bool, len(sinks)),
		limits: limits,
		cuts:   map[string]*cutOutput{},
	}
}

// add writes an event, or leaves it out as the limits state.
func (l *operationLog) add(kind logKind, ev logEvent) {
	if l.closed || len(l.sinks) == 0 {
		return
	}
	if !l.truncated {
		line := l.encode(ev, l.seq+1)
		if l.fits(line, l.limits.full) {
			l.emit(line)
			return
		}
		l.truncate(ev)
	}
	switch kind {
	case kindDebug, kindOutput:
		// Left out and not counted.
	case kindError:
		l.addWithin(ev, l.limits.total-l.limits.end)
	default:
		l.addWithin(ev, l.limits.cut)
	}
}

// output writes a line of output of a hook entry or of a step. source
// identifies the entry or the step, and remake returns the event of a
// line. Once the limit cuts the output, the log counts what it leaves out
// and keeps the end of the output for endOutput.
func (l *operationLog) output(source, line string, remake func(line string) logEvent) {
	if l.closed || len(l.sinks) == 0 {
		return
	}
	if !l.truncated {
		ev := remake(line)
		encoded := l.encode(ev, l.seq+1)
		if l.fits(encoded, l.limits.full) {
			l.emit(encoded)
			return
		}
		l.truncate(ev)
	}
	c := l.cuts[source]
	if c == nil {
		c = &cutOutput{remake: remake}
		l.cuts[source] = c
	}
	c.bytes += int64(len(line)) + 1
	c.tail = append(c.tail, line)
	c.kept += len(line) + 1
	for c.kept > l.limits.tail && len(c.tail) > 1 {
		c.kept -= len(c.tail[0]) + 1
		c.tail = c.tail[1:]
	}
	if c.kept > l.limits.tail {
		// One line is longer than the kept end: its end is kept.
		last := c.tail[0]
		last = strings.ToValidUTF8(last[len(last)-(l.limits.tail-1):], "")
		c.tail[0], c.kept = last, len(last)+1
	}
}

// endOutput is called when a hook entry or a step ends. When its output
// was cut, it writes one warning that states the number of bytes left
// out, followed by the kept end of the output where that fits. at gives
// the time and the scope of the warning.
func (l *operationLog) endOutput(source string, at logEvent) {
	c := l.cuts[source]
	if c == nil || l.closed {
		return
	}
	delete(l.cuts, source)

	warning := func(omitted int64) logEvent {
		ev := at
		ev.Type, ev.Level = logWarning, levelWarn
		ev.Message = fmt.Sprintf("the output was cut in the log file: %d bytes are left out", omitted)
		ev.Data = logCutData{Code: WarningLogOutputCut, OmittedBytes: omitted}
		return ev
	}
	// The events of the kept end are longer than the end itself, so an
	// end that cannot fit is not encoded.
	if l.size+int64(c.kept) <= l.limits.cut {
		lines := [][]byte{l.encode(warning(c.bytes-int64(c.kept)), l.seq+1)}
		total := int64(len(lines[0]))
		for i, text := range c.tail {
			ev := c.remake(text)
			ev.Time, ev.ElapsedMS = at.Time, at.ElapsedMS
			line := l.encode(ev, l.seq+2+int64(i))
			lines = append(lines, line)
			total += int64(len(line))
		}
		if l.size+total <= l.limits.cut {
			for _, line := range lines {
				l.emit(line)
			}
			return
		}
	}
	l.addWithin(warning(c.bytes), l.limits.cut)
}

// finish writes the last event. Its message is the summary where that
// fits into the file, and short otherwise. The event is always written.
func (l *operationLog) finish(ev logEvent, data logFinishedData, summary, short string) {
	if l.closed || len(l.sinks) == 0 {
		return
	}
	data.OmittedEvents = l.omitted
	ev.Data, ev.Message = data, summary
	line := l.encode(ev, l.seq+1)
	if !l.fits(line, l.limits.total) {
		ev.Message = short
		line = l.encode(ev, l.seq+1)
	}
	l.emit(line)
	l.closed = true
}

// truncate starts the part of the file in which debug events and output
// are left out: it writes the one warning that says so. at gives its
// time.
func (l *operationLog) truncate(at logEvent) {
	l.truncated = true
	message := "the local log file reached its size limit: debug events and the output of builds, hooks and containers are left out from here on"
	l.emit(l.encode(logEvent{
		Time:      at.Time,
		Type:      logWarning,
		Level:     levelWarn,
		Operation: at.Operation,
		Release:   at.Release,
		ElapsedMS: at.ElapsedMS,
		Message:   message,
		Data:      logWarningData{Code: WarningLogTruncated},
	}, l.seq+1))
	l.raised = append(l.raised, raisedWarning{code: WarningLogTruncated, message: message, logged: true})
}

// addWithin writes an event when the file stays within the limit with
// it, and counts it as left out otherwise.
func (l *operationLog) addWithin(ev logEvent, limit int64) {
	line := l.encode(ev, l.seq+1)
	if !l.fits(line, limit) {
		l.omitted++
		return
	}
	l.emit(line)
}

// fits reports whether the file stays within the limit with the line.
func (l *operationLog) fits(line []byte, limit int64) bool {
	return l.size+int64(len(line)) <= limit
}

// encode returns the line of an event at a position.
func (l *operationLog) encode(ev logEvent, seq int64) []byte {
	ev.Seq = seq
	var line bytes.Buffer
	encoder := json.NewEncoder(&line)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(ev); err != nil {
		// The data of an event is built from strings and numbers, so
		// this is an error of the program. The line says so and keeps
		// the position.
		ev.Data = struct{}{}
		ev.Message = "the event could not be encoded: " + err.Error()
		line.Reset()
		if err := encoder.Encode(ev); err != nil {
			return fmt.Appendf(nil, "{\"seq\":%d}\n", seq)
		}
	}
	return line.Bytes()
}

// emit writes a line to every sink that has not failed. A sink that
// fails gets no further line, and one warning names it.
func (l *operationLog) emit(line []byte) {
	l.seq++
	l.size += int64(len(line))
	for i, sink := range l.sinks {
		if l.failed[i] {
			continue
		}
		if _, err := sink.Writer.Write(line); err != nil {
			l.failed[i] = true
			l.raised = append(l.raised, raisedWarning{
				code:    WarningLogNotWritten,
				message: fmt.Sprintf("the log file %s could not be written, and nothing further is written to it: %v", sink.Name, err),
			})
		}
	}
}

// takeRaised returns the warnings that the log raised since the last
// call.
func (l *operationLog) takeRaised() []raisedWarning {
	raised := l.raised
	l.raised = nil
	return raised
}

// logTime returns a time as an event writes it: in UTC, with
// milliseconds.
func logTime(t time.Time) string {
	return t.UTC().Format(logTimeLayout)
}
