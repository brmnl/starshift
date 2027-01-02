# Locking

The locks of `starshift` on a server. The state directory and the procedures are defined in [design.md](design.md).

**Guarantee.** At most one operation at a time changes the state files of a project and environment on a server, and at most one changes the shared ingress. A file change of an earlier holder can neither overlap with nor follow the acquisition by a new holder.

**Not guaranteed.** The locks protect files in the state directory, not Docker objects. A request that the Docker daemon or Caddy has already received is not held back. A new holder therefore clears every leftover before it acts ([design.md](design.md), R2) and replaces the ingress container after an activation with unknown outcome ([ingress.md](ingress.md), section 4.3).

## 1. The locks

| Lock | Lock file | Step lock | Holder file | Protects |
|---|---|---|---|---|
| Lock of a project and environment ("the lock") | `locks/<project>/<environment>/lock` | `step.lock` beside it | `projects/<project>/<environment>/holder` | Containers, networks, volumes and state files of the project and environment |
| Server-wide lock | `locks/server.lock` | `locks/server.step.lock` | `server.holder` | `ingress/`, the ingress container, its attachments and volumes |
| Audit lock | `locks/audit.lock` | none | none | One append to the audit log, with its rotation, in exclusive mode; the opening of the two files by a reader, in shared mode (section 6, item 5) |

## 2. Lock files

1. Lock files are empty and are created when first needed: a lock session creates the directory of its lock below `locks/`, its lock file and its step lock, and the script that appends to the audit log creates `locks/audit.lock`. A file is created by opening it for appending, so that two sessions that create it at the same moment get the same file. `locks/` itself is created by `server setup` only: without it a session creates nothing and refuses, because the state directory was not set up. A script that only reads creates no lock file; a lock whose file does not exist is free. Nothing below `locks/` is ever deleted, renamed or replaced, so every operation locks the same file.
2. A lock is an exclusive `flock` on the open lock file; only one process can hold it (F-403). It ends when every descriptor of that open file is closed (F-404): at the end of its session or at a restart of the server.
3. The utilities are `flock(1)` with `-n`, `-s`, `-w` and `-E` (F-406), part of `util-linux` (F-407); `mkdir`, `chmod`, `mv`, `rm` and `sync` of the core utilities, with which a session creates the directory of its lock and writes the holder file, and `rm -r -f`, with which `remove` deletes the directory of a project and environment (F-1300, HST-037); and Bash 4.0 or later, whose `read -t` returns after its timeout on a pipe or socket (F-705); the `read` of `dash` and of POSIX `sh` has no timeout (F-411, F-706).
4. A state directory on a network file system is refused: locks are emulated differently there (F-404).

## 3. The lock session

One session of the SSH connection per lock: an operation that holds the lock and the server-wide lock has two. Each runs the same constant script with these parameters on its standard input:

| Parameter | Value |
|---|---|
| `lock` | `server`, or a project and environment |
| `operation` | The operation identifier, with the lines of the holder file |
| `lifetime` | `30s`: the session ends when no heartbeat arrived for this long |
| `wait` | How long acquisition may be repeated while the lock is held: `0s` for the lock, `30s` for the server-wide lock |

**Acquisition:**

1. Take the step lock exclusively, waiting at most `60s`. Without it the attempt fails: a file change of an earlier operation still runs.
2. Try the lock file without waiting. On failure, release the step lock and report the holder file.
3. Look for the freeze files (section 7). If one applies, close the lock and report it.
4. Write the holder file durably, by the three steps of [design.md](design.md), section 3.2, and without the check of section 5: that check passes only for the holder, which the session becomes by this write. The exclusive step lock stands in its place (invariant 5).
5. Flush, with `sync` and each directory as operand (F-396, F-400), every directory of the project and environment, or for the server-wide lock `ingress/` and `ingress/gen/`. A change that an earlier holder renamed into place but did not flush is thereby durable before the new holder observes anything.
6. Release the step lock.

With `wait` above zero, steps 1 to 6 are repeated every second while step 2 finds the lock held; a freeze and a step lock that was not obtained end the session at once. The session counts the wait in whole seconds with the variable `SECONDS` of the shell, which follows the wall clock of the server (F-870): the wait is kept to within one second, and a clock that is set during the wait shortens or lengthens it.

