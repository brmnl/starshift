#!/bin/bash
# Gate G6 of DST-044: each image that a line FROM of the given files names,
# the base images of the build file and the image of BuildKit, is named by
# the digest that the official registry lists for its tag. The registry is
# asked for the image index of the tag; its digest is the checksum of the
# bytes of the answer (F-1266).
#
#   base-images.sh FILE...
set -euo pipefail

failed=0
while read -r reference; do
  image=${reference%%:*}
  rest=${reference#*:}
  tag=${rest%%@*}
  digest=${rest#*@}
  case "$image" in
    */*) repository=$image ;;
    *) repository=library/$image ;;
  esac
  token=$(curl --fail --silent --show-error --max-time 60 --proto '=https' \
    "https://auth.docker.io/token?service=registry.docker.io&scope=repository:$repository:pull" | jq -r .token)
  body=$(mktemp)
  printf 'header = "Authorization: Bearer %s"\n' "$token" |
    curl --config - --fail --silent --show-error --max-time 60 --proto '=https' \
      --header 'Accept: application/vnd.oci.image.index.v1+json' \
      --header 'Accept: application/vnd.docker.distribution.manifest.list.v2+json' \
      --output "$body" "https://registry-1.docker.io/v2/$repository/manifests/$tag"
  listed="sha256:$(sha256sum <"$body" | cut -d ' ' -f 1)"
  rm -f "$body"
  if [ "$listed" = "$digest" ]; then
    echo "$image:$tag: the registry lists $listed, as the file names it."
  else
    echo "::error::$image:$tag: the registry lists $listed; the file names $digest."
    failed=1
  fi
done < <(sed -n 's/^FROM[[:space:]]\{1,\}\(--platform=[^[:space:]]\{1,\}[[:space:]]\{1,\}\)\{0,1\}\([^[:space:]]\{1,\}\).*/\2/p' "$@")
exit "$failed"
