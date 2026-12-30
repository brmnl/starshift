package inventory

import (
	"reflect"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// Spec: HST-006
func TestSelectServers(t *testing.T) {
	tests := []struct {
		name string
		text string
		// line holds the uses of --servers, separated by a space.
		line string
		want []string
	}{
		// HST-006-1 to HST-006-5.
		{name: "group", text: example, line: "web", want: []string{"web1", "web2"}},
		{name: "all_without_an_exclusion", text: example, line: "all,-db1", want: []string{"web1", "web2", "tools"}},
		{name: "operands_joined_with_a_plus_sign", text: regions, line: "web+eu", want: []string{"web1"}},
		{name: "pattern_and_a_second_use_of_the_option", text: example, line: "web* db1", want: []string{"web1", "web2", "db1"}},
		{name: "inventory_order_whatever_the_order_of_the_terms", text: example, line: "db1,web1", want: []string{"web1", "db1"}},

		{name: "option_not_given", text: example, line: "", want: []string{"web1", "web2", "db1", "tools"}},
		{name: "server", text: example, line: "tools", want: []string{"tools"}},
		{name: "all", text: example, line: "all", want: []string{"web1", "web2", "db1", "tools"}},
		{name: "pattern_with_a_question_mark", text: example, line: "???1", want: []string{"web1"}},
		{name: "pattern_for_every_server", text: example, line: "*", want: []string{"web1", "web2", "db1", "tools"}},
		{name: "several_patterns", text: example, line: "t*,d*", want: []string{"db1", "tools"}},
		{name: "server_selected_by_several_terms", text: example, line: "web1,web,web*,all", want: []string{"web1", "web2", "db1", "tools"}},
		{name: "exclusion_before_the_other_terms", text: example, line: "-web,all", want: []string{"db1", "tools"}},
		{name: "exclusion_in_another_use_of_the_option", text: example, line: "all -tools -data", want: []string{"web1", "web2"}},
		{name: "exclusion_of_a_pattern", text: example, line: "all,-web?", want: []string{"db1", "tools"}},
		{name: "exclusion_of_joined_operands", text: regions, line: "all,-web+eu", want: []string{"web2", "db1"}},
		{name: "exclusion_of_a_server_that_is_not_selected", text: example, line: "web,-db1", want: []string{"web1", "web2"}},
		{name: "three_operands", text: regions, line: "all+eu+d*", want: []string{"db1"}},
		{name: "operand_with_a_server_and_a_group", text: regions, line: "web1+eu,web2+ap", want: []string{"web1", "web2"}},
		{name: "repeated_term", text: example, line: "web,web", want: []string{"web1", "web2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := load(t, tt.text, "")
			got, err := inv.SelectServers(values(tt.line))
			if err != nil || !reflect.DeepEqual(names(got), tt.want) {
				t.Fatalf("SelectServers(%q): got %v, %v, want %v and no error", tt.line, names(got), err, tt.want)
			}
			// A selected server is the server of the inventory.
			for _, server := range got {
				if of, _ := inv.Server(server.Name); !reflect.DeepEqual(server, of) {
					t.Errorf("SelectServers(%q): got %+v, want the server of the inventory %+v", tt.line, server, of)
				}
			}
		})
	}
}

// selectionError is a selection with the error that it is refused with.
type selectionError struct {
	name string
	text string
	// line holds the uses of the option, separated by a space.
	line string
	code exit.Code
	// contains holds what the message contains.
	contains []string
}

// The selections of servers that are refused, with what the message of
// each contains.
func refusedServers() []selectionError {
	return []selectionError{
		// HST-007-1: the operand, and the server and group names that exist.
		{
			name: "name_of_no_server_and_no_group", text: example, line: "wbe1", code: exit.UsageUnknownTarget,
			contains: []string{"wbe1", "web1, web2, db1 and tools", "web and data"},
		},
		// HST-007-2: the rules apply to exclusions as well.
		{name: "exclusion_of_an_unknown_name", text: example, line: "all,-web3", code: exit.UsageUnknownTarget, contains: []string{"web3", "web1, web2, db1 and tools"}},
		// HST-007-3: that one term must select servers, and the form.
		{name: "only_an_exclusion", text: example, line: "-db1", code: exit.UsageEmptySelection, contains: []string{"one term must select servers", "all,-db1"}},
		// HST-007-4: the selection is empty.
		{name: "exclusion_of_everything_selected", text: example, line: "web,-web", code: exit.UsageEmptySelection, contains: []string{"web,-web", "is empty", "-web removes"}},

		{name: "unknown_operand_of_joined_operands", text: example, line: "web+nosuch", code: exit.UsageUnknownTarget, contains: []string{"nosuch"}},
		{name: "inventory_without_a_group", text: single, line: "web2", code: exit.UsageUnknownTarget, contains: []string{"web2", "the server web1", "no group"}},
		{name: "pattern_that_matches_no_server", text: example, line: "web,db?9", code: exit.UsageUnknownTarget, contains: []string{"db?9", "matches no server"}},
		{name: "pattern_that_matches_a_group_only", text: example, line: "dat*", code: exit.UsageUnknownTarget, contains: []string{"dat*", "matches no server"}},
		{name: "exclusion_of_a_pattern_that_matches_no_server", text: example, line: "all,-x*", code: exit.UsageUnknownTarget, contains: []string{"x*", "matches no server"}},
		{name: "only_exclusions", text: example, line: "-db1 -web*", code: exit.UsageEmptySelection, contains: []string{"only exclusions", "all,-db1,-web*"}},
		{name: "several_exclusions_of_everything_selected", text: example, line: "web,db1,-web,-data", code: exit.UsageEmptySelection, contains: []string{"-web and -data remove"}},
		{name: "exclusion_of_all", text: example, line: "all,-all", code: exit.UsageEmptySelection, contains: []string{"all,-all", "is empty"}},
		// The term that produced no server.
		{name: "joined_operands_that_share_no_server", text: example, line: "tools,web+data", code: exit.UsageEmptySelection, contains: []string{"term 2 of --servers, web+data,", "selects no server"}},
		{name: "excluded_operands_that_share_no_server", text: example, line: "all,-web+data", code: exit.UsageEmptySelection, contains: []string{"term 2 of --servers, -web+data,", "selects no server"}},
		// The position of the fault.
		{name: "empty_term", text: example, line: "web,,db1", code: exit.UsageInvalidValue, contains: []string{"term 2 is empty"}},
		{name: "operand_missing", text: example, line: "web+", code: exit.UsageInvalidValue, contains: []string{"term 1, web+,", "character 5"}},
		{name: "fault_after_an_unknown_name", text: example, line: "nosuch,web+", code: exit.UsageInvalidValue, contains: []string{"term 2, web+,"}},
	}
}

// Spec: HST-007
func TestSelectServers_Refused(t *testing.T) {
	for _, tt := range refusedServers() {
		t.Run(tt.name, func(t *testing.T) {
			inv := load(t, tt.text, "")
			got, err := inv.SelectServers(values(tt.line))
			if err == nil {
				t.Fatalf("SelectServers(%q): got %v, want an error", tt.line, names(got))
			}
			e := structured(t, err)
			if e.Class != exit.Usage || e.Code != tt.code {
				t.Errorf("SelectServers(%q): got class %d and code %s, want class 2 and %s", tt.line, e.Class, e.Code, tt.code)
			}
			for _, part := range append(tt.contains, "--servers") {
				if !strings.Contains(e.Message, part) {
					t.Errorf("message of SelectServers(%q): got %q, want it to contain %q", tt.line, e.Message, part)
				}
			}
			if !strings.Contains(e.Observed, "no server was contacted") {
				t.Errorf("observed state: got %q, want that no server was contacted", e.Observed)
			}
			// Every function that takes the option refuses it alike.
			for name, other := range map[string]func() error{
				"OneServer":       func() error { _, err := inv.OneServer(values(tt.line)); return err },
				"ExplicitServers": func() error { _, err := inv.ExplicitServers(values(tt.line)); return err },
				"Scope":           func() error { _, err := inv.Scope(values(tt.line), nil); return err },
				"ScopeOf":         func() error { _, err := inv.ScopeOf(values(tt.line), inv.Services); return err },
			} {
				if again := other(); again == nil || !reflect.DeepEqual(structured(t, again), e) {
					t.Errorf("%s(%q): got %v, want the error of SelectServers", name, tt.line, again)
				}
			}
		})
	}
}

// Spec: HST-008
func TestOneServer(t *testing.T) {
	tests := []struct {
		name string
		text string
		line string
		want string
		// code and contains state the error, for a selection that is
		// refused.
		code     exit.Code
		contains []string
	}{
		// HST-008-1: a selection of several is refused, listing them.
		{name: "selection_of_several", text: example, line: "web", code: exit.UsageInvalidValue, contains: []string{"exactly one server", "--servers selects 2", "web1 and web2"}},
		// HST-008-2: the option may be omitted when the inventory holds
		// one server.
		{name: "option_omitted_for_one_server", text: single, line: "", want: "web1"},
		{name: "option_omitted_for_several_servers", text: example, line: "", code: exit.UsageInvalidValue, contains: []string{"exactly one server", "needs --servers", "web1, web2, db1 and tools"}},
		{name: "one_server", text: example, line: "db1", want: "db1"},
		{name: "group_of_one_server", text: example, line: "data", want: "db1"},
		{name: "selection_that_leaves_one_server", text: example, line: "web,-web1", want: "web2"},
		{name: "all_of_an_inventory_with_one_server", text: single, line: "all", want: "web1"},
		{name: "all_of_several", text: example, line: "all", code: exit.UsageInvalidValue, contains: []string{"--servers selects 4", "web1, web2, db1 and tools"}},
		{name: "unknown_name", text: example, line: "web9", code: exit.UsageUnknownTarget, contains: []string{"web9"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := load(t, tt.text, "").OneServer(values(tt.line))
			if tt.code == "" {
				if err != nil || got.Name != tt.want {
					t.Errorf("OneServer(%q): got %q, %v, want %q and no error", tt.line, got.Name, err, tt.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("OneServer(%q): got %q, want an error", tt.line, got.Name)
			}
			e := structured(t, err)
			if e.Class != exit.Usage || e.Code != tt.code {
				t.Errorf("OneServer(%q): got class %d and code %s, want class 2 and %s", tt.line, e.Class, e.Code, tt.code)
			}
			for _, part := range tt.contains {
				if !strings.Contains(e.Message, part) {
					t.Errorf("message of OneServer(%q): got %q, want it to contain %q", tt.line, e.Message, part)
				}
			}
		})
	}
}

// Spec: HST-008
func TestExplicitServers(t *testing.T) {
	tests := []struct {
		name string
		text string
		line string
		want []string
		// contains states the message, for a command that is refused.
		contains []string
	}{
		// HST-008-3: with more than one server in the inventory only
		// with the option; the error names "--servers all".
		{name: "option_omitted_for_several_servers", text: example, line: "", contains: []string{"needs --servers", "holds 4 servers", "--servers all selects every server"}},
		{name: "option_omitted_for_one_server", text: single, line: "", want: []string{"web1"}},
		{name: "all", text: example, line: "all", want: []string{"web1", "web2", "db1", "tools"}},
		{name: "several_servers", text: example, line: "web,tools", want: []string{"web1", "web2", "tools"}},
		{name: "one_server", text: example, line: "db1", want: []string{"db1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := load(t, tt.text, "").ExplicitServers(values(tt.line))
			if tt.contains == nil {
				if err != nil || !reflect.DeepEqual(names(got), tt.want) {
					t.Errorf("ExplicitServers(%q): got %v, %v, want %v and no error", tt.line, names(got), err, tt.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("ExplicitServers(%q): got %v, want an error", tt.line, names(got))
			}
			e := structured(t, err)
			if e.Class != exit.Usage || e.Code != exit.UsageInvalidValue {
				t.Errorf("ExplicitServers(%q): got class %d and code %s, want class 2 and usage.invalid_value", tt.line, e.Class, e.Code)
			}
			for _, part := range tt.contains {
				if !strings.Contains(e.Message, part) {
					t.Errorf("message of ExplicitServers(%q): got %q, want it to contain %q", tt.line, e.Message, part)
				}
			}
		})
	}
}

// Spec: HST-005, HST-008
func TestShow(t *testing.T) {
	inv := load(t, strings.Replace(example, "web2: {host: 203.0.113.11, user: deploy,", "web2: {host: 203.0.113.11, user: root,", 1), "")
	tests := []struct {
		name     string
		line     string
		accounts map[string]string
		want     []Shown
		text     string
	}{
		{
			// A command that contacts no server shows the account of the
			// configuration, or states that the SSH configuration
			// determines it.
			name: "accounts_of_the_configuration",
			line: "all",
			want: []Shown{
				{Server: "web1", Host: "203.0.113.10", Account: "deploy"},
				{Server: "web2", Host: "203.0.113.11", Account: "root"},
				{Server: "db1", Host: "2001:db8::20", Account: "deploy"},
				{Server: "tools", Host: "198.51.100.7"},
			},
			text: "web1 (deploy@203.0.113.10)\nweb2 (root@203.0.113.11)\ndb1 (deploy@2001:db8::20)\ntools (198.51.100.7, account from the SSH configuration)\n",
		},
		{
			// HST-008-4: the servers of the selection, each with its
			// effective account.
			name:     "effective_accounts",
			line:     "web,tools",
			accounts: map[string]string{"web1": "deploy", "tools": "ops", "db1": "postgres"},
			want: []Shown{
				{Server: "web1", Host: "203.0.113.10", Account: "deploy"},
				{Server: "web2", Host: "203.0.113.11", Account: "root"},
				{Server: "tools", Host: "198.51.100.7", Account: "ops"},
			},
			text: "web1 (deploy@203.0.113.10)\nweb2 (root@203.0.113.11)\ntools (ops@198.51.100.7)\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			servers, err := inv.SelectServers(values(tt.line))
			if err != nil {
				t.Fatalf("SelectServers(%q): got error %v", tt.line, err)
			}
			got := Show(servers, tt.accounts)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Show: got %+v, want %+v", got, tt.want)
			}
			var text strings.Builder
			for _, shown := range got {
				text.WriteString(shown.String() + "\n")
			}
			if text.String() != tt.text {
				t.Errorf("text of Show:\n got %q\nwant %q", text.String(), tt.text)
			}
		})
	}
	if got := Show(nil, nil); len(got) != 0 {
		t.Errorf("Show of no server: got %+v, want none", got)
	}
}
