# 0003. Traffic switch by a Caddy module of the project

**Status:** accepted
**Date:** 31 December 2026
**Issue:** none yet; it is opened with the pull request of this proposal

Accepted on 31 December 2026. The amendments are made in the specification, the cases, the design and the other documents, and [decision 0023](../decisions/0023-traffic-switch-by-a-module-in-the-ingress.md) records the mechanism. [Plan 0003](../plans/0003-switch-module-and-ingress-image.md) holds the remaining work in its steps 2 to 13. The body of this proposal is unchanged and gives the state before the acceptance.

The remaining decisions were answered on 31 December 2026. The letters are those of the options in "Remaining decisions for the maintainer".

| Decision | Answer |
|---|---|
| R-1 | a: an image of an operator is supported and must hold the switch module. Without it `starshift` refuses with a finding that names the build recipe. Nothing falls back to a reload |
| R-2 | a: the program is built from the module files of the repository with recorded checksums, on the same minimal base as the official image |
| R-3 | a: no request fails at a traffic switch. The test passes only with no failed request in 100 switches, and no image is published without it |
| R-4 | b: `starshift` verifies the signature of the image where `cosign` is installed on the operator machine, and states in the plan and in the output whether it was verified. Without `cosign` the image is installed and stated as not verified |
| The later web application firewall | The same image, switched off unless the configuration of an application turns it on, as the section on it states |
| The delay for a new release of Caddy | No delay. A new release of Caddy is built, tested and published at once, and the tests of the image pipeline are the gate. The delay of 7 days stays for every other dependency of the repository |

Where the documents differ from the body:

| Point | In the documents |
|---|---|
| The delay of 7 days for a release of Caddy without a security advisory, in "The image pipeline" and in "Risks and limits" | It does not apply to the Caddy dependency of the switch module, to the base images and to the toolchain of the image. DST-044 states that these updates are proposed without a waiting period |
| R-4, for which the body gives no wording | ING-002 states the verification, ING-042 the plan of `ingress upgrade`, SEC-020 the connection of `cosign`. A signature that is not confirmed refuses the image with the finding `ing.image_signature_invalid`, which is open decision D-305 in [docs/open-decisions.md](../open-decisions.md) |
| ING-002: "the check has the result `unknown` and the severity `info`", for a registry that does not answer the question for a newer image | Not made: OPR-023 counts the result `unknown` as a `blocking` finding. ING-002 states the limit of `10s` and that an unanswered question fails nothing, and names no result. Open decision D-306 |
| The order of a changed route and the traffic switch in one release, which the body does not state | The design makes the change of the configuration first ([docs/design/ingress.md](../design/ingress.md), section 4.4). Open decision D-307 |
| DST-021: the container suite runs "against the minimum and against the newest supported version of Docker Engine" | The other components of a server that have a version, Bash and the core utilities, stay in the sentence and in case DST-021-1 |
| Decisions 0013 and 0018, which the body says gain a sentence each | An accepted record is not edited. Decision 0023 states that a traffic switch is no activation, and DST-043 states the identity of the image pipeline |
| Document 18 | Two deferred rows follow the amendments of ING-035 as well: the row on a request that was accepted and not yet passed on, and the row on the drain of a former container, which is removed because that drain now exists |
| The count of requirements | 688, of which 49 are in document 06 and 43 in document 17: the count had moved by one after the body was written |
| Cases beyond those of the body | ING-002-11 to ING-002-13 and ING-042-11 for R-4, ING-036-8 for a request that a common client would send again, and DST-044-8 for the update without a waiting period |

This proposal replaces [proposal 0001](0001-traffic-switch-by-upstream-file.md). It carries out the answer to open decision D-076: at the end of a deployment, traffic moves to the new version through a module that the project writes for Caddy and builds into an image of the ingress that the project publishes.

This proposal changes nothing by itself. It states the design, the amendments to the specification and the cases, and what follows for the other documents. The amendments are made after the proposal is accepted. [Plan 0003](../plans/0003-switch-module-and-ingress-image.md) holds the work in pull requests.

## Summary

- **The switch.** A module in the ingress admits every request to the current container of its service and counts the request until it has ended. A traffic switch replaces one small file and asks the module to read it. Nothing is reloaded, no connection is closed, and the question whether the old container is idle has an exact answer.
- **The image.** The project publishes an image of the ingress: Caddy at one exact version with the module, and nothing else in the first release. A pipeline of its own builds, tests and publishes it when Caddy publishes a release, when a base image changes or when the module changes, without a manual step.
- **No fixed image in `starshift`.** A build of `starshift` states which line of images it supports. A line is the series of images that speak one interface to `starshift`. A new server gets the newest image of the line and records its digest. An existing server keeps its image until an operator runs `ingress upgrade`; `starshift` says when a newer image exists.
- **What stays a reload.** Added and removed routes, host names, TLS settings, maintenance mode and the settings of the shared ingress still change the configuration, with the losses that are measured today.

## Terms

| Term | Meaning |
|---|---|
| Module | Caddy is extended by modules: Go packages that are compiled into its program (F-361). The **switch module** is the module of the project |
| Admission | The moment at which the switch module chooses the container for a request. The request is served by that container alone |
| Lease | The count that an admitted request holds on its container, from the admission until the request has ended completely |
| Pointer file | A file on the server that holds the upstream alias of the current container of one service, and nothing else |
| Target | One container of a service as the module knows it: its upstream alias and an identity that the module gives it. The report of the trial calls this a generation; the specification uses that word for a version of the ingress configuration (ING-014) |
| Line | The series of images of the ingress whose switch module speaks one interface to `starshift`. Its number changes only when that interface changes incompatibly |
| Image pipeline | The workflow of the repository that builds, tests and publishes the image of the ingress |

## Problem

A deployment replaces the container of a service with a route by a traffic switch. The specification makes the switch one change of the ingress configuration (ING-030), and the design carries it out by a reload ([docs/design/ingress.md](../design/ingress.md), section 4).

The measurements of tasks S1 and S2 ([plan 0002](../plans/0002-implementation-and-tests.md), "Progress and decisions") show what a reload costs at 310 requests per second with `20ms` of latency: about 9 requests fail at each switch before they reach an upstream, and every WebSocket connection through the ingress of the server is closed, of every project. The facts are in [docs/known-issues.md](../known-issues.md), entries 1 and 2.

Proposal 0001 named a mechanism without a reload: the ingress reads the upstream address of a route from a file for each request. It lost no request in the measurement. It has three weaknesses:

1. **A cost for every request.** The file is opened, read and closed for each request (F-775, F-776).
2. **No exact answer to "is the old container idle".** The drain reads a list of requests in flight twice, one second apart. A request that has read the file and is not yet counted is invisible to it.
3. **No proof that a request stays on its container.** The read of the file and the count of the request are two steps of the ingress with other work between them.

The maintainer has decided for a module of the project. The reasons given are that nothing is read for each request, that the moment at which the old version has finished its last request is known, and that the web application firewall planned for a later release needs an image of the project anyway.

## Measurements

A trial module was built and measured on 31 December 2026 (F-899 to F-903). The numbers are those of one amd64 machine with 4 processors (Intel N95) that did other work during the runs.

| Mechanism | Switches | Requests that failed | Connections of the other application that were closed |
|---|---|---|---|
| Module | 200: five runs of 10 switches at about 310 requests per second with slow responses, and three runs of 50 switches with the old container stopped at once | 0 | 0 |
| Upstream file of proposal 0001 | 180, in the same harness | 0 | 0 |
| Reload | 10 | 84 before an upstream | 100 WebSocket connections |

| Cost for each request (F-900) | Written address | Upstream file | Module |
|---|---|---|---|
| Highest rate in the quiet rounds, requests per second | 7,382 to 7,521 | 6,443 to 6,476 | 7,348 to 7,574 |
| Processor time of Caddy for each request, quiet rounds | 175 to 177 µs | 208 µs | 175 to 178 µs |
| Difference to the written address in the same round: median and range of 10 rounds | | 37 µs more (15 to 71) | 6 µs more (17 less to 29 more) |
| Latency at the highest rate, at 50, 90 and 99 % | 3.7 to 3.8, 7.5 to 7.7 and 12.4 ms | 4.4, 8.6 and 13.7 to 14.0 ms | 3.7 to 3.8, 7.4 to 7.7 and 12.2 to 12.7 ms |
| The step that names the upstream, alone | 20 ns | 7.8 to 12.1 µs, 14 allocations | 0.46 to 0.74 µs, 3 allocations |

Other values: the old container was stopped 0.8 to 1.5 seconds after the start of the replacement when no response was slow, with the module and with the file. With the standard load it was stopped after about 10.0 seconds with the module and 11.9 seconds with the file and its two readings. The request that makes the module read the pointer file took 70 to 100 ms, nearly all of it the start of a process in the ingress container.

**What the measurements show and what they do not.**

- The module did not lose fewer requests than the upstream file. Both lost none. The harness cannot place a request in the window between the read of the file and the count of the request: the window lasts microseconds, and one reading of the harness lasts tens of milliseconds.
- The advantages of the module are three. It has no cost for each request that the measurement could resolve, where the file costs about 18 % more processor time for each request and about 13 % of the highest rate on this machine. It answers exactly whether the old container is idle. Its lease provably covers a request: unit tests halt a request between the admission and the upstream, at the table of the module and through a real Caddy in the test process, and they fail when the lease is released early (F-901).
- Not measured: HTTP/3, IPv6, arm64, the full form of 100 switches, and Caddy under another user than root. The acceptance test of ING-036 on both architectures decides ([plan 0003](../plans/0003-switch-module-and-ingress-image.md), step 6).

## Proposed behaviour

### What changes for a user

1. **A traffic switch fails no request.** A request that the ingress admitted before the switch is served by the old container to its end. A request admitted after it is served by the new one. This holds on every kind of connection, also for a request whose body the ingress is still reading.
2. **A traffic switch touches nobody else.** No WebSocket connection, no event stream and no request of another service or another project is closed or delayed by a deployment that changes no route.
3. **The old container is stopped when it is idle.** The drain ends at the first answer of the ingress that no admitted request is left, not after two readings. A former container that an interrupted run left behind is drained in the same way by the next run.
4. **Long-lived connections of the replaced service** stay on the old container until the drain timeout and are cut when it stops. Today the ingress closes a WebSocket connection of the replaced service with a close frame at the switch. A deployment of a service with open WebSocket connections therefore lasts until the drain timeout, as a deployment of a service with open event streams does today.
5. **An interrupted switch needs no repair of the ingress.** The next command asks the module to read the pointer file again. The ingress container is not replaced because of a switch, so limit 3 of the overview, section 6.5, no longer follows from one.
6. **The ingress runs an image of the project**, pulled from the container registry of GitHub. A new server gets the newest image of the supported line. `starshift` records its digest on the server.
7. **`starshift` says when a newer image exists**, in `ingress status`, `server check`, `doctor --remote` and at the end of `deploy` and `rollback`. Only `ingress upgrade` replaces the image. A configuration can fix an image; then nothing suggests another.
8. **An ingress without the switch module is refused**, with a finding that names the remedy. There is no second mechanism.

### What does not change

- Readiness is probed from inside the ingress container before the switch (ING-031).
- A change of the ingress configuration is loaded as a whole or not at all (ING-016), under the server-wide lock (ING-017), and a change with unknown outcome is settled as ING-018 states.
- The administration endpoint stays inside the ingress container (ING-009).
- Nothing is updated as a side effect (SEC-009), and a deployment never replaces the ingress image.

### What remains a reload

These still change the configuration: the first deployment of a service, added and removed routes, host names, TLS settings and supplied certificates, maintenance mode, a service that is stopped, started or replaced stop-first, and the settings of the shared ingress. Each closes the WebSocket connections on the server after `ingress.stream_close_delay` (ING-034), and a request that the ingress accepted and had not yet admitted can fail (ING-035, limit 2). The acceptance test measures how many such requests fail at a change of the configuration and records the number with every published image.

## Design

### The module

The module has two parts in the program of Caddy.

**The handler** stands in every route directly before the forwarding. For each request it does three things.

1. It admits the request: in one short critical section it reads the current target of the service and adds one lease to it. A switch uses the same critical section. Every request is therefore admitted either before a switch or after it, and never to a target that is no longer current.
2. It hands the forwarding the upstream alias of that target, as a value that is fixed for the request. Every attempt to open a connection uses it (F-901). A request never moves to another container: when its container is gone, it ends with status 502 after the time of ING-023.
3. It releases the lease when the rest of the route has returned: after the response was passed on to its last byte, after an upgraded connection has closed, after the forwarding gave up, or when the client left. The release is a deferred step, so it also runs when the forwarding leaves by a panic (F-901).

**The requests on the administration endpoint.** `starshift` reaches them as it reaches the endpoint today: through a process in the ingress container, at the address `127.0.0.1:2019` (open decision D-077).

| Request | Effect | Answer |
|---|---|---|
| "load" for one service | The module reads the pointer file of the service and makes its content the current target. Loads of one service run one after the other | The current target and the target that it replaced, each with its identity and its number of leases; the version and the line of the module. Status 422 and no change when the file is missing or damaged |
| "idle" for one target, with a wait of at most `5s` | None | Whether a lease on the target is left, and how many. With a wait, the answer comes when the last lease ends or when the wait is over |
| "state" | None | For every service: the pointer file, the current target, the targets that still have leases, and the last fault. The version and the line of the module |

