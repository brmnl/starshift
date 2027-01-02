#!/bin/bash
# The check of a channel outside GitHub before it is updated
# (docs/spec/17-distribution-and-compatibility.md, DST-010): the release
# of the tag is published, its checksums.txt is the file that the job
# "sign" signed, and the signature verifies under the identity of the
# release workflow at the tag (DST-004).
#
#   public-release.sh VERSION SIGNED
#
# SIGNED is the folder of the files that the job "sign" kept. COSIGN names
# the cosign binary; gh reads the release with GH_TOKEN, and GH_REPO and
# GITHUB_REPOSITORY name the repository.
set -euo pipefail

if [ $# -ne 2 ]; then
  echo "usage: public-release.sh VERSION SIGNED" >&2
  exit 2
fi
version=$1 signed=$2
tag="v$version"

draft=$(gh release view "$tag" --json isDraft --jq .isDraft)
if [ "$draft" != false ]; then
  echo "::error::The release $tag is not published (draft: $draft). A channel is updated only after the release is public."
  exit 1
fi
public=$(mktemp -d)
trap 'rm -rf "$public"' EXIT
gh release download "$tag" --pattern checksums.txt --dir "$public"
if ! cmp "$public/checksums.txt" "$signed/checksums.txt"; then
  echo "::error::The checksums.txt of the published release $tag is not the file that this run signed."
  exit 1
fi
"$COSIGN" verify-blob "$signed/checksums.txt" --bundle "$signed/checksums.txt.sigstore.json" \
  --certificate-identity "https://github.com/$GITHUB_REPOSITORY/.github/workflows/release.yml@refs/tags/$tag" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
echo "The release $tag is published, and its checksums.txt is the signed file of this run."
