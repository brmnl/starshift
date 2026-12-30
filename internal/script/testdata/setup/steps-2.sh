#!/bin/sh
# Setup script of starshift for one server.
#
# starshift printed this script so that it can be read before it is run.
# It holds the steps that were pending on the server at that moment:
#
#   step 2  downloads and stores the key that signs the packages of Docker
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

main() {
	exec </dev/null
	[ "$(id -u)" = 0 ] || fail 'this script must be run as root'
	step_2
	printf 'done: every step of this script is complete\n'
	exit 0
}
{ main; exit 70; }