**The table.** The targets and their leases are kept in the memory of the process, outside any one configuration, so a reload of the configuration keeps them (F-894, F-901). The module reads nothing for a request.

**The pointer file** holds the upstream alias of the current container, followed by one line feed, and nothing else. A file without the final line feed counts as damaged, so a file that was cut short is recognised. The module accepts only a host name of at most 253 characters and reads at most 256 bytes. `starshift` replaces the file as a whole, by a durable rename under the lock of the project and the server-wide lock.

**When the module reads a pointer file:** when the ingress starts, when it loads a configuration, and on the request "load". It never watches the file. The switch is therefore a synchronous act with a confirmation.

| Situation | Behaviour |
|---|---|
| Start of the ingress container | Every pointer file is read. Routes forward as the files say, without `starshift` being run (ING-015). The table starts empty: the connections of the earlier process ended with it |
| Reload of the configuration | The table, the leases and a pending "idle" outlast it. Every pointer file is read again, which changes nothing when no file changed |
| A pointer file is missing or damaged, in a running ingress | Nothing changes. Requests go to the last target that was read with success. "load" answers 422, and the fault appears in the log and in "state" |
| The same, at the start of the ingress | The routes of that service answer 503 until a file is read with success. Other services are not affected |

### Extension points of Caddy

Caddy is neither changed nor forked. The module uses the extension points of the table.

| Extension point | Used for | How stable it is stated to be |
|---|---|---|
| A handler of the namespace `http.handlers` | Admission and lease | Listed without an experimental mark (F-892) |
| Routes of the namespace `admin.api` | "load", "idle", "state" | Listed without an experimental mark (F-892, F-895) |
| The module lifecycle and `caddy.UsagePool` | The table that outlasts a reload | Documented for this purpose, without a mark (F-894) |
| A value set in the replacer of the request, read by a placeholder in the upstream address | Hands the forwarding the alias of the lease | Placeholders in upstream addresses are documented (F-316, F-326). The documentation recommends a source of dynamic upstreams instead; that namespace is marked experimental (F-892) and is not used |
| A Caddyfile directive, registered with `RegisterHandlerDirective` | The line of the generated configuration that names the service | No mark. The function that gives a directive a default place in the order is marked experimental (F-893) and is not used: the generated configuration states the order itself, with the global option `order` |

No statement was found that the Go interfaces of Caddy stay compatible within a major version, and a patch release has raised the minimum Go version (F-896). The image pipeline is the answer to this: an update of Caddy that breaks the module fails the build or a test, and nothing is published.

### The switch and the drain

A traffic switch, for a service whose new container has passed readiness, under the server-wide lock:

1. `starshift` replaces the pointer file by one that names the new container. This is the one durable write at which the current container changes.
2. It sends "load" and reads the answer. The switch is complete when the answer names the new container as current. An answer that does not come is asked for again, for at most `60s`.
3. It asks "idle" for the target that "load" named as replaced, by its identity, with waits of `5s`, until the answer says that no lease is left, the container no longer runs, or the drain timeout has passed.
4. It retires the old container.

### The hard parts named by the trial

| Part | Solution |
|---|---|
| The identity of a target | "load" returns an identity for the current target and for the one it replaced: a value that is drawn when the process starts, and a number that counts the switches of the service. "idle" is asked by that identity, never by the alias alone. An identity of an earlier process is answered as idle: its requests ended with that process |
| A route that is removed and added again | A service stays in the table while a configuration names it or a request holds a lease on one of its targets. A route that returns finds the same entry with its leases, or a new entry that reads the pointer file. "idle" for a service that is not in the table answers that no lease is left |
| A crash between the rename and "load" | The pointer file names the new container, and the module still forwards to the old one. Both run and both have passed readiness. Every run that handles a service sends "load" before it retires any container of it, and drains the former container on the answer. A restart or a reload of the ingress in between has the same effect as "load" |
| The limit of 10 seconds on the administration server | At a reload Caddy shuts the earlier administration server down and logs an error when a request is still open after 10 seconds (F-895, F-903). The module accepts a wait of at most `5s`, and `starshift` repeats the question. No request to the module lasts longer than the limit |
| Separation between projects | A service is named as `<project>-<environment>` and `<service>`, and its pointer file is `upstreams/<project>-<environment>/<service>` below the directory of the ingress configuration. The directive names the two parts and no path. The module forms the path itself and refuses a name with a path separator or a dot at its start. Operator-defined text may not use the directive (ING-013). One server stays one trust zone (SEC-004): the module adds no boundary and removes none |
| A pointer file that was cut short | Recognised by the missing final line feed. A file is only ever replaced by rename |

### The image

**Content.** Caddy at one exact version, built from its source with the switch module at one exact version. No other module is added: the program holds the Go modules of the Caddy version, at the versions that this version requires, and the switch module (F-902). The first release contains nothing else.

**Build.** Remaining decision R-2 asks on which base the image is built. Both options give an image for `linux/amd64` and `linux/arm64`, with every base image pinned by digest, and a size that does not double: the official way lays the new program over the old one, which keeps both in the layers and raises the compressed size from 25.1 MB to 43 MB (F-891, F-902). The build therefore puts one program into the image, and it fails when the compressed size is more than 10 % above that of the official image of the same Caddy version.

**The program carries no file capability.** The ingress container binds its ports through a kernel setting and runs without capabilities (ING-008), so the capability that the official image sets on its program is not needed (F-297). A case starts the image under the safety settings of ING-008.

**Name and tags.** The image is `ghcr.io/brmnl/starshift-ingress`. Public packages are free there, and a public image is pulled without an account (F-904, F-905).

| Tag | Example | Meaning |
|---|---|---|
| Line tag | `line-1` | Names the newest published image of the line. The image pipeline moves it forward with every published image, and back when an image is withdrawn |
| Precise tag | `2.11.9-1.0.0-20270104T0915Z` | The Caddy version, the version of the module, and the time of the commit that last changed what the image is built from. Never moved, never deleted |

The first number of the version of the module is its line. No tag `latest` exists. The registry offers no tags that cannot be moved (F-285, F-905), so a server never runs from a tag: it runs from a recorded digest.

**Signature and provenance.** As the release design plans for the other artefacts ([decision 0018](../decisions/0018-keyless-signing-of-release-artefacts.md), DST-004 to DST-006): the image pipeline signs the digest of every published image with Sigstore keyless signing, under the identity of its workflow on the main branch, and publishes a software bill of materials and a build provenance attestation with the image in the registry (F-466, F-911). The project holds no long-lived key, and the pipeline needs no secret beyond the token of its own run.

### The image and the releases of `starshift`

The two are independent.

1. **Two pipelines.** A release of Caddy, a new digest of a base image or a change of the module starts the image pipeline. A release of `starshift` builds no image and is not needed for a new image.
2. **Lines.** A build of `starshift` states the lines that it supports and holds no version and no digest of an image. A release of `starshift` is needed only when `starshift` itself changes or when a new line appears. A release that adds a line keeps the line before it for the time of DST-025, so that an operator can install the new `starshift` first and upgrade the ingress afterwards. Images are built for the newest line only.
3. **A new server** gets the image that the tag of the highest supported line names at that moment. `starshift` asks the Docker Engine of the server, which asks the registry for the digest of the tag and pulls nothing for the question (F-912). The image is then pulled by that digest, and the digest is recorded with the settings in effect on the server. The ingress of a server is therefore reproducible: every later creation or replacement of its container uses the recorded digest. A command that creates the ingress on several servers asks once and uses the same digest on all.
4. **An existing server** keeps its image. Nothing is updated by itself.
5. **The notice.** `starshift` puts the same question to the registry, through the Docker Engine of the server, and compares the answer with the recorded digest. A difference is the finding `ing.image_update_available`, of the severity `info`, which names both digests and `starshift ingress upgrade`. It is looked for by `ingress status`, `server check` and `doctor --remote`, and by `deploy` and `rollback`, which show it in their final report. It needs no connection from the operator machine: the server pulls its images from that registry anyway (SEC-020). When the registry does not answer within `10s`, the check has the result `unknown`: a notice at most. It never fails or blocks a command, and `status` does not look for it.
6. **`ingress upgrade`** resolves the tag in the same way, pulls the image, shows the running and the target image with their digests, Caddy versions and module versions, and asks for confirmation. No other command changes the image.
7. **A fixed image.** `ingress.image` fixes an image of the project by a precise tag or by a digest, or an image of the operator by a digest. A fixed image is resolved once, when the ingress is created or upgraded, and recorded by digest. While an image is fixed, `starshift` looks for no other and gives no notice.

**The consequence: the image pipeline is the gate.** No release of `starshift` and no person stands between a published image and a new server. An image is published only after the tests of the next section have passed against it. A faulty image that still passes reaches new servers, and operators who upgrade, until it is withdrawn.

**Withdrawal.** A pull request adds the precise tag of the faulty image to a list in the repository. When it is merged, the image pipeline moves the line tag back to the newest image that is not on the list, and never moves it to a listed image again. The precise tag stays, so a server that runs the image is still reproducible. The correction of the cause is a further change, which the pipeline builds as any other.

**Return to an earlier image.** After a withdrawal, a server that runs the withdrawn image receives the notice, and `ingress upgrade` installs the image that the line tag names again. Before a withdrawal, the operator fixes the earlier image in `ingress.image`, by the precise tag or the digest that `ingress status` shows for the image that the last upgrade replaced, and runs `ingress upgrade`. The replaced image is still on the server (ING-043). A replacement whose new container fails its check returns to the previous image by itself (ING-043), and the checks of ING-003 refuse an image that does not accept the configuration in effect before anything is stopped.

### The image pipeline

**What starts it.** The pipeline runs for every change of the main branch below the folder of the module, once a day, and on request. A run publishes what is missing: when no image exists for the present content of the folder, it builds, tests and publishes one. A run that finds the image published does nothing. It does not depend on which event started it (F-910).

| Change | How it reaches the main branch |
|---|---|
| A new release of Caddy | Dependabot proposes the update of the module file of the switch module. A release with a security advisory is proposed at once; another release after the delay of 7 days that the project uses for its other dependencies (F-907) |
| A new digest or patch version of a base image or of the Go toolchain | Dependabot proposes the update of the build file (F-908) |
| A change of the module | A pull request, as any change |

A pull request of Dependabot that changes only pinned versions below the folder of the module is merged without a person when every required check has passed on it (F-909). Every other pull request is merged as today.

**What runs on such a pull request:** the checks of `make check` for both modules, the build of the image for both architectures without publishing, the comparison of its modules with those of the Caddy version, and the short form of the switch test against the built image.

**What runs before an image is published,** on the image that is then published, compared by digest:

| Test | On |
|---|---|
| The tests of the switch module, with the race detector | amd64 and arm64 |
| The list of modules of the program against that of the Caddy version, the size, and the start under the safety settings of ING-008 | Each architecture of the image |
| The acceptance test of the traffic switch (ING-036) in its full form | amd64 and arm64, over IPv4 and over IPv6 |
| The tests of the ingress of `starshift`, which create an ingress, deploy, switch and change routes: at the newest release of `starshift` and at the main branch | amd64 |

The last row exists because a patch release of Caddy can reject a configuration that it accepted before (F-293), and a new image reaches servers that run a released `starshift`.

**When the build or a test fails,** nothing is published: no image, no precise tag, and the line tag is not moved. The run opens an issue in the repository that names the change, the failed step and the run, or adds to the open one. The pull request of a failed update stays open with its failed check. The run of the next day tries again.

**What a security release of Caddy means for servers that already run.** When the tests pass, the image is published within about a day of the release, without a release of `starshift`. No server changes. An operator sees the notice at the next `deploy`, `rollback`, `ingress status`, `server check` or `doctor --remote`, and applies the image with `ingress upgrade`, which interrupts every project on the server for the seconds that ING-044 states. The advisory of the project names the precise tag of the corrected image and that command (SEC-029). A rebuild that fails leaves every server on its image until the cause is corrected; an operator can build an image by the recipe of ING-003 meanwhile.

### Operators who bring their own Caddy image

Remaining decision R-1 asks whether this is supported. The recommended answer:

- **Supported.** `ingress.image` may name an image of the operator by digest, for example one with the module of a DNS provider (ING-003, TLS-008).
- **What the image must contain:** Caddy at the minimum supported version or later, the switch module of a supported line, and the programs that ING-003 names. The documentation gives the recipe: an ordinary build of Caddy at an exact version with the switch module at an exact version and every further module at an exact version, with every base image by digest. The module is taken from the repository by its version tag.
- **How a missing module is found.** The checks of ING-003 run before an image is used: `caddy list-modules` must list the switch module, and the generated configuration, which names the line, must be accepted. On a running ingress, the preflight phase of every operation that uses the ingress, `ingress status`, `server check` and `doctor --remote` read the module and its line from the module itself.
- **What `starshift` does then.** It refuses: the finding `ing.module_missing` or `ing.module_incompatible`, of the severity `blocking`, names the image, the module, the supported lines and the remedy. Nothing is created, replaced or switched. It never falls back to a reload.

