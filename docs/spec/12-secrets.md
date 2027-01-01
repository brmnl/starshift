# 12. Secrets

This document defines how secrets are declared, resolved on the operator machine and delivered to containers and other consumers, what remains on a server, how a changed value is applied, how values are kept out of output, and the command `secrets check`. The keys of registries and builds are in [03-build-and-images.md](03-build-and-images.md), SSH identities in [02-servers-and-ssh.md](02-servers-and-ssh.md), the material of the ingress in [07-tls-and-request-handling.md](07-tls-and-request-handling.md), hook entries in [13-hooks.md](13-hooks.md), and the rules for all declared commands in [16-security.md](16-security.md).

## 1. Declaring secrets

### SCT-001 The `secrets` key
**Tier:** Core
The top-level key `secrets` shall be a map from secret name to definition, and each definition shall name exactly one source: `command`, `environment` or `file`. A name matches `^[A-Za-z_][A-Za-z0-9_]*$`, has at most 64 characters and does not begin with `STARSHIFT_`. No source, more than one source, an unknown key, a key that does not apply to the source or a value that is not allowed makes the configuration invalid (exit class 3); the message names the secret and the key. A definition in an environment replaces the project-level definition of the same name as a whole: keys are not combined, and no environment falls back to another.

| Key | Type | Default | Allowed values | Applies to |
|---|---|---|---|---|
| `command` | string | none | Non-empty command string (SCT-004) | Source |
| `environment` | string | none | Name of an environment variable of the operator machine, matching `^[A-Za-z_][A-Za-z0-9_]*$` (SCT-002) | Source |
| `file` | string | none | Path of a file on the operator machine (SCT-003) | Source |
| `format` | string | `text` | `text`, `binary`, `json`; `binary` is not allowed with `environment` (SCT-006) | All sources |
| `field` | string | none | JSON Pointer; required with `format: json`, not allowed otherwise (SCT-007) | All sources |
| `decode` | string | none | `base64` (SCT-006) | All sources |
| `timeout` | duration | `30s` | `1s` to `10m` | `command` |
| `pass_environment` | list of strings | empty | Variable names, or a prefix followed by `*` (SCT-005) | `command` |

The configuration never holds the value of a secret. A value written literally in the configuration, or inserted through a configuration variable, is not a secret: no rule of this document applies to it, release records store it as written, and only the display rule for sensitive names of [01-configuration.md](01-configuration.md) (CFG-045) hides it.

```yaml
secrets:
  db_user:
    command: secret-store get --format json myapp/production
    format: json
    field: /data/username
    pass_environment: [SECRET_STORE_TOKEN, "AWS_*"]
  api_key:
    environment: MYAPP_API_KEY
  client_bundle:
    file: ./certs/client.p12
    format: binary
```

### SCT-002 Source `environment`
**Tier:** Core
A secret with the source `environment` shall take the value of the named environment variable of the `starshift` process at the time the secret is resolved, unchanged: no character is added or removed. A variable that is not set is the error `secret.source_missing`; a variable set to the empty string is the error `secret.empty`.

### SCT-003 Source `file`
**Tier:** Core
A secret with the source `file` shall take its value from the named file on the operator machine at the time the secret is resolved, under the rules of the table.

| Condition | Result |
|---|---|
| Relative path | Resolved against the folder of the configuration file; it shall stay inside the project root ([01-configuration.md](01-configuration.md), CFG-038) |
| Absolute path, or a leading `~/` | Permitted; `~/` is replaced by the home directory of the user running `starshift`. No other expansion takes place |
| The path does not refer to a regular file, directly or through symbolic links (a directory, device, socket or named pipe) | `secret.source_invalid` |
| The permission bits grant any access to the group or to others | `secret.file_permissions`; the message states the mode found and the command that corrects it |
| The file is larger than 1 MiB | `secret.too_large` |
| The file does not exist or cannot be read | `secret.source_missing` |

### SCT-004 Source `command`
**Tier:** Core
A secret with the source `command` shall take its value from the standard output of a command that `starshift` runs on the operator machine as the table states. The command has no terminal and no input, so it cannot ask a question and shall be set up for non-interactive use, for example with a token passed through `pass_environment`. A secret command is a declared command ([16-security.md](16-security.md), SEC-011): it runs with the privileges of the user who runs `starshift`, without a question about it.
Why: the standard error of a failing command can hold the value it could not deliver, or the credential it used.

