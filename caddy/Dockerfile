# The image of the ingress of starshift: the program of Caddy with the
# modules of its standard distribution and the switch module of the project,
# on the base of the official Caddy image. docs/design/assumptions.md, F-931
# and F-932, records the official build settings and the official build file
# that this file follows.
#
# The build context is the folder of this file. The image is made of four
# inputs and nothing else (DST-043): the source of Caddy, which go.mod names
# and go.sum records by the checksum of every module; the image of the Go
# toolchain and the image of Alpine, both by digest; and the switch module of
# this folder. Nothing is fetched at build time except the modules that
# go.sum records, and no package is installed: the Alpine image holds the
# bundle of certificate authorities (F-1260), and the ingress serves no
# files, so it needs no table of media types.
#
# The build is reproducible: the image pipeline sets SOURCE_DATE_EPOCH to the
# release time of the Caddy version (F-1261) and lets BuildKit rewrite the
# times of the files to it, and the program is built without the paths and
# the version control data of the build machine. The BuildKit that builds it
# is the image that buildkit.Dockerfile names by digest. The final stage runs
# no command, so one build machine builds both linux/amd64 and linux/arm64
# without emulation, and any two build machines give the same digests
# (F-1263, F-1267).

# The Go toolchain, by the digest of its image index. Dependabot proposes a
# new tag or digest of both base images (DST-044).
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
# the build machine, no symbol table; and no data of version control, which
# the build context does not hold.
ARG TARGETOS
ARG TARGETARCH
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -mod=readonly -trimpath -buildvcs=false -tags nobadger,nomysql,nopgx -ldflags "-s -w" -o /rootfs/usr/bin/caddy ./cmd/caddy

# The directories of the official image, with its access rights, prepared
# here so that the final stage runs no command.
RUN set -eux; \
    mkdir -p /rootfs/config/caddy /rootfs/data/caddy /rootfs/etc/caddy /rootfs/usr/share/caddy /rootfs/srv; \
    chmod 1777 /rootfs/config/caddy /rootfs/data/caddy
# The mode is set here: COPY keeps the mode of the checkout, which depends
# on the umask of the build machine (F-1267).
COPY --chmod=0644 Caddyfile /rootfs/etc/caddy/Caddyfile

# The base of the official image, by the digest of its image index.
FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

# The program carries no file capability: the ingress container binds its
# ports through a kernel setting (ING-008).
COPY --from=build /rootfs/ /

# See https://caddyserver.com/docs/conventions#file-locations.
ENV XDG_CONFIG_HOME=/config \
    XDG_DATA_HOME=/data

# The version is the Caddy version and the version of the switch module, and
# the time is the release time of the Caddy version: both follow from the
# inputs, so the image of a pull request and that of the main branch are the
# same. The commit is an annotation of the published image index.
ARG VERSION=0.0.0-local
ARG CREATED=1970-01-01T00:00:00Z
LABEL org.opencontainers.image.title="StarShift ingress" \
      org.opencontainers.image.description="Caddy with the switch module of starshift" \
      org.opencontainers.image.source="https://github.com/brmnl/starshift" \
      org.opencontainers.image.url="https://github.com/brmnl/starshift" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.created="${CREATED}"

EXPOSE 80
EXPOSE 443
EXPOSE 443/udp
EXPOSE 2019

WORKDIR /srv

CMD ["caddy", "run", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile"]
