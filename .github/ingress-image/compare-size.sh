#!/bin/bash
# Compares the compressed size of the candidate image of one platform with
# that of the official image of the same Caddy version (DST-043): the
# candidate may be at most 10 % larger. The compressed size is the sum of
# the sizes of the layers that the image manifest names.
#
#   compare-size.sh ARCHIVE ARCHITECTURE CADDY_VERSION
#
# ARCHIVE is the OCI archive of the candidate.
set -euo pipefail

archive=$1
architecture=$2
caddy=$3
official=docker.io/library/caddy:$caddy

script_dir=$(dirname "$0")
# shellcheck source=registry.sh
. "$script_dir/registry.sh"

manifest=$(layout_manifest "$archive" "linux/$architecture")
ours=$(tar -xOf "$archive" "blobs/sha256/${manifest#sha256:}" | jq '[.layers[].size] | add')

digest=$(docker buildx imagetools inspect --raw "$official" |
  jq -r --arg arch "$architecture" \
    '[.manifests[] | select(.platform.os == "linux" and .platform.architecture == $arch)] | if length == 1 then .[0].digest else error("want one image manifest of the platform") end')
theirs=$(docker buildx imagetools inspect --raw "$official@$digest" | jq '[.layers[].size] | add')

echo "Compressed size for linux/$architecture: the candidate $ours bytes, the official image $official $theirs bytes ($digest)."
if [ $((ours * 100)) -gt $((theirs * 110)) ]; then
  echo "::error::The candidate for linux/$architecture is more than 10 % larger than the official image of Caddy $caddy: $ours against $theirs bytes."
  exit 1
fi
