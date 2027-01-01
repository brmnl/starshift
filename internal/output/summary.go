package output

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// Summary is what a command that works reports when it ends: the content
// of the final summary. A JSON document of the command is built from the
// same values.
type Summary struct {
	// Command, Project, Environment and Operation identify the
	// invocation.
	Command     string
	Project     string
	Environment string
	Operation   string
	// Release and Version are those acted on, where applicable.
	Release string
	Version string
	// Outcome, Class and StateAfter are the result of the command.
	Outcome    Outcome
	Class      exit.Class
	StateAfter StateAfter
	// Started and Finished are the start and the end of the invocation.
	Started  time.Time
	Finished time.Time
	// Phases holds the phases in the order they ran.
	Phases []PhaseResult
	// Servers holds one row per targeted server, in inventory order.
	Servers []ServerResult
	// Stateful holds the stateful services that the command created or
	// updated.
	Stateful []StatefulResult
	// Warnings and Errors are those of the command, in order of
	// occurrence.
	Warnings []WarningEntry
	Errors   []*exit.StructuredError
	// Next holds the next actions that the command named.
	Next []exit.Action
	// LogFile is the path of the local log file of the invocation.
	LogFile string
}

// PhaseResult is the result of a lifecycle phase.
type PhaseResult struct {
	Name     Phase
	State    State
	Duration time.Duration
}

// ServerResult is the result of a targeted server.
type ServerResult struct {
	Name string
	// Batch is the number of the batch of the server, or 0 for none.
	Batch   int
	Outcome ServerOutcome
	// Release is the current release after the command and Before the
	// one before it; an empty text means that it is not known.
	Release string
	Before  string
	// Detail names the service and the cause of a failed or partial
	// server.
	Detail string
	// Duration is the time spent on the server.
	Duration time.Duration
	// Services holds the services that were handled, in the order in
	// which their outcomes were reported.
	Services []ServiceResult
}

// ServiceResult is the result of a service on a server.
type ServiceResult struct {
	Name     string
	Outcome  ServiceOutcome
	Duration time.Duration
}

// StatefulResult is the result of a stateful service that the command
// created or updated.
type StatefulResult struct {
	Server  string
	Service string
	Outcome string
}

// summary collects the final summary from what the events reported. A
// targeted server without a reported outcome is not_started when no work
// on it was reported, and unknown otherwise. A phase without a reported
// end has no known state.
func (r *Run) summary(f Final, at time.Time) Summary {
	outcome := f.Outcome
	if outcome == "" {
		outcome = OutcomeOf(f.Class)
	}
	s := Summary{
		Command:     r.header.Command,
		Project:     r.header.Project,
		Environment: r.header.Environment,
		Operation:   r.header.Operation,
		Release:     r.release,
		Version:     r.version,
		Outcome:     outcome,
		Class:       f.Class,
		StateAfter:  f.StateAfter,
		Started:     r.started,
		Finished:    at,
		Stateful:    append([]StatefulResult{}, r.stateful...),
		Warnings:    append([]WarningEntry{}, r.warnings...),
		Errors:      append([]*exit.StructuredError{}, r.failures...),
		Next:        f.Next,
		LogFile:     r.logFile,
	}
	for _, p := range r.phases {
		result := PhaseResult{Name: p.name, State: p.state, Duration: p.spent}
		if p.running {
			result.State, result.Duration = StateNotKnown, at.Sub(p.started)
		}
		s.Phases = append(s.Phases, result)
	}
	for _, name := range r.servers {
		row := r.rows[name]
		result := ServerResult{
			Name:     name,
			Batch:    row.batch,
			Outcome:  row.result.Outcome,
			Release:  row.result.Release,
			Before:   row.result.Before,
			Detail:   row.result.Detail,
			Duration: row.spent,
			Services: append([]ServiceResult{}, row.services...),
		}
		switch {
		case row.finished:
		case row.started.IsZero():
			result.Outcome = ServerNotStarted
		default:
			result.Outcome, result.Duration = ServerUnknown, at.Sub(row.started)
		}
		s.Servers = append(s.Servers, result)
	}
	return s
}

