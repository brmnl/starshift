# Engine design

How `starshift` changes a server. Locks: [locking.md](locking.md). Ingress: [ingress.md](ingress.md). External facts are cited as `F-nnn` from [assumptions.md](assumptions.md).

**Principle.** Every changing command converges a server towards a wanted state from what it observes. Nothing records how far a run came. A command run after an interruption starts with the observation and continues from whatever is there.

## 1. Components and trust boundaries

| Component | Trusted for | Not trusted for |
|---|---|---|
| `starshift` process, hooks, secret commands (operator machine) | Plan, order of requests, secrets in memory | Surviving, or reporting an outcome after an interruption |
| SSH connection | Authenticity, integrity | Staying up |
| Server account | Everything: the Docker socket gives root-level privileges (F-137) | Nothing is withheld |
| Docker daemon | The cited behaviour | Durability of an acknowledgement across a power failure; a time bound for an unanswered request |
| Ingress container | Loading a configuration as a whole or not at all (F-687, F-619); through the switch module, admitting every request to one container and counting it until it has ended (F-901) | Refusing a late reload; remembering the counts across a restart |
| Service, task and hook containers | Nothing | Access to the state directory or the Docker socket |
| State directory | The only memory outside Docker | Content written without the check of [locking.md](locking.md), section 5 |

**Implementation.** `starshift` is written in Go and built with CGO disabled. It connects with the system OpenSSH client (section 2). It speaks the Docker Engine API through the official Go client of the Moby project, over the engine stream of the SSH connection (section 2, item 4). Its command line is built with cobra. The credential of the local registry reaches the registry as a bcrypt hash made by `golang.org/x/crypto/bcrypt`: the registry accepts bcrypt only (F-1100), the standard library holds none, the module is maintained by the Go team, and the project writes no cryptography of its own ([decision 0025](../decisions/0025-x-crypto-for-the-credential-of-the-local-registry.md)). It has at most eight direct runtime dependencies; with this one it has six. The release pipeline builds the `.deb` and `.rpm` packages with nFPM, version 2.49.2 ([17-distribution-and-compatibility.md](../spec/17-distribution-and-compatibility.md), DST-013, DST-042): the released binary for Linux, checked against the checksums of its release in `tools/nfpm-checksums.txt`, as cosign is pinned in the Makefile. It is a tool of the pipeline, no dependency of the program.

## 2. Transport

1. `starshift` runs the system `ssh` with a generated configuration file given with `-F`, one file for each server, so that OpenSSH reads no other file by itself (F-008) and two servers at one address keep their own values (HST-011), and with eight enforced `-o` options, which win for every single-valued option (F-481) and are the ones that HST-012 marks: `StrictHostKeyChecking=yes` (F-013), `UpdateHostKeys=no` (F-014), `CheckHostIP=no` (F-010), `PreferredAuthentications=publickey` (F-482), `PubkeyAuthentication=yes` (F-483), `ClearAllForwardings=yes` (F-001), `PermitLocalCommand=no` (F-036), and `BatchMode=yes` (F-484) only when no terminal is attached or interaction is disabled, so that passphrase and hardware-key prompts work at a terminal. With the operator profile the generated file includes the SSH configuration of the operator and the system-wide one; with the isolated profile it includes neither.
2. `SendEnv` cannot be cleared from the command line (F-488), so the client is started with a minimal environment, from which nothing else can be sent (F-489): `PATH`, `HOME`, `USER` and `LOGNAME`, `SSH_AUTH_SOCK` only where an agent is used, `TERM` only where a terminal is allocated, and no locale variable (HST-013).
3. Host-key records: a direct connection keeps the ordinary lookup by host name and port. A connection through jump servers sets `HostKeyAlias` to a route identifier formed from the jump chain and the host and port, written with lower-case letters, digits, `.`, `-` and `_` only; the key is then looked up and stored under the alias in place of host name and port (F-707, F-708, F-710), so that one address behind two routes has two records. A jump server is checked by its own `ssh` process, which takes its options from the generated file and not from the command line (F-715, F-716, F-2900). The file of a server behind jump servers therefore holds a section for each hop with its trust sources, and the client is started in the runtime directory with a relative `-F`, because OpenSSH passes that path through a shell. The log of the processes of the jump servers, which follows the route (F-2903), tells which hop failed and when its time limits begin; it never decides whether a hop is trusted. The enforced options in full, `ForwardAgent=no` among them, the generated file and the host-key records are owned by `docs/spec/02-servers-and-ssh.md`.
4. One multiplexed connection per server. Every remote command is a session under the login shell (F-040); at most 8 of the 10 sessions allowed by default (F-041) are used.

| Session | Remote command | Use |
|---|---|---|
| Lock session | The constant command `bash --noprofile --norc -s`, which reads no start-up file; the constant text of the script, then its parameters, on standard input | Holds one kernel lock ([locking.md](locking.md), section 3) |
| Engine stream | The constant command `env -u DOCKER_HOST -u DOCKER_CONTEXT -u DOCKER_TLS -u DOCKER_TLS_VERIFY -u DOCKER_CERT_PATH -u DOCKER_CONFIG -u DOCKER_API_VERSION docker --host unix:///var/run/docker.sock system dial-stdio` (F-105, F-102, F-106, F-107) | Engine API requests; a streamed request takes over its connection (F-111) |
| Fixed script | The constant command of the lock session; the constant text of the script, then every value, on standard input | Every change of a file in the state directory, and every reading of it (section 3.5; [locking.md](locking.md), sections 5 and 12) |

5. Before the first changing request, `starshift` compares the `ID` of `GET /info` (F-112) with `engine_id` in `VERSION` and requires Docker Engine 29.8.2 or later.
6. A deployment without a registry uses one reverse forwarding, from the loopback address of the server to the registry on the operator machine. It is the only forwarding `starshift` ever creates. The connection is opened with `ClearAllForwardings=yes`. The forwarding is added by a control command that reads no configuration file (F-007) and so requests this forwarding and no other (F-003), which the master accepts whatever its own options say (F-004): `ssh -F none -S <control path> -O forward -R 127.0.0.1:<port>:127.0.0.1:<port> -- <host>` (F-507), with `--` before the destination as on every `ssh` command line (HST-011). The explicit address binds the loopback address only, unless the SSH server sets `GatewayPorts yes`, which binds the wildcard address whatever the client asked for (F-503). The local registry therefore serves no image data through a forwarding before the listener address on the server has been verified to be loopback. If the listener has any other address, the forwarding is cancelled at once and the deployment is refused (exit class 4); the sequence is owned by `docs/spec/03-build-and-images.md`. A forwarding is removed with `-O cancel` (F-507).
7. Every request has a deadline. What the daemon does when the client is gone:

| Request | Daemon | Consequence |
|---|---|---|
| Create, start | Indeterminate (F-514, F-513) | The container may exist or run: a leftover (section 4.2) |
| Kill, policy update, remove | Run to completion (F-511, F-519, F-515) | Sent only where a late completion is wanted |
| Network disconnect | Runs to completion (F-519) | Only for the ingress container, under the server-wide lock and the activation marker ([ingress.md](ingress.md), section 7.5) |
| Exec start | The process keeps running (F-516) | Only for processes without lasting effect, for `caddy reload`, and for the request "load" of the switch module, which does no harm when it runs late ([ingress.md](ingress.md), sections 1 and 3) |
| Network connect | Indeterminate (F-518) | Only for the ingress container, then inspected |
| Archive upload | Runs to completion once the daemon holds the whole archive; a body that ends early fails the extraction (F-830) | Only under a new random identifier, so that a late upload writes no file that a generation names ([ingress.md](ingress.md), section 6) |
| Volume removal | Indeterminate until the daemon has checked the request, then carried out (F-831) | Only by `volume remove`; the late deletion is limit 9 of section 11 |
| Wait, pull | Cancelled (F-512, F-517) | Repeated |
| Registry lookup | Reads the registry through the daemon and changes nothing on the server (F-912, F-953) | Repeated |
| Stop, restart | Run to completion (F-095, F-510) | Never sent |

   The interface to the engine holds the 29 requests that the procedures of this design send, and no other. Stop, restart, rename and pause are not among them. A request names a container and a network by its identifier, a volume by its name and an image by its reference.

8. An identity from a secret (HST-021), and a key file whose passphrase comes from a secret (HST-054), are held in a private agent of the invocation: `ssh-agent -D -a <socket>` with its socket in the runtime directory (F-802). `ssh-add -t` adds the key (F-801): a key from a secret arrives on standard input, and a key file is read by `ssh-add` itself, with the certificate beside it (F-799). Every such run of `ssh-add` has `SSH_ASKPASS_REQUIRE=force`, so that none of its questions reaches a terminal (F-796, F-798), and `SSH_ASKPASS` names a symbolic link in the runtime directory to the program file of `starshift`. Started under the name of that link, `starshift` is the passphrase helper and nothing else: it connects to the socket beside the link, sends the question that it received as its argument (F-797), prints the answer and ends, or ends with a status other than 0 when it receives none. The invocation listens on that socket only while `ssh-add` runs and answers the first question only, and only where `identity.passphrase_secret` is set. A key without a passphrase causes no question. A second question means that the passphrase did not open the key, because `ssh-add` asks again without a limit and prints nothing about a wrong passphrase (F-800); the refused helper ends `ssh-add` with status 1. `ssh-add` keeps what precedes the first line ending of an answer, at most 1023 bytes (F-797), which is the limit of HST-054 on the value. After the addition `starshift` reads the public key from the private agent with `ssh-add -L` (F-801), writes it to the runtime directory and names that file as the identity file of the hop, and the certificate file beside a key file as its certificate file, because the client cannot learn the public key of every private key file without the passphrase (F-803). The generated file names the private agent with `IdentityAgent`, so that no other configuration file selects another agent (F-804, F-481).

