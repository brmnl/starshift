package script

// The texts of the setup script of docs/spec/02-servers-and-ssh.md,
// HST-047. They are constants of the build. SetupScript joins the texts of
// the pending steps in the order of the requirement and writes two values
// before them: the name of starshift and the fingerprint of the signing
// key of Docker.
//
// The script is printed for review and is run by an administrator, so it
// is written for a reader: every step carries the words of the
// requirement as its comment. It is written in the POSIX shell language
// and runs under dash and under Bash 4.0. Besides the shell it starts the
// programs of a minimal installation of a Tier 1 distribution: apt-get,
// dpkg, dpkg-query, the utilities of coreutils, grep, id and usermod, and
// curl, which step 1 installs. It starts gpg only where gpg is present.
//
// The script ends with one of these lines and its exit status:
//
//	done: ...              0   every step of the script is complete
//	refused: STEP: ...    82   a step refused; nothing of a later step happened
//	failed: STEP: ...     84   a step failed; nothing of a later step happened
//
// The first is written to standard output, the others to standard error.

// The exit statuses with which the setup script ends when a step did not
// succeed. Every other status that is not zero is a failure of the shell
// or the end by a signal.
const (
	// SetupStatusRefused is the status after a refusal by a step.
	SetupStatusRefused = 82
	// SetupStatusFailed is the status after any other failure of a step.
	SetupStatusFailed = 84
)

// engineInfoFormat is the format in which the setup script asks the
// engine for the facts that it verifies: one fact per line.
const engineInfoFormat = `id={{.ID}}
version={{.ServerVersion}}
name={{.Name}}
kernel={{.KernelVersion}}
cgroup={{.CgroupVersion}}
swarm={{.Swarm.LocalNodeState}}
security={{range .SecurityOptions}} {{.}}{{end}}`

// setupTitle is the first part of the head of the script.
const setupTitle = `#!/bin/sh
# Setup script of starshift for one server.
#
# starshift printed this script so that it can be read before it is run.
`

// setupNoStep stands in the head of a script without a step.
const setupNoStep = `# It holds no step: nothing was pending on the server.
`

// setupStepList introduces the list of the steps in the head.
const setupStepList = `# It holds the steps that were pending on the server at that moment:
#
`

// setupUsage says how the script is run.
const setupUsage = `#
# Run it as root on that server, for example with "sudo sh setup.sh".
`

// setupUsageAccount is added to the usage of a script with step 5.
const setupUsageAccount = `# Step 5 acts on the account that invoked sudo. When the script is run
# directly as root, the account is its first argument, as in
# "sh setup.sh ACCOUNT".
`

// setupRules states what holds for every step and what the script never
// changes (HST-049). The last sentence about group memberships follows it.
const setupRules = `#
# Every step tests the server again before it changes anything, so the
# script can be run again at any point: a step whose result is present
# says so and changes nothing. The steps run in the order of their
# numbers, and the script stops at the first step that does not succeed.
# A refusal is a line on standard error that begins with "refused:",
# followed by the exit status 82. Any other failure is a line on standard
# error that begins with "failed:", followed by the exit status 84. In
# both cases nothing of a later step has happened.
#
# What this script never does. It does not write the daemon configuration
# of Docker or a service override. It does not ask the package manager to
# remove, replace, upgrade, downgrade, pin or hold a package, and it
# installs no package other than those that its steps name and their
# dependencies that are not yet installed. It neither starts nor enables
# a service by commands of its own. It creates, changes and removes no
# account. It does not change the configuration of the SSH service, the
# rules for sudo, a firewall rule, a kernel setting, swap or time
# synchronisation.
`

// setupRulesMembership and setupRulesNoMembership end the rules of a
// script with and without step 5.
const (
	setupRulesMembership = `# It changes a group membership only in step 5.
`
	setupRulesNoMembership = `# It changes no group membership.
`
)

// setupValuesHead precedes the two values that are written into the
// script.
const setupValuesHead = `
# The two values that starshift wrote into this script: its own name and
# the fingerprint of the key that signs the packages of Docker.
# Everything else, the distribution, its release name and the
# architecture among it, is determined on the server when the script runs.
`

