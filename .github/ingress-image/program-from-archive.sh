#!/bin/bash
# Writes the program /usr/bin/caddy of one platform of the OCI archive that
# build.sh wrote into a file, from the layer of the image that holds it.
#
#   program-from-archive.sh ARCHIVE PLATFORM FILE
#
# PLATFORM is linux/amd64 or linux/arm64.
set -euo pipefail

archive=$1
platform=$2
file=$3

index=$(tar -xOf "$archive" index.json | jq -r '.manifests[0].digest')
manifest=$(tar -xOf "$archive" "blobs/sha256/${index#sha256:}" |
  jq -r --arg os "${platform%/*}" --arg arch "${platform#*/}" \
    '[.manifests[] | select(.platform.os == $os and .platform.architecture == $arch)] | if length == 1 then .[0].digest else error("want one image manifest of the platform") end')
found=""
for layer in $(tar -xOf "$archive" "blobs/sha256/${manifest#sha256:}" | jq -r '.layers[].digest'); do
  # The last layer that holds the program is the one that counts.
  names=$(tar -xOf "$archive" "blobs/sha256/${layer#sha256:}" | tar -tz)
  if grep -qx 'usr/bin/caddy' <<<"$names"; then
    found=$layer
  fi
done
if [ -z "$found" ]; then
  echo "::error::No layer of $platform in $archive holds usr/bin/caddy."
  exit 1
fi
tar -xOf "$archive" "blobs/sha256/${found#sha256:}" | tar -xzO usr/bin/caddy >"$file"
chmod 0755 "$file"
echo "The program of $platform ($manifest) is $file."
