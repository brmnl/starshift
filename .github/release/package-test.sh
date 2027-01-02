#!/bin/bash
# The test of a package of a release inside a container of a distribution of
# its family (docs/spec/17-distribution-and-compatibility.md, DST-013,
# DST-042, DST-020): the package is checked against checksums.txt, installed,
# upgraded from the package of the version 0.0.0-0 that the same run built,
# and removed. After the installation and after the upgrade the package
# manager records the package, "starshift version" reports the version, and
# the completion scripts and the licence files are in place; after the
# removal no path that the package brought is left.
#
# The container has no network: no package source is reached, so the
# OpenSSH client, on which the package depends, cannot be installed. The test
# shows that the package manager refuses the package for that dependency
# alone, and then installs it without the check of dependencies. A package
# carries no OpenPGP signature; checksums.txt, which lists it, is signed
# (DST-004). rpm 6 refuses a package without one by default, and dnf installs
# a package that is named on its command line with its digests checked and
# without the OpenPGP check. The test installs with rpm at that level.
#
#   package-test.sh deb|rpm VERSION ARCH
#
# /packages holds checksums.txt, the package of VERSION for ARCH and the
# package of the version 0.0.0-0 for ARCH. ARCH is the architecture in the
# terms of the format: amd64 or arm64 for deb, x86_64 or aarch64 for rpm.
set -euo pipefail

format=$1 version=$2 arch=$3
upgrade_from=0.0.0-0

# The version that the package manager records for a version of a release:
# the pre-release identifier follows a tilde, and an RPM package has the
# release 1 and no hyphen in its version.
recorded_version() {
  local core=${1%%-*} pre=""
  if [ "$core" != "$1" ]; then
    pre=${1#*-}
  fi
  if [ "$format" = deb ]; then
    echo "$core${pre:+~$pre}"
  else
    echo "$core${pre:+~${pre//-/_}}-1"
  fi
}

case "$format" in
  deb)
    package=starshift_${version}_${arch}.deb
    older=starshift_${upgrade_from}_${arch}.deb
    zsh=/usr/share/zsh/vendor-completions/_starshift
    licences=(/usr/share/doc/starshift/copyright)
    dependency=openssh-client
    ;;
  rpm)
    package=starshift-${version}-1.${arch}.rpm
    older=starshift-${upgrade_from}-1.${arch}.rpm
    zsh=/usr/share/zsh/site-functions/_starshift
    licences=(/usr/share/licenses/starshift/LICENSE /usr/share/licenses/starshift/NOTICE)
    dependency=openssh-clients
    ;;
  *)
    echo "package-test.sh: the format is deb or rpm, not $format" >&2
    exit 2
    ;;
esac

fail() {
  echo "::error::$*" >&2
  exit 1
}

# The paths of the file system, without those that change with every run of
# a program and the databases of the package manager, whose files exist
# before the installation and after the removal.
snapshot() {
  find / -xdev \( -path /proc -o -path /sys -o -path /dev -o -path /run -o -path /tmp \
    -o -path /packages -o -path /var/log -o -path /var/cache -o -path /var/lib/dpkg \
    -o -path /var/lib/rpm -o -path /usr/lib/sysimage/rpm -o -path /var/lib/dnf \) -prune -o -print | sort
}

# The file system holds the paths of the snapshot before the installation,
# and no other.
unchanged() {
  snapshot >/tmp/after
  if [ "$(sha256sum </tmp/before)" != "$(sha256sum </tmp/after)" ]; then
    echo "Paths only before, and only after:"
    comm -3 /tmp/before /tmp/after
    fail "$1"
  fi
}

# Installs or upgrades to a package without the check of dependencies.
install_package() {
  if [ "$format" = deb ]; then
    dpkg --install --force-depends "$1"
  else
    rpm --upgrade --nodeps --define '_pkgverify_level digest' "$1"
  fi
}

# Removes the package and checks that the package manager no longer
# records it.
remove_package() {
  if [ "$format" = deb ]; then
    dpkg --purge starshift
    if dpkg-query --show starshift >/dev/null 2>&1; then
      fail "dpkg still records the package."
    fi
  else
    rpm --erase starshift
    if rpm --query starshift >/dev/null 2>&1; then
      fail "rpm still records the package."
    fi
  fi
}