### The repository

| Subject | Design |
|---|---|
| Layout | One repository with two Go modules. The command-line tool stays at the root. The folder `caddy/` holds the switch module with its own `go.mod`, the package of the module, the build file of the image and, with option a of R-2, the main package of the program |
| No workspace file | A workspace would join the two lists of dependencies, and a requirement of Caddy could then raise a version in the binary of `starshift`. Each module is built and checked alone |
| `make check` | Runs each check for both modules: format, linter, tests with the race detector, the vulnerability check, and the module checks, as it runs the module checks for `tools/` today |
| Linter | The module has its own allow-list of imports: the standard library, Caddy and the logging package that the interfaces of Caddy hand out |
| Vulnerability check | Runs for the module on every change, and daily against the newest published image (SEC-031) |
| Rules of `internal/rules` | They read the product code of the command-line tool and pass over a folder with a module file of its own. They gain a second table for the module, with the rules that hold there: it starts no program, opens no network connection, and opens no file outside the directory of the pointer files |
| Requirement coverage | `speccheck` reads the test files of both modules. A test of the module carries its `// Spec:` comment as any other |
| Dependency limit | Unchanged. The limit of eight direct runtime dependencies (SEC-030) counts the binary of `starshift`, whose module file gains no line. The switch module adds no Go module to the program of Caddy, and the build fails when it would |
| Versions of the module | A tag `caddy/v<version>`, which the Go tools need for a module in a folder. It is created when the module changes, by the maintainer, as a release tag is |

### Security

| Subject | Statement |
|---|---|
| The requests of the module | They are served on the administration endpoint only, which listens on the loopback address of the ingress container and is published nowhere (ING-009). Whoever reaches it can already replace the whole configuration of the ingress, and can do so only with access to the Docker Engine of the server, which is full control of the server (SEC-005). "load" makes the ingress read a file that the caller cannot write through it; "idle" and "state" read. The requests add no power |
| An application container | Cannot reach the endpoint (threat T-39). A request for a path of the module on the HTTP or HTTPS port is an ordinary request to a route |
| The pointer files | They lie in the directory of the ingress configuration on the server and are written only by the account that writes that configuration, under the locks. The ingress container mounts the directory read-only (ING-006). The content is checked as a host name: it can name a container on an ingress network and nothing else. The port comes from the configuration |
| Operator-defined text | May not use the directive of the module. It can already forward to any container on the ingress networks of the server, as today (ING-013, open point O-03 of the threat model) |
| Supply chain of the image | Base images by digest, Go modules by recorded checksum, no module beyond Caddy and the switch module, built only by the pipeline on hosted runners from the main branch, signed, with provenance and a bill of materials. Only the publishing job can write to the registry |
| The line tag | A server that creates or upgrades its ingress trusts the registry for the digest that the line tag names. Before this proposal the digest was a constant of a signed release. Whoever can move the tag decides what new servers run. Remaining decision R-4 asks whether `starshift` verifies the signature of the resolved image |
| Updates without a person | An update of Caddy is merged, built and published without a person. The tests are the only gate. This is the decided design; its limit is stated under "Risks and limits" |

### Testing

| Level | Content | When |
|---|---|---|
| Unit tests of the module, with the race detector | The table: admission and switch from many goroutines, a halted request, a wait that ends with its context, loads at the same time, a target that returns, a damaged and a truncated file | Every pull request, both architectures |
| Tests through a real Caddy in the test process | A request halted between admission and upstream, retries, an upgraded connection, a streamed response, a client that leaves, a restart, a damaged file, a reload, a route removed and added again, a wait across a reload | Every pull request, both architectures |
| The image | Modules, size, configuration, start under the safety settings of ING-008, the programs of ING-003 | Every build |
| The switch harness, short form | 10 switches under the load of ING-036 against the built image | Every pull request that touches the module, the image or `internal/ingress` |
| The acceptance test of ING-036, full form | 100 switches and the changes of the configuration, on amd64 and arm64, over IPv4 and IPv6, on the hosted runners | Before every image is published; in the weekly run of the complete matrix |
| Fault injection on the side of `starshift` | An interruption at every step boundary of the switch and of the drain, among them between the rename and "load" | As plan 0002 states for its levels 2 and 4 |

### The later web application firewall

It is no part of this proposal. The design keeps two things open for it.

- **The order of handlers.** The admission stands directly before the forwarding, and operator-defined snippets and a later firewall stand before the admission. A request that a firewall refuses is never admitted and holds no lease. The firewall module that the trial looked at is a handler of the same kind and is placed first by the global option `order` (F-898).
- **The image.** The pipeline, the lines, the tags and the notice do not depend on what an image contains beyond Caddy and the switch module.

The maintainer has decided that the firewall is built into the same image and stays switched off unless the configuration of an application turns it on. A second image would make turning the firewall on a replacement of the ingress container, which interrupts every application of the server. Nothing else in this proposal depends on it.

## Specification changes

Each amendment gives the present wording and the proposed wording, or the complete proposed text where most of a requirement changes. A sentence or a row that is not quoted stays as it is. Three requirements are new and take the next free numbers: ING-049, DST-043 and DST-044. One finding is withdrawn, `ing.version_untested`, with case ING-002-2. Case ING-035-4 is withdrawn. No number is reused.

Everything that proposal 0001 would have changed is covered here: ING-014 to ING-018, ING-023, ING-030, ING-034 to ING-036, the overview and the design. Proposal 0001 changes nothing.

### 06. Ingress

**ING-002 Image and supported versions.** New title: "Image, line and supported versions". Proposed text:

> The ingress container shall be created from an image that is pulled and referenced by digest, never by a tag alone ([03-build-and-images.md](../spec/03-build-and-images.md), IMG-008). The default ingress image is an image of the project (DST-043) of a line: a line is the series of images whose switch module (ING-049) speaks one interface to `starshift`, and its number changes only when that interface changes incompatibly. A build of `starshift` shall state the lines that it supports (CLI-041) and shall hold no version and no digest of an image. Where the configuration fixes no image (ING-003), `starshift` shall use the image that the tag of the highest supported line names at the moment at which an ingress is created (ING-012) or upgraded (ING-042), as the registry answers the Docker Engine of the server, and shall record its digest with the settings in effect (ING-011). From then on the ingress container of that server is created and replaced from the recorded digest, and no command other than `ingress upgrade` changes it. A command that creates or upgrades the ingress on several servers asks once and uses the same digest on all of them. A release of `starshift` that supports a new line shall support the line before it as well, until that support was deprecated and removed as [17-distribution-and-compatibility.md](../spec/17-distribution-and-compatibility.md) (DST-025) states. For this version of the specification the supported line is 1 and the minimum supported version of Caddy is 2.11.9. `starshift` shall read the Caddy version, the line and the version of the switch module of the running ingress in the preflight phase of every operation that changes the ingress configuration or makes a traffic switch, and in `ingress status`; a deployment never replaces the ingress image.
>
> | Observed | Finding | Severity |
> |---|---|---|
> | A Caddy version below the minimum supported version | `ing.version_below_minimum`, naming `starshift ingress upgrade` | `blocking` |
> | The image holds no switch module | `ing.module_missing`, naming the module, `starshift ingress upgrade` and the recipe of ING-003 | `blocking` |
> | The switch module is of a line that this build of `starshift` does not support | `ing.module_incompatible`, naming the line of the server, the supported lines and the remedy: `starshift ingress upgrade` where a supported line is newer, otherwise a version of `starshift` that supports the line | `blocking` |
> | The image of the server follows the line, and the tag of the line names another digest than the recorded one | `ing.image_update_available`, naming both digests and `starshift ingress upgrade` | `info` |
> | An ingress is to be created or upgraded, and the registry does not answer the question for the tag | `ing.image_unresolved`, naming the registry and the key `ingress.image` | `blocking`, for that creation or upgrade |
>
> `ing.image_update_available` is established by one question to the registry through the Docker Engine of the server, which pulls nothing. It is looked for by `ingress status`, by `server check`, by `doctor` when it examines servers, and by `deploy` and `rollback`, which show it in their final report. When the registry does not answer within `10s`, the check has the result `unknown` and the severity `info`. The finding and the unanswered question never change an exit class and never fail, block or repeat a command. It is not looked for on a server whose image is fixed (ING-003).

| Case | Change | Case in one sentence |
|---|---|---|
| ING-002-1 | Unchanged | |
| ING-002-2 | Withdrawn | The finding `ing.version_untested` is withdrawn |
| ING-002-3 | Proposed | The first deployment to a new server creates the ingress: the image reference of the ingress container contains the digest that the tag of the supported line named at that moment, and the settings in effect record that digest. |
| ING-002-4 | New | The tag of the line is moved to a newer image, and the ingress container of a server is replaced by `ingress setup` because `ingress.bind` changed: the new container runs the recorded digest, not the newer image. |
| ING-002-5 | New | The same server, and `deploy` of a project: its final report shows `ing.image_update_available` with both digests and `starshift ingress upgrade`, the ingress container keeps its identifier, exit class 0. |
| ING-002-6 | New | A server that cannot reach the registry, and `deploy`: the check of the newer image has the result `unknown`, the deployment succeeds, and it is not delayed by more than `10s`. |
| ING-002-7 | New | A server whose ingress container runs an image without the switch module, and `deploy` of a project with a route: `ing.module_missing` names the module and `starshift ingress upgrade`, nothing changes, exit class 4. |
| ING-002-8 | New | A server whose ingress runs an image of line 2, and a build of `starshift` that supports line 1 only: `ing.module_incompatible` names both lines, nothing changes, exit class 4. |
| ING-002-9 | New | Two new servers in one deployment, and the tag of the line is moved while the deployment runs: both ingress containers run the same digest. |
| ING-002-10 | New | A new server that cannot reach the registry, and the first deployment of a project with a route: `ing.image_unresolved` names the registry, no ingress is created, exit class 4. |

**ING-003 Operator-supplied ingress image.** New title: "A fixed ingress image". The first two sentences and the sentence on the recipe change; the checks gain two rows and lose one.

| | Wording |
|---|---|
| Present | The key `ingress.image` may name another Caddy image, for example one with additional modules. Its value shall contain a digest (`name@sha256:<64 hexadecimal digits>`, optionally with a tag before the `@`); a reference without one makes the configuration invalid (exit class 3). |
| Proposed | The key `ingress.image` fixes the image of the ingress: an image of the project by a precise tag (DST-043) or by its digest, or another image of Caddy by its digest, for example one with additional modules. A digest has the form `name@sha256:<64 hexadecimal digits>`, optionally with a tag before the `@`. A reference with a tag alone that is no precise tag of the image of the project, the tag of a line among them, makes the configuration invalid (exit class 3). A precise tag is resolved to its digest through the Docker Engine of the server when the ingress is created or upgraded, and the digest is recorded (ING-002). While an image is fixed, `starshift` looks for no other image and reports no `ing.image_update_available`. Every image shall hold the switch module (ING-049) of a supported line: `starshift` has no other mechanism for the traffic switch and never falls back to one. |

| | Wording |
|---|---|
| Present | its documentation shall contain a recipe for such an image as an ordinary build, with exact versions of Caddy and of every module, both base images by digest, and a step that compares `caddy version` and `caddy list-modules --versions` of the built image with the declared versions. |
| Proposed | its documentation shall contain a recipe for such an image as an ordinary build: Caddy at an exact version with the switch module of the project at an exact version and every further module at an exact version, every base image by digest, and a step that compares `caddy version` and `caddy list-modules --versions` of the built image with the declared versions. |

| | Row of the table of checks |
|---|---|
| Removed | `caddy version` reports the tested version or an earlier one / `ing.version_untested`, `warning` |
| New | `caddy list-modules` lists the switch module / `ing.module_missing`, `blocking` |
| New | The switch module accepts the line that the generated configuration names / `ing.module_incompatible`, `blocking` |

This wording follows the recommended answer to R-1.

| Case | Change | Case in one sentence |
|---|---|---|
| ING-003-1 to ING-003-5 | Unchanged | |
| ING-003-6 | New | `ingress.image` names the official Caddy image by its digest: the checks of `ingress upgrade` report `ing.module_missing` naming the module and the recipe, the running ingress is not touched, exit class 4. |
| ING-003-7 | New | An image built by the recipe with the switch module and one further module: it passes all checks, and `ingress status` lists both modules with their versions. |
| ING-003-8 | New | `ingress.image: ghcr.io/brmnl/starshift-ingress:line-1`: `config validate` ends with exit class 3 and states that a precise tag or a digest is required. |
| ING-003-9 | New | `ingress.image` names an image of the project by a precise tag, and the tag of the line names a newer image: after `ingress upgrade --yes` the ingress runs the digest of the precise tag, and `deploy`, `ingress status` and `doctor --remote` report no `ing.image_update_available`. |

**ING-006 Storage of the ingress container.** One cell changes.

| | Row `/var/lib/starshift/ingress`, column `Content` |
|---|---|
| Present | The ingress configuration (ING-014) |
| Proposed | The ingress configuration and the pointer files (ING-014) |

**ING-009 The administration endpoint stays inside the container.** One sentence is added at the end of the requirement.

