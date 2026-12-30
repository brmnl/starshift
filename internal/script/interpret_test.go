package script

import (
	"errors"
	"strings"
	"testing"
)

// The result of a script is taken only from a result line and an exit
// status that agree. Everything else is a failure of the shell, so that
// no output of a server is mistaken for success or for a lost lock.
func TestDirectory_Interpret(t *testing.T) {
	first := Lock{File: "locks/shop/production/lock", StepFile: "locks/shop/production/step.lock", HolderFile: "projects/shop/production/holder"}
	second := Lock{File: "locks/server.lock", StepFile: "locks/server.step.lock", HolderFile: "server.holder"}
	d := Directory{Root: "/var/lib/starshift", Operation: operation, Locks: []Lock{first, second}}
	const path = "ingress/gen/7/Caddyfile"

	tests := []struct {
		name   string
		status int
		stdout string
		// want describes the error: "" for none, or the type with its
		// distinguishing fields.
		want string
	}{
		{name: "done", status: 0, stdout: "starshift done\n", want: ""},
		{name: "lock_lost_first", status: 80, stdout: "starshift lock-lost 1 holder\n", want: "lost " + first.File + " holder"},
		{name: "lock_lost_second", status: 80, stdout: "starshift lock-lost 2 free\n", want: "lost " + second.File + " free"},
		{name: "lock_lost_missing", status: 80, stdout: "starshift lock-lost 1 missing\n", want: "lost " + first.File + " missing"},
		{name: "step_lock_busy", status: 81, stdout: "starshift step-lock-busy 2\n", want: "busy " + second.StepFile},
		{name: "refused_root", status: 82, stdout: "starshift refused root\n", want: "refused /var/lib/starshift root"},
		{name: "refused_path", status: 82, stdout: "starshift refused path\n", want: "refused " + path + " path"},
		{name: "refused_locks", status: 82, stdout: "starshift refused locks\n", want: "refused " + path + " locks"},
		{name: "refused_file", status: 82, stdout: "starshift refused file\n", want: "refused " + path + " file"},
		{name: "refused_directory", status: 82, stdout: "starshift refused directory 2\n", want: "refused ingress/gen directory"},
		{name: "refused_last_directory", status: 82, stdout: "starshift refused directory 4\n", want: "refused " + path + " directory"},
		{name: "malformed", status: 83, stdout: "starshift malformed\n", want: "failed values"},
		{name: "incomplete", status: 85, stdout: "starshift incomplete\n", want: "failed content"},
		{name: "failed_flush", status: 84, stdout: "starshift failed flush\n", want: "failed flush"},
		{name: "failed_rename", status: 84, stdout: "starshift failed rename\n", want: "failed rename"},

		{name: "no_output", status: 0, stdout: "", want: "failed shell"},
		{name: "done_with_another_status", status: 1, stdout: "starshift done\n", want: "failed shell"},
		{name: "done_without_line_feed", status: 0, stdout: "starshift done", want: "failed shell"},
		{name: "done_twice", status: 0, stdout: "starshift done\nstarshift done\n", want: "failed shell"},
		{name: "done_after_other_output", status: 0, stdout: "x\nstarshift done\n", want: "failed shell"},
		{name: "done_with_more_words", status: 0, stdout: "starshift done 1\n", want: "failed shell"},
		{name: "lock_lost_with_status_zero", status: 0, stdout: "starshift lock-lost 1 free\n", want: "failed shell"},
		{name: "lock_lost_without_its_line", status: 80, stdout: "", want: "failed shell"},
		{name: "lock_lost_third_lock", status: 80, stdout: "starshift lock-lost 3 free\n", want: "failed shell"},
		{name: "lock_lost_unknown_reason", status: 80, stdout: "starshift lock-lost 1 gone\n", want: "failed shell"},
		{name: "busy_with_the_status_of_lost", status: 80, stdout: "starshift step-lock-busy 1\n", want: "failed shell"},
		{name: "busy_unknown_lock", status: 81, stdout: "starshift step-lock-busy 0\n", want: "failed shell"},
		{name: "refused_unknown_reason", status: 82, stdout: "starshift refused everything\n", want: "failed shell"},
		{name: "refused_directory_too_deep", status: 82, stdout: "starshift refused directory 5\n", want: "failed shell"},
		{name: "refused_directory_zero", status: 82, stdout: "starshift refused directory 0\n", want: "failed shell"},
		{name: "refused_directory_no_number", status: 82, stdout: "starshift refused directory x\n", want: "failed shell"},
		{name: "failed_unknown_stage", status: 84, stdout: "starshift failed everything\n", want: "failed shell"},
		{name: "syntax_error", status: 2, stdout: "", want: "failed shell"},
		{name: "command_not_found", status: 127, stdout: "", want: "failed shell"},
		{name: "end_of_main", status: 70, stdout: "", want: "failed shell"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := d.interpret(writeScript(), path, Output{Status: tt.status, Stdout: []byte(tt.stdout), Stderr: []byte("diagnostics")})
			var lost *LockLostError
			var busy *StepLockBusyError
			var refused *RefusedError
			var failed *FailedError
			got := ""
			switch {
			case err == nil:
			case errors.As(err, &lost):
				got = "lost " + lost.Lock.File + " " + lost.Reason
			case errors.As(err, &busy):
				got = "busy " + busy.Lock.StepFile
			case errors.As(err, &refused):
				got = "refused " + refused.Path + " " + refused.Reason
			case errors.As(err, &failed):
				got = "failed " + failed.Stage
				if failed.Script != "state-write" || failed.Status != tt.status || failed.Stderr != "diagnostics" {
					t.Errorf("got %+v, want the script, the status and the diagnostics", failed)
				}
			default:
				got = "another error"
			}
			if got != tt.want {
				t.Errorf("got %q (%v), want %q", got, err, tt.want)
			}
		})
	}
}

// Spec: SEC-017
func TestErrors_QuoteWhatAServerWrote(t *testing.T) {
	hostile := "a\x1b[31mb\nc\x07"
	errs := map[string]error{
		"failed":    &FailedError{Script: "state-write", Stage: StageShell, Status: 1, Stderr: hostile},
		"refused":   &RefusedError{Path: hostile, Reason: RefusedPath},
		"lock_lost": &LockLostError{Lock: Lock{File: hostile}, Reason: LostFree},
		"busy":      &StepLockBusyError{Lock: Lock{StepFile: hostile}},
	}
	for name, err := range errs {
		t.Run(name, func(t *testing.T) {
			message := err.Error()
			if strings.ContainsAny(message, "\x1b\n\x07") {
				t.Errorf("got %q, want no control character in the message", message)
			}
		})
	}
}
