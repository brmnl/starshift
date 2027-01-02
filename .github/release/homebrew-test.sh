#!/bin/bash
# The test of the Homebrew formula (docs/spec/17-distribution-and-
# compatibility.md, DST-041) before it is pushed to the tap, on the macOS
# runner, with the files of the run: the formula is the one of the release
# with the address of the archive in a folder of the runner in place of the
# release on GitHub, in a local tap that brew tap-new makes.
#
#   homebrew-test.sh VERSION ASSETS RELEASE_TOOL
#
# ASSETS is the folder of the files of the release, and RELEASE_TOOL the
# built internal/tools/release. The test installs the formula by its full
# name, checks the version, the binary of the archive, the completion
# scripts and the absence of the quarantine attribute (DST-041-1,
# DST-041-3), runs brew test, removes the formula, and shows that a formula
# with one changed character of the checksum installs nothing (DST-041-2).
# It removes the local tap at the end. The script runs with Bash 3.2 of
# macOS.
set -euo pipefail

if [ $# -ne 3 ]; then
  echo "usage: homebrew-test.sh VERSION ASSETS RELEASE_TOOL" >&2
  exit 2
fi
version=$1 assets=$2 tool=$3
archive="starshift_${version}_darwin_arm64.tar.gz"
tap=brmnl/starshift-test
formula="$tap/starshift"
work=$(mktemp -d)

brew --version
prefix=$(brew --prefix)
site="$work/site"
mkdir -p "$site/releases/download/v$version"
cp "$assets/$archive" "$site/releases/download/v$version/"
mkdir "$work/unpacked"
tar -xzf "$assets/$archive" -C "$work/unpacked"

brew tap-new --no-git "$tap"
tapdir="$(brew --repository)/Library/Taps/brmnl/homebrew-starshift-test"
cleanup() {
  brew uninstall --formula "$formula" >/dev/null 2>&1 || true
  brew untap "$tap" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
mkdir -p "$tapdir/Formula"
"$tool" formula -version "$version" -dir "$assets" -base-url "file://$site" >"$work/starshift.rb"

# DST-041-2: one changed character of the checksum stops the installation.
sum=$(sed -n 's/^  sha256 "\([0-9a-f]*\)"$/\1/p' "$work/starshift.rb")
first=${sum:0:1}
other=0
if [ "$first" = 0 ]; then
  other=1
fi
sed "s/^  sha256 \"$first/  sha256 \"$other/" "$work/starshift.rb" >"$tapdir/Formula/starshift.rb"
if brew install --formula "$formula"; then
  echo "::error::brew installed the formula with a changed checksum."
  exit 1
fi
if brew list --formula starshift >/dev/null 2>&1 || [ -e "$prefix/bin/starshift" ]; then
  echo "::error::The formula with a changed checksum left an installation."
  exit 1
fi
echo "The formula with a changed checksum installs nothing."

# DST-041-1: the installation by the full name.
cp "$work/starshift.rb" "$tapdir/Formula/starshift.rb"
brew install --formula "$formula"
installed=$(readlink -f "$prefix/bin/starshift")
if [ "$("$prefix/bin/starshift" version --short)" != "$version" ]; then
  echo "::error::The installed starshift does not report the version $version."
  exit 1
fi
want=$(shasum -a 256 "$work/unpacked/starshift" | cut -d ' ' -f 1)
got=$(shasum -a 256 "$installed" | cut -d ' ' -f 1)
if [ "$got" != "$want" ]; then
  echo "::error::The installed binary has the checksum $got, the binary of the archive $want."
  exit 1
fi
for file in share/zsh/site-functions/_starshift etc/bash_completion.d/starshift share/fish/vendor_completions.d/starshift.fish; do
  if [ ! -s "$prefix/$file" ]; then
    echo "::error::The formula installed no completion script $prefix/$file."
    exit 1
  fi
done
zsh -n "$prefix/share/zsh/site-functions/_starshift"
zsh -fc "fpath=($prefix/share/zsh/site-functions \$fpath); autoload -Uz compinit; compinit -u -d $work/zcompdump; whence -v _starshift"
keg=$(brew --prefix --installed starshift)
for file in LICENSE NOTICE; do
  cmp "$keg/$file" "$work/unpacked/$file"
done

# DST-041-3: the binary carries no quarantine attribute, and its ad hoc
# signature is intact.
if xattr -p com.apple.quarantine "$installed" >/dev/null 2>&1; then
  echo "::error::The installed binary carries the attribute com.apple.quarantine."
  exit 1
fi
codesign --verify --strict --verbose=2 "$installed"

brew test "$formula"
brew uninstall --formula "$formula"
if [ -e "$prefix/bin/starshift" ] || [ -e "$keg" ]; then
  echo "::error::brew uninstall left $prefix/bin/starshift or $keg."
  exit 1
fi
echo "The formula of starshift $version installs by its full name, passes brew test and is removed."