**Heartbeat.** `starshift` sends a line every `10s`. The session answers each one and looks for the eviction file (section 8).

**End.** On a release, when `lifetime` passes without a heartbeat, at the end of its input and on an eviction, the session takes the step lock exclusively, waiting at most `5s`, writes the holder file empty and closes its descriptors. Without the step lock it closes them and writes nothing: the holder file is then stale. The end writes the holder file only where its directory exists, and creates no directory: after a `remove` of the project and environment deleted `projects/<project>/<environment>/` with the holder file ([design.md](design.md), section 9.2), the end writes nothing, and the lock is `free` with no holder file. The next acquisition creates the directory and writes the holder file in step 4. A failed acquisition that gives the lock up writes the holder file empty in the same way, without creating a directory.

**A session that is cut off.** What remains depends on where the session is ended. When `starshift` is killed, ends the session by force, or loses its connection, the SSH server sends the shell of the session no signal: the shell reads the end of its input (F-051) and ends in the orderly way above, so the holder file is empty. A connection that stops passing data without being closed ends the session the same way when `lifetime` has passed. The holder file is stale only when the shell itself is killed on the server, by a signal there or by a restart of the server, and when the orderly end does not obtain the step lock.

**Children.** The session closes the descriptor of the lock file in every child process, so that no other process keeps the lock (F-404, F-406). The one exception is the `flock` program that places the lock in step 2: it is given the number of the descriptor, inherits the open file for that one call (F-871) and has ended before the session goes on. A child that changes a protected file, the holder file included, keeps the descriptor of the step lock until it ends: if the session is killed, no new holder acquires before that change is finished. Fixed scripts follow the same rule with the shared step lock of section 5.

**Bound.** A lock is free about `35s` after `starshift` was killed or the connection was cut, provided the session is scheduled and its file system answers. No bound is claimed for a blocked session, and none is used as evidence: the kernel lock is tested.

## 4. States

**Holder file.** Text. The first line is the operation identifier, whose form is defined in `docs/spec/05-state-locking-and-recovery.md` (STA-007); the others are for information.

```
3f9a1c2b5d6e7f8091a2b3c4d5e6f708
kind=deploy
operator=ana@laptop
account=deploy
started=2026-12-29T14:30:20Z
tool_version=1.0.0
```

A line `release=` is written only by an operation that knows its release before it takes the lock. `deploy`, `rollback` and `recover` settle theirs only under the lock, from the release records that they read there, so their holder files have no such line, and the file is not written a second time: the operation is named by its identifier, its command, its operator and its start time, and the `end` entry of the audit log carries the release. A reader accepts the line and passes over a line that it does not know.

States of one lock on one server:

| State | Kernel lock | Holder file |
|---|---|---|
| `free` | Free | Empty |
| `stale` | Free | Names an operation whose session was killed on the server or ended without the step lock, or the server restarted |
| `held(A)` | Held by the session of operation A | Names A |

Each cell gives the next state and the action.

| Event | `free` or `stale` | `held(A)` |
|---|---|---|
| A session of B attempts; no freeze applies | `held(B)`; holder written | `held(A)`; B fails and receives the holder of A |
| A session of B attempts; a freeze applies and B is not a lock command | Unchanged; B closes the lock and reports the freeze | `held(A)`; B fails as above |
| The holder releases, its input ends, `lifetime` passes without a heartbeat, or the eviction file names it | Not possible: no session exists | `free`; holder written empty, descriptors closed. `stale` if the step lock was not obtained. |
| The shell of the session is killed on the server, or the server restarts | Not possible: no session exists | `stale`; the kernel frees the lock (F-404) |
| A fixed script of A makes the check of section 5 | Unchanged; refused, also when a stale holder names A | `held(A)`; change made |
| A fixed script of another operation makes the check | Unchanged; refused | `held(A)`; refused |

States of a server as `starshift` sees it during an operation:

