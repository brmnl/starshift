package script

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// surveyText prints what "server check" and "server setup" establish
// about a server beyond the facts of factsText
// (docs/spec/02-servers-and-ssh.md, HST-044 to HST-046): the account,
// the platform, the packages that concern Docker Engine, the access of
// the account to the engine, what the setup script would find present,
// and whether flock and sync have the options that the fixed scripts
// use. Values: the state directory and the socket of the engine, each as
// an absolute path.
//
// It changes nothing and takes no lock. Besides the shell it starts two
// utilities of HST-037, each once or twice, to learn whether they accept
// what the fixed scripts give them: flock with the option -E on a
// descriptor of /dev/null, with a shared lock that is not waited for,
// and sync with a directory and with a path that does not exist. Every
// other value comes from the shell itself and from files, which are read
// as data and never evaluated.
//
// The lines of the script. The first is the result line, and one line
// for each value follows it:
//
//	survey                0   the values follow
//	malformed            83   a value has not its form
//
//	euid NUMBER               the effective user of the session
//	account NAME              its name by /etc/passwd, or nothing
//	ostype NAME               the kernel, Linux on a server
//	arch NAME SOURCE          the architecture, from the kernel (Linux 6.1 or later) or from the shell
//	os ID VERSION             the distribution and its version by /etc/os-release; a dash for one that the file does not state
//	osname TEXT               its name for a person
//	cpus NUMBER               the processors that /proc/cpuinfo lists
//	memory NUMBER             the memory in kibibytes by /proc/meminfo
//	sh WORD                   yes or no: whether the search path holds sh
//	dpkg WORD                 yes or no: whether the package database of dpkg was read
//	package NAME VERSION      a package that concerns Docker Engine and is installed; one line each
//	client WORD               yes or no: whether the search path holds the docker program
//	daemon WORD               yes or no: whether a program of the engine is installed
//	socketaccess WORD         yes or no: whether the account may read and write the socket of the engine
//	member WORD               yes or no: whether /etc/group lists the account in the group docker
//	key WORD                  yes or no: whether /etc/apt/keyrings/docker.asc exists
//	source WORD               yes or no: whether a package source names the repository of Docker
//	systemd WORD              yes or no: whether the server runs systemd
//	boot WORD                 yes or no: whether the Docker service is enabled for the start of the server
//	flock WORD                yes or no: whether flock accepts the option -E
//	sync WORD                 yes or no: whether sync takes a file or a directory as its operand
//	stat WORD                 yes or no: whether stat states the owner, the group and the mode of a path in the form of the fixed scripts
//	df WORD                   yes or no: whether df states the free space of a file system in the form of the fixed scripts
//	locks WORD WORD WORD      for a state directory with its directory of the lock files: access, setgid, sticky
//	end                       the last line: the values are complete
const surveyText = prelude + rightsText + spaceText + `
# word prints yes when the status $1 is zero, and no otherwise.
word() {
	if [[ $1 -eq 0 ]]; then
		printf 'yes'
	else
		printf 'no'
	fi
}

# plain prints $1 when it holds only characters of a name or a version,
# and a dash otherwise.
plain() {
	case "$1" in
	'' | *[!A-Za-z0-9.+~:_-]*) printf '%s' '-' ;;
	*) printf '%s' "$1" ;;
	esac
}

# unquote prints the value $1 of /etc/os-release without the quotes
# around it.
unquote() {
	local value=$1
	value=${value#\"}
	value=${value%\"}
	value=${value#\'}
	value=${value%\'}
	printf '%s' "$value"
}

# packages prints one line for each installed package that concerns
# Docker Engine, from the database of dpkg, which is read as data.
packages() {
	local line name='' version='' status=''
	while IFS= read -r line || [[ -n $line ]]; do
		case "$line" in
		'Package: '*) name=${line#Package: } ;;
		'Status: '*) status=${line#Status: } ;;
		'Version: '*) version=${line#Version: } ;;
		'')
			package "$name" "$status" "$version"
			name='' version='' status=''
			;;
		esac
	done </var/lib/dpkg/status
	package "$name" "$status" "$version"
}

# package prints the line of the package $1 with the status $2 and the
# version $3 when it is installed and is one of the packages looked for.
package() {
	case "$1" in
	docker-ce | docker-ce-cli | containerd.io | docker.io | docker-compose | docker-doc | podman-docker | containerd | runc | moby-engine | ca-certificates | curl) ;;
	*) return 0 ;;
	esac
	if [[ $2 == 'install ok installed' ]]; then
		printf 'package %s %s\n' "$1" "$(plain "$3")"
	fi
}

# docker_source reports whether a package source names the repository of
# Docker in a line that is no comment.
docker_source() {
	local file line
	shopt -s nullglob
	set +f
	set -- /etc/apt/sources.list /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources
	set -f
	shopt -u nullglob
	for file in "$@"; do
		[[ -f $file && -r $file ]] || continue
		while IFS= read -r line || [[ -n $line ]]; do
			if [[ ${line%%#*} == *download.docker.com/linux/* ]]; then
				return 0
			fi
		done <"$file"
	done
	return 1
}

main() {
	local root socket line key value account='' kind source id='-' version='-' name='' count=0 memory=0 status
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

	printf 'starshift survey\n'
	printf 'euid %s\n' "$EUID"
	if [[ -r /etc/passwd ]]; then
		while IFS=: read -r key value line || [[ -n $key ]]; do
			if [[ ${line%%:*} == "$EUID" ]]; then
				account=$key
				break
			fi
		done </etc/passwd
	fi
	case "$account" in
	*[!A-Za-z0-9._-]*) account='' ;;
	esac
	printf 'account %s\n' "$account"

	value=''
	if [[ -r /proc/sys/kernel/ostype ]]; then
		IFS= read -r value </proc/sys/kernel/ostype || :
	fi
	printf 'ostype %s\n' "$(plain "$value")"
	value=''
	source=kernel
	if [[ -r /proc/sys/kernel/arch ]]; then
		IFS= read -r value </proc/sys/kernel/arch || :
	fi
	if [[ -z $value ]]; then
		value=${HOSTTYPE:-}
		source=shell
	fi
	printf 'arch %s %s\n' "$(plain "$value")" "$source"

	if [[ -r /etc/os-release ]]; then
		while IFS='=' read -r key value || [[ -n $key ]]; do
			case "$key" in
			ID) id=$(plain "$(unquote "$value")") ;;
			VERSION_ID) version=$(plain "$(unquote "$value")") ;;
			PRETTY_NAME) name=$(unquote "$value") ;;
			esac
		done </etc/os-release
	fi
	printf 'os %s %s\n' "$id" "$version"
	printf 'osname %s\n' "${name:0:200}"

	if [[ -r /proc/cpuinfo ]]; then
		while IFS= read -r line; do
			if [[ $line == processor* ]]; then
				count=$((count + 1))
			fi
		done </proc/cpuinfo
	fi
	printf 'cpus %s\n' "$count"
	if [[ -r /proc/meminfo ]]; then
		while read -r key value line; do
			if [[ $key == MemTotal: ]]; then
				case "$value" in
				'' | *[!0-9]*) ;;
				*) memory=$value ;;
				esac
				break
			fi
		done </proc/meminfo
	fi
	printf 'memory %s\n' "$memory"

	type -P -- sh >/dev/null 2>&1
	printf 'sh %s\n' "$(word $?)"

	if [[ -r /var/lib/dpkg/status ]]; then
		printf 'dpkg yes\n'
		packages
	else
		printf 'dpkg no\n'
	fi

	type -P -- docker >/dev/null 2>&1
	printf 'client %s\n' "$(word $?)"
	status=1
	if type -P -- dockerd >/dev/null 2>&1 || [[ -x /usr/bin/dockerd || -x /usr/sbin/dockerd || -x /usr/local/bin/dockerd ]]; then
		status=0
	fi
	printf 'daemon %s\n' "$(word $status)"
	[[ -S $socket && -r $socket && -w $socket ]]
	printf 'socketaccess %s\n' "$(word $?)"
	status=1
	if [[ -n $account && -r /etc/group ]]; then
		while IFS=: read -r key value line || [[ -n $key ]]; do
			if [[ $key == docker ]]; then
				case ",${line#*:}," in
				*",$account,"*) status=0 ;;
				esac
				break
			fi
		done </etc/group
	fi
	printf 'member %s\n' "$(word $status)"

	[[ -e /etc/apt/keyrings/docker.asc ]]
	printf 'key %s\n' "$(word $?)"
	docker_source
	printf 'source %s\n' "$(word $?)"
	[[ -d /run/systemd/system ]]
	printf 'systemd %s\n' "$(word $?)"
	[[ -e /etc/systemd/system/multi-user.target.wants/docker.service || -L /etc/systemd/system/multi-user.target.wants/docker.service ]]
	printf 'boot %s\n' "$(word $?)"

	# flock with -E ends with the status 0 when it took the lock and with
	# the given status when another open file holds it. A flock that does
	# not know the option ends with another status.
	status=1
	if type -P -- flock >/dev/null 2>&1 && [[ -r /dev/null ]]; then
		flock -s -n -E 91 9 9</dev/null 2>/dev/null
		case $? in
		0 | 91) status=0 ;;
		esac
	fi
	printf 'flock %s\n' "$(word $status)"
	# A sync that takes operands fails for a path that does not exist and
	# flushes a directory that does. A sync that ignores its operands ends
	# with the status 0 for both.
	status=1
	if type -P -- sync >/dev/null 2>&1; then
		kind=/
		if [[ ! -L $root && -d $root && -r $root ]]; then
			kind=$root
		fi
		if sync -- "$kind" 2>/dev/null && ! sync -- /proc/self/starshift-absent 2>/dev/null; then
			status=0
		fi
	fi
	printf 'sync %s\n' "$(word $status)"
	# A stat and a df that have the options of the fixed scripts answer
	# for the root directory in the form that those scripts read.
	status=1
	if [[ $(rights /) != unread && $(rights / follow) != unread ]]; then
		status=0
	fi
	printf 'stat %s\n' "$(word $status)"
	free_space / >/dev/null
	printf 'df %s\n' "$(word $?)"

	if [[ ! -L $root && -d $root && ! -L $root/locks && -d $root/locks ]]; then
		[[ -r $root/locks && -w $root/locks && -x $root/locks ]]
		key=$(word $?)
		[[ -g $root/locks ]]
		value=$(word $?)
		[[ -k $root/locks ]]
		printf 'locks %s %s %s\n' "$key" "$value" "$(word $?)"
	fi
	printf 'end\n'
	exit 0
}
` + epilogue

