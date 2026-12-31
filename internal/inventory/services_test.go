package inventory

import (
	"reflect"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// project is a configuration with services of every kind: web on two
// servers, worker on the second of them, web-admin on the first, the
// stateful service db on a server of its own, and demo, which is
// disabled.
const project = `version: 1
project: myapp
servers:
  web-1: {host: 192.0.2.1, user: deploy, groups: [web]}
  web-2: {host: 192.0.2.2, user: deploy, groups: [web]}
  db-1: 192.0.2.3
services:
  web: {servers: [web]}
  worker: {servers: [web-2]}
  db: {stateful: true, image: "postgres:17", servers: [db-1]}
  web-admin: {servers: [web-1]}
  demo: {enabled: false, servers: [web-1]}
`

// Spec: CLI-007
func TestSelectServices(t *testing.T) {
	tests := []struct {
		name string
		// line holds the uses of --services, separated by a space.
		line     string
		recorded []string
		want     ServiceSelection
	}{
		{name: "option_not_given", want: ServiceSelection{Services: services("web", "worker", "db", "web-admin")}},
		{name: "name", line: "worker", want: ServiceSelection{Services: services("worker"), Named: []string{"worker"}}},
		// Services are processed in configuration order, whatever the
		// order of the terms.
		{name: "configuration_order", line: "web-admin,db web", want: ServiceSelection{Services: services("web", "db", "web-admin"), Named: []string{"web", "db", "web-admin"}}},
		// The word all and a pattern select the enabled services.
		{name: "all", line: "all", want: ServiceSelection{Services: services("web", "worker", "db", "web-admin")}},
		{name: "pattern", line: "web*", want: ServiceSelection{Services: services("web", "web-admin")}},
		{name: "pattern_that_matches_a_disabled_service_as_well", line: "?e*", want: ServiceSelection{Services: services("web", "web-admin")}},
		{name: "exclusion", line: "all,-db", want: ServiceSelection{Services: services("web", "worker", "web-admin")}},
		{name: "exclusion_of_a_pattern", line: "all,-web*", want: ServiceSelection{Services: services("worker", "db")}},
		// The exclusion of a disabled service removes nothing.
		{name: "exclusion_of_a_disabled_service", line: "all,-demo", want: ServiceSelection{Services: services("web", "worker", "db", "web-admin")}},
		{name: "name_and_pattern", line: "all,db", want: ServiceSelection{Services: services("web", "worker", "db", "web-admin"), Named: []string{"db"}}},
		{name: "joined_operands", line: "web*+*admin", want: ServiceSelection{Services: services("web-admin")}},
		{name: "excluded_name_is_not_named", line: "web,db,-db", want: ServiceSelection{Services: services("web"), Named: []string{"web"}}},
		// CLI-007-4, CLI-007-5: a name that the configuration does not
		// declare and that a record names is accepted.
		{name: "recorded_name", line: "old", recorded: []string{"older", "old"}, want: ServiceSelection{Undeclared: []string{"old"}}},
		{
			name: "recorded_names_and_declared_ones", line: "old,web,older", recorded: []string{"older", "old", "web"},
			want: ServiceSelection{Services: services("web"), Named: []string{"web"}, Undeclared: []string{"older", "old"}},
		},
		// The word all and a pattern select declared services only.
		{name: "all_with_records", line: "all", recorded: []string{"old"}, want: ServiceSelection{Services: services("web", "worker", "db", "web-admin")}},
		{name: "pattern_with_records", line: "w*,old", recorded: []string{"old", "wold"}, want: ServiceSelection{Services: services("web", "worker", "web-admin"), Undeclared: []string{"old"}}},
		{name: "exclusion_of_a_recorded_name", line: "old,wold,-old", recorded: []string{"old", "wold"}, want: ServiceSelection{Undeclared: []string{"wold"}}},
		{name: "records_without_a_selection", recorded: []string{"old"}, want: ServiceSelection{Services: services("web", "worker", "db", "web-admin")}},
	}
	inv := load(t, project, "")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := inv.SelectServices(values(tt.line), tt.recorded)
			if err != nil {
				t.Fatalf("SelectServices(%q, %q): got error %v, want %+v", tt.line, tt.recorded, err, tt.want)
			}
			if !reflect.DeepEqual(serviceNames(got.Services), serviceNames(tt.want.Services)) || !reflect.DeepEqual(got.Named, tt.want.Named) ||
				!reflect.DeepEqual(got.Undeclared, tt.want.Undeclared) {
				t.Errorf("SelectServices(%q, %q): got %v, named %v, undeclared %v, want %v, named %v, undeclared %v", tt.line, tt.recorded,
					serviceNames(got.Services), got.Named, got.Undeclared, serviceNames(tt.want.Services), tt.want.Named, tt.want.Undeclared)
			}
			for _, service := range got.Services {
				if of, _ := inv.Service(service.Name); !reflect.DeepEqual(service, of) || !service.Enabled {
					t.Errorf("SelectServices(%q): got %+v, want the enabled service of the configuration %+v", tt.line, service, of)
				}
			}
		})
	}
}

