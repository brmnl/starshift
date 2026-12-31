# 0003. Switch module and ingress image

## Goal

The traffic switch of `starshift` is made by a module of the project in Caddy, as [proposal 0003](../proposals/0003-traffic-switch-by-a-caddy-module.md) states. When the work is complete:

- the repository holds the switch module as a second Go module, with its tests;
- a pipeline of its own builds, tests, signs and publishes the image of the ingress when Caddy publishes a release, when a base image changes or when the module changes, without a manual step;
- `starshift` creates an ingress from the newest image of the line that it supports, records its digest, reports a newer image and replaces an image only by `ingress upgrade`;
- the traffic switch and the drain of `starshift` use the module, behind the internal interface of `internal/ingress`;
- the acceptance test of ING-036 passes on amd64 and arm64 before an image is published.

Not part of this plan: the rest of milestone M6 of [plan 0002](0002-implementation-and-tests.md), which builds the ingress, its activations and its commands; the release workflow of `starshift` (work package 9 of plan 0002), which builds no image; and the web application firewall.

Proposal 0003 is accepted, and its four remaining decisions are answered: R-1 a, R-2 a, R-3 a and R-4 b. Steps 2, 4 and 7 follow R-2, step 5 follows R-3, step 9 follows R-4 and step 11 follows R-1. One answer differs from the body of the proposal: no waiting period applies to an update of Caddy, of a base image or of the toolchain of the image, which changes step 8.

## Steps

Each step is one pull request that does one thing. A step marked **maintainer's word** changes a workflow, the release configuration, a setting of the repository, a dependency or a requirement, and is asked for first ([AGENTS.md](../../AGENTS.md), "Boundaries").

- [x] 1. **Specification, design and decisions.**
  - Contains: the amendments of the proposal to the specification, the cases and the overview, with the answers to R-1 to R-4; the design documents ([ingress.md](../design/ingress.md), [design.md](../design/design.md), [threat-model.md](../design/threat-model.md)); the known issues; plans 0001 and 0002; the count of requirements in [docs/README.md](../README.md); a decision record for the mechanism of the traffic switch; the new Core requirements in `internal/tools/speccheck/pending.txt`.
  - Tested with: `make check`, of which `speccheck` reads the new requirements.
  - Needs: the acceptance of the proposal and the answers to its remaining decisions.
  - **Maintainer's word:** requirements change.
- [x] 2. **The second Go module and its checks.**
  - Contains: the folder `caddy/` with its module file and the program of Caddy at the pinned version, without the switch module yet; the build settings of the official program, read from the release configuration of Caddy and recorded as a fact; `make check` for both modules; the linter configuration of the module with its list of allowed imports; the second table of `internal/rules`; the statements on the module in [AGENTS.md](../../AGENTS.md) and [CONTRIBUTING.md](../../CONTRIBUTING.md); a decision record for Caddy as the dependency of the module.
  - Tested with: `make check` on amd64 and arm64; a test that compares the Go modules of the built program with a recorded list of the official program of the same version.
  - Needs: step 1.
  - **Maintainer's word:** a dependency is added, in the second module. The module file of `starshift` gains no line.
- [x] 3. **The switch module.**
  - Contains: the module, taken from the branch `trial/caddy-module` and brought to production quality: the table with targets, identities and leases; an entry that stays while a lease is left; the handler; the requests "load", "idle" and "state" with the line and the version of the module; the wait of at most `5s`; the pointer files below one directory, with the final line feed; the directive, without the experimental registration of a default order.
  - Tested with: unit tests with the race detector; tests through a real Caddy in the test process (a request halted between admission and upstream, retries, an upgraded connection, a streamed response, a client that leaves, a restart, a damaged and a truncated file, a reload, a route removed and added again, a wait across a reload); a fuzz test of the reading of a pointer file; a benchmark of the admission. The tests carry the `// Spec:` comments of ING-049.
  - Needs: step 2.
- [ ] 4. **The image, built in CI without publishing.**
  - Contains: the build file with every base image by digest, as R-2 a states: the program is built from the module files of `caddy/` with recorded checksums and is placed on the same minimal base as the official image, with the same packages for certificates and media types; the build for `linux/amd64` and `linux/arm64` on the runner of each architecture; the checks of the image: the modules of the program, the size against the official image, the labels, the programs that ING-003 names, the start under the safety settings of ING-008. A job of `ci.yml` runs them for a change below `caddy/`.
  - Tested with: the job itself; a negative test for each check, with an image that breaks it.
  - Needs: step 3.
  - **Maintainer's word:** a workflow changes.