// setupPrelude is the common part of every setup script.
const setupPrelude = `
set -f -u
umask 0022
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
LC_ALL=C
export PATH LC_ALL

# where names the step that runs, for the messages.
where='start'
newline='
'

# say prints one line about the step that runs.
say() {
	printf '%s: %s\n' "$where" "$1"
}

# refuse ends the script with a refusal: a line on standard error that
# begins with "refused:", and the exit status 82.
refuse() {
	printf 'refused: %s: %s\n' "$where" "$1" >&2
	exit 82
}

# fail ends the script after a failure that is no refusal: a line on
# standard error that begins with "failed:", and the exit status 84.
fail() {
	printf 'failed: %s: %s\n' "$where" "$1" >&2
	exit 84
}
`

// setupArgument keeps the first argument of the script for step 5.
const setupArgument = `
# The first argument of the script names the account of step 5 when the
# script is run directly as root.
first_argument=${1:-}
`

// setupPlatform determines the platform for the steps that install Docker
// Engine.
const setupPlatform = `
# read_platform determines the distribution, its release name and the
# architecture of this server. The steps that install Docker Engine are
# provided for Debian 13, Ubuntu 24.04 and Ubuntu 26.04 on amd64 and
# arm64. On any other platform Docker Engine is installed by the means of
# the platform. The file /etc/os-release is read as data and is never
# evaluated.
read_platform() {
	os_id=''
	os_version=''
	os_codename=''
	[ -r /etc/os-release ] || fail '/etc/os-release cannot be read'
	while IFS='=' read -r key value || [ -n "$key" ]; do
		value=${value#\"}
		value=${value%\"}
		value=${value#\'}
		value=${value%\'}
		case "$key" in
		ID) os_id=$value ;;
		VERSION_ID) os_version=$value ;;
		VERSION_CODENAME) os_codename=$value ;;
		esac
	done </etc/os-release
	case "$os_id$os_version" in
	*[!A-Za-z0-9._-]*) fail 'the distribution in /etc/os-release cannot be read' ;;
	esac
	case "$os_id $os_version" in
	'debian 13' | 'ubuntu 24.04' | 'ubuntu 26.04') ;;
	*) refuse "this script installs Docker Engine on Debian 13, Ubuntu 24.04 and Ubuntu 26.04 only, and this server reports the distribution \"$os_id\" in the version \"$os_version\". Install Docker Engine by the means of the platform" ;;
	esac
	case "$os_codename" in
	'' | *[!a-z]*) fail 'the release name in /etc/os-release is missing or is no word of lower-case letters' ;;
	esac
	architecture=$(dpkg --print-architecture) || fail 'dpkg did not name the architecture'
	case "$architecture" in
	amd64 | arm64) ;;
	*[!a-z0-9-]*) fail 'dpkg named an architecture that cannot be read' ;;
	*) refuse "this script installs Docker Engine on amd64 and arm64 only, and this server has the architecture \"$architecture\"" ;;
	esac
}
`

