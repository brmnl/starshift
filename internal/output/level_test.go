package output

import "testing"

// Spec: CLI-021
func TestLevelOf(t *testing.T) {
	tests := []struct {
		name    string
		quiet   bool
		verbose int
		want    Level
	}{
		{name: "no_option", want: Normal},
		{name: "quiet", quiet: true, want: Quiet},
		{name: "verbose_once", verbose: 1, want: Verbose},
		{name: "verbose_twice", verbose: 2, want: Debug},
		{name: "verbose_three_times", verbose: 3, want: Debug},
		{name: "quiet_and_verbose_once", quiet: true, verbose: 1, want: Quiet},
		{name: "quiet_and_verbose_twice", quiet: true, verbose: 2, want: Quiet},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := LevelOf(tt.quiet, tt.verbose); got != tt.want {
				t.Errorf("LevelOf(%t, %d): got %s, want %s", tt.quiet, tt.verbose, got, tt.want)
			}
		})
	}
}

// Spec: CLI-021
func TestLevel_Shows(t *testing.T) {
	tests := []struct {
		name     string
		category Category
		// want holds the answer for Quiet, Normal, Verbose and Debug.
		want [4]bool
	}{
		{name: "errors", category: Errors, want: [4]bool{true, true, true, true}},
		{name: "warnings", category: Warnings, want: [4]bool{true, true, true, true}},
		{name: "questions", category: Questions, want: [4]bool{true, true, true, true}},
		{name: "notices", category: Notices, want: [4]bool{false, true, true, true}},
		{name: "progress", category: ProgressLines, want: [4]bool{false, true, true, true}},
		{name: "output_of_builds_and_hooks", category: ProcessOutput, want: [4]bool{false, true, true, true}},
		{name: "steps", category: Steps, want: [4]bool{false, false, true, true}},
		{name: "commands", category: Commands, want: [4]bool{false, false, true, true}},
		{name: "diagnostics", category: Diagnostics, want: [4]bool{false, false, false, true}},
		{name: "undefined_category", category: Category(99), want: [4]bool{false, false, false, true}},
	}
	levels := [4]Level{Quiet, Normal, Verbose, Debug}
	for _, tt := range tests {
		for i, level := range levels {
			t.Run(tt.name+"/"+level.String(), func(t *testing.T) {
				if got := level.Shows(tt.category); got != tt.want[i] {
					t.Errorf("%s.Shows(%s): got %t, want %t", level, tt.name, got, tt.want[i])
				}
			})
		}
	}
}

func TestLevel_String(t *testing.T) {
	tests := []struct {
		name  string
		level Level
		want  string
	}{
		{name: "quiet", level: Quiet, want: "quiet"},
		{name: "normal", level: Normal, want: "normal"},
		{name: "zero_value", level: Level(0), want: "normal"},
		{name: "verbose", level: Verbose, want: "verbose"},
		{name: "debug", level: Debug, want: "debug"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.level.String(); got != tt.want {
				t.Errorf("Level(%d).String(): got %q, want %q", int(tt.level), got, tt.want)
			}
		})
	}
}