// The sources from which the survey of a server takes its architecture.
const (
	// ArchFromKernel: the kernel states it in /proc/sys/kernel/arch.
	ArchFromKernel = "kernel"
	// ArchFromShell: the shell states the machine it was built for.
	ArchFromShell = "shell"
)

// Survey is what "server check" and "server setup" establish about a
// server beyond its Facts.
type Survey struct {
	// EUID is the effective user of the session, and Account its name by
	// /etc/passwd. Account is empty where that file does not name the
	// user, as with an account of a directory service.
	EUID    int
	Account string
	// OSType is the name of the kernel, "Linux" on a server.
	OSType string
	// Architecture is the architecture of the server, such as "x86_64"
	// or "aarch64", and ArchSource where the script read it:
	// ArchFromKernel or ArchFromShell (F-962).
	Architecture string
	ArchSource   string
	// OSID and OSVersion are the distribution and its version by
	// /etc/os-release, such as "debian" and "13". Each is empty where
	// the file does not state it. OSName is the name for a person.
	OSID      string
	OSVersion string
	OSName    string
	// CPUs is the number of processors and MemoryKiB the memory of the
	// server in kibibytes. Each is zero where it could not be read.
	CPUs      int
	MemoryKiB int64
	// Shell states that the search path holds sh.
	Shell bool
	// Dpkg states that the package database of dpkg was read. Packages
	// then holds the installed packages that concern Docker Engine, each
	// with its version.
	Dpkg     bool
	Packages map[string]string
	// DockerProgram states that the search path of the account holds the
	// docker program, and EngineProgram that a program of the engine is
	// installed.
	DockerProgram bool
	EngineProgram bool
	// SocketAccess states that the account may read and write the socket
	// of the engine, and GroupMember that /etc/group lists the account in
	// the group docker.
	SocketAccess bool
	GroupMember  bool
	// KeyStored states that the key of the packages of Docker is stored,
	// and SourceWritten that a package source names its repository.
	KeyStored     bool
	SourceWritten bool
	// Systemd states that the server runs systemd, and StartAtBoot that
	// the Docker service is enabled for the start of the server (F-965).
	Systemd     bool
	StartAtBoot bool
	// FlockExit states that flock accepts the option -E, and SyncOperand
	// that sync takes a file or a directory as its operand (F-963,
	// F-964).
	FlockExit   bool
	SyncOperand bool
	// StatFormat states that stat prints the owner, the group and the mode
	// of a path in the form that the fixed scripts read, and DfColumn that
	// df prints the free space of a file system in that form (F-971,
	// F-972).
	StatFormat bool
	DfColumn   bool
	// Locks states that the state directory holds its directory of the
	// lock files. LocksUsable, LocksSetgid and LocksSticky then state
	// what Facts states for the state directory itself.
	Locks       bool
	LocksUsable bool
	LocksSetgid bool
	LocksSticky bool
}

