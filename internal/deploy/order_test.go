package deploy

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// Spec: SVC-031, REL-017
func TestOrder(t *testing.T) {
	tests := []struct {
		name     string
		services []string
		needs    map[string][]string
		want     []string
		// cycle is the cycle that the error names, or empty.
		cycle string
	}{
		{name: "no_service"},
		{name: "no_dependencies", services: []string{"worker", "web", "api"}, want: []string{"worker", "web", "api"}},
		{
			// Case SVC-031-1.
			name: "needed_service_declared_later", services: []string{"worker", "web", "api"},
			needs: map[string][]string{"worker": {"web"}},
			want:  []string{"web", "worker", "api"},
		},
		{
			name: "needed_service_declared_earlier", services: []string{"web", "worker", "api"},
			needs: map[string][]string{"worker": {"web"}},
			want:  []string{"web", "worker", "api"},
		},
		{
			name: "needed_service_declared_last", services: []string{"a", "b", "c"},
			needs: map[string][]string{"a": {"c"}},
			want:  []string{"c", "a", "b"},
		},
		{
			name: "chain", services: []string{"a", "b", "c"},
			needs: map[string][]string{"a": {"b"}, "b": {"c"}},
			want:  []string{"c", "b", "a"},
		},
		{
			name: "service_needed_by_two", services: []string{"a", "b", "c", "d"},
			needs: map[string][]string{"a": {"d"}, "c": {"d"}},
			want:  []string{"d", "a", "b", "c"},
		},
		{
			name: "two_needed_services_in_the_order_of_the_list", services: []string{"a", "b", "c"},
			needs: map[string][]string{"a": {"c", "b"}},
			want:  []string{"c", "b", "a"},
		},
		{
			// A stateful service, a service of another server and a service
			// that the operation does not select order nothing.
			name: "needed_service_that_is_not_given", services: []string{"web", "worker"},
			needs: map[string][]string{"web": {"db"}, "worker": {"db", "web"}, "db": {"worker"}},
			want:  []string{"web", "worker"},
		},
		{
			// Case SVC-030-2.
			name: "two_services_need_each_other", services: []string{"web", "worker"},
			needs: map[string][]string{"web": {"worker"}, "worker": {"web"}},
			cycle: "web -> worker -> web",
		},
		{
			name: "cycle_behind_a_service", services: []string{"api", "a", "b", "c"},
			needs: map[string][]string{"api": {"a"}, "a": {"b"}, "b": {"c"}, "c": {"a"}},
			cycle: "a -> b -> c -> a",
		},
		{
			name: "service_needs_itself", services: []string{"web"},
			needs: map[string][]string{"web": {"web"}},
			cycle: "web -> web",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Order(tt.services, tt.needs)
			var cycle *CycleError
			switch {
			case tt.cycle != "":
				if !errors.As(err, &cycle) || strings.Join(cycle.Services, " -> ") != tt.cycle || !strings.HasSuffix(err.Error(), tt.cycle) {
					t.Errorf("got %v and %v, want a CycleError for %s", got, err, tt.cycle)
				}
			case err != nil || !slices.Equal(got, tt.want):
				t.Errorf("got %v and %v, want %v and no error", got, err, tt.want)
			}
		})
	}
}
