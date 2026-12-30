package duration

import (
	"errors"
	"math"
	"math/big"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Spec: CFG-008
func TestParse(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want time.Duration
	}{
		{name: "seconds", in: "30s", want: 30 * time.Second},
		{name: "minutes", in: "10m", want: 10 * time.Minute},
		{name: "hours", in: "1h", want: time.Hour},
		{name: "milliseconds", in: "250ms", want: 250 * time.Millisecond},
		{name: "two_pairs", in: "1m30s", want: 90 * time.Second},
		{name: "every_unit", in: "1h2m3s4ms", want: time.Hour + 2*time.Minute + 3*time.Second + 4*time.Millisecond},
		{name: "units_left_out", in: "1h4ms", want: time.Hour + 4*time.Millisecond},
		{name: "zero", in: "0s", want: 0},
		{name: "zero_in_two_pairs", in: "0h0m", want: 0},
		{name: "number_larger_than_the_next_unit", in: "90m", want: 90 * time.Minute},
		{name: "leading_zeros", in: "007s", want: 7 * time.Second},
		{name: "longest_duration", in: "9223372036854ms", want: 9223372036854 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.in)
			if err != nil {
				t.Fatalf("Parse(%q): got error %v, want none", tt.in, err)
			}
			if got != tt.want {
				t.Errorf("Parse(%q): got %s, want %s", tt.in, got, tt.want)
			}
		})
	}
}

// Spec: CFG-008
func TestParse_Rejected(t *testing.T) {
	tests := []struct {
		name string
		in   string
		// want is a part of the reason.
		want string
	}{
		{name: "empty", in: "", want: "the value is empty"},
		{name: "number_without_a_unit", in: "30", want: "the number 30 has no unit; write 30s, for example"},
		{name: "last_number_without_a_unit", in: "1m30", want: "the number 30 has no unit; write 1m30s, for example"},
		{name: "last_number_after_seconds_without_a_unit", in: "30s15", want: "the number 15 has no unit; write 30s15ms, for example"},
		{name: "last_number_after_milliseconds_without_a_unit", in: "5ms3", want: "the number 3 has no unit"},
		{name: "units_in_ascending_order", in: "30s1m", want: "the units are not in descending order"},
		{name: "milliseconds_before_seconds", in: "5ms1s", want: "the units are not in descending order"},
		{name: "unit_twice", in: "1m2m", want: `the unit "m" is given more than once`},
		{name: "unknown_unit", in: "5d", want: `"d" is not a unit; the units are h, m, s and ms`},
		{name: "unit_in_upper_case", in: "5S", want: `"S" is not a unit`},
		{name: "unit_of_another_notation", in: "5sec", want: `"sec" is not a unit`},
		{name: "unit_without_a_number", in: "s", want: `"s" has no number before it`},
		{name: "unit_without_a_number_after_a_pair", in: "1hm", want: `"hm" is not a unit`},
		{name: "negative", in: "-5s", want: `the character "-" is not allowed`},
		{name: "plus_sign", in: "+5s", want: `the character "+" is not allowed`},
		{name: "fraction", in: "1.5h", want: `the character "." is not allowed`},
		{name: "space_between_pairs", in: "1m 30s", want: `the character " " is not allowed`},
		{name: "space_before_the_unit", in: "30 s", want: `the character " " is not allowed`},
		{name: "space_at_the_end", in: "30s ", want: `the character " " is not allowed`},
		{name: "digit_of_another_script", in: "٣s", want: `the character "٣" is not allowed`},
		{name: "invalid_encoding", in: "5s\xff", want: `the character "\xff" is not allowed`},
		{name: "too_long_in_hours", in: "2562048h", want: "the duration is too long"},
		{name: "too_long_in_the_sum", in: "2562047h60m", want: "the duration is too long"},
		{name: "too_long_in_the_number", in: "99999999999999999999s", want: "the duration is too long"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.in)
			var syntax *SyntaxError
			if !errors.As(err, &syntax) {
				t.Fatalf("Parse(%q): got %s and error %v, want a *SyntaxError", tt.in, got, err)
			}
			if got != 0 {
				t.Errorf("Parse(%q): got %s with an error, want 0", tt.in, got)
			}
			if syntax.Value != tt.in {
				t.Errorf("value of the error: got %q, want %q", syntax.Value, tt.in)
			}
			if !strings.Contains(syntax.Reason, tt.want) {
				t.Errorf("reason: got %q, want it to contain %q", syntax.Reason, tt.want)
			}
			if !strings.Contains(err.Error(), syntax.Reason) {
				t.Errorf("Error(): got %q, want it to contain the reason %q", err.Error(), syntax.Reason)
			}
		})
	}
}

// Spec: CFG-008
func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"", "30s", "10m", "1h", "1m30s", "1h2m3s4ms", "0s", "30", "30s1m", "1m2m", "5d", "s", "-5s", "1.5h",
		"1m 30s", "007s", "9223372036854ms", "9223372036855ms", "2562047h60m", "99999999999999999999s", "5ms1s",
		"5S", "٣s", "5s\xff", "1hm", "ms", "0ms0", "1h1h", "\x00",
	} {
		f.Add(seed)
	}
	// The rule of the syntax, stated independently of the parser.
	syntax := regexp.MustCompile(`^([0-9]+h)?([0-9]+m)?([0-9]+s)?([0-9]+ms)?$`)
	lengths := []int64{int64(time.Hour), int64(time.Minute), int64(time.Second), int64(time.Millisecond)}
	f.Fuzz(func(t *testing.T, in string) {
		got, err := Parse(in)

		want, valid := new(big.Int), false
		if groups := syntax.FindStringSubmatch(in); groups != nil && in != "" {
			for i, group := range groups[1:] {
				if group == "" {
					continue
				}
				number, ok := new(big.Int).SetString(strings.TrimRight(group, "hms"), 10)
				if !ok {
					t.Fatalf("number of %q: got no number, want one", group)
				}
				want.Add(want, number.Mul(number, big.NewInt(lengths[i])))
			}
			valid = want.Cmp(big.NewInt(math.MaxInt64)) <= 0
		}

		if !valid {
			var syntaxErr *SyntaxError
			if !errors.As(err, &syntaxErr) {
				t.Fatalf("Parse(%q): got %s and error %v, want a *SyntaxError", in, got, err)
			}
			if syntaxErr.Reason == "" || syntaxErr.Value != in || got != 0 {
				t.Errorf("Parse(%q): got %s and error %+v, want 0, the value and a reason", in, got, syntaxErr)
			}
			return
		}
		if err != nil {
			t.Fatalf("Parse(%q): got error %v, want none", in, err)
		}
		if int64(got) != want.Int64() {
			t.Errorf("Parse(%q): got %d, want %d", in, int64(got), want.Int64())
		}
	})
}
