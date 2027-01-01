package deploy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
)

// The limits of the retention that no key of the configuration changes.
const (
	// keptFailed is the number of failed release records that are kept
	// for diagnosis (docs/spec/04-deployment-and-releases.md, REL-008).
	keptFailed = 5
	// keptTails is the number of kept log tails of a project and
	// environment (design, section 3.3).
	keptTails = 20
)

// Retention holds the limits of the retention that the configuration
// sets.
type Retention struct {
	// Releases is the number of previous succeeded releases that are kept
	// for rollback, the key deploy.keep_releases (REL-009).
	Releases int
}

// Retained is what the retention of a server deleted.
type Retained struct {
	// Records are the files of the release records that were deleted, and
	// Tails the files of the kept log tails, as paths relative to the
	// state directory, in the order of their deletion.
	Records []string
	Tails   []string
	// Images are the image references that the deleted records name and
	// that no record which is kept for the project and environment names,
	// in ascending order. This package removes no image.
	Images []string
}

// expired returns the release records that retention deletes, the oldest
// first, so that those of docs/spec/04-deployment-and-releases.md,
// REL-008, remain:
//
//   - the newest succeeded record of the current release;
//   - the newest succeeded record of each of the keep releases that were
//     current most recently before it, where a release counts once,
//     however often it was deployed;
//   - for each of these releases whose newest succeeded record is limited
//     to services, also its newest succeeded record with the scope all;
//   - the 5 newest failed records;
//   - every pending record;
//   - every record of a release that named holds: a release that the
//     label of a container names, or that is recorded for a service.
//
// records holds the records that can be read, in any order. A record that
// cannot be read is never given and so never deleted.
func expired(records []state.Release, named map[string]bool, keep int) []state.Release {
	ordered := slices.Clone(records)
	slices.SortFunc(ordered, func(a, b state.Release) int {
		switch {
		case a.Seq > b.Seq:
			return -1
		case a.Seq < b.Seq:
			return 1
		}
		return strings.Compare(b.Release, a.Release)
	})
	// The releases in the order in which they were current most recently,
	// each with its newest succeeded record and its newest succeeded
	// record of the scope all.
	type kept struct {
		newest, whole int
	}
	var releases []string
	succeeded := map[string]*kept{}
	for i, record := range ordered {
		if record.Status != state.StatusSucceeded {
			continue
		}
		k, seen := succeeded[record.Release]
		if !seen {
			k = &kept{newest: i, whole: -1}
			succeeded[record.Release] = k
			releases = append(releases, record.Release)
		}
		if k.whole < 0 && record.Scope.All {
			k.whole = i
		}
	}
	stays := make([]bool, len(ordered))
	for position, release := range releases {
		// The first release is the current one.
		if position > keep {
			break
		}
		k := succeeded[release]
		stays[k.newest] = true
		if k.whole >= 0 {
			stays[k.whole] = true
		}
	}
	failed := 0
	for i, record := range ordered {
		switch {
		case record.Status == state.StatusPending, named[record.Release]:
			stays[i] = true
		case record.Status == state.StatusFailed && failed < keptFailed:
			stays[i] = true
		}
		if record.Status == state.StatusFailed {
			failed++
		}
	}
	var gone []state.Release
	for i := len(ordered) - 1; i >= 0; i-- {
		if !stays[i] {
			gone = append(gone, ordered[i])
		}
	}
	return gone
}

// surplusTails returns the names of the kept log tails that retention
// deletes, the oldest first. Of the tails of one container only the
// newest counts and stays: a leftover whose removal is never confirmed
// gets a tail from every run that tries to clear it, and these tails
// must not push out those of other containers. Of what remains, every
// tail beyond the limit goes, the newest ones stay. A name that is not
// that of a kept log tail is never returned.
func surplusTails(names []string, limit int) []string {
	type tail struct {
		at        int64
		name      string
		container string
	}
	var tails []tail
	for _, name := range names {
		if at, service, container, ok := state.ParseLogFile(name); ok {
			tails = append(tails, tail{at: at.Unix(), name: name, container: service + "/" + container})
		}
	}
	slices.SortFunc(tails, func(a, b tail) int {
		switch {
		case a.at < b.at:
			return -1
		case a.at > b.at:
			return 1
		}
		return strings.Compare(a.name, b.name)
	})
	// From the newest to the oldest, a tail stays while its container has
	// none yet and the limit is not reached.
	seen := map[string]bool{}
	var surplus []string
	for i := len(tails) - 1; i >= 0; i-- {
		t := tails[i]
		if seen[t.container] || len(seen) >= limit {
			surplus = append(surplus, t.name)
			continue
		}
		seen[t.container] = true
	}
	slices.Reverse(surplus)
	return surplus
}