# The version at which the package manager records the package.
recorded() {
  if [ "$format" = deb ]; then
    dpkg-query --show --showformat '${Version} ${db:Status-Abbrev}' starshift
  else
    rpm --query --queryformat '%{VERSION}-%{RELEASE}\n' starshift
  fi
}

# The package manager records the package at the version of the release,
# and the files of the package are in place and work.
installed() {
  local want got
  want=$(recorded_version "$version")
  [ "$format" = deb ] && want="$want ii "
  got=$(recorded)
  [ "$got" = "$want" ] || fail "The package manager records \"$got\", not \"$want\"."
  # Fedora links /usr/sbin to /usr/bin, and its search path names /usr/sbin
  # first.
  [ "$(readlink -f "$(command -v starshift)")" = /usr/bin/starshift ] || fail "starshift on the search path is not /usr/bin/starshift."
  starshift version
  got=$(starshift version --short)
  [ "$got" = "$version" ] || fail "starshift version --short reports $got, not $version."
  local shell file
  for shell in bash zsh fish; do
    case "$shell" in
      bash) file=/usr/share/bash-completion/completions/starshift ;;
      zsh) file=$zsh ;;
      fish) file=/usr/share/fish/vendor_completions.d/starshift.fish ;;
    esac
    [ -f "$file" ] || fail "The completion script of $shell, $file, is missing."
    [ "$(sha256sum <"$file")" = "$(starshift completion "$shell" | sha256sum)" ] ||
      fail "$file is not the script that starshift completion $shell writes."
  done
  for file in "${licences[@]}"; do
    [ -s "$file" ] || fail "$file is missing."
  done
  echo "The package is installed at $want with its binary, its completion scripts and its licence files."
}

cd /packages
echo "The package $package against checksums.txt (DST-008, step 3):"
mkdir /tmp/one
cp checksums.txt "$package" /tmp/one/
(cd /tmp/one && sha256sum --check --ignore-missing checksums.txt)
[ -f "$older" ] || fail "The package $older, from which the upgrade starts, is missing."
if [ "$format" = rpm ]; then
  rpm --checksig --define '_pkgverify_level digest' "$package"
fi

snapshot >/tmp/before

echo "The package manager refuses the package for the missing dependency $dependency alone:"
if [ "$format" = deb ]; then
  if dpkg --install "$package" >/tmp/refusal 2>&1; then
    fail "dpkg installed the package without $dependency."
  fi
  cat /tmp/refusal
  grep -q "depends on $dependency;" /tmp/refusal || fail "dpkg did not name the dependency $dependency."
  [ "$(grep -c 'depends on ' /tmp/refusal)" = 1 ] || fail "dpkg named more than the dependency $dependency."
  # dpkg unpacked the package and left it unconfigured.
  dpkg --purge starshift
else
  if rpm --install "$package" >/tmp/refusal 2>&1; then
    fail "rpm installed the package without $dependency."
  fi
  cat /tmp/refusal
  grep -q "$dependency is needed by" /tmp/refusal || fail "rpm did not name the dependency $dependency."
  [ "$(grep -c ' is needed by ' /tmp/refusal)" = 1 ] || fail "rpm named more than the dependency $dependency."
fi
unchanged "The refused installation left paths behind."

echo "Installation of $older, from which the upgrade starts:"
install_package "$older"
want=$(recorded_version "$upgrade_from")
[ "$format" = deb ] && want="$want ii "
got=$(recorded)
[ "$got" = "$want" ] || fail "The package manager records \"$got\", not \"$want\"."

echo "Upgrade to $package:"
install_package "$package"
installed

echo "Removal:"
remove_package
unchanged "The removal left paths of the package behind."
echo "After the removal no path of the package is left."

echo "Installation of $package as a first installation, and its removal:"
install_package "$package"
installed
remove_package
unchanged "The removal left paths of the package behind."
echo "The package $package installs, upgrades from $older and is removed, and no path of it is left."