## 3. The state directory

### 3.1 Layout

```
/var/lib/starshift/
  VERSION                               format and engine identity              3.3
  freeze, server.holder, server.evict   server-wide lock                        locking.md 4, 7, 8
  audit.jsonl, audit.jsonl.1            audit log                               3.3
  locks/                                never removed, never replaced           locking.md 2
    server.lock, server.step.lock, audit.lock
    <project>/<environment>/lock, step.lock
  ingress/                                                                      ingress.md 2
    live.caddy, activation.json
    gen/<n>/Caddyfile, settings.json
    gen/<n>/sites/<project>-<environment>.caddy, .json
    upstreams/<project>-<environment>/<service>   pointer files
  projects/<project>/<environment>/
    holder, evict, freeze               lock of the project and environment     locking.md 4, 7, 8
    releases/<seq>-<release>.json       release records                         3.3
    services/<service>.json             service record, application service     3.3
    stateful/<service>.json             record of a stateful service            3.3
    stateful/<service>.hooks.json       gate of the pre_update entries          3.3
    hooks/<release>.json                gate of the pre-switch entries          3.3
    logs/<time>-<service>-<id>.log      kept log tails                          3.3
```

A server stores nothing else outside Docker. There is no record of steps.

`server setup` creates the state directory, `locks/` and `VERSION`, and nothing below `projects/`: it prepares a server and does not know which projects will come. The directories of a project and environment are created by the first operation that needs them. The lock session creates `locks/<project>/<environment>/` and the directory of its holder file when it takes the lock ([locking.md](locking.md), section 3), also after a `remove` deleted that directory (section 9.2). The first run of a release on the server creates `logs/`, `services/` and `releases/` under its lock, in this order, before it writes its release record, so that a run that finds `releases/` finds the other two. Every other directory is created before the first file in it is written. A directory that exists is left as it is.

### 3.2 Durable change

Every file is changed by a fixed script, after the check of [locking.md](locking.md), section 5, in these steps:

1. Write a temporary file in the same directory and `sync` it (F-398, F-399).
2. Rename it over the final name, always a regular file; the rename replaces atomically (F-408).
3. `sync` the directory, which makes the entry durable (F-396, F-400).

The files of the table are the exceptions: each is changed without that check, because the check cannot apply to it. Apart from the lock files and the audit log, each of them is written in the steps 1 to 3.

| File | Changed by |
|---|---|
| Lock files | The lock session, which creates them empty. They are never written, renamed or removed ([locking.md](locking.md), section 2) |
| Holder file of a lock | The lock session, under the exclusive step lock. The check reads this file, so its writer cannot pass the check ([locking.md](locking.md), section 3). `remove` deletes it with the directory of the project and environment, after the check (section 9.2) |
| `VERSION` | `server setup`, which holds no lock of a project and environment (section 9.5) |
| Eviction files | `lock evict`, which acts while another operation holds the lock ([locking.md](locking.md), section 8) |
| Audit log | Every command that writes an entry: one line is appended and flushed under the audit lock only (section 3.3) |
| Kept log tail of a run's own task container | The run, which holds no lock of the project and environment, through a script that writes only such a file (section 3.3) |

A new directory is followed by a flush of its parent (F-396) before anything refers to it. A deletion is `rm` and a flush of the directory (F-698). The state directory is on a local file system (F-404). A change that was renamed into place but not flushed is flushed by the next holder of the lock before it observes ([locking.md](locking.md), section 3).

### 3.3 Formats

Every JSON file carries `format`; unknown fields are ignored; a higher `format` than the binary supports refuses every changing command. No file holds a secret value, with one exception that STA-001 and SCT-023 name: a kept log tail is stored as the container wrote it, without the filter for secret values.

**`VERSION`**, written last by `server setup`: `{"format": 1, "min_tool": "1.0", "engine_id": "..."}`

**Encoding.** A state file is one JSON object, indented by two spaces and ended by a line feed. Its members stand in the order in which this section shows them. A member that the writing version does not know is kept with its value when the file is written again, and these members follow the known ones in the order of their names. In a file of format 1, a member whose values this section lists in full holds one of them: any other value makes the file unreadable (section 3.4), as a file that cannot be parsed does, and is never read as a default.

**Release record:** the complete rendered definition of a release on one server. Source of every creation; never the statement of what runs.

```json
{"format": 1, "release": "20261229-143015-3f9a1c2b", "seq": 7, "kind": "deploy", "status": "pending",
 "reason": null, "manifest_hash": "...", "version": "...", "previous": "20261220-101500-9b8c7d6e", "scope": "all",
 "services": {"web": {"image": "...@sha256:...", "platform": "linux/amd64", "definition_hash": "1:...",
   "definition": {}, "files": [], "assets": null, "routes": [], "mode": "start-first", "recreate": false, "result": null}},
 "stateful": {"db": {"action": "none", "result": null}},
 "operation": "...", "operator": "ana@laptop", "tool_version": "1.0.0", "created": "...", "finished": null, "error": null}
```

1. `status` is `pending` from before the first change on the server, then `succeeded`, or `failed` with `reason` `error`, `aborted`, `superseded` or `not_started`. A final record never changes. The newest `succeeded` record is the current release of the server.
2. `definition` suffices to create the container without the configuration; it names each secret. `result`, the outcome of a service, is `done`, `failed`, `not_started` or `stopped`, and no other value.
3. A run whose manifest equals that of the newest record, when that is `pending` or `failed`, continues the release under the same identifier. The manifest inputs are owned by `docs/spec/04-deployment-and-releases.md`; the ordered `pre-switch` declarations are part of them, so the list of `pre-switch` entries of a release is fixed. `recreate` records the `--recreate` intent for a service; a run that continues the release keeps it, and it applies until the `result` of the service is `done`.
4. Retention never deletes a record that is `pending`, and no record, whatever its status, of a release that a service record or the label `dev.starshift.release` of a container names. So nothing on the server refers to a release without a record.
5. A record is a complete snapshot of the server whatever its `scope`: for a service outside a limited scope it holds the definition of the container that keeps running. `scope` is the text `all` or the list of the names of the selected services.
6. The file of a record is `<seq>-<release>.json`, with `<seq>` in decimal digits without a leading zero. The order of the records is that of the numbers, never that of the names.
7. `error` is `null` or, in a `failed` record, one object. It is stored and kept as it was written: a reader shows the members that it knows and changes nothing of it.
8. `created` and `finished` are times of the clock of the server, in UTC and in whole seconds, so that the records of a server, its audit log and the times that the Docker Engine reports share one clock, whoever deployed. The operation reads that clock once on each server, with a fixed script, under the lock and before the start entry of the audit log, and adds the time that has passed on its own clock since. The times are therefore those of the server to within a second and the time that the script took. An operation that cannot read the clock of a server ends before its first change (`server.clock_unreadable`). The `time` of a service record and of a definition in the record of a stateful service, and the time in the name of a log tail that a deployment or rollback keeps, are stamped the same way.

**Service record**, one per application service, written before its first container is created:

```json
{"format": 1, "service": "worker", "wanted": "running", "release": "20261229-143015-3f9a1c2b",
 "container": {"id": "...", "name": "shop-production-worker-20261229-143015-3f9a1c2b-k7q2"},
 "replacing": false, "operation": "...", "time": "..."}
```

1. `wanted` is `running`, `stopped` or `removed`. Only `service start` writes `running` over `stopped`.
2. `release` applies while the service has no current container; otherwise the label `dev.starshift.release` of that container does.
3. `container` and `replacing`: section 4.2; ignored while the live generation has an entry for the service.

**Record of a stateful service.** `current` is the authorised definition; `previous` has the same form and is the last definition that an update replaced after a container of it had become ready; `earlier` is `null`, or while an update is open the `previous` that it displaced; `returning` is `null`, or the definition hash that an open `service update --previous` returns to; `updating` is `true` from the point of no return of an update (section 5.5, step 6) until a container of its target is made current, and `false` otherwise; the other fields follow the service record. An update is open while `updating` is `true` and the service has no current container, whether or not `previous` holds a definition. A first creation never sets `updating`, so a failed first creation is not an open update.

```json
{"format": 1, "service": "db", "wanted": "running",
 "current": {"image": "postgres@sha256:...", "platform": "linux/amd64", "definition_hash": "1:...",
             "definition": {}, "files": [], "routes": [], "operation": "...", "operator": "...", "time": "..."},
 "previous": null, "earlier": null, "returning": null, "updating": false,
 "container": {"id": "...", "name": "shop-production-db"}, "replacing": false}
```

**Gate**, per release for the `pre-switch` entries and per stateful service for the `pre_update` entries of its open update (section 7.3). `subject` is the release or the definition hash and image digest of the update target. `state` is `started`, `completed`, `failed` or `skipped`; an entry that never started and was not skipped is not listed. An entry is identified by `name`: the name of its declaration or, for a declaration without one, its position in the declared list, written as `docs/spec/13-hooks.md` states. In a `pre-switch` gate the position is counted in the fixed list of the release (release record, item 3), so it names the same declaration in every run of that release. `completed` is `true` where every entry of the subject is completed, whatever its name, and is absent otherwise: the answer `recover --hooks completed` for a gate that could not be read (section 7.3, rule 5). A gate whose `subject` is not the release that its file names cannot be read.