// services returns services of the given names, for a comparison of names.
func services(list ...string) []Service {
	out := make([]Service, len(list))
	for i, name := range list {
		out[i] = Service{Name: name}
	}
	return out
}

// The selections of services that are refused, with what the message of
// each contains.
func refusedServices() []selectionError {
	return []selectionError{
		// CLI-007-6: the message lists the declared names.
		{name: "name_of_no_service", line: "dbb", code: exit.UsageUnknownTarget, contains: []string{"dbb", "web, worker, db and web-admin"}},
		// Services have no groups.
		{name: "name_of_a_server", line: "web-1", code: exit.UsageUnknownTarget, contains: []string{"web-1", "no service"}},
		{name: "exclusion_of_an_unknown_name", line: "all,-nosuch", code: exit.UsageUnknownTarget, contains: []string{"nosuch"}},
		{name: "pattern_that_matches_no_service", line: "x*", code: exit.UsageUnknownTarget, contains: []string{"x*", "matches no service", "web, worker, db and web-admin"}},
		{name: "pattern_that_matches_a_disabled_service_only", line: "dem?", code: exit.UsageUnknownTarget, contains: []string{"dem?", "matches no service", "disabled in the environment default: demo"}},
		{name: "only_an_exclusion", line: "-db", code: exit.UsageEmptySelection, contains: []string{"one term must select services", "all,-db"}},
		{name: "exclusion_of_everything_selected", line: "web*,-web,-web-admin", code: exit.UsageEmptySelection, contains: []string{"is empty", "-web and -web-admin remove"}},
		{name: "joined_operands_that_share_no_service", line: "web+db", code: exit.UsageEmptySelection, contains: []string{"term 1 of --services, web+db,", "selects no service"}},
		{name: "empty_term", line: "web,,db", code: exit.UsageInvalidValue, contains: []string{"term 2 is empty"}},
		// A command that names a disabled service as its target is
		// refused with the exit class 4 (CFG-028).
		{name: "disabled_service", line: "demo", code: exit.ServiceDisabled, contains: []string{"the service demo", "disabled", "the environment default"}},
		{name: "disabled_service_among_others", line: "web,demo,db", code: exit.ServiceDisabled, contains: []string{"the service demo"}},
	}
}

