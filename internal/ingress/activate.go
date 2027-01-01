package ingress

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// kept is the number of generations before the live one that are kept
// (ING-014).
const kept = 5

// Site reads the site record of a project and environment in a
// generation. found is false where the generation holds none. A record
// or a site file that cannot be read, also when the two do not agree, is
// an error that wraps ErrUnreadable (ING-019).
func (s *Server) Site(ctx context.Context, generation state.Generation, namespace state.Namespace) (site Site, found bool, err error) {
	record, hasRecord, err := s.read(ctx, generation.SiteRecordFile(namespace))
	if err != nil {
		return Site{}, false, err
	}
	text, hasText, err := s.read(ctx, generation.SiteFile(namespace))
	if err != nil {
		return Site{}, false, err
	}
	switch {
	case !hasRecord && !hasText:
		return Site{}, false, nil
	case !hasRecord || !hasText:
		return Site{}, false, unreadable(generation.SiteRecordFile(namespace), "the site file and its record do not both exist")
	}
	site, err = DecodeSite(generation.SiteRecordFile(namespace), record, text)
	if err != nil {
		return Site{}, false, err
	}
	if site.Project != namespace.Project() || site.Environment != namespace.Environment() {
		return Site{}, false, unreadable(generation.SiteRecordFile(namespace), "names another project and environment than its file name")
	}
	return site, true, nil
}

// Live reads the number of the live generation from live.caddy. found is
// false where the server has no live generation: no ingress was
// installed, and no project has a site on it. A live.caddy whose first
// line names no generation is unreadable (docs/design/ingress.md, section
// 10). It changes nothing and needs no lock.
func (s *Server) Live(ctx context.Context) (generation state.Generation, found bool, err error) {
	text, found, err := s.read(ctx, state.LiveFile)
	if err != nil || !found {
		return 0, false, err
	}
	generation, ok := generationOf(text)
	if !ok {
		return 0, false, unreadable(state.LiveFile, "names no generation in its first line")
	}
	return generation, true, nil
}

// Pointer reads the pointer file of a service and returns the upstream
// alias that it holds. found is false where the file does not exist. A
// file that does not hold exactly one upstream alias and a line feed is
// the finding ing.pointer_unreadable (ING-019).
func (s *Server) Pointer(ctx context.Context, namespace state.Namespace, service string) (alias string, found bool, err error) {
	file := PointerFile(namespace, service)
	content, found, err := s.read(ctx, file)
	if err != nil || !found {
		return "", false, err
	}
	alias, ok := ParsePointer(content)
	if !ok {
		return "", true, s.PointerUnreadable(file, service, "does not hold exactly one upstream alias and a line feed")
	}
	return alias, true, nil
}

// PointerUnreadable returns the finding of a pointer file that is missing
// or damaged (ING-019).
func (s *Server) PointerUnreadable(file, service, problem string) *FindingError {
	e := s.finding(check.IngPointerUnreadable,
		"the pointer file "+file+" of the service "+service+" on "+s.Name+" "+problem,
		"a pointer file that holds the upstream alias of the current container of the service",
		"run `starshift recover` for the project and environment; after a confirmation it writes the file new")
	e.Finding.Service = service
	return e
}

// Activation is one change of the ingress configuration for one project
// and environment.
type Activation struct {
	// Namespace is the project and environment.
	Namespace state.Namespace
	// Change receives the site of the live generation, or an empty site
	// where the project and environment has none, and changes it to what
	// the next generation holds. A site without a service is dropped.
	Change func(site *Site)
	// Pointers holds, for each service whose entry gains its upstream in
	// the change, the upstream alias of its container: the pointer file
	// is written before the generation is loaded (step A3).
	Pointers map[string]string
}

// Activated is how an activation ended.
type Activated struct {
	// Changed states that a generation was loaded. It is false for a
	// change that would produce the configuration already in effect,
	// which is not made (ING-016).
	Changed bool
	// Generation is the live generation afterwards.
	Generation state.Generation
}

