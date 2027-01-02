#!/bin/bash
# The documented verification of a download (docs/spec/17-distribution-and-
# compatibility.md, DST-008) in the release pipeline, on one platform of
# DST-001, in a folder that holds the files of a release: the signature of
# checksums.txt (step 2), the archive of the platform against checksums.txt
# (step 3), the provenance of the archive (the alternative to steps 2 and
# 3), and the binary of the archive (step 4); on Linux also each package of
# the architecture against checksums.txt and its provenance (DST-013,
# DST-042). Steps 3 and 4 run with the file alone in a folder, as a user
# downloads it.
#
#   verify.sh signed|unsigned VERSION PLATFORM
#
# signed: the job "verify" of a release. COSIGN names the cosign binary,
# and gh reads the provenance with GH_TOKEN.
# unsigned: the job "verify unsigned" of a rehearsal, which signs and
# attests nothing. Step 2 and the provenance are skipped, and the script
# states it; checksums.txt is the file of the build.
#
# GITHUB_REPOSITORY names the repository, and GITHUB_STEP_SUMMARY, where it
# is set, receives the outcome. The script runs with Bash 3.2 of macOS.
set -euo pipefail

if [ $# -ne 3 ] || { [ "$1" != signed ] && [ "$1" != unsigned ]; }; then
  echo "usage: verify.sh signed|unsigned VERSION PLATFORM" >&2
  exit 2
fi
mode=$1 version=$2 platform=$3

workflow="$GITHUB_REPOSITORY/.github/workflows/release.yml"
identity="https://github.com/$workflow@refs/tags/v$version"
issuer=https://token.actions.githubusercontent.com
archive="starshift_${version}_${platform}.tar.gz"

# summary prints a line and adds it to the summary of the step.
summary() {
  echo "$1"
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    echo "$1" >>"$GITHUB_STEP_SUMMARY"
  fi
}

# provenance verifies the provenance of a file, or states in a rehearsal
# that it is skipped.
provenance() {
  if [ "$mode" = signed ]; then
    gh attestation verify "$1" --repo "$GITHUB_REPOSITORY" \
      --signer-workflow "$workflow" --source-ref "refs/tags/v$version" >/dev/null
    echo "The provenance of $1 is verified."
  else
    echo "::notice::Rehearsal: the provenance of $1 is not verified; a rehearsal attests nothing."
  fi
}

# alone checks a file against checksums.txt with the file alone in a
# folder (step 3).
alone() {
  rm -rf one
  mkdir one
  cp checksums.txt "$1" one/
  (cd one && sha256sum --check --ignore-missing checksums.txt)
}

# Step 2: the signature of the checksum file.
if [ "$mode" = signed ]; then
  "$COSIGN" verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
    --certificate-identity "$identity" --certificate-oidc-issuer "$issuer"
else
  echo "::notice::Rehearsal: step 2 of DST-008, the signature of checksums.txt, is skipped; a rehearsal signs nothing, and checksums.txt is the file of the build."
fi

# Step 3 and the alternative to steps 2 and 3.
alone "$archive"
provenance "$archive"

# Step 4: unpack and start the binary.
rm -rf unpacked
mkdir unpacked
tar -xzf "$archive" -C unpacked
unpacked/starshift version
if [ "$(unpacked/starshift version --short)" != "$version" ]; then
  echo "::error::The binary does not report the version $version."
  exit 1
fi
if [ "$mode" = signed ]; then
  summary "The steps of DST-008 succeed for $archive on $platform."
else
  summary "Rehearsal: steps 3 and 4 of DST-008 succeed for $archive on $platform against the checksums.txt that is not signed; step 2 and the provenance are skipped."
fi

# The packages of the architecture.
case "$platform" in
  linux_amd64) packages="starshift_${version}_amd64.deb starshift-${version}-1.x86_64.rpm" ;;
  linux_arm64) packages="starshift_${version}_arm64.deb starshift-${version}-1.aarch64.rpm" ;;
  *) packages="" ;;
esac
for package in $packages; do
  alone "$package"
  provenance "$package"
  if [ "$mode" = signed ]; then
    summary "The package $package matches the signed checksums.txt and has its provenance."
  else
    summary "Rehearsal: the package $package matches the checksums.txt that is not signed."
  fi
done
