package output

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/duration"
)

const (
	// phaseColumn and stateColumn are the widths of the name and of the
	// state in the line of a phase.
	phaseColumn = 11
	stateColumn = 9
	// defaultWidth is the number of columns of a terminal whose width is
	// not known.
	defaultWidth = 80
	// maxWorkLines limits the lines of work in progress, so that the
	// lines that change fit on a terminal.
	maxWorkLines = 12
)

// Control sequences that move the cursor up by a number of lines and to
// the start of the line, and the one that erases from the cursor to the
// end of the screen.
const (
	sequenceUp    = "\x1b[%dA\r"
	sequenceErase = "\x1b[J"
)

// draw writes ordinary lines and then the lines that change, in one
// write. The lines that change stand below the ordinary lines: they are
// erased first and written again afterwards, so they are redrawn in
// place. Nothing is written when nothing changed.
func (r *Run) draw(ordinary []string, at time.Time) {
	var region []string
	if !r.suspended && !r.finished && r.settings.Level.Shows(ProgressLines) {
		region = r.regionLines(at)
	}
	if len(ordinary) == 0 && slices.Equal(region, r.region) {
		return
	}
	var frame strings.Builder
	if n := len(r.region); n > 0 {
		fmt.Fprintf(&frame, sequenceUp, n)
		frame.WriteString(sequenceErase)
	}
	for _, text := range ordinary {
		frame.WriteString(text + "\n")
	}
	for _, text := range region {
		frame.WriteString(text + "\n")
	}
	r.region = region
	r.writeStderr(frame.String())
}

// regionLines returns the lines that change: each running phase with its
// elapsed time, the batch and the number of servers finished, and one
// line for each server and service that is being worked on, with the
// current step and the time elapsed in it. No line is longer than the
// terminal is wide, so that none wraps.
func (r *Run) regionLines(at time.Time) []string {
	limit := defaultWidth
	if r.width != nil {
		if width := r.width(); width > 0 {
			limit = width
		}
	}
	// The last column stays free: a terminal may wrap when it is used.
	limit = max(limit-1, 1)

	var lines []string
	for _, p := range r.phases {
		if !p.running {
			continue
		}
		before := pad(string(p.name), phaseColumn)
		word := WordRunning
		after := strings.Repeat(" ", stateColumn-len(word.String())) + elapsedText(at.Sub(p.started))
		plain := cut(before+word.String()+after, limit)
		if r.settings.StderrColor && len(plain) >= len(before)+len(word.String()) {
			plain = before + word.Styled(true) + plain[len(before)+len(word.String()):]
		}
		lines = append(lines, plain)
	}
	if counts := r.counts(); counts != "" {
		lines = append(lines, cut("  "+counts, limit))
	}
	for _, text := range r.workLines(at) {
		lines = append(lines, cut("  "+text, limit))
	}
	return lines
}

// counts states the batch that is being processed and the number of
// servers finished out of the number targeted. It is empty before the
// work on the first server starts, after every server has its outcome,
// and for a command that targets one server.
func (r *Run) counts() string {
	if len(r.servers) < 2 || r.finishedServers() == len(r.servers) {
		return ""
	}
	batch, batches, begun := 0, 0, false
	for _, s := range r.rows {
		if s.started.IsZero() {
			continue
		}
		begun = true
		if s.batch > batch {
			batch, batches = s.batch, s.batches
		}
	}
	if !begun {
		return ""
	}
	text := fmt.Sprintf("%d of %d servers finished", r.finishedServers(), len(r.servers))
	if batch > 0 {
		text = fmt.Sprintf("batch %d of %d: %s", batch, batches, text)
	}
	return text
}

// workRow is one line of work in progress: the server and the service,
// the step or the hook entry, and the time elapsed in it.
type workRow struct {
	target string
	name   string
	text   string
}

// workLines returns one line for each service that is being worked on,
// with its current step, and one for each other step and hook entry in
// progress.
func (r *Run) workLines(at time.Time) []string {
	var rows []workRow
	for _, item := range r.work {
		switch item.kind {
		case workService:
			current := workRow{target: targetOf(item.place)}
			for _, step := range r.work {
				if step.kind == workStep && step.place.Server == item.place.Server && step.place.Service == item.place.Service {
					current.name, current.text = step.name, stepText(step, at)
				}
			}
			rows = append(rows, current)
		case workStep:
			if item.place.Service != "" && r.serviceInWork(item.place.Server, item.place.Service) {
				// The line of the service shows the step.
				continue
			}
			rows = append(rows, workRow{target: targetOf(item.place), name: item.name, text: stepText(item, at)})
		case workHook:
			rows = append(rows, workRow{target: targetOf(item.place), name: item.name, text: elapsedText(at.Sub(item.started))})
		}
	}
	more := 0
	if len(rows) > maxWorkLines {
		more = len(rows) - (maxWorkLines - 1)
		rows = rows[:maxWorkLines-1]
	}
	targets, names := 0, 0
	for _, row := range rows {
		targets = max(targets, utf8.RuneCountInString(row.target))
		names = max(names, utf8.RuneCountInString(row.name))
	}
	lines := make([]string, 0, len(rows)+1)
	for _, row := range rows {
		text := ""
		if targets > 0 {
			text = pad(row.target, targets+1) + " "
		}
		text += pad(row.name, names+1) + " " + row.text
		lines = append(lines, strings.TrimRight(visible(text), " "))
	}
	if more > 0 {
		lines = append(lines, fmt.Sprintf("and %d more", more))
	}
	return lines
}

// serviceInWork reports whether a service of a server is being worked
// on.
func (r *Run) serviceInWork(server, service string) bool {
	return slices.ContainsFunc(r.work, func(item *workItem) bool {
		return item.kind == workService && item.place.Server == server && item.place.Service == service
	})
}

// stepText states the time elapsed in a step and, for a wait, what is
// waited for and the limit, such as "waiting for readiness, 12s of 30s".
func stepText(item *workItem, at time.Time) string {
	text := elapsedText(at.Sub(item.started))
	if item.waits != "" {
		if item.limit > 0 {
			text += " of " + duration.Format(item.limit)
		}
		text = "waiting for " + item.waits + ", " + text
	}
	if item.detail != "" {
		text += ", " + item.detail
	}
	return text
}

// cut returns the start of a text that fits into a number of columns. A
// character counts as one column.
func cut(text string, columns int) string {
	if utf8.RuneCountInString(text) <= columns {
		return text
	}
	return string([]rune(text)[:columns])
}
