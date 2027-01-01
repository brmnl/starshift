package main

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

const recordedSums = `example.com/a v1.0.0 h1:aaaa=
example.com/a v1.0.0/go.mod h1:bbbb=
example.com/b v0.1.0/go.mod h1:cccc=
`

// Spec: SEC-031
func TestCompare(t *testing.T) {
	recorded, err := parseSums([]byte(recordedSums))
	if err != nil {
		t.Fatalf("parseSums: got error %v, want none", err)
	}
	tests := []struct {
		name   string
		change func(public map[key]string)
		want   []string
	}{
		{name: "every_checksum_confirmed", change: func(map[key]string) {}},
		{name: "further_checksum_of_the_database", change: func(public map[key]string) { public[key{"example.com/c", "v1.0.0"}] = "h1:dddd=" }},
		{
			name:   "content_that_differs",
			change: func(public map[key]string) { public[key{"example.com/a", "v1.0.0"}] = "h1:eeee=" },
			want:   []string{"example.com/a v1.0.0: recorded h1:aaaa=, the database holds h1:eeee="},
		},
		{
			name:   "line_that_was_not_checked",
			change: func(public map[key]string) { delete(public, key{"example.com/b", "v0.1.0/go.mod"}) },
			want:   []string{"example.com/b v0.1.0/go.mod: no checksum was found to compare with"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			public := maps.Clone(recorded)
			tt.change(public)
			if got := compare(recorded, public); !slices.Equal(got, tt.want) {
				t.Errorf("compare: got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseSums_Refuses(t *testing.T) {
	for name, text := range map[string]string{
		"two_fields":           "example.com/a v1.0.0\n",
		"option_as_a_module":   "-C v1.0.0 h1:aaaa=\n",
		"no_version":           "example.com/a latest h1:aaaa=\n",
		"unknown_kind_of_hash": "example.com/a v1.0.0 h2:aaaa=\n",
		"recorded_twice":       "example.com/a v1.0.0 h1:aaaa=\nexample.com/a v1.0.0 h1:bbbb=\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parseSums([]byte(text)); err == nil {
				t.Errorf("parseSums(%q): got %v, want an error", text, got)
			}
		})
	}
}

func TestAddDownloads(t *testing.T) {
	sums := map[key]string{}
	output := `{"Path": "example.com/a", "Version": "v1.0.0", "Sum": "h1:aaaa=", "GoModSum": "h1:bbbb="}
{"Path": "example.com/b", "Version": "v0.1.0", "Sum": "h1:dddd=", "GoModSum": "h1:cccc="}
`
	if err := addDownloads(sums, []byte(output)); err != nil {
		t.Fatalf("addDownloads: got error %v, want none", err)
	}
	want := map[key]string{
		{"example.com/a", "v1.0.0"}: "h1:aaaa=", {"example.com/a", "v1.0.0/go.mod"}: "h1:bbbb=",
		{"example.com/b", "v0.1.0"}: "h1:dddd=", {"example.com/b", "v0.1.0/go.mod"}: "h1:cccc=",
	}
	if !maps.Equal(sums, want) {
		t.Errorf("checksums: got %v, want %v", sums, want)
	}
	if err := addDownloads(sums, []byte(`{"Path": "example.com/a", "Error": "checksum mismatch"}`)); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("addDownloads with an error of a module: got %v, want that error", err)
	}
}

// The settings of the person who runs the check exclude no module from the
// database: each variable has a value, because the Go command reads the
// file of "go env -w" for one that is empty.
//
// Spec: SEC-031
func TestEnvironment_ExcludesNoModule(t *testing.T) {
	given := []string{"HOME=/home/operator", "GOSUMDB=off", "GONOSUMDB=*", "GOPRIVATE=*", "GOFLAGS=-insecure"}
	got := map[string]string{}
	for _, entry := range environment(given) {
		name, value, _ := strings.Cut(entry, "=")
		got[name] = value
	}
	want := map[string]string{
		"HOME": "/home/operator", "GOFLAGS": "-mod=mod", "GOWORK": "off", "GOSUMDB": "sum.golang.org",
		"GONOSUMDB": "none.invalid", "GOPRIVATE": "none.invalid", "GONOPROXY": "none.invalid", "GOINSECURE": "none.invalid",
	}
	if !maps.Equal(got, want) {
		t.Errorf("environment: got %v, want %v", got, want)
	}
}
