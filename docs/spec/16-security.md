# 16. Security

This document states the trust boundaries of `starshift`, what it protects and what it does not, the privileges it needs and never uses, how it treats the content of a repository, how it builds commands, which objects on a server it may change, where its files are, and the security process of the project. The mechanisms belong to their owners: SSH and server setup to [02-servers-and-ssh.md](02-servers-and-ssh.md), registries to [03-build-and-images.md](03-build-and-images.md), hardening to [08-services.md](08-services.md), secrets to [12-secrets.md](12-secrets.md), hooks to [13-hooks.md](13-hooks.md).

## 1. Trust model

### SEC-001 Assets and trust boundaries
**Tier:** Core
The documentation shall contain a threat model that names at least the assets and the trust boundaries of the two tables. It shall be updated in the same release as any change that adds, removes or moves a boundary.

| Asset | Where it is |
|---|---|
| Root access to each server | Reachable through the account of the server entry and the Docker socket |
| Keys of that account | Operator machine, CI system, SSH agent or hardware key |
| Secret values of applications | Their declared sources; the memory of `starshift` during a command; containers on servers |
| TLS private keys, account keys of certificate authorities, credentials of a DNS provider, password hashes of routes | The data volume of the ingress on each server |
| Application data | Docker volumes and declared paths on servers |
| Release records, records of services, the audit log | The state directory on each server |
| Routing configuration | The ingress configuration on each server |
| Images | The registry and the image store of each server |

| Boundary | Protection and its limit |
|---|---|
| Content of a repository (configuration, template, hook scripts, build files) to `starshift` | SEC-010, SEC-011 and SEC-013; unknown keys are rejected ([01-configuration.md](01-configuration.md), CFG-047) |
| Operator machine: the `starshift` process, declared commands, secrets in memory, keys | Trusted completely; no protection against its user or a declared command |
| CI system: an operator machine with the key and the secrets of a pipeline | The access controls of the CI system; one key per pipeline (SEC-006, SEC-007) |
| Connection to a server | SSH with verification of the host key at every hop and without agent forwarding ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-012, HST-016, HST-022); a jump server carries encrypted traffic only. Trusted for authenticity and integrity, not for staying up |
| Account on a server | None: SEC-005 |
| Container to server | The safety settings and named exceptions of [08-services.md](08-services.md) (SVC-038, SVC-042); the engine configurations that [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-033) refuses. The kernel is shared |
| Project to project on one server | Separate names and networks ([11-networking.md](11-networking.md), NET-008), exclusive host names ([06-ingress.md](06-ingress.md), ING-025), SEC-023. No security boundary (SEC-004) |
| Internet to ingress | The ingress publishes its configured HTTP and HTTPS ports, by default 80 and 443, and the metrics port where metrics are enabled, and nothing else; its administration endpoint is published on no interface ([06-ingress.md](06-ingress.md), ING-005, ING-009; [07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-031) |
| Registry | Servers pull and run images by digest; transport and trust settings of each client ([03-build-and-images.md](03-build-and-images.md), IMG-004, IMG-008) |
| Local registry and its forwarding | SEC-021 |

### SEC-002 Actors and mitigations
**Tier:** Core
The threat model shall cover at least the actors of the table, and `starshift` shall provide each mitigation named there, as the linked requirement states it.

| Actor | Main attack paths | Mitigations |
|---|---|---|
| Contributor to the repository | A configuration that asks for privileged mode, the Docker socket or sensitive paths of the server; a hostile hook, secret command, build file or image; values crafted to inject commands | Unknown keys rejected ([01-configuration.md](01-configuration.md), CFG-047); high-risk settings blocked without a named exception and shown in the plan ([08-services.md](08-services.md), SVC-042, SVC-043); SEC-010, SEC-011, SEC-015, SEC-018 |
| Compromised CI system | The key and the secrets of the pipeline | SEC-006, SEC-007; secrets resolved only on need ([12-secrets.md](12-secrets.md), SCT-011) |
| Stolen key of an operator | Use from another machine | Source addresses and expiry (SEC-007); keys in an agent or on a hardware key ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-019); revocation per key |
| Compromised application container | Escape to the server; movement to other containers; exhaustion of resources; the administration endpoint of the ingress | Safety settings ([08-services.md](08-services.md), SVC-038); one network per project and environment ([11-networking.md](11-networking.md), NET-008); the administration endpoint stays inside the ingress container ([06-ingress.md](06-ingress.md), ING-009) |
| Another project on the same server | The shared Docker Engine, ingress, disk and published ports | Separate names and networks; exclusive host names ([06-ingress.md](06-ingress.md), ING-025); SEC-023, SEC-024 |
| Network attacker | Impersonation of a server; published ports and the ingress; registry traffic | Host keys are never accepted automatically ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-025, HST-026); nothing is published by default ([11-networking.md](11-networking.md), NET-016); registry transport ([03-build-and-images.md](03-build-and-images.md), IMG-004) |
| Hostile registry or image | Another image behind a tag; hostile content; labels that imitate ownership | Images run by digest ([03-build-and-images.md](03-build-and-images.md), IMG-008); SEC-022; safety settings |
| Unprivileged local user of a server | Files of `starshift`; ports on the loopback interface | Access rights of the state directory ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-003); no administration port published; SEC-021; the credential of the local registry ([03-build-and-images.md](03-build-and-images.md), IMG-033) |
| Another local user of the operator machine | The port of the local registry on the loopback interface; sockets, temporary files and logs of `starshift` | The local registry answers only requests with the credential of the invocation ([03-build-and-images.md](03-build-and-images.md), IMG-033); SEC-026 |

### SEC-003 What is not protected
**Tier:** Core
The documentation shall state each limit of the table in plain words, as a limit or a recommendation and never as a property that `starshift` guarantees. Neither `starshift` nor its documentation shall claim a protection that the table denies.

