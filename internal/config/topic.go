package config

import "strings"

// Topic is a subject of the static validation that a command reports on
// its own, besides the validity of the configuration as a whole.
type Topic int

// The topics.
const (
	// TopicReference: a reference to a server, a service, a task, a
	// secret or a volume names something that is declared and enabled.
	TopicReference Topic = iota + 1
	// TopicToolVersion: the running version of starshift satisfies
	// minimum_tool_version.
	TopicToolVersion
	// TopicRouteConflict: no two routes claim the same host name and path
	// prefix.
	TopicRouteConflict
)

// hostsOfRoute is the part of a key path that names the host names of a
// route of a service.
const hostsOfRoute = "].hosts"

// Concerns reports whether the diagnostic is an error of the topic: one
// that the rules of the topic report, by its code and, where the code
// covers more than the topic, by its key path.
func (d Diagnostic) Concerns(topic Topic) bool {
	if d.Severity != SeverityError {
		return false
	}
	switch topic {
	case TopicReference:
		return d.Code == codeReference || d.Code == codeReferenceDisabled
	case TopicToolVersion:
		return d.Code == codeToolTooOld
	case TopicRouteConflict:
		// The code is that of every name that is taken twice. The host
		// names of the routes are the names that requests are routed by.
		return d.Code == codeNameDuplicate && strings.Contains(d.Path, ".routes[") && strings.Contains(d.Path, hostsOfRoute)
	}
	return false
}

// RegistryOf returns the registry address at the start of a repository or
// image reference, or an empty string when it has none.
func RegistryOf(reference string) string {
	return registryOf(reference)
}
