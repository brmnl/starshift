package operation

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
)

// RecoverRequest is what "recover --hooks" is run from
// (docs/spec/05-state-locking-and-recovery.md, STA-024).
type RecoverRequest struct {
	// Operation is the operation identifier of the invocation.
	Operation string
	// Effective is the effective configuration of the environment, and
	// Inventory its inventory.
	Effective *config.Effective
	Inventory *inventory.Inventory
	// Servers holds the targeted servers in the order of the inventory.
	Servers []inventory.Server
	// Hooks is the answer of the operator: audit.HooksCompleted or
	// audit.HooksRerun.
	Hooks audit.Hooks
	// Operator is the identity that the operator machine declares, and
	// ToolVersion the version of starshift.
	Operator    string
	ToolVersion string
	// LockWait is the value of --lock-wait (STA-010).
	LockWait time.Duration
	// Reach reaches the servers.
	Reach Reach
	// Events takes the events of the command.
	Events Reporter
	// Clock is the time of the command. Nil means the clock of the system.
	Clock deploy.Clock
	// Engines is the record of the engine identities of the project. Nil
	// means that no identity is compared or recorded.
	Engines Engines

	// take takes the locks. Nil means lock.Take. Only the tests of this
	// package set it, to reach the locks of a run.
	take func(ctx context.Context, request lock.Request, servers []lock.Server) (*lock.Set, error)
}

// RecoverResult is the result of "recover --hooks".
type RecoverResult struct {
	Result
	// Hooks is the answer of the operator.
	Hooks audit.Hooks
	// Settled describes, by the name of their server, the entries whose
	// outcome the command recorded.
	Settled map[string][]string
}

// recovering is one run of Recover.
type recovering struct {
	d       *deployment
	answer  audit.Hooks
	settled map[string][]string
}

// Recover records the answer of the operator for every pre-switch entry
// whose outcome is not known on the targeted servers, and does nothing
// else (docs/spec/05-state-locking-and-recovery.md, STA-024;
// docs/design/design.md, section 7.3).
//
//   - It reaches and checks every targeted server and reads its gates
//     without a lock. Where the outcome of every entry is known, it ends
//     there and has changed nothing.
//   - It takes the lock on every targeted server, or on none, appends the
//     start entry to the audit log of each, and reads the gates again.
//   - It writes the gates. The answer completed records an entry as
//     completed, and the answer rerun as failed, so that the next
//     deployment of its release runs it. The record keeps the operation
//     that started the entry: the answer settles that run on every server.
//   - A gate that cannot be read does not name its entries and is written
//     new: for the answer completed as the record that every entry of the
//     release is completed, and for the answer rerun without an entry.
//   - It appends the end entry to the audit logs and releases the locks.
//
// It starts no entry and no container. The same command again settles
// what is left.
func Recover(ctx context.Context, request RecoverRequest) RecoverResult {
	d, err := begin(Request{
		Operation: request.Operation,
		Plan: planner.Request{
			Effective: request.Effective,
			Inventory: request.Inventory,
			Scope:     inventory.Scope{Servers: request.Servers},
			Release:   planner.Release{Operator: request.Operator, ToolVersion: request.ToolVersion},
		},
		LockWait: request.LockWait,
		Servers:  request.Reach,
		Events:   request.Events,
		Clock:    request.Clock,
		Engines:  request.Engines,
		take:     request.take,
	})
	d.recovery = &request
	r := &recovering{d: d, answer: request.Hooks, settled: map[string][]string{}}
	if err == nil && request.Hooks != audit.HooksCompleted && request.Hooks != audit.HooksRerun {
		err = &inputError{field: "hooks", problem: "the answer is neither completed nor rerun"}
	}
	if err != nil {
		d.fail(d.internal(err))
		return r.end(ctx)
	}
	d.emit(output.OperationStarted{Servers: d.names()})
	r.run(ctx)
	return r.end(ctx)
}

// run makes the steps of the command up to its last change.
func (r *recovering) run(ctx context.Context) {
	d := r.d
	if !d.connect(ctx) || !r.observe(ctx) {
		return
	}
	if !slices.ContainsFunc(d.sites, func(s *site) bool { return len(d.open(s)) > 0 }) {
		for _, s := range d.sites {
			d.finish(s, output.ServerUnchanged, "")
		}
		return
	}
	if !d.lock(ctx) {
		return
	}
	d.begins(output.PhasePreflight)
	if !d.ends(r.observe(ctx) && !d.stopped(ctx) && d.held(ctx)) {
		return
	}
	d.begins(output.PhaseRollout)
	// What is open on a server is established before the first write: a
	// gate that is written counts for the other servers.
	open := map[*site][]string{}
	for _, s := range d.sites {
		open[s] = d.open(s)
	}
	// The writes are completed whatever becomes of ctx: each is short.
	work := context.WithoutCancel(ctx)
	files := map[*site]map[string]state.Gate{}
	for _, s := range d.sites {
		files[s] = r.answered(s)
	}
	errs := each(d.sites, func(s *site) error { return r.write(work, s, files[s]) })
	done := true
	for index, s := range d.sites {
		switch err := errs[index]; {
		case err != nil:
			done = false
			r.failed(s, err)
		case len(open[s]) == 0:
			d.finish(s, output.ServerUnchanged, "")
		default:
			r.settled[s.server.Name], d.changed = open[s], true
			d.finish(s, output.ServerSucceeded, r.recorded(s, open[s]))
		}
	}
	d.ends(done)
}

