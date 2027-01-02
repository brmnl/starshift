package operation

import (
	"context"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/hook"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
)

// whole reports whether a targeted server records every pre-switch entry
// of a release as completed, whatever its name. Such a record counts on
// every targeted server.
func (d *deployment) whole(file string) bool {
	return slices.ContainsFunc(d.sites, func(s *site) bool { return s.gates.Read[file].Completed })
}

// outcome returns the recorded end of an entry of a release, as far as
// the targeted servers state it: state.EntryCompleted where one of them
// records the entry as completed, which counts on every server, and
// state.EntryFailed where one of them records that the run of the entry
// which operation started has failed. Otherwise it is empty.
func (d *deployment) outcome(file, name, operation string) string {
	if d.whole(file) {
		return state.EntryCompleted
	}
	end := ""
	for _, s := range d.sites {
		for _, entry := range s.gates.Read[file].Entries {
			switch {
			case entry.Name != name:
			case entry.State == state.EntryCompleted:
				return state.EntryCompleted
			case entry.State == state.EntryFailed && entry.Operation == operation:
				end = state.EntryFailed
			}
		}
	}
	return end
}

// recorded returns what the targeted servers record of an entry for a
// release: as completed where one of them records that, as unknown where
// one records a start whose end none records or holds a gate that cannot
// be read, and as failed where one records that.
func (d *deployment) recorded(file, name string) planner.Recorded {
	if d.outcome(file, name, "") == state.EntryCompleted {
		return planner.RecordedCompleted
	}
	recorded := planner.RecordedNot
	for _, s := range d.sites {
		if slices.Contains(s.gates.Unreadable, file) {
			return planner.RecordedUnknown
		}
		for _, entry := range s.gates.Read[file].Entries {
			if entry.Name != name {
				continue
			}
			// An entry that was skipped has not run.
			switch {
			case entry.State == state.EntryFailed, d.outcome(file, name, entry.Operation) == state.EntryFailed:
				recorded = planner.RecordedFailed
			case entry.State == state.EntryStarted:
				return planner.RecordedUnknown
			}
		}
	}
	return recorded
}

// open describes the entries of a server whose outcome is not known: an
// entry that was started and whose end no targeted server records, and
// every entry of a gate that cannot be read.
func (d *deployment) open(s *site) []string {
	var unknown []string
	for _, file := range s.gates.Files {
		if slices.Contains(s.gates.Unreadable, file) {
			unknown = append(unknown, unreadableGate(file))
			continue
		}
		gate := s.gates.Read[file]
		for _, entry := range gate.Entries {
			if entry.State == state.EntryStarted && d.outcome(file, entry.Name, entry.Operation) == "" {
				unknown = append(unknown, startedEntry(gate, entry))
			}
		}
	}
	return unknown
}

// unreadableGate describes the entries of a gate that cannot be read, and
// startedEntry an entry whose outcome is not known.
func unreadableGate(file string) string {
	return "every entry of the gate " + file + ", which cannot be read"
}

func startedEntry(gate state.Gate, entry state.GateEntry) string {
	where := entry.Where
	if where == state.WhereOperator {
		where = "the operator machine"
	}
	return "the pre-switch entry " + entry.Name + " of the release " + gate.Subject + ", which ran on " + where
}

// settled reports whether the outcome of every hook entry that a targeted
// server records is known. A deployment is refused otherwise, whatever the
// release of the entry (HKS-015). A rollback states the same as one of
// its checks (REL-039).
func (d *deployment) settled() bool {
	known := true
	for _, s := range d.sites {
		if unknown := d.open(s); len(unknown) > 0 {
			known = false
			phase := d.phase
			if phase == "" {
				phase = output.PhasePreflight
			}
			d.fail(d.outcomeUnknown(s.server.Name, string(phase), unknown))
		}
	}
	return known
}

// outcomeUnknown returns the refusal of a command while a hook entry of
// the project and environment has an unknown outcome on a server
// (docs/spec/13-hooks.md, HKS-015).
func (d *deployment) outcomeUnknown(server, phase string, entries []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.HookOutcomeUnknown,
		Message:  "a hook entry of the project and environment has an unknown outcome on " + server,
		Scope:    exit.Scope{Server: server, Operation: d.request.Operation, Phase: phase},
		Cause:    "the outcome is not known of " + strings.Join(entries, "; "),
		Observed: nothingChanged + " on any server",
		Next: []exit.Action{
			{Action: "state that the entry completed", Command: "starshift recover --hooks completed"},
			{Action: "or let the entry run again", Command: "starshift recover --hooks rerun"},
		},
	}
}

