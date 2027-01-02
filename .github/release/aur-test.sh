#!/bin/bash
# The test of the package starshift-bin of the Arch User Repository
# (docs/spec/17-distribution-and-compatibility.md, DST-012) before it is
# pushed, in a container of the official image of Arch Linux on amd64, as
# root. The folder /package holds the PKGBUILD and the .SRCINFO that the
# release tool wrote and the archive of linux_amd64 of the release, which
# the release tool checked against checksums.txt. makepkg takes the archive
# from the folder of the PKGBUILD and downloads nothing (F-1138).
#
#   aur-test.sh VERSION
#
# The test installs base-devel, namcap and the OpenSSH client from the
# package repositories of Arch Linux. It checks that the .SRCINFO is what
# makepkg writes for the PKGBUILD and that namcap reports no error for the
# PKGBUILD and the package; that makepkg stops for an archive with one
# changed byte (DST-012-2); and that the package builds, installs with
# pacman -U, gives "starshift version --short" the version, holds the
# binary of the archive unchanged, the licence texts and the completion
# scripts at the paths of DST-012 (DST-012-1), and leaves no path after
# its removal.
set -euo pipefail

if [ $# -ne 1 ]; then
  echo "usage: aur-test.sh VERSION" >&2
  exit 2
fi
version=$1
archive="starshift_${version}_linux_amd64.tar.gz"
paths=(
  /usr/bin/starshift
  /usr/share/licenses/starshift-bin/LICENSE
  /usr/share/licenses/starshift-bin/NOTICE
  /usr/share/bash-completion/completions/starshift
  /usr/share/zsh/site-functions/_starshift
  /usr/share/fish/vendor_completions.d/starshift.fish
)

# noerrors fails when namcap reports an error for a file (F-1139).
noerrors() {
  local report
  report=$(namcap "$1")
  echo "$report"
  if grep -q ' E: ' <<<"$report"; then
    echo "namcap reports an error for $1." >&2
    exit 1
  fi
}

pacman -Syu --noconfirm --needed base-devel namcap openssh >/dev/null
pacman -Q pacman namcap openssh
useradd --create-home builder
for dir in /build /damaged; do
  install -d -o builder "$dir"
  cp /package/PKGBUILD "/package/$archive" "$dir/"
done
cp /package/.SRCINFO /build/
chown -R builder /build /damaged

cd /build
runuser -u builder -- makepkg --printsrcinfo >/tmp/srcinfo
if ! diff -u .SRCINFO /tmp/srcinfo; then
  echo "The .SRCINFO is not what makepkg writes for the PKGBUILD." >&2
  exit 1
fi
noerrors PKGBUILD

# DST-012-2: an archive with one changed byte stops the build.
byte=$(od -An -tu1 -j 100 -N 1 "/damaged/$archive" | tr -d ' ')
other=A
if [ "$byte" = 65 ]; then
  other=B
fi
printf '%s' "$other" | dd of="/damaged/$archive" bs=1 seek=100 conv=notrunc status=none
if (cd /damaged && runuser -u builder -- makepkg --noconfirm) >/tmp/damaged 2>&1; then
  cat /tmp/damaged
  echo "makepkg built the package from an archive with a changed byte." >&2
  exit 1
fi
cat /tmp/damaged
if ! grep -q FAILED /tmp/damaged; then
  echo "makepkg stopped for another reason than the checksum of the archive." >&2
  exit 1
fi
if compgen -G '/damaged/*.pkg.tar.*' >/dev/null; then
  echo "makepkg left a package of the changed archive." >&2
  exit 1
fi

# DST-012-1: build, install and use the package.
runuser -u builder -- makepkg --noconfirm
package=$(compgen -G "/build/starshift-bin-$version-1-x86_64.pkg.tar.*")
noerrors "$package"
pacman -U --noconfirm "$package"
if [ "$(starshift version --short)" != "$version" ]; then
  echo "starshift version --short does not print $version." >&2
  exit 1
fi
tar -xzf "/build/$archive" -C /tmp starshift
cmp /usr/bin/starshift /tmp/starshift
for path in "${paths[@]}"; do
  test -s "$path"
  pacman -Qo "$path"
done
bash -n /usr/share/bash-completion/completions/starshift
bash -c 'source /usr/share/bash-completion/completions/starshift && complete -p starshift'

pacman -R --noconfirm starshift-bin
for path in "${paths[@]}" /usr/share/licenses/starshift-bin; do
  if [ -e "$path" ]; then
    echo "$path is left after the removal of the package." >&2
    exit 1
  fi
done
echo "starshift-bin $version builds, installs, works and is removed in Arch Linux."
