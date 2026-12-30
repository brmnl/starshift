package duration

import (
	"math"
	"testing"
	"time"
)

// Spec: CFG-008
func TestFormat(t *testing.T) {
	tests := []struct {
		name string
		in   time.Duration
		want string
	}{
		{name: "zero", in: 0, want: "0s"},
		{name: "seconds", in: 30 * time.Second, want: "30s"},
		{name: "minutes_and_seconds", in: 90 * time.Second, want: "1m30s"},
		{name: "minutes", in: 10 * time.Minute, want: "10m"},
		{name: "a_day", in: 24 * time.Hour, want: "24h"},
		{name: "milliseconds", in: 250 * time.Millisecond, want: "250ms"},
		{name: "every_unit", in: time.Hour + 2*time.Minute + 3*time.Second + 4*time.Millisecond, want: "1h2m3s4ms"},
		{name: "units_left_out", in: time.Hour + 4*time.Millisecond, want: "1h4ms"},
		{name: "part_below_a_millisecond", in: time.Second + 999*time.Microsecond, want: "1s"},
		{name: "only_a_part_below_a_millisecond", in: time.Microsecond, want: "0s"},
		{name: "longest_duration", in: math.MaxInt64, want: "2562047h47m16s854ms"},
		{name: "below_zero", in: -90 * time.Second, want: "-1m30s"},
		{name: "below_zero_by_less_than_a_millisecond", in: -time.Microsecond, want: "0s"},
		{name: "smallest_duration", in: math.MinInt64, want: "-2562047h47m16s854ms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Format(tt.in); got != tt.want {
				t.Errorf("Format(%d): got %q, want %q", int64(tt.in), got, tt.want)
			}
		})
	}
}

// Spec: CFG-008
func TestFormat_IsReadAsTheSameDuration(t *testing.T) {
	tests := []time.Duration{
		0, time.Millisecond, 999 * time.Millisecond, time.Second, 59 * time.Second, time.Minute, 90 * time.Minute,
		24 * time.Hour, 25*time.Hour + 61*time.Second + 5*time.Millisecond, math.MaxInt64 / time.Millisecond * time.Millisecond,
	}
	for _, d := range tests {
		t.Run(Format(d), func(t *testing.T) {
			got, err := Parse(Format(d))
			if err != nil || got != d {
				t.Errorf("Parse(Format(%d)): got %d and error %v, want %d and none", int64(d), int64(got), err, int64(d))
			}
		})
	}
}