| No. | Limit |
|---|---|
| 1 | No isolation against a hostile co-tenant: every account that can deploy to a server is equivalent to `root` there and can read and change everything of every project, secrets and data included. Separate networks, names and labels prevent accidents only |
| 2 | A stolen or misused key gives root access to every server that accepts it |
| 3 | Whoever can change the deployed configuration or the code of an image controls that application and, through an accepted named exception ([08-services.md](08-services.md), SVC-042), the server. The repository also holds the inventory and the records that identify its servers, `.starshift/known_hosts` and `.starshift/engines` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-023, HST-034): a change of an address together with these records directs a deployment, with its secrets, to another machine, and `starshift` asks no question about such a change, because it keeps no memory of an earlier run on the operator machine and a CI system has none. Protection of the deployed branch is the control, and a review of a change under `servers` and under `.starshift/` is part of it |
| 4 | Declared commands are not sandboxed, and no question precedes them: a command that deploys, rolls back or runs a task executes them with all privileges of the user and reads the environment variables and files that the configuration names, the sources of secrets among them. `starshift` examines neither the content of a script that a hook names nor the build file or the build context. The control is that `starshift` is used only in a repository that the user trusts (SEC-011) |
| 5 | Containers share the kernel of the server. Safety settings reduce the risk of an escape and do not remove it; `root` in a container is `root` on the server after an escape. Memory and CPU are unlimited unless a service sets limits |
| 6 | Secrets are stored unencrypted on servers, and backups of the data directory of Docker and of the data volume of the ingress contain them ([12-secrets.md](12-secrets.md), SCT-023) |
| 7 | A pinned digest proves identity, not safety |
| 8 | Labels, records and the audit log on a server are no proof: any account with Docker access can change them, and an object with the reserved labels is treated as created by `starshift` (SEC-023). The limits of the audit log are in [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md) (STA-027). A changed record cannot obtain a secret that the configuration on the operator machine does not give to that service on that server ([12-secrets.md](12-secrets.md), SCT-026) |
| 9 | The locks bind invocations of `starshift` only ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-015). `exec`, `server exec` and `server shell` take no lock and ignore a freeze. What is changed through them or outside `starshift` is drift: reported, not prevented ([00-overview.md](00-overview.md), section 6.5) |
| 10 | Published ports are not filtered by the rules of common firewall front ends ([11-networking.md](11-networking.md), NET-034) |
| 11 | During delivery through the local registry, the forwarded port is open to every local user of the server (SEC-021) |
| 12 | Handling of keys is a recommendation that `starshift` cannot verify: one key per operator and pipeline, restriction, expiry, storage in an agent or on a hardware key |
| 13 | Vulnerabilities in Docker Engine, Caddy, the kernel and the applications are outside the control of `starshift` |
| 14 | Caddyfile text that the configuration adds to the ingress, global options and snippets ([06-ingress.md](06-ingress.md), ING-013), is as trusted as the whole ingress of the server: it acts on the requests of every project on the server, and `starshift` does not confine it to the route that imports it. Whoever may deploy to a server is trusted with its ingress (SEC-004) |

### SEC-004 One server is one trust zone
**Tier:** Core
The documentation shall recommend separate servers or virtual machines for parties that do not trust each other and shall describe sharing a server as suitable only for projects under one administration. `starshift` shall provide no feature that is described as separating such parties on one server. The names of the projects and environments on a server are not confidential among the accounts that can deploy to it, and `starshift` shall not present the fact that it shows only the selected project and environment as a protection. Whoever may deploy to a server is trusted with its ingress, and the documentation of the keys `ingress.global_options` and `ingress.snippets` shall warn that their text is as trusted as the whole ingress of the server (SEC-003, limit 14).

## 2. Privileges

### SEC-005 Docker access is root access
**Tier:** Core
`starshift` shall treat every account that can use Docker Engine on a server as equivalent to `root` on that server. The documentation of server preparation and the threat model shall contain the statement "Access to Docker on a server is equivalent to root access on that server"; `server check` and `server setup` state it ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-043, HST-047). `starshift` shall offer no roles, no permissions per operator and no setting that suggests a limit on such an account: access is controlled by the accounts and keys of each server and by the access controls of the CI system.

### SEC-006 Dedicated account for deployments
**Tier:** Core
The documentation shall recommend one dedicated account per server with the properties of the table. Every command shall work with such an account, also where direct login as `root` over SSH is disabled, except `server setup --apply`, which needs an account that can elevate privileges ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-048). The treatment of the account `root` is stated there (HST-005).

| Property of the recommended account |
|---|
| Used for deployments only |
| Authentication by key only, no password |
| Member of the group of the Docker socket and of no other privileged group |
| No right to elevate privileges, for example through `sudo` |
| One key per operator and per CI pipeline, so that access can be attributed and revoked individually |

### SEC-007 Restriction of the key
**Tier:** Release 1
`starshift` shall work when the key of the account carries restricting options in the `authorized_keys` file of the server, as the table states. The documentation shall state what the options achieve (attribution and revocation per key; no terminal, no forwarding, no `~/.ssh/rc`; limits on source addresses and lifetime) and what they do not: they prevent neither commands nor a shell without a terminal, do not affect password logins, which the account and the SSH server control, and leave a key that reaches the Docker Engine API equivalent to `root`.

| Option | Behaviour of `starshift` |
|---|---|
| `restrict` | All commands work, except as the next two rows state; `exec` and `run` with an interactive terminal need no terminal on the SSH connection |
| `pty`, added to `restrict` | Needed only for `server shell` and `server exec --tty` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-050, HST-051). Without it they fail with exit class 4 and name the missing option, and the command of the operator has not run |
| `port-forwarding`, added to `restrict` | Needed only for delivery through the local registry; without it the forwarding is refused ([03-build-and-images.md](03-build-and-images.md), IMG-036). `permitlisten="127.0.0.1:<port>"`, with the value of `registry.transfer.port`, limits remote forwarding to that listener; `port-forwarding` also permits local forwarding, which `permitlisten` does not limit |
| `from="<addresses>"` | No effect on `starshift` |
| `expiry-time="<time>"` | After that time the connection fails as an authentication failure, is not retried, and nothing on the server changes |
| `command="..."` | Not supported: the Docker Engine API stream and the fixed scripts cannot run under one forced command |