// switching runs the entries of pre-switch, after the prepare phase has
// completed on every targeted server and before the first container of
// the release is started, and reports whether the operation continues. An
// entry that a targeted server records as completed for the release does
// not run. Every other entry is recorded as started on every targeted
// server before it starts, and with its outcome when it ended (HKS-015).
// A rollback runs none (HKS-004).
func (d *deployment) switching(ctx context.Context) bool {
	h := d.request.Hooks
	if d.rollback != nil || len(h.entries(hook.PreSwitch)) == 0 {
		return true
	}
	if d.stopped(ctx) {
		return false
	}
	file, err := d.namespace.ReleaseGateFile(d.plan.Decision.Release)
	if err != nil {
		d.fail(d.internal(err))
		return false
	}
	runner, place := h.setup.Runner, output.Place{Phase: d.phase}
	recorded := true
	result := runner.Each(ctx, hook.PreSwitch, h.entries(hook.PreSwitch), place, func(entry hook.Entry) hook.Result {
		if !recorded {
			return runner.NotRun(hook.PreSwitch, entry, place)
		}
		if d.outcome(file, entry.ID, "") == state.EntryCompleted {
			recorded = d.mark(ctx, file, entry.ID, state.EntryCompleted, true)
			return runner.AlreadyCompleted(hook.PreSwitch, entry, place)
		}
		if recorded = d.mark(ctx, file, entry.ID, state.EntryStarted, true); !recorded {
			// The entry does not start. Where the record can still be
			// written it says so, and the next deployment runs the entry.
			d.mark(ctx, file, entry.ID, state.EntryFailed, false)
			return runner.NotRun(hook.PreSwitch, entry, place)
		}
		one := runner.RunEntry(ctx, hook.PreSwitch, entry, h.variables, place)
		end := state.EntryFailed
		if one.Status == hook.StatusSucceeded {
			end = state.EntryCompleted
		}
		recorded = d.mark(ctx, file, entry.ID, end, true)
		return one
	})
	h.results = append(h.results, result.Entries...)
	if !d.passed(ctx, hook.PreSwitch, d.behind(), result) {
		return false
	}
	return recorded
}

// mark writes the state of an entry into the gate of the release on every
// targeted server that does not hold it, the servers at the same time,
// and reports whether each of them holds it. The write is completed
// whatever becomes of ctx. reports states that a server on which the
// write failed is reported as an error.
func (d *deployment) mark(ctx context.Context, file, name, to string, reports bool) bool {
	ctx = context.WithoutCancel(ctx)
	now := d.clock.Now()
	whole := d.whole(file)
	errs := each(d.sites, func(s *site) error {
		gate, held := s.gates.Read[file]
		if gate.Completed {
			return nil
		}
		if !held {
			gate = state.Gate{Format: state.Format, Subject: d.plan.Decision.Release, Entries: []state.GateEntry{}}
			if err := s.reached.Directory.MakeDir(ctx, d.namespace.HooksDir()); err != nil {
				return err
			}
		}
		// The servers of the gate are those of every run of the release.
		gate.Servers = slices.Clone(gate.Servers)
		for _, server := range d.names() {
			if !slices.Contains(gate.Servers, server) {
				gate.Servers = append(gate.Servers, server)
			}
		}
		entry := state.GateEntry{Name: name, Where: state.WhereOperator, State: to, Operation: d.request.Operation, Time: now}
		gate.Entries = slices.Clone(gate.Entries)
		index := slices.IndexFunc(gate.Entries, func(other state.GateEntry) bool { return other.Name == name })
		switch {
		case whole:
			// The record for the release as a whole is copied as it is.
			gate.Completed = true
		case index < 0:
			gate.Entries = append(gate.Entries, entry)
		case gate.Entries[index].State == to && to == state.EntryCompleted:
			return nil
		default:
			gate.Entries[index] = entry
		}
		data, err := gate.Encode()
		if err != nil {
			return err
		}
		if err := s.reached.Directory.WriteFile(ctx, file, data); err != nil {
			return err
		}
		s.gates.Read[file] = gate
		return nil
	})
	written := true
	for index, s := range d.sites {
		if errs[index] == nil {
			continue
		}
		written = false
		if reports {
			if d.failedAt == "" {
				d.failedAt = string(hook.PreSwitch)
			}
			d.fail(d.notRecorded(s.server.Name, name, to, errs[index]))
		}
	}
	return written
}

// notRecorded returns the error of a server on which the state of a
// pre-switch entry could not be written. No container of the release is
// started then.
func (d *deployment) notRecorded(server, name, to string, err error) *exit.StructuredError {
	observed := "the entry completed, and no container of an application service of the new release was started"
	switch to {
	case state.EntryStarted:
		observed = "the entry did not run, and no container of an application service of the new release was started"
	case state.EntryFailed:
		observed = "the entry ran and did not succeed, and no container of an application service of the new release was started"
	}
	return &exit.StructuredError{
		Class:    d.behind(),
		Code:     exit.HookNotRecorded,
		Message:  "the state of the pre-switch entry " + name + " could not be recorded on " + server,
		Scope:    exit.Scope{Server: server, Release: d.plan.Decision.Release, Operation: d.request.Operation, Phase: string(d.phase)},
		Cause:    "writing the state " + to + ": " + err.Error(),
		Observed: observed,
		Next: []exit.Action{
			{Action: "see what the server holds", Command: "starshift status"},
			{Action: "correct the cause and run the command again: it continues the release, and is refused where the outcome of an entry is then not known", Command: "starshift deploy"},
		},
	}
}
