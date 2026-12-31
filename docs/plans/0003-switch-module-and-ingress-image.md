# 0003. Switch module and ingress image

## Goal

The traffic switch of `starshift` is made by a module of the project in Caddy, as [proposal 0003](../proposals/0003-traffic-switch-by-a-caddy-module.md) states. When the work is complete:

- the repository holds the switch module as a second Go module, with its tests;
- a pipeline of its own builds, tests, signs and publishes the image of the ingress when Caddy publishes a release, when a base image changes or when the module changes, without a manual step;
- `starshift` creates an ingress from the newest image of the line that it supports, records its digest, reports a newer image and replaces an image only by `ingress upgrade`;
- the traffic switch and the drain of `starshift` use the module, behind the internal interface of `internal/ingress`;
- the acceptance test of ING-036 passes on amd64 and arm64 before an image is published.

Not part of this plan: the rest of milestone M6 of [plan 0002](0002-implementation-and-tests.md), which builds the ingress, its activations and its commands; the release workflow of `starshift` (work package 9 of plan 0002), which builds no image; and the web application firewall.

Nothing of this plan starts before proposal 0003 is accepted. The proposal names four remaining decisions, R-1 to R-4. Steps 2, 4 and 7 follow R-2, step 5 follows R-3, step 9 follows R-4 and step 11 follows R-1; each is written here for the recommended answer.

## Steps

Each step is one pull request that does one thing. A step marked **maintainer's word** changes a workflow, the release configuration, a setting of the repository, a dependency or a requirement, and is asked for first ([AGENTS.md](../../AGENTS.md), "Boundaries").

- [ ] 1. **Specification, design and decisions.**
  - Contains: the amendments of the proposal to the specification, the cases and the overview, with the answers to R-1 to R-4; the design documents ([ingress.md](../design/ingress.md), [design.md](../design/design.md), [threat-model.md](../design/threat-model.md)); the known issues; plans 0001 and 0002; the count of requirements in [docs/README.md](../README.md); a decision record for the mechanism of the traffic switch; the new Core requirements in `internal/tools/speccheck/pending.txt`.
  - Tested with: `make check`, of which `speccheck` reads the new requirements.
  - Needs: the acceptance of the proposal and the answers to its remaining decisions.
  - **Maintainer's word:** requirements change.
- [ ] 2. **The second Go module and its checks.**
  - Contains: the folder `caddy/` with its module file and the program of Caddy at the pinned version, without the switch module yet; the build settings of the official program, read from the release configuration of Caddy and recorded as a fact; `make check` for both modules; the linter configuration of the module with its list of allowed imports; the second table of `internal/rules`; the statements on the module in [AGENTS.md](../../AGENTS.md) and [CONTRIBUTING.md](../../CONTRIBUTING.md); a decision record for Caddy as the dependency of the module.
  - Tested with: `make check` on amd64 and arm64; a test that compares the Go modules of the built program with a recorded list of the official program of the same version.
  - Needs: step 1.
  - **Maintainer's word:** a dependency is added, in the second module. The module file of `starshift` gains no line.
- [ ] 3. **The switch module.**
  - Contains: the module, taken from the branch `trial/caddy-module` and brought to production quality: the table with targets, identities and leases; an entry that stays while a lease is left; the handler; the requests "load", "idle" and "state" with the line and the version of the module; the wait of at most `5s`; the pointer files below one directory, with the final line feed; the directive, without the experimental registration of a default order.
  - Tested with: unit tests with the race detector; tests through a real Caddy in the test process (a request halted between admission and upstream, retries, an upgraded connection, a streamed response, a client that leaves, a restart, a damaged and a truncated file, a reload, a route removed and added again, a wait across a reload); a fuzz test of the reading of a pointer file; a benchmark of the admission. The tests carry the `// Spec:` comments of ING-049.
  - Needs: step 2.
