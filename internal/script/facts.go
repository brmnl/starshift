package script

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// factsText prints what a server states about itself, for the checks of
// docs/spec/02-servers-and-ssh.md, HST-032, HST-033 and HST-037, and of
// docs/spec/05-state-locking-and-recovery.md, STA-002. Values: the state
// directory and the socket of the engine, each as an absolute path. It
// changes nothing, takes no lock and starts no program: every fact comes
// from the shell itself and from files of the kernel.
//
// The lines of the script. The first is the result line, and one line
// for each fact follows it:
//
//	facts                 0   the facts follow
//	malformed            83   a value has not its form
//
//	bash MAJOR MINOR          the version of the shell
//	missing NAME              a utility of HST-037 that the search path does not hold; one line each
//	socket KIND               socket, other or missing: what the path of the engine socket is
//	ipv6 WORD                 yes or no: whether the kernel provides IPv6
//	state KIND                directory, link, other or missing: what the state directory is
//	access WORD               yes or no: whether the account may read, write and search it
//	setgid WORD               yes or no: whether new files inherit its group
//	sticky WORD               yes or no: whether it carries the sticky bit
//	locks WORD                yes or no: whether it holds the directory of the lock files
//	filesystem TYPE           the type of the file system that holds it, or unknown
//	host NAME                 the host name of the server
//	kernel RELEASE            the release of the kernel
//	end                       the last line: the facts are complete
const factsText = prelude + `
# word prints yes when the status $1 is zero, and no otherwise.
word() {
	if [[ $1 -eq 0 ]]; then
		printf 'yes'
	else
		printf 'no'
	fi
}

# file_system prints the type of the file system that holds the directory
# $1, from the mount table of the process: the type of the mount whose
# mount point is the longest one that is the directory or lies above it.
# A later mount on the same point hides an earlier one.
file_system() {
	local path=$1 line rest point field kind='unknown' longest=-1
	if [[ ! -r /proc/self/mountinfo ]]; then
		printf 'unknown'
		return 0
	fi
	while IFS= read -r line; do
		rest=${line#* - }
		if [[ $rest == "$line" ]]; then
			continue
		fi
		# The mount point is the fifth field of the line.
		point=$line
		for field in 1 2 3 4; do
			point=${point#* }
		done
		point=${point%% *}
		point=${point//\\040/ }
		if [[ $path == "$point" || $path == "${point%/}"/* ]]; then
			if [[ ${#point} -ge $longest ]]; then
				longest=${#point}
				kind=${rest%% *}
			fi
		fi
	done </proc/self/mountinfo
	case "$kind" in
	'' | *[!A-Za-z0-9._-]*) kind='unknown' ;;
	esac
	printf '%s' "$kind"
}

main() {
	local root socket tool kind physical value
	read_value root
	read_value socket
	exec </dev/null
	case "$root" in
	/ | */) finish malformed 83 ;;
	/*) ;;
	*) finish malformed 83 ;;
	esac
	case "$socket" in
	/*) ;;
	*) finish malformed 83 ;;
	esac

	printf 'starshift facts\n'
	printf 'bash %s %s\n' "${BASH_VERSINFO[0]}" "${BASH_VERSINFO[1]}"
	for tool in flock env chmod date head mkdir mv rm sha256sum sync tail wc; do
		if ! type -P -- "$tool" >/dev/null 2>&1; then
			printf 'missing %s\n' "$tool"
		fi
	done

	if [[ -S $socket ]]; then
		kind=socket
	elif [[ -e $socket || -L $socket ]]; then
		kind=other
	else
		kind=missing
	fi
	printf 'socket %s\n' "$kind"

	[[ -d /proc/sys/net/ipv6 ]]
	printf 'ipv6 %s\n' "$(word $?)"

	if [[ -L $root ]]; then
		kind=link
	elif [[ -d $root ]]; then
		kind=directory
	elif [[ -e $root ]]; then
		kind=other
	else
		kind=missing
	fi
	printf 'state %s\n' "$kind"
	if [[ $kind == directory ]]; then
		[[ -r $root && -w $root && -x $root ]]
		printf 'access %s\n' "$(word $?)"
		[[ -g $root ]]
		printf 'setgid %s\n' "$(word $?)"
		[[ -k $root ]]
		printf 'sticky %s\n' "$(word $?)"
		[[ ! -L $root/locks && -d $root/locks ]]
		printf 'locks %s\n' "$(word $?)"
		physical=$root
		if cd -- "$root" 2>/dev/null; then
			physical=$(pwd -P)
		fi
		printf 'filesystem %s\n' "$(file_system "$physical")"
	fi

	value=''
	if [[ -r /proc/sys/kernel/hostname ]]; then
		IFS= read -r value </proc/sys/kernel/hostname || :
	fi
	printf 'host %s\n' "$value"
	value=''
	if [[ -r /proc/sys/kernel/osrelease ]]; then
		IFS= read -r value </proc/sys/kernel/osrelease || :
	fi
	printf 'kernel %s\n' "$value"
	printf 'end\n'
	exit 0
}
` + epilogue

// EngineSocket is the socket of the Docker Engine of a server
// (docs/spec/02-servers-and-ssh.md, HST-032).
const EngineSocket = "/var/run/docker.sock"

