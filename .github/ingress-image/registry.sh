# Functions of the image pipeline of the ingress (.github/workflows/
# ingress-image.yml) for the distribution API of the container registry of
# GitHub. A step sources this file. The functions read:
#
#   NAME               the repository of the image in the registry, such as
#                      brmnl/starshift-ingress
#   REGISTRY_USER      with REGISTRY_PASSWORD, the account and the token of
#   REGISTRY_PASSWORD  the run; without them a function asks as a client
#                      without an account
#
# Every request has a time limit, and no value becomes part of a shell
# command line: the credentials reach curl on its standard input.

registry=https://ghcr.io

# registry_token prints a bearer token for reading NAME.
registry_token() {
  local url="$registry/token?scope=repository:$NAME:pull&service=ghcr.io"
  if [ -n "${REGISTRY_PASSWORD:-}" ]; then
    printf 'user = "%s:%s"\n' "$REGISTRY_USER" "$REGISTRY_PASSWORD" |
      curl --config - --fail --silent --show-error --max-time 60 --proto '=https' "$url" | jq -r .token
  else
    curl --fail --silent --show-error --max-time 60 --proto '=https' "$url" | jq -r .token
  fi
}

# registry_get TOKEN REFERENCE FILE writes the manifest or the image index
# that a tag or a digest of NAME names into FILE and prints the status of
# the answer: 200 when it exists, 404 when the registry does not hold it.
registry_get() {
  printf 'header = "Authorization: Bearer %s"\n' "$1" |
    curl --config - --silent --show-error --max-time 60 --proto '=https' \
      --header 'Accept: application/vnd.oci.image.index.v1+json' \
      --header 'Accept: application/vnd.oci.image.manifest.v1+json' \
      --header 'Accept: application/vnd.docker.distribution.manifest.list.v2+json' \
      --header 'Accept: application/vnd.docker.distribution.manifest.v2+json' \
      --output "$3" --write-out '%{http_code}' \
      "$registry/v2/$NAME/manifests/$2"
}

# registry_digest FILE prints the digest of a manifest that registry_get
# wrote: the SHA-256 checksum of its bytes.
registry_digest() {
  printf 'sha256:%s\n' "$(sha256sum <"$1" | cut -d ' ' -f 1)"
}

# registry_version TOKEN FILE prints the version label of the image whose
# index registry_get wrote into FILE, as the image of its first Linux
# platform states it: the Caddy version and the version of the switch
# module.
registry_version() {
  local token=$1 manifest config
  manifest=$(jq -r '[.manifests[] | select(.platform.os == "linux")][0].digest' "$2")
  registry_get "$token" "$manifest" "$2.manifest" >/dev/null
  config=$(jq -r .config.digest "$2.manifest")
  printf 'header = "Authorization: Bearer %s"\n' "$token" |
    curl --config - --fail --silent --show-error --location --max-time 60 --proto '=https' \
      "$registry/v2/$NAME/blobs/$config" |
    jq -r '.config.Labels["org.opencontainers.image.version"] // ""'
}

# registry_tags TOKEN prints every tag of NAME, one on each line, and
# nothing when the registry does not hold NAME yet.
registry_tags() {
  local token=$1 path="/v2/$NAME/tags/list?n=1000" status headers body
  headers=$(mktemp)
  body=$(mktemp)
  while [ -n "$path" ]; do
    status=$(printf 'header = "Authorization: Bearer %s"\n' "$token" |
      curl --config - --silent --show-error --max-time 60 --proto '=https' \
        --dump-header "$headers" --output "$body" --write-out '%{http_code}' "$registry$path")
    case "$status" in
      200) jq -r '.tags // [] | .[]' "$body" ;;
      404) break ;;
      *)
        echo "The registry answered the list of tags with the status $status." >&2
        return 1
        ;;
    esac
    # The next page is named by the header Link, as <path>; rel="next".
    path=$(sed -n 's/^[Ll]ink: *<\([^>]*\)>; *rel="next".*/\1/p' "$headers" | tr -d '\r')
  done
  rm -f "$headers" "$body"
}

# layout_manifest ARCHIVE PLATFORM prints the digest of the image manifest of
# PLATFORM, such as linux/amd64, in the OCI archive that build.sh wrote. The
# archive names one image index, with one image manifest for each platform.
layout_manifest() {
  local index os=${2%/*} arch=${2#*/}
  index=$(tar -xOf "$1" index.json | jq -r '.manifests[0].digest')
  tar -xOf "$1" "blobs/sha256/${index#sha256:}" |
    jq -r --arg os "$os" --arg arch "$arch" \
      '[.manifests[] | select(.platform.os == $os and .platform.architecture == $arch)] | if length == 1 then .[0].digest else error("want one image manifest of the platform") end'
}