// ServerSurvey returns the script that prints the survey of a server.
func ServerSurvey() Script { return Script{name: "server-survey", text: surveyText} }

// ReadSurvey returns the survey of the server of the runner. root is the
// state directory and socket the path of the engine socket; empty means
// EngineSocket. Nothing on the server changes.
//
// A *FailedError means that the script failed or that its answer was not
// understood. Every other error means that the script did not run to its
// end.
func ReadSurvey(ctx context.Context, runner Runner, root, socket string) (Survey, error) {
	s := ServerSurvey()
	if socket == "" {
		socket = EngineSocket
	}
	values, err := frame(root, socket)
	if err != nil || root == "" {
		return Survey{}, &ValueError{Name: "value"}
	}
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := runner.Run(ctx, s, values)
	if err != nil {
		return Survey{}, fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	failed := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	words, rest, ok := resultLine(out.Stdout)
	if out.Status == statusMalformed && ok && len(words) == 1 && words[0] == "malformed" {
		failed.Stage = StageValues
		return Survey{}, failed
	}
	if !ok || out.Status != statusDone || len(words) != 1 || words[0] != "survey" {
		return Survey{}, failed
	}
	survey, understood := parseSurvey(string(rest))
	if !understood {
		return Survey{}, failed
	}
	return survey, nil
}

// stated returns a value of the survey that the script prints as a dash
// where the server does not state it.
func stated(value string) string {
	if value == "-" {
		return ""
	}
	return value
}

// parseSurvey reads the lines of the survey. It reports false for lines
// that the script does not write.
func parseSurvey(text string) (Survey, bool) {
	survey := Survey{Packages: map[string]string{}}
	seen := map[string]bool{}
	text, complete := strings.CutSuffix(text, "\nend\n")
	if !complete {
		return Survey{}, false
	}
	flags := map[string]*bool{
		"sh": &survey.Shell, "dpkg": &survey.Dpkg, "client": &survey.DockerProgram, "daemon": &survey.EngineProgram,
		"socketaccess": &survey.SocketAccess, "member": &survey.GroupMember, "key": &survey.KeyStored, "source": &survey.SourceWritten,
		"systemd": &survey.Systemd, "boot": &survey.StartAtBoot, "flock": &survey.FlockExit, "sync": &survey.SyncOperand,
		"stat": &survey.StatFormat, "df": &survey.DfColumn,
	}
	for _, line := range strings.Split(text, "\n") {
		name, value, _ := strings.Cut(line, " ")
		if len(value) > maxFact {
			return Survey{}, false
		}
		if seen[name] && name != "package" {
			return Survey{}, false
		}
		seen[name] = true
		if flag, known := flags[name]; known {
			if value != "yes" && value != "no" {
				return Survey{}, false
			}
			*flag = value == "yes"
			continue
		}
		words := strings.Split(value, " ")
		switch name {
		case "euid":
			number, err := strconv.Atoi(value)
			if err != nil || number < 0 {
				return Survey{}, false
			}
			survey.EUID = number
		case "account":
			survey.Account = value
		case "ostype":
			survey.OSType = stated(value)
		case "arch":
			if len(words) != 2 || (words[1] != ArchFromKernel && words[1] != ArchFromShell) {
				return Survey{}, false
			}
			survey.Architecture, survey.ArchSource = stated(words[0]), words[1]
		case "os":
			if len(words) != 2 {
				return Survey{}, false
			}
			survey.OSID, survey.OSVersion = stated(words[0]), stated(words[1])
		case "osname":
			survey.OSName = value
		case "cpus":
			number, err := strconv.Atoi(value)
			if err != nil || number < 0 {
				return Survey{}, false
			}
			survey.CPUs = number
		case "memory":
			number, err := strconv.ParseInt(value, 10, 64)
			if err != nil || number < 0 {
				return Survey{}, false
			}
			survey.MemoryKiB = number
		case "package":
			if len(words) != 2 || words[0] == "" {
				return Survey{}, false
			}
			survey.Packages[words[0]] = stated(words[1])
		case "locks":
			if len(words) != 3 {
				return Survey{}, false
			}
			for _, word := range words {
				if word != "yes" && word != "no" {
					return Survey{}, false
				}
			}
			survey.Locks = true
			survey.LocksUsable, survey.LocksSetgid, survey.LocksSticky = words[0] == "yes", words[1] == "yes", words[2] == "yes"
		default:
			return Survey{}, false
		}
	}
	for _, needed := range []string{
		"euid", "account", "ostype", "arch", "os", "osname", "cpus", "memory", "sh", "dpkg", "client", "daemon",
		"socketaccess", "member", "key", "source", "systemd", "boot", "flock", "sync", "stat", "df",
	} {
		if !seen[needed] {
			return Survey{}, false
		}
	}
	return survey, true
}