| Event | `none` | `locked` | `lost` |
|---|---|---|---|
| The session reports the lock as acquired | `locked`; heartbeats start | Not possible: a session acquires once | Not possible: a lost session is not used |
| The session reports held, frozen, or step lock not obtained | `none`; the locks on the other servers are released; exit class 4, or a new attempt with `--lock-wait` | Not possible: the lock is held | Not possible: no new attempt is made |
| A changing request is about to be sent | Not possible: none is sent without the lock | Sent if the last answered heartbeat was sent at most `20s` ago; otherwise after the answer to a new one | `lost`; not sent |
| No answer within `20s`, the session ends, a fixed script reports the lock as lost, or a fixed script or the start of a session fails because the connection to the server has ended | Not possible: no session exists | `lost`; no further changing request to this server. Every lock session of the operation on this server is ended at once, by the end of its input, so that a lock it still holds becomes free. After the end of the connection the server is lost at once, not only when the next heartbeat fails, because the sessions ran over that connection and end with it; the change that met the end has an unknown outcome | `lost`; no action |
| The operation ends on this server | `none`; no action | `none`; release | `none`; nothing to release |

The check before a changing request proves nothing about requests already sent.

The `20s` of that check count from the sending of the heartbeat, not from the arrival of its answer. The session counts its `lifetime` of `30s` from the arrival of a heartbeat, which is no earlier than its sending, so a changing request is sent only while the session has at least `10s` of its lifetime left, however slow the answer was. Counted from the answer, a request could be sent up to about `39s` after the session last received a heartbeat, when the lock may be free. A measurement on a path that stopped passing data found the lock free `27.8s` to `28.0s` after the cut, at the moment at which the operation knew of the loss: the rule has no time to spare. The acquisition counts like a heartbeat that was sent when the session was started, because the moment at which the session took the lock is not known: after an acquisition that lasted longer than `20s`, the first changing request follows the answer to a heartbeat.

## 5. The check of every file change

Every fixed script that changes a file of a project and environment makes these steps as one unit:

1. Take the step lock in shared mode, waiting at most `5s`, and keep it until the change is complete. A step lock that is not obtained in that time changes nothing: an acquisition or the end of a session holds it, and whether the lock is still held is not known. The script reports this apart from a lost lock, and the operation that called it decides what follows.
2. Compare the first line of the holder file with the operation identifier it was given.
3. Try to take the lock file in shared mode without waiting. The attempt must fail, because the exclusive lock of the session excludes it (F-403). If it succeeds, nobody holds the lock; the script releases it at once.
4. Change the file only if step 2 found equality and step 3 failed. Otherwise change nothing and report that the lock was lost.

A script that changes anything below `ingress/` uses the files of the server-wide lock. For a project operation it checks both locks: an activation is refused when either is lost.

Step 2 stops a script of an earlier operation after another operation took the lock; step 3 stops it after its session was killed and before a new holder arrived. Acquisition happens only under the exclusive step lock and a file change only under the shared one, so a new holder begins after every running file change of an earlier operation has ended.

Every fixed script runs in the shell `bash --noprofile --norc -s`, which reads no start-up file and takes the constant text of the script, and after it the values, from its standard input ([design.md](design.md), section 2). A script changes nothing outside the state directory and nothing below `locks/`. It refuses a path on whose way a component is a symbolic link, is no directory or is missing: a write and a deletion create no directory, and a missing one is refused like one that is no directory. Only the script that creates a directory creates the missing ones on the way to it, each with the mode that STA-003 states. No script corrects the mode of a directory that exists: it keeps the mode that it has. The owner, the group and the mode of the state directory itself are verified before every changing command (STA-002).

Exceptions: the eviction files are written without the lock (section 8); the audit log is appended under the audit lock only; a run writes the kept log tail of its own task container without the lock ([design.md](design.md), section 9.1).

## 6. Order of acquisition and use

