package planner

import (
	"encoding/json"
	"strings"

	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/state"
)

// Decision states the release of a run: a new release, or the
// continuation of one that the targeted servers hold
// (docs/spec/04-deployment-and-releases.md, REL-003).
type Decision struct {
	// Release is the release identifier of the run. A continuation has
	// the identifier of the release that it continues.
	Release string
	// Continued states that the run continues a release.
	Continued bool
	// Recreate states that the release was created with --recreate: a
	// selected service is unchanged on a server only if its current
	// container was created for the release (REL-020).
	Recreate bool
	// Rule names the rule that decided, and Reason states it in one
	// sentence.
	Rule   string
	Reason string
	// Taken states that the identifier of the new release equals one that
	// a targeted server holds. The command waits one second and decides
	// again (REL-001); no plan is computed with such a decision.
	Taken bool
	// Unread names the targeted servers that could not be observed. The
	// decision was taken from the other servers and can differ once they
	// are read.
	Unread []string
}

// The rules that decide a release.
const (
	decidedNoRecord  = "no_record_of_the_manifest"
	decidedRecreate  = "recreate"
	decidedDiffers   = "recorded_content_differs"
	decidedContinued = "continued"
	decidedResumed   = "continued_recreate"
)

// identifierTime is the form of the time in a release identifier, in
// UTC.
const identifierTime = "20060102-150405"

// identifier returns the identifier of a new release (REL-001): the date
// and the time in UTC and the first 8 hexadecimal characters of the
// manifest hash.
func identifier(r Request) string {
	return r.Now.UTC().Format(identifierTime) + "-" + strings.TrimPrefix(r.Release.ManifestHash, manifestPrefix)[:8]
}

// intends reports whether a record states the intent to recreate: its
// release was created with --recreate.
func intends(record state.Release) bool {
	for _, entry := range record.Services {
		if entry.Recreate {
			return true
		}
	}
	return false
}

// known returns every record of a server that the observation holds, the
// newest first. The newest record can be among them twice.
func known(records Records) []state.Release {
	all := records.read()
	if records.Newest != nil {
		all = append(all, *records.Newest)
	}
	return all
}

// decide decides the release of a run from the newest record of every
// targeted server that was observed (REL-003).
func decide(r Request, all []*site) Decision {
	var d Decision
	// The newest records that carry the manifest hash of the run, by the
	// release that they name.
	holders := map[string][]string{}
	for _, s := range all {
		if !s.observed {
			d.Unread = append(d.Unread, s.server.Name)
			continue
		}
		newest := s.obs.Records.Newest
		if newest == nil || newest.ManifestHash != r.Release.ManifestHash {
			continue
		}
		// With --recreate only a release that was itself created with
		// --recreate and is not complete on the server is continued.
		if r.Options.Recreate && (newest.Status == state.StatusSucceeded || !intends(*newest)) {
			continue
		}
		holders[newest.Release] = append(holders[newest.Release], s.server.Name)
	}
	if len(holders) == 0 {
		d.Rule, d.Reason = decidedNoRecord, "the newest record of no targeted server carries the manifest hash of the run"
		if r.Options.Recreate {
			d.Rule, d.Reason = decidedRecreate, "--recreate creates a new release"
		}
		return fresh(r, all, d)
	}
	// Of several releases the one whose identifier is greatest in lexical
	// order.
	continued := ""
	for release := range holders {
		continued = max(continued, release)
	}
	// A closed record never changes: a server that holds a succeeded
	// record of the release with other content gets a new release.
	for _, s := range all {
		current := s.obs.Records.Current
		if !s.observed || current == nil || current.Release != continued {
			continue
		}
		for _, name := range s.selected() {
			member, _ := s.member(name)
			entry, held := current.Services[name]
			if what := differs(entry, held, member); what != "" {
				d.Rule = decidedDiffers
				d.Reason = s.server.Name + " holds a succeeded record of " + continued + ", and the run would record " + what + " for " + name + " there"
				return fresh(r, all, d)
			}
		}
	}
	d.Release, d.Continued = continued, true
	d.Rule = decidedContinued
	d.Reason = "the newest record of " + strings.Join(holders[continued], ", ") + " names the release and carries the manifest hash of the run"
	for _, s := range all {
		for _, record := range known(s.obs.Records) {
			if s.observed && record.Release == continued && intends(record) {
				d.Recreate = true
			}
		}
	}
	if d.Recreate {
		d.Rule = decidedResumed
		d.Reason += "; the release was created with --recreate and keeps that intent"
	}
	return d
}

// fresh completes the decision for a new release.
func fresh(r Request, all []*site, d Decision) Decision {
	d.Release, d.Recreate = identifier(r), r.Options.Recreate
	for _, s := range all {
		for _, record := range known(s.obs.Records) {
			if s.observed && record.Release == d.Release {
				d.Taken = true
			}
		}
	}
	return d
}

// differs states what a run would record for a service that differs from
// the entry of a succeeded record: another image, another definition or
// another route. It returns the empty text when nothing differs.
func differs(entry state.ReleaseService, held bool, member Member) string {
	switch {
	case !held:
		return "a service that the record does not hold"
	case !sameDigest(entry.Image, member.Container.Definition.ImageDigest):
		return "another image"
	case !sameHash(entry, member.Container.Hash):
		return "another definition"
	case !sameJSON(orEmptyList(entry.Routes), orEmptyList(member.Routes)):
		return "other routes"
	}
	return ""
}

// sameDigest reports whether the reference of an image names the digest.
func sameDigest(reference, digest string) bool {
	named, ok := definition.Digest(reference)
	return ok && named == digest
}

// sameHash reports whether the definition hash of a recorded entry is the
// wanted one. Hashes of different schemes are not compared as they are:
// a hash of an earlier scheme is computed again from the recorded
// definition, and a hash of a later scheme counts as another (REL-002).
func sameHash(entry state.ReleaseService, wanted string) bool {
	held, ok := definition.ParseHash(entry.DefinitionHash)
	switch {
	case !ok || held.Scheme > definition.Scheme:
		return false
	case held.Scheme == definition.Scheme:
		return entry.DefinitionHash == wanted
	}
	recorded, err := definition.Decode(entry.Definition)
	return err == nil && recorded.Hash() == wanted
}

// stamp writes the release of the decision into the definition of every
// selected member, and the intent to recreate into the member.
func stamp(all []*site, d Decision) {
	for _, s := range all {
		for i := range s.members {
			if s.members[i].NotSelected {
				continue
			}
			s.members[i].Container.Release = d.Release
			s.members[i].Recreate = d.Recreate
		}
	}
}

// orEmptyList returns a JSON value, or an empty list for a value that is
// missing.
func orEmptyList(value json.RawMessage) json.RawMessage {
	if len(value) == 0 {
		return json.RawMessage("[]")
	}
	return value
}