// setupPackages holds the package rules and the commands that follow
// them.
const setupPackages = `
# The package rules. They hold for every step that installs packages.
#
# Lock. The package manager waits at most 60 seconds for its lock. After
# that the step fails, and later steps do not run. It does not wait for
# the lock of the package lists, which another process holds while it
# refreshes them, as a new server does right after its first start: the
# script tries the refresh again for up to 60 seconds.
#
# Preview. Every installation is simulated first. When the simulated
# transaction would upgrade or remove an installed package, the script
# lists those packages and refuses before anything is installed.
#
# Enforcement. The real installation names every package of the simulated
# transaction with the version that the simulation showed, and runs with
# --no-install-recommends --no-remove --trivial-only. The package manager
# is thereby instructed to install no recommended package, to abort on
# any removal, and to abort wherever it would otherwise ask for a
# confirmation. Such an abort means that the server changed since the
# preview, and the script is run again.
#
# Limit. The preview and the installation are separate runs of the
# package manager, and the script holds no lock across them. These rules
# do not guarantee that the installed transaction equals the previewed
# one: another package operation that runs on the server at the same time
# can change which packages are installed or upgraded without an abort.
#
# Signatures. The package manager verifies every package against the key
# of its source, the packages of Docker against the key of step 2. No
# command of this script switches that verification off.
#
# Nothing for display. The script installs no package in order to display
# something. gpg is not among the packages that it installs.
#
# Network access. These steps need access from the server to the package
# sources of the distribution and to download.docker.com. A server
# without it is prepared by installing Docker Engine by other means.

# package_manager runs apt-get with the lock wait of 60 seconds and
# without a question: the script has no input, and the configuration of a
# package takes its default answers.
package_manager() {
	DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=60 "$@"
}

# refresh_lists refreshes the package lists. A source that cannot be
# refreshed is a failure, so that no installation works with old lists.
#
# The package manager ends at once while another process holds the lock
# of the package lists, and its error names the lock file. Only then is
# the refresh tried again, every 2 seconds for up to 60 seconds, which
# are 30 further attempts. Every other error ends the step at once. What
# the package manager writes to standard error is kept to look for the
# name of the lock file, and passed on as it is.
refresh_lists() {
	say 'refreshing the package lists'
	lists_lock=/var/lib/apt/lists/lock
	for attempt in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 24 25 26 27 28 29 30 last; do
		{
			refresh_errors=$(package_manager --error-on=any update 2>&1 >&3)
			refresh_status=$?
		} 3>&1
		[ -z "$refresh_errors" ] || printf '%s\n' "$refresh_errors" >&2
		[ "$refresh_status" -eq 0 ] && return 0
		case "$refresh_errors" in
		*"$lists_lock"*) ;;
		*) fail 'the package lists could not be refreshed' ;;
		esac
		[ "$attempt" != last ] ||
			fail 'the package lists could not be refreshed: another process held their lock for 60 seconds'
		say 'another process holds the lock of the package lists; trying again'
		sleep 2
	done
}

# is_installed reports whether the package $1 is installed.
is_installed() {
	status=$(dpkg-query -W -f '${Status}' -- "$1" 2>/dev/null) || return 1
	case "$status" in
	*'install ok installed'*) return 0 ;;
	esac
	return 1
}

# install_packages installs the packages "$@" under the package rules.
install_packages() {
	say "simulating the installation of: $*"
	plan=$(package_manager --simulate --no-install-recommends install -- "$@") ||
		fail 'the package manager could not simulate the installation'
	upgraded=''
	removed=''
	set --
	while [ -n "$plan" ]; do
		line=${plan%%"$newline"*}
		case "$plan" in
		*"$newline"*) plan=${plan#*"$newline"} ;;
		*) plan='' ;;
		esac
		case "$line" in
		'Inst '*)
			# "Inst NAME (VERSION ..." installs a package that is missing.
			# "Inst NAME [OLD] (NEW ..." changes an installed package.
			package=${line#Inst }
			detail=${package#* }
			package=${package%% *}
			case "$detail" in
			'('*)
				version=${detail#'('}
				version=${version%% *}
				version=${version%')'}
				case "$package=$version" in
				=* | *= | *[!A-Za-z0-9.+~:=-]*) fail "the simulation showed a line that this script cannot read: $line" ;;
				esac
				set -- "$@" "$package=$version"
				;;
			'['*) upgraded="$upgraded $package" ;;
			*) fail "the simulation showed a line that this script cannot read: $line" ;;
			esac
			;;
		'Remv '* | 'Purg '*)
			package=${line#* }
			removed="$removed ${package%% *}"
			;;
		esac
	done
	if [ -n "$upgraded$removed" ]; then
		[ -z "$upgraded" ] || say "the installation would upgrade:$upgraded"
		[ -z "$removed" ] || say "the installation would remove:$removed"
		refuse "the installation would change installed packages, which this script never requests. To upgrade:${upgraded:- none}. To remove:${removed:- none}. Nothing was installed"
	fi
	[ "$#" -gt 0 ] || fail 'the simulation showed no package to install'
	say "installing: $*"
	package_manager --no-install-recommends --no-remove --trivial-only install -- "$@" ||
		fail 'the package manager did not complete the installation. If it aborted because of a removal or because the operation is not trivial, the server changed since the preview: run the script again'
}
`

