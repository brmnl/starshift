package definition

import (
	"errors"
	"fmt"
)

// ErrNotValid reports an effective configuration that does not hold what
// its validation guarantees. Resolve of the package config returns no such
// configuration.
var ErrNotValid = errors.New("definition: the effective configuration is not valid")

// InputError reports a value of a request that is not valid: a service or
// a server that the inventory does not hold, a service that does not run
// on the server, or a release that is not identified. The caller made a
// mistake; the configuration is not at fault.
type InputError struct {
	// Field names the value.
	Field string
	// Problem states what is wrong with it.
	Problem string
}

// Error names the value and the problem.
func (e *InputError) Error() string {
	return fmt.Sprintf("definition: %s: %s", e.Field, e.Problem)
}

// UnsupportedError reports a key of a service whose part of the definition
// is not built yet. No definition is returned for the service: a key is
// never left out silently.
type UnsupportedError struct {
	// Service is the name of the service.
	Service string
	// Task is the name of the task that would receive what the key
	// states, with Service as its base service. It is empty for the
	// container of a service and for an ad hoc command.
	Task string
	// Key is the key of the service, such as "routes".
	Key string
	// Requirement names the requirement that owns what is missing.
	Requirement string
}

// Error names the service or the task, the key and the requirement.
func (e *UnsupportedError) Error() string {
	if e.Task != "" {
		return fmt.Sprintf("definition: the task %s, based on the service %s, uses the key %s, which is not supported yet (%s)", e.Task, e.Service, e.Key, e.Requirement)
	}
	return fmt.Sprintf("definition: the service %s uses the key %s, which is not supported yet (%s)", e.Service, e.Key, e.Requirement)
}