### SEC-008 No privilege elevation
**Tier:** Core
`starshift` shall never elevate privileges, on the operator machine or on a server, except in `server setup --apply`, which elevates only for the script that `server setup` prints ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-047 to HST-049). No command shall do what the table lists.

| Never done |
|---|
| Starting `sudo`, `su`, `doas`, `pkexec` or another program whose purpose is to change the user, outside `server setup --apply` |
| Writing the configuration of the Docker daemon, of the SSH server or of a firewall |
| Creating, changing or removing a user account or a group, except for the one group membership that `server setup --grant-docker-access` adds |
| Installing a program with the set-user-ID or set-group-ID bit |

### SEC-009 Explicit updates only
**Tier:** Core
`starshift` shall update nothing as a side effect, as the table states. The release notes shall state every change of a pinned digest and the version of the component behind it, and every change of the supported lines of the ingress image ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-040).

| Never updated as a side effect | Explicit way |
|---|---|
| Docker Engine and packages of the operating system | None in `starshift` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-049) |
| A running ingress container, because the project has published a newer image of its line or because another version of `starshift` is in use | The finding `ing.image_update_available` reports the newer image, `ingress upgrade` applies it ([06-ingress.md](06-ingress.md), ING-002, ING-042) |
| A stateful service, during an ordinary deployment | `service update` or `deploy --update-stateful` ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-008, DAT-010, DAT-011) |
| `starshift` itself | Installation of another version ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-015) |

## 3. Content of a repository

### SEC-010 Static commands execute nothing
**Tier:** Core
A static command ([00-overview.md](00-overview.md), section 9), the help of every command and the completion of command lines in a shell shall do nothing that the table lists, for every input, including a configuration file or template written to attack the operator machine. Loading and rendering a configuration, and completion, are stated in [01-configuration.md](01-configuration.md) (CFG-021, CFG-036) and [15-cli-and-output.md](15-cli-and-output.md) (CLI-040).

| Never done by a static command |
|---|
| Starting another program, `ssh`, `docker`, `git` and `sh` included |
| Opening a network connection or looking up a name |
| Resolving a secret, running a secret command or reading the content of a file named as a secret source |
| Running a hook |
| Writing a file, except that `init` creates the starter configuration |
| Removing a directory that an earlier invocation left (SEC-026) |

### SEC-011 Commands declared in a repository
**Tier:** Core
A declared command is a command that the configuration names and that `starshift` runs: a hook entry, a `pre_update` entry of a stateful service, or the `command` source of a secret. Declared commands and the build shall run only as the table states: never before the configuration has passed validation, never because of the name or location of a file, and never in a shell of a server or as another process of a server outside a container. The only place on a server where a declared command runs is the container of an entry with `in: release` ([13-hooks.md](13-hooks.md), HKS-005, HKS-010). On the operator machine they run with all privileges of the user who runs `starshift` and are not sandboxed, which the documentation shall state; `starshift` shall pass them no handle to its SSH connections, its SSH agent or its lock, and no open file besides their standard input, standard output and standard error: this holds for every program that `starshift` starts, and also for a file that was open when `starshift` itself was started, as a terminal or a CI system can leave one, which no program that `starshift` starts inherits. Commands that only read from servers, such as `status`, `logs`, `releases`, `audit`, `lock status`, `ingress status` and `server check`, shall run no hook and no build. `starshift` shall ask no question about a declared command or about the source of a secret before it runs the command or reads the source. The documentation shall state that the commands which deploy, roll back or run tasks execute the declared commands of the configuration with the rights of the user and read the environment variables and files that it names as sources of secrets, that `starshift` is therefore to be used only in a repository that the user trusts, and that a static command executes nothing of a configuration (SEC-010).
Why: a user starts such a command on purpose, as with any tool that runs the commands of a repository on request. A question before each run would be unusual, and a burden where no person is present, as in a CI system.

| What runs | Declared in | Where | When |
|---|---|---|---|
| Image build | `build`, with its build file and build context | In Docker on the operator machine, or in the builder that the user names | `build`, and `deploy` when it builds ([03-build-and-images.md](03-build-and-images.md), IMG-022, IMG-023) |
| Hook entry | `hooks` | On the operator machine with `sh`, from the folder of the configuration file; with `in: release`, in a container of the new image on a server | At its hook point ([13-hooks.md](13-hooks.md), HKS-003 to HKS-005, HKS-010) |
| `pre_update` entry | `services.<name>.pre_update` | As a hook entry | Before the update of that stateful service ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-015) |
| Secret command | `secrets`, source `command` | On the operator machine with `sh` | When an action of the command consumes that secret, and in `secrets check` ([12-secrets.md](12-secrets.md), SCT-004, SCT-012) |

What a declared command receives, its timeout and the redaction of its output are stated in [13-hooks.md](13-hooks.md) (HKS-006 to HKS-009, HKS-023) and [12-secrets.md](12-secrets.md) (SCT-005); what an invocation of `starshift` that it starts may do in HKS-021. An alias runs nothing by itself and cannot confirm, grant trust or skip a check (HKS-025).

### SEC-013 Settings that a configuration cannot supply
**Tier:** Core
The configuration format shall offer no way to supply anything of the table. A configuration that tries is invalid (exit class 3), because unknown keys are rejected.

