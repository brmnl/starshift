# 02. Servers and SSH

This document defines the inventory under `servers`, the selection of servers with `--servers`, the SSH connection, authentication, host keys and trust, the access to Docker Engine on a server, and the commands `server check`, `server setup`, `server trust`, `server exec` and `server shell`. The lock and the state directory are in [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), secret sources in [12-secrets.md](12-secrets.md), privileges and trust boundaries in [16-security.md](16-security.md), supported platforms in [17-distribution-and-compatibility.md](17-distribution-and-compatibility.md).

| Term | Meaning |
|---|---|
| Inventory | The servers declared under `servers` for the selected environment. |
| Jump server | An SSH server through which the connection to a server is relayed. It is not part of the inventory, and nothing is deployed to it. |
| Hop | One SSH server on the way to a server: each jump server, then the server itself. |
| Route | The jump servers before a hop, in the order they are traversed; empty for a hop that is reached directly. |
| Lookup name | The name under which OpenSSH looks up a host key: the host, or `[host]:port` when the port is not 22. |
| Runtime directory | A private directory on the operator machine that `starshift` creates for one invocation and removes when it ends. |

## 1. Inventory

### HST-001 The `servers` key
**Tier:** Core
The top-level key `servers` shall be a map from server name to server entry: a map with the keys of HST-002, or a string, the short form of an entry that holds only `host`. The inventory shall hold at least one server after the overrides of the environment ([01-configuration.md](01-configuration.md), CFG-026); another type or an empty inventory is invalid (exit class 3). `starshift` shall discover no server, query no external inventory and give no server a special role. The order of the entries is the order of servers in output and in sequential processing; the order of a rollout is in [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-027).

```yaml
servers:
  web1:
    host: 203.0.113.10
    user: deploy
    groups: [web]
  db1:
    host: "2001:db8::20"
    user: deploy
    port: 2222
    jump: deploy@bastion.example.com
  tools: 198.51.100.7
```

### HST-002 Keys of a server entry
**Tier:** Core
A server entry shall accept exactly the keys below. Another key, a value of another YAML type or a value outside the allowed values makes the configuration invalid (exit class 3); the message names the server, the key and the rule and never repeats the value. An IPv6 address should be written in quotes.

| Key | Type | Default | Allowed values | Effect |
|---|---|---|---|---|
| `host` | string | none; required | A DNS host name, an IPv4 address or an IPv6 address without brackets: 1 to 253 characters from letters, digits, `.`, `-`, `_` and `:`, the first not `-`. With the operator profile (HST-010) also a `Host` alias of the SSH configuration of the operator | Address of the server |
| `user` | string | none | 1 to 32 characters from letters, digits, `_`, `.` and `-`, the first a letter, a digit or `_` | Account used to log in (HST-005) |
| `port` | integer | none: 22, or with the operator profile the port that the SSH configuration of the operator sets | 1 to 65535 | SSH port |
| `jump` | string, or list of strings | none | 1 to 4 jump servers (HST-015) | Route to the server |
| `groups` | list of strings | empty | Group names (HST-003), none twice | Membership of groups |
| `identity` | map | none | HST-020 | The identity used to authenticate |
| `platform` | string | The order of [03-build-and-images.md](03-build-and-images.md) (IMG-018) | `linux/amd64`, `linux/arm64` | Platform of the server, used as IMG-018 states. No connection setting |
| `allow_unmanaged_firewall` | boolean | `false` | `true`, `false` | `true` accepts a server whose Docker Engine manages no firewall rules ([11-networking.md](11-networking.md), NET-032). No connection setting |

### HST-003 Names of servers and groups
**Tier:** Core
A server name and a group name shall each be 1 to 63 characters long, consist of lower-case letters, digits and hyphens, and begin and end with a letter or a digit. The name `all` is reserved, and no name shall be used for both a server and a group. A group exists when a server lists it under `groups`, and groups are shown in the order in which the inventory first names them; groups select servers (HST-006) and place services ([08-services.md](08-services.md), SVC-009). A reference to a server or group that the inventory of the selected environment does not contain makes the configuration invalid (exit class 3).

### HST-004 Duplicate entries
**Tier:** Core
Validation shall reject an inventory in which two entries have equal `host`, equal `port` and equal routes (exit class 3, naming both servers). Host names are compared without regard to case, IP addresses by value, an absent `port` as 22, and routes hop by hop by host and port. Entries with the same host and port and different routes are accepted, and so are entries with the same host and different ports: they are different servers behind one address, as where one public address forwards a port to each, and each is reached with the values of its own entry (HST-011). Validation contacts nothing and resolves no name: two entries that reach one engine are detected on connecting (HST-035).
Why: the same private address can exist in two networks that are reached through different jump servers.

### HST-005 The account and its privileges
**Tier:** Core
`starshift` shall work on a server as the account of `user` and shall supply no account by itself. Before it connects, it resolves the effective account of every hop from the generated configuration (`ssh -G`), without a connection; `server check` and the list of servers of a changing command show it (HST-008). The effective account is checked for every hop on which the client authenticates: the server itself and each of its jump servers. Reading the host keys of a hop with `server trust` logs in to no account of that hop, so its account is not checked for it. The account needs permission to use the Docker socket, which is equivalent to `root` on the server ([16-security.md](16-security.md), SEC-005, SEC-006). `starshift` shall create no account, and no command other than `server setup --apply` uses `sudo`.

| Situation | Behaviour |
|---|---|
| `user` absent, operator profile | OpenSSH determines the account: from the SSH configuration of the operator, otherwise the local account name |
| `user` absent, isolated profile | `config validate` warns. A command that needs to contact the server stops before it connects, with exit class 3 and `config.invalid`, and names the server |
| The effective account of a hop is `root`, and the configuration does not name `root` as the `user` of that server or jump server | Refused before a connection to the hop is attempted: exit class 4, `ssh.implicit_root`, naming the server, the hop, where the account came from and the key `user` |
| `user: root` | Used; `server check` warns (`ssh.root_account`) |
| A command that contacts no server, such as the offline plan ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-042) | No `ssh` process is started; the account of the configuration is shown, or the statement that the SSH configuration will determine it |
| The account does not exist on the server | Login fails with `ssh.authentication` |
| The account is not in the group of the Docker socket | Membership is granted only by the step that `server setup --grant-docker-access` adds (HST-047), and never for `root` |

## 2. Selecting servers

### HST-006 The `--servers` option
**Tier:** Core
Every command that contacts servers shall accept `--servers <selection>`, which limits it to the selected servers of the inventory. A selection is a list of terms separated by commas; the option may be given several times, and the selections are joined. The result is every server that a term other than an exclusion selects, without the servers of any exclusion, always in inventory order. A command that acts on services acts on the servers that are both selected and used by those services; `run` is the exception, for which a selected server without the base service is an error ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-006).

| Term | Selects |
|---|---|
| `<name>` | The server with that name, or all servers of the group with that name |
| `all` | Every server of the inventory |
| `<pattern>` | Every server whose name matches; `*` stands for any sequence of characters, `?` for one character. Patterns match server names, never group names |
| `<a>+<b>` | The servers selected by `<a>` and also by `<b>`; any number of operands |
| `-<term>` | An exclusion: the servers of the term are removed from the result |

| Command | Servers without `--servers` |
|---|---|
| A command that acts on services | The servers on which those services are placed |
| `server check`, `server setup`, `server trust` | The whole inventory |
| `server exec`, `server shell` | HST-008 |
| `run`, `exec` | One server ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-006) |

### HST-007 Selection errors
**Tier:** Core
A selection that cannot be resolved without doubt shall be refused before any server is contacted, as a usage error (exit class 2) with the code of the table. The rules apply to exclusions as well, with one difference: an exclusion that names existing servers and removes none of the selected ones is accepted. A term is malformed when it holds a character that neither a name nor a pattern can hold, or a `-` that is not its first character and not part of a name; the message for an empty or malformed term gives the number of the term and the position of the fault, and repeats the term only when every character of it is one that a term can hold.
Why: a misspelt exclusion would otherwise widen the scope of a command without notice.

| Case | The message contains | Code |
|---|---|---|
| An operand names neither a server nor a group of the inventory | The operand, and the server and group names that exist | `usage.unknown_target` |
| A pattern matches no server | The pattern | `usage.unknown_target` |
| The selection holds only exclusions | That one term must select servers, and the form `all,-<term>` | `usage.empty_selection` |
| The result is empty after the exclusions, or operands joined with `+` leave no server | The term that produced no server | `usage.empty_selection` |
| A term is empty or malformed, such as `web,,db1` or `web+` | The position of the fault | `usage.invalid_value` |
| A command that acts on services is limited to servers on which none of them is placed | The selected servers and the servers that the services use | `usage.empty_selection` |

### HST-008 Commands for one server, and the shown scope
**Tier:** Core
`server shell`, and `server exec` with `--interactive` or `--tty`, shall act on exactly one server: `--servers` may be omitted when the inventory holds one server, and a selection of several is refused (exit class 2, `usage.invalid_value`, listing them). `server exec` without these options may act on several servers, but with more than one server in the inventory only with `--servers` (otherwise exit class 2, `usage.invalid_value`, naming `--servers all`). Every command that changes a server shall print the servers it will act on, each with its effective account, before the first change, in the form `web1 (deploy@203.0.113.10)`, or `tools (198.51.100.7, account from the SSH configuration)` for a server whose account is not resolved; a confirmation names them ([15-cli-and-output.md](15-cli-and-output.md), CLI-014), and the JSON result lists them (CLI-023).

## 3. The SSH connection

### HST-009 The OpenSSH client
**Tier:** Core
`starshift` shall reach servers only through the OpenSSH client `ssh` on the `PATH` of the operator machine, version 8.9 or later, and shall contain no SSH implementation. A command that will contact servers reads the client version after validation and before other work; a missing client (`ssh.client_missing`) or one that is not OpenSSH or is older (`ssh.client_unsupported`) ends it with exit class 4, stating the version found and the version needed. A client that cannot be started, or that does not state its version within `10s`, counts as unsupported, and the message says which of the two happened. Static commands never start `ssh`. The client versions that are tested on each platform of the operator machine are stated in [17-distribution-and-compatibility.md](17-distribution-and-compatibility.md) (DST-021, DST-022); on macOS the client that the operating system ships is sufficient, and no other client needs to be installed.

### HST-010 SSH profiles
**Tier:** Core
`starshift` shall support the two profiles of the table. The profile is selected with `--ssh-profile <operator|isolated>`, accepted by every command that contacts servers, or with the variable `STARSHIFT_SSH_PROFILE`; the option takes precedence, the default is `operator`, and another value is a usage error (exit class 2). Neither the variable `CI` nor the project configuration selects the profile. `server check` and the debug log show the profile in use.