```json
{"format": 1, "subject": "20261229-143015-3f9a1c2b", "servers": ["web1", "web2"], "entries": [
  {"name": "migrate", "where": "web1", "run": "7c1d...", "state": "completed", "operation": "...", "time": "..."}]}
```

**Kept log tail:** plain text, the last 200 lines of a container log as written, with the timestamps of the Engine; durable before the container is removed. The file is stored as read. The failure output of a run shows the tail with the secrets known to that run redacted; `logs <service> --kept` prints the newest of a service as stored, and `status` lists the files. At most 20 are kept per project and environment, the newest. The name of a tail holds the time at which it was kept, which is the time that `status` and `logs --kept` show and order by, and the first 12 characters of the identifier of the container. A container can have several tails: a leftover whose removal is never confirmed gets one from every run that clears it. Retention therefore counts a container once: it deletes every tail of a container but its newest, and then every tail beyond the limit. A run writes the kept tail of its own task container without the lock, because it holds none when it stops the container: a fixed script of its own writes the file in the steps of section 3.2 and makes no check of a lock. That script writes nothing but a file with the ending `.log` directly in `logs/` of a project and environment, and it creates no directory. So the tail is kept also while another operation holds the lock, and nothing else in the state directory can be changed without the check.

**Audit log:** one JSON object per line, appended under `locks/audit.lock`; no secret value, command text or output. Fields: `time`, `event` (`start` or `end`), `operation`, `kind`, `project`, `environment`, `release`, `servers`, `services`, `account`, `operator`, `tool_version`, `outcome`, `exit_class`, `duration_ms`, and where they apply `error`, `task`, `run`, `exit_status`, `skipped_hooks`, `volumes` and `hooks` (STA-025). `run` and `exec` write entries as every other command does. The outcome of a server is `succeeded`, `unchanged`, `failed`, `partial`, `not_started` or `unknown`.

A line carries no `format`: the first sentence of this section concerns the JSON files, each of which is one document. A reader of the audit log skips a line that it cannot parse and ignores a field that it does not know, so a later version adds fields without a format number. `release` is absent from the `start` entry of an operation that decides its release under the lock ([locking.md](locking.md), section 4). `error` holds the error code of the failure and never a message. `exit_class` of `run` and `exec` is the exit status of their command, 0 to 255, with which they end. `operator` and `account` are 1 to 128 bytes of visible characters without white space; a value outside the form of its field is refused on the operator machine, and nothing of it reaches the server.

The script that appends writes `time` from the clock of the server, in the place of a zero time that the line carries, and takes a line of at most 4096 bytes with its line ending. A longer entry is shortened on the operator machine: the last name of the list that takes the most bytes is dropped until the line fits, so that lists of a similar size are cut to a similar size, and nothing marks a list that was cut. Under the exclusive audit lock the script moves a log of more than 1 MiB to the earlier generation, starts a new line where the log does not end with a line ending, appends the entry with one write and flushes the file and the state directory with `sync` (F-396, F-400). A flush that fails is a failed append, also when the line is in the file. A reader takes the first `2MiB` of each of the two files ([locking.md](locking.md), section 6, item 5).

### 3.4 Unreadable files

A file that cannot be parsed is never repaired silently.

| File | Effect | Repair |
|---|---|---|
| `VERSION`, also missing or with another `engine_id` | Every changing command is refused | `server setup`, after a confirmation |
| Release record | Not counted. If newer than the newest `succeeded` record: current release `unknown`; `rollback` without a named release is refused | A new `deploy`; `prune` deletes the file after a confirmation |
| Service record, also missing while containers of the service exist | `record missing`: the containers are not cleared; a run that handles the service is refused | `deploy`, `rollback`, `recover --resume` or `recover --abort`, after a confirmation that names the interruption: the record is written new with the mark; a service without a route then continues as section 5.7, row 3 |
| Record of a stateful service, also missing while its container exists | No command creates, replaces or removes the container | `service update <service>`, after a confirmation, writes `current` from the configuration and proceeds as above; `previous` is lost |
| Gate | Every entry counts as `started` with unknown outcome | `recover --hooks completed` or `--hooks rerun` |
| Lock files, files below `ingress/` | [locking.md](locking.md), section 9; [ingress.md](ingress.md), section 10 | The same sections |
| Log tail, audit line | Skipped when shown | None needed |

The state directory itself is no state file. The scripts that read state files and the script that reads the locks tell a state directory that does not exist from one that is a symbolic link or no directory. The first means that the server was not set up (`state.directory_missing`), and `server setup` repairs it. The second is refused (`state.directory_unusable`). A server without a state directory is never read as a server on which nothing is recorded.

The access rights of the state directory are checked before a command uses it. The fixed script that reads the facts of a server, which every changing command runs before its first change, reads the owner, the group and the mode of the state directory, of `locks/` and of the socket of the engine with `stat -c '%u %g %a %U %G'`, with `-L` for the socket (F-971). The state directory and `locks/` must have the owner `root`, the group of that socket and the mode `2770`, exactly (STA-003). Another value is refused with `state.directory_unusable`, also where the account can use the directory: a state directory that others may write is not accepted. A value that `stat` did not state is refused with `state.read_failed`; it never counts as met. `server check` reads the free space of the file system that holds the data directory of Docker with `df -k --output=avail` (F-972), in a fixed script of its own, after the engine has named that directory.

### 3.5 Reading

A file is read by a fixed script that changes nothing and takes no lock. A file is replaced as a whole (3.2), so a reader finds the former content or the new one.

1. **One run returns one piece.** A run of a fixed script keeps at most 65,536 bytes of each of its output streams, so that a server cannot make the operator machine hold more than that for one run. This bound stays. One run of the reading script therefore returns one piece of a file: at most 61,440 bytes from an offset, with the size of the whole file and its SHA-256 digest. The offset and the length follow on standard input as values. The script accepts them only as decimal numbers in their range, an offset of at most eight digits and a length from 1 to 61,440, before it uses them.
2. **One run reads one file.** The script opens the file once and reads the size, the digest and the piece through that descriptor (F-913), with `wc`, `sha256sum`, `tail` and `head` (F-914). The three belong to one file, also when the file is replaced at that moment. The script refuses a path as the scripts of 3.2 do: a path that could leave the state directory, a path below `locks/`, a symbolic link, and a target that is no regular file. A file that does not exist is reported as missing.
3. **A file is put together from its pieces.** `starshift` reads a file that is larger than one piece with one run for each piece, one after another, each in a session of its own (section 2). Every piece must state the size and the digest of the first one and must have exactly the length that the size leaves for it. The pieces together must have the stated digest. Otherwise nothing of the file is returned, and the read has failed.
4. **A file that is replaced during a read.** A piece then states another size or another digest. The read starts again from the first piece, at most three times in all, and then fails. A changing command reads under its lock (`docs/spec/05-state-locking-and-recovery.md`, STA-008), under which no other operation replaces a file. The new start serves the commands that read without a lock.
5. **Bound.** A file of more than 16,777,216 bytes (16 MiB) is not read. The script refuses it by its size, before it computes a digest, and `starshift` refuses an answer that states a larger size. For one read a server therefore decides about at most 16 MiB and one piece of memory on the operator machine, and about at most 274 runs in each of the three attempts. A release record, a record of a stateful service and a gate above the bound count as files that cannot be parsed (3.4).
6. **Size of a record.** A release record holds the definition of every service on its server (3.3). A service that declares only a command takes 2,086 bytes of it, and each variable of its environment about 135 bytes more: a service with 40 variables takes 7,477 bytes. A project of 500 such services on one server has a record of 3.5 MiB, which is read in 61 runs. The bound is reached at about 2,240 such services, or at about 8,000 services that declare only a command. To decode a record at the bound, `starshift` allocates about 70 MiB. A deployment or a rollback computes the largest form that its record can take, a failed record with its error, before its first change on the server. If that form exceeds the bound, the run is refused with `state.record_too_large` (exit class 4) and has changed nothing. The first creation of a stateful service makes the same check for its record.
7. **Writing.** The writing side has no such bound. A file is written in one run: the content follows the values on standard input, its size is a value of at most ten digits, and nothing of the content returns. What limits a write is the check of item 6, which is made before a record is written, and the deadline of 30 seconds of one run.
8. **Listing.** The names of a directory are listed in one run and take at most 61,440 bytes, each name with one NUL byte after it. Retention bounds the release records and the kept log tails (3.3). `services/` holds one record for each service, whose name takes up to 68 bytes: its listing, which retention needs, reaches the bound at about 890 services with names of the greatest length, and at about 2,000 services with names of 24 characters (open decision D-304).
9. **One form.** A fixed script is sent with each use and is never stored on a server (`docs/spec/16-security.md`, SEC-025), and no version of `starshift` is released. The reading script therefore has this one form, and no build has to understand an answer of another one.

## 4. The model

### 4.1 Wanted and observed state

**Wanted state** of a project and environment on a server: the release to run (a release record); per service, `wanted` (running, stopped on purpose, removed); per stateful service, its authorised definition.

**Observed state:** the containers with the labels of the project and environment, in any state; per service the current container; the live ingress generation and the pointer files; the state files. Labels are fixed for the life of a container (F-113), so they state what it is; their names are owned by `docs/spec/00-overview.md`. The stable private name under which other services reach a service is owned by `docs/spec/11-networking.md`.

### 4.2 The current container

Defined once:

1. If the site record of the live ingress generation has an entry for the service: none while `upstream` of the entry is `null`; otherwise the container of the service that carries the upstream alias which the pointer file of the service holds ([ingress.md](ingress.md), section 2). The entry says whether the service has a current container, and the pointer file says which.
2. Otherwise: the container named in `container` of its record, or none.

