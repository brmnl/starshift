package state

// The states that are derived from the release records when a command
// runs and that are never stored
// (docs/spec/04-deployment-and-releases.md, REL-006): the current and the
// previous release of a server, and the state of an environment. The
// functions of this file compute them from records that were read and
// decoded before. They read nothing.

// ServerReleases holds the derived states of one server.
type ServerReleases struct {
	// Current is the identifier of the current release of the server: the
	// release of its newest succeeded record. It is empty when no release
	// has succeeded on the server, and when CurrentUnknown is set.
	Current string
	// CurrentUnknown states that the current release is not known: a
	// record that is newer than the newest succeeded record cannot be
	// read. An older release is never taken in its place.
	CurrentUnknown bool
	// Previous is the identifier of the previous release of the server:
	// the release of the newest succeeded record below the record of the
	// current release that names another release. It is empty when there
	// is none, and when PreviousUnknown is set.
	Previous string
	// PreviousUnknown states that the previous release is not known,
	// which is the case exactly when the current release is not known.
	PreviousUnknown bool
}

// DeriveServer returns the derived states of one server. The records are
// the release records of one project and environment on the server that
// can be read, in any order. The numbers are the sequence numbers of the
// records that cannot be read, as the names of their files state them: a
// record that cannot be read is not counted, and it makes the current
// release unknown when it is newer than the newest succeeded record. The
// order of the records is the order of their sequence numbers, never that
// of identifiers or times (REL-005).
func DeriveServer(records []Release, uncounted []uint64) ServerReleases {
	var current *Release
	for i := range records {
		record := &records[i]
		if record.Status == StatusSucceeded && (current == nil || record.Seq > current.Seq) {
			current = record
		}
	}
	var newest uint64
	if current != nil {
		newest = current.Seq
	}
	for _, seq := range uncounted {
		if seq > newest {
			return ServerReleases{CurrentUnknown: true, PreviousUnknown: true}
		}
	}
	if current == nil {
		return ServerReleases{}
	}
	derived := ServerReleases{Current: current.Release}
	var previous *Release
	for i := range records {
		record := &records[i]
		if record.Status != StatusSucceeded || record.Seq >= current.Seq || record.Release == current.Release {
			continue
		}
		if previous == nil || record.Seq > previous.Seq {
			previous = record
		}
	}
	if previous != nil {
		derived.Previous = previous.Release
	}
	return derived
}

// EnvironmentState is the derived state of an environment. The states
// form a closed enumeration.
type EnvironmentState string

// The states of an environment.
const (
	// EnvironmentUniform: every server that was read has the same current
	// release.
	EnvironmentUniform EnvironmentState = "uniform"
	// EnvironmentMixed: the current releases of the servers differ. A
	// server without a current release differs from one that has one.
	EnvironmentMixed EnvironmentState = "mixed"
	// EnvironmentNone: no server has a current release.
	EnvironmentNone EnvironmentState = "none"
	// EnvironmentUnknown: a server could not be read, or its current
	// release is not known.
	EnvironmentUnknown EnvironmentState = "unknown"
)

// EnvironmentStates returns every state of an environment.
func EnvironmentStates() []EnvironmentState {
	return []EnvironmentState{EnvironmentUniform, EnvironmentMixed, EnvironmentNone, EnvironmentUnknown}
}

// DeriveEnvironment returns the state of an environment from the derived
// states of its targeted servers that were read and from the number of
// targeted servers that could not be read. Only current releases are
// compared, never the releases that created containers (REL-007).
func DeriveEnvironment(servers []ServerReleases, unread int) EnvironmentState {
	if unread > 0 {
		return EnvironmentUnknown
	}
	current, differ, some := "", false, false
	for i, server := range servers {
		if server.CurrentUnknown {
			return EnvironmentUnknown
		}
		if server.Current != "" {
			some = true
		}
		if i == 0 {
			current = server.Current
		} else if server.Current != current {
			differ = true
		}
	}
	switch {
	case !some:
		return EnvironmentNone
	case differ:
		return EnvironmentMixed
	default:
		return EnvironmentUniform
	}
}