- [ ] 5. **The switch harness against the built image.**
  - Contains: the mechanism `module` of `internal/ingress/switchtest` with the image of step 4 in place of the trial image; the amendments of ING-036: every failed request fails the test during the switches, and the changes of the configuration are a period of their own with a measured value; HTTP/3 in the load (work package 6 of plan 0002). The short form of 10 switches runs in CI for a change below `caddy/` or `internal/ingress`. The measurement of the cost for each request stays on request.
  - Tested with: the negative controls of ING-036, each of which must record a failure; the tests of the harness itself.
  - Needs: step 4.
  - **Maintainer's word:** a workflow changes.
- [ ] 6. **The acceptance test on both architectures.**
  - Contains: a workflow, started on request, that runs the full form of ING-036 against a built image on `ubuntu-24.04` and `ubuntu-24.04-arm`, over IPv4 and over IPv6: 100 switches and the changes of the configuration, about 75 minutes for each of the four jobs. The result is recorded in this plan, in plan 0002 and in the known issues, and the gate of step 6 of [plan 0001](0001-first-release.md) is judged by it.
  - Tested with: the four jobs pass in three consecutive runs before step 7 relies on them.
  - Needs: step 5.
  - **Maintainer's word:** a workflow is added.
- [ ] 7. **The image pipeline: publishing and signing.**
  - Contains: the workflow `ingress-image.yml`. It runs for a change of the main branch below `caddy/`, once a day and on request, and publishes what is missing: the build of step 4, the tests of DST-044 with the workflow of step 6, the push of the image by digest, the precise tag, the signature, the bill of materials and the provenance, then the move of the line tag. On a failure it publishes nothing and opens an issue or adds to the open one. The list of withdrawn images, and the move of the line tag that follows from it. A lookup and a pull over IPv6, to settle whether the registry is reachable that way. The first publication.
  - Tested with: the cases of DST-043 and DST-044 on the published image and on a candidate that fails a test; a run without a change, which publishes nothing; a withdrawal of a test image in a fork or under a test name.
  - Needs: step 6.
  - **Maintainer's word:** a workflow that publishes and signs is added; the actions that it uses are added to the allowed actions; after the first run the maintainer sets the package to public and checks its link to the repository; a ruleset for the tags `caddy/v*` is added.
- [ ] 8. **The automatic rebuild.**
  - Contains: the entries of Dependabot for `caddy/`: the Go modules and the build file, looked at daily and without a waiting period: the delay of 7 days that the project uses for its other dependency updates does not apply to the Caddy dependency of the module, to the base images and to the toolchain of the image; the job that lets a pull request of Dependabot be merged without a person when it changes only pinned versions below `caddy/` and every required check has passed; the jobs of steps 4 and 5 among the required checks; the daily vulnerability check against the image that the line tag names.
  - Tested with: a first update that passes from the proposal of Dependabot to a published image without a manual step; an update that fails a check and stays open. The first weeks show whether the update of a digest alone is proposed and whether an update arrives within a day of a release of Caddy (DST-044-8).
  - Needs: step 7.
  - **Maintainer's word:** the configuration of Dependabot and a workflow change, and a job receives the right to merge.
- [ ] 9. **`starshift`: the line and the image of a server.**
  - Contains: the supported lines as a constant of the build, shown by `version`; the question to the registry through the Docker Engine of the server; the recorded digest in the settings in effect; the creation of an ingress from the image of the line; a fixed image by precise tag or digest; the findings `ing.image_update_available` and `ing.image_unresolved`, with the limit of `10s`; the report of the notice at the end of `deploy` and `rollback`; the verification of R-4 b: where `cosign` is installed on the operator machine, the signature of the resolved digest is verified before the image is used, the plan and the output state the result, an image without `cosign` is installed and stated as not verified, and a signature that is not confirmed refuses the image (`ing.image_signature_invalid`).
  - Tested with: the model server and a registry inside the test environment: a moved tag, a registry that does not answer, two servers in one run, a fixed image. A contract test of the request to the registry on the minimum supported Docker Engine, with both image stores. An operator machine with and without `cosign`, and an image that carries no signature of the image workflow (ING-002-11 to ING-002-13).
  - Needs: step 1; the engine interface and the creation of the ingress of milestone M6. `ingress upgrade` is Release 1 and follows with that tier.
