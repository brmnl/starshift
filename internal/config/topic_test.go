package config

import "testing"

// A diagnostic concerns a topic by its code and, for the host names of
// routes, by its key path. A warning concerns none.
//
// Spec: OPR-024
func TestDiagnostic_Concerns(t *testing.T) {
	tests := []struct {
		name       string
		diagnostic Diagnostic
		want       []Topic
	}{
		{name: "reference_that_is_not_defined", diagnostic: Diagnostic{Severity: SeverityError, Code: codeReference, Path: "services.web.servers[0]"}, want: []Topic{TopicReference}},
		{name: "reference_to_a_disabled_service", diagnostic: Diagnostic{Severity: SeverityError, Code: codeReferenceDisabled, Path: "services.web.needs[0]"}, want: []Topic{TopicReference}},
		{name: "version_that_is_too_old", diagnostic: Diagnostic{Severity: SeverityError, Code: codeToolTooOld, Path: "minimum_tool_version"}, want: []Topic{TopicToolVersion}},
		{name: "version_that_is_not_evaluated", diagnostic: Diagnostic{Severity: SeverityWarning, Code: codeToolNotEvaluated, Path: "minimum_tool_version"}},
		{
			name:       "host_name_of_two_routes",
			diagnostic: Diagnostic{Severity: SeverityError, Code: codeNameDuplicate, Path: "services.api.routes[0].hosts[0]"},
			want:       []Topic{TopicRouteConflict},
		},
		{name: "another_name_that_is_taken_twice", diagnostic: Diagnostic{Severity: SeverityError, Code: codeNameDuplicate, Path: "services.web.volumes[1]"}},
		{name: "another_error_of_a_route", diagnostic: Diagnostic{Severity: SeverityError, Code: codeValueInvalid, Path: "services.web.routes[0].hosts[0]"}},
		{name: "warning_with_the_code_of_a_reference", diagnostic: Diagnostic{Severity: SeverityWarning, Code: codeReference, Path: "services.web.servers[0]"}},
		{name: "error_of_no_topic", diagnostic: Diagnostic{Severity: SeverityError, Code: codeKeyMissing, Path: "services"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, topic := range []Topic{TopicReference, TopicToolVersion, TopicRouteConflict, Topic(0)} {
				want := false
				for _, concerned := range tt.want {
					want = want || concerned == topic
				}
				if got := tt.diagnostic.Concerns(topic); got != want {
					t.Errorf("Concerns(%d) of %s at %s: got %t, want %t", topic, tt.diagnostic.Code, tt.diagnostic.Path, got, want)
				}
			}
		})
	}
}

// Spec: IMG-001
func TestRegistryOf(t *testing.T) {
	tests := []struct {
		reference string
		want      string
	}{
		{reference: "registry.example.com/myapp/web", want: "registry.example.com"},
		{reference: "localhost/myapp", want: "localhost"},
		{reference: "127.0.0.1:5000/myapp", want: "127.0.0.1:5000"},
		{reference: "myapp/web", want: ""},
		{reference: "myapp", want: ""},
		{reference: "registry.example.com", want: ""},
	}
	for _, tt := range tests {
		if got := RegistryOf(tt.reference); got != tt.want {
			t.Errorf("RegistryOf(%q): got %q, want %q", tt.reference, got, tt.want)
		}
	}
}
