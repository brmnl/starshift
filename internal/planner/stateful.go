package planner

import (
	"slices"
	"strconv"
	"strings"
)

// found states, for every stateful service of a server, what the run does
// for it and why (REL-013, REL-023), from the comparison of the service
// with what the server holds. compared holds the comparisons of the
// server by the name of the service. A service that the run handles and
// that was not compared is an *InputError: the planner states no action
// for a service that was not compared.
func (d *Draft) found(s *site, compared map[string]Compared) error {
	for i := range s.stateful {
		entry := &s.stateful[i]
		entry.Compared, entry.Differs, entry.Volumes, entry.Leftovers, entry.Image = false, nil, nil, 0, ""
		entry.Left = slices.Contains(s.obs.Left, entry.Name)
		switch {
		case d.request.Mode == ModeOffline:
			entry.Action, entry.Why, entry.Reason = statefulUnknown, reasonOffline, "no server was read"
			continue
		case !s.observed:
			entry.Action, entry.Why, entry.Reason = statefulUnknown, reasonUnobserved, "the server was not observed"
			continue
		case entry.Container == nil && !entry.RecordOnly:
			entry.Action = statefulNone
			entry.Why, entry.Reason = d.unhandled(s, *entry)
			continue
		}
		observed, given := compared[entry.Name]
		if !given || observed.Stateful == nil {
			return &InputError{Field: "compared", Problem: "the comparison of the stateful service " + entry.Name + " on " + s.server.Name + " is missing"}
		}
		entry.Compared = true
		entry.Left = entry.Left || observed.Stateful.Left
		entry.Differs = slices.Clone(observed.Stateful.Differs)
		entry.Volumes = slices.Clone(observed.Stateful.Volumes)
		entry.Leftovers, entry.Image = observed.Leftovers, observed.Stateful.Image
		entry.Action, entry.Why, entry.Reason = statefulReason(entry.Name, observed)
	}
	return nil
}

// unhandled returns the reason for which a run does not handle a stateful
// service and leaves it as it is.
func (d *Draft) unhandled(s *site, entry Stateful) (why, reason string) {
	for _, skipped := range s.unplanned {
		if skipped.Service == entry.Name {
			return reasonFeature, "the service uses the key " + skipped.Key + ": " + skipped.Feature + " are not planned yet" + milestone(skipped.Milestone)
		}
	}
	selected := !d.request.Options.LimitedToServices
	for _, service := range d.request.Scope.Services {
		selected = selected || service.Name == entry.Name
	}
	switch {
	case entry.Left:
		return whyUpdate, "an update of the service was interrupted or has failed; the services that need it are held back"
	case !selected:
		return reasonNotNamed, "--services does not name the service"
	default:
		return whyNoImage, "no image was given for the service, so it was not compared with what the server holds"
	}
}

// statefulReason returns the action of a compared stateful service with
// its reason.
func statefulReason(name string, observed Compared) (action, why, reason string) {
	switch observed.Action {
	case statefulCreate:
		return statefulCreate, whyFirstCreation, "the server holds neither a record nor a container of the service"
	case statefulFromRecord:
		return statefulFromRecord, whyNoContainer, "the service has a record and no container; the configuration is not applied"
	case statefulStop:
		return statefulStop, whyStop, "the service is stopped on purpose and its kept container runs; the container is stopped and kept"
	case statefulNone:
	default:
		return statefulUnknown, reasonUnobserved, "the comparison of the service names no known action"
	}
	switch observed.Stateful.State {
	case foundRunning:
		return statefulNone, whyRuns, "its container exists and runs"
	case foundDown:
		return statefulNone, whyDown, "its container exists and does not run: it is reported as stopped and is not started"
	case foundStopped:
		return statefulNone, whyStopped, "the service is stopped on purpose: no container is created"
	case foundUpdate:
		return statefulNone, whyUpdate, "an update of the service was interrupted or has failed; the services that need it are held back; continue it with starshift service update " + name +
			", or return to the previous definition with starshift service update " + name + " --previous"
	case foundNoRecord:
		return statefulNone, whyNoRecord, "containers of the service exist, and its record is missing or cannot be read: no command creates, replaces or removes its container; starshift service update " + name +
			" records the configured definition after a confirmation"
	case foundNotDeployed:
		return statefulNone, whyNotCreated, "the server holds neither a record nor a container of the service; only a deployment creates it for the first time: starshift deploy"
	case foundRemoval:
		return statefulNone, whyRemoval, "the record of the service states its removal, which was interrupted; a deployment removes no stateful service"
	default:
		return statefulNone, reasonMatches, "the run changes nothing for the service"
	}
}