A named container that no longer exists counts as none. The current container need not run: the kept container of a service that is stopped on purpose stays current (section 5.6). A **leftover** is a container of a service that is neither its current container nor the successor that the present step created. It is never used. Whether requests are still pending for it is asked of the switch module where the service has a route ([ingress.md](ingress.md), section 8), and is not known otherwise. The **mark** `replacing` ("being replaced, no current container") is a field beside `upstream` or `container`, `true` only when that is `null`; setting it is one durable write.

### 4.3 Rules for every request

**R1. By identifier.** A request that starts, signals, updates or removes a container names it by an identifier that a create answer or a listing of the same run returned.

**R2. Clear** a service: for every leftover with the labels of the project, environment and service and without the label `dev.starshift.run`:

1. If it runs: with a route, drain it first ([ingress.md](ingress.md), section 8). Only a former current container can hold leases, so the drain of any other leftover ends at the first answer. Then send it the stop signal of its configuration and wait for its exit, at most for its stop timeout (R4, steps 3 and 4). Nothing is relied on from this step; a leftover that does not run goes to step 2 at once.
2. Store the last 200 lines of its log, readable for a stopped container with the drivers `json-file` and `local` (F-673). An empty log is not stored. A refusal (F-674, F-675) does not delay the removal.
3. Remove it with `force=true` and `v=true`. This is the barrier. One request kills and removes; 204 means the container is gone (F-658). Every process in it ends, also one started by exec (F-665, F-701), and a start that arrives later fails (F-534). `v=true` removes only the anonymous volumes of the container (F-654). 404 counts as removed (F-656); "already in progress" is repeated (F-657).

A removal that is not confirmed after three attempts fails the service; nothing is created for it.

**R3. Create** a container:

1. Name: `<project>-<environment>-<service>-<release>-<suffix>` for an application service, where `<suffix>` is four characters, lower-case letters and digits, new for every creation; `<project>-<environment>-<service>` for a stateful service. Containers are found by their labels, never by parsing a name. A container name has no maximum length (F-718), but a DNS label is limited to 63 characters, so a longer name cannot be resolved (F-728), so the ingress never addresses a container by its name. Every container that has a route gets an **upstream alias** on the ingress network of its project and environment, set at creation (F-186) and registered as a DNS name (F-727), unique per container and at most 63 characters: `<service>-<release>-<suffix>` for an application container, `<service>-<suffix>` for a stateful one. Pointer files hold the upstream alias, so every upstream name belongs to one container only. Other containers reach a service by its service name, which is also set as its host name, because the default host name is the short identifier (F-721); names and aliases are owned by `docs/spec/11-networking.md`.
2. Create it with its restart policy, stop signal, stop timeout, labels and all its networks (F-175). A name in use answers 409 (F-116): a leftover of the service is cleared and the creation repeated; any other holder fails the service (`name.collision`). "No such image" (F-547) pulls the digest and repeats once; another project may have deleted the image (F-545). The pull has no deadline of its own: the end of the work of the invocation, by a signal or by the limit of `--timeout`, ends it.
3. Check each file destination (F-076, F-077) and upload secret and provisioned files, which works before the first start (F-069). A destination through a symbolic link or into a mount fails (F-074). For secret files: inspect the created container for its mounts, among them the volumes that only the image declares, and for its user, which is the user of the image where the definition names none (F-1203). Resolve a user or group name against `/etc/passwd` and `/etc/group` of the container, read through the archive endpoint (F-1202); a number needs no lookup. Stat each component of each destination from the root down: the first that does not exist ends the walk, and the directories from there are created. Then upload one archive into each deepest existing directory, with the missing directories and the files, each with its mode and its owner by number in the header, which the engine applies (F-1204). The step is `copy_secrets` in the operation log.
4. Start it, once, by the identifier of the create answer. Host ports are bound during the start (F-552); a port in use leaves the container `created` (F-558).
5. Wait for readiness as the specification of services defines.

`starshift` starts no other container; the daemon starts none that never ran (F-085). If a step fails or stays unanswered, the container is cleared and the service has failed.

**R4. Retire** a container that is no longer current:

1. With a route: drain ([ingress.md](ingress.md), section 8). The report of the switch module is exact: the drain ends at the first answer that no request which the ingress admitted to the container is left.
2. Set the restart policy to `no` (F-086, F-087); it applies to the live restart manager (F-536), and the daemon then never starts the container (F-535).
3. Kill with `Config.StopSignal`, or `SIGTERM` when empty (F-521). This cancels the restart manager (F-522, F-523), also in the state `restarting` (F-671); 409 means not running (F-672).
4. Wait for the exit, at most for the stop timeout (F-512, F-530).
5. Remove as in R2, step 3, whatever steps 2 to 4 answered.

No container is renamed.

## 5. Procedures

Each runs under the lock, for one service on one server. The current container changes in "make current", which promotes a successor, and, in a stop-first replacement, also at the point of no return, which sets the mark; a removal, and the taking out of a kept container (5.6), set it to none. Each of these changes is one durable write, complete before the next step. A write of these that fails or stays unanswered ends the procedure: no further change is made for the service.

### 5.1 Start-first, service with a route

Start-first is what the configuration calls `overlap`, the default value of the key `replacement`; the other value is `stop-first` (section 5.3).

1. **Observe:** list the containers; read the records; under the server-wide lock, settle the ingress, read the site record of the live generation and the pointer file of the service, and ask the switch module to load that file where the entry forwards ([ingress.md](ingress.md), section 4.1).
2. **Clear** the service (R2).
3. **Compare.** If `wanted` is `running` and the current container runs with the wanted definition hash and image digest, nothing more is done. With `--recreate`, or with `recreate` in the record of a continued release, a selected application service counts as different even then, so that a new container is created; this is how changed secret values are applied. If `wanted` is `stopped` or `removed`, section 5.6 applies and nothing is created.
4. **Create** the new container (R3), after the ingress container was attached to the ingress network of the project ([ingress.md](ingress.md), section 7.5). On failure the current container is untouched (exit class 1).
5. **Make current:** a traffic switch ([ingress.md](ingress.md), section 4.4). The pointer file of the service is replaced by one that names the new container, and the current container changes with that rename; the switch module is then asked to load the file and confirms the new container. A pointer file that cannot be replaced is a failure of step 4. A switch that is not confirmed within `60s` stops nothing: the new container is current, both containers run, and the run ends for this server with exit class 5. Where the release changes the entry of the service as well, the activation with the changed entry comes first, and a rejected activation is a failure of step 4. Where the entry does not have its `upstream` yet, as in the first deployment of a service, the pointer file is written first and an activation then gives the entry its `upstream`: the current container changes when `live.caddy` is replaced, and a rejected activation is a failure of step 4.
6. **Retire** the former current container (R4); write the release into the service record. A removal that is not confirmed here does not fail the service (section 7.2, rule 3): it is reported separately (exit class 6).

### 5.2 Start-first, service without a route

As section 5.1 without the ingress and the drain. Step 5: the service record is written with `container` naming the new container. Both containers run from step 4 to step 6.

A replacement that adds a route makes the new container current by its pointer file and the activation that adds the entry; the service record is written afterwards and no longer counts. A replacement that removes a route writes the service record with the new container first, which does not count while the entry exists; the activation that drops the entry is then the point at which the current container changes.

### 5.3 Stop-first

For an application service that publishes a fixed port, has a writable volume that only one container may use, or declares stop-first.

1. Observe, clear and compare as in section 5.1.
2. **Check:** list the containers of any project that mount the same volume, or an overlapping bind source, for writing; the daemon excludes none (F-539). One that is not the current container refuses the service, with nothing changed for it (exit class 1).
3. **Point of no return:** the mark is written. Without a route: the service record with `container` `null`, `replacing` `true` and the wanted release. With a route: an activation whose entry has `upstream` `null` and `replacing` `true`; its routes answer 503. A rejected activation ends the procedure with nothing changed.
4. **Retire** the old container (R4).
5. **Create** the new container (R3). If it fails and the old container was of another release than the wanted one, create a container in the same way from the definition that the newest release record of the server holds for the service; the service has failed (exit class 1 once that container serves). A deployment does not return to that definition where it names a secret that the configuration no longer gives to the service on the server (SCT-026): the planner withholds it, the plan names the secret, no value of it is resolved, and the failure leaves the mark as below, with the reason in the error (REL-016). That definition is used where the old container was created by the release of that record, or has its definition hash and its image, as after later releases that left the service unchanged; the container carries the release of the record. Only the run that set the mark makes this fallback: a later run finds the mark without the old container and creates the wanted container only (section 5.7).
6. **Make current** the container that became ready: the service record with `container`, or, with a route, the pointer file that names it and then an activation with `upstream`; `replacing` is `false` in the same write as `container` or `upstream`.

If a removal is not confirmed or no container becomes ready, the mark stays and the service has no container (exit class 5).

### 5.4 Stateful service: creation

Runs when the service is wanted running and has no current container: always in `service start`; in `deploy`, `rollback` and `recover` only when the service has no record, or its record has `updating` `false`: a first creation, also one that failed before, or a container that was lost. With `updating` `true`, an update was interrupted or has failed, whether or not the record has a `previous` (section 3.3): these three commands leave the service as it is, report it with its state, and name `starshift service update <service>`, which continues, and `starshift service update <service> --previous`, which returns. They never replace a container that exists, whatever its state.

