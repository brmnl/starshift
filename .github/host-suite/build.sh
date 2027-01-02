#!/bin/bash
# Builds what the host suite (internal/hostsuite) needs, into the folder
# DIR, which must not exist: the program starshift, the archive images.tar
# with the image of the ingress and two versions of a sample application,
# and the key with which the suite logs in on its server.
#
# It runs in the checkout before the Docker Engine of the machine is removed
# by prepare-server.sh, and it changes nothing of the machine but the images
# of its engine.
#
#   build.sh DIR
set -euo pipefail

dir=$1
arch=$(go env GOARCH)
mkdir -m 0700 -- "$dir"

CGO_ENABLED=0 go build -trimpath -o "$dir/starshift" ./cmd/starshift

docker build --provenance=false --tag host-suite/ingress:local caddy
mkdir -- "$dir/app"
CGO_ENABLED=0 go build -tags integration -trimpath -o "$dir/app/app" ./internal/ingress/switchtest/app
printf 'FROM scratch\nCOPY app /app\nENTRYPOINT ["/app"]\n' > "$dir/app/Dockerfile"
for version in v1 v2; do
  docker build --provenance=false --label "build=$version" --tag "host-suite/app:$version" -- "$dir/app"
done
docker image save --platform "linux/$arch" --output "$dir/images.tar" \
  host-suite/ingress:local host-suite/app:v1 host-suite/app:v2

ssh-keygen -q -t ed25519 -N '' -C host-suite -f "$dir/identity"
ls -l -- "$dir"