// setupTemporary holds the temporary directory of step 2 and the check of
// the fingerprint.
const setupTemporary = `
# make_temporary creates the private temporary directory of step 2. It is
# the only file of this script outside the paths that its steps name.
make_temporary() {
	[ -z "$temporary" ] || return 0
	temporary=$(mktemp -d "${TMPDIR:-/tmp}/$name-setup.XXXXXXXXXX") ||
		fail 'the temporary directory could not be created'
}

# remove_temporary removes the temporary directory. It runs at the end of
# step 2 and when the script ends, also after a failure and after a
# signal that the script can catch.
remove_temporary() {
	if [ -n "$temporary" ]; then
		rm -rf -- "$temporary"
		temporary=''
	fi
}

# check_fingerprint compares the fingerprint of the key in the file $1
# with the one that starshift knows, and refuses with the words $2 when
# they differ. With gpg present it prints the fingerprint of the key.
# Without gpg it prints that the fingerprint was not checked and prints
# the expected fingerprint. gpg works in the temporary directory and
# keeps nothing.
check_fingerprint() {
	if ! command -v gpg >/dev/null 2>&1; then
		say 'gpg is not installed: the fingerprint of the key was not checked'
		say "the expected fingerprint is $key_fingerprint"
		say 'the authenticity of the key rests on the HTTPS connection to download.docker.com'
		return 0
	fi
	[ -d "$temporary/gnupg" ] || mkdir -m 0700 -- "$temporary/gnupg" ||
		fail 'the temporary directory could not be used'
	listing=$(gpg --homedir "$temporary/gnupg" --batch --no-tty --no-autostart --with-colons --show-keys -- "$1" 2>/dev/null) || listing=''
	# The listing holds one line "pub" for every key of the file, and the
	# first line "fpr" after it carries the fingerprint of that key.
	equal=no
	other=no
	primary=no
	while [ -n "$listing" ]; do
		line=${listing%%"$newline"*}
		case "$listing" in
		*"$newline"*) listing=${listing#*"$newline"} ;;
		*) listing='' ;;
		esac
		case "$line" in
		pub:*) primary=yes ;;
		fpr:*)
			[ "$primary" = yes ] || continue
			primary=no
			found=${line#fpr:::::::::}
			found=${found%%:*}
			case "$found" in
			'' | *[!0-9A-F]*) found='unreadable' ;;
			esac
			say "the key has the fingerprint $found"
			if [ "$found" = "$key_fingerprint" ]; then
				equal=yes
			else
				other=yes
			fi
			;;
		esac
	done
	if [ "$equal" != yes ] || [ "$other" != no ]; then
		say "the expected fingerprint is $key_fingerprint"
		refuse "$2"
	fi
	say 'the fingerprint equals the one that starshift knows'
}
`