| Not configurable | Remark |
|---|---|
| Options of the SSH client, a proxy command, the path of an SSH configuration file, agent forwarding | [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-014); the SSH configuration of the operator, outside the repository, is the place for anything else |
| Private key material or the passphrase of a key written in the configuration file | An identity is a file or a secret, or comes from an agent, and a passphrase is the value of a secret (HST-020, HST-021, HST-054) |
| Options of the Docker command line or fields of the Docker Engine API, other than through the documented keys | No raw options are passed through |
| The path of a program that `starshift` starts for its own purposes | SEC-014 |
| A label in the `dev.starshift.` namespace | SEC-022 |

### SEC-014 Programs started by `starshift`
**Tier:** Core
`starshift` shall find the programs it starts for its own purposes (`ssh`, `docker`, `git`) through the `PATH` of the user, on Linux and on macOS alike, shall ignore relative and empty entries of `PATH`, and shall never start a program because it lies in the current directory. The shell of hook entries and of secret commands is the fixed path `/bin/sh` ([13-hooks.md](13-hooks.md), HKS-005; [12-secrets.md](12-secrets.md), SCT-004) and is not searched for. On macOS, and on no other system, `starshift` also starts `/bin/ps`, at this fixed path and with constant arguments, to find the processes that the SSH client started for jump servers ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-015). A program that is found through no other entry ends the command with exit class 4, and the message names the program. `git` shall run only in commands that build or that determine a version.

## 4. Commands, values and paths

### SEC-015 No value in a shell command line
**Tier:** Core
For its internal operations, `starshift` shall never build a shell command line from a value that comes from the configuration, the command line, the environment, a secret or a response of a server. Values travel as the table states. No secret value is an argument of a process, on either machine ([12-secrets.md](12-secrets.md), SCT-030).

| Where | Rule |
|---|---|
| Docker on a server | Every operation on containers, images, networks and volumes is a request to the Docker Engine API, and values travel in the request. The remote command that carries the API is one constant string ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-032) |
| Everything else on a server | Fixed scripts, whose text is a constant of the release of `starshift`. The setup script is put together from constant parts, one for each step that is pending on a server ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-047): which parts it holds follows from what the server lacks, and no value of a server or of the configuration enters its text. The remote command of every SSH session is one of a fixed set of constant strings, and every value follows as data on standard input (HST-036). A script uses a value only inside quoted expansions: never through `eval`, never as a command name, never unquoted |
| Utilities that a fixed script starts | They receive validated values that are not secret, each as one argument, for example a path below the state directory that contains the project name. Such a value is never read as shell code |
| Operator machine | Other programs are started with an argument list, not through a shell. A declared command is text for `sh`: it is passed as written in the loaded configuration, nothing is added, and context reaches it through environment variables |
| Operator commands | `server exec`, `server shell`, `exec` and `run` execute what the operator gives on the command line or through an alias: `exec` and `run` as an argument list through the Docker Engine API, `server exec` as data that a fixed script hands to the shell of the server (HST-050). `starshift` adds no configuration value. These are not declared commands |

### SEC-016 Argument lists and option injection
**Tier:** Core
Where `starshift` starts a program with an argument list, it shall prevent a value from being read as an option. The separator `--` precedes positional values wherever the program supports it, and a relative file path is passed with the prefix `./`. The shell of a declared command is started as `/bin/sh -c -- <text>`, so that a text which begins with `-` is the command and no option of the shell ([13-hooks.md](13-hooks.md), HKS-005; [12-secrets.md](12-secrets.md), SCT-004). A server address, user name, image reference, builder name or version that starts with `-` is rejected at validation (exit class 3).

### SEC-017 Values, encodings and data from servers
**Tier:** Core
Every value of the configuration shall be validated against the grammar of its kind, stated where the value is defined, and shall reach its destination in the encoding of that destination, as the table states. A value that fails its grammar, and a NUL byte in any string, makes the configuration invalid (exit class 3). An identifier is a name from which `starshift` builds an object name, a reserved label value or a path component in the state directory: the name of a project, environment, service, task, server, group, volume, network, secret or alias. Data that a server returns is input from outside: `starshift` shall parse it as data, never execute it, and replace control characters when it places such a string in one of its own messages. Raw output that the operator asks for is passed on as [14-operations.md](14-operations.md) (OPR-021) and [10-tasks-and-commands.md](10-tasks-and-commands.md) (TSK-027) state; the content of a diagnostic snapshot is stated in OPR-026.

| Kind of value | Grammar | Destination and encoding |
|---|---|---|
| Identifier | Strict, stated with each name: no white space, control character, character with a meaning in a shell, path separator, `..` or leading hyphen | Part of a name, of a label value or of a path; data in an Engine API request or on the standard input of a fixed script |
| Path on the operator machine | [01-configuration.md](01-configuration.md) (CFG-038) | One element of an argument list (SEC-016), or opened by `starshift` itself |
| Path on a server or in a container | Absolute and normalised (CFG-039, SEC-018) | A field of an Engine API request, or data for a fixed script |
| Image reference, repository, registry address | Docker reference syntax ([03-build-and-images.md](03-build-and-images.md), IMG-001, IMG-002): `/`, `:` and `@` are allowed, white space and control characters are not | A field of an Engine API request, or one element of an argument list |
| Version | IMG-010 | A tag, a label value, a field of a record |
| Server address, user name | [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-002) | The generated SSH configuration file, or the destination of `ssh` after `--` |
| Label of the user | Key: the rules of Docker, outside the reserved namespace (SEC-022). Value: any text ([08-services.md](08-services.md), SVC-014) | Fields of an Engine API request; never part of a name, a path or a command line |
| Environment value, command, entry point, argument of a container, build argument | Any text, line breaks and shell characters included | Separate elements of an Engine API request or of an argument list; never through a shell |
| Text of a declared command | Any text for `sh` | Passed to `sh` unchanged |
| Value written into the ingress configuration | The grammar of its key ([06-ingress.md](06-ingress.md), [07-tls-and-request-handling.md](07-tls-and-request-handling.md)) | The encoding of the Caddy configuration, so that no value leaves its field |