| | Operator profile | Isolated profile |
|---|---|---|
| SSH configuration of the operator and of the system | Read, after the enforced options and the values of the project (HST-011) | Not read |
| Host key trust | Every source of HST-023 | The project file and `STARSHIFT_KNOWN_HOSTS` only |
| Identities | `identity` when set; otherwise what OpenSSH of the operator offers: the agent of `SSH_AUTH_SOCK`, the default key files and the keys of the SSH configuration of the operator | `identity` when set; otherwise the agent of `SSH_AUTH_SOCK`. Default key files are not used |
| `user` | Optional | Required for every server and jump server in use |
| `port` when absent | From the SSH configuration of the operator, otherwise 22 | 22 |

### HST-011 Generated configuration and runtime directory
**Tier:** Core
For each invocation that contacts servers, `starshift` shall write one SSH configuration file for each of these servers into the runtime directory and pass the file of a server with `-F` to every `ssh` process for that server, so that OpenSSH reads no other file by itself. Each part of the table takes precedence over the parts after it, because OpenSSH uses the first value it obtains; identity and certificate files accumulate instead (HST-020). On every `ssh` command line `--` precedes the destination. The runtime directory (mode 0700, file mode 0600) lies under `$XDG_RUNTIME_DIR` when that names a usable directory, otherwise under the directory that `TMPDIR` names when it is an absolute path, otherwise under `/tmp`; it is removed when the invocation ends, also after a failure or a signal, and never holds private key material. `$XDG_RUNTIME_DIR` is usable when it is an absolute path of a directory that the account which runs `starshift` owns and that no other account can enter; what happens to a runtime directory that a killed invocation left behind is in [16-security.md](16-security.md) (SEC-026).
Why: OpenSSH passes the `-F` file, and no `-o` option, to the processes it starts for jump servers. A section of an OpenSSH configuration is selected by the host name alone, so one file for all servers could not keep two servers at one address apart.

For a server behind jump servers the following holds in addition:

| Subject | Rule |
|---|---|
| Path of the file | The client is started in the runtime directory under the plain name `ssh`, and `-F` names the file as `./ssh_config.<server>`: OpenSSH writes both into the command line of the shell that starts the process of a jump server, and the path of the program or of the runtime directory can hold characters with a meaning for a shell. Every other value in that command line is a host, which its grammar limits (HST-002), a port or a name that `starshift` formed |
| Trust sources | The section of each hop names the trust sources of HST-023 for that hop, because a process of a jump server receives no option of a command line. With the isolated profile, the file names no trust source until they are known, so that a client which reads it earlier accepts no host key |
| One host at two places of one route | With the isolated profile, a jump server whose host occurs again behind it stands in the file under a generated name, `jump+<position>`, with its address as `HostName`. With the operator profile such a route is refused before anything is contacted: exit class 3, `config.invalid`, naming the two hops. The sections of the SSH configuration of the operator are selected by the host name, so they cannot tell the two hops apart, and a generated name would leave a hop without the settings that the operator wrote for its host |

| Part | Content |
|---|---|
| 1 | A `Host *` section with the enforced options of HST-012 |
| 2 | One section for the server of the file and one for each jump server on its route, with the values of the project configuration: `User`, `Port`, `ProxyJump`, the identity settings of HST-020 and, behind jump servers, `HostKeyAlias` (HST-024) |
| 3 | With the operator profile only: the line `Match all`, an `Include` of `~/.ssh/config` when that file exists in the home directory of the account, which OpenSSH takes from the account database and not from `HOME`, and always an `Include` of the system-wide client configuration `/etc/ssh/ssh_config`, so that both apply to every server and jump server. An SSH configuration of the operator that exists and cannot be read ends the command before it connects, with `ssh.unclassified` |

### HST-012 Enforced options
**Tier:** Core
The generated file shall set the options below for every hop, and no key, option or variable of `starshift` weakens them. The options marked in the last column are passed in addition with `-o` on every `ssh` command line that opens a connection or a session. With the operator profile, the directives of the SSH configuration of the operator that run a program on the operator machine while connecting (`Match exec`, `ProxyCommand`, `KnownHostsCommand`) stay in effect: they come from a file outside the project and are trusted as the operator's own.

| Option | Value | Effect | `-o` |
|---|---|---|---|
| `StrictHostKeyChecking` | `yes` | An unknown or changed host key ends the connection; OpenSSH never asks and never records a key | yes |
| `UpdateHostKeys` | `no` | Keys that a server announces are not recorded | yes |
| `CheckHostIP` | `no` | The address of a server is not recorded beside its name | yes |
| `VerifyHostKeyDNS` | `no` | DNS records are no source of trust | |
| `PreferredAuthentications` | `publickey` | No other method is attempted (HST-019) | yes |
| `PubkeyAuthentication` | `yes` | Cannot be switched off | yes |
| `PasswordAuthentication`, `KbdInteractiveAuthentication`, `GSSAPIAuthentication`, `HostbasedAuthentication` | `no` | These methods are off | |
| `GSSAPIDelegateCredentials` | `no` | No credentials are delegated to a hop | |
| `BatchMode` | `yes` when no terminal is attached or interaction is disabled; otherwise unset | OpenSSH asks no question when nobody can answer | yes |
| `ForwardAgent`, `ForwardX11`, `Tunnel` | `no` | No forwarding of the agent or of X11, no tunnel device | |
| `ClearAllForwardings` | `yes` | Port forwardings of configuration files and command lines are not established (HST-016) | yes |
| `PermitLocalCommand` | `no` | No `LocalCommand` runs on the operator machine | yes |
| `RemoteCommand` | `none` | The command run on the server is the one `starshift` gives | |
| `RequestTTY` | `no` | No terminal, except for `server shell` and `server exec --tty` | |
| `EscapeChar` | `none` | The byte stream is passed unchanged | |
| `ServerAliveInterval`, `ServerAliveCountMax` | `15`, `3` | Keep-alives (HST-038) | |
| `ConnectTimeout` | `15`, or the value of `--connect-timeout`. For a hop behind jump servers, this value for the hop and for each hop before it, and the limit of the authentication (HST-038) for each hop before it | Limit for the connection to each hop. The clients of all hops start together, and each counts from its start, so the limit of a later hop contains the time of the hops before it. `starshift` keeps the limit of each hop itself (HST-038) | |
| `ConnectionAttempts` | `1` | Retries follow HST-040 | |
| `ControlMaster`, `ControlPath`, `ControlPersist` | `no`, `none`, `no` in the generated file. Only the command line of the shared connection names its socket and switches sharing on (HST-017) | Connection sharing uses only sockets in the runtime directory, and a process that the client starts for a jump server shares no connection | |
| `NoHostAuthenticationForLocalhost` | `no` | The host key of a server on the operator machine or on a loopback address is verified like any other | yes |

A session is carried by the shared connection of its server (HST-017). The OpenSSH client that starts a session would open a connection of its own when it cannot use the shared one, and no option of the client prevents that. The command line of a session therefore carries the options below in addition, so that such a connection ends before authentication and a command runs through the verified connection or not at all.

| Option on the command line of a session | Value | Effect |
|---|---|---|
| `UserKnownHostsFile`, `GlobalKnownHostsFile`, `KnownHostsCommand` | `none` | A connection of its own finds no trusted host key and ends at the host key check |
| `ConnectTimeout` | `1` | A connection of its own has one second |
| `ProxyJump`, for a server behind jump servers | `none` | A connection of its own authenticates to no jump server |
| `LogLevel` | `INFO` | The client writes its messages only, into a file of the runtime directory (HST-053) |

### HST-013 Environment of the client
**Tier:** Core
`starshift` shall start every `ssh` process with an environment that holds only `PATH`, `HOME`, `USER`, `LOGNAME`, `SSH_AUTH_SOCK` where an agent is used, and `TERM` where a terminal is allocated. Of `PATH` the client receives the entries that are absolute paths, in their order; an empty or relative entry, which would name the current directory, is left out. No other variable of the environment of `starshift` reaches the client, locale variables included, so a `SendEnv` setting of the SSH configuration of the operator can send none of them to a server. The programs that this configuration starts while connecting (HST-012) inherit the same environment.
Why: no option on the command line of the client switches the forwarding of environment variables off.

### HST-014 What the project configuration controls
**Tier:** Core
The project configuration shall supply only these connection settings: address, account, port, jump servers, groups and a reference to an identity. A key for a proxy command, agent forwarding, raw SSH options, the path of an SSH configuration file, a host key policy or the profile is unknown (HST-002). No value shall cause a program to run on the operator machine while connecting: every value that reaches an `ssh` command line or the generated file is validated against HST-002, HST-015 and HST-020 before any `ssh` process starts. A connection that needs a proxy command is configured in the SSH configuration of the operator and used with the operator profile, with its alias as `host`.

### HST-015 Jump servers
**Tier:** Release 1
The key `jump` shall name the jump servers through which a server is reached, in the order they are traversed: one string or a list of 1 to 4 strings of the form `[user@]host[:port]`. Every rule of this document for a connection applies to every hop. `starshift` shall run no command on a jump server and forward no agent to one; the session with the server is encrypted end to end between the operator machine and the server. A jump server needs to permit TCP forwarding for the account, and needs neither Docker nor a state directory; one that refuses to relay is reported as `ssh.forwarding_denied`, with the jump server that refused as the hop. When an attempt to connect fails or is given up, `starshift` ends the processes that the client started for the jump servers. It ends a process only when it is certain that the process descends from the client or writes to the log of this attempt, and leaves every other one. On Linux it reads both from the system. On macOS it learns the processes, their parents and the moments of their starts from `/bin/ps` (SEC-014), which does not tell who writes to the log: a process counts as one of the client when it was seen to descend from the client and its number still belongs to a process with the same start, or when it descends from such a process. An output of `/bin/ps` of an unexpected form is refused as a whole, and no process is ended by it. A process that is left, such as one that the client starts on macOS at the moment of its end, ends by itself, at its own time limit or when the hop closes the connection.

| Part | Rule |
|---|---|
| `user` | As `user` in HST-002. Optional with the operator profile, required with the isolated profile |
| `host` | As `host` in HST-002; an IPv6 address in square brackets |
| `port` | 1 to 65535; when absent as `port` in HST-010 |

### HST-016 Forwarding
**Tier:** Core
Agent forwarding shall be off for every connection, hop and command, `server shell` included, and nothing turns it on; authentication through an SSH agent on the operator machine is unaffected. `starshift` shall establish no X11 forwarding, no tunnel device and no port forwarding, whatever the SSH configuration of the operator contains, with one exception: for delivery through the local registry ([03-build-and-images.md](03-build-and-images.md), IMG-034) it adds one reverse forwarding to the shared connection of a server, from `127.0.0.1:<port>` of the server to `127.0.0.1:<port>` of the operator machine, where `<port>` is `registry.transfer.port`, and cancels it after the pull. The control commands below do this; they read no configuration file, and the connection was opened with all forwardings cleared. The command that cancels can report success also where no forwarding existed, so `starshift` takes its success as no proof that a forwarding was in place. The forwarding carries no image data before its listener address on the server has been verified to be loopback, and is otherwise cancelled at once; IMG-034 states that sequence. Refusals are in IMG-036, the reach of the port and the needs of a restricted key in [16-security.md](16-security.md) (SEC-021, SEC-007).