| Aspect | Behaviour |
|---|---|
| Shell | The shell is always `/bin/sh`, whatever `SHELL` names, started as `/bin/sh -c -- <string>`: the string is the one operand after `--`, unchanged, so that a string which begins with `-` is a command and never an option of the shell ([16-security.md](16-security.md), SEC-016). `starshift` adds no shell option and expands nothing; the variable substitution of [01-configuration.md](01-configuration.md) (CFG-017) is not applied to `command` |
| Working directory | The folder of the configuration file |
| Standard input | `/dev/null` |
| Terminal | None: a new session and an own process group |
| Environment | SCT-005 |
| Standard output | Held in memory as the value. Never displayed and never written to a log, at any verbosity. More than 1 MiB is `secret.too_large`. The output is complete at its end of file, as for a command substitution of a shell: a process that the command leaves behind and that holds the output open keeps the command running until its timeout, and one that does not hold it is left running and is not ended |
| Standard error | Discarded: neither displayed nor written to a log, at any verbosity, also when the command fails. Only `secrets check --show-command-output` shows it (SCT-031) |
| Exit status | A status other than 0, and a command that cannot be started, are `secret.command_failed` |
| Timeout | `timeout`. At its end the process group receives SIGTERM, and SIGKILL `5s` later if it still exists; what was captured is discarded; the error is `secret.command_timeout`, which is final for the invocation. The resolution returns only when the process group is gone. A command that a signal to `starshift` or the limit of `--timeout` ended counts as not read. For an `on-failure` or `finally` entry the limit of those hook points can end the command earlier ([13-hooks.md](13-hooks.md), HKS-013, HKS-014); the message names the limit that applied |
| Concurrency | One command at a time, in the order of the secrets in the configuration |

### SCT-005 Environment of a secret command
**Tier:** Core
A secret command shall receive only the variables of the table: it inherits nothing else from the `starshift` process and never receives the value of another secret. An element of `pass_environment` is a variable name matching `^[A-Za-z_][A-Za-z0-9_]*$`, or such a name followed by `*`, which selects every variable whose name begins with it; a bare `*` and a name beginning with `STARSHIFT_` make the configuration invalid (exit class 3). A prefix selection never selects a variable whose name begins with `STARSHIFT_`, also where the prefix covers such names, as `STAR*` does: a secret command receives of these names only the variables of the table, with the values that `starshift` sets. A variable that a defined secret names as its source `environment` is never passed to a secret command: it is left out of the variables of the first row, and an element of `pass_environment` that is its name, or a prefix selection that covers its name, makes the configuration invalid (exit class 3); the message names both secrets and the variable. An invocation of `starshift` that a secret command starts is a nested invocation and is restricted as [13-hooks.md](13-hooks.md) (HKS-021) defines.

