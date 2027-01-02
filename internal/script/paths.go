package script

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"strconv"
)

// maxPaths is the largest number of paths of one run of the script of the
// paths, so that its answer stays within what a Runner returns.
const maxPaths = 64

// pathsText states for each of a number of paths of the server whether it
// exists, and its form without symbolic links. Values: the number of the
// paths, and the paths, each absolute. It reads no file, changes nothing,
// takes no lock and starts no program besides the shell.
//
// The result line, besides those of the other scripts, comes first:
//
//	paths N   0   N records follow
//
// A record is two fields, each followed by one NUL byte: a word and the
// resolved path, which is empty for every word but "found".
//
//	found     the path exists, and the second field is its resolved form
//	link      the path is a symbolic link to something that is no directory
//	missing   the path does not exist
//	hidden    the account cannot see whether the path exists
const pathsText = prelude + `
# physical prints the resolved form of the directory $1 and one dot, which
# keeps a line feed at the end of a name.
physical() {
	cd -P -- "$1" 2>/dev/null && printf '%s.' "$PWD"
}

# resolve sets word and resolved for the path $1.
resolve() {
	local parent
	resolved=
	if [[ -d $1 ]] && resolved=$(physical "$1"); then
		resolved=${resolved%.}
		word=found
		return
	fi
	resolved=
	parent=${1%/*}
	if [[ -L $1 ]]; then
		# The shell alone does not read where a link leads. A link whose
		# target is not visible can lead to a path that exists.
		word=hidden
		if [[ -e $1 && ! -d $1 ]]; then
			word=link
		fi
		return
	fi
	if [[ -e $1 ]]; then
		word=hidden
		if resolved=$(physical "${parent:-/}"); then
			resolved=${resolved%.}
			resolved=${resolved%/}/${1##*/}
			word=found
		fi
		return
	fi
	# The nearest directory above that is visible decides whether the
	# path is missing or only not visible.
	while [[ -n $parent && ! -e $parent ]]; do
		if [[ -L $parent ]]; then
			word=hidden
			return
		fi
		parent=${parent%/*}
	done
	word=missing
	if [[ -d ${parent:-/} && ! -x ${parent:-/} ]]; then
		word=hidden
	fi
}

main() {
	local count index path word resolved
	local -a records
	read_value count
	case "$count" in
	'' | *[!0-9]* | 0* | ???*) finish malformed 83 ;;
	esac
	records=()
	for ((index = 0; index < count; index++)); do
		read_value path
		case "$path" in
		/*) ;;
		*) finish malformed 83 ;;
		esac
		resolve "$path"
		records+=("$word" "$resolved")
	done
	exec </dev/null
	printf 'starshift paths %s\n' "$count"
	for ((index = 0; index < 2 * count; index++)); do
		printf '%s\0' "${records[index]}"
	done
	exit 0
}
` + epilogue

// PathState is what a server states about a path.
type PathState string

// The states of a path.
const (
	// PathFound means that the path exists and was resolved.
	PathFound PathState = "found"
	// PathLink means that the path is a symbolic link to something that
	// is no directory. It exists, and where it leads is not known.
	PathLink PathState = "link"
	// PathMissing means that the path does not exist.
	PathMissing PathState = "missing"
	// PathHidden means that the account on the server cannot see whether
	// the path exists, or where it leads.
	PathHidden PathState = "hidden"
)

// Path is a path of a server.
type Path struct {
	State PathState
	// Resolved is the path without symbolic links, for PathFound only.
	Resolved string
}

// ServerPaths returns the script that looks paths of a server up.
func ServerPaths() Script { return Script{name: "server-paths", text: pathsText} }

// ReadPaths looks paths up on the server of the runner and returns what
// it states about each, by the path as it was given. The paths are
// absolute and are looked up in their clean form. Nothing on the server
// changes.
//
// A *FailedError means that the answer was not understood. Every other
// error means that the script did not run to its end.
func ReadPaths(ctx context.Context, runner Runner, paths []string) (map[string]Path, error) {
	for _, name := range paths {
		if !path.IsAbs(name) {
			return nil, &ValueError{Name: "path"}
		}
	}
	read := make(map[string]Path, len(paths))
	for start := 0; start < len(paths); start += maxPaths {
		part := paths[start:min(start+maxPaths, len(paths))]
		answers, err := readPaths(ctx, runner, part)
		if err != nil {
			return nil, err
		}
		for index, name := range part {
			read[name] = answers[index]
		}
	}
	return read, nil
}

// readPaths runs the script once.
func readPaths(ctx context.Context, runner Runner, paths []string) ([]Path, error) {
	s := ServerPaths()
	values := []string{strconv.Itoa(len(paths))}
	for _, name := range paths {
		values = append(values, path.Clean(name))
	}
	framed, err := frame(values...)
	if err != nil {
		return nil, &ValueError{Name: "path"}
	}
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := runner.Run(ctx, s, framed)
	if err != nil {
		return nil, fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	failed := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	words, rest, ok := resultLine(out.Stdout)
	if ok && out.Status == statusMalformed && len(words) == 1 && words[0] == "malformed" {
		failed.Stage = StageValues
		return nil, failed
	}
	if !ok || out.Status != statusDone || len(words) != 2 || words[0] != "paths" || words[1] != strconv.Itoa(len(paths)) {
		return nil, failed
	}
	// Every field ends with a NUL byte, so the last part is empty.
	fields := bytes.Split(rest, []byte{0})
	if len(fields) != 2*len(paths)+1 || len(fields[2*len(paths)]) != 0 {
		return nil, failed
	}
	answers := make([]Path, len(paths))
	for index := range paths {
		answer := Path{State: PathState(fields[2*index]), Resolved: string(fields[2*index+1])}
		switch answer.State {
		case PathFound:
			if !path.IsAbs(answer.Resolved) {
				return nil, failed
			}
		case PathLink, PathMissing, PathHidden:
			if answer.Resolved != "" {
				return nil, failed
			}
		default:
			return nil, failed
		}
		answers[index] = answer
	}
	return answers, nil
}