1. Observe and clear.
2. **Check**, in every case, also for `service restart` and for a service that is stopped on purpose: the service is refused if the image that is about to become its image declares a volume path that no declared volume or bind mount covers, because that path would get an anonymous volume (F-128); and the check of section 5.3, step 2, for another writer runs. Without a record in addition: the second-instance check ([locking.md](locking.md), section 6); managed volumes are created where missing, and their labels checked, because creation under an existing name returns the existing volume (F-667). With a record: every volume and bind source that it names must exist; otherwise the service is refused and the missing one is named. A managed volume that the target of an update attaches for the first time is created. A volume that has a needed name but not the labels is `name.collision`.
3. Without a record: write it from the configuration, with `container` `null` and `replacing` `true`. If the live generation still has an `upstream` for the service, an activation sets the mark first, so that its routes answer 503.
4. Create from `current` (R3). On failure the mark stays.
5. Make current as in section 5.3, step 6. In `service start`, an open update is closed as in section 5.5, step 9.

`service restart`, and `service start` when the container exists and does not run, apply section 5.3, steps 3 to 6, with `current` as the only definition; the record and the volumes stay as they are.

### 5.5 Stateful service: update

Runs only in `service update` and `deploy --update-stateful`. The target is the definition of the configuration, or `previous` with `--previous`. `--previous` first writes `returning` with the definition hash of `previous`, but only when `returning` is `null`; a value that is already recorded is used and not rewritten. While `returning` is set, `--previous` targets the definition with that hash, whether it is still in `previous` or already in `current`, so a repeated command continues towards the same target.

1. Observe and clear. A trial container of an earlier run is a leftover.
2. **Compare** `current` and the current container with the target. Nothing differs and no mark is set: `up to date`, and a set `returning` or `updating` is cleared. Only the routes differ: one activation, then the record. `wanted` is `stopped`: after the check of step 3, the record is written with the target as `current`, and `previous` by the rule of step 6, and the kept container is removed as section 5.6 states; nothing is created.
3. **Check** as in section 5.4, step 2, against the target. Pull the image; resolve the secrets.
4. **Trial:** steps 1 to 3 of R3 under the name `<container name>.next`, from the target without its volume and bind mounts, so that the trial cannot write to storage (F-126 does not say when an empty volume is filled). It is never started and is removed with force. No service name contains a dot, so no other service has this name.
5. **`pre_update` entries** by the gate (section 7.3), only while the current container runs. A failure in steps 3 to 5 ends the update with no container and no definition changed.
6. **Point of no return:** the record is written with `updating` `true`. If `current` is not yet the target, the same write sets the target as `current`; if it already is, `current` and `previous` are kept. The former `current` becomes `previous` only if the current container, or the kept container of a stopped service, was created from it, that is, only if a container of it became ready. A target that never became ready is dropped, and `previous` is kept. When `previous` is replaced, its former value is kept in `earlier` until step 9. A return to `previous` from a `current` that never became ready sets `previous` to `earlier` again: afterwards `current` is the definition that runs again and `previous` is what it was before the failed attempt. Without a route the mark is set in the same write, with a route by the activation that follows.
7. Retire the old container (R4).
8. Create from the target (R3). No other definition is tried, because the new version may have changed the data. On failure the mark stays, routes answer 503, and the message names `service start`, `service update` and `service update --previous`.
9. Make current; `updating` becomes `false`, and `returning` and `earlier` become `null`, in that write, or with a route in a write after the activation. The gate file is deleted.

No previous container is kept.

### 5.6 Stopping and removing a service

**Stop** (`service stop`), for an application service and a stateful service alike. The container is stopped and kept, so that its log stays readable; it stays the current container and is therefore no leftover.

1. Observe and clear.
2. Write the record with `wanted` `stopped`; `container` is unchanged.
3. With a route: an activation that sets `stopped` in the entry, so that its routes answer 503; the entry keeps its `upstream`, and the pointer file still names the container ([ingress.md](ingress.md), section 9). Then drain.
4. Stop the container: steps 2 to 4 of R4; if it still runs, kill it with `SIGKILL`, for which the daemon waits up to 10 s (F-511). It is not removed. With the restart policy `no` the daemon never starts it (F-535).

A run that finds the current container of a stopped service running, after an interrupted stop, repeats steps 3 and 4. No procedure starts the kept container or creates a container while `wanted` is `stopped`.

The kept container is removed when it ceases to be current:

| By | How |
|---|---|
| `service start` | The procedure of the service, with the kept container as the former or old container: it is removed with force and a new container is created. With a route, the pointer file is replaced by one that names the new container, and the activation that follows sets `stopped` to `false`. |
| A deployment or rollback whose definition for the service differs from that of the kept container, and `service update` | The container is taken out by one durable write (the record with `container` `null`, or an activation with `upstream` `null`) and then removed (R4, step 5). The record gets the new release, the entry the new routes; nothing is created. With an unchanged definition the container is kept. |
| Removal of the service | The steps below |

**Removal:**

1. Observe and clear.
2. Write the record with `wanted` `removed`; without a route with `container` `null` in the same write.
3. With a route: an activation that drops the entry.
4. Retire the former current container (R4). A retirement that is not confirmed fails the removal with exit class 5: the service is recorded as removed, and its container may still run.
5. Delete the record and, with a route, the pointer file of the service, which no entry uses any more.

The record of a stateful service takes the same steps. An open update ends with step 2: the write also sets `updating` to `false` and `earlier` and `returning` to `null`. The image of a stateful service is named by its own record and by no release record, so `remove` deletes no such image and lists it as kept (OPR-031).

### 5.7 What the next run finds after an interruption

A run that dies leaves no note. The next run that handles the service starts at step 1.

| The run died | Left on the server | The next run |
|---|---|---|
| Before the current container changed (start-first: steps 1 to 5; otherwise before the point of no return) | The current container, untouched and serving. Perhaps a new or trial container, created or running. Perhaps an activation with unknown outcome. | Settles the activation ([ingress.md](ingress.md), section 5); clears the leftover; proceeds as a first run |
| After the current container changed | The new container, current. With a route the switch module forwards to it, or still to the former one where the run died before the module loaded the pointer file; both passed readiness. The former one, running, stopping or gone. | With a route: asks the module to load the pointer file ([ingress.md](ingress.md), section 4.1, step 6), then drains the former container and clears it. Without a route: clears the former container with its stop signal and stop timeout. Finds nothing else to do |
| After the point of no return, before a container was made current | No current container; the mark. The old container, running, stopping or gone. Perhaps a new container that may have run. | Clears every container of the service; skips the comparison because of the mark; creates the wanted container and makes it current. An open update of a stateful service is continued only by `service update` and `service start` (section 5.4). |

No other case exists, because the current container changes by one durable write.

## 6. Commands

"The lock" is taken on every targeted server before the first change. A project operation takes the server-wide lock only for an activation or a traffic switch and, in `remove`, for the detachment and network removal of [ingress.md](ingress.md), section 7.5.

| Command | Wanted state it sets | Lock | Besides the procedures |
|---|---|---|---|
| `deploy` | Every service of the new release at that release; services that the release no longer has: `removed` | The lock | Section 7. Stateful services: creation; update only with `--update-stateful`. |
| `rollback` | As `deploy`, with the definition that the release's `succeeded` record of scope `all` holds. A release that only ever ran for selected services is refused without `--services` (exit class 4); `recover --abort` is the one exception (section 8). | The lock | Section 7, without build and `pre-switch` entries |
| `recover` | `--resume`: the `pending` release, by the run that the `kind` of its record names. `--abort`: the current release, as the complete snapshot of its newest `succeeded` record holds it. No option: none. | The lock on servers with something interrupted; none without an option | Section 8 |
| `service start` | `wanted` `running` | The lock | Resolves the secrets; creates a new container from the release of the record by the procedure of the service, which removes the kept container (5.6) |
| `service stop` | `wanted` `stopped` | The lock | Section 5.6: the container is stopped and kept |
| `service restart` | Unchanged; refused for a stopped service | The lock | The procedure of the service without the comparison; resolves the secrets |
| `service update` | `current` of the record | The lock; for a first creation on every server of the inventory | Section 5.5 |
| `run` | None | The lock while the container is created and started | Section 9.1 |
| `exec` | None | None; a freeze does not apply | One exec in the current container; the process can outlive the command (F-516). Nothing in the state directory changes but the audit log; what a person changes through it is drift (section 11, limit 7). |
| `server exec`, `server shell` | None | None; a freeze does not apply | A command or a shell of the account on the server, with two audit entries. Nothing else in the state directory changes; what a person changes through them is a change made outside `starshift`: drift (section 11, limit 7). |
| `maintenance on`, `off` | `maintenance` of the entries | The lock; server-wide lock | One activation ([ingress.md](ingress.md), section 9) |
| `ingress setup`, `upgrade`, `remove` | The ingress container and its settings | Server-wide lock for the whole work on a server | [ingress.md](ingress.md), section 7 |
| `ingress setup --certificates` | Delivered files of the project | The lock; server-wide lock | One activation |
| `remove` | Every service in scope: `removed` | The lock; server-wide lock for the activation and the detachment | Section 9.2 |
| `prune` | None | The lock; the server-wide lock for "load" | Section 9.3 |
| `volume remove` | None | The lock | Section 9.4 |
| `volume remove --ingress` | None | Server-wide lock | Deletes the volumes of a removed ingress by name. Refused (exit class 4) while the ingress container exists, while another container uses the volume, and for a volume without the label of the ingress. |
| `server setup` | None | None: the state directory may not exist | Section 9.5 |
| `lock freeze`, `unfreeze` | None | The lock, or the server-wide lock | One durable file ([locking.md](locking.md), section 7) |
| `lock evict` | None | None | [locking.md](locking.md), section 8 |

