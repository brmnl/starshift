package inventory

import (
	"reflect"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// Spec: HST-006
func TestParse(t *testing.T) {
	tests := []struct {
		name   string
		values []string
		want   []term
	}{
		{name: "option_not_given"},
		{name: "one_name", values: []string{"web"}, want: []term{{number: 1, text: "web", operands: []string{"web"}}}},
		{
			name:   "terms_separated_by_commas",
			values: []string{"all,-db1"},
			want: []term{
				{number: 1, text: "all", operands: []string{"all"}},
				{number: 2, text: "-db1", exclusion: true, operands: []string{"db1"}},
			},
		},
		{
			name:   "option_given_several_times",
			values: []string{"web*", "db1,tools"},
			want: []term{
				{number: 1, text: "web*", operands: []string{"web*"}},
				{number: 2, text: "db1", operands: []string{"db1"}},
				{number: 3, text: "tools", operands: []string{"tools"}},
			},
		},
		{
			name:   "operands_joined_with_a_plus_sign",
			values: []string{"web+eu+w?b1", "-data+eu"},
			want: []term{
				{number: 1, text: "web+eu+w?b1", operands: []string{"web", "eu", "w?b1"}},
				{number: 2, text: "-data+eu", exclusion: true, operands: []string{"data", "eu"}},
			},
		},
		{
			name:   "name_with_hyphens",
			values: []string{"web-1,-web-2"},
			want: []term{
				{number: 1, text: "web-1", operands: []string{"web-1"}},
				{number: 2, text: "-web-2", exclusion: true, operands: []string{"web-2"}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, fault := parse(ofServers(), tt.values)
			if fault != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parse(%q): got %+v, %v, want %+v and no error", tt.values, got, fault, tt.want)
			}
			// The terms of every use give the same result as the values.
			var separated []string
			for _, value := range tt.values {
				separated = append(separated, strings.Split(value, ",")...)
			}
			if again, fault := parse(ofServers(), separated); fault != nil || !reflect.DeepEqual(again, tt.want) {
				t.Errorf("parse(%q): got %+v, %v, want %+v and no error", separated, again, fault, tt.want)
			}
		})
	}
}

// Spec: HST-007
func TestParse_Malformed(t *testing.T) {
	tests := []struct {
		name   string
		values []string
		// want holds what the message contains: the place of the fault.
		want []string
	}{
		{name: "empty_term_between_commas", values: []string{"web,,db1"}, want: []string{"term 2 is empty"}},
		{name: "empty_value", values: []string{""}, want: []string{"term 1 is empty"}},
		{name: "comma_at_the_end", values: []string{"web,"}, want: []string{"term 2 is empty"}},
		{name: "empty_term_in_a_later_use", values: []string{"web,db1", "tools", ""}, want: []string{"term 4 is empty"}},
		{name: "empty_term_of_separated_terms", values: []string{"web", "", "db1"}, want: []string{"term 2 is empty"}},
		{name: "no_operand_after_a_plus_sign", values: []string{"web+"}, want: []string{"term 1, web+, has no operand at character 5"}},
		{name: "no_operand_before_a_plus_sign", values: []string{"db1,+web"}, want: []string{"term 2, +web, has no operand at character 1"}},
		{name: "no_operand_between_plus_signs", values: []string{"web++eu"}, want: []string{"term 1, web++eu, has no operand at character 5"}},
		{name: "no_operand_after_an_exclusion_mark", values: []string{"all,-"}, want: []string{"term 2, -, names nothing to exclude"}},
		{name: "exclusion_of_an_empty_operand", values: []string{"-+web"}, want: []string{"term 1, -+web, has no operand at character 2"}},
		{name: "two_exclusion_marks", values: []string{"all,--db1"}, want: []string{"term 2, --db1, has at character 2 a - that begins no name"}},
		{name: "exclusion_mark_inside_a_term", values: []string{"web+-eu"}, want: []string{"term 1, web+-eu, has at character 5 a - that begins no name"}},
		{name: "space", values: []string{"web, db1"}, want: []string{"term 2 holds at character 1 a character that no name and no pattern holds"}},
		{name: "upper_case_letter", values: []string{"weB1"}, want: []string{"term 1 holds at character 3"}},
		{name: "character_of_several_bytes", values: []string{"wéb\x1b[31m"}, want: []string{"term 1 holds at character 2"}},
		{name: "invalid_encoding", values: []string{"ab\xff"}, want: []string{"term 1 holds at character 3"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, of := range []target{ofServers(), ofServices()} {
				terms, fault := parse(of, tt.values)
				if fault == nil {
					t.Fatalf("parse(%q): got %+v, want an error", tt.values, terms)
				}
				e := structured(t, fault)
				if e.Class != exit.Usage || e.Code != exit.UsageInvalidValue {
					t.Errorf("parse(%q): got class %d and code %s, want class 2 and usage.invalid_value", tt.values, e.Class, e.Code)
				}
				for _, part := range append(tt.want, of.option) {
					if !strings.Contains(e.Message, part) {
						t.Errorf("message: got %q, want it to contain %q", e.Message, part)
					}
				}
				// A term with a character that no term holds is not
				// repeated in the error.
				if text := describe(e); strings.Contains(text, "\x1b") || strings.Contains(text, "\xff") {
					t.Errorf("error: got %q, want it without the characters of the term", text)
				}
			}
		})
	}
}

// Spec: HST-006
func TestMatches(t *testing.T) {
	tests := []struct {
		pattern string
		name    string
		want    bool
	}{
		{pattern: "web*", name: "web1", want: true},
		{pattern: "web*", name: "web", want: true},
		{pattern: "web*", name: "db1", want: false},
		{pattern: "*", name: "web1", want: true},
		{pattern: "*1", name: "web1", want: true},
		{pattern: "*1", name: "web12", want: false},
		{pattern: "w*b*1", name: "web-eu-1", want: true},
		{pattern: "w*b*1", name: "web-eu-2", want: false},
		{pattern: "web?", name: "web1", want: true},
		{pattern: "web?", name: "web", want: false},
		{pattern: "web?", name: "web12", want: false},
		{pattern: "?", name: "a", want: true},
		{pattern: "??b?", name: "web1", want: true},
		{pattern: "*?", name: "a", want: true},
		{pattern: "a*?", name: "a", want: false},
		{pattern: "**a**", name: "banana", want: true},
		{pattern: "*a*a*a*a*", name: "banana", want: false},
		{pattern: "b*na", name: "banana", want: true},
		{pattern: "web*", name: "xweb1", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.pattern+"_"+tt.name, func(t *testing.T) {
			if got := matches(tt.pattern, tt.name); got != tt.want {
				t.Errorf("matches(%q, %q): got %t, want %t", tt.pattern, tt.name, got, tt.want)
			}
		})
	}
}

// FuzzSelection checks the parser and the evaluation of a selection: no
// value makes them panic, a selection that is accepted is written back as
// it was read, and its evaluation gives servers in the order of the
// inventory or an error with a declared code of the right class.
//
// Spec: HST-006, HST-007
func FuzzSelection(f *testing.F) {
	seeds := []string{
		"", "web", "all,-db1", "web+eu", "web*", "w?b1", "db1,web1", "web,,db1", "web+", "-db1", "web,-web",
		"all,-web3", "wbe1", "--db1", "web+-eu", "-", "+", ",", "*", "?", "-*", "all+all", "web+data", "a*b*c*d*e*f*g",
		"WEB", "web 1", "wéb", "\x00", "\xff\xfe", "web\n", "all,-all", "-all", "tools+web*", "*+?", "web1+web1,-web2+web2",
	}
	for _, seed := range seeds {
		f.Add(seed, "")
		f.Add(seed, "tools")
	}
	inv := load(f, example, "")
	order := map[string]int{}
	for place, server := range inv.Servers {
		order[server.Name] = place
	}
	f.Fuzz(func(t *testing.T, first, second string) {
		given := []string{first, second}
		for _, of := range []target{ofServers(), ofServices()} {
			terms, fault := parse(of, given)
			if fault != nil {
				if e := structured(t, fault); e.Class != exit.Usage || e.Code != exit.UsageInvalidValue {
					t.Errorf("parse(%q): got class %d and code %s, want class 2 and usage.invalid_value", given, e.Class, e.Code)
				}
				continue
			}
			if got, want := written(terms), first+","+second; got != want {
				t.Errorf("parse(%q): got the terms %q, want %q", given, got, want)
			}
			for _, parsed := range terms {
				if len(parsed.operands) == 0 {
					t.Errorf("parse(%q): got the term %q without an operand", given, parsed.text)
				}
				for _, operand := range parsed.operands {
					if operand == "" || strings.ContainsAny(operand, "+,") || operand[0] == '-' {
						t.Errorf("parse(%q): got the operand %q in the term %q", given, operand, parsed.text)
					}
				}
			}
		}

		servers, err := inv.SelectServers(given)
		if err != nil {
			e := structured(t, err)
			if e.Class != exit.Usage {
				t.Errorf("SelectServers(%q): got class %d, want 2", given, e.Class)
			}
			switch e.Code {
			case exit.UsageInvalidValue, exit.UsageUnknownTarget, exit.UsageEmptySelection:
			default:
				t.Errorf("SelectServers(%q): got the code %s, want a code of a selection", given, e.Code)
			}
			if len(servers) != 0 {
				t.Errorf("SelectServers(%q): got %v with an error, want no server", given, names(servers))
			}
		} else {
			if len(servers) == 0 {
				t.Errorf("SelectServers(%q): got no server and no error", given)
			}
			last := -1
			for _, server := range servers {
				place, known := order[server.Name]
				if !known || place <= last {
					t.Errorf("SelectServers(%q): got %v, want servers of the inventory in its order, each once", given, names(servers))
				}
				last = place
			}
		}

		selection, err := inv.SelectServices(given, []string{"old"})
		if err != nil {
			e := structured(t, err)
			if e.Class != exit.Usage && e.Code != exit.ServiceDisabled {
				t.Errorf("SelectServices(%q): got class %d and code %s, want a usage error or service.disabled", given, e.Class, e.Code)
			}
		} else if len(selection.Services)+len(selection.Undeclared) == 0 {
			t.Errorf("SelectServices(%q): got no service and no error", given)
		}
		if _, err := inv.Scope(given, nil); err != nil {
			_ = structured(t, err)
		}
	})
}