```
ssh -F none -S <control path> -O forward -R 127.0.0.1:<port>:127.0.0.1:<port> -- <destination>
ssh -F none -S <control path> -O cancel -R 127.0.0.1:<port>:127.0.0.1:<port> -- <destination>
```

### HST-017 One shared connection per server
**Tier:** Core
For each server that an invocation contacts, `starshift` shall open one SSH connection and carry all its sessions over it, so that authentication happens once per server and invocation. The control socket lies in the runtime directory under a name of at most 16 bytes that is not derived from the address of the server, and the client addresses it by that name from the runtime directory, so that the limit of the operating system on the length of a socket path is met wherever the runtime directory lies; `starshift` never uses, creates or removes a control socket elsewhere, including one that the SSH configuration of the operator names. The connection is closed when the invocation ends, is never shared between invocations, and ends by itself at most `60s` after its invocation was killed. A control socket that cannot be created ends the command with exit class 4 and `ssh.control_socket`, which states the path and the reason.

### HST-018 IPv4 and IPv6
**Tier:** Core
A server shall be reachable over IPv4, over IPv6 or over both, also over IPv6 only. `starshift` shall not force an address family: OpenSSH chooses among the resolved addresses. When the operator machine cannot reach the address family of a server, the connection fails with `ssh.unreachable`, which states the address tried and its family, and the server is not reported as checked.

## 4. Authentication

### HST-019 Public key authentication
**Tier:** Core
`starshift` shall authenticate to every hop with public key authentication only, performed by the OpenSSH client: agent keys, key files, OpenSSH user certificates and hardware-backed keys, as far as the client supports them. No key, option or variable carries an SSH password, and `starshift` shall not read, copy, store or log private keys of the operator. Questions of OpenSSH, such as a passphrase, a PIN or the touch of a hardware key, go to the terminal when one is attached; without one, authentication that needs an answer fails at once; `starshift` answers one question only, that for the passphrase of a key with `identity.passphrase_secret` (HST-054). A value under `servers` that contains the first line of a private key in PEM or OpenSSH format is invalid (exit class 3), and the message does not repeat it.

### HST-020 The `identity` key
**Tier:** Core
`identity` shall name the one identity that is offered to the server and to its jump servers; with it, no other identity is offered, with either profile, and the SSH agent of the operator is not consulted. Exactly one of `identity.file` and `identity.secret` shall be set: both, neither, a relative path, an undeclared secret, `identity.certificate_secret` without `identity.secret` or `identity.passphrase_secret` without one of the two makes the configuration invalid (exit class 3). With `identity.file`, OpenSSH reads the key file itself and uses a certificate file of the same name with the suffix `-cert.pub` when one exists; with `identity.secret`, and with `identity.file` together with `identity.passphrase_secret`, the only agent consulted is the private agent of HST-021.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `identity.file` | string | none | Path of a private key file on the operator machine: absolute or beginning with `~/`, valid UTF-8, without control characters and without the characters `${`, which OpenSSH would replace with the value of an environment variable. Spaces, path separators and `%` are taken literally |
| `identity.secret` | string | none | Name of a secret declared under `secrets` whose value is a private key (HST-021) |
| `identity.certificate_secret` | string | none | Name of a declared secret whose value is the OpenSSH user certificate of that key. Only together with `identity.secret` |
| `identity.passphrase_secret` | string | none | Name of a declared secret whose value is the passphrase of the key of `identity.file` or of `identity.secret` (HST-054) |

| Situation | Behaviour |
|---|---|
| Operator profile, and the effective configuration of a hop holds an identity file or a certificate file other than those of `identity` | The connection is refused before it is attempted: exit class 4, `ssh.identity_conflict`, naming the server, the hop and each additional entry, with the two remedies: remove the entry from the SSH configuration of the operator, or use the isolated profile |
| The file of `identity.file` does not exist | A warning during validation, which does not read the file ([01-configuration.md](01-configuration.md), CFG-038). A command that connects to the server stops before connecting, with exit class 3 and the code `config.invalid`, and names the server and the path |
| The path of `identity.file` exists and is no regular file | The connection is refused before it is attempted, with `ssh.identity_unusable` |
| The file exists and cannot be used: unreadable, access rights that OpenSSH refuses as too open, no private key, a passphrase that cannot be asked for, or a passphrase that the value of `identity.passphrase_secret` does not open (HST-054) | The connection fails with `ssh.identity_unusable` |
| Operator profile, and the effective configuration of the hop cannot be read from the client | The connection is refused before it is attempted, with `ssh.unclassified`. With the isolated profile the effective configuration is not read for this check |

The checks of this table guard a connection that authenticates. The reading of host keys by `server trust` offers no identity and makes none of them. For the first row, a file counts as an additional entry by its path after `~` was replaced, so the file of `identity` in another spelling is no conflict; the value `none` is no entry; and every certificate file of the effective configuration counts as additional, because a certificate file of `identity.file` is never named in a configuration.

### HST-021 Identity from a secret
**Tier:** Release 1
With `identity.secret`, `starshift` shall resolve the secret on the operator machine ([12-secrets.md](12-secrets.md), SCT-012) only for a command that connects to that server, and use the key for every session of the invocation. The value shall be a private key in OpenSSH or PEM format, without a passphrase unless `identity.passphrase_secret` supplies it (HST-054); otherwise the connection fails with `ssh.identity_unusable`, and no question is asked. The key is held only in a private SSH agent of the invocation with its socket in the runtime directory: it is added through standard input with a lifetime of `1h` and renewed before that ends, is never written to a file, a process argument or an environment variable, and is never forwarded; the agent ends with the invocation, also after a failure or a signal. A certificate from `identity.certificate_secret` is public data and may be written to the runtime directory. `ssh-agent` and `ssh-add` are needed for this feature and for HST-054 only; a missing one ends the command with exit class 4 and is named.

### HST-054 Passphrase of a key from a secret
**Tier:** Release 1
With `identity.passphrase_secret`, `starshift` shall resolve the secret on the operator machine ([12-secrets.md](12-secrets.md), SCT-012) only for a command that connects to that server, and unlock the key of `identity.file` or of `identity.secret` with its value, without a terminal and without a question to the operator. The key is unlocked by `ssh-add` of OpenSSH into the private agent of HST-021, with the lifetime, the renewal and the end stated there: with `identity.file`, `ssh-add` reads the key file and the certificate file beside it, and `starshift` reads neither (HST-019). The passphrase shall never be written to a file, a process argument or an environment variable, and is a secret value under [12-secrets.md](12-secrets.md) (SCT-027, SCT-028, SCT-030): `ssh-add` puts its question to a helper, which is `starshift` itself, started through a symbolic link in the runtime directory to its own program file, and the helper receives the value from the invocation over a socket in the runtime directory (mode 0600) and writes it to the pipe that `ssh-add` reads. The socket exists only while `ssh-add` runs and answers the first question of a run and no other, so that a wrong passphrase is tried once and never again.
Why: OpenSSH documents two ways to take a passphrase: from a terminal, and from a program that it starts.

```yaml
servers:
  web1:
    identity:
      file: ~/.ssh/deploy_key
      passphrase_secret: DEPLOY_KEY_PASSPHRASE
```

| Aspect | Rule |
|---|---|
| The value | At most 1023 bytes, without a NUL byte, a carriage return or a line feed. Another value is `secret.not_deliverable` ([12-secrets.md](12-secrets.md), SCT-014), reported when the secret is resolved |
| `ssh-add` and the helper | They receive the variables of HST-013, of which `SSH_AUTH_SOCK` names the private agent, and in addition `SSH_ASKPASS`, which holds the path of the link, and `SSH_ASKPASS_REQUIRE=force`. No argument and no variable holds the value, and no file holds it at any time; the link and the socket hold none |
| The helper | It passes the question of `ssh-add` to the invocation whose runtime directory holds the link, prints the answer and ends. It reads no configuration, contacts no server and is no command of `starshift` |
| The passphrase opens the key | The key is used for every session of the invocation, and nothing else is offered (HST-020) |
| The passphrase does not open the key | The connection fails with `ssh.identity_unusable`, which names the server, the key `identity.passphrase_secret` and the secret, and never the value. No question is asked on a terminal, and nothing is retried (HST-040) |
| The key has no passphrase | OpenSSH adds such a key without a question, so the key is used and the value is not |
| The file of `identity.file` does not exist or cannot be used | As HST-020 states |
| No `identity.passphrase_secret` | Nothing of this requirement applies: for `identity.file` OpenSSH asks on a terminal or fails without one (HST-019), and for `identity.secret` the key has no passphrase (HST-021) |

## 5. Host identity

### HST-022 Verification at every hop
**Tier:** Core
`starshift` shall verify the identity of every hop before it sends a credential or data to it: a hop is accepted only when a trust source of HST-023 holds the host key it presents, or when it presents a host certificate signed by a trusted authority (HST-027). No option, key or variable disables this verification or accepts a key while connecting; a key becomes trusted only through `server trust` or through a person who edits a known hosts file. A key that a trust source marks as revoked is never accepted (`ssh.host_key_revoked`).

### HST-023 Trust sources and the project `known_hosts` file
**Tier:** Core
Host keys shall be trusted from the sources of the first table. The project file has the format of OpenSSH known hosts files, holds public data and is meant to be committed, so that every operator and every CI job verifies servers against the same keys; lines with the markers `@cert-authority` and `@revoked` are honoured. Only `server trust` writes it, by the rules of the second table; nothing writes the files of the operator.

| Source | Operator profile | Isolated profile |
|---|---|---|
| The project file `.starshift/known_hosts`, in the folder of the configuration file | Yes | Yes |
| The content of the variable `STARSHIFT_KNOWN_HOSTS` (HST-028) | Yes | Yes |
| The known hosts files that the OpenSSH client of the operator reads for the server: those that the SSH configuration of the operator names with `UserKnownHostsFile` and `GlobalKnownHostsFile`, and without such a setting the files of the user and the two system-wide files `/etc/ssh/ssh_known_hosts` and `/etc/ssh/ssh_known_hosts2` | Yes | No |

The OpenSSH client receives the project file and the content of the variable as global known hosts files, which it reads and never writes. With the operator profile the global files of the operator follow them in the same list, so that a connection accepts exactly the servers that the client of the operator accepts, and beside them those that the project trusts; a list of global files that cannot be told (HST-029) adds no file, and a server whose key only such a file holds is refused as unknown. A key is recorded for a hop by a line without a marker that names the hop: in the project file with one name in clear text, in the other sources also by a pattern or a hashed name, as OpenSSH matches them. A project file that is no regular file, that is reached through a symbolic link which leads out of the project, or that is larger than `8MiB` is refused before a connection is attempted (exit class 4, `trust.file`).

| Writing the project file and `.starshift/engines` (HST-034) | Rule |
|---|---|
| Creation | The folder `.starshift` and the file are created when missing, the folder with mode 0755 and the files with mode 0644, each limited by the umask of the operator: they hold public data and are meant to be committed. A file that exists keeps its mode when it is replaced |
| Lines | One line per key: the lookup name or the route identifier (HST-024) in clear text, the key, and the server name as a comment |
| Other content | Every line and comment that is not replaced is kept |
| Replacement | The file is replaced in one step: an interrupted write leaves the previous content |
| Concurrent writers | Every change is made under an exclusive lock on the file `.starshift/trust.lock`, and the file is read again under that lock. The lock file is created when missing, stays empty, is never deleted or replaced and need not be committed. A writer that does not obtain the lock within `30s` records nothing, and the command ends with exit class 4 |

