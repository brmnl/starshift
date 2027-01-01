package script

import (
	"context"
	"fmt"
	"strconv"
)

// spaceText is the part of a script that reads the free space of a file
// system with df, in the one form that the fixed scripts use
// (docs/spec/02-servers-and-ssh.md, HST-037; docs/design/assumptions.md,
// F-972). The script of the free space and the survey share it.
const spaceText = `
# free_space prints the space that is free for an account that is not
# root on the file system that holds the path $1, in units of 1024 bytes.
# df answers with a heading and one line that holds the number. The
# function returns 1 where df is missing, fails or answers in another
# form.
free_space() {
	local answer heading number
	answer=$(df -k --output=avail -- "$1" 2>/dev/null) || return 1
	heading=${answer%%$'\n'*}
	number=${answer#*$'\n'}
	heading=${heading// /}
	number=${number// /}
	if [[ $heading != Avail ]]; then
		return 1
	fi
	case "$number" in
	'' | *[!0-9]* | 0?* | ????????????????*) return 1 ;;
	esac
	printf '%s' "$number"
}
`

// spaceScriptText prints the space that is free on the file system that
// holds a path of the server. Value: the path, absolute. It reads nothing
// of the state directory, changes nothing and takes no lock. Besides the
// shell it starts df, once.
//
// The result lines, besides those of the other scripts:
//
//	space NUMBER    0   the free space in units of 1024 bytes
//	failed space   84   df is missing, failed or answered in another form
const spaceScriptText = prelude + spaceText + `
main() {
	local path free
	read_value path
	exec </dev/null
	case "$path" in
	/*) ;;
	*) finish malformed 83 ;;
	esac
	free=$(free_space "$path") || finish 'failed space' 84
	finish "space $free" 0
}
` + epilogue

// StageSpace means that the free space of a file system could not be
// read: df is missing, failed or answered in another form. Nothing was
// changed.
const StageSpace = "space"

// ServerSpace returns the script that prints the free space of a file
// system of a server.
func ServerSpace() Script { return Script{name: "server-space", text: spaceScriptText} }

// ReadSpace returns the space that is free on the file system that holds
// path on the server of the runner, in kibibytes, for an account that is
// not root. path is absolute; it comes from the engine of the server and
// reaches df as one operand. Nothing on the server changes.
//
// A *FailedError means that the script failed, with the stage StageSpace
// when the server did not state the space, or that its answer was not
// understood. Every other error means that the script did not run to its
// end.
func ReadSpace(ctx context.Context, runner Runner, path string) (int64, error) {
	s := ServerSpace()
	values, err := frame(path)
	if err != nil || path == "" {
		return 0, &ValueError{Name: "value"}
	}
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := runner.Run(ctx, s, values)
	if err != nil {
		return 0, fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	failed := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	words, rest, ok := resultLine(out.Stdout)
	switch {
	case !ok || len(rest) != 0:
		return 0, failed
	case out.Status == statusDone && len(words) == 2 && words[0] == "space":
		if _, plain := numberOf(words[1]); !plain {
			return 0, failed
		}
		free, err := strconv.ParseInt(words[1], 10, 64)
		if err != nil {
			return 0, failed
		}
		return free, nil
	case out.Status == statusMalformed && len(words) == 1 && words[0] == "malformed":
		failed.Stage = StageValues
	case out.Status == statusFailed && len(words) == 2 && words[0] == "failed" && words[1] == StageSpace:
		failed.Stage = StageSpace
	}
	return 0, failed
}
