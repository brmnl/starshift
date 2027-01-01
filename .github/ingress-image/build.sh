#!/bin/bash
# Builds the image of the ingress for linux/amd64 and linux/arm64 as one OCI
# archive, reproducibly (DST-043): SOURCE_DATE_EPOCH is the release time of
# the Caddy version at the module proxy, BuildKit rewrites the times of the
# files to it, and the labels follow from the inputs. Two runs from the same
# inputs give the same digests (gate G7 of DST-044). The build needs the
# containerd image store, whose docker driver exports an OCI archive of
# several platforms (F-211, F-213).
#
#   build.sh DIRECTORY
#
# DIRECTORY receives image.tar, the archive with the name of CANDIDATE, and
# digests, with one line "index <digest>" for the image index and one line
# "linux/<arch> <digest>" for the image manifest of each platform.
set -euo pipefail

directory=$1
name=${CANDIDATE:-starshift-ingress:candidate}
script_dir=$(cd "$(dirname "$0")" && pwd)
repository=$(cd "$script_dir/../.." && pwd)

mkdir -p "$directory"
inputs=$(go -C "$repository" run ./internal/tools/imagepipeline inputs -repo "$repository")
value() { sed -n "s/^$1=//p" <<<"$inputs"; }
echo "$inputs"

docker buildx build --progress plain --platform linux/amd64,linux/arm64 \
  --provenance=false --sbom=false \
  --build-arg "SOURCE_DATE_EPOCH=$(value source-date-epoch)" \
  --build-arg "VERSION=$(value version)" \
  --build-arg "CREATED=$(value created)" \
  --metadata-file "$directory/metadata.json" \
  --output "type=oci,dest=$directory/image.tar,name=$name,rewrite-timestamp=true" \
  "$repository/caddy"

index=$(jq -r '."containerimage.digest"' "$directory/metadata.json")
{
  echo "index $index"
  tar -xOf "$directory/image.tar" "blobs/sha256/${index#sha256:}" |
    jq -r '.manifests[] | select(.platform.os == "linux") | "\(.platform.os)/\(.platform.architecture) \(.digest)"' | sort
} >"$directory/digests"
cat "$directory/digests"