### HST-024 Host key records per route
**Tier:** Release 1
A hop that is reached directly shall be looked up by its lookup name. A hop behind jump servers shall be looked up, in every trust source, by a route identifier that `starshift` sets as its `HostKeyAlias`; the project file then holds a line `<route identifier> <key type> <key>`. Two servers with the same host and port behind different jump servers (HST-004) therefore have separate records and can be enrolled and used together. For such a hop an entry under its plain address is not consulted, and a host certificate is accepted only when the pattern of the `@cert-authority` line matches the route identifier and the certificate names the route identifier (HST-027). An inventory in which two different routes give the same identifier is invalid (exit class 3, naming both servers). This holds for every hop behind a jump server, jump servers included, and equally where the identifier of a hop equals the lookup name of a hop that is reached directly.

| Step | Construction of the route identifier |
|---|---|
| 1 | Each jump server, in route order, and then the hop is written as `<host>_<port>`: the host in lower case, an IP address in its canonical text form, the port always, 22 when none is set |
| 2 | These parts are joined with `__` |
| 3 | Every character other than a lower-case letter, a digit, `.`, `-` and `_` is replaced by `-` |

For `host: 10.0.2.15`, `port: 2222` and `jump: ops@bastion.example.com`, the line is:

```
bastion.example.com_22__10.0.2.15_2222 ssh-ed25519 AAAAC3... db1
```

### HST-025 Unknown host key
**Tier:** Core
When a hop presents a host key that no trust source knows, and no trusted certificate, `starshift` shall end the connection before authentication and shall not retry. A command that has changed no server then ends with exit class 4. The diagnostic `ssh.host_key_unknown` states the server, the hop, the address and port, the type and SHA-256 fingerprint of the presented key, the trust sources consulted and the command `starshift server trust --servers <name>`. It says that the fingerprint is what the network presented and is to be compared with a value obtained through a trusted channel.

### HST-026 Changed host key
**Tier:** Core
When a hop presents a host key that differs from every key a trust source holds for it, `starshift` shall end the connection before authentication; the failure is not retried, no option continues past it, and a command that has changed no server ends with exit class 4. The diagnostic `ssh.host_key_changed` states the server, the hop, the type and fingerprint of the presented key and of each recorded key with its file and line, the two possible causes (a replaced or reinstalled server, or an intercepted connection), and that the new fingerprint is to be obtained through a trusted channel. Only `server trust --replace` records a changed key, and only in the project file: a stale key in the files of the operator is removed by the operator. The recorded keys of a hop are the keys of every line without a marker that names it, in the project file, in the variable and, with the operator profile, in the known hosts files of the operator and of the system.

| `server trust` for a hop whose recorded keys differ from the offered keys | Behaviour |
|---|---|
| Without `--replace`, whatever the other options | Nothing is recorded for the hop or for the hops and server behind it; exit class 4; the message names `--replace` |
| With `--replace` | The recorded fingerprints with file and line and the offered fingerprints are shown; then the confirmation of HST-029 or the comparison of HST-030 applies. On success the previous key lines of that hop are removed from the project file and the confirmed keys are written; lines with markers and lines of other hops stay. A previous key line is a line without a marker whose one name, in clear text, is the name of the hop: a line that names the hop by a pattern, by a hashed name or beside other names is written by a person and stays, with the key that it holds |
| The recorded keys are those of another active trust source, because the project file does not yet trust the hop | The same two rows; with `--replace` the confirmed keys are written to the project file, and the other source is not changed |

### HST-027 Host certificates
**Tier:** Release 1
A hop that presents an OpenSSH host certificate shall be accepted when a trust source holds a `@cert-authority` line whose pattern matches the hop and whose key signed the certificate, and the certificate is valid for the name of the hop and the current time; for a hop behind jump servers the pattern and the name are those of its route identifier (HST-024). Servers can then be added and their keys replaced without a change of the project file. `@cert-authority` lines are written by a person: `server trust` never writes, changes or removes them. It reads the host keys of a hop and no certificate: for a hop that such a line can cover and of which no trust source holds an offered key, it cannot tell whether the hop is trusted through the authority, records no key and ends for that hop with `trust.certificate_authority` (HST-029). A line with the marker `@cert-authority` or `@revoked` applies in every active trust source, with both profiles.

### HST-028 The variable `STARSHIFT_KNOWN_HOSTS`
**Tier:** Core
A CI job shall be able to verify servers without an interactive step and without weaker verification, through the project file of the repository, the variable `STARSHIFT_KNOWN_HOSTS`, or both. The value of the variable is the content of a known hosts file in OpenSSH format; it is a trust source with both profiles and public data, not a secret. A line that cannot be parsed stops the command before it connects, with exit class 2 and `usage.invalid_environment_variable`; the message gives the number of the line and does not repeat the line. Documentation and messages of `starshift` shall not recommend filling a known hosts file with keys read over the network, for example with `ssh-keyscan`, without a comparison of fingerprints.

### HST-029 `server trust`
**Tier:** Core
`starshift server trust` shall record the host keys of servers in the project file after they were confirmed, and the engine identity (HST-034) of each server whose engine it can reach. For each selected server it processes the hops in route order and reaches a hop only through hops that are already trusted; it obtains the public host keys that a hop offers without authenticating to it and without sending a credential. On the hops before it the client authenticates as for every connection (HST-020). The hops of one depth are processed for all selected servers before the next depth, in inventory order, so that one jump server of several servers is confirmed once. Where a hop is not trusted when its turn ends, the hops behind it are not contacted and are reported as not reached. A question, a message and an error name the hop with its address and port; on a route with jump servers they state its position, and for a hop behind a jump server the route identifier under which its keys are recorded (HST-024). The keys are read from the output of the OpenSSH client, which states each key that a hop presents when it prepares the program of its `KnownHostsCommand` setting; the program that `starshift` names there does not exist, so that nothing is started ([16-security.md](16-security.md), SEC-014), and a key is taken only when its fingerprint equals the one that the client reports for the presented key. A client that does not state the key in this form reads no key: the hop is reported with `ssh.unclassified`, and nothing is recorded. A hop that the project file already trusts needs no confirmation and is reported as trusted, unless a trust source marks a key that it offers as revoked: the revocation wins, in whichever source it stands, and the hop is refused with `ssh.host_key_revoked` (HST-022). `--accept-new` and `--replace` grant trust and count only when typed on the command line ([13-hooks.md](13-hooks.md), HKS-025). The command accepts no `--yes`: its question is not a confirmation of [15-cli-and-output.md](15-cli-and-output.md) (CLI-014), and a host key is accepted only by a typed answer, by a given fingerprint or by `--accept-new`. The limit of `--timeout` (CLI-009) does not end a question that waits for its answer; an answer or a signal ends it.

```
starshift server trust [--servers <selection>] [--fingerprint <fingerprint>]... [--accept-new] [--replace]
```

| Option | Value | Default | Effect |
|---|---|---|---|
| `--servers` | Selection | The whole inventory | The servers to enrol |
| `--fingerprint` | `SHA256:` and 43 characters; repeatable | none | A fingerprint obtained from a trusted source (HST-030). Not with `--accept-new` |
| `--accept-new` | none | off | Records the keys of new hops without comparison (HST-031). Not with `--fingerprint` or `--replace` |
| `--replace` | none | off | Permits recorded host keys and a recorded engine identity to be replaced (HST-026, HST-034) |

| A hop that the project file does not yet trust | Behaviour |
|---|---|
| Another active trust source of the profile holds keys for the hop, and none equals an offered key | A changed key: HST-026 applies, whatever the other options |
| In a terminal, without `--fingerprint` and `--accept-new` | The server name, the address and port and, for each offered key, its type and fingerprint are printed, with the statement that the fingerprints are to be compared with values obtained through a trusted channel. The keys are recorded only on the answer `yes`, written in full and in lower case, with white space before and after it ignored; another answer records nothing for the hop and for the hops and server behind it (`confirmation.declined`) |
| Without a terminal, without `--fingerprint` and `--accept-new` | Nothing is recorded; exit class 4, `confirmation.required`. The message names `--fingerprint` as the way to enrol without a terminal, and never `--accept-new` |

Where `server trust` cannot tell what the OpenSSH client would trust for a hop, it records nothing for that hop, whatever the options, and ends for it with exit class 4 and the code of the table. The rows are evaluated in this order, and the first that applies decides.

| What the active trust sources show for the hop | Behaviour |
|---|---|
| A source marks an offered key as revoked | `ssh.host_key_revoked` |
| A source holds an offered key | The hop is known from that source; the rows below do not apply |
| Operator profile: a known hosts file that the client reads for the hop exists and cannot be read, or the effective configuration of the client does not let its list of known hosts files be told | `trust.source_unreadable`, naming each file or setting and the reason |
| Operator profile: the effective configuration of the client holds a `KnownHostsCommand` for the hop | `trust.known_hosts_command`. The program is a trust source whose keys are not known, and `server trust` never starts it |
| A line with the marker `@cert-authority` can cover the hop | `trust.certificate_authority` (HST-027) |

A list of known hosts files cannot be told when an entry of it is no absolute path or when the entries can be read in two ways, because the client prints the list with spaces between the paths and without quotes. A known hosts file of the operator whose path holds a space, for example below a home directory with a space in its name, is such a case: `server trust` then refuses new hops with the operator profile, and the isolated profile, which reads no file of the operator, enrols them. `server trust` does not read the file that `RevokedHostKeys` of the SSH configuration of the operator names; a connection with the operator profile honours it, because the client reads it.

| Outcome | Exit class |
|---|---|
| The project file trusts every selected server when the command ends, also when the record of an engine identity is deferred | 0 |
| A confirmation was declined or could not be asked; a fingerprint did not match; a recorded key or engine identity differs and `--replace` is absent; a hop could not be reached | 4 |
| Invalid options or selection | 2 |

When servers end with different outcomes, the exit class is 4 if it applies to any server, otherwise the class of the first error in inventory order.

With `--output json` the document has the kind `server-trust/v1` and, beside the common members of [15-cli-and-output.md](15-cli-and-output.md) (CLI-023), the members below. A key appears with its type and its SHA-256 fingerprint; the key itself is in the project file.

| Member | Content |
|---|---|
| `ssh_profile` | `operator` or `isolated` |
| `known_hosts_file` | The path of the project file, relative to the current directory |
| `changed` | Whether the command changed the project file |
| `servers` | One entry for each selected server, in inventory order: `name`; `outcome`, a result of HST-042; `trusted`, whether the project file trusts the server when the command ends; `engine_identity_deferred`, whether the record of the engine identity is left to the first command that reaches the engine; `hops` |
| `servers[].hops` | One entry for each hop in route order, the server last: `host`; `lookup_name`, or `null` when the hop offered no key; `trusted`; `change`, one of `none`, `recorded` and `replaced`; `confirmed_by`, one of `none`, `answer`, `fingerprint`, `trust_source` and `not_verified`; `offered`, the keys that the hop offered; `known`, the keys that the active trust sources held, each with `source` and `line`; `recorded`, the keys that the command wrote |