// setupEngine asks the engine of the server and verifies it.
const setupEngine = `
# read_engine asks the engine that answers on /var/run/docker.sock for its
# identity, its version, the host name and the kernel release that it
# reports, the version of the control groups, the state of Swarm mode and
# its security options. The variables that could select another engine
# are removed. It returns 1 when no engine answers.
read_engine() {
	[ -S /var/run/docker.sock ] || return 1
	command -v docker >/dev/null 2>&1 || return 1
	facts=$(env -u DOCKER_HOST -u DOCKER_CONTEXT -u DOCKER_TLS -u DOCKER_TLS_VERIFY -u DOCKER_CERT_PATH -u DOCKER_CONFIG -u DOCKER_API_VERSION docker --host unix:///var/run/docker.sock info --format '` + engineInfoFormat + `' 2>/dev/null) || return 1
	engine_id=''
	engine_version=''
	engine_name=''
	engine_kernel=''
	engine_cgroup=''
	engine_swarm=''
	engine_security=''
	while [ -n "$facts" ]; do
		line=${facts%%"$newline"*}
		case "$facts" in
		*"$newline"*) facts=${facts#*"$newline"} ;;
		*) facts='' ;;
		esac
		case "$line" in
		id=*) engine_id=${line#id=} ;;
		version=*) engine_version=${line#version=} ;;
		name=*) engine_name=${line#name=} ;;
		kernel=*) engine_kernel=${line#kernel=} ;;
		cgroup=*) engine_cgroup=${line#cgroup=} ;;
		swarm=*) engine_swarm=${line#swarm=} ;;
		security=*) engine_security=${line#security=} ;;
		esac
	done
	[ -n "$engine_id" ] && [ -n "$engine_version" ]
}

# require_local_engine refuses unless the engine that answers on
# /var/run/docker.sock is the engine of this server: the host name and
# the kernel release of the server equal those that the engine reports.
require_local_engine() {
	server_name=$(uname -n) || fail 'the host name of the server cannot be read'
	server_kernel=$(uname -r) || fail 'the kernel release of the server cannot be read'
	if [ "$engine_name" != "$server_name" ] || [ "$engine_kernel" != "$server_kernel" ]; then
		refuse "the engine that answers on /var/run/docker.sock is not the engine of this server: it reports the host name \"$engine_name\" and the kernel release \"$engine_kernel\", and the server has \"$server_name\" and \"$server_kernel\""
	fi
}

# engine_version_is_supported reports whether the version $1 of an engine
# is 29.8.2 or later. A version before the release of 29.8.2, such as
# 29.8.2-rc.1, is older.
engine_version_is_supported() {
	numbers=${1%%[!0-9.]*}
	suffix=${1#"$numbers"}
	case "$numbers" in
	*.*.*) ;;
	*) return 1 ;;
	esac
	major=${numbers%%.*}
	minor=${numbers#*.}
	patch=${minor#*.}
	minor=${minor%%.*}
	patch=${patch%%.*}
	for number in "$major" "$minor" "$patch"; do
		case "$number" in
		'' | *[!0-9]* | ?????*) return 1 ;;
		esac
	done
	if [ "$major" -ne 29 ]; then
		[ "$major" -gt 29 ]
		return
	fi
	if [ "$minor" -ne 8 ]; then
		[ "$minor" -gt 8 ]
		return
	fi
	if [ "$patch" -ne 2 ]; then
		[ "$patch" -gt 2 ]
		return
	fi
	case "$suffix" in
	-*) return 1 ;;
	esac
	return 0
}

# verify_engine refuses an engine that starshift cannot use: one that is
# not the engine of this server, is older than 29.8.2, runs in rootless
# mode, lacks control groups version 2 or built-in seccomp, or has Swarm
# mode active. An engine that does not answer is reported and left as it
# is: this script neither starts nor enables the Docker service.
verify_engine() {
	read_engine ||
		fail 'Docker Engine does not answer on /var/run/docker.sock. This script neither starts nor enables the Docker service, and the engine is left as it is. Start the Docker service and run the script again'
	require_local_engine
	engine_version_is_supported "$engine_version" ||
		refuse "the engine is older than 29.8.2: it reports the version \"$engine_version\""
	case "$engine_security " in
	*' name=rootless '* | *' name=rootless,'*) refuse 'the engine runs in rootless mode' ;;
	esac
	[ "$engine_cgroup" = 2 ] ||
		refuse "the engine lacks control groups version 2: it reports the version \"$engine_cgroup\""
	case "$engine_security " in
	*' name=seccomp,profile=builtin '*) ;;
	*) refuse 'the engine lacks built-in seccomp' ;;
	esac
	[ "$engine_swarm" = inactive ] ||
		refuse "the engine has Swarm mode active: it reports the state \"$engine_swarm\""
	say "the engine $engine_id answers with the version $engine_version"
}
`

// setupSocketGroup determines the group of the Docker socket.
const setupSocketGroup = `
# read_socket_group determines the group of the Docker socket.
read_socket_group() {
	[ -S /var/run/docker.sock ] ||
		fail '/var/run/docker.sock is no socket, so the group of the Docker socket is not known. Docker Engine must be installed and its socket present'
	socket_group=$(stat -L -c %G -- /var/run/docker.sock) ||
		fail 'the group of /var/run/docker.sock cannot be read'
	case "$socket_group" in
	'' | UNKNOWN | *[!A-Za-z0-9_.-]*) fail 'the group of /var/run/docker.sock has no name that this script can use' ;;
	esac
}
`

// setupStep1 is step 1.
const setupStep1 = `
# Step 1. Refreshes the package lists and installs ca-certificates and
# curl. A package that is installed is not named, so that it is not
# upgraded.
#
# Refused when a package rule is broken.
step_1() {
	where='step 1'
	set --
	is_installed ca-certificates || set -- "$@" ca-certificates
	is_installed curl || set -- "$@" curl
	if [ "$#" -eq 0 ]; then
		say 'present: ca-certificates and curl are installed'
		return 0
	fi
	read_platform
	refresh_lists
	install_packages "$@"
	say 'ca-certificates and curl are installed'
}
`

