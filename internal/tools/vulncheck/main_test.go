package main

import (
	"strings"
	"testing"
)

const stream = `{"config":{"scanner_name":"govulncheck"}}
{"osv":{"id":"GO-2026-0001"}}
{"finding":{"osv":"GO-2026-0001","fixed_version":"v1.2.0","trace":[{"module":"example.com/a","version":"v1.1.0"}]}}
{"finding":{"osv":"GO-2026-0001","fixed_version":"v1.2.0","trace":[{"module":"example.com/a","version":"v1.1.0","package":"example.com/a","function":"Parse"},{"module":"example.com/main","function":"main"}]}}
{"finding":{"osv":"GO-2026-0002","trace":[{"module":"example.com/b","version":"v0.3.0","package":"example.com/b","function":"Read"}]}}
{"finding":{"osv":"GO-2026-0003","fixed_version":"v2.0.1","trace":[{"module":"example.com/c","version":"v2.0.0","package":"example.com/c"}]}}
`

func TestParseFindings(t *testing.T) {
	found, err := parseFindings(strings.NewReader(stream))
	if err != nil {
		t.Fatalf("parseFindings: %v", err)
	}
	want := []finding{
		{id: "GO-2026-0001", module: "example.com/a", version: "v1.1.0", fixed: "v1.2.0"},
		{id: "GO-2026-0002", module: "example.com/b", version: "v0.3.0"},
	}
	if len(found) != len(want) {
		t.Fatalf("findings: got %+v, want the two that reach a function", found)
	}
	for i := range want {
		if found[i] != want[i] {
			t.Errorf("finding %d: got %+v, want %+v", i, found[i], want[i])
		}
	}
}

func TestParseFindings_Refusals(t *testing.T) {
	for name, input := range map[string]string{
		"no_json":       "not json",
		"cut_short":     `{"finding":{"osv":"GO-2026-0001"`,
		"odd_identifer": `{"finding":{"osv":"CVE-1","trace":[{"module":"m","function":"f"}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if found, err := parseFindings(strings.NewReader(input)); err == nil {
				t.Errorf("parseFindings: got %+v and no error, want an error", found)
			}
		})
	}
}

func TestParseAccepted(t *testing.T) {
	entries, err := parseAccepted([]byte("# a comment\n\nGO-2026-0001 2026-12-31 comes with the server\n  GO-2026-0002\t2026-12-31 no fixed version\n"))
	if err != nil {
		t.Fatalf("parseAccepted: %v", err)
	}
	want := []accepted{
		{id: "GO-2026-0001", date: "2026-12-31", reason: "comes with the server"},
		{id: "GO-2026-0002", date: "2026-12-31", reason: "no fixed version"},
	}
	if len(entries) != len(want) || entries[0] != want[0] || entries[1] != want[1] {
		t.Errorf("entries: got %+v, want %+v", entries, want)
	}
	for name, input := range map[string]string{
		"no_reason":    "GO-2026-0001 2026-12-31\n",
		"no_date":      "GO-2026-0001 a reason without a date\n",
		"wrong_date":   "GO-2026-0001 2026-13-41 a reason\n",
		"no_identifer": "CVE-2026-1 2026-12-31 a reason\n",
		"twice":        "GO-2026-0001 2026-12-31 a\nGO-2026-0001 2026-12-31 b\n",
	} {
		t.Run(name, func(t *testing.T) {
			if entries, err := parseAccepted([]byte(input)); err == nil {
				t.Errorf("parseAccepted: got %+v and no error, want an error", entries)
			}
		})
	}
}

func TestCompare(t *testing.T) {
	found := []finding{
		{id: "GO-2026-0001", module: "example.com/a", version: "v1.1.0", fixed: "v1.2.0"},
		{id: "GO-2026-0002", module: "example.com/b", version: "v0.3.0"},
	}
	one := accepted{id: "GO-2026-0001", date: "2026-12-31", reason: "first"}
	two := accepted{id: "GO-2026-0002", date: "2026-12-31", reason: "second"}
	three := accepted{id: "GO-2026-0003", date: "2026-12-31", reason: "third"}
	tests := []struct {
		name    string
		entries []accepted
		found   []finding
		want    string
	}{
		{name: "all_accepted", entries: []accepted{one, two}, found: found},
		{name: "nothing_found_nothing_listed"},
		{name: "one_not_listed", entries: []accepted{one}, found: found, want: "GO-2026-0002 in example.com/b v0.3.0 (no fixed version)"},
		{name: "one_no_longer_reported", entries: []accepted{one, two, three}, found: found, want: "remove them: GO-2026-0003"},
		{name: "list_without_findings", entries: []accepted{one}, want: "remove them: GO-2026-0001"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := compare("caddy", "list.txt", tt.entries, tt.found)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("compare: got the error %v, want none", err)
				}
				if !strings.Contains(out, "all accepted in list.txt") {
					t.Errorf("output: got %q, want the closing line", out)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("compare: got the error %v, want one that holds %q", err, tt.want)
			}
		})
	}
}