// unnamed returns the image references that the deleted records name and
// no kept record names, in ascending order.
func unnamed(deleted, kept []state.Release) []string {
	stays := map[string]bool{}
	for _, record := range kept {
		for _, service := range record.Services {
			stays[service.Image] = true
		}
	}
	var images []string
	for _, record := range deleted {
		for _, service := range record.Services {
			if service.Image != "" && !stays[service.Image] {
				stays[service.Image] = true
				images = append(images, service.Image)
			}
		}
	}
	slices.Sort(images)
	return images
}

// Retain deletes, in the finalise phase of a deployment or rollback, what
// lies beyond the retention limits of a project and environment on a
// server whose record was closed as succeeded: release records
// (docs/spec/04-deployment-and-releases.md, REL-008) and kept log tails
// (design, section 3.3). It deletes no record that is pending, that
// cannot be read, or whose release a container or the record of a service
// names (design, section 3.3, release record, item 4), and it changes no
// container.
//
// A failure does not undo the deployment: it is a later step
// (REL-031). The error is an *exit.StructuredError of the class 6 that
// names the step; what was deleted before is in the returned value.
func (s *Server) Retain(ctx context.Context, namespace state.Namespace, limits Retention) (Retained, error) {
	var done Retained
	if err := s.complete(); err != nil {
		return done, err
	}
	// A retention that has begun on a server is completed there whatever
	// becomes of ctx. A command that stops begins none.
	ctx = context.WithoutCancel(ctx)
	if !state.ValidName(namespace.Project()) || !state.ValidName(namespace.Environment()) {
		return done, &InputError{Field: "namespace", Problem: "the project or the environment has no valid name"}
	}
	if limits.Releases < 1 {
		return done, &InputError{Field: "retention", Problem: "the number of kept releases is below 1"}
	}
	failed := func(step string, err error) error {
		return &exit.StructuredError{
			Class:   exit.LiveWithFailures,
			Code:    exit.RetentionFailed,
			Message: "the retention on " + s.Name + " could not be completed",
			Scope:   exit.Scope{Server: s.Name, Operation: s.Operation, Phase: "finalise"},
			Cause:   step + ": " + err.Error(),
			Observed: fmt.Sprintf("the release is live on the server; %d release records and %d kept log tails were deleted before",
				len(done.Records), len(done.Tails)),
			Next: []exit.Action{
				{Action: "delete what is no longer needed", Command: "starshift prune"},
				{Action: "or deploy again: the next deployment that succeeds repeats the retention"},
			},
		}
	}

	records, err := s.readable(ctx, namespace)
	if err != nil {
		return done, failed("read the release records", err)
	}
	// Without a record to delete, nothing more is read.
	if len(expired(records, nil, limits.Releases)) > 0 {
		named, err := s.named(ctx, namespace)
		if err != nil {
			return done, failed("find the releases that containers and records of services name", err)
		}
		gone := expired(records, named, limits.Releases)
		for _, record := range gone {
			file, err := namespace.ReleaseFile(record.Seq, record.Release)
			if err != nil {
				return done, failed("name a release record", err)
			}
			if err := s.Directory.RemoveFile(ctx, file); err != nil {
				return done, failed("delete the release record "+file, err)
			}
			done.Records = append(done.Records, file)
		}
		stays := slices.DeleteFunc(slices.Clone(records), func(record state.Release) bool {
			return slices.ContainsFunc(gone, func(other state.Release) bool { return other.Seq == record.Seq && other.Release == record.Release })
		})
		done.Images = unnamed(gone, stays)
		if err := s.forget(ctx, namespace); err != nil {
			return done, failed("delete the records of the pre-switch entries of releases that have no record", err)
		}
	}

	names, err := s.Reader.ReadDir(ctx, namespace.LogsDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return done, failed("list the kept log tails", err)
	}
	for _, name := range surplusTails(names, keptTails) {
		file := namespace.LogsDir() + "/" + name
		if err := s.Directory.RemoveFile(ctx, file); err != nil {
			return done, failed("delete the kept log tail "+file, err)
		}
		done.Tails = append(done.Tails, file)
	}
	return done, nil
}