// Activate makes one change of the ingress configuration
// (docs/design/ingress.md, section 4.2; ING-016): it writes the next
// generation, lets Caddy check it, loads it as a whole and records the
// outcome. The caller holds the server-wide lock and has settled the
// ingress, which obs describes: it is running.
//
// A *RejectedError means that Caddy refused the generation: what is
// served is unchanged, and the generation is discarded. A *FindingError
// of ing.host_conflict means that another project and environment has a
// host name of the change (ING-025): nothing was written. An
// *UnknownError means that the outcome could not be settled while the
// lock was held; the next holder of the server-wide lock settles it.
func (s *Server) Activate(ctx context.Context, obs Observed, activation Activation) (Activated, error) {
	if obs.State != Running || obs.Container == nil || obs.Settings == nil {
		return Activated{Generation: obs.Live}, s.NotRunning(obs.Problem)
	}
	live, namespace := obs.Live, activation.Namespace
	result := Activated{Generation: live}

	// Step A2: the next generation is a copy of the live one in which
	// only the files of this project and environment are replaced.
	current, _, err := s.Site(ctx, live, namespace)
	switch {
	case errors.Is(err, ErrUnreadable):
		return result, err
	case err != nil:
		return result, s.unknown(stepWrite, false, err)
	}
	wanted := current.normal()
	wanted.Format, wanted.Project, wanted.Environment = state.Format, namespace.Project(), namespace.Environment()
	wanted.Network = NetworkName(namespace)
	activation.Change(&wanted)
	wanted = wanted.normal()
	if sameEntries(current, wanted) {
		return result, nil
	}
	wanted.Operation = s.Operation

	names, err := s.Reader.ReadDir(ctx, live.SitesDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return result, s.unknown(stepWrite, false, err)
	}
	own := namespace.Project() + "-" + namespace.Environment()
	others := map[string][]byte{}
	for _, name := range names {
		base, isRecord := strings.CutSuffix(name, ".json")
		if !isRecord {
			var isSite bool
			if base, isSite = strings.CutSuffix(name, ".caddy"); !isSite {
				continue
			}
		}
		if base == own {
			continue
		}
		content, found, err := s.read(ctx, live.SitesDir()+"/"+name)
		if err != nil {
			return result, s.unknown(stepWrite, false, err)
		}
		if found {
			others[name] = content
		}
	}
	// The record of another project and environment is read for its host
	// names only; one that cannot be read names none.
	hosts := map[string]string{}
	for name, content := range others {
		base, isRecord := strings.CutSuffix(name, ".json")
		if !isRecord {
			continue
		}
		if other, err := DecodeSite(name, content, others[base+".caddy"]); err == nil {
			for _, host := range other.Hosts() {
				hosts[host] = other.Project + " " + other.Environment
			}
		}
	}
	for _, host := range wanted.Hosts() {
		if owner, taken := hosts[host]; taken {
			return result, s.finding(check.IngHostConflict,
				fmt.Sprintf("the host name %s is a host name of %s on %s", host, owner, s.Name),
				"a host name that no other project and environment has on the server",
				"use another host name, or remove the route from the other project and environment and deploy it first")
		}
	}

	// Step A3: the pointer file of every service whose entry gains its
	// upstream, written durably before the generation names the service.
	changed := false
	for service, alias := range activation.Pointers {
		if !ValidAlias(alias) {
			return result, fmt.Errorf("ingress: %q is no upstream alias", alias)
		}
		if err := s.Directory.MakeDir(ctx, PointerDir(namespace)); err != nil {
			return result, s.unknown(stepWrite, changed, err)
		}
		changed = true
		if err := s.Directory.WriteFile(ctx, PointerFile(namespace, service), Pointer(alias)); err != nil {
			return result, s.unknown(stepWrite, true, err)
		}
	}

	// Step A5: the directory of the generation.
	n, err := s.next(ctx)
	if err != nil {
		return result, s.unknown(stepWrite, changed, err)
	}
	settingsText, err := obs.Settings.Encode()
	if err != nil {
		return result, err
	}
	settings := *obs.Settings
	settings.Operation = s.Operation
	files := map[string][]byte{n.MainFile(): []byte(mainFile(n, settings, s.ACME)), n.SettingsFile(): settingsText}
	for name, content := range others {
		files[n.SitesDir()+"/"+name] = content
	}
	if len(wanted.Services) > 0 {
		text := []byte(SiteFile(n, wanted, obs.Settings.HTTPSPort, obs.Settings.AccessLogs()))
		wanted.SHA256 = digestOf(text)
		record, err := wanted.Encode()
		if err != nil {
			return result, err
		}
		files[n.SiteFile(namespace)], files[n.SiteRecordFile(namespace)] = text, record
	}
	written := make([]string, 0, len(files))
	for file := range files {
		written = append(written, file)
	}
	slices.Sort(written)
	if err := s.Directory.MakeDir(ctx, n.SitesDir()); err != nil {
		return result, s.unknown(stepWrite, changed, err)
	}
	for _, file := range written {
		if err := s.Directory.WriteFile(ctx, file, files[file]); err != nil {
			return result, s.unknown(stepWrite, true, err)
		}
	}
	discard := func() error {
		for _, file := range written {
			if err := s.Directory.RemoveFile(ctx, file); err != nil {
				return s.unknown(stepWrite, true, err)
			}
		}
		return nil
	}

	// Step A6: Caddy converts the main file and reports its errors, with
	// no lasting effect (F-335).
	id := obs.Container.ID
	adapted, err := s.exec(ctx, id, requestTimeout, false, "caddy", "adapt", "--config", ConfigDir+"/"+strings.TrimPrefix(n.MainFile(), state.IngressDir+"/"), "--adapter", "caddyfile")
	switch {
	case lost(err):
		return result, s.unknown(stepActivate, true, err)
	case err != nil:
		if err := discard(); err != nil {
			return result, err
		}
		return result, fmt.Errorf("the check of the ingress configuration on %s could not be made: %w", s.Name, err)
	case adapted.code != 0:
		if err := discard(); err != nil {
			return result, err
		}
		return result, &RejectedError{Server: s.Name, Message: lastLine(adapted.stderr)}
	}

	// Step A7: the start time of the container, and the marker.
	requestCtx, cancel := s.deadline(ctx)
	before, err := s.Engine.ContainerInspect(requestCtx, id)
	cancel()
	switch {
	case lost(err):
		return result, s.unknown(stepActivate, true, err)
	case err != nil || before.State != engine.StateRunning:
		if err := discard(); err != nil {
			return result, err
		}
		return result, s.NotRunning("its container does not run")
	}
	if err := s.writeMarker(ctx, KindReload, n, &live, MarkerStarted); err != nil {
		return result, s.unknown(stepActivate, true, err)
	}

	// Step A8: the reload, whose exit status is awaited for at most 60s.
	if err := s.Lock.Check(ctx); err != nil {
		return result, s.unknown(stepActivate, true, err)
	}
	reloaded, err := s.exec(ctx, id, reloadTimeout, false, reload(n)...)

	// Step A9: the outcome.
	switch {
	case err == nil && reloaded.code == 0:
		// The instance runs the generation: the command returns after the
		// load completed (F-683, F-616). live.caddy is the durable point
		// at which an entry gains or loses its upstream.
		if err := s.Directory.WriteFile(ctx, state.LiveFile, files[n.MainFile()]); err != nil {
			return result, s.unknown(stepActivate, true, err)
		}
		requestCtx, cancel := s.deadline(ctx)
		after, err := s.Engine.ContainerInspect(requestCtx, id)
		cancel()
		if err != nil || after.State != engine.StateRunning || !after.StartedAt.Equal(before.StartedAt) {
			// A container that restarted in between runs the generation
			// that live.caddy named then.
			if lost(err) {
				return result, s.unknown(stepActivate, true, err)
			}
			return s.settleUnknown(ctx, n)
		}
		if err := s.writeMarker(ctx, KindReload, n, &live, MarkerDone); err != nil {
			return result, s.unknown(stepActivate, true, err)
		}
		result.Changed, result.Generation = true, n
		return result, s.tidy(ctx, n)
	case err == nil && reloaded.code == 1 && refused(reloaded.stderr):
		// The instance refused the generation and keeps the previous
		// configuration (F-684, F-687). live.caddy was not touched.
		if err := s.writeMarker(ctx, KindReload, n, &live, MarkerRejected); err != nil {
			return result, s.unknown(stepActivate, true, err)
		}
		message := lastLine(reloaded.stderr)
		if err := discard(); err != nil {
			return result, err
		}
		return result, &RejectedError{Server: s.Name, Message: message}
	case lost(err):
		return result, s.unknown(stepActivate, true, err)
	default:
		// Every failure has the exit status 1, and a request that broke
		// off may still be loaded: the outcome is unknown, and the
		// ingress container is replaced at once.
		return s.settleUnknown(ctx, n)
	}
}

