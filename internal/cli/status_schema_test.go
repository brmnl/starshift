package cli

import (
	"reflect"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/tools/jsonschema"
)

// words returns the values of an enumeration as strings.
func words[T ~string](values []T) []string {
	all := make([]string, 0, len(values))
	for _, value := range values {
		all = append(all, string(value))
	}
	return all
}

// statusMemberTypes returns the rule of each type of a member of the
// documents of the command status whose values the Go type alone does not
// state.
func statusMemberTypes() map[reflect.Type]*jsonschema.Schema {
	return map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[reachability]():     jsonschema.Closed(words(reachabilities())...),
		reflect.TypeFor[observedState]():    jsonschema.Closed(words(observedStates())...),
		reflect.TypeFor[serviceState]():     jsonschema.Closed(words(serviceStates())...),
		reflect.TypeFor[serviceKind]():      jsonschema.Closed(words(serviceKinds())...),
		reflect.TypeFor[healthState]():      jsonschema.Closed(words(healthStates())...),
		reflect.TypeFor[certificateState](): jsonschema.Closed(words(certificateStates())...),
		reflect.TypeFor[routeState]():       jsonschema.Closed(words(routeStates())...),
		reflect.TypeFor[deploy.Role]():      jsonschema.Closed(words(deploy.Roles())...),
		reflect.TypeFor[problemKind]():      jsonschema.Open("kinds of problems"),
		reflect.TypeFor[driftKind]():        jsonschema.Open("kinds of drift"),
		reflect.TypeFor[count]():            jsonschema.Any("A whole number, or the word unknown for a number that could not be observed."),
	}
}