| | Wording |
|---|---|
| Added | The requests of `starshift` to the switch module (ING-049) are served on this endpoint and on no other listener. |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-009-3 | Present | A process inside the ingress container reads `http://localhost:2019/reverse_proxy/upstreams`: it receives the list of upstreams. |
| ING-009-3 | Proposed | A process inside the ingress container asks the switch module for its state on the administration endpoint: it receives the current container of every service with a route. |
| ING-009-4 | New | A client outside the server and a process in the container of a deployed service request the paths of the switch module on the HTTP and HTTPS ports of the ingress: no request reaches the module. |

**ING-010 Keys under `ingress`.** One row changes.

| | Row `image` |
|---|---|
| Present | `image` / string / The default ingress image (ING-002) / A reference with a digest (ING-003) / `ingress upgrade` |
| Proposed | `image` / string / None: the image follows the supported line (ING-002) / A precise tag of the image of the project, or a reference with a digest (ING-003) / `ingress upgrade` |

**ING-011 Settings change only through ingress commands.** One sentence is added after the table of differences.

| | Wording |
|---|---|
| Added | The image settings differ when one of the two fixes an image and the other follows the line, or when both fix different images. A server whose image follows the line never differs because a newer image exists: that is the finding `ing.image_update_available` (ING-002). |

**ING-012 Creation of the ingress.** One sentence is added after the first.

| | Wording |
|---|---|
| Added | The image is the fixed image of that configuration or the image that the tag of the supported line names at that moment (ING-002); its digest is recorded with the settings in effect before the container is created. |

**ING-013 Operator-defined global options and snippets.** One sentence and one row change.

| | Wording |
|---|---|
| Present | A snippet is defined once on a server and imported by name in the handler of each route that lists it in `snippets` (ING-020), before the forwarding and in the listed order; |
| Proposed | A snippet is defined once on a server and imported by name in the handler of each route that lists it in `snippets` (ING-020), in the listed order, before the admission of the request to a container (ING-049) and so before the forwarding; |

| | Row of the table of conditions |
|---|---|
| New | A line of `global_options` or of a snippet whose first word is the directive of the switch module, `starshift`, or an option `order` that names it / Invalid configuration (exit class 3), naming the directive |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-013-8 | New | A snippet with a line that starts with `starshift`: `config validate` ends with exit class 3 and names the directive. |

**ING-014 The configuration on the server.** Two sentences are added before the last.

| | Wording |
|---|---|
| Added | Below the same directory and outside the generations, `starshift` shall keep one pointer file for each service with a route: the file holds the upstream alias of the current container of the service and nothing else, and it is only ever replaced as a whole. A generation names the services of its routes and no container. |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-014-3 | New | A deployment replaces the container of a routed service and changes no route: the number of the active generation is the same before and after, and the pointer file of the service holds the upstream alias of the new container. |

**ING-015 The ingress serves the stored configuration.**

| | Wording |
|---|---|
| Present | After a restart of the ingress container and after a restart of the server, the ingress shall serve the same routes with the same upstreams, the same maintenance state and the same certificates, without `starshift` being run. `starshift` shall change what the ingress serves only by a change of the stored configuration (ING-016), never through the configuration paths of the administration endpoint, |
| Proposed | After a restart of the ingress container and after a restart of the server, the ingress shall serve the same routes with the same upstreams, the same maintenance state and the same certificates, without `starshift` being run: it reads the stored configuration and the pointer files when it starts. `starshift` shall change what the ingress serves only by a change of the stored configuration (ING-016) or by the replacement of a pointer file in a traffic switch (ING-030), never through the configuration paths of the administration endpoint, |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-015-3 | New | A deployment is killed after it replaced the pointer file of `web` and before it asked the ingress to load it, and the ingress container is restarted with `docker restart`: the routes of `web` forward to the new container. |

**ING-016 A change is loaded as a whole or not at all.** One sentence is added at the end.

| | Wording |
|---|---|
| Added | A traffic switch (ING-030) is no change of the ingress configuration: it writes no generation, and the ingress loads no configuration for it. |

**ING-018 A change with unknown outcome.** One sentence is added at the end of the first paragraph.

| | Wording |
|---|---|
| Added | A traffic switch has no unknown outcome: the pointer file states the current container, and a command that could not establish whether the ingress has loaded it asks again, which changes nothing where it had (ING-030). A traffic switch therefore never leads to a replacement of the ingress container. |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-018-1 | Present | The connection of `deploy` is cut while the ingress loads the traffic switch: the command ends with exit class 5 and the outcome `unknown` for the server, `status` shows an interrupted run, and `ingress status` shows `activation interrupted`. |
| ING-018-1 | Proposed | The connection of the first `deploy` of a project is cut while the ingress loads the configuration that adds its routes: the command ends with exit class 5 and the outcome `unknown` for the server, `status` shows an interrupted run, and `ingress status` shows `activation interrupted`. |
| ING-018-6 | Present | A deployment is interrupted during the traffic switch of `web`, before or after the ingress loaded it, and `recover --resume` runs: the ingress container is replaced first, the routes of `web` then forward to exactly one container, which has passed readiness, the other container is removed, and the release is completed. |
| ING-018-6 | Proposed | A deployment is interrupted during the traffic switch of `web`, before or after the ingress loaded the pointer file, and `recover --resume` runs: the ingress container keeps its identifier, the routes of `web` then forward to exactly one container, which has passed readiness, the other container is drained and removed, and the release is completed. |
| ING-018-7 | Present | The same interruption, and `recover --abort` runs: the ingress container is replaced first, `web` returns to the newest succeeded release through a new container and a new traffic switch, and at no time does a route point to a container that has not passed readiness. |
| ING-018-7 | Proposed | The same interruption, and `recover --abort` runs: the ingress container keeps its identifier, `web` returns to the newest succeeded release through a new container and a new traffic switch, and at no time does a route point to a container that has not passed readiness. |
| ING-018-8 | Present | The same interruption on a server whose new ingress container fails its check also with the previous configuration: `recover --resume` stops and removes no container of the service, the ingress is `not running`, the message names `starshift ingress setup`, exit class 5. |
| ING-018-8 | Proposed | The first deployment of `web` is interrupted while the ingress loads the configuration that adds its routes, on a server whose new ingress container fails its check also with the previous configuration: `recover --resume` stops and removes no container of the service, the ingress is `not running`, the message names `starshift ingress setup`, exit class 5. |
| ING-018-11 | New | A deployment of project A is killed after it replaced a pointer file and before it asked the ingress to load it, and a deployment of project B runs on the same server: the ingress container keeps its identifier, `ingress status` never shows `activation interrupted`, and B succeeds. |

The cases ING-018-2 to ING-018-5, ING-018-9 and ING-018-10 are unchanged: they concern changes of the configuration.

**ING-019 Unreadable files of the ingress.** One row is added.

| | Row |
|---|---|
| New | The pointer file of a service (ING-014), missing or not exactly one upstream alias / The finding `ing.pointer_unreadable` (`blocking`). A running ingress keeps forwarding to the container that it read last; after a restart of the ingress container the routes of the service answer 503. As a missing record of a service ([05-state-locking-and-recovery.md](../spec/05-state-locking-and-recovery.md), STA-005): a run that handles the service is refused / `deploy`, `rollback` or `recover` of that project and environment, after a confirmation, writes it new |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-019-4 | New | The pointer file of `web` was emptied by hand while the ingress runs: requests for `web` are answered by the same container as before, `ingress status` shows `ing.pointer_unreadable` naming the file, and `deploy` of the project asks for a confirmation that names the file and then writes it new. |

**ING-023 Upstream of a route.** Two sentences change.

| | Wording |
|---|---|
| Present | The ingress configuration names the container by its upstream alias on the ingress network, which only this container ever has, and never by its container name or an IP address ([11-networking.md](../spec/11-networking.md), NET-012); `starshift` shall configure no load balancing between containers and no health checks of Caddy. The ingress shall begin new attempts to open a connection to the upstream for `5s` before it answers with status 502; an attempt that has begun lasts up to the connect timeout of [07-tls-and-request-handling.md](../spec/07-tls-and-request-handling.md) (TLS-025), and a request that was sent to the upstream is never sent a second time. |
| Proposed | The pointer file of the service (ING-014) names the container by its upstream alias on the ingress network, which only this container ever has, and never by its container name or an IP address ([11-networking.md](../spec/11-networking.md), NET-012); the ingress configuration names no container. `starshift` shall configure no load balancing between containers and no health checks of Caddy. The ingress shall begin new attempts to open a connection to the container that the request was admitted to (ING-049) for `5s` before it answers with status 502; no attempt goes to another container, an attempt that has begun lasts up to the connect timeout of [07-tls-and-request-handling.md](../spec/07-tls-and-request-handling.md) (TLS-025), and a request that was sent to the upstream is never sent a second time. |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-023-1 | Present | A deployed route of an application service: `ingress status` shows the upstream container with its upstream alias `<service>-<release>-<suffix>` and the port, and the generated configuration names the alias and contains neither the container name nor an IP address of a container. |
| ING-023-1 | Proposed | A deployed route of an application service: `ingress status` shows the upstream container with its upstream alias `<service>-<release>-<suffix>` and the port, the pointer file of the service holds the alias, and the generated configuration contains neither an alias, a container name nor an IP address of a container. |
| ING-023-7 | Present | A stateful service `db` with a route: the generated configuration names the upstream alias `db-<suffix>`, and after `service update db` replaced the container it names an alias with another suffix. |
| ING-023-7 | Proposed | A stateful service `db` with a route: its pointer file holds the upstream alias `db-<suffix>`, and after `service update db` replaced the container it holds an alias with another suffix. |
| ING-023-8 | New | A request is admitted to a container that is then killed, while another container of the service becomes current: the ingress answers with 502 after about `5s`, and the other container has not received the request. |

**ING-030 The traffic switch.** Proposed text:

> In the overlapping replacement of an application service with a route ([04-deployment-and-releases.md](../spec/04-deployment-and-releases.md), REL-014), the traffic switch shall be the durable replacement of the pointer file of the service (ING-014) by one that names the new container, followed by the request to the ingress to load it. It is made only after the new container is ready (ING-031) and under the server-wide lock (ING-017). It is no change of the ingress configuration: nothing is reloaded, no connection is closed, and no route, listener or certificate of any service or project is touched. The current container of the service changes with the replacement of the file. The switch is complete when the ingress has confirmed the new container as current, and `starshift` reports that time: every request that the ingress admits from then on goes to the new container, and every request that it admitted before stays on the old one until it has ended (ING-049). When the ingress does not confirm within `60s`, `starshift` shall stop neither container, and the command ends as ING-033 states. Every run that handles a service shall ask the ingress to load its pointer file before it retires a container of that service. The old container is never stopped before the switch is complete; it is then drained (ING-032), stopped with its stop timeout and removed, and requests and connections still open on it are cut. The first deployment of a service has no old container: its pointer file is written first, its routes are then added by a change of the ingress configuration (ING-016), and no drain follows. Services that are replaced at the same time on a server each have their own switch. A setting that applies to a host name as a whole changes for all routes of that host name with one change of the ingress configuration; when that is, and which selections of services are refused, is in [07-tls-and-request-handling.md](../spec/07-tls-and-request-handling.md) (TLS-002).

| Case | Change | Case in one sentence |
|---|---|---|
| ING-030-1 | Present | A service `web` deployed with release `r1`, and release `r2` is deployed: the events show, in this order, new container started, readiness passed, configuration changed with the new container as upstream, drain finished, old container stopped. |
| ING-030-1 | Proposed | A service `web` deployed with release `r1`, and release `r2` is deployed: the events show, in this order, new container started, readiness passed, traffic switched to the new container, drain finished, old container stopped. |
| ING-030-6 | Present | A server-sent event stream on the old container that never ends, with `drain_timeout: 30s` and a stop timeout of `30s`: the stream stays open for at least `30s` after the switch and is closed at most `60s` after it, plus the interval of the readings. |
| ING-030-6 | Proposed | A server-sent event stream on the old container that never ends, with `drain_timeout: 30s` and a stop timeout of `30s`: the stream stays open for at least `30s` after the switch and is closed at most `60s` after it. |
| ING-030-10 | New | A deployment of `r2` over `r1` that changes no route, while a WebSocket connection and a server-sent event stream of another project are open through the ingress: both stay open, and the log of the ingress shows no load of a configuration. |
| ING-030-11 | New | The ingress does not answer the request to load the pointer file within `60s`: both containers of the service keep running, the command ends with exit class 5 and the outcome `unknown` for the server, and the same command, run again, completes the switch, drains the old container and removes it. |
| ING-030-12 | New | `deploy` is killed after it replaced the pointer file and before it asked the ingress to load it, while a request that takes `20s` is in progress on the old container, and the same command is run again: the request completes with a correct response, and the old container is stopped only afterwards. |

The cases ING-030-2 to ING-030-5 and ING-030-7 to ING-030-9 are unchanged.

**ING-032 Drain.** Proposed text; the table of the key `drain_timeout` is unchanged:

