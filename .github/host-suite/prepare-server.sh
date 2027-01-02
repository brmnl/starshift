#!/bin/bash
# Turns a disposable machine with Ubuntu or Debian into the server of the
# host suite (internal/hostsuite): a server without Docker Engine, with an
# SSH service and two accounts that accept the public key KEY_FILE.
#
# It DESTROYS what the machine holds of Docker. It runs as root, and only
# when STARSHIFT_HOST_SUITE_DISPOSABLE is "yes".
#
#   prepare-server.sh [--loopback] KEY_FILE
#
# With --loopback the SSH service listens on the loopback addresses alone
# before the first account is added: on a hosted runner it listens on every
# address, and no job opens remote access to a runner. A virtual machine
# that is reached from its host is prepared without the option.
set -euo pipefail

if [ "${STARSHIFT_HOST_SUITE_DISPOSABLE:-}" != yes ]; then
  echo 'prepare-server.sh: STARSHIFT_HOST_SUITE_DISPOSABLE is not "yes": this script destroys the Docker Engine of the machine and changes its SSH service' >&2
  exit 2
fi
if [ "$(id -u)" -ne 0 ]; then
  echo 'prepare-server.sh: it runs as root' >&2
  exit 2
fi
loopback=no
if [ "${1:-}" = --loopback ]; then
  loopback=yes
  shift
fi
key_file=$1
ssh-keygen -l -f "$key_file"
export DEBIAN_FRONTEND=noninteractive

echo '== Docker Engine'
systemctl stop docker.socket docker.service containerd.service 2>/dev/null || true
installed=()
for package in docker-ce docker-ce-cli docker-ce-rootless-extras docker-buildx-plugin docker-compose-plugin \
  docker-model-plugin containerd.io docker.io docker-compose docker-doc podman-docker containerd runc; do
  if [ "$(dpkg-query -W -f '${db:Status-Status}' "$package" 2>/dev/null)" = installed ]; then
    installed+=("$package")
  fi
done
if [ "${#installed[@]}" -gt 0 ]; then
  apt-get -o DPkg::Lock::Timeout=120 purge --yes "${installed[@]}"
fi
rm -rf /var/lib/docker /var/lib/containerd /etc/docker /etc/containerd /run/docker /run/docker.sock /run/containerd \
  /etc/apt/keyrings/docker.asc /etc/apt/keyrings/docker.gpg /etc/apt/sources.list.d/docker.list /etc/apt/sources.list.d/docker.sources
if ip link show docker0 >/dev/null 2>&1; then
  ip link delete docker0
fi
if getent group docker >/dev/null; then
  groupdel docker
fi
# What the engine left in the kernel: a fresh server has no filter rules of
# Docker, no AppArmor profile of Docker and no forwarding, and the engine
# that the suite installs must bring each of them. Other tables stay, such
# as the one of the cloud provider.
for table in 'ip nat' 'ip filter' 'ip raw' 'ip6 nat' 'ip6 filter' 'ip6 raw'; do
  read -r family name <<< "$table"
  rules=$(nft list table "$family" "$name" 2>/dev/null || true)
  if [[ $rules == *DOCKER* ]]; then
    nft delete table "$family" "$name"
  fi
done
if grep -q '^docker-default ' /sys/kernel/security/apparmor/profiles 2>/dev/null; then
  printf docker-default > /sys/kernel/security/apparmor/.remove
fi
sysctl -w net.ipv4.ip_forward=0
for program in docker dockerd containerd runc; do
  if path=$(command -v "$program"); then
    echo "prepare-server.sh: $path is still there" >&2
    exit 1
  fi
done

if [ "$loopback" = yes ]; then
  echo '== SSH service on the loopback addresses'
  # Ubuntu starts the service through ssh.socket. A generator of the
  # package writes the addresses of sshd_config into a drop-in of that unit,
  # so both are set: the drop-in below is read last, and ListenAddress holds
  # where the service opens its own socket.
  printf 'ListenAddress 127.0.0.1\nListenAddress ::1\n' > /etc/ssh/sshd_config.d/00-host-suite.conf
  install -d -m 0755 /etc/systemd/system/ssh.socket.d
  printf '[Socket]\nListenStream=\nListenStream=127.0.0.1:22\nListenStream=[::1]:22\n' \
    > /etc/systemd/system/ssh.socket.d/zz-host-suite.conf
  sshd -t
  systemctl daemon-reload
  systemctl stop ssh.socket ssh.service
  systemctl start ssh.socket
  listeners=$(ss -H -l -t -n 'sport = :22' | awk '{ print $4 }' | sort)
  printf 'listeners on port 22:\n%s\n' "$listeners"
  if [ "$listeners" != $'127.0.0.1:22\n[::1]:22' ]; then
    echo 'prepare-server.sh: the SSH service does not listen on the loopback addresses alone; no account was added' >&2
    exit 1
  fi
fi

echo '== Accounts'
# The password field "*" permits no password and leaves the account open to
# a login with a key.
for account in deploy visitor; do
  useradd --create-home --shell /bin/bash --password '*' "$account"
  install -d -m 0700 -o "$account" -g "$account" "/home/$account/.ssh"
  install -m 0600 -o "$account" -g "$account" "$key_file" "/home/$account/.ssh/authorized_keys"
  id "$account"
done
printf 'deploy ALL=(ALL) NOPASSWD: ALL\n' > /etc/sudoers.d/host-suite-deploy
chmod 0440 /etc/sudoers.d/host-suite-deploy
visudo -c

# The suite changes no server without this mark.
echo disposable > /etc/starshift-host-suite
echo 'The server of the host suite is prepared.'
