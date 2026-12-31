package deploy

import (
	"context"
	"errors"
	"io/fs"
	"slices"

	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// What reaches a server for a run in the product: the fixed scripts read
// and change the state directory, and the guard of a lock is the lock and
// changes the state directory after its own check. A run of a task, which
// holds no lock when it stops its container, keeps the log tail through
// the one script that writes without that check.
var (
	_ Reader    = script.Reader{}
	_ Directory = script.Directory{}
	_ Directory = (*lock.Guard)(nil)
	_ Lock      = (*lock.Guard)(nil)
	_ TailStore = script.Tails{}
)

// Records is what the release records of a project and environment state
// on one server, as far as a run needs it: the newest record, whatever
// its status, and the current release
// (docs/spec/04-deployment-and-releases.md, REL-003 and REL-006). The
// order of the records is the order of their sequence numbers, never that
// of identifiers or times (REL-005).
type Records struct {
	// Missing states that the directory of the release records does not
	// exist: nothing was deployed for the project and environment on the
	// server yet.
	Missing bool
	// Highest is the highest sequence number that the name of a record
	// states, or 0 without a record. The number of a record that cannot
	// be read counts.
	Highest uint64
	// Newest is the record with the highest sequence number, whatever its
	// status, or nil when there is none or when it cannot be read.
	Newest *state.Release
	// Newer holds the records that are newer than the current release and
	// can be read, the newest first. Each is pending or failed.
	Newer []state.Release
	// Current is the newest record with the status succeeded: the record
	// of the current release of the server. It is nil when no release has
	// succeeded there.
	Current *state.Release
	// CurrentUnknown states that a record that is newer than Current
	// cannot be read. The current release of the server is then not
	// known: an older release is never taken in its place (REL-006).
	CurrentUnknown bool
	// Unreadable are the files of the records that were read and cannot
	// be parsed, the newest first. Such a record is not counted.
	Unreadable []string
}

// CurrentRelease returns the identifier of the current release of the
// server. It reports false when no release is current or when the current
// release is not known.
func (r Records) CurrentRelease() (string, bool) {
	if r.Current == nil || r.CurrentUnknown {
		return "", false
	}
	return r.Current.Release, true
}

// recordFile is one file of the directory of the release records whose
// name is that of a record.
type recordFile struct {
	seq     uint64
	release string
	file    string
}

// recordFiles returns the files of the release records that a listing of
// their directory names, the newest first. A name that is not that of a
// record is left out.
func recordFiles(namespace state.Namespace, names []string) []recordFile {
	files := make([]recordFile, 0, len(names))
	for _, name := range names {
		seq, release, ok := state.ParseReleaseFile(name)
		if !ok {
			continue
		}
		files = append(files, recordFile{seq: seq, release: release, file: namespace.ReleasesDir() + "/" + name})
	}
	slices.SortFunc(files, func(a, b recordFile) int {
		switch {
		case a.seq != b.seq && a.seq > b.seq:
			return -1
		case a.seq != b.seq:
			return 1
		case a.file > b.file:
			return -1
		case a.file < b.file:
			return 1
		}
		return 0
	})
	return files
}

// errNotCounted is the error of a release record that cannot be parsed,
// or whose name does not state its sequence number and its release. Such
// a record is not counted (design, section 3.4).
var errNotCounted = errors.New("the release record cannot be parsed")

// errGone is the error of a release record that a listing named and that
// does not exist any more.
var errGone = errors.New("the release record does not exist any more")

// readRecord reads one release record. It returns errNotCounted for a
// record that cannot be parsed, errGone for one that does not exist, a
// *state.UnsupportedFormatError for a record of a later format, and every
// other error for a read that did not return the file.
func (s *Server) readRecord(ctx context.Context, f recordFile) (state.Release, error) {
	data, err := s.Reader.ReadFile(ctx, f.file)
	var large *script.TooLargeError
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		return state.Release{}, errGone
	case errors.As(err, &large):
		// A record above the size that is read was written by nothing of
		// this version.
		return state.Release{}, errNotCounted
	default:
		return state.Release{}, err
	}
	record, err := state.DecodeRelease(f.file, data)
	var unsupported *state.UnsupportedFormatError
	switch {
	case errors.As(err, &unsupported):
		return state.Release{}, err
	case err != nil, record.Seq != f.seq, record.Release != f.release:
		return state.Release{}, errNotCounted
	}
	return record, nil
}

// Records reads the release records of a project and environment on the
// server, from the newest down to the record of the current release. It
// changes nothing.
//
// The error is a *state.UnsupportedFormatError for a record of a later
// format than this version supports, which refuses every changing command
// (design, section 3.3), and an *UnknownError when the state directory
// could not be read.
func (s *Server) Records(ctx context.Context, namespace state.Namespace) (Records, error) {
	if s.Reader == nil {
		return Records{}, &InputError{Field: "server", Problem: "the reader is missing"}
	}
	// A read that was sent is not cut off when the work of the invocation
	// ends: its own deadline bounds it.
	ctx = context.WithoutCancel(ctx)
	names, err := s.Reader.ReadDir(ctx, namespace.ReleasesDir())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Records{Missing: true}, nil
	case err != nil:
		return Records{}, &UnknownError{Server: s.Name, Step: stepObserve, Cause: err}
	}
	var records Records
	files := recordFiles(namespace, names)
	if len(files) > 0 {
		records.Highest = files[0].seq
	}
	first := true
	for _, f := range files {
		record, err := s.readRecord(ctx, f)
		var unsupported *state.UnsupportedFormatError
		switch {
		case errors.Is(err, errGone):
			continue
		case errors.Is(err, errNotCounted):
			first = false
			records.Unreadable = append(records.Unreadable, f.file)
			records.CurrentUnknown = true
			continue
		case errors.As(err, &unsupported):
			return Records{}, err
		case err != nil:
			return Records{}, &UnknownError{Server: s.Name, Step: stepObserve, Cause: err}
		}
		if first {
			records.Newest = &record
		}
		first = false
		if record.Status == state.StatusSucceeded {
			records.Current = &record
			return records, nil
		}
		records.Newer = append(records.Newer, record)
	}
	// No release has succeeded on the server. Whether one is current is
	// not known while a record cannot be read.
	return records, nil
}