// Spec: CLI-007, CFG-028
func TestSelectServices_Refused(t *testing.T) {
	inv := load(t, project, "")
	for _, tt := range refusedServices() {
		t.Run(tt.name, func(t *testing.T) {
			got, err := inv.SelectServices(values(tt.line), nil)
			if err == nil {
				t.Fatalf("SelectServices(%q): got %+v, want an error", tt.line, got)
			}
			e := structured(t, err)
			class := exit.Usage
			if tt.code == exit.ServiceDisabled {
				class = exit.Refused
			}
			if e.Class != class || e.Code != tt.code {
				t.Errorf("SelectServices(%q): got class %d and code %s, want class %d and %s", tt.line, e.Class, e.Code, class, tt.code)
			}
			for _, part := range tt.contains {
				if !strings.Contains(e.Message, part) {
					t.Errorf("message of SelectServices(%q): got %q, want it to contain %q", tt.line, e.Message, part)
				}
			}
			if tt.code == exit.ServiceDisabled && e.Scope.Service != "demo" {
				t.Errorf("scope: got %+v, want the service demo", e.Scope)
			}
			// A command that acts on services refuses the selection alike.
			if _, again := inv.Scope(nil, values(tt.line)); again == nil || !reflect.DeepEqual(structured(t, again), e) {
				t.Errorf("Scope(%q): got %v, want the error of SelectServices", tt.line, again)
			}
		})
	}

	// CLI-007-4: a name that neither the configuration nor the records
	// know is a usage error, also after the servers were read.
	_, err := inv.SelectServices([]string{"nosuch"}, []string{"old"})
	if err == nil {
		t.Fatalf("SelectServices(nosuch) with the record of old: got no error")
	}
	if e := structured(t, err); e.Class != exit.Usage || e.Code != exit.UsageUnknownTarget ||
		!strings.Contains(e.Message, "names nosuch, which is no service of the configuration and is named by no record of the targeted servers") {
		t.Errorf("SelectServices(nosuch) with the record of old: got %v, want usage.unknown_target that names nosuch", e)
	}
	// CLI-007-7: a disabled service that a record names is accepted by a
	// command that reads the records, and stated as disabled. A container
	// of it can still run, and the command shows or removes it.
	got, err := inv.SelectServices([]string{"web,demo"}, []string{"old", "demo"})
	if err != nil {
		t.Fatalf("SelectServices(web,demo) with the record of demo: got error %v, want a selection", err)
	}
	if !reflect.DeepEqual(serviceNames(got.Services), []string{"web"}) || !reflect.DeepEqual(got.Disabled, []string{"demo"}) || len(got.Undeclared) != 0 {
		t.Errorf("SelectServices(web,demo) with the record of demo: got %v, disabled %v, undeclared %v, want web and the disabled demo", serviceNames(got.Services), got.Disabled, got.Undeclared)
	}
	// The word all and a pattern select enabled services only, also when
	// a record names the disabled one.
	got, err = inv.SelectServices([]string{"all"}, []string{"demo"})
	if err != nil || len(got.Disabled) != 0 {
		t.Errorf("SelectServices(all) with the record of demo: got disabled %v and %v, want none", got.Disabled, err)
	}
	// Without a record of it, nothing of the service is deployed: it is
	// refused, as in every command that reads no record.
	for _, recorded := range [][]string{nil, {}, {"old"}} {
		_, err = inv.SelectServices([]string{"demo"}, recorded)
		if err == nil {
			t.Fatalf("SelectServices(demo) with the records %v: got no error", recorded)
		}
		e := structured(t, err)
		if e.Class != exit.Refused || e.Code != exit.ServiceDisabled {
			t.Errorf("SelectServices(demo) with the records %v: got %v, want service.disabled", recorded, e)
		}
		// A command that reads no record names the commands that do.
		names := false
		for _, action := range e.Next {
			names = names || action.Command == "starshift remove --services demo"
		}
		if names != (recorded == nil) {
			t.Errorf("SelectServices(demo) with the records %v: next actions %v name starshift remove: %t, want %t", recorded, e.Next, names, recorded == nil)
		}
	}
}

// Spec: CLI-007, CFG-028
func TestRecordedServices(t *testing.T) {
	tests := []struct {
		name string
		line string
		want []string
	}{
		{name: "option_not_given"},
		{name: "declared_names", line: "web,db,-worker"},
		// A disabled service is selectable only when a record names it.
		{name: "disabled_service", line: "web,demo", want: []string{"demo"}},
		{name: "all_and_patterns", line: "all,x*,-o?d"},
		// CLI-007-4, CLI-007-5.
		{name: "undeclared_name", line: "db,old", want: []string{"old"}},
		{name: "undeclared_names_once_in_the_order_typed", line: "older,web -old,older+web", want: []string{"older", "old"}},
	}
	inv := load(t, project, "")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := inv.RecordedServices(values(tt.line))
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("RecordedServices(%q): got %v, %v, want %v and no error", tt.line, got, err, tt.want)
			}
		})
	}
	_, err := inv.RecordedServices([]string{"old,,web"})
	if err == nil {
		t.Fatalf("RecordedServices of a malformed selection: got no error")
	}
	if e := structured(t, err); e.Code != exit.UsageInvalidValue || !strings.Contains(e.Message, "term 2 is empty") {
		t.Errorf("RecordedServices of a malformed selection: got %v, want usage.invalid_value for term 2", e)
	}
}

