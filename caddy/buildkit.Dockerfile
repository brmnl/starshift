# The BuildKit that builds the image of the ingress, by the digest of its
# image index: an input of the image like its base images (DST-043). The
# build script .github/ingress-image/build.sh runs it as a builder of the
# driver docker-container, so the bytes of the image do not depend on the
# Docker Engine of the build machine (F-1267). Dependabot proposes a new tag
# or digest, which passes the gates G2, G6 and G7 of DST-044. Nothing is built
# from this file.
FROM moby/buildkit:v0.35.2@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c