// setupStep2 is step 2.
const setupStep2 = `
# Step 2. Downloads the key that signs the packages of Docker over HTTPS
# from download.docker.com into a private temporary directory, and stores
# it as /etc/apt/keyrings/docker.asc. With gpg present it prints the
# fingerprint of the downloaded key and compares it with the one that
# starshift knows. Without gpg it prints that the fingerprint was not
# checked and prints the expected fingerprint; the authenticity of the
# key then rests on the HTTPS connection. A key that is stored already is
# compared in the same way and is never rewritten.
#
# Refused when the fingerprints differ; the key is not stored.
#
# The temporary directory is removed when the script ends, also after a
# failure and after a signal that the script can catch. Nothing that the
# script downloads is passed to a shell: the key is data for the package
# manager, and no installation script is downloaded, printed or run.
step_2() {
	where='step 2'
	key_file=/etc/apt/keyrings/docker.asc
	temporary=''
	trap remove_temporary EXIT
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	if [ -e "$key_file" ] || [ -L "$key_file" ]; then
		if [ -L "$key_file" ] || [ ! -f "$key_file" ]; then
			fail "$key_file exists and is no regular file. It is left as it is"
		fi
		make_temporary
		check_fingerprint "$key_file" "the key in $key_file has another fingerprint than the one that starshift knows. It is left as it is"
		remove_temporary
		say "present: $key_file exists"
		return 0
	fi
	read_platform
	case "$os_id" in
	debian) key_address=https://download.docker.com/linux/debian/gpg ;;
	*) key_address=https://download.docker.com/linux/ubuntu/gpg ;;
	esac
	command -v curl >/dev/null 2>&1 || fail 'curl is not installed. Step 1 installs it'
	make_temporary
	say "downloading $key_address"
	curl --fail --silent --show-error --proto '=https' --tlsv1.2 --max-time 120 --max-filesize 65536 --output "$temporary/docker.asc" "$key_address" ||
		fail 'the key could not be downloaded'
	first_line=''
	IFS= read -r first_line <"$temporary/docker.asc" || :
	[ "$first_line" = '-----BEGIN PGP PUBLIC KEY BLOCK-----' ] ||
		fail 'the downloaded file is no public key in text form. It is not stored'
	check_fingerprint "$temporary/docker.asc" 'the fingerprints differ. The key is not stored'
	[ -d /etc/apt/keyrings ] || install -d -m 0755 -- /etc/apt/keyrings ||
		fail 'the directory /etc/apt/keyrings could not be created'
	install -m 0644 -- "$temporary/docker.asc" "$key_file" ||
		fail "the key could not be stored as $key_file"
	remove_temporary
	say "stored the key as $key_file"
}
`

// setupStep3 is step 3.
const setupStep3 = `
# Step 3. Writes the package source
# /etc/apt/sources.list.d/docker.sources for the distribution, the
# release and the architecture of the server, bound to the key of step 2
# with Signed-By. The step does nothing when a source for the repository
# of Docker exists at that moment; an existing source is never rewritten.
step_3() {
	where='step 3'
	key_file=/etc/apt/keyrings/docker.asc
	source_file=/etc/apt/sources.list.d/docker.sources
	existing=$(grep -r -l -E --include='*.list' --include='*.sources' '^[^#]*download\.docker\.com/linux/' /etc/apt/sources.list /etc/apt/sources.list.d 2>/dev/null) || :
	if [ -n "$existing" ]; then
		say 'present: a package source for the repository of Docker exists in:'
		printf '%s\n' "$existing"
		return 0
	fi
	if [ -e "$source_file" ] || [ -L "$source_file" ]; then
		fail "$source_file exists and names no repository of Docker. An existing source is never rewritten"
	fi
	[ -f "$key_file" ] || fail "the key $key_file is missing. Step 2 stores it"
	[ -d /etc/apt/sources.list.d ] || fail '/etc/apt/sources.list.d is no directory'
	read_platform
	case "$os_id" in
	debian) source_address=https://download.docker.com/linux/debian ;;
	*) source_address=https://download.docker.com/linux/ubuntu ;;
	esac
	# The file is created and never replaces a file that appeared in the
	# meantime.
	(
		set -C
		printf 'Types: deb\nURIs: %s\nSuites: %s\nComponents: stable\nArchitectures: %s\nSigned-By: %s\n' "$source_address" "$os_codename" "$architecture" "$key_file" >"$source_file"
	) || fail "$source_file could not be written"
	say "wrote $source_file for $os_id $os_codename on $architecture"
}
`