// forget deletes the gate of every release of which the server holds no
// release record any more, also of one whose records an earlier run
// deleted. A gate that cannot be read, and one with an entry that was
// started and has no end, stays: only the answer of the operator settles
// it (docs/design/design.md, section 7.3, rule 6).
func (s *Server) forget(ctx context.Context, namespace state.Namespace) error {
	gates, err := s.Reader.ReadDir(ctx, namespace.HooksDir())
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(gates) == 0) {
		return nil
	}
	if err != nil {
		return err
	}
	// A file counts by its name, also where its content cannot be read.
	names, err := s.Reader.ReadDir(ctx, namespace.ReleasesDir())
	if err != nil {
		return err
	}
	kept := map[string]bool{}
	for _, file := range recordFiles(namespace, names) {
		if gate, err := namespace.ReleaseGateFile(file.release); err == nil {
			kept[gate] = true
		}
	}
	for _, name := range gates {
		file := namespace.HooksDir() + "/" + name
		if kept[file] {
			continue
		}
		gate, readable, err := s.gate(ctx, file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !readable || slices.ContainsFunc(gate.Entries, func(entry state.GateEntry) bool { return entry.State == state.EntryStarted }) {
			continue
		}
		if err := s.Directory.RemoveFile(ctx, file); err != nil {
			return err
		}
	}
	return nil
}

// readable returns every release record of the project and environment
// that can be read. A record that cannot be parsed, a record of a later
// format and a record that is gone are left out, so that retention never
// deletes one.
func (s *Server) readable(ctx context.Context, namespace state.Namespace) ([]state.Release, error) {
	names, err := s.Reader.ReadDir(ctx, namespace.ReleasesDir())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	}
	var records []state.Release
	for _, f := range recordFiles(namespace, names) {
		record, err := s.readRecord(ctx, f)
		var unsupported *state.UnsupportedFormatError
		switch {
		case errors.Is(err, errNotCounted), errors.Is(err, errGone), errors.As(err, &unsupported):
			continue
		case err != nil:
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

// named returns the releases whose records retention keeps whatever their
// age: each release that the label of a container of the project and
// environment names, and each release that the record of a service
// states. The record of a service that has a container states the release
// of the last run that changed it; to keep that record as well deletes
// nothing that must stay.
func (s *Server) named(ctx context.Context, namespace state.Namespace) (map[string]bool, error) {
	named := map[string]bool{}
	requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
	containers, err := s.Engine.ContainerList(requestCtx, map[string]string{
		LabelProject:     namespace.Project(),
		LabelEnvironment: namespace.Environment(),
	})
	cancel()
	if err != nil {
		return nil, err
	}
	for _, c := range containers {
		if release := c.Labels[LabelRelease]; release != "" {
			named[release] = true
		}
	}
	names, err := s.Reader.ReadDir(ctx, namespace.ServicesDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, name := range names {
		// A record has the name of its service. Another file is none.
		service, isRecord := strings.CutSuffix(name, ".json")
		if !isRecord || !state.ValidName(service) {
			continue
		}
		file := namespace.ServicesDir() + "/" + name
		data, err := s.Reader.ReadFile(ctx, file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// A record of a service that cannot be parsed could name any
		// release, so nothing is deleted beside it.
		record, err := state.DecodeService(file, data)
		if err != nil {
			return nil, err
		}
		named[record.Release] = true
	}
	return named, nil
}
