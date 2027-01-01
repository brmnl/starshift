# The image of the ingress of starshift: the program of Caddy with the
# modules of its standard distribution and the switch module of the project,
# on the base of the official Caddy image. docs/design/assumptions.md, F-931
# and F-932, records the official build settings and the official build file
# that this file follows.
#
# The build context is the folder of this file. Both stages name their base
# image by digest. The program is built from the module files of the folder:
# go.mod names the version of Caddy, and go.sum records the checksum of every
# dependency. Nothing is fetched at build time except those modules and the
# packages of the base.
#
# The file builds linux/amd64 and linux/arm64. The first stage runs on the
# platform of the build machine and compiles for the platform of the image.

# The Go toolchain, by the digest of its image index. Dependabot proposes a
# new tag or digest of both base images, and the image pipeline builds the
# image again when the update is merged (DST-044).
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868 AS build

# The toolchain of the base image builds the program: none is downloaded.
# The module files are not changed, and every module is checked against its
# recorded checksum.
ENV GOTOOLCHAIN=local \
    GOFLAGS=-mod=readonly \
    CGO_ENABLED=0

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify

COPY cmd ./cmd
COPY internal ./internal
COPY trafficswitch ./trafficswitch

# The settings of the official program: its build tags, no cgo, no paths of
# the build machine, no symbol table.
ARG TARGETOS
ARG TARGETARCH
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -mod=readonly -trimpath -tags nobadger,nomysql,nopgx -ldflags "-s -w" -o /out/caddy ./cmd/caddy

# The base of the official image, by the digest of its image index.
FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

# The certificate authorities and the media types, as in the official image.
RUN apk add --no-cache ca-certificates mailcap

# The directories of the official image, with its access rights.
RUN set -eux; \
    mkdir -p /config/caddy /data/caddy /etc/caddy /usr/share/caddy; \
    chmod 1777 /config/caddy /data/caddy

COPY Caddyfile /etc/caddy/Caddyfile

# The program carries no file capability: the ingress container binds its
# ports through a kernel setting (ING-008).
COPY --from=build /out/caddy /usr/bin/caddy

# See https://caddyserver.com/docs/conventions#file-locations.
ENV XDG_CONFIG_HOME=/config \
    XDG_DATA_HOME=/data

# The version is the precise tag of a published image.
ARG VERSION=0.0.0-local
ARG REVISION=unknown
ARG CREATED=1970-01-01T00:00:00Z
LABEL org.opencontainers.image.title="StarShift ingress" \
      org.opencontainers.image.description="Caddy with the switch module of starshift" \
      org.opencontainers.image.source="https://github.com/brmnl/starshift" \
      org.opencontainers.image.url="https://github.com/brmnl/starshift" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}" \
      org.opencontainers.image.created="${CREATED}"

EXPOSE 80
EXPOSE 443
EXPOSE 443/udp
EXPOSE 2019

WORKDIR /srv

CMD ["caddy", "run", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile"]