1. An operation takes the lock on every targeted server, in inventory order, each attempt without waiting. Every server is tried once, also after one has failed, so that the refusal names every server that refused with its cause. If one failed, the operation then releases all and ends with exit class 4. With `--lock-wait` it waits 1 to 5 seconds, chosen at random, and tries the complete set again until the duration has passed, but only while every failure is a held lock: a freeze, a server that cannot be reached and a step lock that was not obtained end it at once.
2. **Second-instance check.** An operation that creates a stateful service which has no record on the targeted server takes the lock on every server of the inventory, in one attempt of item 1 for all of them. It learns before the lock phase that it needs them: from the plan that it shows, or, with `--yes`, from a reading of the targeted servers without a lock, which it makes only where the inventory holds further servers. Holding them all, it reads the stateful records and lists the containers of the service on each; a record or container on another server refuses the creation. A first creation that appears only under the lock, because the service was removed since that reading, refuses the operation: no lock is taken while others are held. The locks of the servers that it does not target are released when the service is created, after its record was written. An operation that loses one of them before its first change changes nothing; afterwards the lock on the targeted server is enough, because every other first creation of the service needs it too.
3. The server-wide lock is taken after the lock, never before. `ingress setup`, `ingress upgrade`, `ingress remove` and `volume remove --ingress` take only the server-wide lock, for their whole work on a server.
4. A project operation holds the server-wide lock only for one activation with the settling before it ([ingress.md](ingress.md), section 4), or for the detachment and network removal of `remove` ([ingress.md](ingress.md), section 7.5), and ends that session before it waits for readiness, a drain or a person.
5. The audit lock is taken last, for one append, waiting at most `25s`: the wait is shorter than the deadline of `30s` of a fixed script (HST-038), so that a script which did not obtain the lock ends by itself and says so. A reader of the audit log takes the audit lock in shared mode, with the same wait, only while it opens the two files and reads their sizes, and has released it before it prints: no entry moves from one file to the other between the two, and a slow reader keeps no operation from its entry. What it prints is the content at that moment, at most `2MiB` of each file, because an append never changes a byte that a file already holds. A reader creates no lock file: while `locks/audit.lock` does not exist, no entry was appended under it, and the files are read as they are.
6. An invocation of `starshift` from a hook has its own operation identifier and shares no lock: where the outer operation holds the lock, it is refused.

## 7. Freeze

`freeze` in the directory of a project and environment, or in the state directory for the whole server:

```json
{"format": 1, "operator": "ana@laptop", "account": "deploy", "time": "2026-12-29T09:00:00Z", "reason": "database migration window"}
```

| Event | No freeze | Freeze set |
|---|---|---|
| `lock freeze` | File written under the lock (with `--server-wide`: the server-wide lock) | File replaced: new reason |
| `lock unfreeze` | Nothing changes | File removed under the same lock |
| A command that is not a lock command attempts the lock | Proceeds | Refused in step 3 of the acquisition, exit class 4, with operator, time and reason; `--lock-wait` does not wait for a freeze |
| A command that only reads | Proceeds | Proceeds |

A freeze applies while an entry with the name of the freeze file exists, whatever it is and whatever it holds: a file that cannot be read or parsed counts as set (section 9). A freeze stops nothing that runs and survives a restart of the server. `lock freeze` fails on a held lock, or waits with `--lock-wait`. A server-wide freeze applies to every lock on that server.

## 8. Eviction

`evict` in the directory of a project and environment, or `server.evict` in the state directory:

```json
{"format": 1, "operation": "3f9a1c2b5d6e7f8091a2b3c4d5e6f708", "operator": "ben@laptop", "account": "ops", "time": "..."}
```

The session of a holder reads the first 4096 bytes of the eviction file at each heartbeat and does not parse them: the file names the operation when these bytes hold the member name `"operation"`, a colon and the operation identifier in double quotes, with or without white space around the colon. A file that names another operation, and one that cannot be read, are ignored.

`lock evict` runs these steps without taking the lock:

1. Test the kernel lock. If it is free, report that and change nothing.
2. Show the holder and ask for confirmation.
3. Write the eviction file with the operation identifier of the holder.
4. Wait up to `15s` for the lock to become free. The session of the holder sees the file at its next heartbeat and ends (section 3).
5. If the lock is still held and the session belongs to the evicting account: signal the session, verify that the lock is free, and write the holder file empty under the exclusive step lock, if it still names the evicted operation.
6. If it belongs to another account: change nothing further, print the process identifier and the administrative command that ends it, and end with exit class 4.
7. Remove the eviction file in every case.

The evicted operation is `lost` on that server. Eviction changes no container, route or record; the next run finds what was left ([design.md](design.md), section 5.7).

