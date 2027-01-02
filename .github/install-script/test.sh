#!/bin/sh
# Tests install.sh of a release with the files of that release (DST-045):
# a fresh installation, a second run that finds it up to date, a run with
# the version pinned, and the update of an older binary; for a pre-release,
# that the script refuses it and installs nothing. The release
# pipeline runs it in containers of the Linux userspaces of DST-020 and
# natively on the runners, against "go run ./internal/tools/release serve"
# on the loopback address, which stands in for GitHub.
#
#   test.sh SCRIPT BASE VERSION ARCHIVE CHECK
#
# SCRIPT is install.sh of the release, BASE the address of the server,
# VERSION the version of the release, ARCHIVE the archive of the platform,
# whose binary the installed one must equal, and CHECK the verification
# that the script must report: checksum, cosign or gh. As root the script
# installs into /usr/local/bin, otherwise into ~/.local/bin of a new home
# folder.
set -eu

script=$1
base=$2
version=$3
archive=$4
check=$5

fail() {
	echo "::error::$*"
	exit 1
}

# A container image may lack the programs that install.sh needs besides
# those of POSIX; they are added with the package manager of the image.
missing=
for tool in curl tar gzip; do
	if ! command -v "$tool" >/dev/null 2>&1; then
		missing="$missing $tool"
	fi
done
if [ -n "$missing" ]; then
	echo "Adding the programs that the image lacks:$missing"
	if command -v apt-get >/dev/null 2>&1; then
		apt-get update -qq
		# shellcheck disable=SC2086 # One word per program.
		DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends $missing >/dev/null
	elif command -v dnf >/dev/null 2>&1; then
		# shellcheck disable=SC2086 # One word per program.
		dnf install -y -q $missing
	elif command -v pacman >/dev/null 2>&1; then
		# shellcheck disable=SC2086 # One word per program.
		pacman -Sy --noconfirm --needed $missing >/dev/null
	else
		fail "The programs$missing are missing, and no known package manager adds them."
	fi
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
HOME=$work/home
export HOME
mkdir "$HOME"
printf '# profile\n' >"$HOME/.profile"
if [ "$(id -u)" = 0 ]; then
	dir=/usr/local/bin
else
	dir=$HOME/.local/bin
fi
binary=$dir/starshift
mkdir "$work/expected"
tar -xzf "$archive" -C "$work/expected" starshift

# run runs install.sh with the arguments and writes its output to
# $work/out, and shows it.
run() {
	echo "+ sh install.sh $*"
	status=0
	sh "$script" --base-url "$base" "$@" >"$work/out" 2>&1 || status=$?
	cat "$work/out"
	if [ "$status" != 0 ]; then
		fail "install.sh $* ended with the exit status $status."
	fi
}

holds() {
	grep -F -q -- "$1" "$work/out"
}

# The script uses only POSIX utilities beside those that install.sh
# needs, so that it runs in each image as the image comes.
inode() {
	# shellcheck disable=SC2012 # ls -i is the portable way to the inode.
	line=$(ls -i "$1")
	line=${line#"${line%%[! ]*}"}
	echo "${line%% *}"
}

same() {
	[ "$(cksum <"$1")" = "$(cksum <"$2")" ]
}

# A pre-release, such as a pre-release of the project or a rehearsal of the
# release pipeline (DST-009), is never installed (DST-045): the script
# refuses it as the latest release with the exit status 1 and as the pinned
# version with the exit status 2, and installs nothing.
case $version in
*-*)
	for pinned in "" "$version"; do
		status=0
		if [ -z "$pinned" ]; then
			echo "+ sh install.sh"
			sh "$script" --base-url "$base" >"$work/out" 2>&1 || status=$?
			want=1 text="which is no stable version"
		else
			echo "+ sh install.sh --version $pinned"
			sh "$script" --base-url "$base" --version "$pinned" >"$work/out" 2>&1 || status=$?
			want=2 text="is a pre-release"
		fi
		cat "$work/out"
		if [ "$status" != "$want" ]; then
			fail "install.sh ${pinned:+--version $pinned }ended with the exit status $status, not $want."
		fi
		holds "$text" || fail "install.sh did not refuse the pre-release $version."
		if [ -e "$binary" ]; then
			fail "install.sh installed the pre-release $version."
		fi
	done
	echo "install.sh of $version on $(uname -s) $(uname -m) as account $(id -u): the pre-release is refused as the latest release and as the pinned version, and nothing is installed."
	exit 0
	;;
esac

# A fresh installation.
if [ -e "$binary" ]; then
	fail "$binary exists before the fresh installation."
fi
run
same "$work/expected/starshift" "$binary" || fail "The installed binary differs from the binary of $(basename "$archive")."
if [ "$("$binary" version --short)" != "$version" ]; then
	fail "The installed binary does not report the version $version."
fi
# shellcheck disable=SC2012 # The mode as ls shows it.
if [ "$(ls -l "$binary" | cut -c 1-10)" != -rwxr-xr-x ]; then
	fail "The installed binary does not have the mode 0755."
fi
case $check in
checksum) holds "only the checksum of" || fail "install.sh did not state that only the checksum was checked." ;;
cosign) holds "Verified the signature of checksums.txt with cosign" || fail "install.sh did not verify the signature with cosign." ;;
gh) holds "Verified the checksum and the provenance" || fail "install.sh did not verify the provenance with gh." ;;
*) fail "The check $check is unknown." ;;
esac

# Up to date, with and without the version: nothing changes.
installed=$(inode "$binary")
for pinned in "" "$version"; do
	if [ -n "$pinned" ]; then
		run --version "$pinned"
	else
		run
	fi
	holds "is up to date. Nothing was changed." || fail "install.sh did not state that starshift is up to date."
	if [ "$(inode "$binary")" != "$installed" ]; then
		fail "install.sh replaced a binary that was up to date."
	fi
done

# The update of an older binary: a new file takes its place.
printf '#!/bin/sh\necho 0.0.1\n' >"$binary"
chmod 0755 "$binary"
older=$(inode "$binary")
run
holds "from 0.0.1 to $version." || fail "install.sh did not state the update."
same "$work/expected/starshift" "$binary" || fail "The updated binary differs from the binary of $(basename "$archive")."
if [ "$(inode "$binary")" = "$older" ]; then
	fail "install.sh wrote the older binary again instead of renaming a new file into its place."
fi
for file in "$dir"/.starshift.*; do
	if [ -e "$file" ]; then
		fail "install.sh left the temporary file $file."
	fi
done
if [ "$(cat "$HOME/.profile")" != "# profile" ]; then
	fail "install.sh changed a start-up file."
fi

echo "install.sh of $version on $(uname -s) $(uname -m) as account $(id -u): the fresh installation ($check), up to date, and the update passed."
