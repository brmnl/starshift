package deploy

import (
	"context"
	"errors"
	"slices"

	"github.com/brmnl/starshift/internal/state"
)

// Past reads every release record of a project and environment on the
// server, for a rollback: it returns the records as History lists them,
// and what they state for a run, as Records states it. A rollback
// restores from a record that can lie below the record of the current
// release (docs/spec/04-deployment-and-releases.md, REL-038), where
// Records does not read. Each record is read once. It changes nothing.
//
// The errors are those of Records: a *state.UnsupportedFormatError for a
// record of a later format that is not older than the record of the
// current release, which refuses every changing command, and an
// *UnknownError when the state directory could not be read. A record of
// a later format below the record of the current release is among the
// files that are not counted.
func (s *Server) Past(ctx context.Context, namespace state.Namespace) (History, Records, error) {
	// A read that was sent is not cut off when the work of the invocation
	// ends: its own deadline bounds it.
	history, err := s.History(context.WithoutCancel(ctx), namespace)
	var invalid *InputError
	switch {
	case errors.As(err, &invalid):
		return History{}, Records{}, err
	case err != nil:
		return History{}, Records{}, &UnknownError{Server: s.Name, Step: stepObserve, Cause: err}
	}
	records, err := history.records(s.Name)
	if err != nil {
		return History{}, Records{}, err
	}
	return history, records, nil
}

// records returns what the records of a history state for a run, as
// Server.Records reads it: the records from the newest down to the
// record of the current release.
func (h History) records(server string) (Records, error) {
	records := Records{Missing: h.Missing}
	// The files whose names are those of records, the newest first. The
	// number of a file that is not counted counts.
	type file struct {
		seq       uint64
		name      string
		record    *state.Release
		uncounted *Uncounted
	}
	var files []file
	for i := range h.Records {
		record := &h.Records[i]
		files = append(files, file{seq: record.Seq, name: record.Release, record: record})
	}
	for i := range h.Uncounted {
		uncounted := &h.Uncounted[i]
		if uncounted.Reason != UncountedName {
			files = append(files, file{seq: uncounted.Seq, name: uncounted.Release, uncounted: uncounted})
		}
	}
	slices.SortStableFunc(files, func(a, b file) int {
		switch {
		case a.seq > b.seq:
			return -1
		case a.seq < b.seq:
			return 1
		case a.name > b.name:
			return -1
		case a.name < b.name:
			return 1
		}
		return 0
	})
	if len(files) > 0 {
		records.Highest = files[0].seq
	}
	for at, f := range files {
		switch {
		case f.uncounted != nil && f.uncounted.Reason == UncountedFormat:
			return Records{}, &state.UnsupportedFormatError{File: f.uncounted.File, Kind: state.KindRelease, Found: f.uncounted.Format}
		case f.uncounted != nil && f.uncounted.Reason == UncountedNoFile:
			// A run does not continue past an entry that is no file.
			return Records{}, &UnknownError{Server: server, Step: stepObserve, Cause: errors.New(f.uncounted.File + ": " + f.uncounted.Detail)}
		case f.uncounted != nil:
			records.Unreadable = append(records.Unreadable, f.uncounted.File)
			records.CurrentUnknown = true
			continue
		}
		record := *f.record
		if at == 0 {
			records.Newest = &record
		}
		if record.Status == state.StatusSucceeded {
			records.Current = &record
			return records, nil
		}
		records.Newer = append(records.Newer, record)
	}
	return records, nil
}