### SEC-018 Paths on servers
**Tier:** Core
The source of a bind mount ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-021, DAT-024) shall be absolute and normalised: no `.` or `..` component and no repeated or trailing separator. A source shall be refused (exit class 3) when it is a protected path, lies inside one or contains one; the only exception is the Docker socket, through the named exception of [08-services.md](08-services.md) (SVC-042). Where a component of a path inside the state directory that must be a directory is a symbolic link or no directory, `starshift` shall write nothing and stop with exit class 4, naming the path. The documentation shall state that the list prevents mistakes and is no security boundary: symbolic links on the server are not resolved at validation, and a path outside the list can lead to the same storage.

| Source | Result |
|---|---|
| `/etc`, `/proc`, `/sys`, `/dev`, `/run`, `/var/run`, `/var/lib/docker`, `/var/lib/starshift`, `/root`, `/home`, `/boot`, and every path inside one | Refused: protected |
| `/`, `/var`, `/var/lib` | Refused: they contain a protected path |
| `/var/lib/myapp`, `/srv/data` | Accepted |

The destination of a file that is copied into a container is checked as [12-secrets.md](12-secrets.md) (SCT-019) and [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md) (DAT-033) state.

## 5. Managed components and the network

### SEC-019 Images of managed components
**Tier:** Core
A managed component is a component that `starshift` starts for its own purposes: the ingress, whose image the project builds from Caddy and its switch module ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-043), and the local registry, whose image is that of a third party. `starshift` shall pull and start the images of managed components by digest and never by a tag alone. The digest of the image of the local registry is a constant of each release of `starshift`, listed in its release notes and compatibility matrix (DST-022, DST-040). The digest of the ingress image is no constant of a release: it is established on each server when its ingress is created or upgraded and is recorded there ([06-ingress.md](06-ingress.md), ING-002). The keys that name another image accept only the references that their requirements state ([06-ingress.md](06-ingress.md), ING-003; [03-build-and-images.md](03-build-and-images.md), IMG-033).

### SEC-020 Network connections
**Tier:** Core
`starshift` shall cause network connections for its own operation only for the purposes of the table, whether it opens them itself or a program, a script, a Docker daemon or a managed component opens them on its behalf. It shall send no usage data, no crash report and no other telemetry ([15-cli-and-output.md](15-cli-and-output.md), CLI-038) and shall not check for new versions of itself. Outside this requirement are the connections that declared commands and builds open, and the traffic of applications: the connections of the containers of services and tasks, and the requests that the ingress receives and passes to them.

| Connection | Made by |
|---|---|
| SSH to the servers and jump servers of the inventory | `ssh`, started by `starshift` |
| To the registries that the configuration names, to the registries of the images of managed components (SEC-019), and to the token and storage services to which such a registry directs its client. Among them is the question of the Docker daemon of a server to the registry of the ingress image, which digest a tag names ([06-ingress.md](06-ingress.md), ING-002); `starshift` itself asks no registry. Where `cosign` verifies the signature of an ingress image on the operator machine (ING-002), it connects to that registry and to the signing service, as it does for the verification of [03-build-and-images.md](03-build-and-images.md) (IMG-041) | Docker and the other clients of [03-build-and-images.md](03-build-and-images.md) (IMG-004, IMG-030) on the operator machine, and the Docker daemon of each server, each with its own trust settings. `starshift` contains no registry client |
| To the local registry, on loopback addresses and through the forwarding of SEC-021 | `starshift` and Docker on the operator machine; the Docker daemon of each server |
| From a server to the package sources of its distribution and to `download.docker.com` | The script of `server setup`, in its steps 1 to 4 only ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-047) |
| From the ingress to the certificate authority and, with DNS validation, to the service of the DNS provider, to obtain and renew certificates | The ingress container ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-003, TLS-004, TLS-008) |
| Name resolution for these destinations | The resolver of the machine that connects |
| Resolution of the host names of routes with `tls: auto`, and of the address of their server in the inventory, before certificates are requested ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-006) | The resolver of the operator machine, which `starshift` asks. No connection to a resolved address is opened for this purpose |
| TCP connections to the ports 80 and 443 of the addresses of a host name, after its resolution, only when its certificate is still pending at the end of the wait ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-005) | `starshift` on the operator machine. It closes each connection as soon as it is open and sends no byte |

### SEC-021 Reach of the local registry
**Tier:** Core
During delivery through the local registry ([03-build-and-images.md](03-build-and-images.md), IMG-032 to IMG-034), the registry shall listen on a loopback address of the operator machine only, and the forwarding shall listen on `127.0.0.1` of the server only and exist only for the duration of the pull ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-016). The registry serves no image data through a forwarding before the listener on the server has been verified to be bound to a loopback address; otherwise the forwarding is cancelled and the deployment is refused, as IMG-034 states. While it exists, every local user and every process of the server can connect to the forwarded port; the registry answers only a request that carries the credential of the invocation ([03-build-and-images.md](03-build-and-images.md), IMG-033), and nothing can be pushed or changed through it, because the registry accepts no push by then and the server pulls by digest. `starshift` shall create no other forwarding, in any command.
Why: a listener on a loopback address has no access control.

## 6. Ownership of objects on a server

### SEC-022 Reserved labels
**Tier:** Core
Labels in the `dev.starshift.` namespace are reserved for `starshift` ([00-overview.md](00-overview.md), section 4.4), and a configuration that sets one, on any object, is invalid (exit class 3). When `starshift` creates a container, network or volume, it shall set every reserved label that applies to that kind of object (section 4.4) explicitly, so that a label of the same name that the image carries is replaced, and shall set no reserved label that does not apply, not with an empty value either. An image that carries a label in the reserved namespace that does not apply to the container that is to be created from it, for example `dev.starshift.run` for the container of a service or `dev.starshift.project` for the ingress container, shall be refused with exit class 4 before a container is created from it; the message names the image and the labels. An image that carries only reserved labels that apply shall cause a warning that names the image and the labels.
Why: a container inherits the labels of its image; a value can be replaced, but a label cannot be removed, and the absence of a label carries meaning.

