#!/bin/bash
# Compares the Go modules of the program of the candidate image with those
# of the official image of the same Caddy version (DST-043-4): the same
# modules at the same versions with the same checksums. The switch module is
# the main module of the candidate and is no dependency of it, so the lists
# of dependencies are equal. "caddy build-info" prints one line "dep" for
# each dependency (F-1252).
#
#   compare-modules.sh IMAGE ARCHITECTURE CADDY_VERSION
set -euo pipefail

image=$1
architecture=$2
caddy=$3
official=docker.io/library/caddy:$caddy

modules() {
  docker run --rm --network none --platform "linux/$architecture" -- "$1" caddy build-info | grep '^dep' | sort
}

docker pull --quiet --platform "linux/$architecture" -- "$official"
ours=$(modules "$image")
theirs=$(modules "$official")
echo "Go modules: $(printf '%s\n' "$ours" | wc -l) in the candidate, $(printf '%s\n' "$theirs" | wc -l) in the official image $official."
if ! diff <(printf '%s\n' "$theirs") <(printf '%s\n' "$ours"); then
  echo "::error::The modules of the candidate differ from those of the official image of Caddy $caddy (lines with < are only in the official image, lines with > only in the candidate)."
  exit 1
fi