> After a traffic switch, and after every other change that takes a container out of the routes, `starshift` shall wait until no request that the ingress admitted to that container is left (ING-049), as the ingress reports it, before the container is stopped. The report is exact: the drain ends at the first answer that no such request is left, when the container no longer runs, or when the drain timeout has passed since the change; when the report cannot be read, it lasts the full timeout. A request counts from its admission, also while the ingress still reads its body, and a WebSocket connection and a server-sent event stream count while they are open. A drain that ends by its timeout is no failure: `starshift` reports the number of requests still in flight. A former container that an interrupted run left is drained in the same way by the next run that handles the service, after that run has asked the ingress to load the pointer file (ING-030); where the ingress container was restarted in between, no request is left on it ([00-overview.md](../spec/00-overview.md), sections 6.2 and 6.5).

| Case | Change | Case in one sentence |
|---|---|---|
| ING-032-2 | Present | An old container without requests in flight: the drain ends within about `3s` of the switch. |
| ING-032-2 | Proposed | An old container without requests in flight: the drain ends within about `1s` of the switch. |
| ING-032-6 | New | An upload whose body the ingress is still reading at a traffic switch: the drain waits for it, and it is answered by the old container with a correct response. |
| ING-032-7 | New | A response that takes `20s` is in progress on the old container, and its client closes the connection `2s` after the switch: the drain ends within about `1s` of that moment. |
| ING-032-8 | New | The ingress does not answer the question for the requests of the old container: the drain lasts the full drain timeout, and the deployment ends with exit class 0. |

**ING-033 Failure before or during the switch.** One sentence is added to the first paragraph, and the table changes.

| | Wording |
|---|---|
| Added | The one exception is a traffic switch that the ingress did not confirm (ING-030): the pointer file names the new container, which is current and is kept, and the old container is not stopped. |

| | Row of the table |
|---|---|
| Present | Caddy rejects the changed configuration (ING-016) / Unchanged / 1 |
| Proposed | Caddy rejects the configuration with the routes of a first deployment or the changed routes of the release (ING-016) / Unchanged / 1 |
| Present | The outcome of the change is unknown / ING-018 / 1 when the change is found not in effect; 5 when the connection or a lock was lost |
| Proposed | The outcome of such a change of the configuration is unknown / ING-018 / 1 when the change is found not in effect; 5 when the connection or a lock was lost |
| New | The pointer file cannot be replaced / Unchanged; the old container is current / 1 |
| New | The ingress does not confirm the traffic switch within `60s` / Unchanged; the pointer file names the new container, and both containers keep running (ING-030) / 5, with the outcome `unknown` for the server |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-033-2 | Present | A new container is ready, and Caddy rejects the changed configuration: the old container is running and serves, the new container is removed, exit class 1. |
| ING-033-2 | Proposed | A release changes a route of `web`, its new container is ready, and Caddy rejects the configuration with the changed route: the old container is running and serves, the new container is removed, exit class 1. |

**ING-034 WebSocket connections and `stream_close_delay`.** Proposed text and table:

> Every change of the ingress configuration on a server shall close the proxied WebSocket connections and other upgraded connections of every route there, of every project, with a close frame to the client and to the container, after the delay `ingress.stream_close_delay`; with the default `0s` they are closed at the change. A traffic switch is no change of the configuration (ING-030) and closes no connection: a deployment that changes no route closes no connection of another service or project. Clients are expected to reconnect, and `starshift` does not promise that such a connection survives a change of the configuration, of its own or of another project, or the replacement of its own service. In the preflight phase `starshift` shall report the finding `ing.close_delay_exceeds_drain` (`info`) for each routed service whose `drain_timeout` is shorter than the delay in effect on the server.
>
> | Connections | At a traffic switch | At a change of the configuration |
> |---|---|---|
> | Of a service whose container stays in the routes | Not touched | Stay on their container for the delay and are then closed |
> | Of a service whose container is taken out of the routes | Stay on the old container and count as requests in flight (ING-032). They are cut when it stops, no later than the drain timeout plus the stop timeout after the switch | Stay on the old container and count as requests in flight (ING-032). With a delay shorter than the drain timeout the ingress closes them with a close frame before the container is stopped; with a longer delay they are cut when it stops |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-034-1 | Present | `stream_close_delay: 0s` and a WebSocket connection to `web`, which is replaced: the client receives a close frame at the switch, its new connection is answered by the new release, and the drain does not wait for the connection. |
| ING-034-1 | Proposed | A WebSocket connection to `web`, which is replaced, with `drain_timeout: 30s`: the connection stays on the old container, the drain waits for it, it is closed no later than the drain timeout plus the stop timeout after the switch, and a new connection is answered by the new release. |
| ING-034-2 | Present | `stream_close_delay: 10s` and a WebSocket connection of another project on the same server while `web` is replaced: that connection stays open for about `10s` after the switch and is then closed with a close frame. |
| ING-034-2 | Proposed | `stream_close_delay: 10s` and a WebSocket connection of another project on the same server while a release removes a route of `web`: that connection stays open for about `10s` after the change and is then closed with a close frame. |
| ING-034-4 | New | A WebSocket connection of another project on the same server while `web` is replaced by a deployment that changes no route: the connection stays open and receives no close frame. |

**ING-035 Limits of the traffic switch.** Rows 1, 2, 3 and 5 change, and row 9 is new.

| No. | | Limit / What a user sees |
|---|---|---|
| 1 | Present | Every change of the ingress configuration on a server acts on the connections of every project there: a traffic switch, maintenance mode, the first deployment of another project, a removed route, a change of settings of the shared ingress / WebSocket connections are closed as ING-034 states. Requests in progress, server-sent event streams included, finish under the configuration they started with |
| 1 | Proposed | Every change of the ingress configuration on a server acts on the connections of every project there: the first deployment of a service, an added or removed route, a changed host name or TLS setting, maintenance mode, a service that is stopped, started or replaced stop-first, a change of settings of the shared ingress. A traffic switch is no such change (ING-030) / Unchanged |
| 2 | Present | The guarantee covers a request that the ingress has passed to an upstream (ING-023). A request that the ingress accepted and had not yet passed to an upstream when a change was made is not protected, such as a request on a connection that was just opened or an upload that is still being buffered / It can fail, for example with status 502 or with a connection that is closed without a response. The test of ING-036 measures how many such requests fail |
| 2 | Proposed | The guarantee covers a request from its admission to a container (ING-049). At a traffic switch every request is admitted to the old or to the new container, so none is unprotected. A request that the ingress accepted and had not yet admitted when a change of the configuration was made is not protected, such as a request on a connection that was just opened / At a change of the configuration it can fail, for example with status 502 or with a connection that is closed without a response. The test of ING-036 measures how many such requests fail at a change of the configuration |
| 3 | Present | Requests and long-lived connections still open on the old container when the drain timeout ends / They are cut when the container stops |
| 3 | Proposed | Requests and long-lived connections still open on the old container when the drain timeout ends, the WebSocket connections of a replaced service among them / Unchanged |
| 5 | Present | A run that ended after a traffic switch leaves the former container to the next run / That run retires it without the drain; requests still open on it get the stop timeout |
| 5 | Proposed | A run that ended after a traffic switch leaves the former container to the next run / The former container keeps running until that run, which drains and retires it (ING-032) |
| 9 | New | The ingress counts the requests of a container in its memory / After a restart or a replacement of the ingress container nothing is counted for a former container; its connections were closed with the restart |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-035-1 | Present | A WebSocket connection of project B through the ingress, with `stream_close_delay: 0s`, and a deployment of project A on the same server: the connection of B is closed by the ingress with a close frame, and a new connection of B succeeds at once. |
| ING-035-1 | Proposed | A WebSocket connection of project B through the ingress, with `stream_close_delay: 0s`, and the first deployment of project A on the same server, which adds its routes: the connection of B is closed by the ingress with a close frame, and a new connection of B succeeds at once. |
| ING-035-4 | Withdrawn | The upload is covered: case ING-032-6 |
| ING-035-5 | Present | A request on a connection opened at the moment of a traffic switch ends without a response before the ingress has passed it to an upstream: the documentation of the guarantee names this case as not covered, and no request that a container had received fails. |
| ING-035-5 | Proposed | A request on a connection opened at the moment at which a release adds a route ends without a response before the ingress has admitted it: the documentation of the guarantee names this case as not covered, and no request that a container had received fails. |

**ING-036 Acceptance test of the traffic switch.** Proposed first paragraph:

> The test suite of `starshift` shall contain the test below, and an image of the ingress shall be published by the project (DST-044) only if the test passes with it on amd64 and on arm64, over IPv4 and over IPv6. The test passes when, in 100 switches, no request to A or B fails and no other failure of the table occurs. A request that fails at a change of the configuration of the table before the ingress admitted it falls under limit 2 of ING-035: it does not fail the test, and the test shall record the number of such requests as a measured value of its result. The harness is valid only if each negative control records at least one failure.

This wording follows the recommended answer to R-3. The rows `Arrangement`, `Load on A`, `Load on B`, `Switches` and `Negative controls` are unchanged.

| | Row |
|---|---|
| New, `Changes of the configuration` | After the switches, 20 changes of the ingress configuration under the same load, one every `45s`: a route of a third application C, which receives no load, is added and removed in turn |
| Present, `Failed requests` | A request to A or B without a complete and correct 2xx response has failed: a connection error, a TLS error, a reset, a timeout, any 4xx or 5xx status, a truncated body, a wrong checksum. A failed request whose identifier A or B recorded was passed to an upstream. A failed request that neither recorded failed before it reached an upstream only if it was sent between `1s` before the readiness check of the new container passed and `1s` after the reported time of the switch; otherwise it counts as passed to an upstream |
| Proposed, `Failed requests` | A request to A or B without a complete and correct 2xx response has failed: a connection error, a TLS error, a reset, a timeout, any 4xx or 5xx status, a truncated body, a wrong checksum. During the switches every failed request fails the test. During the changes of the configuration, a failed request whose identifier A or B recorded fails the test; a failed request that neither recorded counts as failed before its admission only if it was sent between `1s` before and `1s` after the reported time of a change, and fails the test otherwise |
| Present, `Other failures` | A request answered by a new container before its readiness check passed. A new request answered by the old release more than `1s` after the reported time of the switch. A server-sent event stream of B that is closed. A WebSocket connection of B that ends other than by a close frame of the ingress after a change of its configuration, or whose reconnection fails |
| Proposed, `Other failures` | A request answered by a new container before its readiness check passed. A new request answered by the old release more than `1s` after the reported time of the switch. A server-sent event stream of B that is closed. A WebSocket connection of B that is closed during the switches. A WebSocket connection of B that ends during the changes of the configuration other than by a close frame of the ingress, or whose reconnection fails |
| Present, `Long-lived connections on A` | With `stream_close_delay: 0s`, a WebSocket connection to A is closed by the ingress with a close frame at the switch and its reconnection reaches the new release. A server-sent event stream to A stays open until the drain timeout and is closed no later than the drain timeout plus the stop timeout after the switch |
| Proposed, `Long-lived connections on A` | A WebSocket connection and a server-sent event stream to A stay open on the old container until the drain timeout and are closed no later than the drain timeout plus the stop timeout after the switch. A new WebSocket connection to A reaches the new release |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-036-1 | Proposed | The arrangement of the test with a candidate image, on amd64 over IPv6: in 100 consecutive replacements no request fails and no other failure is recorded, and the result states the number of requests that failed before their admission at the changes of the configuration and names the image and the kernel of the machine. |
| ING-036-2 | Unchanged | |
| ING-036-3 | Present | A Caddy version with which a request that was passed to an upstream fails in the test: it is not named as the tested version of a release of `starshift`. |
| ING-036-3 | Proposed | A candidate image with which a request fails at a switch in the test: it is not published, and the tag of its line is not moved. |
| ING-036-4 | Present | A run of the test in which three requests fail that neither application recorded, each sent within `1s` before the reported time of a switch, and nothing else fails: the test passes and its result gives the measured value 3. |
| ING-036-4 | Proposed | A run of the test in which three requests fail that neither application recorded, each sent within `1s` of the reported time of a change of the configuration, and nothing else fails: the test passes and its result gives the measured value 3. |
| ING-036-5 | Present | A run of the test in which a request that neither application recorded fails `10s` after the reported time of a switch: it counts as passed to an upstream, and the test fails. |
| ING-036-5 | Proposed | A run of the test in which one request fails during the switches, whether an application recorded it or not: the test fails. |
| ING-036-6 | Proposed | As ING-036-1, on arm64 over IPv6. |
| ING-036-7 | New | A run of the test in which a WebSocket connection of B is closed during the switches: the test fails. |

**ING-040 `starshift ingress status`.** One row of the first table changes.

| | Row `Image` |
|---|---|
| Present | Digest, Caddy version, tested and minimum supported version, the modules that are not part of the official image, with their versions, and that an upgrade is available when the image is not the one that `ingress upgrade` would apply |
| Proposed | The recorded digest; for an image of the project its precise tag; the Caddy version and the minimum supported version; the line and the version of the switch module and the lines that this build of `starshift` supports; the further modules that are not part of the Caddy distribution, with their versions; whether the image is fixed or follows the line; the digest that the tag of the line names now, or `unknown` when the registry did not answer (ING-002); and the digest of the image that the last upgrade replaced |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-040-4 | Present | A running ingress whose image was built with one additional module: `ingress status` lists the module and its version. |
| ING-040-4 | Proposed | A running ingress whose image was built with the switch module and one further module: `ingress status` lists both with their versions and the line of the switch module. |
| ING-040-7 | New | A server that was upgraded from one image of line 1 to another: `ingress status` shows the precise tag and the digest of the running image, that it follows the line, and the digest of the image that the upgrade replaced. |

