package handoff

import (
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
)

// A rollback calls the functions of this file where a deployment calls
// Observation and Notice: Past, with what deploy.Server.Past returned
// under the lock, for the request of planner.PrepareRollback, and
// RollbackNotice with the plan. Services, Compared, Confirmation and Plan
// serve a rollback as they serve a deployment: the run of a server is the
// same.

// Past returns what the planner takes of every release record of one
// server, for a rollback. A file whose name is not that of a record
// states no sequence number and no release, and is left out.
func Past(history deploy.History, records deploy.Records) planner.Past {
	past := planner.Past{Records: planner.Records(records), History: history.Records}
	for _, file := range history.Uncounted {
		if file.Reason == deploy.UncountedName {
			continue
		}
		past.Uncounted = append(past.Uncounted, planner.Uncounted{
			File:    file.File,
			Seq:     file.Seq,
			Release: file.Release,
			Later:   file.Reason == deploy.UncountedFormat,
		})
	}
	return past
}

// RollbackNotice returns the event that a command shows the plan of a
// rollback with, in the preflight phase.
func RollbackNotice(plan *planner.Rollback) output.Notice {
	return output.Notice{Place: output.Place{Phase: output.PhasePreflight}, Text: plan.Text()}
}