### SEC-023 Ownership rules
**Tier:** Core
Three ownership rules exist, one for each class of object: objects of a project, shared ingress objects, and images. Before `starshift` stops, changes or deletes an object, it shall hold the lock that the rule of its class names and establish every check of that rule, and it shall change no object under a rule that is not its own. The second table holds for all three classes.
Why: any account with Docker access can set any label, so a label selects an object and the other checks limit what may happen to it.

| | Objects of a project | Shared ingress objects | Images |
|---|---|---|---|
| Objects | The containers, networks and volumes of one project and environment, its ingress network included | The ingress container, its helper container, the edge network and the two volumes of the ingress | Images in the image store of a server |
| Lock | The lock ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-008). A `run` removes the task container that it created itself without the lock, after a check of its label `dev.starshift.run` | The server-wide lock (STA-013); an operation that attaches the ingress container to the ingress network of its project, or detaches it, holds the lock as well | The lock of the project and environment whose release records name the image |
| Intent | The project and environment that the validated configuration of the invocation names | An ingress command, `volume remove --ingress`, or a project operation that creates a missing ingress, changes the ingress configuration, attaches or detaches the ingress container, or replaces it after a change with unknown outcome ([06-ingress.md](06-ingress.md), ING-012, ING-018, ING-047) | Retention, `prune` or `remove` deletes a release record that names the digest |
| Identification | The complete reserved labels, with the values of that project and environment; never a parsed name | The label `dev.starshift.component`, no label of a project or environment, and the fixed name ([00-overview.md](00-overview.md), section 4.1) | The digest. The name and the labels of an image prove nothing |
| Use | A network is removed only while no endpoint of another project, or of a container that `starshift` did not create, is attached. A container that is the target of a route is removed only by the operation that replaces or removes it | The ingress container is removed for good only by `ingress remove`. Within a replacement by `ingress setup`, by `ingress upgrade` or after a change with unknown outcome ([06-ingress.md](06-ingress.md), ING-018, ING-041 to ING-043) it is removed only to be created again by the same operation, under the same lock and checks; a new container that fails its check is removed by the operation that created it (ING-012, ING-043). The edge network is removed only with `ingress remove`, and a volume of the ingress only by `volume remove --ingress`, while no ingress container exists and no other container uses it ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-043) | Deleted only when no kept release record on the server names the digest, by digest reference and without force, so that an image that a container of any project uses stays ([03-build-and-images.md](03-build-and-images.md), IMG-043, IMG-044) |

| Subject | Rule for every class |
|---|---|
| Addressing | A container or network is changed or removed by the identifier that Docker reported in the same run, a volume by its name, its only identifier; never through a label filter |
| Prune operations of Docker | Never called ([14-operations.md](14-operations.md), OPR-039) |
| Volumes | A volume that `starshift` manages is deleted only by `volume remove`; an external volume and the source of a bind mount are never deleted ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-039, DAT-041). An anonymous volume belongs to its container and is removed with it |
| Labelled containers | A container with the complete reserved labels of a project and environment counts as a container of the service that its label names, whoever created it. One that is not the current container of a service with a record is a leftover and is removed; one whose service has no record is reported and kept ([14-operations.md](14-operations.md), OPR-031, OPR-037) |
| An object that fails a check | Reported with the check that failed and left untouched. A command that cannot be completed without it stops with exit class 4 before it changes anything; `remove` and `prune` continue with the remaining objects and report each object they left (OPR-031) |

### SEC-024 No adoption of existing objects
**Tier:** Core
`starshift` shall never take over an object that it did not create. A container, network or volume that has a name `starshift` is about to use and does not carry the matching reserved labels (for a shared ingress object, the label of the ingress) is the finding `name.collision`, which [14-operations.md](14-operations.md) (OPR-023) defines with its severity, its exit class and what it names; the object is not changed, relabelled, renamed or removed. Existing volumes, networks, registries and external services are used only through an explicit reference in the configuration and are never labelled, changed or deleted by `starshift` ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-023; [11-networking.md](11-networking.md), NET-024).
Why: names stay readable, so two valid pairs of project and environment can produce the same name ([01-configuration.md](01-configuration.md), CFG-014).

## 7. Files

### SEC-025 Files on a server
**Tier:** Core
`starshift` shall create no file on a server outside the state directory and Docker, except through the script that `server setup` prints ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-047), and shall write nothing to `/tmp`, `/var/tmp` or the home directory of the account. The files of the state directory are data ([design.md](../design/design.md), section 3.1): none has an execute permission bit, none is ever executed, and a fixed script is sent with each use and never stored on the server (HST-036). The one temporary directory that the script of `server setup` uses outside the state directory is removed when the script ends (HST-047). Sensitive material rests on a server only where [12-secrets.md](12-secrets.md) (SCT-022, SCT-023) and [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-011) state; the access rights of the state directory are stated in [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md) (STA-003).