// placed is a service of a scope with its servers there.
type placed struct {
	name    string
	servers []string
}

// Spec: HST-006, CLI-007, SVC-010
func TestScope(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		servers  string
		services string
		want     []string
		placed   []placed
	}{
		{
			// Without --servers: the servers on which the services are
			// placed.
			name: "no_option", text: project,
			want: []string{"web-1", "web-2", "db-1"},
			placed: []placed{
				{name: "web", servers: []string{"web-1", "web-2"}},
				{name: "worker", servers: []string{"web-2"}},
				{name: "db", servers: []string{"db-1"}},
				{name: "web-admin", servers: []string{"web-1"}},
			},
		},
		{
			// A server that no service uses is no target.
			name: "server_without_a_service", text: example,
			want: []string{"web1", "web2", "db1"},
			placed: []placed{
				{name: "web", servers: []string{"web1", "web2"}},
				{name: "worker", servers: []string{"web2"}},
				{name: "db", servers: []string{"db1"}},
			},
		},
		{
			name: "selected_services", text: project, services: "worker,db",
			want:   []string{"web-2", "db-1"},
			placed: []placed{{name: "worker", servers: []string{"web-2"}}, {name: "db", servers: []string{"db-1"}}},
		},
		{
			// A service without a container on the targeted servers is
			// left out without an error (SVC-010).
			name: "selected_servers", text: project, servers: "web-1",
			want:   []string{"web-1"},
			placed: []placed{{name: "web", servers: []string{"web-1"}}, {name: "web-admin", servers: []string{"web-1"}}},
		},
		{
			// The servers that are both selected and used by the services.
			name: "selected_servers_and_services", text: project, servers: "all,-web-2", services: "web,worker,db",
			want:   []string{"web-1", "db-1"},
			placed: []placed{{name: "web", servers: []string{"web-1"}}, {name: "db", servers: []string{"db-1"}}},
		},
		{
			// CLI-007-3: servers in inventory order.
			name: "inventory_order", text: project, servers: "web-2,web-1",
			want: []string{"web-1", "web-2"},
			placed: []placed{
				{name: "web", servers: []string{"web-1", "web-2"}},
				{name: "worker", servers: []string{"web-2"}},
				{name: "web-admin", servers: []string{"web-1"}},
			},
		},
		{
			name: "selected_server_that_only_some_services_use", text: example, servers: "tools,web1",
			want:   []string{"web1"},
			placed: []placed{{name: "web", servers: []string{"web1"}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := load(t, tt.text, "")
			got, err := inv.Scope(values(tt.servers), values(tt.services))
			if err != nil {
				t.Fatalf("Scope(%q, %q): got error %v", tt.servers, tt.services, err)
			}
			var services []placed
			for _, service := range got.Services {
				services = append(services, placed{name: service.Name, servers: service.Servers})
			}
			if !reflect.DeepEqual(names(got.Servers), tt.want) || !reflect.DeepEqual(services, tt.placed) {
				t.Errorf("Scope(%q, %q): got the servers %v and the services %+v, want %v and %+v", tt.servers, tt.services, names(got.Servers), services, tt.want, tt.placed)
			}
			// The placement of the inventory is not changed.
			if again := load(t, tt.text, ""); !reflect.DeepEqual(inv.Services, again.Services) {
				t.Errorf("services of the inventory after Scope: got %+v, want %+v", inv.Services, again.Services)
			}
		})
	}
}

