#!/bin/sh
# Setup script of starshift for one server.
#
# starshift printed this script so that it can be read before it is run.
# It holds the steps that were pending on the server at that moment:
#
#   step 4  installs Docker Engine from its repository and verifies it
#
# Run it as root on that server, for example with "sudo sh setup.sh".
#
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
# It changes no group membership.

# The two values that starshift wrote into this script: its own name and
# the fingerprint of the key that signs the packages of Docker.
# Everything else, the distribution, its release name and the
# architecture among it, is determined on the server when the script runs.
name='starshift'
key_fingerprint='9DC858229FC7DD38854AE2D88D81803C0EBFCD88'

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

# read_engine asks the engine that answers on /var/run/docker.sock for its
# identity, its version, the host name and the kernel release that it
# reports, the version of the control groups, the state of Swarm mode and
# its security options. The variables that could select another engine
# are removed. It returns 1 when no engine answers.
read_engine() {
	[ -S /var/run/docker.sock ] || return 1
	command -v docker >/dev/null 2>&1 || return 1
	facts=$(env -u DOCKER_HOST -u DOCKER_CONTEXT -u DOCKER_TLS -u DOCKER_TLS_VERIFY -u DOCKER_CERT_PATH -u DOCKER_CONFIG -u DOCKER_API_VERSION docker --host unix:///var/run/docker.sock info --format 'id={{.ID}}
version={{.ServerVersion}}
name={{.Name}}
kernel={{.KernelVersion}}
cgroup={{.CgroupVersion}}
swarm={{.Swarm.LocalNodeState}}
security={{range .SecurityOptions}} {{.}}{{end}}' 2>/dev/null) || return 1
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

main() {
	exec </dev/null
	[ "$(id -u)" = 0 ] || fail 'this script must be run as root'
	step_4
	printf 'done: every step of this script is complete\n'
	exit 0
}
{ main; exit 70; }
