package script

import (
	"context"
	"errors"
	"fmt"
	"strconv"
)

// tailText writes one kept log tail without the check of a lock. Values:
// state directory, path, size of the content in bytes; then the content,
// as exactly that many bytes.
//
// It is the exception to the check of every file change for a run of a
// task, which holds no lock of the project and environment while it
// waits and when it stops its container (docs/design/design.md, sections
// 3.2 and 9.1). What the script may write is therefore narrow: a file
// with the ending ".log" directly in the directory logs of one project
// and environment, and nothing else. It creates no directory: a
// directory logs that does not exist is refused, and the tail is not
// kept. The file is written as every state file is: to a temporary file
// beside it, which is flushed and renamed over it, followed by a flush of
// the directory.
//
// The script takes no step lock either. A file below logs is no state
// that an operation decides by: the retention of a holder of the lock
// deletes the oldest tails and reads none, and the name of a temporary
// file starts with a dot, which no listing returns.
const tailText = prelude + fileChecks + `
main() {
	local root path size slashes target directory temporary written
	read_value root
	read_value path
	read_value size
	check_path "$path" 'refused path' 82
	# The path has five components: projects, the project, the environment,
	# logs and the file. No component is empty or starts with a dot.
	slashes=${path//[!\/]/}
	if [[ ${#slashes} -ne 4 ]]; then
		finish 'refused path' 82
	fi
	case "$path" in
	projects/*/*/logs/*.log) ;;
	*) finish 'refused path' 82 ;;
	esac
	# The size is a decimal number without a leading zero and with at most
	# ten digits.
	case "$size" in
	'' | *[!0-9]* | 0?* | ???????????*) finish malformed 83 ;;
	esac
	enter_root "$root"
	check_directories "$path"
	target=./$path
	directory=${target%/*}
	temporary=$directory/.${target##*/}.tmp
	check_file "$target"

	rm -f -- "$temporary" || finish 'failed temporary' 84
	if ! head -c "$size" >"$temporary"; then
		rm -f -- "$temporary"
		finish 'failed temporary' 84
	fi
	exec </dev/null
	written=$(wc -c <"$temporary") || written=-1
	if [[ $written -ne $size ]]; then
		rm -f -- "$temporary"
		finish incomplete 85
	fi
	if ! chmod -- 0660 "$temporary" || ! sync -- "$temporary"; then
		rm -f -- "$temporary"
		finish 'failed temporary' 84
	fi
	if ! mv -f -T -- "$temporary" "$target"; then
		rm -f -- "$temporary"
		finish 'failed rename' 84
	fi
	sync -- "$directory" || finish 'failed flush' 84
	finish 'done' 0
}
` + epilogue

// TailWrite returns the script that writes one kept log tail without the
// check of a lock.
func TailWrite() Script { return Script{name: "tail-write", text: tailText} }

// Tails stores kept log tails in one state directory for a caller that
// holds no lock: a run of a task, which keeps the tail of its own
// container when it stops it. It makes no check of a lock and takes no
// step lock, and it writes nothing but a file with the ending ".log"
// directly in the directory logs of a project and environment. Every
// other file of the state directory is changed through a Directory.
type Tails struct {
	// Runner runs the script on the server of the state directory.
	Runner Runner
	// Root is the absolute path of the state directory.
	Root string
}

// WriteFile writes content to the kept log tail at path, which is
// relative to the state directory. It creates the file or replaces it as
// a whole, durably. The directory of the file must exist.
//
// A *RefusedError means that the state directory or the path is not what
// it must be, among them a path that names no kept log tail and a
// directory logs that does not exist, and a *FailedError that the script
// failed or that its answer was not understood. After a *RefusedError
// nothing was written. Every other error means that the script did not
// run to its end.
func (t Tails) WriteFile(ctx context.Context, path string, content []byte) error {
	values, err := frame(t.Root, path, strconv.Itoa(len(content)))
	if err != nil {
		return err
	}
	s := TailWrite()
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := t.Runner.Run(ctx, s, append(values, content...))
	if err != nil {
		return fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	// The script has the result lines of the scripts that change a file,
	// without those of a lock, which it does not check: such a line is
	// an answer that is not understood.
	err = Directory{Root: t.Root}.interpret(s, path, out)
	var lost *LockLostError
	var busy *StepLockBusyError
	if errors.As(err, &lost) || errors.As(err, &busy) {
		return &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	}
	return err
}