// Mixed reports whether the targeted servers do not all have the same
// current release after the command.
func (s Summary) Mixed() bool {
	for _, server := range s.Servers[min(1, len(s.Servers)):] {
		if server.Release != s.Servers[0].Release {
			return true
		}
	}
	return false
}

// Text returns the final summary as text, as standard output holds it.
// The level decides only whether the path of the local log file is named
// after a success. With color, the outcomes and the words that start a
// warning or an error are styled; every state is also a word.
func (s Summary) Text(level Level, color bool) string {
	var text strings.Builder
	s.writeHeader(&text, color)
	s.writePhases(&text, color)
	s.writeServers(&text, color)
	if len(s.Stateful) > 0 {
		text.WriteString("\nStateful services:\n")
		for _, stateful := range s.Stateful {
			fmt.Fprintf(&text, "  %s on %s: %s\n", visible(stateful.Service), visible(stateful.Server), visible(stateful.Outcome))
		}
	}
	if len(s.Next) > 0 {
		text.WriteString("\n")
		label := "Next:"
		for _, next := range s.Next {
			fmt.Fprintf(&text, "%-5s  %s\n", label, visible(next.Action))
			if next.Command != "" {
				fmt.Fprintf(&text, "         %s\n", visible(next.Command))
			}
			label = ""
		}
	}
	if len(s.Warnings)+len(s.Errors) > 0 {
		text.WriteString("\n")
	}
	for _, warning := range s.Warnings {
		fmt.Fprintf(&text, "%s: %s\n", WordWarning.Styled(color), visible(warningText(warning.Message, warning.Code)))
		if scope := warningScope(warning.Scope); scope != "" {
			fmt.Fprintf(&text, "  Scope:     %s\n", visible(scope))
		}
	}
	for _, e := range s.Errors {
		text.WriteString(WordError.Styled(color) + visible(strings.TrimPrefix(ErrorText(e, false), WordError.String())))
	}
	if s.LogFile != "" && (s.Class != exit.Success || level >= Verbose) {
		fmt.Fprintf(&text, "\nLog file: %s\n", visible(s.LogFile))
	}
	return text.String()
}

func (s Summary) writeHeader(text *strings.Builder, color bool) {
	fmt.Fprintf(text, "%s: %s\n", visible(s.Command), outcomeWords(s.Outcome))
	for _, part := range []struct{ label, value string }{
		{"Project:", s.Project},
		{"Environment:", s.Environment},
		{"Release:", s.Release},
		{"Version:", s.Version},
		{"Operation:", s.Operation},
	} {
		if part.value != "" {
			fmt.Fprintf(text, "  %-13s %s\n", part.label, visible(part.value))
		}
	}
	fmt.Fprintf(text, "  %-13s %s (exit class %d)\n", "Outcome:", styled(string(s.Outcome), outcomeSequence(s.Outcome), color), s.Class)
	if s.StateAfter != "" {
		fmt.Fprintf(text, "  %-13s %s: %s\n", "State after:", s.StateAfter, stateAfterWords(s.StateAfter))
	}
	fmt.Fprintf(text, "  %-13s %s\n", "Duration:", spanText(s.Finished.Sub(s.Started)))
}

func (s Summary) writePhases(text *strings.Builder, color bool) {
	if len(s.Phases) == 0 {
		return
	}
	text.WriteString("\nPhases:\n")
	for _, phase := range s.Phases {
		word := phase.State.word()
		spent := ""
		if phase.State != StateSkipped {
			spent = strings.Repeat(" ", stateColumn-len(word.String())) + spanText(phase.Duration)
		}
		fmt.Fprintf(text, "  %s%s%s\n", pad(visible(string(phase.Name)), phaseColumn), word.Styled(color), spent)
	}
}