// refused reports whether the output of a reload states that the running
// instance rejected the configuration, or that the command rejected it
// before anything was sent (F-684).
func refused(stderr []byte) bool {
	text := string(stderr)
	return strings.Contains(text, "caddy responded with error") ||
		strings.Contains(text, "adapting config using") ||
		strings.Contains(text, "reading config from file")
}

// settleUnknown settles an activation of generation n whose outcome is
// unknown, while the operation still holds its locks: the ingress
// container is replaced, and the live generation afterwards decides
// (section 4.2, last row of the table).
func (s *Server) settleUnknown(ctx context.Context, n state.Generation) (Activated, error) {
	obs, err := s.Observe(ctx)
	if err != nil {
		return Activated{}, s.unknown(stepActivate, true, err)
	}
	result := Activated{Generation: obs.Live}
	if err := s.replace(ctx, obs); err != nil {
		return result, err
	}
	if obs.Live != n {
		return result, &RejectedError{Server: s.Name, Message: "the outcome of the load was not known; the ingress container was replaced, and the change is not in effect"}
	}
	result.Changed = true
	return result, nil
}

// tidy deletes the files of the generation that left the kept ones
// (step A10). The directories stay: no fixed script removes a directory.
// A deletion that fails does not fail the activation, whose outcome is
// recorded: the next activation deletes again.
func (s *Server) tidy(ctx context.Context, live state.Generation) error {
	if uint64(live) <= kept+1 {
		return nil
	}
	old := state.Generation(uint64(live) - kept - 1)
	var files []string
	if names, err := s.Reader.ReadDir(ctx, old.SitesDir()); err == nil {
		for _, name := range names {
			files = append(files, old.SitesDir()+"/"+name)
		}
	}
	files = append(files, old.MainFile(), old.SettingsFile())
	for _, file := range files {
		if err := s.Directory.RemoveFile(ctx, file); err != nil {
			var unanswered *engine.NoAnswerError
			if errors.As(err, &unanswered) {
				return s.unknown(stepWrite, true, err)
			}
			return nil
		}
	}
	return nil
}