## 7. A run of `deploy` or `rollback`

### 7.1 Phases

The phases are those of the overview. What the engine does in them:

1. **validate to publish:** no server is contacted; services are ordered by their dependencies, and a cycle is a configuration error.
2. **lock, preflight:** when a server is reached, its engine is asked first for what it reports about itself (section 2, item 5), the registries that it lists as insecure are compared with those of the configuration, and the server is checked through one fixed script that reads its facts and through the file `VERSION`: all of this precedes the lock, because a server that was not set up holds no lock file. Under the lock: the networks of the project compared with their options; observation; gates (7.3); plan; the storage of the services whose container is created (5.3, step 2, and DAT-027); images looked up and pulled by digest, and their labels checked: an image with a reserved label that a container of the kind to be created would inherit is refused (SEC-022; F-2001); a delivered image given its stable tag after a look-up of the tag, because the engine moves a tag without an error (F-1114); secrets resolved; `pre-deploy` entries. No server has changed.
3. **prepare:** networks created where missing (an existing name answers 409, F-677); the managed volumes of application services created where missing, because the engine would create them without labels (F-794); the ingress created where the release has routes and the server has none; stateful services (5.4, 5.5); assets.
4. **rollout:** `pre-switch` entries by the gate, before the first container of an application service of the new release is started on any server; missing stateful services were created before that, in the prepare phase. Per batch: `pre-batch` entries; on the servers of the batch at the same time, the services of each in dependency order, each by its procedure; the release record closed; `post-batch` entries; batch pause (7.2, rule 1).
5. **finalise:** retention of release records, images, assets, log tails and task containers; locks released; `post-deploy` or `on-failure`, then `finally` entries.

### 7.2 Rules

1. Servers are taken in inventory order. `deploy.batch_size` (an integer or a percentage, default `100%`) is the number of servers rolled out at the same time: consecutive servers form a batch, and the servers of one batch are processed at the same time, each by its own independent procedure. `deploy.batch_pause` is the pause between batches. The `pre-batch` and `post-batch` entries frame each batch. On one server the services are processed one after another, or at the same time with `deploy.parallel_services: true`; dependencies between services are respected in both cases.
2. The `pending` release record is written on a server before the first change there. A `pending` record of another release is first closed as `failed`, reason `superseded`.
3. When a service fails on a server, no further service is handled there and its record is closed as `failed`. Servers of the same batch run to their end. No later batch starts. Services already made current are not reverted. A server whose selected services all reached the wanted serving state is closed as `succeeded`. A retirement that fails or is not confirmed after a service reached that state does not fail the service: its `result` is `done`, the container is a leftover that the next run clears first, and the failed retirement is reported separately (exit class 6, for a change that is complete on every targeted server, by the precedence table of `docs/spec/15-cli-and-output.md`).
4. On the first interrupt or termination signal no further service or batch begins. In the service in hand, a container that is not yet current is cleared; a service past step 5, or past its point of no return, is completed. On a second signal the process exits.
5. When retention or `remove` deletes a release record, each digest that no kept record on the server names is deleted by its digest reference, without force. The daemon refuses while a container uses the last reference (F-542) and removes only the reference while others exist (F-541). The stable tags of a delivered image (IMG-035) are deleted before the digest reference: the image would otherwise stay under its tag alone, which no record names (F-1114). These entries cover the containerd image store; where the daemon does not report it (F-580), no image is deleted.
6. A stateful service that the run leaves as it is (section 5.4) does not fail the run. Services that need it are held back by their dependency check and reported; the other services proceed.

### 7.3 The gate of hook entries

The `pre-switch` gate is stored on every targeted server; the `pre_update` gate on the server of the service.

1. Before an entry starts it is written as `started`, for an entry with `in: release` with the run identifier of its container, durably on every server of the gate.
2. When it ended it is written as `completed` (status 0) or `failed`. An entry runs only after the one before it is `completed`.
3. A run reads the gates of its targeted servers before it changes anything and matches each declared entry with the gate entry of the same identification (section 3.3). An entry `completed` on any of them is never run a second time; the state is copied to the others. An entry that is `failed`, `skipped` or not listed runs.
4. An entry that one server holds as `started` and another as `failed`, both written by the same operation, has failed: the end of that run reached one server only. Every other entry `started` on a server and `completed` on none is settled by observation:

| Container of the entry | Outcome |
|---|---|
| Has exited | Its exit status, readable until removal (F-121) |
| Runs | Waited for: its exit status, or at the timeout of the entry cleared and `failed` |
| In the state `created` | Cleared. Unknown: a pending start may have run it before the removal (F-533). |
| Does not exist, or the entry ran on the operator machine | Unknown |

5. An entry with unknown outcome is never run automatically. `deploy`, `rollback`, `service update` and `remove` are refused (exit class 4) and name `recover --hooks`. `recover --hooks completed` writes such entries as `completed`, `--hooks rerun` as `failed`; the entry keeps the operation that started it, so that the answer on one server settles the same run on the others (rule 4). A gate that cannot be read is written new: `completed` with the member `completed`, which holds for every entry of the release, and `rerun` without an entry. The member counts on every targeted server and is copied to the others, as the state `completed` of an entry is.
6. An entry skipped with `--skip-hook` is written to the gate with the state `skipped`. It does not count as completed; the entries after it run in that run, and a later run without the option runs it. A `pre-switch` gate is deleted with the last release record of its release, unless an entry is `started` or the gate cannot be read.
7. If the start of an entry cannot be written on every server of the gate, the entry does not run, and it is written as `failed` where that is still possible. If its end cannot be written on every server, no further entry runs and no container of the release is started (`hook.not_recorded`). Each write is completed after a signal.

## 8. Interrupted runs and `recover`

A `pending` release record on a server without a lock holder shows an interrupted run. `status` reports it, with every leftover, mark and entry with unknown outcome. Running the same command again completes the run; `rollback` converges to the previous release in the same way. No command waits for a time to pass.

`recover` has no logic of its own. Without an option it only reports.

| Found on a server | `--resume` | `--abort` |
|---|---|---|
| `pending` release record | The run that the `kind` of the record names, for that release and from that record. `deploy`: the run of a deployment with its hook points; the gate decides which `pre-switch` entries still run. `rollback`: the run of a rollback with its hook points and without `pre-switch` entries; an interrupted rollback stays a rollback. | The run of `rollback` to the current release. It restores the complete snapshot of the newest `succeeded` record of that release, also when that record has a limited scope: the one exception to the source rule of `rollback` (section 6). The `pending` record is closed as `failed`, reason `aborted`. Without a current release, every application service of the record is removed (5.6). |
| No `pending` record; an application service with a leftover, the mark, or wanted running without a current container | The procedure of the service towards its service record | As `--resume` |
| A stateful service without a container | Section 5.4: created, unless an update is open; that is reported with `service update <service>` and `service update <service> --previous` and not continued | As `--resume` |
| Hook entry with unknown outcome | Refused without `--hooks` | Refused without `--hooks` |

Both options resolve secrets from the current configuration when they create a container. `--resume` runs the hook points of the run it continues, a deployment or a rollback as the `kind` of the `pending` record states, `--abort` those of a rollback; without either, `recover` runs none. Which command runs which hook point is owned by `docs/spec/13-hooks.md`: `on-failure` and `finally` run for every command that starts an operation, and `run` and `exec` run no hook point.

## 9. Other commands

### 9.1 `run`

1. Under the lock: a task container in the state `created`, which an interrupted run left, is removed with force, which is the barrier against a start that is still pending (R2): every run creates and starts under the lock, so none of a run in progress is in that state. Exited task containers beyond the 20 most recently finished are removed without force, which the daemon refuses for one that runs (F-656). The order is that of the time at which each container finished, which an inspection states for an exited container (F-121), and not that of its start: a run that took long and has just ended is among the last to be removed (TSK-017). A container named `<project>-<environment>-<service>-task-<run>` is created with the labels `dev.starshift.task` and `dev.starshift.run` and the restart policy `no`, and started once. The image is looked up before, and pulled by digest where the server does not hold it, so that its labels are checked before the creation (SEC-022). Where the output can be read only through the cache of the daemon, the containers of all selected servers are created first, and none is started before each was inspected (TSK-010, F-2007). The lock is released.
2. `starshift` follows the log of the container from its beginning and copies it to its own output as the daemon writes it (F-985), and then waits for the exit: the daemon ends the followed log when the container has stopped, so the wait returns the exit status at once (F-530). The two requests are sent one after another within the time limit; when the limit passes or a signal arrives, only the copy ends (F-986). A log that cannot be followed shows no output and changes nothing of the wait. At the time limit, on a signal and for `run --cancel`: steps 3 and 4 of R4, then the log tail is stored and the container removed with force, without the lock, after the label `dev.starshift.run` was checked.
3. After exit status 0 the container is removed; otherwise it is kept.

An interrupted run may have run its task once; `run --status`, `--wait` and `--cancel` find the container by its label. The outcome of a task is `exited`, `timed_out`, `cancelled`, `failed_to_start` or `unknown`.

### 9.2 `remove`

