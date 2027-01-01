#!/bin/bash
# Loads the candidate image of the image pipeline of the ingress into the
# Docker Engine of the runner, under the name of its build, and checks that
# the loaded image is the one that the job "build" wrote: with the
# containerd image store the ID of the image is the digest of its image
# index (F-1251).
#
#   load-candidate.sh DIRECTORY ARCHITECTURE NAME
#
# DIRECTORY holds the OCI archive image.tar and the file digest of the
# artifact of the build.
set -euo pipefail

directory=$1
architecture=$2
name=$3

docker load --input "$directory/image.tar"
want=$(cat "$directory/digest")
got=$(docker image inspect --format '{{.Id}}' -- "$name")
if [ "$got" != "$want" ]; then
  echo "::error::The loaded image $name has the digest $got; the build wrote $want."
  exit 1
fi
docker image inspect --platform "linux/$architecture" \
  --format "The candidate $name: image index $want, image manifest {{.Id}}, {{.Os}}/{{.Architecture}}." -- "$name"