// Spec: HST-007, CLI-007
func TestScope_Refused(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		servers  string
		services string
		code     exit.Code
		contains []string
	}{
		// CLI-007-1: an unknown server; the message lists the servers.
		{name: "unknown_server", text: project, servers: "web-9", code: exit.UsageUnknownTarget, contains: []string{"web-9", "web-1, web-2 and db-1"}},
		// CLI-007-2: a service that runs on none of the selected servers.
		{
			name: "service_on_none_of_the_selected_servers", text: project, servers: "web-1", services: "worker",
			code: exit.UsageEmptySelection, contains: []string{"nothing to act on", "--servers selects web-1", "the service worker uses web-2"},
		},
		// HST-007: the selected servers and the servers that the
		// services use.
		{
			name: "servers_that_no_service_uses", text: example, servers: "tools",
			code: exit.UsageEmptySelection, contains: []string{"--servers selects tools", "the services web, worker and db use web1, web2 and db1"},
		},
		{
			name: "several_servers_and_services", text: project, servers: "web", services: "db",
			code: exit.UsageEmptySelection, contains: []string{"--servers selects web-1 and web-2", "the service db uses db-1"},
		},
		// CLI-007-6: an unknown service; the message lists the services.
		{name: "unknown_service", text: project, services: "dbb", code: exit.UsageUnknownTarget, contains: []string{"dbb", "web, worker, db and web-admin"}},
		// The selection of servers is checked first.
		{name: "unknown_server_and_service", text: project, servers: "web-9", services: "dbb", code: exit.UsageUnknownTarget, contains: []string{"web-9"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := load(t, tt.text, "").Scope(values(tt.servers), values(tt.services))
			if err == nil {
				t.Fatalf("Scope(%q, %q): got %+v, want an error", tt.servers, tt.services, got)
			}
			e := structured(t, err)
			if e.Class != exit.Usage || e.Code != tt.code {
				t.Errorf("Scope(%q, %q): got class %d and code %s, want class 2 and %s", tt.servers, tt.services, e.Class, e.Code, tt.code)
			}
			for _, part := range tt.contains {
				if !strings.Contains(e.Message, part) {
					t.Errorf("message of Scope(%q, %q): got %q, want it to contain %q", tt.servers, tt.services, e.Message, part)
				}
			}
		})
	}
}

// Spec: HST-006, HST-007
func TestScopeOf(t *testing.T) {
	inv := load(t, project, "")
	worker, _ := inv.Service("worker")
	demo, _ := inv.Service("demo")

	// The service of a command that acts on one service.
	got, err := inv.ScopeOf(nil, []Service{worker})
	if err != nil || !reflect.DeepEqual(names(got.Servers), []string{"web-2"}) || !reflect.DeepEqual(got.Services, []Service{worker}) {
		t.Errorf("ScopeOf of worker: got %+v, %v, want web-2 with worker", got, err)
	}
	got, err = inv.ScopeOf([]string{"web"}, []Service{worker})
	if err != nil || !reflect.DeepEqual(names(got.Servers), []string{"web-2"}) {
		t.Errorf("ScopeOf(web) of worker: got %+v, %v, want web-2", got, err)
	}

	// Without a service the scope holds the selected servers.
	got, err = inv.ScopeOf([]string{"web"}, nil)
	if err != nil || !reflect.DeepEqual(names(got.Servers), []string{"web-1", "web-2"}) || len(got.Services) != 0 {
		t.Errorf("ScopeOf(web) without a service: got %+v, %v, want web-1 and web-2 and no service", got, err)
	}
	got, err = inv.ScopeOf(nil, nil)
	if err != nil || !reflect.DeepEqual(names(got.Servers), []string{"web-1", "web-2", "db-1"}) {
		t.Errorf("ScopeOf without an option and a service: got %+v, %v, want the whole inventory", got, err)
	}

	for _, tt := range []struct {
		name     string
		values   []string
		services []Service
		contains string
	}{
		{name: "service_on_none_of_the_selected_servers", values: []string{"db-1"}, services: []Service{worker, demo}, contains: "the services worker and demo use web-1 and web-2"},
		{name: "services_without_a_server", services: []Service{{Name: "old"}, {Name: "older"}}, contains: "the services old and older are placed on no server"},
		{name: "service_without_a_server", services: []Service{{Name: "old", Servers: []string{"gone"}}}, contains: "the service old is placed on no server"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := inv.ScopeOf(tt.values, tt.services)
			if err == nil {
				t.Fatalf("ScopeOf(%q): got %+v, want an error", tt.values, got)
			}
			if e := structured(t, err); e.Class != exit.Usage || e.Code != exit.UsageEmptySelection || !strings.Contains(e.Message, tt.contains) {
				t.Errorf("ScopeOf(%q): got %v, want usage.empty_selection with %q", tt.values, e, tt.contains)
			}
		})
	}
}