## 9. Limits and unreadable files

1. The locks bind invocations of `starshift` only, not a person or program that uses Docker or Caddy directly.
2. Every account with access to the state directory can change its files; the check of section 5 protects against earlier holders only.
3. A fixed script that hangs keeps the shared step lock. Every acquisition then fails after `60s` with exit class 4 and names the cause.

| File | Effect when unreadable | Repair |
|---|---|---|
| `holder`, `server.holder` | None on the lock: the kernel lock decides. A file change of the holder is refused, and the operation is `lost`. A missing holder file is read as empty. | Written new by the next acquisition |
| `freeze` | Counts as set | `lock unfreeze` |
| `evict`, `server.evict` | Ignored by the session | Removed by the next `lock evict` |

## 10. Invariants

1. Nothing below `locks/` is deleted, renamed or replaced.
2. Whether a lock is held is determined by the kernel lock, never by a holder file or a time.
3. A lock is released only by the end of its session; each session holds one lock.
4. A lock is acquired only under its exclusive step lock; a protected file is changed only under the shared step lock, after both tests of section 5.
5. The holder file is written only under the exclusive step lock: by the lock session and its child, and in step 5 of the eviction. It is deleted only by `remove`, with the directory of the project and environment, under the shared step lock after both tests of section 5.
6. The server-wide lock is never taken before the lock, and a project operation does not hold it while it waits for readiness, a drain or a person.
7. No lock is passed to another invocation.
8. The audit lock is held in exclusive mode for one append, and in shared mode by a reader while it opens the two files; never while another lock is requested.
9. A command that only reads tests a lock under the shared step lock, by a shared lock on the lock file that is tried without waiting and given up at once (section 12). It writes nothing, creates no file and never waits for a lock file.

## 11. What the specification must state

1. A held lock fails at once with exit class 4 and shows the holder: operation, command, operator, start time. `--lock-wait <duration>` retries.
2. After `starshift` is killed or the connection is lost, the lock is normally free within about `35s`; this is not a guarantee. No waiting time follows: the next command observes and continues.
3. `lock status` shows per server: `free` or `held` by the kernel lock, the holder, a stale holder file as such, a requested eviction and freezes.
4. `lock freeze --reason`, `lock unfreeze`, both with `--server-wide`; a freeze refuses every changing command with exit class 4 and no option overrides it.
5. `lock evict`, with `--server-wide`: cooperative, with a confirmation; exit class 4 when the session of another account does not comply within `15s`.
6. An operation that loses a lock session on a server makes no further change there and ends with exit class 5, or 4 when it had changed nothing.
7. The first creation of a stateful service needs every server of the inventory to be reachable; servers outside the inventory are not checked.
8. A command started from a hook that needs a lock of the outer operation is refused (exit class 4).
9. The lock is advisory (section 9). A server needs Bash 4.0 or later for the lock session, `flock` from `util-linux`, the core file utilities `mkdir`, `chmod`, `mv`, `rm` and `sync`, and a local file system for the state directory.

## 12. Reading the state of a lock

`lock status` and every other command that only reads learn whether a lock is held from the lock itself, by the test of section 5, steps 1 and 3, and without a session:

1. Take the step lock in shared mode, waiting at most `5s`. Without it the script tries no lock and reports that a lock is being taken or given up.
2. Try to take the lock file in shared mode without waiting. The exclusive lock of a session refuses the attempt (F-403): the lock is held. If the attempt succeeds, nobody holds the lock, and the script closes the descriptor at once.
3. Read the holder file, the eviction file and the freeze file, still under the shared step lock.

The attempt leaves a holder its lock and changes nothing that the session waits for or reads. An acquisition never meets the shared lock of a reader on its lock file: acquisition happens only under the exclusive step lock, which the reader excludes for the moment of its test. For the same reason the holder file that the reader finds belongs to the state of the lock that it found. A lock that is free while its holder file names an operation is `stale`; a reader that looked at the holder file alone could not tell a stale holder from a live one (invariant 2).

A reader creates nothing: a lock file that does not exist stands for a free lock. A state directory that does not exist is reported as such and not as a free lock, because the server was not set up.