| Variables | Value |
|---|---|
| `PATH`, `HOME`, `USER`, `LOGNAME`, `SHELL`, `LANG`, `LC_ALL`, `LC_CTYPE`, `TZ`, `TMPDIR`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR`, `CI` | That of the `starshift` process, each only if set and not the source of a defined secret |
| `STARSHIFT_PROJECT`, `STARSHIFT_ENVIRONMENT` | Project name and environment name |
| `STARSHIFT_HOOK`, `STARSHIFT_OPERATION_ID` | `STARSHIFT_HOOK=secret` and the identifier of the invocation: the marks of a nested invocation |
| Those selected by `pass_environment` | That of the `starshift` process, each only if set |

### SCT-006 Values and formats
**Tier:** Core
The value of a secret is a sequence of bytes. `starshift` shall keep it exact from the source to the consumer apart from the processing of the table, and shall never alter a value to make it fit a consumer. With `decode: base64` the result of that processing is decoded as base64 in the standard alphabet with padding, and the decoded bytes are the value; line feeds and carriage returns in the content are passed over, as in the output of programs that wrap base64, and content that is otherwise not valid base64, missing padding included, is `secret.value_invalid`. The limit of 1 MiB applies to the content of a `file` and to the output of a `command`; for the source `environment` it applies to a JSON document (SCT-007), and a text from a variable has the limit of the operating system only. A value of zero bytes after processing is `secret.empty`.

| `format` | Processing |
|---|---|
| `text` | The content shall be valid UTF-8 without a NUL byte; otherwise `secret.value_invalid`, with a message that suggests `format: binary`. For the sources `command` and `file`, exactly one trailing line ending (a line feed, or a carriage return and a line feed) is removed if present; a second one is kept and nothing else is trimmed. For the source `environment` nothing is removed |
| `binary` | The exact content: nothing is removed and nothing is checked |
| `json` | SCT-007 |

### SCT-007 JSON content and field selection
**Tier:** Release 1
With `format: json` the content of the source shall be one JSON document in UTF-8 of at most 1 MiB, and `field`, a JSON Pointer as RFC 6901 defines it, shall select a JSON string from it. The value is that string after JSON unescaping, with nothing trimmed; `decode: base64` applies to it. No other query language is offered: other content is adapted inside the `command` string.

| Condition | Error |
|---|---|
| The content is not valid JSON, or an object repeats a key at any depth | `secret.value_invalid` |
| The pointer selects nothing | `secret.field_missing` |
| The pointer selects a number, boolean, object, array or null | `secret.field_not_string` |

### SCT-008 One read for several secrets
**Tier:** Release 1
Within one invocation, sources with identical declarations shall be read once, and every secret with that declaration takes its value from the one result, each through its own `field`. Two `command` sources are identical when their `command` strings, `pass_environment` lists and `timeout` values are equal, where an absent `timeout` equals `30s`; two `file` sources when they resolve to the same path. A failure of a shared read is reported once and applies to every needed secret that uses it.

## 2. References and scope

### SCT-009 Where a secret may be referred to
**Tier:** Core
A secret shall be referred to by the map `{ secret: <name> }`, or by its bare name where the table says "name", and only in the places of the table. A reference in any other place, such as a label, a build argument, the plain environment of a build, an image name, a container command or any setting that is recorded as part of a release, and a reference to a secret that is not defined, make the configuration invalid (exit class 3); the message names the place.

| Consumer | Place of the reference | How the value arrives | Defined in |
|---|---|---|---|
| Service or task, environment variable | `environment` and `server_environment`: `NAME: { secret: <name> }` | SCT-016 | This document |
| Service or task, file | Entry of its `secrets` list: name or map | SCT-017, SCT-018 | This document |
| Command of `run` or `exec` | Option `--env-from-secret` | Environment variable | [10-tasks-and-commands.md](10-tasks-and-commands.md) (TSK-028) |
| Hook entry, `pre_update` entry | `secrets` list of the entry: names | Environment variable named as the secret | [13-hooks.md](13-hooks.md) (HKS-008), [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md) (DAT-015) |
| Registry credentials | `username` and `password` under `registry`, `registry.pull` and `registry.additional.<address>` | SCT-022 | [03-build-and-images.md](03-build-and-images.md) (IMG-002, IMG-003) |
| Build secret | `build.secrets`, at the top level and in a service: names | Secret mount of the build, never a build argument | [03-build-and-images.md](03-build-and-images.md) (IMG-014) |
| SSH identity | `identity.secret`, `identity.certificate_secret` and `identity.passphrase_secret` of a server: names | Held in memory; no key file is written, and a passphrase reaches OpenSSH through the helper of HST-054 | [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-021, HST-054) |
| Supplied TLS certificate and key | `tls.certificate` and `tls.key` of a route | File in the storage of the ingress | [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-009, TLS-011) |
| Password hash for basic authentication | `basic_auth[].password_hash` of a route: `{ secret: <name> }`, the only form that the key accepts | File in the storage of the ingress | [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-019, TLS-011) |
| Credentials of a DNS provider | Values of `ingress.acme.dns.arguments` and `ingress.acme.dns.options` | File in the storage of the ingress | [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-008, TLS-011) |

### SCT-010 Scope of a secret
**Tier:** Core
A consumer shall receive only the secrets it refers to: no service, task, hook, build or command receives all secrets, and none receives a secret because another consumer refers to it. [13-hooks.md](13-hooks.md) (HKS-008) states which secrets a hook entry receives, including those of the base service of an entry with `in: release`. A defined secret that nothing refers to is delivered nowhere, and `config validate` reports it as a warning, not an error. The same holds for servers: a server receives a secret only when the configuration on the operator machine gives that secret to a consumer on that server, and nothing that is read from a server widens this (SCT-026).

## 3. Resolution

### SCT-011 Resolution on need, once per invocation
**Tier:** Core
`starshift` shall resolve a secret only when the running command has a consumer that needs it, and at most once per invocation: the value is held in memory only, every consumer receives the same value, and the source is not read again, also when it would by then return something else. For a secret that is not needed, such as one of a service or server that is not targeted, of a hook point that the command does not run or of a hook entry that is skipped, no command runs, no file is read and no variable is examined.

### SCT-012 What a command resolves
**Tier:** Core
A command shall resolve the secrets that its own actions consume, and no others.

| Command | Resolves |
|---|---|
| The static commands and the help of every command ([00-overview.md](00-overview.md), section 9), and `deploy --dry-run --offline` ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-042) | Nothing. A reference is displayed as a reference, for example `{ secret: db_password }`, and validation does not check that a value is present |
| A command that only observes servers, such as `status`, `logs`, `releases`, `audit`, `server check`, `doctor` and `deploy --dry-run` | At most the secrets that supply the SSH identities of the targeted servers |
| A command that changes a server | In addition, exactly the secrets that the change delivers or uses |
| `service start`, `service restart`, `recover --resume`, `recover --abort` | The secrets of every container they create (SCT-026) |
| `ingress setup` | The server-level secret material of the ingress, such as the credentials of a DNS provider, on every run ([06-ingress.md](06-ingress.md), ING-041) |
| `ingress setup --certificates` | The certificate and key secrets of the routes it refreshes ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-010) |
| `secrets check` | The selected secrets (SCT-031) |

### SCT-013 Time of resolution
**Tier:** Core
Every secret that an operation needs shall be resolved, and found valid for its consumers, before the first action that depends on it, at the time the table states. A failure with exit class 4 ends the command at that point and reports every secret of the row that failed, not only the first: no container was created, replaced or stopped, no traffic was switched, and the lock, if taken, is released. Resolution for `on-failure` and `finally` entries counts against the time limit of those hook points and ends with it ([13-hooks.md](13-hooks.md), HKS-013, HKS-014).

| Secrets | Resolved | A failure |
|---|---|---|
| SSH identities | Before the first connection to a server that uses the identity | Exit class 4 |
| Build secrets, registry credentials that the build or the push uses, secrets of `pre-build` and `post-build` entries | After the validate phase, before the first `pre-build` entry runs | Exit class 4 |
| Registry credentials that a server uses | When first needed: before the lock phase where a version is resolved to digests ([03-build-and-images.md](03-build-and-images.md), IMG-028), otherwise in the preflight phase, before the first pull that needs them | Exit class 4 |
| Secrets of every service and task container that the operation will create; supplied TLS certificates and keys; password hashes of routes; secrets of the entries at `pre-deploy`, `pre-switch`, `pre-batch`, `post-batch` and `post-deploy`, the last also when nothing has to change; secrets of the `pre_update` entries of a stateful service that the operation will update | In the preflight phase | Exit class 4 |
| What a command other than a deployment delivers or uses: the material of `ingress setup` and `ingress setup --certificates`, and the secrets of a container that `service start`, `service restart`, `service update`, `recover` or `run` creates | Before the first change that the command makes on a server | Exit class 4 |
| Secrets of `on-failure` and `finally` entries | When the hook point is about to run, unless already resolved | Fails that entry only, as a warning ([13-hooks.md](13-hooks.md), HKS-013); the command is never refused or failed by it |

### SCT-014 Resolution errors
**Tier:** Core
Each failure to resolve a secret shall be reported, in the terminal output and in the JSON result ([15-cli-and-output.md](15-cli-and-output.md), CLI-023), with one code of the table; as the error of a command each code has exit class 4 (CLI-031). The message shall name the secret, the kind of source and the source itself (variable name, file path or command string); for a command that failed it gives the exit status and names `secrets check --show-command-output`, and for one that timed out the timeout that applied. It shall never contain the value, a part of the content that was read, or any output of the command.

| Code | Meaning |
|---|---|
| `secret.source_missing` | The environment variable is not set, or the file does not exist or cannot be read |
| `secret.source_invalid` | The path does not refer to a regular file, or a relative path leaves the project root when it is resolved, through a symbolic link ([01-configuration.md](01-configuration.md), CFG-038) |
| `secret.file_permissions` | The file is accessible to the group or to others |
| `secret.command_failed` | The command ended with a status other than 0, or could not be started |
| `secret.command_timeout` | The command did not end within its timeout |
| `secret.too_large` | The content exceeds 1 MiB |
| `secret.value_invalid` | The content does not satisfy its `format` or `decode` setting |
| `secret.field_missing` | The JSON Pointer selects nothing |
| `secret.field_not_string` | The JSON Pointer selects something other than a string |
| `secret.empty` | The value has zero bytes |
| `secret.not_deliverable` | The value cannot be delivered in the form that a consumer declares (SCT-016), or is no passphrase that can be passed to OpenSSH ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-054) |

### SCT-015 Sources come from the local configuration only
**Tier:** Core
`starshift` shall take the definition of every secret source from the configuration on the operator machine. Nothing read from a server, a release record included, shall supply a command to run, a file path to read or the name of an environment variable to read on the operator machine.

## 4. Delivery

### SCT-016 Secret as an environment variable
**Tier:** Core
In the `environment` or `server_environment` map of a service or task, `{ secret: <name> }` shall give the container the value of that secret in the variable named by the key, whatever the name of the secret, set when the container is created. The value is delivered unchanged, line feeds included, and passes through no command line, environment file or file on the server outside the storage of Docker. A value that does not meet the conditions of the table is `secret.not_deliverable`, with the suggestion to deliver it as a file. The conditions belong to the consumer, so the check is made for each consumer of a resolved value, before the container is created or the entry runs and at the time that SCT-013 states for the consumer; a reference in these maps to a secret with `format: binary` makes the configuration invalid (exit class 3).

| Consumer that receives the value through its environment | Conditions |
|---|---|
| Container of a service or task, also through `--env-from-secret` | Valid UTF-8, no NUL byte, at most 64 KiB |
| Hook entry and `pre_update` entry ([13-hooks.md](13-hooks.md), HKS-008) | Valid UTF-8, no NUL byte, at most 64 KiB |
| Build, for a build secret | The limits of [03-build-and-images.md](03-build-and-images.md) (IMG-014) |

### SCT-017 The `secrets` list of a service or task
**Tier:** Core
The `secrets` key of a service or task shall be a list in which each entry gives the container the value of one secret as a file. An entry is a secret name, which equals a map with only `source`, or a map with the keys of the table. A value that is not allowed makes the configuration invalid (exit class 3).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `source` | string | required | Name of a defined secret |
| `target` | string | The secret name | A file name without `/`, placed under `/run/secrets/`, or an absolute path. No path segment is `.` or `..`, and the path does not end with `/`. Two entries of one service do not have the same target path, and no target path lies at or below the container path of a volume, bind mount, temporary filesystem or provisioned file declared for the service ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-021, DAT-031; [08-services.md](08-services.md), SVC-040) |
| `mode` | string | `"0400"` | `"0400"`, `"0440"`, `"0444"` or `"0404"`, as a quoted string: read access only |

```yaml
services:
  web:
    environment:
      DATABASE_PASSWORD: { secret: db_password }
    secrets:
      - api_key                       # /run/secrets/api_key, mode 0400
      - source: signing_key
        target: /etc/myapp/signing.pem
        mode: "0440"
