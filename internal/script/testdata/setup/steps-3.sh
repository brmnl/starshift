#!/bin/sh
# Setup script of starshift for one server.
#
# starshift printed this script so that it can be read before it is run.
# It holds the steps that were pending on the server at that moment:
#
#   step 3  writes the package source of Docker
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

main() {
	exec </dev/null
	[ "$(id -u)" = 0 ] || fail 'this script must be run as root'
	step_3
	printf 'done: every step of this script is complete\n'
	exit 0
}
{ main; exit 70; }