// The kinds that Facts states for the socket of the engine and for the
// state directory.
const (
	KindSocket    = "socket"
	KindDirectory = "directory"
	KindLink      = "link"
	KindOther     = "other"
	KindMissing   = "missing"
)

// Facts is what a server states about itself.
type Facts struct {
	// BashMajor and BashMinor are the version of the shell of the fixed
	// scripts.
	BashMajor int
	BashMinor int
	// MissingTools names the utilities of HST-037 that the search path of
	// the account does not hold, in the order of the requirement.
	MissingTools []string
	// Socket states what the path of the engine socket is: KindSocket,
	// KindOther or KindMissing.
	Socket string
	// IPv6 states that the kernel of the server provides IPv6
	// (docs/spec/11-networking.md, NET-027).
	IPv6 bool
	// State states what the state directory is: KindDirectory, KindLink,
	// KindOther or KindMissing. The fields below it have a value for a
	// directory only.
	State string
	// Usable states that the account may read, write and search the
	// state directory, Setgid that new files inherit its group, and
	// Sticky that it carries the sticky bit
	// (docs/spec/05-state-locking-and-recovery.md, STA-003).
	Usable bool
	Setgid bool
	Sticky bool
	// Locks states that the state directory holds the directory of the
	// lock files.
	Locks bool
	// FileSystem is the type of the file system that holds the state
	// directory, as the mount table of the server names it, or unknown.
	FileSystem string
	// Host is the host name of the server, and Kernel the release of its
	// kernel. Both come from a server and are data.
	Host   string
	Kernel string
}

// ServerFacts returns the script that prints what a server states about
// itself.
func ServerFacts() Script { return Script{name: "server-facts", text: factsText} }

// maxFact bounds the value of one fact.
const maxFact = 256

// ReadFacts returns what the server of the runner states about itself:
// the shell and the utilities of the fixed scripts, the socket of the
// engine, the state directory at root and the names by which the server
// knows itself. socket is the path of the engine socket; empty means
// EngineSocket. Nothing on the server changes.
//
// A *FailedError means that the script failed or that its answer was not
// understood. Every other error means that the script did not run to its
// end.
func ReadFacts(ctx context.Context, runner Runner, root, socket string) (Facts, error) {
	s := ServerFacts()
	if socket == "" {
		socket = EngineSocket
	}
	for _, value := range []string{root, socket} {
		if value == "" || strings.ContainsRune(value, 0) {
			return Facts{}, &ValueError{Name: "value"}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := runner.Run(ctx, s, []byte(root+"\x00"+socket+"\x00"))
	if err != nil {
		return Facts{}, fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	failed := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	words, rest, ok := resultLine(out.Stdout)
	if out.Status == statusMalformed && ok && len(words) == 1 && words[0] == "malformed" {
		failed.Stage = StageValues
		return Facts{}, failed
	}
	if !ok || out.Status != statusDone || len(words) != 1 || words[0] != "facts" {
		return Facts{}, failed
	}
	facts, understood := parseFacts(string(rest))
	if !understood {
		return Facts{}, failed
	}
	return facts, nil
}

// parseFacts reads the lines of the facts. It reports false for lines
// that the script does not write.
func parseFacts(text string) (Facts, bool) {
	var facts Facts
	seen := map[string]bool{}
	// The last line states that the facts are complete.
	text, complete := strings.CutSuffix(text, "\nend\n")
	if !complete {
		return Facts{}, false
	}
	for _, line := range strings.Split(text, "\n") {
		name, value, _ := strings.Cut(line, " ")
		if len(value) > maxFact {
			return Facts{}, false
		}
		yes := value == "yes"
		flag := yes || value == "no"
		switch name {
		case "bash":
			major, minor, found := strings.Cut(value, " ")
			first, errFirst := strconv.Atoi(major)
			second, errSecond := strconv.Atoi(minor)
			if !found || errFirst != nil || errSecond != nil || first < 0 || second < 0 {
				return Facts{}, false
			}
			facts.BashMajor, facts.BashMinor = first, second
		case "missing":
			if value == "" || strings.ContainsAny(value, " /") {
				return Facts{}, false
			}
			facts.MissingTools = append(facts.MissingTools, value)
		case "socket":
			if value != KindSocket && value != KindOther && value != KindMissing {
				return Facts{}, false
			}
			facts.Socket = value
		case "state":
			if value != KindDirectory && value != KindLink && value != KindOther && value != KindMissing {
				return Facts{}, false
			}
			facts.State = value
		case "ipv6", "access", "setgid", "sticky", "locks":
			if !flag {
				return Facts{}, false
			}
			switch name {
			case "ipv6":
				facts.IPv6 = yes
			case "access":
				facts.Usable = yes
			case "setgid":
				facts.Setgid = yes
			case "sticky":
				facts.Sticky = yes
			default:
				facts.Locks = yes
			}
		case "filesystem":
			facts.FileSystem = value
		case "host":
			facts.Host = value
		case "kernel":
			facts.Kernel = value
		default:
			return Facts{}, false
		}
		if seen[name] && name != "missing" {
			return Facts{}, false
		}
		seen[name] = true
	}
	for _, needed := range []string{"bash", "socket", "ipv6", "state", "host", "kernel"} {
		if !seen[needed] {
			return Facts{}, false
		}
	}
	return facts, true
}