// changes reports whether a run changes something for a stateful service:
// it creates its container, completes its stop or removes a leftover of
// it.
func (s Stateful) changes() bool {
	return s.Compared && (s.Action != statefulNone || s.Leftovers > 0)
}

// words returns the action of a stateful service as the text of a plan
// writes it.
func (s Stateful) words() string {
	switch s.Action {
	case statefulCreate:
		return "create from the configuration"
	case statefulFromRecord:
		return "create again from its record"
	case statefulStop:
		return "complete the stop"
	case statefulNone:
		return "left as it is"
	default:
		return "unknown"
	}
}

// lines returns what the text of a plan states for a stateful service:
// the action with its reason, then the image and the volumes of a
// creation and the differences that are not applied.
func (s Stateful) lines() []string {
	first := "stateful service " + s.Name + ": " + s.words() + ": " + s.Reason
	if len(s.Needs) > 0 {
		first += "; needs " + strings.Join(s.Needs, ", ")
	}
	if s.Leftovers > 0 {
		first += "; leftover containers that are removed first: " + strconv.Itoa(s.Leftovers)
	}
	lines := []string{first}
	if s.Image != "" {
		lines = append(lines, "  image "+s.Image)
	}
	if s.Action == statefulCreate || s.Action == statefulFromRecord {
		for _, volume := range s.Volumes {
			switch {
			case volume.External:
				lines = append(lines, "  external volume "+volume.Name+": exists and is mounted as it is")
			case volume.Exists:
				lines = append(lines, "  volume "+volume.Name+": exists and is reused")
			default:
				lines = append(lines, "  volume "+volume.Name+": new and empty")
			}
		}
	}
	if len(s.Differs) > 0 {
		lines = append(lines, "  the configuration differs from the record of the service and is not applied ("+strings.Join(s.Differs, ", ")+"); an update applies it: starshift service update "+s.Name)
	}
	return lines
}

// untouched states what the run does on the servers that it does not
// target. A first creation locks and searches them (DAT-044).
func (p *Plan) untouched() string {
	for _, server := range p.Servers {
		for _, entry := range server.Stateful {
			if entry.Action == statefulCreate {
				return "locked and searched for the first creation of " + entry.Name + ", and not changed"
			}
		}
	}
	return "neither contacted nor changed"
}

// emptyVolumes returns the notices of the stateful services that a plan
// creates with a new, empty managed volume (DAT-007, DAT-044).
func emptyVolumes(server string, stateful []Stateful) []Note {
	var notes []Note
	for _, entry := range stateful {
		if entry.Action != statefulCreate {
			continue
		}
		var empty []string
		for _, volume := range entry.Volumes {
			if !volume.External && !volume.Exists {
				empty = append(empty, volume.Name)
			}
		}
		if len(empty) == 0 {
			continue
		}
		notes = append(notes, Note{Kind: "empty_volume", Service: entry.Name, Text: entry.Name + " is created on " + server + " with new, empty storage (" + strings.Join(empty, ", ") +
			"): data that the service wrote on another server is not there, and a server that left the inventory is not checked for an earlier instance of the service"})
	}
	return notes
}
