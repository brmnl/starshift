#!/bin/bash
# Entry point of the test server. It prepares the container, then runs
# Docker Engine and the OpenSSH server until one of them ends or the
# container is stopped.
#
# The variable TESTSERVER_AUTHORIZED_KEY holds the one public key that may
# log in as the account "deploy".

set -euo pipefail

fail() {
  printf 'testserver: %s\n' "$1" >&2
  exit 1
}

# The public key of the test.
if [[ -z "${TESTSERVER_AUTHORIZED_KEY:-}" ]]; then
  fail 'the variable TESTSERVER_AUTHORIZED_KEY is not set'
fi
install --directory --mode 0700 --owner deploy --group deploy /home/deploy/.ssh
printf '%s\n' "$TESTSERVER_AUTHORIZED_KEY" > /home/deploy/.ssh/authorized_keys
chown deploy:deploy /home/deploy/.ssh/authorized_keys
chmod 0600 /home/deploy/.ssh/authorized_keys

# With TESTSERVER_ROOT_LOGIN set to "yes" the same key may log in as root,
# with a public key only: the tests of "server setup --apply" run the setup
# script as the administrator of the server. Without the variable only the
# account "deploy" may log in.
if [[ "${TESTSERVER_ROOT_LOGIN:-}" == yes ]]; then
  install --directory --mode 0700 --owner root --group root /root/.ssh
  printf '%s\n' "$TESTSERVER_AUTHORIZED_KEY" > /root/.ssh/authorized_keys
  chmod 0600 /root/.ssh/authorized_keys
  sed -i -e 's/^AllowUsers deploy$/AllowUsers deploy root/' -e 's/^PermitRootLogin no$/PermitRootLogin prohibit-password/' /etc/ssh/sshd_config
  grep -q '^AllowUsers deploy root$' /etc/ssh/sshd_config || fail 'the configuration of the SSH server does not permit root'
  grep -q '^PermitRootLogin prohibit-password$' /etc/ssh/sshd_config || fail 'the configuration of the SSH server does not permit root'
fi
unset TESTSERVER_AUTHORIZED_KEY TESTSERVER_ROOT_LOGIN

# The host key belongs to the container, not to the image: it is generated
# at the first start and kept when the container is restarted.
if [[ ! -e /etc/ssh/ssh_host_ed25519_key ]]; then
  ssh-keygen -q -t ed25519 -N '' -C '' -f /etc/ssh/ssh_host_ed25519_key
fi
mkdir -p /run/sshd

# Control groups version 2, with the container in a control group namespace
# of its own. The engine creates the groups of its containers below the
# root group, which is possible only when the root group holds no process
# and delegates its controllers. So every process moves to the group "init"
# first. A process that enters the container meanwhile, such as the command
# with which the package testserver asks whether the engine answers, joins
# the root group and keeps the controllers from being delegated. The
# processes are therefore moved again until the delegation succeeds, at
# most 100 times, 0.1s apart.
if [[ ! -f /sys/fs/cgroup/cgroup.controllers ]]; then
  fail 'control groups version 2 are needed'
fi
mkdir -p /sys/fs/cgroup/init
read -r -a controllers < /sys/fs/cgroup/cgroup.controllers || true
if ((${#controllers[@]} == 0)); then
  fail 'the control group of the container has no controllers'
fi
delegated=false
for _ in {1..100}; do
  mapfile -t processes < /sys/fs/cgroup/cgroup.procs
  for process in "${processes[@]}"; do
    # A process that has ended in the meantime cannot be moved.
    echo "$process" > /sys/fs/cgroup/init/cgroup.procs 2> /dev/null || true
  done
  if printf '+%s ' "${controllers[@]}" > /sys/fs/cgroup/cgroup.subtree_control 2> /dev/null; then
    delegated=true
    break
  fi
  sleep 0.1
done
if [[ "$delegated" != true ]]; then
  fail 'the controllers of the root control group cannot be delegated'
fi

# IPv6, so that the engine can create dual-stack networks.
if [[ ! -d /proc/sys/net/ipv6 ]]; then
  fail 'the kernel provides no IPv6'
fi
echo 0 > /proc/sys/net/ipv6/conf/all/disable_ipv6
echo 0 > /proc/sys/net/ipv6/conf/default/disable_ipv6

# Process identifier files of an earlier run of this container would keep
# the engine from starting.
find /run -name '*.pid' -delete

dockerd &
engine=$!
/usr/sbin/sshd -D -e &
ssh_server=$!

# An orderly stop ends both services. The end of one service ends the
# container, so that a failure is visible from outside.
stop() {
  kill -TERM "$engine" "$ssh_server" 2> /dev/null || true
}
trap stop TERM INT

status=0
wait -n || status=$?
stop
wait || true
if ((status == 0)); then
  # A service of the test server never ends by itself.
  status=1
fi
exit "$status"