// observe reads the gates of every targeted server, and reports one error
// for each that could not be read.
func (r *recovering) observe(ctx context.Context) bool {
	d := r.d
	if d.stopped(ctx) {
		return false
	}
	errs := each(d.sites, func(s *site) error {
		var err error
		s.gates, err = s.reached.Gates(ctx, d.namespace)
		return err
	})
	phase := d.phase
	if phase == "" {
		phase = output.PhasePreflight
	}
	observed := true
	for index, s := range d.sites {
		if errs[index] == nil {
			continue
		}
		observed = false
		if d.stopped(ctx) {
			break
		}
		d.fail(d.lostBefore(s.server.Name, errs[index], phase))
	}
	return observed
}

// answered returns the gates of a server as the answer of the operator
// leaves them, by their files: those with an entry whose outcome is not
// known, and those that cannot be read.
func (r *recovering) answered(s *site) map[string]state.Gate {
	d := r.d
	now := d.clock.Now()
	to := state.EntryCompleted
	if r.answer == audit.HooksRerun {
		to = state.EntryFailed
	}
	changed := map[string]state.Gate{}
	for file, gate := range s.gates.Read {
		entries := slices.Clone(gate.Entries)
		answered := false
		for index, entry := range entries {
			if entry.State == state.EntryStarted && d.outcome(file, entry.Name, entry.Operation) == "" {
				entries[index].State, entries[index].Time, answered = to, now, true
			}
		}
		if answered {
			gate.Entries = entries
			changed[file] = gate
		}
	}
	for _, file := range s.gates.Unreadable {
		release := strings.TrimSuffix(file[strings.LastIndexByte(file, '/')+1:], ".json")
		gate := state.Gate{Format: state.Format, Subject: release, Servers: d.names(), Entries: []state.GateEntry{}}
		// What another targeted server records for the release as a whole
		// is known and counts here.
		gate.Completed = r.answer == audit.HooksCompleted || d.whole(file)
		changed[file] = gate
	}
	return changed
}

// write writes gates of a server, in the order of their files.
func (r *recovering) write(ctx context.Context, s *site, gates map[string]state.Gate) error {
	var files []string
	for file := range gates {
		files = append(files, file)
	}
	slices.Sort(files)
	for _, file := range files {
		data, err := gates[file].Encode()
		if err != nil {
			return err
		}
		if err := s.reached.Directory.WriteFile(ctx, file, data); err != nil {
			return err
		}
	}
	return nil
}

// failed settles a server on which a gate could not be written. Whether
// the write took effect is then not known: the command again settles it.
func (r *recovering) failed(s *site, err error) {
	d := r.d
	var lost *lock.LostError
	if errors.As(err, &lost) {
		d.fail(d.lost(s.server.Name, &deploy.UnknownError{Server: s.server.Name, Step: string(output.PhaseRollout), Cause: err}, exit.Partial, "the answer is not recorded there; the outcome of the entries stays unknown"))
		d.finish(s, output.ServerUnknown, "the lock was lost")
		return
	}
	failure := &exit.StructuredError{
		Class:    exit.Partial,
		Code:     exit.HookNotRecorded,
		Message:  "the answer for the hook entries could not be recorded on " + s.server.Name,
		Scope:    exit.Scope{Server: s.server.Name, Operation: d.request.Operation, Phase: string(d.phase)},
		Cause:    err.Error(),
		Observed: "no entry was started, and what is being served did not change; whether the answer is recorded on the server is not known",
		Next: []exit.Action{
			{Action: "see what the server holds", Command: "starshift status"},
			{Action: "correct the cause and run the command again: it settles what is left", Command: d.command()},
		},
	}
	d.fail(failure)
	d.finish(s, output.ServerUnknown, failure.Message)
}

// recorded states what was recorded for the described entries, and what
// follows from it.
func (r *recovering) recorded(s *site, entries []string) string {
	unreadable := len(s.gates.Unreadable) > 0
	if r.answer == audit.HooksRerun {
		text := "recorded as failed: " + strings.Join(entries, "; ") + "; the next deployment of the release runs them"
		if unreadable {
			text += ", except an entry that another targeted server records as completed"
		}
		return text
	}
	text := "recorded as completed: " + strings.Join(entries, "; ") + "; no deployment of the release runs them again"
	if unreadable {
		text += "; of a release whose gate could not be read no pre-switch entry runs any more, also one that had not started"
	}
	return text
}

// end appends the end entries of the audit log, releases the locks and
// returns the result.
func (r *recovering) end(ctx context.Context) RecoverResult {
	d := r.d
	for _, s := range d.sites {
		d.finish(s, output.ServerNotStarted, "")
	}
	if d.halt != nil {
		d.fail(d.halted())
	}
	d.closing(context.WithoutCancel(ctx))
	result := RecoverResult{Result: d.result(d.class()), Hooks: r.answer, Settled: r.settled}
	// The command changes records only: no service is started, stopped or
	// replaced, and it does not read which release a server serves.
	result.StateAfter, result.Mixed, result.Next = output.AfterUnchanged, false, nil
	return result
}

// Lines returns the result as the lines that the command prints last.
func (r RecoverResult) Lines() []string {
	var lines []string
	known := len(r.Servers) > 0
	for _, server := range r.Servers {
		line := server.Name + ": " + string(server.Outcome)
		if server.Detail != "" {
			line += ": " + server.Detail
		}
		lines = append(lines, line)
		known = known && server.Outcome == output.ServerUnchanged
	}
	if known {
		lines = append(lines, "The outcome of every hook entry that the targeted servers record is known: --hooks "+string(r.Hooks)+" had no effect.")
	}
	return lines
}
