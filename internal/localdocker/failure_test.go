package localdocker

import "testing"

// The message of a build that failed is the failure line with which
// Buildx ends (F-1108), not the first line of its progress.
func TestFailureLine(t *testing.T) {
	progress := "#0 building with \"default\" instance using docker driver\n#4 [2/2] RUN false\n" +
		"#4 ERROR: process \"/bin/sh -c false\" did not complete successfully: exit code: 1\n------\n > [2/2] RUN false:\n------\n"
	tests := []struct {
		name, text, want string
	}{
		{"failed_build", progress + "ERROR: failed to build: failed to solve: exit code: 1\n", `"ERROR: failed to build: failed to solve: exit code: 1"`},
		{"no_error_line", "#0 building\nsomething went wrong\n\n", `"something went wrong"`},
		{"empty", "\n", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := failureLine(test.text); got != test.want {
				t.Errorf("failureLine: got %q, want %q", got, test.want)
			}
		})
	}
	buffer := &tailBuffer{limit: 8}
	_, _ = buffer.Write([]byte("0123456789"))
	_, _ = buffer.Write([]byte("ab"))
	if got := string(buffer.data); got != "456789ab" {
		t.Errorf("tailBuffer: got %q, want the last 8 bytes, \"456789ab\"", got)
	}
}