### SEC-026 Files on the operator machine
**Tier:** Core
`starshift` shall create its folders and files on the operator machine with the modes of the table and shall refuse to use an existing folder of its own that grants access to the group or to others (exit class 4, naming the folder and the expected mode). The only place where it writes a secret value to a file is the temporary Docker configuration directory of an action on a registry with declared credentials, which is a read during the build, the lookup of a tag, a push or the verification of a signature ([12-secrets.md](12-secrets.md), SCT-022, SCT-030; [03-build-and-images.md](03-build-and-images.md), IMG-030), and the temporary Docker configuration directory of the push to the local registry, which holds the credential of the invocation for the address of the local registry alone ([03-build-and-images.md](03-build-and-images.md), IMG-033). Both lie in the private directory of the invocation with the modes of the table. The directory of an action on a registry holds, besides the file with the credentials, a symbolic link to each of the folders `contexts`, `cli-plugins` and `buildx` that the Docker configuration directory of the user holds, so that the programs reach the Docker Engine of the selected context, the Buildx plugin and the builders of the user; nothing is written through these links by `starshift`. The local registry receives the credential as a bcrypt hash in the file of its access controller, which lies only inside its container, in the storage of the Docker Engine of the operator machine, with the mode `0600`, and is removed with the container; it reaches the container on the standard input of the `docker` program, and no file of the operator machine holds it. The private directory of an invocation is removed when the invocation ends, also after an error and after a signal that can be caught; one that a killed invocation left is removed by the next invocation of the same user that is not a static command, once the invocation that created it no longer exists; a directory that names a local registry which the killed invocation left is removed together with that registry by the next invocation that uses the local registry ([03-build-and-images.md](03-build-and-images.md), IMG-037). An invocation that ends at once removes its private directory without a wait, except for the marker of its local registry, which it keeps so that the directory names the registry as that of a killed invocation does; the temporary Docker configuration directory is removed with the rest. Whether the invocation no longer exists is known from a lock that an invocation holds on its directory for as long as it lives, and never from a process number or from the age of the directory. `starshift` shall not change the SSH configuration, the known hosts files or the Docker configuration of the user, except where a command exists for that purpose, such as `server trust` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-029).

| Folder ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-016) | Content | Mode |
|---|---|---|
| `$XDG_STATE_HOME/starshift/` | Operation logs with secret values redacted ([15-cli-and-output.md](15-cli-and-output.md), CLI-034) | Folders `0700`, files `0600` |
| A private directory for each invocation, with an unpredictable name, under `$XDG_RUNTIME_DIR/starshift/` or, where that variable names no usable directory, as on macOS by default, under the directory that `TMPDIR` names, otherwise under `/tmp` | Control sockets and the generated configuration of the SSH connections (HST-011); the socket of the private agent (HST-021); the symbolic link and the socket of the passphrase helper (HST-054), of which neither holds a value; temporary files, each created exclusively | Folder `0700`, files and sockets `0600` |
| `$XDG_CACHE_HOME/starshift/` | Data that can be recreated; no secret value | Folders `0700`, files `0600` |

## 8. Security process of the project

### SEC-027 Tested security properties
**Tier:** Core
Each property of the table shall be covered by automated tests that run for every change to `starshift`, on Linux on amd64 and on arm64; a test that needs real components runs with the integration tests of every change and, in its complete form, in the suites of DST-019 before every release. The tests of the properties that concern the operator machine alone shall also run on macOS before every release. A release shall not be published while one of these tests fails. Where a property rests on a requirement of the tier Release 1, as the named exceptions of [08-services.md](08-services.md) (SVC-042), aliases and nested invocations ([13-hooks.md](13-hooks.md), HKS-021, HKS-025) do, its test covers that part from the release that implements the requirement, and before it the part that the Core requirements state.

| Property | Test |
|---|---|
| Static commands execute nothing (SEC-010) | Hostile configurations and templates under a trace of processes, files and sockets, which runs on Linux; a structural check, valid for every platform because it examines the source, that the code of static commands cannot reach the code that starts programs or opens connections |
| No privilege elevation, no daemon configuration (SEC-008) | Recording of elevation programs and a checksum of the daemon configuration across the container suite and the host suite (DST-019) |
| No value in a shell command line (SEC-015 to SEC-017) | Values with shell syntax in every string key and sent to the fixed scripts; recording of the remote commands of the SSH sessions; comparison of the fixed scripts with those of the release; fuzzing (SEC-032). Validated names in the arguments of utilities are permitted |
| Path validation (SEC-018; [01-configuration.md](01-configuration.md), CFG-038) | Relative, non-normalised and linked paths; each protected path, a path inside each and a path that contains one; a destination in a container that an image redirects through a symbolic link into a mount |
| Safety settings ([08-services.md](08-services.md), SVC-038, SVC-042) | The generated container definition of each kind of service against stored expected definitions; refusal of each blocked setting without its named exception |
| Refused engine configurations ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-033) | Recorded responses of Docker Engine for each |
| The administration endpoint of the ingress ([06-ingress.md](06-ingress.md), ING-009) | Connection attempts from application containers and from outside the server; requests for the paths of the switch module on the HTTP and HTTPS ports |
| Reserved labels and ownership (SEC-022 to SEC-024) | An image with forged labels; an ingress object with a label of a project; an image that no release record names; name collisions, among them two pairs of project and environment with the same name |
| File modes and absence of secrets in files (SEC-025, SEC-026) | Listing of modes; search for marker secret values and their digests in all files, process arguments, records, logs, diagnostic snapshots and names of delivered files; a secret command that prints a marker value on standard error and fails; a check of the source, valid for every platform, that a secret value is held only in its own type and that no code outside the package of that type reaches its bytes for a log, a message or a formatted text |
| Pinned digests (SEC-019) | Inspection of the containers of managed components; a moved tag does not change what runs |
| Network connections (SEC-020, SEC-021) | Recording of outgoing connections per process; the listeners of the local registry and of its forwarding |
| Trust cannot come from the repository (SEC-011) | Aliases with a confirming option are refused; a changing command that a hook started is refused |
| Host identity and the enforced SSH options ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-012, HST-013, HST-022 to HST-026) | A server with an unknown, a changed and a revoked host key; an SSH configuration of the operator that weakens each enforced option; the effective options that the client prints; the environment that the client receives |
| The engine of the server and its identity (HST-032, HST-034, HST-035) | Recorded responses and a test server: an engine that is not that of the server, a recorded identity that differs, two servers with one identity |
| What a started program is and receives (SEC-011, SEC-014; [13-hooks.md](13-hooks.md), HKS-006; [12-secrets.md](12-secrets.md), SCT-005) | A program of the same name in the current directory and in a relative entry of `PATH`; the environment of a hook entry and of a secret command; a file that was open when `starshift` was started is open in no program that it starts |
| Images by digest, registry transport and signatures ([03-build-and-images.md](03-build-and-images.md), IMG-004, IMG-008, IMG-041) | A tag that was moved; a registry without TLS that is not declared as such; an image without a valid signature where one is required |
| Separation of projects on a server ([11-networking.md](11-networking.md), NET-008, NET-016; [06-ingress.md](06-ingress.md), ING-005, ING-025, ING-026) | Connection attempts between the networks of two projects; a published port and a host name that another project holds |
| The locks ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-008, STA-013) | Two invocations at the same moment; a holder that loses its lock makes no further change |
| The setup script and restricted keys (HST-047, SEC-007) | The package rules against a server that would upgrade or remove a package; a key with each restricting option |
| Release integrity and dependencies ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-003 to DST-009; SEC-030, SEC-031) | Verification of the published files against their signatures and provenance; the list of accepted modules |

