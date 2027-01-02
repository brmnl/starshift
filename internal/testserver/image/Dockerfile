# The test server of the integration tests: a system of one distribution of
# Tier 1 (DST-019) with an OpenSSH server, one unprivileged account and its
# own Docker Engine from the package repository of Docker. The package
# testserver builds this image and starts it as a privileged container.
#
# The build needs BuildKit and the argument ENGINE_VERSION, the version of
# Docker Engine, for example 29.8.2. The argument DISTRIBUTION names one of
# the base images below; without it the system is Debian 13.

ARG DISTRIBUTION=debian-13

# The base images, each as the index for all platforms. To change a digest,
# take it from "docker buildx imagetools inspect debian:trixie-slim", and
# likewise for the other tags. Only the image that DISTRIBUTION names is
# pulled.
FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979 AS debian-13
FROM ubuntu:24.04@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09 AS ubuntu-24.04
FROM ubuntu:26.04@sha256:a8417def3fc37c2d8cf513fe69ef871d415a45a27847779fae461c5047710edd AS ubuntu-26.04

FROM ${DISTRIBUTION}

# The signing key of the package repository of Docker, with the fingerprint
# 9DC8 5822 9FC7 DD38 854A E2D8 8D81 803C 0EBF CD88. It signs the packages
# of every distribution (F-419). The build fails when the file at the
# address changes.
ADD --checksum=sha256:1500c1f56fa9e26b9b8f42452a553675796ade0807cdce11975eb98170b3a570 \
    --chmod=0644 \
    https://download.docker.com/linux/debian/gpg /etc/apt/keyrings/docker.asc

# A name that cannot be resolved or a mirror that does not answer for a
# moment does not end the build: apt tries again, each time after a longer
# wait.
RUN printf 'Acquire::Retries "8";\n' > /etc/apt/apt.conf.d/80-retries

# Bash, flock of util-linux and the core utilities are part of the base
# image: GNU coreutils, and on Ubuntu 26.04 those of uutils (F-757).
# The package of the OpenSSH server generates host keys when it is
# installed. They are removed in the same step, so no layer holds a host
# key: the entry point generates the host key of each container.
#
# sudo is installed as most servers hold it. Its configuration is the one
# of the package, which names no rule for the account of the tests; visudo
# checks it, with the owner and the mode of its files. The entry point
# adds a rule for the account where a test asks for one.
RUN set -eu; \
    export DEBIAN_FRONTEND=noninteractive; \
    apt-get update; \
    apt-get install --yes --no-install-recommends ca-certificates openssh-server sudo; \
    rm -rf /var/lib/apt/lists/*; \
    rm -f /etc/ssh/ssh_host_*; \
    test -z "$(find /etc/ssh -name 'ssh_host_*')"; \
    visudo --check; \
    test -d /etc/sudoers.d

# The engine and its command line client at exactly the requested version.
# Recommended packages are left out: a server needs none of them, and
# without the AppArmor tools the engine loads no profile into the kernel of
# the machine that runs the tests. The repository has one folder for each
# distribution, and the version of a package ends with the release of it.
ARG ENGINE_VERSION
RUN set -eu; \
    test -n "${ENGINE_VERSION}"; \
    export DEBIAN_FRONTEND=noninteractive; \
    . /etc/os-release; \
    printf '%s\n' \
        'Types: deb' \
        "URIs: https://download.docker.com/linux/${ID}" \
        "Suites: ${VERSION_CODENAME}" \
        'Components: stable' \
        "Architectures: $(dpkg --print-architecture)" \
        'Signed-By: /etc/apt/keyrings/docker.asc' \
        > /etc/apt/sources.list.d/docker.sources; \
    apt-get update; \
    package_version="5:${ENGINE_VERSION}-1~${ID}.${VERSION_ID}~${VERSION_CODENAME}"; \
    apt-get install --yes --no-install-recommends \
        "docker-ce=${package_version}" \
        "docker-ce-cli=${package_version}" \
        containerd.io; \
    rm -rf /var/lib/apt/lists/*; \
    test "$(dockerd --version | cut -d ' ' -f 3)" = "${ENGINE_VERSION},"

# The account of the tests. It is a member of the group of the Docker
# socket and has no password; the password field "*" permits a login with a
# public key while password logins stay impossible.
RUN set -eu; \
    useradd --create-home --shell /bin/bash --groups docker --password '*' deploy

COPY --chmod=0644 sshd_config /etc/ssh/sshd_config
# The option PerSourcePenalties exists from OpenSSH 9.8 on, and an older
# server does not start with an option that it does not know. Ubuntu 24.04
# has 9.6, which applies no penalties.
RUN set -eu; \
    version="$(dpkg-query --show --showformat '${Version}' openssh-server)"; \
    if dpkg --compare-versions "${version}" lt 1:9.8; then \
        sed -i '/^PerSourcePenalties /d' /etc/ssh/sshd_config; \
    fi
COPY --chmod=0755 entrypoint.sh /usr/local/sbin/testserver-entrypoint

EXPOSE 22

# docker-init, which the engine package installs, is the first process: it
# forwards signals and collects the processes that sessions leave behind.
ENTRYPOINT ["/usr/libexec/docker/docker-init", "--", "/usr/local/sbin/testserver-entrypoint"]
