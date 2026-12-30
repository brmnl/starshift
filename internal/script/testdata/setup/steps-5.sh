#!/bin/sh
# Setup script of starshift for one server.
#
# starshift printed this script so that it can be read before it is run.
# It holds the steps that were pending on the server at that moment:
#
#   step 5  adds the account to the group of the Docker socket
#
# Run it as root on that server, for example with "sudo sh setup.sh".
# Step 5 acts on the account that invoked sudo. When the script is run
# directly as root, the account is its first argument, as in
# "sh setup.sh ACCOUNT".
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
# It changes a group membership only in step 5.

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

# The first argument of the script names the account of step 5 when the
# script is run directly as root.
first_argument=${1:-}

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

main() {
	exec </dev/null
	[ "$(id -u)" = 0 ] || fail 'this script must be run as root'
	step_5
	printf 'done: every step of this script is complete\n'
	exit 0
}
{ main; exit 70; }