**ING-042 `starshift ingress upgrade`.** The first paragraph changes.

| | Wording |
|---|---|
| Present | `starshift ingress upgrade [--yes] [--batch-size <n>] [--skip-hook <name>]` shall replace the ingress container by one of another image: `ingress.image` or, when the key is not set, the default ingress image of the release of `starshift` in use. No other command changes the image, and none does so implicitly; a server whose ingress runs the target image needs no change. Before it takes the server-wide lock on any server, the command reads the servers, prints the plan (per server the running and the target version and digest, the projects, environments and host names that are interrupted, and the statements of ING-044) and asks for confirmation ([15-cli-and-output.md](../spec/15-cli-and-output.md), CLI-014). |
| Proposed | `starshift ingress upgrade [--yes] [--batch-size <n>] [--skip-hook <name>]` shall replace the ingress container by one of another image: the fixed image of `ingress.image` or, when the key is not set, the image that the tag of the highest supported line names when the command starts (ING-002). The command resolves the target once, to one digest for all selected servers, and records that digest with the settings in effect of each server that it upgrades. No other command changes the image, and none does so implicitly; a server whose ingress runs the target digest needs no change. Before it takes the server-wide lock on any server, the command reads the servers, pulls the target image, prints the plan (per server the running and the target image, each with its digest, its Caddy version and the version and line of its switch module, a statement where the target is older than the running image, the projects, environments and host names that are interrupted, and the statements of ING-044) and asks for confirmation ([15-cli-and-output.md](../spec/15-cli-and-output.md), CLI-014). |

| | Row of the table of steps |
|---|---|
| Present | 2. Pull / The target image is pulled by digest |
| Proposed | 2. Pull / The target image is pulled by its digest where the server does not hold it yet |

| | Row of the table of outcomes |
|---|---|
| New | The target cannot be resolved because the registry does not answer (`ing.image_unresolved`), before anything changed / 4 |

| Case | Change | Case in one sentence |
|---|---|---|
| ING-042-1 | Present | The ingress of a server runs Caddy 2.11.9, and `ingress.image` names a later version that passes all checks: after `ingress upgrade --yes` the ingress container runs the new digest, every host name answers as before, no certificate was obtained again, `ingress status` shows the new digest in effect, exit class 0. |
| ING-042-1 | Proposed | The ingress of a server runs an image of line 1 with Caddy 2.11.9, and the tag of the line names an image with a later Caddy version that passes all checks: after `ingress upgrade --yes` the ingress container runs the new digest, every host name answers as before, no certificate was obtained again, `ingress status` shows the new digest as recorded, exit class 0. |
| ING-042-7 | Present | No `ingress.image` key, and a server whose ingress runs the image that an earlier release of `starshift` named: `ingress status` reports that an upgrade is available, and after `ingress upgrade --yes` the ingress container runs the digest that the release in use names. |
| ING-042-7 | Proposed | No `ingress.image` key, and a server whose ingress runs an earlier image of line 1 than the tag of the line names: `ingress status` reports `ing.image_update_available` with both digests, and after `ingress upgrade --yes` the ingress container runs the digest that the tag named when the command started. |
| ING-042-8 | New | The image that a server runs was withdrawn, so the tag of the line names the image before it: the plan of `ingress upgrade` states that the target is older than the running image, and after the confirmation the ingress runs the target. |
| ING-042-9 | New | After an upgrade, `ingress.image` is set to the digest that `ingress status` shows for the replaced image, and `ingress upgrade --yes` runs: the ingress runs that digest again without a pull, and no command reports `ing.image_update_available` afterwards. |
| ING-042-10 | New | Three servers, and the tag of the line is moved after the plan was confirmed: all three run the digest of the plan. |

**ING-048 Findings of the ingress.** Rows are added and one is removed. One sentence is added to the first paragraph.

| | Wording |
|---|---|
| Added | `ing.image_update_available` is reported where ING-002 states, and not by the preflight phase of other operations. |

| | Row |
|---|---|
| Removed | `ing.version_untested` / `warning` / ING-002 |
| New | `ing.module_missing` / `blocking` / ING-002, ING-003 |
| New | `ing.module_incompatible` / `blocking` / ING-002, ING-003 |
| New | `ing.image_update_available` / `info` / ING-002 |
| New | `ing.image_unresolved` / `blocking` / ING-002 |
| New | `ing.pointer_unreadable` / `blocking` / ING-019 |

**ING-049 The switch module.** New, tier `Core`, in section 5, "The traffic switch":

> The ingress shall contain the switch module of the project (DST-043). For every request that a route forwards, the module shall choose the current container of the service at one moment, the admission, and the request shall be served by that container alone, whatever changes afterwards. The module shall count the request against that container from the admission until the request has ended completely: until the response was passed on to its last byte, an upgraded connection has closed, the ingress gave up, or the client left. It shall take the current container of a service from the pointer file of the service (ING-014) and from nothing else, and shall read the file when the ingress starts, when the ingress loads a configuration, and when `starshift` asks for it in a traffic switch (ING-030). A pointer file that is missing or does not hold exactly one upstream alias changes nothing in a running ingress; an ingress that has not read the file with success since its start answers the routes of the service with status 503 (ING-019). The module shall read nothing from a disk for a request.

| Case | Case in one sentence |
|---|---|
| ING-049-1 | A request is held between its admission and the connection to its container while a traffic switch is made: it is answered by the old container, and the drain waits for it. |
| ING-049-2 | A request is admitted to the old container, its first attempt to connect fails, and a traffic switch is made before the next attempt: every attempt goes to the old container, and the new container does not receive the request. |
| ING-049-3 | 1,000 requests are admitted from many connections while 100 traffic switches are made between two containers: every request is answered by the container that it was admitted to, and after the last request has ended the ingress reports no request for either container. |
| ING-049-4 | A change of the ingress configuration for another project is loaded while requests of `web` are in progress on a container that was taken out of the routes: the ingress still reports them, and the drain ends when the last has ended. |
| ING-049-5 | A route of `web` is removed and added again by two releases while a request of the removed route is in progress: the ingress reports the request until it has ended. |
| ING-049-6 | The ingress serves 10,000 requests for one route, with the calls of the ingress process to the operating system recorded: no file is opened for a request. |

### 07. TLS and request handling

**TLS-023 Order of evaluation.** One row changes.

| | Row 9 |
|---|---|
| Present | `max_body_size`, the snippets of the route ([06-ingress.md](../spec/06-ingress.md), ING-013), then forwarding to the service / 413, or the answer of the service |
| Proposed | `max_body_size`, the snippets of the route ([06-ingress.md](../spec/06-ingress.md), ING-013), then the admission of the request to the current container of the service (ING-049) and the forwarding to it / 413, or the answer of the service |

**TLS-008 DNS validation with an operator-supplied image.** The wording of the requirement stays. One case names the image differently.

| Case | Change | Case in one sentence |
|---|---|---|
| TLS-008-2 | Present | The same configuration with the official ingress image on `s2`: in the preflight phase of `deploy`, `tls.dns_validation_missing` names `s2`, nothing changes on either server, and the command ends with exit class 4. |
| TLS-008-2 | Proposed | The same configuration with the image of the supported line, which holds no module of a DNS provider, on `s2`: in the preflight phase of `deploy`, `tls.dns_validation_missing` names `s2`, nothing changes on either server, and the command ends with exit class 4. |

### 03. Build and images

**IMG-008 Digest references and tags.** One sentence is added after the first.

| | Wording |
|---|---|
| Added | The digest of the ingress image is the one that the server records. It is established when the ingress is created or upgraded: `starshift` asks the registry, through the Docker Engine of the server, which digest the tag of the supported line or a fixed precise tag names (ING-002, ING-003). The question pulls nothing, and the pull that follows names the digest. |

### 15. Command line and output

**CLI-041 The `version` command.** One row changes.

| | Row `Ingress` |
|---|---|
| Present | Ingress / `ingress` / The Caddy version and the image digest of the default ingress image |
| Proposed | Ingress / `ingress` / The repository of the ingress image, the lines that this version supports, and the minimum supported version of Caddy |

| Case | Change | Case in one sentence |
|---|---|---|
| CLI-041-5 | New | `starshift version --output json` names the repository `ghcr.io/brmnl/starshift-ingress` and the line 1 in `ingress`, and no digest. |

### 16. Security

**SEC-009 Explicit updates only.** One sentence and one row change.

| | Wording |
|---|---|
| Present | The release notes shall state every change of a pinned digest and the version of the component behind it |
| Proposed | The release notes shall state every change of a pinned digest and the version of the component behind it, and every change of the supported lines of the ingress image |

| | Row |
|---|---|
| Present | A running ingress container, because a newer release of `starshift` pins a newer image / `ingress status` reports the difference, `ingress upgrade` applies it ([06-ingress.md](../spec/06-ingress.md), ING-040, ING-042) |
| Proposed | A running ingress container, because the project has published a newer image of its line or because another version of `starshift` is in use / The finding `ing.image_update_available` reports the newer image, `ingress upgrade` applies it ([06-ingress.md](../spec/06-ingress.md), ING-002, ING-042) |

| Case | Change | Case in one sentence |
|---|---|---|
| SEC-009-1 | Present | A server whose ingress runs the image pinned by an earlier release of `starshift` that the current release still supports: `deploy` with the current release leaves the same ingress container in place, and `ingress status` reports that an upgrade is available. |
| SEC-009-1 | Proposed | A server whose ingress runs an earlier image of the line than its tag names: `deploy` leaves the same ingress container in place, with the same image, and reports `ing.image_update_available` in its final report. |

**SEC-019 Images of managed components.** Proposed text:

> A managed component is a component that `starshift` starts for its own purposes: the ingress, whose image the project builds from Caddy and its switch module (DST-043), and the local registry, whose image is that of a third party. `starshift` shall pull and start the images of managed components by digest and never by a tag alone. The digest of the image of the local registry is a constant of each release of `starshift`, listed in its release notes and compatibility matrix ([17-distribution-and-compatibility.md](../spec/17-distribution-and-compatibility.md), DST-022, DST-040). The digest of the ingress image is no constant of a release: it is established on each server when its ingress is created or upgraded and is recorded there ([06-ingress.md](../spec/06-ingress.md), ING-002). The keys that name another image accept only the references that their requirements state ([06-ingress.md](../spec/06-ingress.md), ING-003; [03-build-and-images.md](../spec/03-build-and-images.md), IMG-033).

| Case | Change | Case in one sentence |
|---|---|---|
| SEC-019-1 | Present | A server without an ingress: after `ingress setup` the image reference of the ingress container, as Docker reports it, contains the digest that the release of `starshift` pins. |
| SEC-019-1 | Proposed | A server without an ingress: after `ingress setup` the image reference of the ingress container, as Docker reports it, contains the digest that the settings in effect record, and no container was created from a tag. |
| SEC-019-2 | New | The tag of the line is moved to another image after an ingress was created: a restart of the server and a replacement of the ingress container by `ingress setup` both run the recorded digest. |

**SEC-020 Network connections.** One row changes.

| | Row 2, column `Connection` |
|---|---|
| Present | To the registries that the configuration names, to the registries of the images of managed components (SEC-019), and to the token and storage services to which such a registry directs its client |
| Proposed | To the registries that the configuration names, to the registries of the images of managed components (SEC-019), and to the token and storage services to which such a registry directs its client. Among them is the question of the Docker daemon of a server to the registry of the ingress image, which digest a tag names (ING-002); `starshift` itself asks no registry |

| Case | Change | Case in one sentence |
|---|---|---|
| SEC-020-5 | New | `deploy` to a server with an installed ingress, with the outgoing connections of the operator machine and of the server recorded: the operator machine opens no connection to the registry of the ingress image, and the Docker daemon of the server opens one, which downloads no layer. |

**SEC-027 Tested security properties.** One row changes.

| | Row |
|---|---|
| Present | The administration endpoint of the ingress ([06-ingress.md](../spec/06-ingress.md), ING-009) / Connection attempts from application containers and from outside the server |
| Proposed | The administration endpoint of the ingress ([06-ingress.md](../spec/06-ingress.md), ING-009) / Connection attempts from application containers and from outside the server; requests for the paths of the switch module on the HTTP and HTTPS ports |

**SEC-029 Response targets and supported versions.** One row changes.

| | Row |
|---|---|
| Present | Vulnerability in a managed component that affects deployments made with the pinned version / A release of `starshift` with a new pin follows, and the advisory names the command that applies it |
| Proposed | Vulnerability in a managed component that affects deployments / For the ingress, the project publishes an image with the corrected version (DST-044); no release of `starshift` is needed, and the advisory names the precise tag of the image and `starshift ingress upgrade`. For the local registry, a release of `starshift` with a new pin follows, and the advisory names it |

