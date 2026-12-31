package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The reasons for which a file of the directory of the release records is
// not counted (docs/design/design.md, section 3.4).
const (
	// UncountedName: the name of the file is not that of a release record,
	// so it states no sequence number and no release.
	UncountedName = "name"
	// UncountedUnparsable: the file cannot be parsed, or it holds a value
	// outside its format.
	UncountedUnparsable = "unparsable"
	// UncountedMismatch: the record states another sequence number or
	// another release than the name of its file.
	UncountedMismatch = "mismatch"
	// UncountedTooLarge: the file has more bytes than are read of a file
	// of the state directory. Nothing of this version wrote it.
	UncountedTooLarge = "too_large"
	// UncountedNoFile: the entry is no regular file.
	UncountedNoFile = "no_file"
	// UncountedFormat: the record has a later format than this version
	// supports.
	UncountedFormat = "format"
)

// Uncounted is one file of the directory of the release records that is
// not counted as a record.
type Uncounted struct {
	// File is the path of the file, relative to the state directory.
	File string
	// Seq and Release are the sequence number and the release that the
	// name of the file states. Both are zero for the reason UncountedName.
	Seq     uint64
	Release string
	// Reason is one of the reasons UncountedName to UncountedFormat.
	Reason string
	// Detail states what is wrong with the file, in words that are safe
	// to show: it quotes no content of the file.
	Detail string
	// Format is the format that the file states, for the reason
	// UncountedFormat, and zero otherwise.
	Format int
}

// History is every release record of a project and environment on one
// server, for a command that lists them
// (docs/spec/04-deployment-and-releases.md, REL-041). Records stops at the
// record of the current release; History reads every record.
type History struct {
	// Missing states that the directory of the release records does not
	// exist: nothing was deployed for the project and environment on the
	// server yet.
	Missing bool
	// Records holds the records that can be read, the newest first. The
	// order is that of the sequence numbers (REL-005).
	Records []state.Release
	// Uncounted holds the files that are not counted, in the order of the
	// records, the newest first, and after them the files whose names are
	// not those of records, in the order of their names.
	Uncounted []Uncounted
}

// UncountedSeqs returns the sequence numbers of the files that are not
// counted and whose names state one, the newest first. They are what
// state.DeriveServer needs besides the records.
func (h History) UncountedSeqs() []uint64 {
	seqs := make([]uint64, 0, len(h.Uncounted))
	for _, file := range h.Uncounted {
		if file.Reason != UncountedName {
			seqs = append(seqs, file.Seq)
		}
	}
	return seqs
}

// History reads every release record of a project and environment on the
// server. It needs the reader of the server and nothing else, takes no
// lock and changes nothing.
//
// A file that cannot be parsed is never repaired and never left out
// silently (design, section 3.4): it is returned among the files that are
// not counted, with the reason. This holds as well for a record of a
// later format, which a command that only reads shows as what it cannot
// interpret (docs/spec/17-distribution-and-compatibility.md, DST-027), and
// for a file that has more bytes than are read of a file of the state
// directory. A record that was deleted between the listing and its read
// is left out: retention removed it.
//
// The error is that of the reader for a listing or a read that did not
// return the directory or the file: the state directory could not be
// read, and nothing is known about the records of the server.
func (s *Server) History(ctx context.Context, namespace state.Namespace) (History, error) {
	if s.Reader == nil {
		return History{}, &InputError{Field: "server", Problem: "the reader is missing"}
	}
	directory := namespace.ReleasesDir()
	names, err := s.Reader.ReadDir(ctx, directory)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return History{Missing: true}, nil
	case err != nil:
		return History{}, fmt.Errorf("list the release records of %s: %w", s.Name, err)
	}
	var history History
	for _, f := range recordFiles(namespace, names) {
		record, uncounted, err := s.readCounted(ctx, f)
		switch {
		case errors.Is(err, errGone):
		case err != nil:
			return History{}, fmt.Errorf("read the release record %s of %s: %w", f.file, s.Name, err)
		case uncounted != nil:
			history.Uncounted = append(history.Uncounted, *uncounted)
		default:
			history.Records = append(history.Records, record)
		}
	}
	// The names come from the listing in the ascending order of their
	// bytes; the order is made sure of here.
	names = slices.Clone(names)
	slices.Sort(names)
	for _, name := range names {
		if _, _, ok := state.ParseReleaseFile(name); !ok {
			history.Uncounted = append(history.Uncounted, Uncounted{
				File:   directory + "/" + name,
				Reason: UncountedName,
				Detail: "the name is not that of a release record",
			})
		}
	}
	return history, nil
}

// readCounted reads one release record for History. It returns the
// record, or the reason for which the file is not counted. The error is
// errGone for a record that does not exist any more, and every other
// error for a read that did not return the file.
func (s *Server) readCounted(ctx context.Context, f recordFile) (state.Release, *Uncounted, error) {
	uncounted := func(reason, detail string) (state.Release, *Uncounted, error) {
		return state.Release{}, &Uncounted{File: f.file, Seq: f.seq, Release: f.release, Reason: reason, Detail: detail}, nil
	}
	data, err := s.Reader.ReadFile(ctx, f.file)
	var large *script.TooLargeError
	var refused *script.RefusedError
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		return state.Release{}, nil, errGone
	case errors.As(err, &large):
		return uncounted(UncountedTooLarge, fmt.Sprintf("the file has more than the %d bytes that are read of a file of the state directory", large.Limit))
	case errors.As(err, &refused) && refused.Reason == script.RefusedFile:
		return uncounted(UncountedNoFile, "the entry is a symbolic link or no regular file")
	default:
		return state.Release{}, nil, err
	}
	record, err := state.DecodeRelease(f.file, data)
	var unsupported *state.UnsupportedFormatError
	var unreadable *state.UnreadableError
	switch {
	case errors.As(err, &unsupported):
		_, entry, _ := uncounted(UncountedFormat, fmt.Sprintf("the record has the format %d; this version of starshift supports the format %d", unsupported.Found, state.Format))
		entry.Format = unsupported.Found
		return state.Release{}, entry, nil
	case errors.As(err, &unreadable):
		return uncounted(UncountedUnparsable, unreadable.Reason)
	case err != nil:
		return uncounted(UncountedUnparsable, "the record cannot be parsed")
	case record.Seq != f.seq || record.Release != f.release:
		return uncounted(UncountedMismatch, "the record states another sequence number or another release than the name of its file")
	}
	return record, nil, nil
}

// Failure is the error of a failed release record, as a command that
// lists the records shows it: the phase, the service where applicable,
// the exit class and the code of the error, and its message. The values
// come from a server and are data.
type Failure struct {
	Phase string
	// Service is empty for an error that belongs to no service.
	Service string
	Class   int
	// ErrorCode is the code of the error, as the record states it. It is
	// empty for an error without a code.
	ErrorCode string
	Message   string
}

// FailureOf returns the error that a release record holds. It reports
// false for a record without one, and for an error that is not in the
// form in which a run writes it.
func FailureOf(record state.Release) (Failure, bool) {
	if len(record.Error) == 0 {
		return Failure{}, false
	}
	var recorded *recordError
	if err := json.Unmarshal(record.Error, &recorded); err != nil || recorded == nil {
		return Failure{}, false
	}
	failure := Failure{Phase: recorded.Phase, Class: recorded.Class, Message: recorded.Message}
	if recorded.Service != nil {
		failure.Service = *recorded.Service
	}
	if recorded.ErrorCode != nil {
		failure.ErrorCode = *recorded.ErrorCode
	}
	return failure, true
}
