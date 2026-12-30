#!/bin/sh
# Setup script of starshift for one server.
#
# starshift printed this script so that it can be read before it is run.
# It holds the steps that were pending on the server at that moment:
#
#   step 6  creates the state directory /var/lib/starshift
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

main() {
	exec </dev/null
	[ "$(id -u)" = 0 ] || fail 'this script must be run as root'
	step_6
	printf 'done: every step of this script is complete\n'
	exit 0
}
{ main; exit 70; }