| Case | Change | Case in one sentence |
|---|---|---|
| SEC-029-2 | Present | A vulnerability in the pinned Caddy version that affects the generated ingress configuration: the release notes of the fixed release of `starshift` name the new digest and `ingress upgrade` as the command that applies it. |
| SEC-029-2 | Proposed | A vulnerability in a Caddy version that affects the generated ingress configuration, corrected by a release of Caddy: the project publishes an image with that release without a release of `starshift`, and its advisory names the precise tag of the image and `ingress upgrade` as the command that applies it. |

**SEC-030 Dependency policy.** Two sentences are added at the end of the first paragraph.

| | Wording |
|---|---|
| Added | The switch module of the ingress ([06-ingress.md](../spec/06-ingress.md), ING-049) is a Go module of its own and no part of the binary of `starshift`: it does not count towards the limit. It shall add no Go module to the program of the ingress but itself, and the build of the ingress image shall fail when the modules of the built program differ from those of the Caddy version in anything else (DST-043). |

| Case | Change | Case in one sentence |
|---|---|---|
| SEC-030-3 | New | A change that makes the switch module import a package outside the standard library and Caddy: the checks of the change fail and name the package. |

**SEC-031 Vulnerability and integrity checks.** Two rows change.

| | Row |
|---|---|
| Present | Verification of all dependencies against their recorded checksums and against the public checksum database of the language ecosystem / For every change |
| Proposed | Verification of all dependencies of `starshift` and of the switch module against their recorded checksums and against the public checksum database of the language ecosystem / For every change |
| Present | A vulnerability check that reports known vulnerabilities in code that `starshift` can reach / For every change, and daily against the latest release |
| Proposed | A vulnerability check that reports known vulnerabilities in code that `starshift` or the program of the ingress image can reach / For every change, and daily against the latest release and against the image that the tag of each supported line names |

### 17. Distribution and compatibility

**DST-002 Artefacts of a release.** One sentence is added after the first.

| | Wording |
|---|---|
| Added | The image of the ingress is no artefact of a release: the project publishes it at other times and by another pipeline (DST-043, DST-044), and a release builds no image. |

**DST-009 Integrity of releases.** The first two sentences change.

| | Wording |
|---|---|
| Present | Artefacts shall be produced only by the release pipeline, from a tag of the repository `brmnl/starshift`; none is built or uploaded by hand. A published artefact shall never be replaced: a faulty release is marked as withdrawn in its release notes and followed by a new version. |
| Proposed | Artefacts shall be produced only by the release pipeline, from a tag of the repository `brmnl/starshift`, and images of the ingress only by the image pipeline, from a commit of its main branch (DST-044); none is built or uploaded by hand. A published artefact shall never be replaced, and a precise tag of the ingress image shall never be moved or deleted: a faulty release is marked as withdrawn in its release notes and followed by a new version, and a faulty image is withdrawn as DST-044 states. |

**DST-019 Server platforms.** One cell of the second table changes.

| | Row `Container suite`, column `Runs for` |
|---|---|
| Present | Every Tier 1 distribution on amd64 and on arm64, with Docker Engine and the ingress image at the minimum and at the newest supported version (DST-021) |
| Proposed | Every Tier 1 distribution on amd64 and on arm64, with Docker Engine at the minimum and at the newest supported version and with the image that the tag of each supported line of the ingress names (DST-021) |

Case DST-019-1 follows: "each with Docker Engine at the minimum and at the newest supported version and with the newest image of each supported line of the ingress" in place of "each with Docker Engine and the ingress image at the minimum and at the newest supported version".

**DST-021 Supported versions of components.** One sentence and one row change.

| | Wording |
|---|---|
| Present | The container suite of every release (DST-019) shall run against the minimum and against the newest supported version of each component of a server, |
| Proposed | The container suite of every release (DST-019) shall run against the minimum and against the newest supported version of Docker Engine and against the newest image of each supported line of the ingress, |

| | Row |
|---|---|
| Present | Ingress image (Caddy) / Server / The minimum and the tested version of the release / [06-ingress.md](../spec/06-ingress.md) (ING-002) |
| Proposed | Ingress image (Caddy with the switch module) / Server / The supported lines of the release, and Caddy at the minimum supported version or later / [06-ingress.md](../spec/06-ingress.md) (ING-002) |

Case DST-021-1 follows the sentence.

**DST-022 Compatibility matrix.** One row changes.

| | Row |
|---|---|
| Present | Caddy / Supported version, pinned version and digest |
| Proposed | Ingress image / The repository, the supported lines, the minimum supported version of Caddy, and, for information, the precise tag and the digest of the image that the tag of each line named when the release was tested |

| Case | Change | Case in one sentence |
|---|---|---|
| DST-022-2 | Present | Two consecutive releases pin different Caddy digests: the matrix of each shows the digest that its release pins. |
| DST-022-2 | Proposed | A release that adds line 2 of the ingress image and keeps line 1: its matrix names both lines and, for each, the image that the release was tested with. |

**DST-040 Release notes and upgrade notes.** One row changes.

| | Row |
|---|---|
| Present | The pinned version and digest of each managed component ([16-security.md](../spec/16-security.md), SEC-019), and whether it changed |
| Proposed | The pinned version and digest of the image of the local registry, and the supported lines of the ingress image ([16-security.md](../spec/16-security.md), SEC-019), and whether either changed |

| Case | Change | Case in one sentence |
|---|---|---|
| DST-040-1 | Present | A release pins a new Caddy digest: its release notes name the old and the new version and digest and the command `starshift ingress upgrade`. |
| DST-040-1 | Proposed | A release adds a line of the ingress image: its release notes name the old and the new line and the command `starshift ingress upgrade`, and state for how long the old line stays supported. |

**DST-043 The ingress image.** New, tier `Core`, in section 1:

> The project shall publish the image of the ingress as `ghcr.io/brmnl/starshift-ingress`, readable without an account. An image shall hold the program of Caddy at one exact version, built from the source of that version with the switch module of the project ([06-ingress.md](../spec/06-ingress.md), ING-049) at one exact version and with no other module beyond those of the Caddy distribution; in Release 1 it holds nothing else. Every image shall be one index for `linux/amd64` and `linux/arm64` and shall have the properties of the table. The documentation shall give the commands that verify the signature and the provenance of an image by its digest.
>
> | Property | Value |
> |---|---|
> | Line tag | `line-<n>`: names the newest published image of line `<n>` that is not withdrawn. Only the image pipeline moves it (DST-044) |
> | Precise tag | `<Caddy version>-<module version>-<time>`, such as `2.11.9-1.0.0-20270104T0915Z`: the time is that of the commit that last changed what the image is built from, in UTC. The first number of the module version is the line. A precise tag is never moved and never deleted. No tag `latest` exists |
> | Labels | The precise tag as the version, the commit as the revision, the source repository, the time and the licences, as OCI labels |
> | Base and program | Every base image is pinned by digest. The program is built with a pinned toolchain, with every dependency checked against its recorded checksum, and carries no file capability. The image holds the programs that ING-003 names |
> | Size | The build fails when the compressed image is more than 10 % larger than the official image of the same Caddy version |
> | Signature | A Sigstore keyless signature of the digest, with the identity `https://github.com/brmnl/starshift/.github/workflows/ingress-image.yml@refs/heads/main` and the issuer `https://token.actions.githubusercontent.com` (DST-004) |
> | Bill of materials and provenance | For the digest, stored with the image in the registry, as DST-005 and DST-006 state them for the artefacts of a release |

| Case | Case in one sentence |
|---|---|
| DST-043-1 | On a server of each architecture without registry credentials, the image is pulled by the digest that the tag `line-1` names: the pull succeeds, `caddy version` reports the Caddy version of its precise tag, and `caddy list-modules` lists the switch module and no other module outside the Caddy distribution. |
| DST-043-2 | `cosign verify` for that digest with the identity and the issuer of the table succeeds, and with the identity of another repository or of another workflow it fails. |
| DST-043-3 | The verification of the build provenance for that digest with the image workflow as the signer succeeds and names a commit of the main branch. |
| DST-043-4 | The Go modules of the program are compared with those of the official program of the same Caddy version: the names and versions are equal, and the switch module is the only addition. |
| DST-043-5 | A container of the image with the safety settings of ING-008, as the user `10001`, with all capabilities dropped and a read-only root file system: it starts, binds ports 80 and 443 and answers. |
| DST-043-6 | The compressed size of the image is compared with that of the official image of the same Caddy version: it is at most 10 % larger. |

**DST-044 The image pipeline.** New, tier `Core`, in section 1:

> A workflow of the repository, the image pipeline, shall build and publish an image of the ingress (DST-043) without a manual step whenever the content from which the image is built has changed on the main branch and no image of that content is published, and shall move the tag of the line to it; no image is published by any other path, and no release of `starshift` is needed for one. Updates of the Caddy version, of the base images and of the toolchain shall be proposed automatically, at least daily, and shall be merged without a manual step when the checks of the repository have passed on them. Before an image is published, the tests of the table shall pass on the image that is then published, compared by digest. When the build or a test fails, nothing is published, no tag is created or moved, and the pipeline records the failure as an issue of the repository that names the change, the failed step and the run. An image shall be withdrawn by a change of the repository that lists its precise tag: the pipeline then moves the tag of the line to the newest image that is not listed and never moves it to a listed image; the precise tag of a withdrawn image stays. A published image changes no server ([16-security.md](../spec/16-security.md), SEC-009).
>
> | Test before an image is published | On |
> |---|---|
> | The tests of the switch module, with the race detector | amd64 and arm64 |
> | The properties of DST-043 that can be tested before publishing: the modules of the program, the size, the start under the safety settings of ING-008 | Each architecture of the image |
> | The acceptance test of the traffic switch ([06-ingress.md](../spec/06-ingress.md), ING-036) | amd64 and arm64, over IPv4 and over IPv6 |
> | The tests of the ingress of `starshift`, at its newest release and at the main branch | amd64 |

| Case | Case in one sentence |
|---|---|
| DST-044-1 | A pull request that raises the Caddy version of the switch module is merged: without a further act, an image with that Caddy version is published under a precise tag, and the tag of the line names it. |
| DST-044-2 | A test of the table fails for a candidate image: the registry holds no image and no tag of the candidate, the tag of the line names the same digest as before, and an issue names the failed step and the run. |
| DST-044-3 | The digest of a published image equals the digest of the image that the acceptance test ran against. |
| DST-044-4 | The pipeline runs again without a change of the content: it publishes nothing and moves no tag. |
| DST-044-5 | A pull request from a fork changes the build file of the image: its run builds the image and has no permission to write to the registry. |
| DST-044-6 | The precise tag of the image that the tag of the line names is added to the list of withdrawn images: the tag of the line then names the newest image that is not listed, the precise tag of the withdrawn image still resolves to its digest, and a later run of the pipeline does not move the tag of the line back to it. |
| DST-044-7 | A release of `starshift` is published: its pipeline builds no image, and the tags of the ingress image are the same before and after. |

### 18. Deferred and excluded

| | Row |
|---|---|
| Present | Settings for a web application firewall / The keys `waf` are reserved. An ingress image that contains the module is supplied by digest, built from the documented recipe. |
| Proposed | Settings for a web application firewall / The keys `waf` are reserved. An ingress image that contains the switch module and the firewall module is supplied by digest, built from the documented recipe. |
| Present | Ingress images with plugins, generated from a list in the configuration / The image is built from the documented recipe as an ordinary image and supplied by digest. |
| Proposed | Ingress images with plugins, generated from a list in the configuration / The image is built from the documented recipe as an ordinary image, with the switch module, and supplied by digest. |
| New, excluded | A traffic switch for an ingress image without the switch module / Such an image is refused with `ing.module_missing`. `starshift` has one mechanism and no fallback. / [06](../spec/06-ingress.md) (ING-003) |
| New, excluded | An automatic update of the ingress image of a server / A newer image is reported and is applied only by `ingress upgrade`. / [06](../spec/06-ingress.md) (ING-002, ING-042) |

### 00. Overview

The overview holds no requirements. Its sections follow the amendments above.

| Section | | Wording |
|---|---|---|
| 6.1, last sentence | Present | The guarantee covers a request that the ingress has passed to an upstream, the container that a route points to (ING-023). |
| | Proposed | The guarantee covers a request from the moment at which the ingress admits it to a container (ING-049). A traffic switch reloads nothing, so every request is admitted to the old or to the new container. |
| 6.2, second item | Present | A request that the ingress accepted and has not yet passed to an upstream when a traffic switch is made: it can fail (ING-035). |
| | Proposed | A request that the ingress accepted and has not yet admitted to a container when the ingress configuration is changed, for example by an added route or by maintenance mode: it can fail (ING-035). A traffic switch is no such change. |
| 6.2, third item | Present | WebSocket connections through the ingress of the server, of any project: every change of the ingress configuration closes them after `ingress.stream_close_delay`, by default at once, and clients reconnect (ING-034). |
| | Proposed | WebSocket connections through the ingress of the server, of any project: every change of the ingress configuration closes them after `ingress.stream_close_delay`, by default at once, and clients reconnect (ING-034). A traffic switch closes none; the WebSocket connections of the replaced service end with its old container. |
| 6.2, last paragraph | Present | ING-035 states the limits that concern the ingress, and ING-036 the test that every tested version of the ingress passes: no request that was passed to an upstream fails in it. |
| | Proposed | ING-035 states the limits that concern the ingress, and ING-036 the test that every published image of the ingress passes: no request fails at a traffic switch in it. |
| 6.3, new item | Proposed | replace the image of an ingress because a newer one exists (ING-002, ING-042); |
| 6.5, item 1 | Present | A run that died after a traffic switch leaves the former container to the next run, which retires it without the drain: requests still open on it get only the stop timeout (ING-035). |
| | Proposed | A run that died after a traffic switch leaves the former container to the next run, which drains and retires it; it runs until then (ING-035). |
| 6.5, item 3 | Present | After a change of the ingress with unknown outcome, the next command that uses the ingress of that server replaces the ingress container, |
| | Proposed | After a change of the ingress configuration with unknown outcome, which a traffic switch never is, the next command that uses the ingress of that server replaces the ingress container, |