A server on which no Docker Engine is installed or running, or whose engine the account cannot reach, shall be enrolled by its host keys alone. The command reports for that server that the record of the engine identity is deferred to the first command that reaches the engine (HST-034); this is no failure and does not change the exit class. A recorded engine identity that differs from the one found is refused as the table states.

### HST-030 `server trust --fingerprint`
**Tier:** Core
With `--fingerprint`, `server trust` shall ask no question. A value that is not `SHA256:` followed by 43 characters of unpadded base64, an MD5 fingerprint included, is a usage error (exit class 2). For each hop that the project file does not yet trust, exactly the offered keys whose fingerprint equals a given value are recorded. When no offered key of a hop matches, nothing is recorded for that hop or for the hops and server behind it, the offered fingerprints are printed, and the command ends with exit class 4.

### HST-031 `server trust --accept-new`
**Tier:** Core
With `--accept-new`, `server trust` shall record every key that a new hop offers, without comparison and without a question, and shall print the recorded fingerprints with a warning that they were not verified, at every verbosity; the warning has the code `trust.not_verified`. A hop is new only when no active trust source of the profile in use holds an entry for it. For any other hop the table applies. `--accept-new` together with `--replace` or `--fingerprint` is a usage error (exit class 2).
Why: trust on first use is available as this explicit act only, never as a behaviour of connecting.

| The hop is not new | Behaviour |
|---|---|
| The project file holds an entry for it | Its keys are neither replaced nor added to |
| Another active trust source holds an entry, and offered keys equal keys of that entry | Exactly those offered keys are recorded in the project file, and the source is named |
| Another active trust source holds keys, and all differ from every offered key | Nothing is recorded for the hop or behind it; HST-026 applies: exit class 4, naming `--replace` |

## 6. Docker Engine and scripts on a server

### HST-032 The Docker Engine API over SSH
**Tier:** Core
`starshift` shall drive Docker on a server through the Docker Engine API, over sessions of the shared connection that each run the constant command below. The `docker` program on the server serves only as this relay; no other Docker command line is run there for containers, images, networks, volumes, logs or commands in containers. The command names the socket of the engine of the server and removes the variables that could select another endpoint, so the Docker context and settings of the account have no effect; an engine that does not listen on `/var/run/docker.sock` is not supported.

```
env -u DOCKER_HOST -u DOCKER_CONTEXT -u DOCKER_TLS -u DOCKER_TLS_VERIFY -u DOCKER_CERT_PATH -u DOCKER_CONFIG -u DOCKER_API_VERSION docker --host unix:///var/run/docker.sock system dial-stdio
```

| Rule | Detail |
|---|---|
| The engine that answers is the engine of the server | `/var/run/docker.sock` is a Unix socket, and the host name and kernel release of the server equal those that the engine reports. Otherwise: `docker.local`, severity `blocking` |
| The client of a server is bound to the SSH connection of that server | For work on servers `starshift` ignores `DOCKER_HOST`, `DOCKER_CONTEXT`, `DOCKER_API_VERSION`, `DOCKER_TLS_VERIFY` and the Docker contexts of the operator machine, and never falls back to a local engine. The engine used for builds is in [03-build-and-images.md](03-build-and-images.md) (IMG-016, IMG-019) |
| No TCP port | `starshift` never reaches an engine through a TCP port of the Engine API and never configures an engine to listen on one |
| Clean sessions | The first bytes on an API session are a valid response of the Engine API. Other output, such as text printed by the start-up files of the login shell, ends the attempt with `ssh.unexpected_output`, which shows the first 200 bytes with non-printable bytes replaced |

### HST-033 Requirements of the engine
**Tier:** Core
The engine of a server shall meet the requirements below. Every command that uses the engine to change something verifies them, with the engine identity (HST-034) and the items of HST-037, in its preflight phase on every targeted server before the first change on any server: an unmet requirement is a finding of severity `blocking` ([14-operations.md](14-operations.md), OPR-023), and the command ends with exit class 4 and has changed nothing. The checks that need no lock, which are those of this requirement, of the engine identity and of HST-037, are made when the server is reached: before it is observed for a plan and before its lock is taken, because a server that was not set up holds no lock file. They count as checks of the preflight phase, and the error of a blocking finding names the phase in which the check was made. `server setup` has prerequisites of its own (HST-046), and `server exec` and `server shell` use no engine and are not subject to these requirements.

| Requirement | Finding when it is not met |
|---|---|
| The account can reach the engine | `docker.engine`, stating whether the `docker` program is missing, the engine does not answer on its socket or the account may not use the socket |
| The engine that answers is the engine of the server (HST-032) | `docker.local` |
| The engine is Docker Engine; another engine with a compatible API is not supported | `docker.mode`, naming the engine found |
| The engine version is 29.8.2 or later; no older version is accepted with a warning | `docker.version`, stating the version found and the version needed |
| The engine does not run in rootless mode | `docker.mode`, naming rootless mode |
| The server uses control groups version 2 | `docker.cgroup` |
| The built-in seccomp support of the engine is active: the engine lists the security option `name=seccomp,profile=builtin` | `docker.security`, naming seccomp |
| Swarm mode is inactive | `docker.swarm` |
| User namespace remapping | No requirement: such an engine is accepted with the warning `docker.userns` that the arrangement is not tested |

### HST-034 The engine identity
**Tier:** Core
`starshift` shall record the identifier that a Docker Engine reports and keeps across restarts and upgrades, the engine identity, for each server in the project file `.starshift/engines`, and compare it on every connection that will use the engine, before any other API request and before any script that changes the server. The file is text with one line per server of an environment: the environment, the server name and the engine identity, separated by single spaces; lines that begin with `#` are comments. It holds public data, is meant to be committed and is written by the rules of HST-023. A record is keyed by environment and server name, not by address: a renamed server has no record until a command reaches its engine again.
Why: a server that has proved its host identity has no second channel for its engine identity, so the first contact records it and `--replace` suffices without a terminal.

| Situation | Behaviour |
|---|---|
| No record for the server | The first command that reaches the engine of a server whose host key is trusted records the identity, provided the engine is that of the server (HST-032) and no other contacted server reports the same identity (HST-035). This holds for `server check`, `server trust`, `server setup --apply` and every other command that uses the engine; no separate `server trust` is needed after Docker was installed. The command prints the identity with the version of the engine and the host name it reports, and proceeds |
| Recorded and equal | The command proceeds |
| Recorded and different | `docker.identity`: commands other than `server trust`, `server check`, `server exec` and `server shell` stop with exit class 4 and show both values. `server check` reports `fail`. `server trust` without `--replace` changes nothing and ends with exit class 4 |
| Recorded and different, `server trust --replace` | Both values are shown, and the record is replaced, in a terminal after the answer `yes`, without a terminal on the option alone |

### HST-035 Duplicate engines
**Tier:** Core
When two or more servers that one invocation contacts report the same engine identity, `starshift` shall stop before the first change on any server, with exit class 4 and the finding `docker.identity`, which names the servers, their addresses, their routes and the SHA-256 fingerprints of their host keys. It states both causes: with equal host keys, two entries of the inventory reach one server; with different host keys, the servers were created from one machine image and share the identity that the engine keeps in its data directory. `starshift` shall not change the identity of an engine.

### HST-036 Fixed scripts
**Tier:** Core
Everything that `starshift` does on a server outside the Engine API shall be done by fixed shell scripts, sent over a session of the shared connection: the checks of a server, `server setup --apply`, the command of `server exec`, and the reading and changing of the state directory, the locks and the ingress configuration ([design.md](../design/design.md), section 2). The command line of every session is one of a fixed set of constant strings of the release of `starshift`: the relay command of HST-032, the invocation of a shell that reads a script from standard input, and that invocation under `sudo -n` for `server setup --apply`; a session of `server shell` has no command line. Values follow on standard input, in a framing that preserves every byte, and no secret appears in the environment of a session; how a script treats a value is in [16-security.md](16-security.md) (SEC-015), and that nothing executable is stored on a server in SEC-025. The debug log names each script by a stable name and the SHA-256 digest of its text.

### HST-037 What a server provides
**Tier:** Core
A server shall provide an SSH service that runs commands and permits 8 sessions per connection, Bash 4.0 or later as `bash`, the `flock` of util-linux with its options `-n`, `-s`, `-w` and `-E`, `env`, and the utilities `chmod`, `date`, `df`, `head`, `mkdir`, `mv`, `rm`, `sha256sum`, `stat`, `sync`, `tail` and `wc`, of which `sync` accepts a file or a directory as its operand, `rm` accepts the options `-f` and `-r` and removes a symbolic link in a tree that it deletes without following it, `stat` accepts the options `-c` and `-L` with the format `%u %g %a %U %G`, and `df` accepts the options `-k` and `--output=avail` (GNU coreutils 8.24 or later, or the implementation of the core utilities that a Tier 1 distribution ships in its place, as Ubuntu 26.04 LTS does); it needs no SFTP service, and the fixed scripts start no other program. `stat` and `df` are started in these forms alone: `stat -c '%u %g %a %U %G' -- <path>`, with `-L` for the socket of the engine, reads the owner, the group and the mode of the state directory, of its folder of lock files and of that socket (STA-003), and `df -k --output=avail -- <path>` reads the free space of the file system that holds the data directory of Docker (HST-044); `server check` starts both for the root directory as well, to learn whether they answer in these forms. The setup script runs as `root` on a Tier 1 distribution and uses the programs that HST-047 names for its steps. A server shall hold the state directory that `server setup` prepares for its engine ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-002, STA-003). `server check` verifies this (`ssh.sessions`, `platform.tools`, `state.directory`), and every command that changes the state directory verifies the last two items in its preflight phase: an unmet item ends it with exit class 4 before any change, naming what is missing and the version needed. The refusal for a state directory that was set up for another engine is in STA-002; `server setup` repairs it after a confirmation (HST-047, step 7).

## 7. Limits, deadlines and lost connections

### HST-038 Deadlines and keep-alives
**Tier:** Core
Every request and every script that `starshift` itself sends to a server shall have a deadline; an expired deadline ends the step, and the failure names the server, the step and the deadline. A deadline belongs to its request: the time a hop takes to accept the connection does not count against the time for authenticating on it. Behind jump servers, the limit for the connection to a hop counts from the moment the hop before it was passed, and the limit for the authentication from the moment the hop has sent its SSH identification; the failure names the hop whose limit expired. Streaming requests, such as pulls, log streams and waits for a container, have the deadlines of their operations. An expired deadline of a changing request does not prove that the request had no effect (HST-041). Work on a server that the limit of `--timeout` ends is reported with `timeout.invocation`, which names the option, its value and the server ([15-cli-and-output.md](15-cli-and-output.md), CLI-009).