```

### SCT-018 Delivery as a file
**Tier:** Core
A secret listed in `secrets` shall be in the container, with the properties of the table, before the container is started: the container process never starts without its secret files. The file is part of the container. `starshift` shall place no secret file in a directory of the server, shall use no bind mount for one and shall keep none in the state directory.

| Property | Value |
|---|---|
| Path | `/run/secrets/<name>`, or the `target` of the entry |
| Content | The exact bytes of the value: nothing is added, removed or converted |
| Mode | `0400`, or the `mode` of the entry |
| Ownership | The user and group that the container runs as: the `user` setting of the service where set, otherwise the user of the image, otherwise root. Names are resolved against the user database of the image (`/etc/passwd` and `/etc/group`). A user without a group has the group of its account there, or the group 0 where a user number has no account, as the engine runs such a container. A user or group name that the user database does not hold fails the delivery as SCT-019 states |
| Directory `/run/secrets` | Created if absent, with the same ownership and mode `0500`; where a file in it grants read access to the group or to others, the directory grants read and search access to the same classes |
| Other parent directories | A missing parent directory of an absolute `target` is created with mode `0755` and owned by root; existing directories are left unchanged |

### SCT-019 Check of the destination, and failed delivery
**Tier:** Core
Before a secret file is copied into a created container (of a service, a task or a hook entry with `in: release`), `starshift` shall check the destination in that container: no component of the path is a symbolic link, and the destination lies at or inside no mount of the container, whether a volume, a bind mount, a temporary filesystem or a volume that only the image declares; the volume of SCT-020 is excepted. A component above the file that is no directory, and a destination that is a directory, are refused in the same way; a regular file of the image at the destination is replaced. When the check refuses or a copy fails, the container shall not be started and is removed, and the service has failed as [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-030) defines for a failed replacement; the message names the service, the secret, the destination, and the link with its target or the mount. A container that was created and never started is a leftover: it is never started later, and the run that removes it creates a new one with the values that run resolves. The mechanism is in [design.md](../design/design.md), section 4.3, rule R3.
Why: a symbolic link in an image could lead a secret into a volume, where it would outlive the container.

### SCT-020 Services with a read-only root filesystem
**Tier:** Release 1
For a service whose root filesystem is read-only ([08-services.md](08-services.md), SVC-040), `starshift` shall deliver the secret files into an anonymous volume at `/run/secrets` that belongs to the container, with the properties of SCT-018, and shall remove that volume whenever it removes the container. For such a service a `target` outside `/run/secrets` makes the configuration invalid (exit class 3).

### SCT-021 Survival across restart and reboot
**Tier:** Core
Secrets delivered to a container shall remain available to it for as long as the container exists, without `starshift`, the operator machine, a secret source or a registry being reachable. This covers a restart by the restart policy, a restart of the Docker daemon and a reboot of the server.

### SCT-022 Registry credentials
**Tier:** Core
Registry credentials that come from secrets shall be sent to a server with each request that needs them and stored nowhere on it: `starshift` runs no registry login on a server, writes no credential to a file there and leaves the Docker client configuration of every user unchanged ([03-build-and-images.md](03-build-and-images.md), IMG-031). On the operator machine, an action on a registry (IMG-030) uses the Docker login of the operator or, when the configuration declares credentials for that registry, a temporary Docker configuration directory: `starshift` shall create it in the runtime directory of the invocation ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-011) with mode `0700`, write the declared credentials into it, hand it to the programs that act on the registry, and remove it when the command ends, also after a failure or a signal; the Docker configuration of the operator is not changed. That directory is the one place where `starshift` writes a secret value to a file on the operator machine. A person who pulls by hand on a server therefore needs a login of their own; a container that restarts after a reboot needs none.

### SCT-023 What stays on a server
**Tier:** Core
`starshift` shall leave secret values on a server only in the places of the table, without encryption: whoever has root access or access to Docker on a server can read every secret of every project deployed there. Nothing else that `starshift` writes holds a value, a part of one or a digest of one: the state directory apart from its kept log tails, the labels and names of containers, networks and volumes, the generated configuration of the ingress and the names of the files delivered to it, which are random identifiers, hold at most the names of secrets and the form of delivery (variable name, target path, mode). The removal in the last column does not cover a copy that an application made, a backup of the data directory of Docker, an image made from a running container or an export of its filesystem. The user documentation shall contain the table and these limits.

| Material | Where it rests | Who can read it | Removed |
|---|---|---|---|
| Secret delivered as an environment variable | The configuration of the container, in the data directory of Docker | root; every user with access to Docker, through container inspection, which delivery as a file avoids; every process in the container | When the container is removed |
| The same, on a server whose Docker daemon runs in debug mode (SCT-024) | Also the log of the Docker daemon | Whoever can read that log | Not by `starshift` |
| Secret delivered as a file | The writable layer of the container or its anonymous volume, in the data directory of Docker | root; every user with access to Docker, by running a command in the container or copying from it; in the container, the users that the file mode permits | When the container is removed |
| Supplied TLS certificate and key, password hash of a route, credentials of a DNS provider | The storage of the ingress | root; every user with access to Docker | As [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-011) defines |
| A secret value that a container wrote to its output, in a kept log tail | A file of the state directory, which holds the lines as the container wrote them, without redaction ([14-operations.md](14-operations.md), OPR-028) | root; every user with access to Docker ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-003) | When the tail is deleted by the retention of OPR-028, in the finalise phase of a deployment or by `prune` |
| Registry credentials, SSH identities and their passphrases | Nowhere | Not applicable | Not applicable |

### SCT-024 Warning when the Docker daemon runs in debug mode
**Tier:** Release 1
When the preflight phase finds that the Docker daemon of a targeted server runs in debug mode, and the operation delivers at least one secret as an environment variable to that server, `starshift` shall print a warning that names the server and states that the log of the daemon then records the environment of new containers, secret values included. The operation continues. Delivery as a file causes no warning.

## 5. Changing a secret

### SCT-025 Applying a changed value
**Tier:** Core
A container shall keep the secret values it was created with for its whole life, and `starshift` stores nothing by which it could tell that a value has changed: a changed value reaches a consumer only as the table states. While the old and the new container of a service run side by side both values are in use, and the user documentation shall describe keeping both credentials valid until the old container is gone. When a new value keeps the new container from becoming ready, an overlapping replacement leaves the previous container serving with the previous value; a stop-first replacement and a stateful service are then without a serving container ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-016; [08-services.md](08-services.md), SVC-054; [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-017).

| Consumer | A changed value is applied by | Not by |
|---|---|---|
| Application service | `deploy --recreate` for the current version, and its completion after a failure on some servers ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-020); `service restart` and `service start` of a stopped service ([08-services.md](08-services.md), SVC-054, SVC-053) | A deployment without `--recreate` when the definition is unchanged; a restart by the restart policy or of the Docker daemon; a reboot |
| Stateful service | `service restart`, `service start` of a stopped service and `service update --recreate` ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-006, DAT-011) | An ordinary deployment, with or without `--recreate`; the restarts above |
| Certificate, key or password hash of a route | `deploy`; a certificate or key also by `ingress setup --certificates` ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-010) | |
| Server-level material of the ingress, such as the credentials of a DNS provider | `ingress setup`: the new value is compared with the delivered file on the server, and the plan states that credentials changed without showing a value ([06-ingress.md](06-ingress.md), ING-041; [ingress.md](../design/ingress.md), section 6) | A deployment |

### SCT-026 Containers created from a stored release use current values
**Tier:** Core
When `rollback`, `service start`, `service restart` or `recover` ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-023) creates a container from a stored record, `starshift` shall take the names of the secrets and the form of delivery from that record and resolve the values at that time through the sources of the local configuration. The password hash of a route that is restored from a record is resolved in the same way ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-019). No earlier value is restored: a rollback cannot bring back a credential that was revoked at its source, and the user documentation shall say so. A record that refers to a secret which the local configuration no longer defines refuses the command with exit class 4, for `rollback` by the checks of [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-039); the message names the secret, and no running service is touched.

A record is data of a server, and whoever controls that server can change it ([16-security.md](16-security.md), SEC-003). `starshift` shall therefore deliver a secret that a record names only where the configuration on the operator machine gives that secret to the same service on the same server, as the table states; the check is made before any secret is resolved for that server, and a refusal has exit class 4, names the server, the service and the secret, and touches no running service. In a deployment the check applies to the definition that a failed stop-first replacement returns to ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-016), which the newest release record of the server holds: where that definition names a secret that the configuration does not give to the service on that server, the deployment does not return to it. The plan states this before the confirmation for each such service and server, naming the secret, and the deployment goes ahead without resolving that secret for the server; if the new container then fails, the former definition is not started again and the service stays without a container, as REL-016 states. A rollback makes the check among those of REL-039, for every definition that it restores, with the code `secret.not_given`.
Why: a record that was changed on one server could otherwise name a secret of another service or of another server, such as a registry credential, and receive its value.

| The record of a service on a server names a secret | Behaviour |
|---|---|
| The local configuration declares the service, places it on that server and refers to the secret in its `environment`, in its `server_environment` for that server or in its `secrets` list | Delivered, in the form of delivery that the record states |
| The local configuration defines the secret and does not give it to that service on that server: the service is not declared, is not placed there, or does not refer to the secret | Refused |
| The local configuration does not define the secret | Refused, as the first paragraph states |

For the definition that a failed stop-first replacement of a deployment returns to, "Refused" in the last two rows means that the deployment does not return to that definition, and the deployment goes ahead.

## 6. Redaction and leak surfaces

### SCT-027 A secret value is never rendered
**Tier:** Core
Wherever `starshift` renders its own data, a secret value shall appear as the fixed text `[redacted]`: in terminal output, the JSON result, the operation log, error messages, plans, displayed configuration, release records and the audit log, at every verbosity. Structured output shall be built from data in which a secret value is a distinct type that can only be rendered as `[redacted]`, not by filtering text afterwards. A secret value without content is rendered in the same way, so that the text does not tell whether a value is present, and in YAML output the text stands in quotes, so that a reader takes it for a string.

### SCT-028 Filter for known values in relayed output
**Tier:** Core
All output that `starshift` relays from other programs shall pass through a filter that replaces every known form of a secret value with `[redacted]` before it is displayed or stored, at every verbosity, for every destination, the operation log included, and however the output is divided into reads or writes. Relayed output is that of hooks, of build and publishing tools, of commands run on servers and of containers, including a kept log tail where the output of a failure shows it, and the standard error that SCT-031 shows. The file of a kept log tail on a server is the one exception: it is stored as read, without the filter, and `logs <service> --kept` prints it as stored ([14-operations.md](14-operations.md), OPR-028, OPR-016); SCT-023 lists it. A value shorter than 6 bytes is not filtered in any form, and a line of a value that is shorter than 6 bytes is not filtered as a line; `starshift` warns once per such secret, by name. A value is known to the filter from the moment it is resolved: output that was relayed before is not looked at again. Forms that overlap in the output become one `[redacted]`, and forms that only touch become one each.
Why: replacing a very short value would damage unrelated output.

| Forms known for each secret resolved in the invocation | Detail |
|---|---|
| The value itself | |
| Its base64 encodings | In the standard and the URL-safe alphabet, each with and without padding |
| Its percent-encoded forms | Every byte other than a letter, a digit, `-`, `.`, `_` and `~` as `%` and two hexadecimal digits, with upper-case and with lower-case digits, and each of the two also with `+` for a space |
| Its forms as an escaped JSON string, for a value of valid UTF-8 | With the escapes that JSON requires, and in addition with `<`, `>`, `&`, U+2028 and U+2029 written as `\u003c`, `\u003e`, `\u0026`, `\u2028` and `\u2029`, as Docker writes them in its JSON output. Each of the two also with a backspace and a form feed written as `\u0008` and `\u000c`, as a Docker built with a Go before 1.22 writes them ([assumptions.md](../design/assumptions.md), F-1201) |
| Each line of a value that spans several lines | Without its line ending. A line that only frames a block of a key or certificate file, which begins with `-----BEGIN ` or `-----END ` and ends with `-----`, is not secret and is not a form |

| Limit | Rule |
|---|---|
| A short last line | The last line of a value, and the last line before a line that ends a block of a key file, is often the short rest of an encoded body. Such a line below 6 bytes is not filtered and causes no warning |
| A large value | For a value above `64KiB` the known forms are the value itself, its base64 encoding in the standard alphabet and each of its lines. The other forms are not prepared, because preparing every form of a value of `1MiB` takes hundreds of megabytes of memory in every invocation that resolves it |

### SCT-029 Limits of redaction
**Tier:** Core
Redaction is a safeguard against accidental disclosure and not a guarantee; the user documentation shall state the limits of the table.

| Not recognised or not filtered | Reason |
|---|---|
| A value in a form that SCT-028 does not list: a digest, another encoding, a change of case, or a value inside a longer encoded string. The last is recognised only where the encoding of the longer string happens to contain a known form, as base64 does when the value begins at a multiple of three bytes of the longer string | Only the listed forms are known |
| A value that a program splits across lines or truncates | The filter matches whole values and whole lines of a value |
| A value that the invocation did not resolve; `logs` resolves no secret and shows the output of applications unfiltered | Only values resolved in the invocation are known |
| Interactive sessions and raw output streams ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-014, TSK-023, TSK-027) | They are passed through unchanged |
| The standard error of a secret command, where `secrets check --show-command-output` shows it | It can hold a value that was never resolved; it is filtered only for values already resolved |
| A hook or secret command that is written to disclose a value | Declared commands run with the privileges of the user |

### SCT-030 Places where a secret value never appears
**Tier:** Core
`starshift` shall keep every secret value out of the places of the table.

| Place | Rule |
|---|---|
| Command-line arguments | No argument of a process that `starshift` starts, on the operator machine or on a server, contains a secret value. Values travel inside the SSH connection, in the environment of the one process that consumes them, or on standard input; the passphrase of an SSH key travels over the socket and the pipe of [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-054) |
| Command echoes | A command that `starshift` prints before running it contains no secret value |
| Environment of other processes | A process started by `starshift` receives a secret in its environment only if it is the declared consumer |
| Files on the operator machine | `starshift` writes no secret value to any file, temporary files included, except the directory of SCT-022 |
| Core dumps | `starshift` disables core dumps for its own process: at its start, before it reads its configuration, it sets the limit of the size of a core file to 0, the soft and the hard limit, and the programs it starts inherit that limit. Where the system hands core dumps to a program, that program decides whether it honours the limit ([assumptions.md](../design/assumptions.md), F-1200) |
| Images | A build secret reaches the build only as a secret mount, never as a build argument or a file of the build context, so the delivery puts it into no layer, history or provenance of an image. What the build instructions do with a mounted secret is the responsibility of the project and is not detected ([03-build-and-images.md](03-build-and-images.md), IMG-014) |
| Servers | Only as SCT-023 states |

## 7. Checking secrets

### SCT-031 `secrets check`
**Tier:** Release 1
`starshift secrets check [<secret>...] [--show-command-output]` shall resolve the selected secrets through their sources, check each value against every consumer that refers to it, and report the result of each without printing a value, its length or a digest of it. It contacts no server, takes no lock, runs no hook, changes nothing, and does not verify that a credential is accepted where it is used.
Why: `--show-command-output` is refused without a terminal so that the text cannot reach the log of a CI system.

| Aspect | Behaviour |
|---|---|
| Arguments | Secret names. Without one, every secret defined for the selected environment is checked, also one that nothing refers to |
| Options | The global options of [15-cli-and-output.md](15-cli-and-output.md) (CLI-006), with the selection of the environment and of the output format; `--show-command-output`, default off |
| `--show-command-output` | The standard error of every secret command that fails or times out, up to 64 KiB for each, is printed to standard error after the message of that secret, through the filter of SCT-028 and to the terminal only: not to the operation log, the JSON result or a file. The standard output of a secret command is never shown |
| Output | One row per secret: name, kind of source, status (`ok` or the code of SCT-014), and the consumers that refer to it with their form of delivery, or `(none)`. The message of SCT-014 follows for each failed secret |
| JSON result | For each secret `name`, `source`, `status`, `error`, `message` and `used_by` |

```
SECRET       SOURCE       STATUS                 USED BY
db_password  command      ok                     web (environment DATABASE_PASSWORD), worker (environment DB_PASS)
api_key      environment  secret.source_missing  web (file /run/secrets/api_key)