Sections 4.1, 8 and 10 of the overview, which name the objects on a server, the keys and the requirements of the environment, gain the pointer files, the changed default of `ingress.image` and the registry of the ingress image.

## Effect on the plans and on other documents

Nothing below is edited by this proposal, apart from what the last paragraph names. Step 1 of plan 0003 makes these changes.

- **[docs/design/ingress.md](../design/ingress.md):** the limits at its top; the pointer files in section 2; the requests "load", "idle" and "state" in section 3, with the address `127.0.0.1`; the traffic switch as an operation of its own beside the activation in section 4, and the recorded digest in `settings.json`; the rows on a switch in section 5; the drain of section 8; the handler of section 9, with the directive of the module; the pointer file in sections 10 and 11; and section 12.
- **[docs/design/design.md](../design/design.md):** section 4.2 defines the current container of a service with a route by its pointer file; step 5 of section 5.1 is the traffic switch; row 2 of section 5.7 drains the former container; R4, step 1, names the exact report; section 11 follows the limits.
- **[docs/design/threat-model.md](../design/threat-model.md):** the image pipeline and the line tag as a new path to what a server runs; the requests of the module under P7 and T-39; the pointer files under A7; open point O-03.
- **[docs/known-issues.md](../known-issues.md):** entries 1 and 2 concern only the changes of the configuration that remain.
- **[Plan 0001](../plans/0001-first-release.md):** the gate of step 6 on the traffic switch becomes the acceptance test of every published image; "Repository settings" gains the settings of this proposal.
- **[Plan 0002](../plans/0002-implementation-and-tests.md):** milestone M6 gains ING-049, the package `internal/ingress` its operations for the switch, and work package 6 is carried out by plan 0003. The release workflow of work package 9 builds no image.
- **[docs/README.md](../README.md):** 687 requirements, 49 of them in document 06 and 43 in document 17.
- **Decision records:** a record for the mechanism of the traffic switch, which this proposal carries until then; a record for Caddy as the dependency of the second module ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Dependencies"). [Decision 0013](../decisions/0013-ingress-changes-as-activations-of-generations.md) gains the sentence that a traffic switch is no activation, and [decision 0018](../decisions/0018-keyless-signing-of-release-artefacts.md) the identity of the image pipeline.
- **[AGENTS.md](../../AGENTS.md) and [CONTRIBUTING.md](../../CONTRIBUTING.md):** the second module, its checks and its rules.

Edited together with this proposal: the status of proposal 0001, the tables of the proposals and of the plans, the open decisions, the new facts in [docs/design/assumptions.md](../design/assumptions.md), plan 0003, one sentence and one entry in plan 0002, and one sentence in each of the entries 1 and 2 of the known issues, which name the decision.

## Open decisions that this proposal settles or changes

| No. | Question | Effect of this proposal |
|---|---|---|
| D-076 | The mechanism of the traffic switch | Answered by the maintainer: a module of the project. This proposal carries the answer; the entry is removed |
| D-017 | Section 6.1 of the overview reads stronger than limit 2 of ING-035 | With the amendments, section 6.1 holds for a traffic switch as it is written, and limit 2 concerns changes of the configuration. The entry is settled when the amendments are made |
| D-019 | ING-002 names a tested Caddy version before the acceptance test has run | ING-002 names no tested version any more. An image is published only after the test has passed with it. The entry is settled when the amendments are made |
| D-077 | The address `localhost:2019` in the design | Unchanged in substance. The requests to the module use `127.0.0.1` as well |
| D-078 | A failed reconnection of a WebSocket connection of the other application | The question concerns only the changes of the configuration in the test: at a switch no such connection is closed |
| D-079 | Requests that a common client sends again | The question concerns only the measured value at the changes of the configuration: at a switch every failed request fails the test, with the recommended answer to R-3 |
| D-157 | The default image references and the address of the certificate authority | The ingress image needs no value from the maintainer: its default is the tag of the supported line. The entry stays for the image of the local registry and for the address |

## Remaining decisions for the maintainer

| No. | What it is about | Options and their consequences | Recommendation |
|---|---|---|---|
| R-1 | Some operators need their own Caddy image, for example to obtain certificates through their DNS provider. Such an image does not hold the switch module unless the operator builds it in. What does `starshift` do with it? | a: Own images stay supported, and the module is required. An image without it is refused with a clear finding, and the documentation gives the build recipe. One mechanism exists, and every ingress gives the same guarantee. b: As a, and an image without the module is accepted with a warning: the switch is then made by a reload, with the measured losses. Operators need no build step, but the code and the tests keep two mechanisms, and a server can lose requests at every deployment without anyone noticing the warning. c: Own images are not supported until the release with the firewall. Certificates through a DNS provider are then not possible in the first release | a |
| R-2 | The image can be put together in two ways. The choice decides how fast a new Caddy release reaches the image and what the image contains beside the program. | a: The program is built from the module files of the repository, which name the Caddy version and record the checksum of every dependency, and it is placed on the same minimal Linux base that the official Caddy image uses, with the same certificate and media type packages. One file states the Caddy version, an update is one pull request, and the build does not wait for the official image. The image is put together by the project, so a change of the official image must be followed by hand. b: The program is built with the build tool and the builder variant of the official Caddy image, and the file system of the official image is taken over without its program. The content is that of the official image. Two statements of the Caddy version must then change together, the build waits until the official image of a new Caddy release exists, which is published separately and after the release, and the dependencies are checked against the public checksum database only. The trial built in this way | a |
| R-3 | What does the project promise about lost requests at a traffic switch, and what must the test show before an image is published? | a: The promise is that no request fails at a switch. The test passes only when no request to either application fails in 100 switches. One failed request, also one caused by the test machine, stops the publication of an image until the run of the next day. b: The promise stays as today: no request fails that the ingress has passed on. Requests that fail earlier are counted and judged by a person. An image can then be published with a small number of failed requests | a |
| R-4 | A new server learns from the registry which image is the newest of its line. Whoever could move that tag could give new servers another image. The images are signed. Does `starshift` check the signature before it installs an image? | a: No. The documentation gives the command, and an operator who wants the check fixes an image by digest after verifying it. Nothing new is needed on the operator machine. b: Yes, when the program `cosign` is installed on the operator machine; the plan then states that the signature was verified, and it states that it was not where the program is missing. This needs a connection from the operator machine to the registry and to the signing service, as the verification of application images already does (IMG-041). c: Yes, always. `cosign` becomes a prerequisite of every command that creates or upgrades an ingress | b |

## What the maintainer does once by hand

| Act | Reason |
|---|---|
| After the first run of the image pipeline: set the visibility of the package `starshift-ingress` to public, and check that it is linked to the repository | A package is private when it is first published, only a person with admin rights to it can change that, and the step cannot be undone (F-906). Until then no server can pull the image |
| Add a ruleset for the tags `caddy/v*`: only administrators create them, and they are never moved or deleted | The versions of the module are tags of this form, and the existing rulesets cover `v*` only |
| Add the actions that the image pipeline uses to the allowed actions | The repository allows listed actions only ([plan 0001](../plans/0001-first-release.md), "Repository settings") |
| Agree to the workflow changes of plan 0003 | A change of a workflow, of the configuration of Dependabot and of what a job may write needs the maintainer's word ([AGENTS.md](../../AGENTS.md), "Boundaries"). Among them is the job that lets a pull request of Dependabot be merged without a person |

No secret is created: the pipeline publishes and signs with the token of its own run.

## Alternatives considered

| Alternative | Why not |
|---|---|
| The reload, for the switch as well | The measured losses and the closed connections of every project at every deployment |
| The upstream file of proposal 0001 | No image to build, and no lost request in the measurement. It costs processor time for every request, its drain is two readings and no exact answer, and nothing proves that a request stays on its container. The maintainer decided against it |
| A source of dynamic upstreams as the module | The namespace is marked experimental (F-892), and a source chooses an address without knowing when the request has ended |
| A module that watches the pointer files | A watch does not cross a read-only bind mount reliably, and a switch would have no confirmation |
| A separate repository for the module | Decided: one repository with two Go modules. The harness, the module and the side of `starshift` change together and are tested together |
| A digest of the image as a constant of each release of `starshift` | Decided against: every new Caddy release would need a release of `starshift`. The recorded digest on each server gives the same reproducibility without it |
| A fallback to the reload where the module is missing | Option b of R-1 |
| A second registry for the image | Not needed for the first release. It would double what the pipeline publishes and signs |

## Risks and limits

- **The image pipeline is the only gate.** An update of Caddy is merged, built, tested and published without a person, and the image reaches new servers at once. A fault that the tests do not find is found by users. A withdrawal needs a pull request and its merge.
- **A new server trusts the registry** for the digest behind the line tag, unless R-4 is answered with b or c. The registry offers no tags that cannot be moved (F-285).
- **Two servers of one project can run different images**, when they were created at different times. Each is reproducible by itself. `ingress status` shows the difference, and `ingress upgrade` or a fixed image removes it.
- **The build of the project is not the official program.** It is built from the same source at the same versions of every module, which the build compares; the toolchain and the build machine differ.
- **A late rebuild after a security release of Caddy** leaves servers on their image. The pipeline has no second way. An operator can build an image by the recipe.
- **A release of Caddy without a security advisory waits 7 days** before its update is proposed. A release whose advisory is missing from the database waits as well.
- **The interfaces of Caddy carry no promise of compatibility** (F-896). A release of Caddy can need a change of the module before an image can be built; that change is work by hand.
- **Long-lived connections of the replaced service** keep the old container until the drain timeout and are then cut. A WebSocket client no longer receives a close frame from the ingress at a switch.
- **A restart of the ingress loses the counts.** Nothing is drained afterwards, and nothing needs to be: the restart closed every connection.
- **The changes that remain reloads keep their losses.** A project that changes routes at every deployment gains nothing from this proposal for those deployments.
- **The line of an image ends when a new line appears.** A server under a `starshift` that supports only the old line receives no newer image until `starshift` is upgraded. Nothing on the server tells the operator that the line has ended; the release notes do.
- **The notice costs one question to the registry** for each server in each command that looks for it, and up to `10s` where the registry does not answer.

## Facts

The facts of this proposal are entries of [docs/design/assumptions.md](../design/assumptions.md), all checked on 31 December 2026: F-890 to F-903 on Caddy and on the trial, F-904 to F-906 and F-912 on the registry and on the Engine API, and F-907 to F-911 on Dependabot, the workflow token and attestations.

### Facts not established

| No. | Not established | Depends on it | Settled by |
|---|---|---|---|
| 1 | Whether `ghcr.io` is reachable over IPv6. Docker Hub is (F-288); for `ghcr.io` the point is open in the assumptions | A server that is reachable over IPv6 only cannot create or upgrade its ingress otherwise | A lookup and a pull from a host with IPv6 only, in step 7 of plan 0003. If it fails, the image is also published to a registry that is reachable, which is a further decision |
| 2 | Whether the merge that follows an automatically merged pull request starts a workflow for the event `push` (F-910) | Nothing: the pipeline also runs once a day and publishes what is missing | The first automatic merge |
| 3 | Whether Dependabot proposes the update of a digest alone in practice. Its source does, with exceptions (F-908) | The rebuild after a new digest of a base image | The first weeks of step 8 of plan 0003. Otherwise the daily run compares the digests and opens an issue |
| 4 | Whether a security update of Dependabot is proposed at once for a module file in a folder | The time until a security release of Caddy is built | The first such release after step 8 |
| 5 | The build settings of the official program: its tags and linker settings | That the build of the project differs from the official one in the module only | Reading the release configuration of Caddy in step 2 of plan 0003 |
| 6 | The behaviour of the module with HTTP/3, over IPv6 and on arm64, and in 100 switches | The acceptance test | Step 6 of plan 0003 |
| 7 | Whether the request of F-912 answers for an anonymous client of `ghcr.io` with the digest of the index, on the minimum supported Docker Engine and with both image stores | The resolution of the line tag and the notice | A contract test in step 9 of plan 0003 |
| 8 | Whether the registry limits anonymous questions for a tag | The notice on servers with frequent deployments | Observation; the notice already tolerates an unanswered question |
| 9 | Whether a package that a workflow publishes for the first time is linked to its repository by itself (F-905, F-906) | The first act of the maintainer above | The first publication |
