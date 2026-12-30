package size

import (
	"errors"
	"math"
	"math/big"
	"regexp"
	"strings"
	"testing"
)

// Spec: CFG-008
func TestParse(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want int64
	}{
		{name: "bytes", in: "512B", want: 512},
		{name: "kibibytes", in: "16KiB", want: 16 << 10},
		{name: "mebibytes", in: "512MiB", want: 512 << 20},
		{name: "gibibytes", in: "2GiB", want: 2 << 30},
		{name: "tebibytes", in: "3TiB", want: 3 << 40},
		{name: "short_b", in: "512b", want: 512},
		{name: "short_k", in: "16k", want: 16 << 10},
		{name: "short_kb", in: "16kb", want: 16 << 10},
		{name: "short_m", in: "512m", want: 512 << 20},
		{name: "short_mb", in: "512mb", want: 512 << 20},
		{name: "short_g", in: "2g", want: 2 << 30},
		{name: "short_gb", in: "2gb", want: 2 << 30},
		{name: "zero", in: "0B", want: 0},
		{name: "zero_in_a_larger_unit", in: "0GiB", want: 0},
		{name: "leading_zeros", in: "007MiB", want: 7 << 20},
		{name: "number_larger_than_the_next_unit", in: "2048KiB", want: 2 << 20},
		{name: "largest_size", in: "9223372036854775807B", want: math.MaxInt64},
		{name: "largest_size_in_tebibytes", in: "8388607TiB", want: 8388607 << 40},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.in)
			if err != nil {
				t.Fatalf("Parse(%q): got error %v, want none", tt.in, err)
			}
			if got != tt.want {
				t.Errorf("Parse(%q): got %d, want %d", tt.in, got, tt.want)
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
		{name: "number_without_a_unit", in: "512", want: "the number 512 has no unit; write 512MiB, for example"},
		{name: "unit_without_a_number", in: "MiB", want: `"MiB" has no number before it`},
		{name: "unknown_unit", in: "5KB", want: `"KB" is not a unit; the units are B, KiB, MiB, GiB and TiB`},
		{name: "unit_in_lower_case", in: "5mib", want: `"mib" is not a unit`},
		{name: "short_unit_in_upper_case", in: "5M", want: `"M" is not a unit`},
		{name: "short_unit_of_tebibytes", in: "5t", want: `"t" is not a unit`},
		{name: "decimal_unit", in: "5MB", want: `"MB" is not a unit`},
		{name: "two_pairs", in: "1GiB512MiB", want: `the character "5" is not allowed`},
		{name: "negative", in: "-5MiB", want: `the character "-" is not allowed`},
		{name: "plus_sign", in: "+5MiB", want: `the character "+" is not allowed`},
		{name: "fraction", in: "1.5GiB", want: `the character "." is not allowed`},
		{name: "space_before_the_unit", in: "16 KiB", want: `the character " " is not allowed`},
		{name: "space_at_the_end", in: "16KiB ", want: `the character " " is not allowed`},
		{name: "digit_of_another_script", in: "٣MiB", want: `the character "٣" is not allowed`},
		{name: "invalid_encoding", in: "5MiB\xff", want: `the character "\xff" is not allowed`},
		{name: "too_large_in_bytes", in: "9223372036854775808B", want: "the size is too large"},
		{name: "too_large_in_tebibytes", in: "8388608TiB", want: "the size is too large"},
		{name: "too_large_in_the_number", in: "99999999999999999999KiB", want: "the size is too large"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.in)
			var syntax *SyntaxError
			if !errors.As(err, &syntax) {
				t.Fatalf("Parse(%q): got %d and error %v, want a *SyntaxError", tt.in, got, err)
			}
			if got != 0 {
				t.Errorf("Parse(%q): got %d with an error, want 0", tt.in, got)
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
func TestFormat(t *testing.T) {
	tests := []struct {
		name  string
		bytes int64
		want  string
	}{
		{name: "zero", bytes: 0, want: "0B"},
		{name: "bytes", bytes: 512, want: "512B"},
		{name: "one_byte_more_than_a_kibibyte", bytes: 1025, want: "1025B"},
		{name: "kibibytes", bytes: 16 << 10, want: "16KiB"},
		{name: "kibibytes_that_are_no_whole_mebibytes", bytes: 1536 << 10, want: "1536KiB"},
		{name: "mebibytes", bytes: 512 << 20, want: "512MiB"},
		{name: "gibibytes", bytes: 2 << 30, want: "2GiB"},
		{name: "tebibytes", bytes: 3 << 40, want: "3TiB"},
		{name: "more_than_a_thousand_tebibytes", bytes: 4096 << 40, want: "4096TiB"},
		{name: "largest_size", bytes: math.MaxInt64, want: "9223372036854775807B"},
		{name: "below_zero", bytes: -2048, want: "-2048B"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Format(tt.bytes); got != tt.want {
				t.Errorf("Format(%d): got %q, want %q", tt.bytes, got, tt.want)
			}
		})
	}
}

// Spec: CFG-008
func TestFormat_ShortUnitsAreShownInUpperCase(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: "512m", want: "512MiB"},
		{in: "512mb", want: "512MiB"},
		{in: "64k", want: "64KiB"},
		{in: "64kb", want: "64KiB"},
		{in: "2g", want: "2GiB"},
		{in: "2gb", want: "2GiB"},
		{in: "100b", want: "100B"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			bytes, err := Parse(tt.in)
			if err != nil {
				t.Fatalf("Parse(%q): got error %v, want none", tt.in, err)
			}
			if got := Format(bytes); got != tt.want {
				t.Errorf("Format of %q: got %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// Spec: CFG-008
func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"", "512MiB", "512m", "512mb", "16KiB", "16k", "16kb", "2GiB", "2g", "2gb", "3TiB", "100B", "100b", "0B",
		"512", "MiB", "5KB", "5M", "5t", "5mib", "-5MiB", "1.5GiB", "16 KiB", "007MiB", "1GiB512MiB",
		"9223372036854775807B", "9223372036854775808B", "8388607TiB", "8388608TiB", "99999999999999999999KiB",
		"٣MiB", "5MiB\xff", "\x00",
	} {
		f.Add(seed)
	}
	// The rule of the syntax, stated independently of the parser.
	syntax := regexp.MustCompile(`^([0-9]+)(B|KiB|MiB|GiB|TiB|b|k|kb|m|mb|g|gb)$`)
	lengths := map[string]int64{
		"B": 1, "KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40,
		"b": 1, "k": 1 << 10, "kb": 1 << 10, "m": 1 << 20, "mb": 1 << 20, "g": 1 << 30, "gb": 1 << 30,
	}
	f.Fuzz(func(t *testing.T, in string) {
		got, err := Parse(in)

		want, valid := new(big.Int), false
		if groups := syntax.FindStringSubmatch(in); groups != nil {
			number, ok := new(big.Int).SetString(groups[1], 10)
			if !ok {
				t.Fatalf("number of %q: got no number, want one", in)
			}
			want.Mul(number, big.NewInt(lengths[groups[2]]))
			valid = want.Cmp(big.NewInt(math.MaxInt64)) <= 0
		}

		if !valid {
			var syntaxErr *SyntaxError
			if !errors.As(err, &syntaxErr) {
				t.Fatalf("Parse(%q): got %d and error %v, want a *SyntaxError", in, got, err)
			}
			if syntaxErr.Reason == "" || syntaxErr.Value != in || got != 0 {
				t.Errorf("Parse(%q): got %d and error %+v, want 0, the value and a reason", in, got, syntaxErr)
			}
			return
		}
		if err != nil {
			t.Fatalf("Parse(%q): got error %v, want none", in, err)
		}
		if got != want.Int64() {
			t.Errorf("Parse(%q): got %d, want %d", in, got, want.Int64())
		}
		// What Format writes is read as the same size.
		again, err := Parse(Format(got))
		if err != nil || again != got {
			t.Errorf("Parse(Format(%d)): got %d and error %v, want %d and none", got, again, err, got)
		}
	})
}