| Deadline | Default | Changed by |
|---|---|---|
| Establishing the connection to one hop | `15s` | `--connect-timeout <duration>`, `1s` to `5m`, accepted by every command that contacts servers; a value outside the range is a usage error (exit class 2). OpenSSH counts in whole seconds, so a part of a second counts as a whole one: `1500ms` is a limit of `2s` |
| Authentication on one hop without a terminal | `30s`, counted from the moment the transport connection to the hop, which is its TCP connection, is established. A hop that does not complete authentication within the limit is reported with `ssh.timeout` and is not tried again (HST-040) | Not adjustable |
| Authentication on one hop with a terminal, so that a passphrase can be typed or a hardware key touched | `120s`, counted in the same way | Not adjustable |
| Keep-alive interval | `15s` | Not adjustable |
| Unanswered keep-alives until the connection counts as lost | 3, which is `45s` | Not adjustable |
| One Engine API request that does not stream | `30s` | Not adjustable |
| One fixed script of `starshift`, other than a session that holds a lock and the setup script | `30s` | Not adjustable |
| The setup script of `server setup --apply` | `15m` | Not adjustable |
| A command of `server exec`, a session of `server shell` | None | `server exec --timeout` (HST-050) |

### HST-039 Concurrency limits
**Tier:** Core
Remote work shall be bounded by the limits below. Work that would exceed a limit waits for a free place and does not fail, and the number of servers of an inventory is not limited. A server that refuses a session within the limit is reported with `ssh.session_limit`. A session whose client was ended while its command still runs on the server, for example at a deadline, keeps its place among the sessions that the SSH service permits on the connection until that command ends, and `starshift` cannot count such places from the operator machine: a server that permits 10 sessions, the default of OpenSSH, has two places for them beside the 8 that `starshift` uses, and `server check` warns where a server has fewer (HST-044, `ssh.sessions`). How many servers a deployment changes at the same time is in [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-010).

| Limit | Value | Changed by |
|---|---|---|
| Shared connections per server and invocation | 1 | Not adjustable |
| Sessions open at the same time on one server | 8 | Not adjustable |
| Connections being established at the same time, over all servers | 8 | `--connect-parallel <n>`, 1 to 64, accepted by every command that contacts servers; another value is a usage error (exit class 2) |
| Connections being established at the same time through one first jump server | 4, or the value of `--connect-parallel` if lower | With `--connect-parallel` |

Routes have the same first jump server when its host and its port are equal as HST-004 compares them, whatever follows it. A connection that waits for a place of its first jump server takes no place of the limit over all servers. Reading the host keys of a server with jump servers counts under both limits, for every hop of its route (HST-029).

### HST-040 Retry of connection establishment
**Tier:** Core
`starshift` shall retry the establishment of a connection only after a failure that is positively identified as transient in the table, at most 3 times. The wait before retry `n` is `2s` multiplied by 2 to the power of `n` minus 1 and by a random factor between 0.5 and 1.5, and each retry is logged with the server, the hop, the attempt number and the reason. When the attempts are used up, the result of the server is `failed` with the diagnostic of the last attempt, and a command that changes servers and has changed none ends with exit class 4.
Why: a retry after a failure of authentication or host identity cannot succeed, and an SSH server penalises addresses that fail repeatedly.

| Failure | Retried |
|---|---|
| Temporary failure of name resolution; connection refused; connection timed out; connection closed by the other side before the SSH identification exchange completed. The messages of the client alone do not tell the last from a connection that was closed later: it counts only where the client names the exchange, or where its debug lines show that the connection was established and that no identification of the other side arrived | Yes |
| The name does not exist; network or address family unreachable | No |
| Unknown, changed or revoked host key; failed authentication; an identity that cannot be used; authentication that did not end within its limit (HST-038) | Never |
| A failure that `starshift` cannot classify | No; reported as `ssh.unclassified` with the text that OpenSSH printed |

### HST-041 Lost connection
**Tier:** Core
A connection counts as lost when it ends or when keep-alives stay unanswered for `45s`. `starshift` notices the loss at once through a session that is in use, and otherwise at its next check of the connection, which it makes every `15s`. A changing request that was in progress then has an unknown outcome and may still take effect: `starshift` shall not send it again and shall make no further change on that server in the same invocation. The outcome of the server and the exit class are in [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-032): 4 while nothing was changed there, `unknown` and 5 afterwards. The message names the server, the last change attempted, `starshift status` and `starshift recover`; no waiting time follows, and the next changing command observes the server and continues ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-021). To read, a command may restore the connection under HST-040, with the same verification of host and engine identity, and repeat a request that only reads.

### HST-042 One result per server
**Tier:** Core
A command that acts on several servers shall work on them at the same time within the limits of HST-039, unless its definition states an order, wait for all work it started and report one result for every server, with every failing server and its diagnostic in one report. For `server check`, `server trust` and `server exec`, a failure on one server does not stop the others. The servers are started in inventory order. On an interrupt or termination signal `starshift` starts no new work, closes its connections, ends its private agent where it has one, removes the runtime directory, reports the result of every server and ends with the exit class for signals ([15-cli-and-output.md](15-cli-and-output.md), CLI-032); where a script was running on a server, it may continue to run, and the report says so. The end of the work by a signal or by the limit of `--timeout` is one error of the command, which names the servers whose work was ended and those that were not started.

| Result, for the commands of this document | Meaning |
|---|---|
| `succeeded` | The work on the server completed |
| `failed` | The work did not complete; the state of the server is known. This includes a server whose work a signal ended before anything was changed for it; what was completed for a server before the signal keeps its result |
| `not_started` | No work was started on the server; the reason is given |
| `unknown` | The outcome on the server is not known (HST-041) |

## 8. Checking and preparing servers

### HST-043 `server check`
**Tier:** Core
`starshift server check` shall examine servers and report whether `starshift` can deploy to them; it changes nothing on a server and, apart from a first record of an engine identity (HST-034), nothing on the operator machine, takes no lock and runs no hook. For each server it evaluates the items of HST-044 as findings ([14-operations.md](14-operations.md), OPR-023) under the headings Connection, Platform, Docker and State. The first line of a server shows the effective account, the address, the port and the profile; the last line says `ready` or `not ready` and counts the `blocking` and `warning` findings. When the account can reach the engine, the output states, as information, that access as that account is equivalent to `root` on the server. In the JSON result each item appears once with its identifier, result, severity, observed value and message.

```
starshift server check [--servers <selection>] [--strict]
```

| Option | Value | Default | Effect |
|---|---|---|---|
| `--servers` | Selection | The whole inventory | The servers to check |
| `--strict` | none | off | Every finding of severity `warning` counts as `blocking` for the exit class |

| Outcome | Exit class |
|---|---|
| No finding of severity `blocking` on any server | 0 |
| A finding of severity `blocking` on a server, which includes a server that could not be reached and an item whose result could not be established | 7 |
| The local `ssh` program is missing or too old | 4 |
| Invalid options or selection | 2 |

### HST-044 Items checked
**Tier:** Core
`server check` shall evaluate the items below. "Required" means that an item that is not met has the result `fail` and the severity `blocking`; `warn` means the result `warn` and the severity `warning`; `info` means that the item reports a fact with the result `pass`. The items of [11-networking.md](11-networking.md) (NET-041), which also states what follows from the firewall backend (NET-032), and of [06-ingress.md](06-ingress.md) (ING-048) appear in the same form under their own headings. `doctor` includes the items of this requirement ([14-operations.md](14-operations.md), OPR-025). The Docker context and the Docker variables of the account on the server are not checked (HST-032).

| Identifier | What is checked or reported | When not met |
|---|---|---|
| `ssh.connection` | A connection can be established through every hop. Reports the route, the address family, the client version and the effective account of every hop | Required |
| `ssh.root_account` | The effective account on the server is not `root`. The message recommends a dedicated account ([16-security.md](16-security.md), SEC-006) | `warn` |
| `ssh.host_key` | The host identity of every hop is trusted. Reports the key type, the fingerprint and the trust source | Required |
| `ssh.authentication` | Authentication succeeds on every hop. Reports the method and, when the server entry sets `identity`, the type and fingerprint of that identity. Without `identity` the item says that the identity used is not reported | Required |
| `ssh.sessions` | 8 sessions can be open at once, verified by opening them. Reports how many of 10 sessions the server permitted | Required for 8; `warn` when the server permits fewer than 10, with the statement that a command which outlives its session keeps a place (HST-039) and with the setting `MaxSessions` of the SSH service as the remedy |
| `ssh.output` | A session without a terminal produces no output of its own | Required |
| `platform.os` | The operating system is Linux. Reports the distribution, the version and the platform tier ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-019) | Required for Linux; `warn` for a platform outside Tier 1 |
| `platform.architecture` | The architecture is `x86_64` or `aarch64` | Required |
| `platform.kernel` | Reports the kernel version. Whether the kernel provides the setting `net.ipv4.tcp_migrate_req`, which the ingress container needs, is checked under the heading of the ingress, as the finding `ing.kernel_setting_missing` that [06-ingress.md](06-ingress.md) (ING-008, ING-048) defines | `info` for the version; for the setting, the severity that ING-048 states |
| `platform.tools` | `bash` 4.0 or later, `flock`, `env` and every utility that HST-037 names are present, `flock` accepts the option `-E`, `sync` accepts a file or a directory as its operand, `stat` and `df` answer in the forms that HST-037 names, and the constant command lines run under the login shell of the account. The message names each program that is missing and each that lacks an option | Required |
| `platform.resources` | Reports the number of CPUs, the memory and the free space on the file system of the data directory of Docker, which is the directory that the engine names; the free space is the one that `df` states for an account other than `root`. Where the engine does not answer, the item says that the free space is not established, and `docker.engine` reports the engine | `info`; `warn` when less than `2 GiB` is free; `unknown` when the engine names the directory and the server does not state the free space |
| `docker.engine` | The `docker` program is present, the engine runs and the account can reach it. Reports the version | Required |
| `docker.local` | The engine that answers through the relay command is the engine of the server (HST-032) | Required |
| `docker.insecure_registry` | Defined in [03-build-and-images.md](03-build-and-images.md) (IMG-004) | Required |
| `docker.version` | The engine version is 29.8.2 or later | Required |
| `docker.mode` | The engine is Docker Engine and is not rootless | Required |
| `docker.userns` | User namespace remapping is not in use | `warn` |
| `docker.cgroup` | Control groups version 2. Reports the control group driver | Required for version 2; `warn` when the driver is not systemd, with the statement that the server is outside Tier 1 |
| `docker.security` | Built-in seccomp is active. Reports AppArmor and SELinux | Required for seccomp; `warn` when AppArmor is not active on a distribution whose Tier 1 definition requires it, with the statement that the server is outside Tier 1; `warn` when neither AppArmor nor SELinux is active |
| `docker.swarm` | Swarm mode is inactive | Required |
| `docker.identity` | The engine identity equals the record, or none was recorded and it is recorded now, and it is not shared with another checked server (HST-034, HST-035) | Required |
| `docker.package` | Reports the package the engine was installed from and its source | `info` |
| `docker.storage_driver`, `docker.logging_driver`, `docker.live_restore`, `docker.firewall_backend` | Report the settings of the engine | `info` |
| `docker.start_at_boot` | The Docker service is enabled to start when the server boots, so that containers start after a reboot | `warn` |
| `docker.warnings` | Reports each warning that the engine returns with its system information | `warn` |
| `state.directory` | The state directory meets the conditions of [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md) (STA-002, STA-003) and is writable by the account. The owner, the group and the mode of the state directory and of its folder of lock files are compared exactly with STA-003, also where the account can use them: a directory that others may write is not accepted | Required; the message shows what was found and what is needed. An owner, a group or a mode that the server does not state gives the result `unknown`, never `pass` |

