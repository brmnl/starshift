#!/bin/bash
# Gate G4 of DST-044: downloads the official release of a Caddy version from
# github.com/caddyserver/caddy, verifies the Sigstore signature of its
# checksum file with cosign, whose signer must be the release workflow of
# Caddy at exactly that version tag, verifies the archive of the platform
# against the checksum file, and unpacks the official program (F-1264).
#
#   official-caddy.sh VERSION ARCHITECTURE DIRECTORY COSIGN
#
# DIRECTORY receives the downloaded files and the program caddy. COSIGN is
# the cosign program that "make cosign" checked against its recorded
# checksum.
set -euo pipefail

version=$1
architecture=$2
directory=$3
cosign=$4

release=https://github.com/caddyserver/caddy/releases/download/v$version
checksums=caddy_${version}_checksums.txt
archive=caddy_${version}_linux_${architecture}.tar.gz
identity=https://github.com/caddyserver/caddy/.github/workflows/release.yml@refs/tags/v$version

mkdir -p "$directory"
cd "$directory"
for file in "$checksums" "$checksums.pem" "$checksums.sig" "$archive"; do
  curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 --max-time 300 \
    --output "$file" "$release/$file"
done

# The release signs its checksum file with a certificate and a signature,
# not with a bundle; cosign finds the entry in the transparency log.
"$cosign" verify-blob \
  --certificate "$checksums.pem" --signature "$checksums.sig" \
  --certificate-identity "$identity" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  "$checksums"
echo "The checksum file of Caddy $version is signed by $identity."

# The checksums are SHA-512.
grep -E "^[0-9a-f]{128}  $archive\$" "$checksums" | sha512sum --check --strict
tar -xzf "$archive" caddy
echo "The official program of Caddy $version for linux/$architecture is $directory/caddy."