### SEC-028 Security policy and private disclosure
**Tier:** Core
The project repository shall contain a security policy in a file named `SECURITY.md`, which states what the table lists.

| Content of the policy |
|---|
| A private channel for reporting vulnerabilities, with private vulnerability reporting enabled on the repository |
| That vulnerabilities are not to be reported in public issues |
| Which versions receive security fixes, and the response targets (SEC-029) |
| How fixes and advisories are published |

### SEC-029 Handling of reports and supported versions
**Tier:** Core
The project shall handle a report as the table states. It handles reports on a best-effort basis and guarantees no response time, fix or release date. It makes no promise that `starshift` is free of vulnerabilities. It runs no bug bounty programme and takes part in none: a report is not rewarded, and the security policy of the repository says so.

| Subject | Handling |
|---|---|
| Acknowledgement and assessment of a report | As soon as the maintainers can, on a best-effort basis |
| Disclosure | Coordinated with the reporter; once a fixed release is available, or at another date that the reporter and the project agree on |
| Versions that receive security fixes | The latest minor release; a fix is published as a patch release |
| Advisory | One for each fixed vulnerability, naming the affected versions, the fixed version, the severity and what users need to do |
| Vulnerability in a managed component that affects deployments | For the ingress, the project publishes an image with the corrected version ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-044); no release of `starshift` is needed, and the advisory names the precise tag of the image and `starshift ingress upgrade`. For the local registry, a release of `starshift` with a new pin follows, and the advisory names it |

### SEC-030 Dependency policy
**Tier:** Core
`starshift` shall have at most 8 direct runtime dependencies, and a dependency shall be added only if every condition of the table holds. The build shall fail when the binary would contain a module that is not on the recorded list of accepted modules. Dependencies used only for tests and tooling are not part of the binary and do not count towards the limit. The switch module of the ingress ([06-ingress.md](06-ingress.md), ING-049) is a Go module of its own and no part of the binary of `starshift`: it does not count towards the limit. It shall add no Go module to the program of the ingress but itself, and the build of the ingress image shall fail when the modules of the built program differ from those of the Caddy version in anything else ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-043).

| Condition for a dependency |
|---|
| The alternative is a substantial amount of own code that would need its own tests |
| It is maintained by an organisation or by at least two active maintainers and has had a release within the last 12 months |
| Its licence is Apache-2.0, MIT, BSD or ISC |
| It does not prevent a statically linked build of the binaries ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-001) |
| The dependencies it brings with it have been examined |
| The reason for it and a plan for replacing it are recorded in the repository |

### SEC-031 Vulnerability and integrity checks
**Tier:** Core
The project shall run the checks of the table. A reachable vulnerability found in the latest release is handled under SEC-029.

| Check | When |
|---|---|
| Verification of all dependencies of `starshift` and of the switch module against their recorded checksums and against the public checksum database of the language ecosystem | For every change |
| A vulnerability check that reports known vulnerabilities in code that `starshift` or the program of the ingress image can reach | For every change, and daily against the latest release and against the image that the tag of each supported line names |
| The security tests of SEC-027 | For every change |
| Third-party steps of the build and release pipelines are referenced by an immutable identifier, not by a tag that can move | Always |
| Jobs of the pipelines run with the minimum permissions they need; only the release job and the publishing job of the image pipeline (DST-044) can sign and publish | Always |
| Updates of dependencies are proposed as grouped changes | At least weekly |

### SEC-032 Fuzzing
**Tier:** Core
The project shall maintain fuzz tests for the code that parses input from outside or produces input for another interpreter, with at least the targets of the table. Before each release the configuration loader shall be fuzzed for at least 1 hour of processor time without a failure, within the limits on size and time that [01-configuration.md](01-configuration.md) (CFG-006, CFG-021) sets for loading and rendering. Every input that once caused a failure shall be kept as a regression test, which runs on every platform of DST-001; the fuzzing itself runs on Linux.

| Target | Property checked |
|---|---|
| Configuration loader, template rendering included | No crash and no hang; every input ends as a valid configuration or as a list of validation errors; nothing is executed |
| Parser of image references | No crash; accepted references are reproduced exactly |
| Transfer of values to the fixed scripts (SEC-015) | A value sent through Bash arrives unchanged, for arbitrary bytes other than NUL |
| Generation of the ingress configuration | Arbitrary valid route settings produce a configuration in which no value leaves its field |
| Normalisation of paths (SEC-018; [01-configuration.md](01-configuration.md), CFG-038) | No accepted path leaves the project root, and no accepted source of a bind mount is a protected path, lies inside one or contains one |

### SEC-033 Threat model and independent assessment
**Tier:** Release 1
The threat model of SEC-001 to SEC-003 shall be published with the first release. Before a release is described as ready for production use, an independent party shall have assessed the architecture and the security of `starshift`, and findings of high severity shall be fixed or documented as limits before that description is used. The project follows the practices of recognised frameworks for secure software development and for the integrity of build pipelines as guidance and claims no certification.