// setupStep4 is step 4.
const setupStep4 = `
# Step 4. Installs docker-ce, docker-ce-cli and containerd.io in the
# newest stable version of the repository, without a pinned version or a
# hold, and verifies the engine. A package that is installed is not
# named.
#
# Refused when a package rule is broken; when the engine is older than
# 29.8.2, runs in rootless mode, lacks control groups version 2 or
# built-in seccomp, or has Swarm mode active; and when the engine that
# answers on /var/run/docker.sock is not the engine of the server.
#
# The script neither starts nor enables the Docker service by commands of
# its own; the packages do so. An installed engine that is stopped or not
# enabled is reported and left as it is.
step_4() {
	where='step 4'
	set --
	is_installed docker-ce || set -- "$@" docker-ce
	is_installed docker-ce-cli || set -- "$@" docker-ce-cli
	is_installed containerd.io || set -- "$@" containerd.io
	if [ "$#" -eq 0 ]; then
		say 'present: docker-ce, docker-ce-cli and containerd.io are installed'
	else
		read_platform
		refresh_lists
		install_packages "$@"
	fi
	verify_engine
	if command -v systemctl >/dev/null 2>&1 && ! systemctl --quiet is-enabled docker.service >/dev/null 2>&1; then
		say 'note: the Docker service is not enabled to start when the server boots. It is left as it is'
	fi
}
`

// setupStep5 is step 5.
const setupStep5 = `
# Step 5. Adds the account to the group of the Docker socket. This grants
# the account access that is equivalent to root on this server: whoever
# can use the Docker socket can read and change every file of the server.
# The account is the one that invoked sudo or, when the script is run
# directly as root, the first argument of the script. The step is never
# for the account root, and it creates no account.
#
# Refused when no account is given.
step_5() {
	where='step 5'
	account=${SUDO_USER:-}
	if [ -z "$account" ] || [ "$account" = root ]; then
		account=$first_argument
	fi
	[ -n "$account" ] ||
		refuse 'no account is given. Run the script through sudo as the account, or as root with the account as the first argument'
	[ "$account" != root ] ||
		refuse 'the account root is given. It needs no membership, and this step is never for root'
	case "$account" in
	[-.]* | *[!A-Za-z0-9_.-]*) refuse 'the account that is given is no account name' ;;
	esac
	id -u -- "$account" >/dev/null 2>&1 ||
		fail "the account \"$account\" does not exist on the server. This script creates no account"
	read_socket_group
	members=$(id -n -G -- "$account") || fail "the groups of the account \"$account\" cannot be read"
	case " $members " in
	*" $socket_group "*)
		say "present: the account \"$account\" is a member of the group \"$socket_group\""
		return 0
		;;
	esac
	usermod -a -G "$socket_group" -- "$account" ||
		fail "the account \"$account\" could not be added to the group \"$socket_group\""
	say "added the account \"$account\" to the group \"$socket_group\". This grants access equivalent to root. It takes effect at the next login of the account"
}
`

// setupStep6 is step 6.
const setupStep6 = `
# Step 6. Creates the state directory /var/lib/starshift with its access
# rights: the user root, the group of the Docker socket and the mode
# 2770, and in it the directory of the lock files. A state directory that
# exists with other access rights receives these.
#
# Refused when the path or /var/lib is a symbolic link, when the path
# exists and is no directory, and when the file system that holds it is a
# network file system or a file system in user space.
step_6() {
	where='step 6'
	state_directory=/var/lib/$name
	changed=no
	[ ! -L /var/lib ] || refuse '/var/lib is a symbolic link'
	[ -d /var/lib ] || fail '/var/lib is no directory'
	[ ! -L "$state_directory" ] || refuse "$state_directory is a symbolic link"
	if [ -e "$state_directory" ] && [ ! -d "$state_directory" ]; then
		refuse "$state_directory exists and is no directory"
	fi
	if [ -d "$state_directory" ]; then
		holder=$state_directory
	else
		holder=/var/lib
	fi
	file_system=$(stat -f -c %T -- "$holder") || fail "the file system of $holder cannot be read"
	case "$file_system" in
	nfs* | cifs | smb* | ceph | afs | k-afs | auristorfs | coda | ncp | v9fs | 9p | lustre | gfs* | gpfs | ocfs2 | panfs | pvfs2 | snfs | acfs | fhgfs | ibrix | vxfs | vboxsf | vmhgfs | prl_fs | fuse*)
		refuse "the file system that holds $state_directory is \"$file_system\": a network file system or a file system in user space. The state directory needs a local file system"
		;;
	esac
	if [ -L "$state_directory/locks" ]; then
		refuse "$state_directory/locks is a symbolic link"
	fi
	if [ -e "$state_directory/locks" ] && [ ! -d "$state_directory/locks" ]; then
		refuse "$state_directory/locks exists and is no directory"
	fi
	read_socket_group
	for directory in "$state_directory" "$state_directory/locks"; do
		if [ ! -d "$directory" ]; then
			mkdir -m 2770 -- "$directory" || fail "$directory could not be created"
			changed=yes
			say "created $directory"
		fi
		rights=$(stat -c '%U %G %a' -- "$directory") || fail "the access rights of $directory cannot be read"
		if [ "$rights" != "root $socket_group 2770" ]; then
			# The mode follows the owner, because a change of the owner can
			# clear the set-group-ID bit.
			if ! chown -- "root:$socket_group" "$directory" || ! chmod -- 2770 "$directory"; then
				fail "the access rights of $directory could not be set"
			fi
			changed=yes
			say "set the access rights of $directory to root, $socket_group and 2770. They were: $rights"
		fi
	done
	if [ "$changed" = no ]; then
		say "present: $state_directory exists with its access rights"
		return 0
	fi
	# The new entries are made durable before anything refers to them.
	sync -- "$state_directory/locks" "$state_directory" /var/lib ||
		fail "$state_directory could not be flushed"
}
`