- [ ] 4. **The image, built in CI without publishing.**
  - Contains: the build file with every base image by digest; the build for `linux/amd64` and `linux/arm64` on the runner of each architecture; the checks of the image: the modules of the program, the size against the official image, the labels, the programs that ING-003 names, the start under the safety settings of ING-008. A job of `ci.yml` runs them for a change below `caddy/`.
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
  - Contains: the workflow `ingress-image.yml`. It runs for a change of the main branch below `caddy/`, once a day and on request, and publishes what is missing: build, the tests of DST-044 with the workflow of step 6, the push of the image by digest, the precise tag, the signature, the bill of materials and the provenance, then the move of the line tag. On a failure it publishes nothing and opens an issue or adds to the open one. The list of withdrawn images, and the move of the line tag that follows from it. A lookup and a pull over IPv6, to settle whether the registry is reachable that way. The first publication.
  - Tested with: the cases of DST-043 and DST-044 on the published image and on a candidate that fails a test; a run without a change, which publishes nothing; a withdrawal of a test image in a fork or under a test name.
  - Needs: step 6.
  - **Maintainer's word:** a workflow that publishes and signs is added; the actions that it uses are added to the allowed actions; after the first run the maintainer sets the package to public and checks its link to the repository; a ruleset for the tags `caddy/v*` is added.
- [ ] 8. **The automatic rebuild.**
  - Contains: the entries of Dependabot for `caddy/`: the Go modules and the build file, looked at daily, with the delay of 7 days for updates without a security advisory; the job that lets a pull request of Dependabot be merged without a person when it changes only pinned versions below `caddy/` and every required check has passed; the jobs of steps 4 and 5 among the required checks; the daily vulnerability check against the image that the line tag names.
  - Tested with: a first update that passes from the proposal of Dependabot to a published image without a manual step; an update that fails a check and stays open. The first weeks show whether the update of a digest alone is proposed and whether a security update arrives at once.
  - Needs: step 7.
  - **Maintainer's word:** the configuration of Dependabot and a workflow change, and a job receives the right to merge.
- [ ] 9. **`starshift`: the line and the image of a server.**
  - Contains: the supported lines as a constant of the build, shown by `version`; the question to the registry through the Docker Engine of the server; the recorded digest in the settings in effect; the creation of an ingress from the image of the line; a fixed image by precise tag or digest; the findings `ing.image_update_available` and `ing.image_unresolved`, with the limit of `10s`; the report of the notice at the end of `deploy` and `rollback`; the verification of the signature where `cosign` is installed.
  - Tested with: the model server and a registry inside the test environment: a moved tag, a registry that does not answer, two servers in one run, a fixed image. A contract test of the request to the registry on the minimum supported Docker Engine, with both image stores.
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

- **The remaining decisions R-1 to R-4** of the proposal. The answers are entered in step 1.
- **The facts that are not established**, which the proposal lists with the step that settles each: whether the registry is reachable over IPv6 (step 7), how Dependabot treats a digest and a security update in a folder (step 8), the build settings of the official program (step 2), the behaviour of the module with HTTP/3, over IPv6 and on arm64 (step 6), and the request to the registry through the Engine (step 9).
- **The time of the acceptance test.** Four jobs of about 75 minutes run before every image is published. If the hosted runners prove too uneven for a test that allows no failed request, the cause is examined before the condition is changed; a change of the condition is a change of ING-036.
- **Images of an earlier line.** The pipeline builds the newest line only. Whether an earlier line receives images while a supported release of `starshift` still speaks only that line is decided when a second line is first needed.
- **The trial branch.** `trial/caddy-module` is not merged. Steps 3 and 5 take its code over, and the branch is deleted after step 5.

## Progress and decisions

**31 December 2026.** Open decision D-076 is answered: the traffic switch is made by a module of the project in Caddy, in an image that the project publishes. The layout is decided as well: one repository with two Go modules, the image in the container registry of GitHub, and a rebuild without a manual step when Caddy publishes a release.

**31 December 2026.** The relation of the image to the releases of `starshift` is decided. The image pipeline and the release pipeline are independent. A build of `starshift` supports a line of images and fixes none; a new server gets the newest image of the line and records its digest; an existing server keeps its image until `ingress upgrade`; a configuration can fix an image. The image pipeline is the gate, and an image is withdrawn by a change of the repository.

**31 December 2026.** The trial is measured (F-899 to F-903 in [docs/design/assumptions.md](../design/assumptions.md)): no request failed in 200 switches, and no cost of the module for a request was resolved, on one amd64 machine in the short form. Proposal 0003 is written and waits for acceptance. No step is begun.
