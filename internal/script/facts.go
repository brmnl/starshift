package script

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// rightsText is the part of a script that reads the owner, the group and
// the mode of a path with stat, in the one form that the fixed scripts
// use (docs/spec/02-servers-and-ssh.md, HST-037; docs/design/assumptions.md,
// F-971). The script of the facts and the survey share it.
const rightsText = `
# rights prints what stat states of the path $1: the numbers of its user
# and of its group, its mode in octal form, and the names of the user and
# of the group, each a dash where it is no plain name. Names that hold a
# blank, as a directory service can give them, cannot be told apart and
# are both a dash; the numbers are stated all the same. With a second
# argument it follows a symbolic link. It prints the word unread where
# stat is missing, fails or answers in another form.
rights() {
	local line pattern loose user='-' group='-'
	if [[ $# -gt 1 ]]; then
		line=$(stat -L -c '%u %g %a %U %G' -- "$1" 2>/dev/null) || line=''
	else
		line=$(stat -c '%u %g %a %U %G' -- "$1" 2>/dev/null) || line=''
	fi
	pattern='^([0-9]{1,10}) ([0-9]{1,10}) ([0-7]{1,4}) ([^ ]+) ([^ ]+)$'
	loose='^([0-9]{1,10}) ([0-9]{1,10}) ([0-7]{1,4}) [^ ]+( [^ ]+)+$'
	case "$line" in
	*$'\n'*) line='' ;;
	esac
	if [[ $line =~ $pattern ]]; then
		user=${BASH_REMATCH[4]}
		group=${BASH_REMATCH[5]}
	elif [[ ! $line =~ $loose ]]; then
		printf 'unread'
		return 0
	fi
	case "$user" in
	*[!A-Za-z0-9._-]*) user='-' ;;
	esac
	case "$group" in
	*[!A-Za-z0-9._-]*) group='-' ;;
	esac
	printf '%s %s %s %s %s' "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}" "$user" "$group"
}
`

// factsText prints what a server states about itself, for the checks of
// docs/spec/02-servers-and-ssh.md, HST-032, HST-033 and HST-037, and of
// docs/spec/05-state-locking-and-recovery.md, STA-002. Values: the state
// directory and the socket of the engine, each as an absolute path. It
// changes nothing and takes no lock. Besides the shell it starts one
// utility of HST-037, stat, at most three times: for the owner, the group
// and the mode of the state directory and of its directory of the lock
// files, and for the group of the socket of the engine (STA-003). Every
// other fact comes from the shell itself and from files of the kernel.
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
//	socketrights RIGHTS       the owner, the group and the mode of the socket, where the path is one
//	ipv6 WORD                 yes or no: whether the kernel provides IPv6
//	state KIND                directory, link, other or missing: what the state directory is
//	access WORD               yes or no: whether the account may read, write and search it
//	setgid WORD               yes or no: whether new files inherit its group
//	sticky WORD               yes or no: whether it carries the sticky bit
//	locks WORD                yes or no: whether it holds the directory of the lock files
//	rights RIGHTS             the owner, the group and the mode of the state directory
//	lockrights RIGHTS         the same of its directory of the lock files, where it holds one
//	filesystem TYPE           the type of the file system that holds it, or unknown
//	host NAME                 the host name of the server
//	kernel RELEASE            the release of the kernel
//	end                       the last line: the facts are complete
//
// RIGHTS is "UID GID MODE USER GROUP": the numbers of the user and of the
// group, the mode in octal form as stat prints it, such as 2770, and the
// names of the user and of the group, each a dash where the server states
// no plain name. It is the one word "unread" where stat is missing, fails
// or answers in another form.
const factsText = prelude + rightsText + `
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
	for tool in flock env chmod date df head mkdir mv rm sha256sum stat sync tail wc; do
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
	if [[ $kind == socket ]]; then
		printf 'socketrights %s\n' "$(rights "$socket" follow)"
	fi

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
		value=$?
		printf 'locks %s\n' "$(word $value)"
		printf 'rights %s\n' "$(rights "$root")"
		if [[ $value -eq 0 ]]; then
			printf 'lockrights %s\n' "$(rights "$root/locks")"
		fi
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

// Rights is the owner, the group and the mode of a path of a server, as
// the stat of the server states them.
type Rights struct {
	// Read states that stat answered. Without it the other fields are
	// empty: stat is missing, failed or answered in another form.
	Read bool
	// UID and GID are the numbers of the user and of the group.
	UID uint32
	GID uint32
	// Mode is the mode in octal form, as stat prints it: "2770" for a
	// directory that passes its group on, "700" for one without a special
	// bit.
	Mode string
	// User and Group are the names of the user and of the group. Each is
	// empty where the server states no plain name for the number.
	User  string
	Group string
}

// Owner returns the user for a message: its name with its number, or the
// number alone.
func (r Rights) Owner() string { return named(r.User, r.UID) }

// OwningGroup returns the group for a message: its name with its number,
// or the number alone.
func (r Rights) OwningGroup() string { return named(r.Group, r.GID) }

// named returns a user or a group for a message.
func named(name string, id uint32) string {
	number := strconv.FormatUint(uint64(id), 10)
	if name == "" || name == unknownName {
		return "number " + number
	}
	return name + " (" + number + ")"
}

// unknownName is what stat prints in the place of the name of a user or
// of a group whose number the server has no name for (F-971).
const unknownName = "UNKNOWN"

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
	// KindOther or KindMissing. SocketRights holds the owner, the group and
	// the mode of a path that is a socket: its group is the group of the
	// Docker socket, which the state directory carries (STA-003).
	Socket       string
	SocketRights Rights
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
	// StateRights holds the owner, the group and the mode of the state
	// directory, and LockRights those of its directory of the lock files,
	// where it holds one.
	StateRights Rights
	LockRights  Rights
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

// unreadRights is the word that a script prints for rights that stat did
// not state.
const unreadRights = "unread"

// parseRights reads the rights of a path as a script prints them. It
// reports false for a text that the scripts do not write.
func parseRights(text string) (Rights, bool) {
	if text == unreadRights {
		return Rights{}, true
	}
	words := strings.Split(text, " ")
	if len(words) != 5 {
		return Rights{}, false
	}
	uid, okUser := idOf(words[0])
	gid, okGroup := idOf(words[1])
	if !okUser || !okGroup || len(words[2]) < 1 || len(words[2]) > 4 || strings.Trim(words[2], "01234567") != "" || !plainName(words[3]) || !plainName(words[4]) {
		return Rights{}, false
	}
	return Rights{Read: true, UID: uid, GID: gid, Mode: words[2], User: stated(words[3]), Group: stated(words[4])}, true
}

// plainName reports whether a word is the name of a user or of a group as
// a script prints it: letters, digits, full stops, underscores and
// hyphens, which a message can show as they are. A script prints a dash
// for every other name.
func plainName(word string) bool {
	if word == "" {
		return false
	}
	for i := range len(word) {
		c := word[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// idOf returns the number of a user or of a group that a word states: a
// decimal number of 32 bits without a leading zero.
func idOf(word string) (uint32, bool) {
	if word == "" || (len(word) > 1 && word[0] == '0') {
		return 0, false
	}
	number, err := strconv.ParseUint(word, 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(number), true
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
		case "rights", "lockrights", "socketrights":
			rights, ok := parseRights(value)
			if !ok {
				return Facts{}, false
			}
			switch name {
			case "rights":
				facts.StateRights = rights
			case "lockrights":
				facts.LockRights = rights
			default:
				facts.SocketRights = rights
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
