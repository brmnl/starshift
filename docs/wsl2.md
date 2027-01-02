# starshift on Windows

No binary of `starshift` for Windows is published, and native Windows is deferred ([DST-020](spec/17-distribution-and-compatibility.md), [18-deferred-and-excluded.md](spec/18-deferred-and-excluded.md)). On Windows, use the Linux binary in a Linux distribution of WSL2. Install it inside the distribution with a method for Linux from [install.md](install.md), such as the verified download of the archive `linux_amd64` or `linux_arm64` for the architecture of the machine, and run every command of `starshift` in the shell of the distribution.

WSL2 is no build target of the project and has no tests of its own. A Linux distribution in WSL2 is a platform of Tier 2 of the operator machine: expected to work, not tested for releases ([compatibility matrix](compatibility.md)).

## Known limits

- **Keep the project in the Linux file system.** Put the project in a folder of the distribution, such as one below the home folder, and not on a Windows drive below `/mnt/c`. The files of a Windows drive show permission bits that grant access to the group and to others, and `chmod` does not change them there. A secret with the source `file` in such a folder is therefore refused with `secret.file_permissions` ([SCT-003](spec/12-secrets.md)), and moving the file into the Linux file system and giving it the mode `0600` corrects it.
- **The OpenSSH client of the distribution.** `starshift` starts the client `ssh` that the `PATH` of the distribution finds ([HST-009](spec/02-servers-and-ssh.md)), not the client of Windows. Install the OpenSSH client of the distribution, version 8.9 or later.
- **Builds.** `build`, and `deploy` when it builds, need the Docker command line with Buildx and a Docker Engine that it reaches from the distribution ([DST-017](spec/17-distribution-and-compatibility.md)). `starshift` installs, starts and configures no such product, and no arrangement of Docker for WSL2 is tested.