api_key: environment variable MYAPP_API_KEY is not set
```

| Outcome | Exit class |
|---|---|
| Every selected secret resolved and is deliverable | 0 |
| At least one selected secret failed | 7 |
| A name that is not defined, or another usage error | 2 |
| Invalid configuration | 3 |
| `--show-command-output` was given and standard error is not a terminal, in which case no source is read | 4 |

## 8. Boundaries

### SCT-032 What is not offered
**Tier:** Core
`starshift` shall offer none of the items of the table.

| Not offered | Consequence |
|---|---|
| Printing a resolved value | No command, option, output format or verbosity prints a secret value |
| A cache of values | No value is kept between invocations, on the operator machine or anywhere else |
| Encryption at rest | `starshift` encrypts no secret on a server and keeps no encrypted store; that is the task of the program that `command` runs |
| Adapters for particular secret managers | `starshift` has no knowledge of any product; every product is reached through `command` |
| Sessions and logins | `starshift` signs in to no secret manager, renews no token and asks for no password |
| Changes at the source | `starshift` creates, rotates, revokes, restores and deletes no credential |

### SCT-033 Documented examples of secret sources
**Tier:** Release 1
The user documentation shall contain worked examples of `command` sources for at least four kinds of source: a password manager with a service account token, a self-hosted secret store with a token, a file encrypted for a local key, and the secret service of a cloud provider. Each shows non-interactive use, its `pass_environment` entries, the handling of a trailing line ending and, where the program prints JSON, one command that supplies several secrets. Automated tests of the project shall exercise each example, against the real program where it can run in a test and otherwise against a stand-in with output of the documented shape.