func (s Summary) writeServers(text *strings.Builder, color bool) {
	if len(s.Servers) == 0 {
		return
	}
	rows := [][]string{{"SERVER", "BATCH", "OUTCOME", "RELEASE", "BEFORE", "DURATION", "DETAIL"}}
	for _, server := range s.Servers {
		batch := "-"
		if server.Batch > 0 {
			batch = strconv.Itoa(server.Batch)
		}
		rows = append(rows, []string{
			visible(server.Name), batch, string(server.Outcome), releaseText(server.Release), releaseText(server.Before),
			spanText(server.Duration), visible(server.Detail),
		})
	}
	widths := make([]int, len(rows[0]))
	for _, row := range rows {
		for i, cell := range row {
			widths[i] = max(widths[i], len([]rune(cell)))
		}
	}
	text.WriteString("\nServers:\n")
	for n, row := range rows {
		var line strings.Builder
		for i, cell := range row {
			shown := cell
			if n > 0 && i == 2 {
				shown = styled(cell, serverSequence(ServerOutcome(cell)), color)
			}
			line.WriteString(shown)
			if i < len(row)-1 {
				line.WriteString(strings.Repeat(" ", widths[i]-len([]rune(cell))+2))
			}
		}
		text.WriteString("  " + strings.TrimRight(line.String(), " ") + "\n")
	}
	if s.Mixed() {
		text.WriteString("\nThe environment is mixed: the targeted servers do not all run the same release.\n")
	}
}

// releaseText returns a release as a row shows it: the word "unknown"
// for one that is not known.
func releaseText(release string) string {
	if release == "" {
		return Unknown
	}
	return visible(release)
}

// warningScope returns the scope of a warning as text.
func warningScope(s Scope) string {
	value := func(member *string) string {
		if member == nil {
			return ""
		}
		return *member
	}
	return ScopeText(exit.Scope{
		Server:    value(s.Server),
		Service:   value(s.Service),
		Release:   value(s.Release),
		Operation: value(s.Operation),
		Phase:     value(s.Phase),
	})
}

// outcomeWords states the outcome of a command in words.
func outcomeWords(o Outcome) string {
	switch o {
	case OutcomeSucceeded:
		return "succeeded"
	case OutcomeUnchanged:
		return "nothing needed to change"
	case OutcomeFailed:
		return "failed"
	case OutcomeUsageError:
		return "the command line is not valid"
	case OutcomeInvalidConfiguration:
		return "the configuration is not valid"
	case OutcomeRefused:
		return "refused before any change"
	case OutcomeDeclined:
		return "declined, nothing was changed"
	case OutcomePartial:
		return "ended in a partial state"
	case OutcomeLiveWithFailures:
		return "the change is complete on every targeted server, and a later step failed"
	case OutcomeProblemsFound:
		return "found a problem"
	case OutcomeInterrupted:
		return "interrupted by a signal"
	case OutcomeExited:
		return "the command in the container ran to its end"
	default:
		return "ended in an unknown state"
	}
}

// stateAfterWords states what is being served after a command.
func stateAfterWords(s StateAfter) string {
	switch s {
	case AfterUnchanged:
		return "what is being served did not change"
	case AfterChanged:
		return "every change of the plan was made"
	case AfterPartial:
		return "some changes of the plan were made"
	default:
		return "what is being served could not be established"
	}
}

// outcomeSequence returns the control sequence of the colour of an
// outcome of a command.
func outcomeSequence(o Outcome) string {
	switch o {
	case OutcomeSucceeded, OutcomeUnchanged, OutcomeExited:
		return sequenceGreen
	case OutcomeLiveWithFailures, OutcomeProblemsFound:
		return sequenceYellow
	default:
		return sequenceRed
	}
}

// serverSequence returns the control sequence of the colour of an
// outcome of a server, or the empty string for one without a colour.
func serverSequence(o ServerOutcome) string {
	switch o {
	case ServerSucceeded, ServerUnchanged:
		return sequenceGreen
	case ServerNotStarted:
		return ""
	default:
		return sequenceRed
	}
}

// styled returns a word enclosed in the control sequences of a colour
// when color is true, and the plain word otherwise.
func styled(word, sequence string, color bool) string {
	if !color || sequence == "" {
		return word
	}
	return sequence + word + sequenceReset
}