### HST-045 `server setup`
**Tier:** Core
`starshift server setup` shall determine what a server lacks and provide the steps that supply it; without `--apply` it changes nothing. For each selected server it connects, evaluates the items of HST-044 and writes the pending steps of HST-047 to standard output as one POSIX shell script that a person can read and run as `root` on that server, as a saved file or on the standard input of `sh`, with explanations as comments; every other message goes to standard error. The script is the one that `--apply` runs and is complete in itself: a person who runs the saved script gets the same checks and refusals. It is written in the POSIX shell language, so a person runs it with `sh`, and `--apply` gives it to the shell of the fixed scripts, which is Bash (HST-036, HST-037).

```
starshift server setup [--servers <selection>] [--apply] [--yes] [--grant-docker-access] [--skip-hook <name>]...
```

| Option | Value | Default | Effect |
|---|---|---|---|
| `--servers` | Selection | The whole inventory | The servers to prepare |
| `--apply` | none | off | Runs the steps on the servers (HST-048) |
| `--yes` | none | off | With `--apply`: no confirmation is asked |
| `--grant-docker-access` | none | off | Includes the step that adds the account to the group of the Docker socket (HST-047, step 5) |
| `--skip-hook` | Name; repeatable | none | With `--apply`, which starts an operation and so runs the hook points `on-failure` and `finally` ([13-hooks.md](13-hooks.md), HKS-004): skips the named hook point or entry (HKS-019) |

| Found on the server | Steps provided |
|---|---|
| A distribution of Tier 1 (DST-019) without Docker Engine and without a conflicting package | Every pending step |
| A Docker Engine that meets HST-033, whatever its package source | No installation step (steps 1 to 4) |
| A Docker Engine that does not meet HST-033, or an installed package that conflicts with the packages of Docker (`docker.io`, `docker-compose`, `docker-doc`, `podman-docker`, `containerd`, `runc`) | No installation step. The command reports what it found and that upgrading or replacing these packages is left to the administrator of the server |
| A platform outside Tier 1 | Steps 5 to 7 only, with the statement that Docker is to be installed by the means of the platform |
| The state directory meets `state.directory` | No step 6 or 7 |
| A state directory, or its folder of lock files, whose owner, group or mode differs from STA-003 | Step 6, which corrects them (HST-047). The command states what it found, on standard error and, with `--apply`, in the impact of the confirmation. Step 7 is provided only where the file that names the engine is missing or names another engine |

| Outcome without `--apply` | Exit class |
|---|---|
| No step is pending on any server | 0 |
| Steps are pending, or something is missing for which the command provides no step | 7 |
| A server could not be reached | 4 |
| Invalid options or selection | 2 |

When servers end with different outcomes, the exit class follows from the second table of [15-cli-and-output.md](15-cli-and-output.md) (CLI-029): 4 where a server could not be reached, otherwise 7 where a step is pending or something is missing on any server.

With several selected servers the scripts follow one another on standard output in inventory order, and a line on standard error names each server with its pending steps; the script of one server is saved by selecting that server. With JSON output, standard output holds the result document alone, which carries the script of each server. Without `--apply`, the options `--yes` and `--skip-hook` have no effect. A server on which a prerequisite of HST-046 is not met has the result `not_started` and, for the exit class, counts as a server that could not be reached.

### HST-046 Prerequisites of `server setup`
**Tier:** Core
`server setup` shall not be subject to HST-033, HST-034 or HST-037 before its steps have run, because it supplies what they ask for. Its own prerequisites are evaluated for each server separately, and one that is not met on a server does not stop the work on the others (HST-042). After the steps have run on a server, the requirements apply there.

| Prerequisite | When it is not met |
|---|---|
| The server can be reached: the host identity of every hop is trusted, authentication succeeds, and a session produces no output of its own | The result of the server is `not_started`, with the diagnostic of HST-052. No script is printed for it |
| The operating system is Linux on `x86_64` or `aarch64`, and a POSIX shell is available as `sh` | `not_started`; the message names what was found |
| For steps 1 to 4: a distribution of Tier 1, no Docker Engine installed, and no installed package that conflicts with the packages of Docker | These steps are not provided, and the command reports what it found. The other steps are provided where they are pending |
| With `--apply`: the account is `root` or may use `sudo -n` without a password | Nothing is changed on that server; `not_started` |

### HST-047 Steps of the setup script
**Tier:** Core
The script shall consist of the steps below, in this order, without the steps whose result is present when it is printed. Only the name of `starshift` and the known fingerprint of the signing key of Docker are written into it; the distribution, its release name and the architecture are determined on the server when the script runs, and the script itself refuses a platform or an architecture for which it has no installation steps. Every step tests the server again before it changes anything. A refusal is a line on standard error that begins with `refused:`, followed by the exit status 82, before anything of a later step has happened; a failure that is no refusal, such as a package manager that ends with an error or an engine that does not answer, is a line that begins with `failed:`, followed by the exit status 84. A script that ends with the status 0 has completed every step that it holds.

| Step | What it does | Refused by the script when |
|---|---|---|
| 1 | Refreshes the package lists and installs `ca-certificates` and `curl`. Any error of the refresh, also for one source among several, is a failure, so that no installation works with old lists; the package rule Lock states the one wait | A package rule below is broken |
| 2 | Downloads the key that signs the packages of Docker over HTTPS from `download.docker.com` into a private temporary directory, and stores it as `/etc/apt/keyrings/docker.asc`. With `gpg` present it prints the fingerprint of the downloaded key and compares it with the one that `starshift` knows. Without `gpg` it prints that the fingerprint was not checked and prints the expected fingerprint; the authenticity of the key then rests on the HTTPS connection. A key that is stored already is compared in the same way and never rewritten | The fingerprints differ; the key is not stored |
| 3 | Writes the package source `/etc/apt/sources.list.d/docker.sources` for the distribution, the release and the architecture of the server, bound to the key of step 2 with `Signed-By`. The step does nothing when a source for the repository of Docker exists at that moment; an existing source is never rewritten | |
| 4 | Refreshes the package lists again, because step 3 can have added a source, installs `docker-ce`, `docker-ce-cli` and `containerd.io` in the newest stable version of the repository, without a pinned version or a hold, and verifies the engine. An engine that does not answer is a failure, not a refusal | A package rule is broken; the engine is older than 29.8.2, runs in rootless mode, lacks control groups version 2 or built-in seccomp, or has Swarm mode active; the engine that answers on `/var/run/docker.sock` is not the engine of the server (HST-032) |
| 5, only with `--grant-docker-access` and never for the account `root` | Adds the account to the group of the Docker socket, as a step of its own whose comment states that this grants access equivalent to `root`. The account is the one that invoked `sudo`, which takes precedence, or, when a person runs the script directly as `root`, the first argument of the script | No account is given |
| 6 | Creates the state directory `/var/lib/starshift` with the access rights of STA-003. For a state directory that exists, and for its folder of lock files, the owner, the group and the mode are corrected, and nothing below them is touched. The step prints the owner, the group and the mode that it found, and the command states what differs before the script runs (HST-045): a state directory that others could write is never taken into use without this statement. What another account wrote below it while its rights were wider is not examined | The path or `/var/lib` is a symbolic link, the path exists and is no directory, or the file system that holds it is a network file system or a file system in user space (STA-002) |
| 7 | Completes the state directory for the engine of the server, as the last step; a server is prepared only then. A state directory that was set up for another engine is set up for the engine that answers; the comment of the step and the confirmation of `--apply` say so. The file that names the engine is written only when it is missing or names another engine | |

| Package rule | Detail |
|---|---|
| Lock | The package manager waits at most `60s` for its lock; after that the step fails and later steps do not run. It does not wait for the lock of the package lists, which another process holds while it refreshes them, as a new server does right after its first start: while the error of a refresh names that lock, the script tries the refresh again, every `2s` for up to `60s`, and then fails the step with a message that names the lock. Any other error of a refresh ends the step at once |
| Preview | Every installation is simulated first. When the simulated transaction would upgrade or remove an installed package, the script lists those packages and refuses before anything is installed |
| Enforcement | The real installation names every package of the simulated transaction with the version that the simulation showed, and runs with `--no-install-recommends --no-remove --trivial-only`. The package manager is thereby instructed to install no recommended package, to abort on any removal, and to abort wherever it would otherwise ask for a confirmation. Such an abort means that the server changed since the preview, and the command is run again |
| Limit | The preview and the installation are separate runs of the package manager, and the script holds no lock across them. These rules do not guarantee that the installed transaction equals the previewed one: another package operation that runs on the server at the same time can change which packages are installed or upgraded without an abort |
| Signatures | The package manager verifies every package against the key of step 2, and no step switches that verification off |
| Nothing for display | The script installs no package in order to display something; `gpg` is not among the packages it installs |
| Service | The script neither starts nor enables the Docker service by commands of its own; the packages do so. An installed engine that is stopped or not enabled is reported (`docker.engine`, `docker.start_at_boot`) and left as it is |
| Temporary files | The temporary directory of step 2 is the only file of the script outside the paths named above. It is removed when the script ends, also after a failure and after a signal that the script can catch |
| No downloaded script | Nothing that the script downloads is passed to a shell; the script of `get.docker.com` is never downloaded, printed or run |
| Network access | Steps 1 to 4 need access from the server to the package sources of the distribution and to `download.docker.com`. A server without it is prepared by installing Docker Engine by other means; `server setup` then provides steps 5 to 7 only and contacts nothing outside the server |

### HST-048 `server setup --apply`
**Tier:** Release 1
With `--apply`, `server setup` shall run on each selected server the script that it prints for that server, and nothing else, one server after another in inventory order and in the sequence below. The script stops at the first step that fails; completed steps are not undone, running the command again continues with the pending steps, and a failure on one server does not stop the following servers. An interrupted package installation is reported with the message of the package manager and is not repaired. After a lost connection the script may still be running on the server; the report says so and names `starshift server check`.

