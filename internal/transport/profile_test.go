package transport

import (
	"slices"
	"testing"
)

// Spec: HST-010
func TestParseProfile(t *testing.T) {
	tests := []struct {
		name string
		text string
		want Profile
		ok   bool
	}{
		{name: "operator", text: "operator", want: ProfileOperator, ok: true},
		{name: "isolated", text: "isolated", want: ProfileIsolated, ok: true},
		{name: "another_word", text: "private"},
		{name: "empty", text: ""},
		{name: "upper_case", text: "Operator"},
		{name: "abbreviated", text: "iso"},
		{name: "surrounding_space", text: " isolated"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := ParseProfile(test.text)
			if got != test.want || ok != test.ok {
				t.Errorf("ParseProfile(%q): got %v, %t, want %v, %t", test.text, got, ok, test.want, test.ok)
			}
			if ok && got.String() != test.text {
				t.Errorf("name of the profile: got %q, want %q", got.String(), test.text)
			}
		})
	}
}

// Spec: HST-010
func TestProfileNames(t *testing.T) {
	got := ProfileNames()
	if want := []string{"operator", "isolated"}; !slices.Equal(got, want) {
		t.Errorf("ProfileNames: got %q, want %q, the default first", got, want)
	}
	for _, name := range got {
		if _, ok := ParseProfile(name); !ok {
			t.Errorf("ParseProfile(%q): got no profile, want one for every listed name", name)
		}
	}
	if got := Profile(0).String(); got != "unknown" {
		t.Errorf("name of no profile: got %q, want %q", got, "unknown")
	}
}