// setupStep7 is step 7.
const setupStep7 = `
# Step 7. Completes the state directory for the engine of the server, as
# the last step: it writes the file VERSION, which names the engine. A
# server is prepared only then. A state directory that was set up for
# another engine is set up for the engine that answers. A file VERSION
# with any other content is left as it is.
step_7() {
	where='step 7'
	state_directory=/var/lib/$name
	version_file=$state_directory/VERSION
	if [ -L "$state_directory" ] || [ ! -d "$state_directory" ]; then
		fail "the state directory $state_directory is missing. Step 6 creates it"
	fi
	read_engine ||
		fail 'Docker Engine does not answer on /var/run/docker.sock, so the state directory cannot be completed for it. This script neither starts nor enables the Docker service'
	require_local_engine
	case "$engine_id" in
	*[!A-Za-z0-9:_-]*) fail 'the engine reports an identity that this script cannot write' ;;
	esac
	before='{
  "format": 1,
  "min_tool": "1.0",
  "engine_id": "'
	after='"
}'
	if [ -L "$version_file" ]; then
		refuse "$version_file is a symbolic link"
	fi
	if [ -e "$version_file" ]; then
		[ -f "$version_file" ] || refuse "$version_file exists and is no regular file"
		content=$(head -c 4096 -- "$version_file") || fail "$version_file cannot be read"
		if [ "$content" = "$before$engine_id$after" ]; then
			say "present: the state directory is set up for the engine $engine_id"
			return 0
		fi
		case "$content" in
		"$before"*"$after")
			other=${content#"$before"}
			other=${other%"$after"}
			case "$other" in
			'' | *[!A-Za-z0-9:_-]*) refuse "$version_file has a content that this script does not write. It is left as it is" ;;
			esac
			say "the state directory was set up for the engine $other. It is now set up for the engine that answers"
			;;
		*) refuse "$version_file has a content that this script does not write. It is left as it is" ;;
		esac
	fi
	# The file is written under another name, flushed and renamed over its
	# final name, and the directory is flushed: a reader finds the former
	# content or the new one, never a part.
	rm -f -- "$state_directory/.VERSION.tmp" || fail 'the file VERSION could not be written'
	if ! printf '%s\n' "$before$engine_id$after" >"$state_directory/.VERSION.tmp" ||
		! chmod -- 0660 "$state_directory/.VERSION.tmp" ||
		! sync -- "$state_directory/.VERSION.tmp" ||
		! mv -f -T -- "$state_directory/.VERSION.tmp" "$version_file" ||
		! sync -- "$state_directory"; then
		rm -f -- "$state_directory/.VERSION.tmp"
		fail 'the file VERSION could not be written'
	fi
	say "wrote $version_file for the engine $engine_id"
}
`

// setupMainHead and setupMainFoot enclose the calls of the pending steps.
// The last line of the script is the epilogue of every fixed script: one
// compound command that ends the shell. A text that arrives cut is either
// a syntax error or defines functions that nothing calls.
const (
	setupMainHead = `
main() {
	exec </dev/null
	[ "$(id -u)" = 0 ] || fail 'this script must be run as root'
`
	setupMainFoot = `	printf 'done: every step of this script is complete\n'
	exit 0
}
` + epilogue
)