| Step | Action |
|---|---|
| 1 | Evaluate the prerequisites of HST-046 and the server, and determine the pending steps. When none is pending, report that nothing needs to change |
| 2 | Print the script. In a terminal, ask for confirmation, naming the servers; with `--yes`, do not ask. Without a terminal and without `--yes`, change nothing and end with exit class 4 |
| 3 | Run the script as `root`: directly when the account is `root`, otherwise through `sudo -n`. When `sudo -n` is not permitted without a password, change nothing on that server and report it as `not_started`, with the instruction to run the printed script as `root`. `starshift` never asks for, accepts, stores or sends a password for `sudo` |
| 4 | Show the output of each step as it runs, with the server name |
| 5 | Close the shared connection and open a new one, so that a new group membership takes effect |
| 6 | Record the engine identity if none is recorded for the server (HST-034) |
| 7 | Evaluate the items of HST-044 again and report them |

| Outcome with `--apply` | Exit class |
|---|---|
| Nothing was pending, or all steps ran, and no finding has the severity `blocking` afterwards on any server | 0 |
| All steps ran, and a finding still has the severity `blocking` afterwards | 7 |
| A step failed on a server, which includes a refusal by the script | 1 |
| No step ran on any server, because the confirmation was declined or could not be asked, elevation was not possible on a server with pending steps, a server could not be reached, or a server lacks something for which the command provides no step | 4 |
| The connection was lost while the script ran, so that its outcome is not known | 5 |
| The setup is complete on every server, without a blocking finding, and a later step failed: the `end` entry of the audit log, or writing the result | 6 |

Each row gives the exit class of its outcome on its own. When servers end with different outcomes, the exit class of the command follows from [15-cli-and-output.md](15-cli-and-output.md) (CLI-029), which alone states the precedence; class 4 is a refusal before any server was changed and is not the class of a command that ran a step on a server.

With `--apply` and text output, the scripts of step 2 are shown on standard error, as part of the impact that the confirmation prints ([15-cli-and-output.md](15-cli-and-output.md), CLI-014), and standard output holds the result: for each server what ran and its items after the steps. Whether the account may use `sudo -n` is established in step 1 by starting the shell of the fixed scripts under `sudo -n` with a script that changes nothing. Where the shell does not start as `root`, the message says which of three causes the answer shows: `sudo` is not installed, a password is needed, or no rule of `sudo` permits the account; `sudo` gives the answer of a needed password also to an account that none of its rules permits, and the message then names both. A rule that permits the account the one command line `bash --noprofile --norc -s` without a password suffices. The audit entries ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-025) are appended on a server whose state directory and directory of lock files exist and can be written by the account at that moment; the `end` entry is appended over the new connection of step 5, after step 7, so that it holds the exit class of the server.

### HST-049 What `server setup` never changes
**Tier:** Core
Whatever its options, `server setup` shall make only the changes of HST-047, and no other command of `starshift` installs a package or changes a system setting of the table.

| `server setup` never | Detail |
|---|---|
| Writes the daemon configuration of Docker | Neither `/etc/docker/daemon.json` nor a service override |
| Requests a change of an installed package | No step asks the package manager to remove, replace, upgrade, downgrade, pin or hold one, an installed Docker Engine included, and a previewed removal or upgrade is refused. The limit of the package rules (HST-047) applies: this is what the script requests and refuses, not a guarantee against another package operation that runs at the same time |
| Requests the installation of anything else | No upgrade of the operating system, and no package other than those of HST-047 and their dependencies that are not yet installed, within the same limit. This holds also for what a check only asks for: on a server without AppArmor, `server check` reports it (HST-044, `docker.security`), and the administrator of the server installs it |
| Changes accounts | It creates, changes and removes no account, and changes a group membership only through step 5 |
| Changes access or system settings | Not the configuration of the SSH service, the rules for `sudo`, a firewall rule, kernel settings, swap or time synchronisation |
| Creates infrastructure | No server and nothing else outside the server |

## 9. Commands on a server

### HST-050 `server exec`
**Tier:** Release 1
`starshift server exec` shall run one command on one or more servers as the account of the server entry, outside any container, in the home directory of the account and with the environment of the SSH service. Without `--shell`, each argument reaches the program as one argument and no shell interprets it; in both forms the command travels as data (HST-036). `starshift` passes no variable of its own, resolves no secret other than an SSH identity and its passphrase, takes no lock and is not stopped by a freeze; what the command changes counts as drift ([00-overview.md](00-overview.md), section 6.5). Each run is recorded in the audit log without the arguments of the command ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-025); on a server without a state directory it still runs, with a warning that no audit record was written. The output of one server is passed through byte for byte; with several servers each line is preceded by the server name, and the exit status per server is reported. After a lost connection or an expired timeout the process may continue to run on the server, and the report says so.

```
starshift server exec [--servers <selection>] [--shell] [-i|--interactive] [-t|--tty] [--timeout <duration>] -- <command> [<argument>...]
```

| Option | Value | Default | Effect |
|---|---|---|---|
| `--servers` | Selection | HST-008 | The servers to run on |
| `--shell` | none | off | A shell on the server interprets the command: exactly one argument follows `--` and is given to `sh -c` as one string |
| `-i`, `--interactive` | none | off | Standard input of `starshift` is passed to the command. One server only |
| `-t`, `--tty` | none | off | The command runs with a terminal. One server only; needs a terminal on the operator machine and an SSH service that allocates one, for which a restricted key needs the `pty` permission ([16-security.md](16-security.md), SEC-007) |
| `--timeout` | Duration | No limit | The session is closed when the command has not ended after this time |

| Outcome | Exit class |
|---|---|
| The command ended with status 0 on every server | 0 |
| The command ended with another status on a server, or could not be started | 1 |
| A server could not be reached, or the server refused the terminal that `--tty` asks for | 4 |
| The connection was lost or the timeout expired while the command ran, so that its outcome is not known | 5 |
| No command, a selection that HST-008 refuses, or `--shell` with more than one argument | 2 |

When servers end with different outcomes, the exit class is the first of 5 and 1 that applies to any server. Class 4 is the class of a command that was started on no server; where the command was started on one server and another could not be reached, the exit class is 5.

### HST-051 `server shell`
**Tier:** Release 1
`starshift server shell` shall open an interactive login shell on exactly one server (HST-008), with a terminal allocated for the session. It needs a terminal on standard input and standard output. The session uses the same route, identity, verification of host identity and enforced options as every other connection of `starshift`: a server that is refused for its host identity is refused here, an identity from a secret is used here, and no agent is forwarded. The command takes no lock, is not stopped by a freeze, uses no engine and is recorded in the audit log like `server exec`; what is changed in the session counts as drift.

```
starshift server shell [--servers <selection>]
```

| Outcome | Exit class |
|---|---|
| The session was established and ended when the remote shell ended, whatever its status | 0 |
| The connection was lost during the session | 1 |
| The session could not be established: the server could not be reached, authentication failed, the host identity was refused or the server refused the terminal | 4 |
| No terminal, or a selection that does not resolve to one server | 2 |

## 10. Diagnostics

### HST-052 Diagnostics for connection and engine failures
**Tier:** Core
Every failure to reach a server or its engine shall be reported with one of the diagnostics below. Each has exit class 4 when it stops a command that changes servers before it has changed any, and `ssh.connection_lost` has 5 under HST-041; commands that only read or check state their own class for such a server. Each diagnostic holds the parts of the second table in the members of the structured error ([15-cli-and-output.md](15-cli-and-output.md), CLI-030): the identifier is its code, the server is in its scope, the observation and the next action have members of their own, and the hop, the connection values, the profile and the causes are stated in the sentence of its cause. It never contains private key material, the value of a secret or a passphrase; fingerprints of public keys, addresses and account names are no secrets and are shown.

| Identifier | Condition |
|---|---|
| `ssh.client_missing` | No `ssh` program on the operator machine |
| `ssh.client_unsupported` | The client is not OpenSSH or is older than 8.9 |
| `ssh.control_socket` | The control socket could not be created |
| `ssh.name_unresolved` | The name does not exist |
| `ssh.name_temporary` | Name resolution failed temporarily on every attempt |
| `ssh.refused` | The connection was refused on every attempt |
| `ssh.timeout` | The connection timed out on every attempt, or authentication on a hop did not end within its limit (HST-038) |
| `ssh.closed_early` | The other side closed the connection before identification on every attempt, as HST-040 tells it |
| `ssh.unreachable` | No route, or the address family is not available on the operator machine |
| `ssh.forwarding_denied` | A jump server refused to relay the connection |
| `ssh.host_key_unknown` | HST-025 |
| `ssh.host_key_changed` | HST-026 |
| `ssh.host_key_revoked` | A trust source marks the presented key as revoked |
| `ssh.implicit_root` | The effective account of a hop is `root`, and the configuration does not name `root` for it (HST-005) |
| `ssh.authentication` | The hop accepted none of the offered identities, or none could be offered |
| `ssh.identity_unusable` | The identity of HST-020 is unreadable, is no private key, needs a passphrase that cannot be asked for, or is not opened by the passphrase of `identity.passphrase_secret` (HST-054) |
| `ssh.identity_conflict` | Another configuration file adds an identity file or a certificate file for a hop with an explicit `identity` (HST-020) |
| `ssh.session_limit` | The server refused a session within the limit of HST-039 |
| `ssh.unexpected_output` | A session produced output that is not part of the expected exchange (HST-032) |
| `ssh.connection_lost` | An established connection ended |
| `ssh.unclassified` | Any other failure of the `ssh` program |
| `platform.tools`, `state.directory` | HST-037 |
| `docker.engine` | The `docker` program was not found on the server, the engine does not answer on its socket, or the account may not use the Docker socket; the diagnostic states which |
| `docker.local` | The engine that answers is not the engine of the server (HST-032) |
| `docker.version`, `docker.mode`, `docker.cgroup`, `docker.security`, `docker.swarm` | HST-033 |
| `docker.identity` | The engine identity differs from the record (HST-034), or two servers of the invocation report the same identity (HST-035); the diagnostic states which |

| Part of every diagnostic | Content |
|---|---|
| Identifier | As above |
| Place | The server name and the hop concerned: the server itself or a jump server, with its position in the route |
| Connection values | The address, the port and the account that were used, and for each whether it came from the project configuration, from the SSH configuration of the operator or from a default |
| Profile | The profile in use |
| Observation | What was observed, in one sentence |
| Causes | The likely causes, most likely first |
| Next action | As a command where one exists |
| Client text | At verbose level, the text that OpenSSH printed for the failed attempt |

### HST-053 Output of the OpenSSH client
**Tier:** Release 1
The output of the OpenSSH client shall reach a user only through the logging of `starshift` ([15-cli-and-output.md](15-cli-and-output.md), CLI-025, CLI-035): its lines carry the server name and the hop, pass through redaction (CLI-026), and are never mixed into standard output or into the output of a command run on a server. Lines of the client level `ERROR` are logged by default and of `DEBUG1` when debug logging of `starshift` is on; the variable `STARSHIFT_SSH_LOG_LEVEL` sets the level to `ERROR`, `VERBOSE`, `DEBUG1`, `DEBUG2` or `DEBUG3`, and another value is a usage error (exit class 2). The level governs what is logged, not what `starshift` collects: key types, fingerprints, trust sources and authentication methods in the diagnostics of HST-052 and the items of HST-044 are complete at every level. The debug log also records, for each server, the profile, the content of the generated configuration file, each script run (HST-036) and each retry (HST-040).
