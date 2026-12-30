#!/bin/sh
# Setup script of starshift for one server.
#
# starshift printed this script so that it can be read before it is run.
# It holds the steps that were pending on the server at that moment:
#
#   step 7  completes the state directory for the engine of the server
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

main() {
	exec </dev/null
	[ "$(id -u)" = 0 ] || fail 'this script must be run as root'
	step_7
	printf 'done: every step of this script is complete\n'
	exit 0
}
{ main; exit 70; }
