package script

import (
	"context"
	"fmt"
	"strconv"
)

// memoryText prints the memory that the kernel of the server states as
// available: its estimate of what new programs can use without swapping
// (F-2909). It takes no value, reads no file of the state directory, changes
// nothing, takes no lock and starts no program besides the shell.
//
// The result lines, besides those of the other scripts:
//
//	memory NUMBER    0   the available memory in units of 1024 bytes
//	failed memory   84   /proc/meminfo cannot be read or does not state it
const memoryText = prelude + `
main() {
	local key value rest
	exec </dev/null
	[[ -r /proc/meminfo ]] || finish 'failed memory' 84
	while read -r key value rest; do
		if [[ $key == MemAvailable: ]]; then
			case "$value" in
			'' | *[!0-9]* | 0?* | ????????????????*) finish 'failed memory' 84 ;;
			esac
			finish "memory $value" 0
		fi
	done </proc/meminfo
	finish 'failed memory' 84
}
` + epilogue

// StageMemory means that the server did not state its available memory.
// Nothing was changed.
const StageMemory = "memory"

// ServerMemory returns the script that prints the available memory of a
// server.
func ServerMemory() Script { return Script{name: "server-memory", text: memoryText} }

// ReadMemory returns the memory that the server of the runner states as
// available, in kibibytes (docs/spec/08-services.md, SVC-037). Nothing on the
// server changes.
//
// A *FailedError means that the script failed, with the stage StageMemory when
// the server did not state the memory, or that its answer was not understood.
// Every other error means that the script did not run to its end.
func ReadMemory(ctx context.Context, runner Runner) (int64, error) {
	s := ServerMemory()
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := runner.Run(ctx, s, nil)
	if err != nil {
		return 0, fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	failed := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	words, rest, ok := resultLine(out.Stdout)
	switch {
	case !ok || len(rest) != 0:
	case out.Status == statusDone && len(words) == 2 && words[0] == "memory":
		if _, plain := numberOf(words[1]); !plain {
			return 0, failed
		}
		available, err := strconv.ParseInt(words[1], 10, 64)
		if err != nil {
			return 0, failed
		}
		return available, nil
	case out.Status == statusFailed && len(words) == 2 && words[0] == "failed" && words[1] == StageMemory:
		failed.Stage = StageMemory
	}
	return 0, failed
}