1. The removal of section 5.6 for every service in scope, a kept container included, with one activation for all routes. Task containers of the scope are cleared.
2. Project scope, when no record of a stateful service remains: the ingress container is detached under the server-wide lock and the networks are removed ([ingress.md](ingress.md), section 7.5); images that only records of this project and environment name are deleted (7.2, rule 5); the files of the state are deleted one by one, the release records last; and last of all, while the lock is still held, one fixed script deletes `projects/<project>/<environment>/` with everything in it, the holder, eviction and freeze files included, and flushes `projects/<project>/`.
3. The fixed script makes the check of [locking.md](locking.md), section 5, first, and keeps the shared step lock until it ends, so no session acquires the lock during the deletion. It accepts only a path of the form `projects/<project>/<environment>` whose `holder` is the holder file of the lock it checks, and refuses a symbolic link or a file in its place. It deletes `releases/` first and then the directory, with `rm -r -f`, which removes a symbolic link in the tree and never follows it (F-1300); a directory that is missing counts as deleted, and the flush is made in either case. A deletion that fails is a failed step of the removal (OPR-035): the directory keeps its name until its last entry is gone, so the next `remove` observes it and deletes it.
4. The release of the lock after the deletion writes no holder file: the end of the session writes the holder file only where its directory exists and never creates that directory ([locking.md](locking.md), section 3). The next session that takes the lock creates the directory and writes its holder file. What stays is `locks/<project>/<environment>/` with its two lock files, which no command deletes, and `projects/<project>/`, which the other environments of the project share and no lock protects.

A stateful service is removed only when the command names it. A removal of the project and environment without that leaves the stateful services, their records and the directory in place, and says so. No volume is deleted. `remove` is refused while a gate of the project and environment holds an entry with unknown outcome (7.3, rule 5). An interrupted `remove` is run again and observes what is left: the plan deletes the directory of the project and environment wherever it exists, and wherever the plan deletes anything else, because the lock session creates it.

| `remove` died | Left on the server | The next command |
|---|---|---|
| Before the deletion of the directory | The directory, with the files that the removal had not deleted and the holder file, which the end of the session wrote empty | `remove` lists what is left and the directory, and deletes them |
| During the deletion, in the fixed script | The shared step lock holds every acquisition back until the script has ended. The directory with what `rm` had not deleted yet, or nothing | `remove` deletes the directory where it is left; where it is gone, it finds nothing to remove |
| After the deletion, before the release | No directory. The session ends at the end of its input or after its lifetime and writes no holder file; a session killed on the server leaves none either | `remove` finds nothing to remove and takes no lock. Any other command takes the lock as on a server where the project and environment never were: the session creates the directory and writes its holder file |

### 9.3 `prune`

Under the lock, after its confirmation: observe and clear every service, except one that carries the mark, because a service that is being replaced is left untouched; delete exited task containers, release records beyond retention, gates (7.3, rule 6), images (7.2, rule 5) and log tails. It creates nothing and changes no route. The kept container of a stopped service is current and stays; the container of a service that was removed is a leftover and is cleared.

1. **Observation.** The list is computed twice by the same code: without a lock for the confirmation, and under the lock. What both lists hold is deleted.
2. **Current container.** Section 4.2 decides, so a service with an entry in the live generation is judged by its pointer file. While the last change of the ingress has an unknown outcome, or a pointer file cannot be read, every container of the services concerned stays: `prune` settles no ingress ([ingress.md](ingress.md), section 4.1, item 7).
   A container is first compared with what every record and every pointer file of the project and environment names as current, and only then judged by its labels: a current container stays whatever labels it carries. While a record or the ingress does not show which containers are current, no exited task container is deleted either.
3. **Order on a server:** leftovers, exited task containers, images, release records, gates, log tails. An image precedes the records that name it, because an image that no record names is never deleted afterwards (IMG-044): a run that dies between the two leaves the record, and the next run finds both. A gate follows the records of its release.
4. **Leftovers of a service with a route.** Under the server-wide lock the switch module loads the pointer file and must answer with the alias of the current container. Without that answer no container of the service is touched. The lock is released before the drain.
5. **Images of others.** The release records and the records of stateful services of every project and environment on the server are read, without their locks. A deployment of another project that pulls the same digest at that moment creates its container again after "No such image" (4.3, rule R3, step 2).
6. **Log tails.** The tails that the run itself stores while it clears leftovers count at the next run.

### 9.4 `volume remove`

The command reads every targeted server without a lock, shows the plan, and takes the lock on the servers that hold a named volume. Under the lock: the volume carries the labels of the project and environment, and no container of any project references it. Its labels are compared with those of the confirmed plan: a volume has no identity but its name, and `dev.starshift.operation` and `dev.starshift.created` tell one that was created again under the same name. The start entry of the audit log follows these checks. Directly before each request the volume is read once more and its labels are compared again. The first error ends the work on every server. An external volume is never deleted, by this or any other command; `volume remove` refuses it. It is deleted by name, its only identifier (F-669); the daemon refuses a volume that a container references (F-539). Section 11, limit 9.

### 9.5 `server setup`

One fixed script; every step tests before it changes: (1) packages of Docker Engine, where the engine is missing; (2) the daemon answers `GET /info` with version 29.8.2 or later; (3) the membership of the account in the group of the Docker socket, which the packages of Docker Engine create: the script creates no group; (4) the state directory with its group and mode, and `locks/`, parents flushed; (5) `VERSION`, written last and durably.

With `--apply` the script runs as `root`: directly for the account `root`, otherwise through the one constant command line `sudo -n bash --noprofile --norc -s` (HST-036, HST-048). The probe of a session runs under that command line first and changes nothing. sudo starts the shell as `root` where a rule permits the account the command line without a password, and a rule for this one command line suffices (F-970). Otherwise nothing runs, and the answer of the session is read for its cause: the status 127 of the login shell means that sudo is not installed (F-968); the line `sudo: a password is required` means that a password is needed or that no rule permits the account, which sudo does not tell apart (F-967); the implementation of sudo in Rust states the two with lines of its own (F-969). The cause only words the refusal `setup.root_unavailable`, and an answer that is not known is shown as it is. Step (4) corrects the owner, the group and the mode of a state directory that exists and of `locks/` and touches nothing below them; `server setup` states what it found before the script runs.

Without `VERSION` every other changing command is refused and names `server setup`, which can be run again at any point. An interrupted package installation is reported with the message of the package manager and is not repaired.

### 9.6 `status` and `logs`

Both commands only read. They take no lock, write no audit entry and send no request that changes a server.

1. **Survey.** One listing of the containers with the labels of the project and environment, and the records of its services, give every container its role by section 4.2: current, leftover, task, or not accounted for. A container that the holder of the lock created and that is not current is its successor and no leftover; the holder is read from the lock itself ([locking.md](locking.md), section 12). Nothing is read from a name.
2. **`status`** asks the engine of each server for what it reports about itself first: a server whose engine does not answer is not reachable. It then reads the locks, every release record, the survey, one inspection for each container of the survey, which states the health, the start time, the exit status and the restart count (F-1030, F-1031), the gates, and whether the server holds an ingress container. A source that cannot be read leaves its values unknown and does not keep the others from being read. The observation of one server ends after `30s`.
3. **`logs`** reads the log of each selected container with one request that names the range, the number of last lines and whether the log is followed, and that returns each line with the time at which the engine took it (F-1032). The engine counts the last lines before it applies the upper bound of a range (F-1034), and it includes a line that was stamped at the bound (F-1033): a line limit within a range with an upper bound is therefore applied on the operator machine, to the lines of the range, and the bound is sent one nanosecond earlier. A read that is not followed ends when the engine sends nothing for `30s`. A followed log ends when its container has stopped, when its connection is lost, or when the work of the invocation ends (F-985, F-986).
4. **Kept log tails** are read from the state directory alone, by the listing and the reading script of section 3.5.

## 10. Invariants

| No. | Invariant | Guaranteed by |
|---|---|---|
| 1 | Only the holder of the lock changes objects of a project and environment; only the holder of the server-wide lock changes the shared ingress. | Section 6; [locking.md](locking.md), sections 4 and 5. What a run that lost its lock had started is a leftover. |
| 2 | A leftover (a container of a service that is neither its current container nor the successor that the present step created) is never started and is removed before anything else is done for that service. It is never routed to, with one exception: the former current container of a traffic switch serves the requests that the switch module admitted to it, and admits requests until the module has loaded the pointer file. It has passed readiness and is drained before it is removed. | R2 as step 2 of every procedure; R3 starts only its own container; pointer files and routes change only in "make current"; [ingress.md](ingress.md), sections 4.1 and 4.4. Inside one activation Caddy forwards to the successor from the reload until `live.caddy` is replaced ([ingress.md](ingress.md), section 4.2). |
| 3 | The current container of a service that is replaced start-first receives no changing request before a ready successor is current. | R1; steps 2 to 4 of section 5.1 name only other containers; step 6 follows step 5. |
| 4 | A route points only to a container that has passed its readiness check. | A pointer file is written, and an entry gets its `upstream`, only in "make current", after R3, step 5; a new generation copies every other entry; an entry with `stopped` forwards to nothing. Every upstream alias belongs to one container only (R3, step 1), and the switch module learns an alias only from a pointer file. |
| 5 | Every change of the current container is one durable write, and a successor is promoted at exactly one durable point per replacement. A stop-first replacement has two such writes: the mark and the promotion. | Section 4.2: the rename of a pointer file, the replacement of `live.caddy`, or the write of the record (3.2). |
| 6 | A hook entry runs only if it is not recorded as completed, and an unknown outcome is settled only by the operator. | Section 7.3, rules 1, 3 and 5. |
| 7 | The authorised definition of a stateful service changes only through an explicit update. Without one, its container is created or replaced only from the unchanged record: by a creation when none is current, and by `service start` and `service restart`. A service wanted stopped is started by nothing but `service start`. | Sections 5.4 and 5.5; `wanted` (3.3) and section 5.6. |
| 8 | Volumes that `starshift` manages are deleted only by `volume remove`; external volumes are never deleted. An anonymous volume belongs to its container. A stateful service is refused when its image declares a volume path that no declared volume or bind mount covers; for an application service this is a warning in the plan. | The volume removal request appears only in 9.4. R2 removes anonymous volumes only (F-654). Section 5.4, step 2, for every image that becomes the image of a stateful service. |
| 9 | Every state file is replaced durably, and an unreadable state file has a named repair. | Sections 3.2 and 3.4; [locking.md](locking.md), section 9; [ingress.md](ingress.md), section 10. |
| 10 | An ingress activation with unknown outcome is followed by replacement of the ingress container before the ingress is used again. | [ingress.md](ingress.md), section 4.1, run by step 1 of every procedure. |