// sameEntries reports whether two sites hold the same services with the
// same entries.
func sameEntries(a, b Site) bool {
	left, errLeft := encode(a.normal().Services)
	right, errRight := encode(b.normal().Services)
	return errLeft == nil && errRight == nil && bytes.Equal(left, right)
}

// UnconfirmedError reports that the switch module did not confirm a
// traffic switch within 60s (ING-030). The pointer file names the new
// container, which is current; neither container may be stopped.
type UnconfirmedError struct {
	Server  string
	Service string
	// Last states what the last attempt answered.
	Last string
}

// Error names the service and the last answer.
func (e *UnconfirmedError) Error() string {
	return fmt.Sprintf("the ingress of %s did not confirm the traffic switch of %s within %s: %s", e.Server, e.Service, confirmTimeout, e.Last)
}

// Point replaces the pointer file of a service by one that names an
// upstream alias (docs/design/ingress.md, section 4.4, step S1): the one
// durable write at which the current container of the service changes.
// The caller holds the server-wide lock. The error is that of the change
// of the file, which states whether the file is as it was.
func (s *Server) Point(ctx context.Context, namespace state.Namespace, service, alias string) error {
	if !ValidAlias(alias) {
		return fmt.Errorf("ingress: %q is no upstream alias", alias)
	}
	return s.Directory.WriteFile(ctx, PointerFile(namespace, service), Pointer(alias))
}

// Confirm asks the switch module to load the pointer file of a service
// until its answer names the upstream alias as the current target (step
// S2), for at most 60s. It returns the answer and the time of the
// confirmation, which is the time of the switch. When no confirmation
// comes, the error is an *UnconfirmedError.
func (s *Server) Confirm(ctx context.Context, container, app, service, alias string) (Loaded, time.Time, error) {
	began := s.Clock.Now()
	var last string
	for {
		answer, err := s.Load(ctx, container, app, service)
		switch {
		case err == nil && !answer.Unknown && answer.Current.Upstream == alias:
			return answer, s.Clock.Now(), nil
		case err == nil && answer.Unknown:
			last = "the switch module knows no such service"
		case err == nil:
			last = "the switch module names " + answer.Current.Upstream + " as the current target"
		case lost(err):
			return Loaded{}, time.Time{}, s.unknown(stepSwitch, true, err)
		default:
			last = err.Error()
		}
		if s.Clock.Now().Sub(began) >= confirmTimeout {
			return Loaded{}, time.Time{}, &UnconfirmedError{Server: s.Name, Service: service, Last: last}
		}
		if err := s.Clock.Sleep(ctx, pause); err != nil {
			return Loaded{}, time.Time{}, &UnconfirmedError{Server: s.Name, Service: service, Last: last}
		}
	}
}