- [ ] 10. **`starshift`: the traffic switch and the drain.**
  - Contains: behind the internal interface of `internal/ingress`: the pointer files and their durable replacement under both locks; the generated configuration with the directive and its order; the switch with its confirmation within `60s`; the drain by the exact answer, with waits of `5s`; the request to load before a container is retired; the definition of the current container by the pointer file.
  - Tested with: the scenarios of plan 0002 at its levels 2 and 4, with an interruption at every step boundary, among them between the rename and the request to load, and during the drain; the cases of ING-030, ING-032 and ING-033 against the image of step 4.
  - Needs: steps 1 and 3; the activation of milestone M6.
- [ ] 11. **`starshift`: the checks.**
  - Contains: `ing.module_missing`, `ing.module_incompatible` and `ing.pointer_unreadable` in the preflight phase, in `ingress status`, in `server check` and in `doctor --remote`; the items of `ingress status` on the image; the checks of ING-003 for a fixed image of an operator; the entries of the reference of error codes.
  - Tested with: an ingress of the official Caddy image, an image of another line, and an emptied pointer file, each in the test server.
  - Needs: steps 9 and 10.
- [ ] 12. **The image pipeline tests the ingress of `starshift`.**
  - Contains: the fourth test of DST-044: the tests of the ingress of `starshift`, at its main branch and, once one exists, at its newest release, against a candidate image.
  - Tested with: a candidate image whose Caddy rejects the generated configuration, built for the test: it is not published.
  - Needs: steps 7 and 10.
  - **Maintainer's word:** a workflow changes.
- [ ] 13. **Documentation.**
  - Contains: the recipe for an image of an operator with the switch module; the commands that verify the signature and the provenance of an image; how a newer image is reported and applied; how an image is withdrawn and how an operator returns to an earlier one; the limits of ING-035.
  - Tested with: the recipe is built in CI, and the image passes the checks of ING-003; the verification commands run against the published image.
  - Needs: steps 7 and 11.

Steps 9 to 11 do not wait for steps 4 to 8: they need the module of step 3 and can be built beside the pipeline.

## Open points

- **Open decisions D-305 to D-308** in [docs/open-decisions.md](../open-decisions.md), which the answers and the amendments met: what follows from a signature that is not confirmed (step 9), the result of an unanswered question for a newer image (step 9), the order of a changed route and the traffic switch (step 10), and the guide for manual recovery (step 13).
- **The facts that are not established**, which the proposal lists with the step that settles each: whether the registry is reachable over IPv6 (step 7), how Dependabot treats a digest and a security update in a folder (step 8), the build settings of the official program (step 2), the behaviour of the module with HTTP/3, over IPv6 and on arm64 (step 6), and the request to the registry through the Engine (step 9).
- **The time of the acceptance test.** Four jobs of about 75 minutes run before every image is published. If the hosted runners prove too uneven for a test that allows no failed request, the cause is examined before the condition is changed; a change of the condition is a change of ING-036.
- **Images of an earlier line.** The pipeline builds the newest line only. Whether an earlier line receives images while a supported release of `starshift` still speaks only that line is decided when a second line is first needed.
- **The trial branch.** `trial/caddy-module` is not merged. Steps 3 and 5 take its code over, and the branch is deleted after step 5.

## Progress and decisions

**31 December 2026.** Open decision D-076 is answered: the traffic switch is made by a module of the project in Caddy, in an image that the project publishes. The layout is decided as well: one repository with two Go modules, the image in the container registry of GitHub, and a rebuild without a manual step when Caddy publishes a release.

**31 December 2026.** The relation of the image to the releases of `starshift` is decided. The image pipeline and the release pipeline are independent. A build of `starshift` supports a line of images and fixes none; a new server gets the newest image of the line and records its digest; an existing server keeps its image until `ingress upgrade`; a configuration can fix an image. The image pipeline is the gate, and an image is withdrawn by a change of the repository.

**31 December 2026.** The trial is measured (F-899 to F-903 in [docs/design/assumptions.md](../design/assumptions.md)): no request failed in 200 switches, and no cost of the module for a request was resolved, on one amd64 machine in the short form. Proposal 0003 is written and waits for acceptance. No step is begun.