## 11. Accepted limits

No mechanism exists for these. The numbers of the table are permanent and are those of this document: a reference to one of them names this section. The overview numbers the limits that it states for users separately ([00-overview.md](../spec/00-overview.md), section 6.5), and the last column gives the place of each limit there.

| No. | Limit | What a user sees | In the overview |
|---|---|---|---|
| 1 | After a run that died following a traffic switch, the former container runs until the next run, which drains and retires it. Where the run died before the switch module loaded the pointer file, the module forwards to the former container until then. | `status` shows the leftover until then. Requests are served throughout, by the former container or by the new one. | Section 6.5, No. 1 |
| 2 | A request that the proxy accepted before a reload and that the switch module has not yet admitted can fail. A reload closes the proxied WebSocket connections on the server (F-310). A traffic switch is no reload: every request is admitted to the old or to the new container, and the drain counts it from its admission (F-901). | A failed request at a change of the ingress configuration, such as an added route or maintenance mode, and none at a traffic switch. WebSocket connections through the ingress of the server, of any project, are closed after a reload; clients reconnect. | Section 6.2 |
| 3 | After an activation with unknown outcome the ingress container is replaced. | Requests to all projects on that server are refused for the seconds this takes; open requests are cut. | Section 6.5, No. 3 |
| 4 | The hook gate is recorded on the servers a run targets; a later run that targets only other servers does not see a completion recorded elsewhere. | The plan of a run on a subset of the inventory warns that `pre-switch` entries may run a second time. | Section 6.5, No. 4 |
| 5 | A stateful service is checked for a second instance only on the servers of the current inventory. | A server that left the inventory can still run the service; nothing reports it. | Section 6.5, No. 5 |
| 6 | The design assumes that a daemon which has received a request carries it out or rejects it without unbounded delay, and that forced removal ends what was pending for a container. It claims no more. | Nothing, while the assumption holds | None: no user sees it |
| 7 | Containers started or changed outside `starshift` are reported as drift and are not protected against. | A finding in `status` | Section 6.5, No. 6 |
| 8 | A new container that a run started before it died keeps running until the next run clears it. | A service without a route has two instances for that time. `status` shows the leftover. | Section 6.5, No. 2 |
| 9 | The deletion request of an interrupted `volume remove` can be carried out late. A volume created under the same name meanwhile, and referenced by no container at that moment, is deleted with its data. | Such a `volume remove` ends with exit class 5 and warns against using the name before the command was run again and answered. Nothing enforces it. | Section 6.5, No. 8 |
| 10 | An acknowledgement of Docker is not durable across a power failure. A container removed just before one can exist afterwards and run until the next run clears it; for a stop-first or stateful service that means two instances. A container that was created or started just before one, and is current, can be missing or down afterwards. | After the restart of the server `status` shows a leftover, or a service as `down` or `no container`; the routes of such a service fail until a run creates its container. | Section 6.5, No. 9 |
| 11 | The check of section 5.3, step 2, is made under the lock of one project. | Two projects that declare the same external volume and are deployed at the same moment are not excluded from each other. | Section 6.5, No. 10 |
| 12 | The switch module counts the requests of a container in the memory of the ingress process. | After a restart or a replacement of the ingress container nothing is counted for a former container; its connections were closed with the restart. | None: no user sees it |
| 13 | Long-lived connections of a service that is replaced with overlap stay on the old container. | A deployment of a service with open WebSocket connections or event streams lasts until the drain timeout; the connections are then cut, without a close frame from the ingress. | Section 6.2 |

## 12. What the specification must state

1. The state directory holds no journal (section 3.1). No per-server steps `prepare`, `task`, `switch` and `retire` exist.
2. Names: the form of R3, step 1, for the container of an application service, without a length limit; the upstream alias per container, at most 63 characters, by which alone the ingress addresses a container; containers are found by label, never by parsing names; the trial container of a stateful update is `<container name>.next`. `<service>-next`, `<service>-previous` and `starshift-ingress-previous` are not used.
3. `starshift` starts no container twice. `service start` and `service restart` create a new container and resolve secrets then. `service restart` interrupts only a stop-first or stateful service, loses the log of the former container and is refused for a stopped service. `service stop` stops the container and keeps it: the log of a stopped service stays readable until the next `service start`, a deployment or `service update` that changes the service, or its removal. The kept container is never started.
4. A deployment creates no container for a service stopped on purpose: action `record`, result `stopped`; it removes the kept container only when the definition of the service changes. Plan actions: `create`, `replace`, `routes`, `record`, `unchanged`, `remove`, `not_selected`.
5. `recover`: without an option it reports, with exit class 7 when something is interrupted and 0 otherwise. Options `--resume`, `--abort`, `--hooks completed`, `--hooks rerun`, `--servers`, `--yes`, `--lock-wait` (section 8). `--resume` continues the run that the `kind` of the `pending` record names, a deployment or a rollback, with its hook points; `--abort` runs the hook points of a rollback and restores the complete snapshot of the newest `succeeded` record of the current release, also when that record has a limited scope; `--hooks` alone only settles the outcome.
6. After an interruption, running the same command again completes it. An interrupted run refuses no command; a hook entry with unknown outcome and a missing or unreadable record do (sections 7.3, 3.4).
7. States of `status`, owned by `docs/spec/14-operations.md`. Per service: `running`, `stopped`, `running while stopped` (the kept container of a stopped service runs), `down` (wanted running, but the current container does not run), `no container`, `being replaced`, `record missing`, `not deployed` and `unavailable`; for a stateful service also `pending change` and `update interrupted`, which follows from `updating` in the record (3.3) and not from the presence of a previous definition. Roles of a container: `current`, `successor`, `leftover`, `task`, `unaccounted`. Per server: the finding `server.interrupted_run` with the release, hook entries with unknown outcome, drift, and the ingress states of [ingress.md](ingress.md).
8. The kept log tail (3.3) is named in the message of a failed service and can be read later with `logs <service> --kept`; at most 20 are kept per project and environment. The limits of section 11, each with what a user sees.
9. Stateful services (5.4, 5.5): an image with an uncovered volume path is refused whenever it is about to become the image of a stateful service, by creation, update, `--previous` or restart, also for a stopped service (exit class 4, with the path); for an application service the plan warns that data in such a path is deleted with every replacement. The trial does not test the mounts. No previous container is kept; `service update <service> --previous` changes no data. A deployment does not continue an interrupted or failed update, which the record marks whether or not it holds a previous definition; a failed first creation is no such update and is created again from the record. The deployment leaves a service with an open update as it is, reports its state, and names `service update <service>` and `service update <service> --previous`; services that need it are held back, the others proceed. `service restart` replaces the container from the same record; the volumes stay. `previous` is only ever a definition whose container became ready; after a return from a failed target it is what it was before the failed attempt. A user sees this only through `service update --previous`; the field `earlier` that keeps it is not shown. An update creates a managed volume that the new definition attaches for the first time. An external volume is never deleted; `volume remove` refuses it.
10. Hook entries (7.3): completion is recorded per entry, which is identified by its name, otherwise by its position in the list of `pre-switch` declarations of the release; that ordered list is part of the manifest inputs, so a changed list is another release; an unknown outcome refuses `deploy`, `rollback`, `service update` and `remove` with exit class 4 until `recover --hooks completed` or `--hooks rerun`.
11. Exit classes are decided by the precedence table of `docs/spec/15-cli-and-output.md`. What the design supplies: a refusal before anything changed: 4. No service was made current and none passed its point of no return, or a failed stop-first replacement after which a container of the previous release serves again: 1. A stateful service was changed, or a service was made current, and a later step failed before every targeted server served the new release; a service left without a container; a server lost after its first change: 5. Every targeted server serves the new release and a later step failed, a retirement that is not confirmed included: 6, and the release record of such a server is `succeeded`. `status`, `recover` without an option and `ingress status` that find something interrupted: 7.
12. Messages that must name something: a held lock, the holder; `name.collision` (the one identifier for a needed name that an object without the labels holds), the object; a refused creation, the missing volume or bind source; a failed update, the three commands of 5.5; a stop-first service without a container, `service start`, `rollback` and `recover`; a missing or unreadable file, the file and its repair; an unknown hook outcome, the entry, where it ran and both `--hooks` values.
13. `exec` processes, and tasks whose `run` lost its connection, keep running on the server; such a task may have run once. `exec`, `server exec` and `server shell` take no lock; what a person changes through them counts as drift. `prune` deletes no image on a server without the containerd image store.
14. Server requirements: Docker Engine 29.8.2 or later, Bash 4.0 or later, `flock`, GNU coreutils 8.24 or later (F-398), whose `stat` and `df` are started in the forms of HST-037 (F-971, F-972), a local file system for the state directory. `server setup` is complete when `VERSION` exists.
