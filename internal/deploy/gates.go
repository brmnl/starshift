package deploy

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// Gates is what a server records of the pre-switch entries of its
// releases (docs/design/design.md, sections 3.3 and 7.3).
type Gates struct {
	// Files names every file of the directory of the gates, and
	// Unreadable those that cannot be read: every entry of such a gate
	// counts as one with an unknown outcome.
	Files      []string
	Unreadable []string
	// Read holds the gates that were read, by their files.
	Read map[string]state.Gate
}

// Gates reads the gates of the releases of a server. A directory that
// does not exist holds none. An *UnknownError states that the server did
// not answer; nothing was changed then.
func (s *Server) Gates(ctx context.Context, namespace state.Namespace) (Gates, error) {
	// A read that was sent is not cut off when the work of the invocation
	// ends: its own deadline bounds it.
	ctx = context.WithoutCancel(ctx)
	found := Gates{Read: map[string]state.Gate{}}
	unread := func(err error) (Gates, error) {
		return Gates{}, &UnknownError{Server: s.Name, Step: stepObserve, Cause: err}
	}
	names, err := s.Reader.ReadDir(ctx, namespace.HooksDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return unread(err)
	}
	slices.Sort(names)
	for _, name := range names {
		file := namespace.HooksDir() + "/" + name
		gate, readable, err := s.gate(ctx, file)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return unread(err)
		case readable:
			found.Read[file] = gate
		case state.ValidRelease(strings.TrimSuffix(name, ".json")):
			// A file with another name is the gate of no release.
			found.Unreadable = append(found.Unreadable, file)
		}
		found.Files = append(found.Files, file)
	}
	return found, nil
}

// gate reads the gate in a file. It reports false for a file that holds
// none that can be read: one that is too large, is no regular file,
// cannot be parsed or is the gate of another release.
func (s *Server) gate(ctx context.Context, file string) (state.Gate, bool, error) {
	data, err := s.Reader.ReadFile(ctx, file)
	var large *script.TooLargeError
	var refused *script.RefusedError
	switch {
	case errors.As(err, &large), errors.As(err, &refused) && refused.Reason == script.RefusedFile:
		return state.Gate{}, false, nil
	case err != nil:
		return state.Gate{}, false, err
	}
	gate, err := state.DecodeGate(file, data)
	// A gate of another subject than its file names says nothing about
	// the entries of the release.
	release := strings.TrimSuffix(path.Base(file), ".json")
	return gate, err == nil && gate.Subject == release, nil
}
