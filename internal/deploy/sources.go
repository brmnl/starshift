package deploy

import (
	"context"
	"fmt"
	"slices"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
)

// Paths looks paths of a server up: whether each exists, and its form
// without symbolic links. script.ReadPaths is one.
type Paths func(ctx context.Context, paths []string) (map[string]script.Path, error)

// places holds what a server states about the sources of bind mounts, by
// their paths.
type places map[string]script.Path

// of returns a mount with its source resolved, where the server resolved
// it.
func (p places) of(mount engine.Mount) engine.Mount {
	if place := p[mount.Source]; mount.Type == engine.MountBind && place.State == script.PathFound {
		mount.Source = place.Resolved
	}
	return mount
}

// placesOf looks the sources of the bind mounts among the given mounts
// up. Without a lookup of the server nothing is known about them.
func (r *run) placesOf(ctx context.Context, mounts []engine.Mount) (places, error) {
	var sources []string
	for _, mount := range mounts {
		if mount.Type == engine.MountBind && mount.Source != "" && !slices.Contains(sources, mount.Source) {
			sources = append(sources, mount.Source)
		}
	}
	if len(sources) == 0 || r.server.Paths == nil {
		return nil, nil
	}
	read, err := r.server.Paths(ctx, sources)
	if err != nil {
		return nil, r.unknown(stepObserve, err)
	}
	return read, nil
}

// Unseen is the source of a bind mount of a service or a task that could
// not be checked completely: the account on the server cannot see whether
// it exists, or where it leads.
type Unseen struct {
	Source string
	// Compared states that the mount is writable and not shared: the check
	// of exclusive use compared the source as it is written (DAT-028).
	// Without it only its existence was to be checked.
	Compared bool
}

// Uncompared is the source of a bind mount of another container that the
// server did not resolve: the check of exclusive use compared it as it is
// written, so a use of the same storage may have been missed (DAT-028).
type Uncompared struct {
	Container string
	Source    string
}

// sourcesOf checks that the source of every bind mount exists on the
// server (DAT-024, DAT-027). Nothing creates a missing one. It returns the
// sources of which the account on the server cannot see whether they
// exist or where they lead: the engine refuses a container whose source is
// missing (F-2000), and a data directory that is closed to the account is
// no error.
func (r *run) sourcesOf(ctx context.Context, mounts []Mount) (unseen []Unseen, err error) {
	plain := make([]engine.Mount, 0, len(mounts))
	for _, mount := range mounts {
		plain = append(plain, mount.Mount)
	}
	found, err := r.placesOf(ctx, plain)
	if err != nil {
		return nil, err
	}
	note := func(source string, compared bool) {
		if at := slices.IndexFunc(unseen, func(u Unseen) bool { return u.Source == source }); at >= 0 {
			unseen[at].Compared = unseen[at].Compared || compared
			return
		}
		unseen = append(unseen, Unseen{Source: source, Compared: compared})
	}
	for _, mount := range mounts {
		if mount.Type != engine.MountBind {
			continue
		}
		compared := !mount.ReadOnly && !mount.Shared
		switch found[mount.Source].State {
		case script.PathMissing:
			return nil, &failure{
				kind: failedSource,
				text: fmt.Sprintf("the path %q, which %s mounts at %q, does not exist on %s, and nothing creates it", mount.Source, r.target.Name, mount.Target, r.server.Name),
				note: "no container was created",
			}
		case script.PathHidden:
			note(mount.Source, compared)
		case script.PathLink:
			// The source exists. Where it leads matters only for the
			// check of exclusive use.
			if compared {
				note(mount.Source, compared)
			}
		case script.PathFound:
		}
	}
	return unseen, nil
}

// sourceMissing returns the error of a bind mount whose source does not
// exist.
func (r *run) sourceMissing(f *failure, class exit.Class, observed string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    class,
		Code:     exit.MountSourceMissing,
		Message:  "a path that " + r.target.Name + " mounts does not exist on " + r.server.Name,
		Scope:    r.scope(),
		Cause:    f.text,
		Observed: observed,
		Next:     []exit.Action{{Action: "create the directory or file on the server with the owner and the mode that the container needs, or correct the configuration, then run the command again"}},
	}
}

// conflict is a container that has storage mounted for writing that
// another container is to write to.
type conflict struct {
	container string
	used      engine.Mount
	mount     engine.Mount
}

// words names both sources and the container.
func (c conflict) words(what string) string {
	which := "which"
	if c.used.Source != c.mount.Source {
		which = fmt.Sprintf("which overlaps %q, which", c.mount.Source)
	}
	return fmt.Sprintf("the container %q has %q mounted for writing, %s the %s mounts at %q without sharing it", c.container, c.used.Source, which, what, c.mount.Target)
}

// conflictOf returns the first of the listed containers that runs, is
// paused or restarts and has storage mounted for writing that is the same
// as, or overlaps, one of the guarded mounts, or nil (DAT-028). The
// containers in keep do not count. The sources of bind mounts are
// compared after the server resolved their symbolic links; one that the
// server did not resolve is compared as it is written. Without a conflict
// it returns those of the other containers that were compared so; the
// sources of the guarded mounts are those of sourcesOf.
func (r *run) conflictOf(ctx context.Context, guarded []engine.Mount, listed []engine.ContainerSummary, keep []string) (*conflict, []Uncompared, error) {
	var others []conflict
	for _, c := range listed {
		if slices.Contains(keep, c.ID) || (!runs(c.State) && c.State != engine.StatePaused) {
			continue
		}
		for _, used := range c.Mounts {
			if !used.ReadOnly {
				others = append(others, conflict{container: c.Name, used: used})
			}
		}
	}
	bind := func(m engine.Mount) bool { return m.Type == engine.MountBind }
	var found places
	if slices.ContainsFunc(guarded, bind) && slices.ContainsFunc(others, func(c conflict) bool { return bind(c.used) }) {
		all := slices.Clone(guarded)
		for _, other := range others {
			all = append(all, other.used)
		}
		var err error
		if found, err = r.placesOf(ctx, all); err != nil {
			return nil, nil, err
		}
	}
	for _, other := range others {
		for _, mount := range guarded {
			if sameStorage(found.of(mount), found.of(other.used)) {
				other.mount = mount
				return &other, nil, nil
			}
		}
	}
	var uncompared []Uncompared
	for _, other := range others {
		state := found[other.used.Source].State
		if !bind(other.used) || (state != script.PathLink && state != script.PathHidden) {
			continue
		}
		if u := (Uncompared{Container: other.container, Source: other.used.Source}); !slices.Contains(uncompared, u) {
			uncompared = append(uncompared, u)
		}
	}
	return nil, uncompared, nil
}
