package script

import (
	"context"
	"fmt"
	"time"
)

// clockText prints the time on the clock of the server, in UTC and in
// whole seconds. It takes no value, reads nothing of the state directory
// and changes nothing. Besides the shell it starts date, in the form in
// which the script that appends to the audit log starts it.
//
// The result line, besides those of the other scripts:
//
//	time STAMP   0   the time, as 2006-01-02T15:04:05Z
const clockText = prelude + `
main() {
	local stamp
	exec </dev/null
	stamp=$(date -u +%Y-%m-%dT%H:%M:%SZ) || finish 'failed clock' 84
	case "$stamp" in
	[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]Z) ;;
	*) finish 'failed clock' 84 ;;
	esac
	finish "time $stamp" 0
}
` + epilogue

// clockForm is the form of the time in the result line of the script.
const clockForm = "2006-01-02T15:04:05Z"

// ServerClock returns the script that prints the time on the clock of a
// server.
func ServerClock() Script { return Script{name: "server-clock", text: clockText} }

// ServerTime returns the time on the clock of the server of the runner,
// in UTC and cut to the whole second. A release record and every other
// file of the state directory carry times of that clock, whoever wrote
// them (docs/spec/04-deployment-and-releases.md, REL-004).
//
// A *FailedError means that the script failed, with the stage StageClock
// when the server did not state its time, or that its answer was not
// understood. Every other error means that the script did not run to its
// end.
func ServerTime(ctx context.Context, runner Runner) (time.Time, error) {
	s := ServerClock()
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := runner.Run(ctx, s, nil)
	if err != nil {
		return time.Time{}, fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	failed := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	words, rest, ok := resultLine(out.Stdout)
	switch {
	case !ok || len(rest) != 0:
		return time.Time{}, failed
	case out.Status == statusDone && len(words) == 2 && words[0] == "time":
		at, err := time.Parse(clockForm, words[1])
		if err != nil {
			return time.Time{}, failed
		}
		return at.UTC(), nil
	case out.Status == statusFailed && len(words) == 2 && words[0] == "failed" && words[1] == StageClock:
		failed.Stage = StageClock
	}
	return time.Time{}, failed
}