**31 December 2026.** Proposal 0003 is accepted with the answers R-1 a, R-2 a, R-3 a and R-4 b, and with no waiting period for an update of Caddy, of a base image or of the toolchain. Step 1 is done: the specification holds ING-049, DST-043 and DST-044 with their cases and the amended requirements, the design documents describe the switch, the drain and the image, and [decision 0023](../decisions/0023-traffic-switch-by-a-module-in-the-ingress.md) records the mechanism. Of what the step names, the lists of milestone M6 and of the packages in plan 0002 are not brought up to date yet; they follow with the first step that changes them. The wording for R-4 b, which the proposal did not give, and three further points are open decisions D-305 to D-308.

**31 December 2026.** Steps 2 and 3 are done, and parts of steps 4 and 5.

- **The Go module** `github.com/brmnl/starshift/caddy` is in the folder `caddy/`: the switch module in `caddy/trafficswitch`, the reading of pointer files in `caddy/internal/pointer`, the table in `caddy/internal/table`, and the program of the image in `caddy/cmd/caddy`. It requires Caddy v2.11.9, the newest release (F-930). [Decision 0024](../decisions/0024-caddy-as-the-dependency-of-the-switch-module.md) records the dependency. `make check` runs every check for both modules, and tests of `internal/rules` keep the two apart and hold the rules of the switch module. The statement on the module in [AGENTS.md](../../AGENTS.md), which step 2 names, is left to the maintainer.
- **The interface of the module** is stated in the package comment of `caddy/trafficswitch` and fixed by golden files of its answers. Four points go beyond the proposal. The generated main file needs the global option `starshift { line 1 }` beside the option `order`; the directory of the pointer files is `/etc/caddy/upstreams` unless the option names another, and one process uses one directory. The identity of a target is a value that is drawn when the table gains its first service, and a number that counts the switches of the whole process: a service that left the table and returned can then never give an identity a second time. The answer to "load" lists every former target that still has a lease, so that a run after an interruption finds the identity of the former container when its own load replaced nothing. A request that reaches the handler of a configuration that is no longer in use, for a service that has left the table, is answered with 503.
- **What Caddy does at a reload** is recorded in F-933: it gives the handlers of the earlier configuration up while their requests are still in progress. A service therefore keeps its own place in the table while a lease is left, which the tests of a removed route show.
- **Step 4, in part.** `caddy/Dockerfile` builds the image for `linux/amd64` and `linux/arm64` with both base images by digest (F-936), with the build settings of the official program (F-931) and on its base (F-932), without `curl`, `libcap` and the file capability. `make ingress-image` builds it under a local name. The job `ingress image` of `ci.yml` builds it on the runner of each architecture, checks it with `TestIngressImage` (the statements of the image, its modules, the programs of ING-003, the start under the safety settings of ING-008) and runs the short form of the switch harness against it. The modules of the program are compared with those of the official program in `make check`. Open in step 4: the comparison of the compressed size with the official image as a check, the check for a file capability, and a negative test for each check. The job is not yet among the required checks.
- **Step 5, in part.** The mechanism `module` of the harness runs against the built image, and with it every failed request and every closed WebSocket connection of the second application fails the test. Open in step 5: the changes of the configuration as a period of their own, HTTP/3 in the load, and the measurement of the cost for each request with the built image. The variants of the trial without slow responses were not taken over.
- **Measured** on one amd64 machine with 4 processors that did other work (F-937 to F-939): in the full form of 100 switches 1,386,761 requests were sent and none failed, and no connection of the second application was closed; the short form of 10 switches sent 47,888 requests without a failure in 4 minutes. The admission takes about 0.1 µs without an allocation. The image has 22.2 MB against 24.8 MB of the official one, with the same 147 Go modules and the switch module. HTTP/3, IPv6 and arm64 are not measured.
- **Open: the vulnerability check.** It reports eight findings in modules that Caddy v2.11.9 requires (F-940, entry 7 of the [known issues](../known-issues.md)), so `make check` fails at that step for `caddy/`. The module file keeps the versions of Caddy, as DST-043 and SEC-030 ask; four of the findings have no corrected version. How the check treats a finding that only a release of Caddy can correct is a question for the maintainer.
