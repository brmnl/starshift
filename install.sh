#!/bin/sh
# Installs starshift from a release of github.com/brmnl/starshift
# (docs/spec/17-distribution-and-compatibility.md, DST-045).
#
#   sh -c "$(curl -fsSL https://github.com/brmnl/starshift/releases/latest/download/install.sh)"
#   sh install.sh [--version X.Y.Z] [--prefix DIR] [--quiet]
#
# The script downloads the archive of this platform and checksums.txt of
# one release over HTTPS, checks the archive against checksums.txt, verifies
# the signature of checksums.txt with cosign or the provenance of the
# archive with gh where one of them is installed, and installs the binary
# of the archive unchanged. It uses no sudo and changes no start-up file of
# a shell. "sh install.sh --help" lists the options.
#
# The whole script is the function main, which the last line calls: a
# download that was cut off defines no complete function and runs nothing.

main() {
	set -eu

	repository=brmnl/starshift
	workflow=.github/workflows/release.yml
	issuer=https://token.actions.githubusercontent.com
	base=https://github.com/$repository
	proto='=https'
	version=
	prefix=
	quiet=
	tmp=
	partial=

	say() {
		if [ -z "$quiet" ]; then
			printf '%s\n' "$*"
		fi
	}
	warn() {
		printf 'install.sh: %s\n' "$*" >&2
	}
	fail() {
		printf 'install.sh: %s\n' "$*" >&2
		exit 1
	}
	usage_error() {
		printf 'install.sh: %s\nRun "sh install.sh --help" for the options.\n' "$*" >&2
		exit 2
	}
	usage() {
		cat <<EOF
Installs starshift from a release of github.com/$repository.

Usage: sh install.sh [options]

Options:
  --version X.Y.Z   Install this version instead of the latest release.
                    Pre-releases are not installed by this script.
  --prefix DIR      Install into DIR/bin instead of ~/.local/bin, or
                    /usr/local/bin when run as root. DIR is an absolute path.
  --quiet           Print only warnings and errors.
  --base-url URL    For tests only: the address that stands for
                    https://github.com/$repository. It starts with https://,
                    or with http://127.0.0.1 or http://[::1] for a server on
                    the loopback address.
  --help            Print this help.

The archive is always checked against checksums.txt of its release. The
signature of checksums.txt is verified with cosign when cosign is installed,
otherwise the provenance of the archive with "gh attestation verify" when gh
is installed and logged in. A failed check installs nothing. The script uses
no sudo and changes no start-up file of a shell.

Exit status: 0 when starshift is installed or already up to date, 1 when
nothing was installed, 2 for a usage error.
EOF
	}

	# stable succeeds for a version X.Y.Z of three numbers without leading
	# zeros and without a pre-release identifier.
	stable() {
		case $1 in
		*.*.*.*) return 1 ;;
		*.*.*) ;;
		*) return 1 ;;
		esac
		major=${1%%.*}
		rest=${1#*.}
		minor=${rest%%.*}
		patch=${rest#*.}
		for part in "$major" "$minor" "$patch"; do
			case $part in
			'' | *[!0-9]* | 0?*) return 1 ;;
			esac
		done
		return 0
	}

	# fetch downloads the address $1 into the file $2, over HTTPS only and
	# with TLS 1.2 or later; redirects are held to the same protocol.
	fetch() {
		curl --proto "$proto" --tlsv1.2 -fsSL -o "$2" "$1"
	}

	# sha256 prints the SHA-256 checksum of the file $1.
	sha256() {
		if command -v sha256sum >/dev/null 2>&1; then
			sum=$(sha256sum "$1")
		else
			sum=$(shasum -a 256 "$1")
		fi
		printf '%s\n' "${sum%% *}"
	}

	# managed_by succeeds when a package manager owns the file $1 and sets
	# manager and update to its name and the command that updates it.
	managed_by() {
		file=$1
		real=$file
		if [ -L "$file" ]; then
			link=$(readlink "$file" 2>/dev/null || true)
			case $link in
			/*) real=$link ;;
			?*) real=${file%/*}/$link ;;
			esac
		fi
		case $real in
		*/Cellar/starshift/*)
			manager=Homebrew
			update="brew upgrade $repository_owner/tap/starshift"
			return 0
			;;
		esac
		if command -v dpkg >/dev/null 2>&1 && dpkg -S "$file" >/dev/null 2>&1; then
			manager=dpkg
			update="download starshift_${version}_$arch.deb of the release v$version, verify it as the installation documentation states, and install it as root with: apt install ./starshift_${version}_$arch.deb"
			return 0
		fi
		if command -v rpm >/dev/null 2>&1 && rpm -qf "$file" >/dev/null 2>&1; then
			manager=rpm
			update="download starshift-$version-1.$rpm_arch.rpm of the release v$version, verify it as the installation documentation states, and install it as root with: dnf install ./starshift-$version-1.$rpm_arch.rpm"
			return 0
		fi
		if command -v pacman >/dev/null 2>&1 && pacman -Qo "$file" >/dev/null 2>&1; then
			manager=pacman
			update="update the package starshift-bin of the Arch User Repository, for example in its folder with: git pull && makepkg --syncdeps --install"
			return 0
		fi
		return 1
	}

	# refuse_managed ends the script when a package manager owns the file
	# $1: it changes nothing and names the command that updates it.
	refuse_managed() {
		if ! managed_by "$1"; then
			return 0
		fi
		current=$("$1" version --short 2>/dev/null || true)
		if [ "$current" = "$version" ]; then
			say "starshift $version at $1 is installed by $manager and up to date. Nothing was changed."
			exit 0
		fi
		fail "starshift at $1 is installed by $manager (version ${current:-unknown}). This script changes nothing that a package manager installed. To update it to $version, $update."
	}

	# path_hint warns when the folder of the binary is not on the PATH or
	# when the PATH finds another starshift first.
	path_hint() {
		case ":${PATH:-}:" in
		*":$dir:"*)
			hash -r 2>/dev/null || true
			first=$(command -v starshift 2>/dev/null || true)
			if [ -n "$first" ] && [ "$first" != "$dir/starshift" ]; then
				warn "the PATH finds $first before $dir/starshift. Remove the other one, or put $dir earlier in the PATH."
			fi
			;;
		*)
			warn "the folder $dir is not on the PATH. Add it, for example with the line export PATH=\"$dir:\$PATH\" in the start-up file of your shell; this script changes no start-up file."
			;;
		esac
	}

	cleanup() {
		if [ -n "$partial" ]; then
			rm -f -- "$partial"
		fi
		if [ -n "$tmp" ]; then
			rm -rf -- "$tmp"
		fi
	}

	while [ $# -gt 0 ]; do
		case $1 in
		--help)
			usage
			exit 0
			;;
		--version | --prefix | --base-url)
			if [ $# -lt 2 ] || [ -z "$2" ]; then
				usage_error "$1 needs a value"
			fi
			case $1 in
			--version) version=$2 ;;
			--prefix) prefix=$2 ;;
			--base-url) base=$2 ;;
			esac
			shift 2
			;;
		--version=* | --prefix=* | --base-url=*)
			value=${1#*=}
			if [ -z "$value" ]; then
				usage_error "${1%%=*} needs a value"
			fi
			case $1 in
			--version=*) version=$value ;;
			--prefix=*) prefix=$value ;;
			--base-url=*) base=$value ;;
			esac
			shift
			;;
		--quiet)
			quiet=1
			shift
			;;
		*)
			usage_error "unknown option or argument: $1"
			;;
		esac
	done

	repository_owner=${repository%%/*}

	if [ -n "$version" ]; then
		version=${version#v}
		case $version in
		*-*) usage_error "--version $version is a pre-release. This script installs stable releases only; install a pre-release with the verified download of the installation documentation." ;;
		esac
		if ! stable "$version"; then
			usage_error "--version $version is no version of a release, such as 1.4.2"
		fi
	fi

	if [ -n "$prefix" ]; then
		case $prefix in
		/*) ;;
		*) usage_error "--prefix $prefix is no absolute path" ;;
		esac
	fi

	case $base in
	*@*) usage_error "--base-url $base holds a user name" ;;
	https://*) proto='=https' ;;
	http://127.0.0.1 | http://127.0.0.1[:/]* | http://\[::1\] | http://\[::1\][:/]*) proto='=http' ;;
	*) usage_error "--base-url $base starts neither with https:// nor with http://127.0.0.1 or http://[::1]" ;;
	esac
	base=${base%/}

	# The platform. A shell on macOS that runs under Rosetta sees x86_64 on
	# a machine with an arm64 processor.
	os_name=$(uname -s)
	machine=$(uname -m)
	case $os_name in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) os=unknown ;;
	esac
	case $machine in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) arch=unknown ;;
	esac
	if [ "$os/$arch" = darwin/amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
		arch=arm64
	fi
	case $os/$arch in
	linux/amd64 | linux/arm64 | darwin/arm64) ;;
	*) fail "starshift has no release for $os_name on $machine. The releases are for Linux on amd64 and arm64 and for macOS on arm64. Nothing was installed." ;;
	esac
	rpm_arch=x86_64
	if [ "$arch" = arm64 ]; then
		rpm_arch=aarch64
	fi

	missing=
	for tool in curl tar gzip mktemp; do
		if ! command -v "$tool" >/dev/null 2>&1; then
			missing="$missing $tool"
		fi
	done
	if ! command -v sha256sum >/dev/null 2>&1 && ! command -v shasum >/dev/null 2>&1; then
		missing="$missing sha256sum"
	fi
	if [ -n "$missing" ]; then
		fail "these programs are needed and missing:$missing. Nothing was installed."
	fi

	# The version: the latest release is where the address releases/latest
	# of the repository leads, which needs no request to the API of GitHub.
	if [ -z "$version" ]; then
		if ! latest=$(curl --proto "$proto" --tlsv1.2 -fsSL -o /dev/null -w '%{url_effective}' "$base/releases/latest"); then
			fail "the latest release could not be found at $base/releases/latest. Nothing was installed."
		fi
		case $latest in
		*/releases/tag/v*) tag=${latest##*/releases/tag/} ;;
		*) fail "$base/releases/latest leads to $latest, which is no release. Nothing was installed." ;;
		esac
		tag=${tag%%[?#]*}
		version=${tag#v}
		if ! stable "$version"; then
			fail "the latest release is $tag, which is no stable version X.Y.Z. Nothing was installed."
		fi
	fi

	if [ -n "$prefix" ]; then
		dir=${prefix%/}/bin
	elif [ "$(id -u)" = 0 ]; then
		dir=/usr/local/bin
	else
		if [ -z "${HOME:-}" ]; then
			fail "HOME is not set, so the folder ~/.local/bin is unknown. Name a folder with --prefix. Nothing was installed."
		fi
		dir=${HOME%/}/.local/bin
	fi
	target=$dir/starshift

	# A starshift that a package manager installed is left to it.
	found=$(command -v starshift 2>/dev/null || true)
	case $found in
	/*) refuse_managed "$found" ;;
	esac
	if [ -e "$target" ] && [ "$target" != "$found" ]; then
		refuse_managed "$target"
	fi
	if [ -d "$target" ]; then
		fail "$target is a folder. Nothing was installed."
	fi

	current=
	if [ -f "$target" ] && [ -x "$target" ]; then
		current=$("$target" version --short 2>/dev/null || true)
		if [ "$current" = "$version" ]; then
			say "starshift $version in $dir is up to date. Nothing was changed."
			path_hint
			exit 0
		fi
	fi

	trap cleanup EXIT
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	tmp=$(mktemp -d) || fail "no temporary folder could be created. Nothing was installed."
	# The files of the release, alone in their folder, as DST-008 has them.
	files=$tmp/release
	mkdir "$files"

	archive=starshift_${version}_${os}_$arch.tar.gz
	url=$base/releases/download/v$version
	say "Downloading starshift $version for $os/$arch from $url"
	if ! fetch "$url/$archive" "$files/$archive"; then
		fail "$archive could not be downloaded from $url. Nothing was installed."
	fi
	if ! fetch "$url/checksums.txt" "$files/checksums.txt"; then
		fail "checksums.txt could not be downloaded from $url. Nothing was installed."
	fi

	# The signature of checksums.txt, as step 2 of the verification of a
	# download states it (DST-008), when cosign is installed.
	method=
	if command -v cosign >/dev/null 2>&1; then
		if ! fetch "$url/checksums.txt.sigstore.json" "$files/checksums.txt.sigstore.json"; then
			fail "checksums.txt.sigstore.json could not be downloaded from $url. Nothing was installed."
		fi
		if ! (cd "$files" && cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
			--certificate-identity "https://github.com/$repository/$workflow@refs/tags/v$version" \
			--certificate-oidc-issuer "$issuer") >"$tmp/cosign.log" 2>&1; then
			cat "$tmp/cosign.log" >&2
			fail "cosign could not verify the signature of checksums.txt of the release v$version. Nothing was installed."
		fi
		method=cosign
	fi

	# The archive against checksums.txt of the same release, always.
	want=
	while IFS= read -r line || [ -n "$line" ]; do
		case $line in
		*"  $archive")
			if [ "$line" = "${line%%  *}  $archive" ]; then
				if [ -n "$want" ]; then
					fail "checksums.txt of the release v$version lists $archive twice. Nothing was installed."
				fi
				want=${line%%  *}
			fi
			;;
		esac
	done <"$files/checksums.txt"
	if [ -z "$want" ]; then
		fail "checksums.txt of the release v$version has no line for $archive. Nothing was installed."
	fi
	got=$(sha256 "$files/$archive")
	if [ "$got" != "$want" ]; then
		fail "$archive has the SHA-256 checksum $got, and checksums.txt of the release v$version states $want. Nothing was installed."
	fi

	# Without cosign: the provenance of the archive, as the alternative of
	# DST-008 states it, when gh is installed and logged in.
	if [ -z "$method" ] && command -v gh >/dev/null 2>&1; then
		if gh auth status >/dev/null 2>&1; then
			if ! (cd "$files" && gh attestation verify "$archive" --repo "$repository" \
				--signer-workflow "$repository/$workflow" --source-ref "refs/tags/v$version") >"$tmp/gh.log" 2>&1; then
				cat "$tmp/gh.log" >&2
				fail "gh could not verify the provenance of $archive. Nothing was installed."
			fi
			method=gh
		else
			warn "gh is installed and not logged in, so it cannot verify the provenance of the archive."
		fi
	fi
	case $method in
	cosign) say "Verified the signature of checksums.txt with cosign and the checksum of $archive." ;;
	gh) say "Verified the checksum and the provenance of $archive with gh." ;;
	*) warn "only the checksum of $archive against checksums.txt of the same release was checked. Neither cosign nor a logged-in gh is installed, so the signature and the provenance were not verified: the check detects a damaged download, not a changed release. Install cosign and run the script again for the full check." ;;
	esac

	mkdir "$tmp/unpacked"
	if ! tar -xzf "$files/$archive" -C "$tmp/unpacked" starshift; then
		fail "$archive could not be unpacked. Nothing was installed."
	fi
	if [ ! -f "$tmp/unpacked/starshift" ] || [ -L "$tmp/unpacked/starshift" ]; then
		fail "$archive holds no file starshift. Nothing was installed."
	fi
	reported=$("$tmp/unpacked/starshift" version --short 2>/dev/null || true)
	if [ "$reported" != "$version" ]; then
		fail "the binary of $archive reports the version '$reported', not $version. Nothing was installed."
	fi

	# The binary replaces an earlier one by a rename in the same folder, so
	# that the folder holds either the old or the new binary at any time.
	if [ ! -d "$dir" ]; then
		# The parents with the modes of the umask, the folder itself 0755.
		if ! mkdir -p "${dir%/*}/" || ! mkdir -m 0755 "$dir"; then
			fail "the folder $dir could not be created. Nothing was installed."
		fi
		say "Created the folder $dir."
	fi
	if [ ! -w "$dir" ]; then
		fail "the folder $dir cannot be written by this account. Name another folder with --prefix; this script uses no sudo. Nothing was installed."
	fi
	if ! partial=$(mktemp "$dir/.starshift.XXXXXX"); then
		partial=
		fail "no temporary file could be created in $dir. Nothing was installed."
	fi
	if ! cp "$tmp/unpacked/starshift" "$partial" || ! chmod 0755 "$partial" || ! mv -f "$partial" "$target"; then
		fail "starshift could not be written to $target. Nothing was installed."
	fi
	partial=

	if [ -n "$current" ]; then
		say "Updated starshift in $dir from ${current} to $version."
	else
		say "Installed starshift $version as $target."
	fi
	path_hint
}

main "$@"
