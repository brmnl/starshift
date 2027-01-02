# 0001. First release

## Goal

The first public release of `starshift`: the Core tier and then the Release 1 tier of the specification are implemented and tested, and a release is published as [docs/spec/17-distribution-and-compatibility.md](../spec/17-distribution-and-compatibility.md) defines it.

Not part of this plan: what [docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md) lists. Step 7 names what is taken up afterwards.

## Steps

- [x] 1. Initial project setup: the Go module, the root command and `version`, the checks of `make check`, the workflows, and the folders for decisions, proposals and plans.
- [x] 2. The implementation and test plan: the order in which the Core requirements are built, the test levels, how fault-injection tests interrupt an operation at every step boundary, milestones and issues. It is [plan 0002](0002-implementation-and-tests.md).
- [x] 3. The threat model and the security design.
- [x] 4. Decision records for the decisions that the design already contains.
- [ ] 5. Implementation of the Core tier, then of the Release 1 tier. It includes the port to macOS on arm64 and the distribution of [proposal 0002](../proposals/0002-platforms-distribution-and-testing.md); the work packages are in [plan 0002](0002-implementation-and-tests.md), "Work packages of proposal 0002".
- [ ] 6. Gate before the first public release: an image of the ingress is published, which needs the acceptance test of the traffic switch (ING-036) to pass with it on both architectures, without a failed request in 100 switches ([plan 0003](0003-switch-module-and-ingress-image.md), steps 6 and 7). The mechanism is decided ([decision 0023](../decisions/0023-traffic-switch-by-a-module-in-the-ingress.md)), and the same test is the gate of every later image (DST-044). See [docs/known-issues.md](../known-issues.md), entry 1, for the changes of the configuration that remain reloads: the result of the test gives the requests that failed before their admission at these changes in two parts, those that the client library sent again by itself and that were then answered, which are stated and not judged, and the others, a failed reconnection of a WebSocket connection of the other application among them (ING-036). The description of the repository is checked against the result. Beside this gate, the complete matrix of proposal 0002 is the gate of this and of every later release: the container suite and the host suite of DST-019, the tests of the operator machine of DST-020, the tests of the packages and the verification of the release artefacts ([plan 0002](0002-implementation-and-tests.md), "Acceptance suite on the Tier 1 platforms"). Every job of the gate runs on the hosted runners. The gate for macOS is the runner `xcode-27`. Two jobs run with the gate and report without blocking a release: the host suite in a Debian 13 virtual machine, and the tests of the operator machine on the runner `macos-26`. The complete matrix also runs once a week, without publishing. Before the first release the list of accepted findings of the vulnerability check for the program of the ingress image (`caddy/vulnerabilities-accepted.txt`, [known issue 7](../known-issues.md)) is reviewed with the maintainer: each line is confirmed again or the release waits for the release of Caddy that corrects it.
- [ ] 7. After the first release: the rows of [docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 1. Native Windows as a platform of the operator machine is one of them and has no date. A Developer ID signature and notarisation of the macOS binary is another: it is no part of Release 1 and is decided after the first release, from what users report.

## State after step 1

| Subject | State |
|---|---|
| Program | `starshift version` and the help. No other command, and no deployment logic |
| Requirement coverage | `internal/tools/speccheck/pending.txt` lists the 508 Core requirements, all as not complete; 16 of them have tests and are marked `partial`. The list only shrinks ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Testing") |
| Dependencies | One direct runtime dependency ([decision 0001](../decisions/0001-cobra-for-the-command-line.md)) |
| Checks | `make check` runs locally and in the workflow `ci.yml`, on Linux amd64 and arm64 |
| Release | No release workflow, no release configuration, no packages and no signing. They are planned with the work on [docs/spec/17-distribution-and-compatibility.md](../spec/17-distribution-and-compatibility.md) in step 5 |
| Integration tests | `make integration` exists. No test carries the build tag `integration` yet, and no workflow runs it |

## Open points

Each point stays here until it is settled.

### Questions for the maintainer

Questions that the work meets are collected in [docs/open-decisions.md](../open-decisions.md), each with its options, a recommendation and the reading that the code holds meanwhile. The readings that the setup took for the version of a development build (`0.0.0-dev`), the empty `ingress` member, the list of schemas and the formats are agreed.

### External components

- **HST-047.** The `apt-get` options that enforce "no removal, no upgrade" differ between distribution releases. The setup script is run on every Tier 1 release of DST-019, with a transaction that needs one extra package, before the requirement leaves the list. The facts are F-641 to F-646 in [docs/design/assumptions.md](../design/assumptions.md).
- **Open points of the assumptions.** The section "Open points" of [docs/design/assumptions.md](../design/assumptions.md) holds what is not confirmed yet, with what settles each point. It had 100 points when this plan was written: OpenSSH 12, Docker Engine and its API 22, Docker networking and firewall 11, BuildKit, Buildx and image formats 11, registries 12, Caddy 11, ACME and certificates 3, Linux 11, Go and release tooling 7. A point is settled by the test or the reading that it names, before the first requirement that relies on its fact is implemented; the status of the fact is then updated and the point removed. [Plan 0002](0002-implementation-and-tests.md) assigns each area to the milestone that needs it.
- **Known issues.** The entries of [docs/known-issues.md](../known-issues.md) are checked again before each release, and the date in the column "Last checked" is updated.

### Project

- **Name.** Before the first release, the name "StarShift" is checked in the package managers through which the tool is distributed (DST-010) and in trade mark registers. The check also covers Homebrew and the RPM-based distributions.
- **Notices.** [NOTICE](../../NOTICE) holds the notice of the project. The licence texts and notices of the modules that a binary contains are added with the release artefacts (DST-002, DST-005).
- **Scorecard badge.** The README gets the badge of the OpenSSF Scorecard after the workflow `scorecard.yml` has published its first result.
- **Closing pull requests automatically.** No workflow closes a pull request that does not meet the contribution rules. The check `policy` fails on it, and the maintainer closes it. A workflow for this is added only if such pull requests become frequent.
- **Tool updates.** The version of `golangci-lint` in the `Makefile` is raised by hand, together with `tools/golangci-lint-checksums.txt`. Dependabot gained support for modules that are required only through `tool` lines on 15 December 2026 (pull request 17256 of its repository); its first weekly run shows whether it updates `tools/go.mod`.

### Repository settings

The settings of the repository on GitHub are not part of the repository, so they are listed here. The repository belongs to a personal account.

Set on 30 December 2026:

- [x] The description and the topics are set. The description names deployment without downtime, which is the goal; step 6 checks it against the result of the acceptance test before the first release.
- [x] Wikis, Projects and Discussions are off. Issues are on. A question is asked through an issue form.
- [x] Only squash merging is allowed, with the title and the description of the pull request as the message.
- [x] Head branches are deleted automatically. Auto-merge is allowed.
- [x] Sign-off is required on web-based commits. The commit of the first squash merge carries the `Signed-off-by` line of the person who merged, which GitHub added.
- [x] Releases are immutable.
- [x] Ruleset `main`: deletion and force pushes are blocked; a linear history is required; a pull request is required, with no required approval while there is one maintainer and with resolved conversations; the status checks `required` (workflow `ci.yml`) and `policy` (workflow `pr-policy.yml`) are required; code scanning results of CodeQL are required; administrators may bypass, for pull requests only.
- [x] Ruleset `tags v*: creation`: only administrators create a tag `v*`.
- [x] Ruleset `tags v*: never moved or deleted`: update, deletion and force pushes of a tag `v*` are blocked for everyone.
- [x] The default permissions of the workflow token are read-only, and Actions may not create or approve pull requests.
- [x] Allowed actions: those of GitHub, and `ossf/scorecard-action` and `zizmorcore/zizmor-action`. A new action is added to this list before a workflow uses it.
- [x] Actions must be pinned to a full commit hash.
- [x] Workflows of pull requests from forks need approval for all external contributors.
- [x] An account without write access can have one open pull request at a time, drafts included. No account is exempt.
- [x] The dependency graph, Dependabot alerts and Dependabot security updates are on. The job `dependency review` needs the dependency graph.
- [x] Secret scanning and push protection are on.
- [x] Private vulnerability reporting is on. [SECURITY.md](../../SECURITY.md) points to it.
- [x] The default setup of code scanning is off: the workflow `codeql.yml` does the scanning.
- [x] The labels exist.

To set before the release workflow of [proposal 0002](../proposals/0002-platforms-distribution-and-testing.md) is added:

- [ ] An account of the Arch User Repository that maintains `starshift-bin` (DST-012), and its SSH key as the secret `AUR_SSH_KEY` of the environment `release`. The job `aur-publish` of `release.yml` pushes the package with it to `ssh://aur@aur.archlinux.org/starshift-bin.git`, the one server outside GitHub that a runner reaches; without the secret it reports the package as not configured and fails nothing. Before the first push, the fingerprints of F-1131 are compared with the AUR home page in a browser, and the guidelines of F-1132 are read.
- [ ] The environment `release` for the jobs `sign`, `publish`, `homebrew-publish` and `aur-publish` of `release.yml`, with the deployment policy "Selected branches and tags" and the one rule for the tags `v*`; no rule for a branch. The token of the run signs, attests and publishes; the environment holds only the keys of the two channels outside GitHub, `HOMEBREW_TAP_KEY` and `AUR_SSH_KEY` (threat model, T-61). A required reviewer may be added: the jobs then wait for an approval after the gate. The job `settings`, which runs for a tag only and which `sign` needs, reads the environment and fails while it does not exist or admits another branch or tag, so no run creates it by naming it. A rehearsal of the pipeline on a pull request or on the schedule names no environment.
- [ ] The actions of the release workflow are added to the allowed actions. `release.yml` uses only actions of GitHub (`actions/checkout`, `actions/setup-go`, `actions/upload-artifact`, `actions/download-artifact`, `actions/attest`), which the list allows already; cosign and nFPM are the release binaries that `make cosign` and `make nfpm` check against `tools/cosign-checksums.txt` and `tools/nfpm-checksums.txt`, not actions. The item is confirmed when the list is looked at.
- [ ] The rulesets `tags v*: creation` and `tags v*: never moved or deleted` stay active: the job `settings` of `release.yml`, which the job `sign` needs, fails while no active ruleset for the tags `v*` holds the rules `creation`, `update`, `deletion` and `non_fast_forward`.
- [ ] The repository `brmnl/homebrew-tap` for the Homebrew tap (DST-041, F-779), public, with a deploy key that may write, whose private key is the secret `HOMEBREW_TAP_KEY` of the environment `release`. The job `homebrew-publish` of `release.yml` pushes `Formula/starshift.rb` with it and writes no other file; without the secret it reports the tap as not configured and fails nothing.

To set for the image pipeline of [proposal 0003](../proposals/0003-traffic-switch-by-a-caddy-module.md) ([plan 0003](0003-switch-module-and-ingress-image.md), step 7):

- [ ] The actions of the image pipeline are added to the allowed actions. The workflows `ingress-image.yml` and `dependabot-merge.yml` use only actions of GitHub (`actions/checkout`, `actions/setup-go`, `actions/upload-artifact`, `actions/download-artifact`, `actions/attest`), which the list allows already; `cosign` is the release binary that the `Makefile` checks against `tools/cosign-checksums.txt`, not an action. The item is confirmed when the list is looked at.
- [ ] A ruleset for the tags `caddy/v*`: only administrators create them, and they are never moved or deleted. It holds the rules `creation` (administrators may bypass it), `update`, `deletion` and `non_fast_forward` for the pattern `refs/tags/caddy/v*`, in one ruleset or in two as for `v*`. The job `plan` of the image pipeline fails while no active ruleset holds the four rules for that pattern.
- [ ] The tag `caddy/v1.0.0` on the commit of the main branch whose switch module has the version 1.0.0, created by an administrator after the ruleset. The image pipeline builds an image only for a version of the module that its tag names; its run of the tag starts the first build.
- [ ] After the first run of the image pipeline: the package `starshift-ingress` is set to public, and its link to the repository is checked (F-906). The job `publish` fails before it moves the tag of the line while the image is not readable without an account; the next run, or a run on request, moves it.
- [ ] Auto-merge stays allowed, and Actions still may not create or approve pull requests: the workflow `dependabot-merge.yml` only turns on the automatic merge of an update of Dependabot below `caddy/` after the gates G1 to G3. The gates G4 to G8 of `ci.yml` are needs of the job `required`, which the ruleset `main` already requires, so no further status check is named in the ruleset. The ruleset `main` does not require a branch to be up to date before the merge; the image pipeline then refuses to publish an image whose tree of `caddy/` no pull request tested as a whole, and the maintainer decides whether to require up-to-date branches.

When a second maintainer joins, the ruleset `main` requires one approval.

## Progress and decisions

**30 December 2026.** Step 1 is complete.

- The repository has no code of conduct file.
- Requirement coverage is enforced through the list of Core requirements that are not complete; `speccheck` fails when the list grows.
- `golangci-lint` runs as the released binary, verified against committed checksums, as its documentation recommends. `govulncheck` and `actionlint` are pinned in `tools/go.mod` and run through `go tool`.
- The workflow that checks pull requests against the contribution rules counts only issues of this repository and ignores merge commits in the sign-off check.
- Every action in the workflows is pinned to the commit of a release that was at least seven days old on this date.
- The repository settings were set as listed under "Repository settings". Discussions stay off, and the issue chooser has no link for questions.
- The notice file keeps the line "The StarShift authors".

**30 December 2026.** Step 2 is complete: plan 0002 holds the order of the work, the test levels, the fault-injection method and the milestones. The measurement of the traffic switch is its task S1 and comes before the ingress is built, so that the gate of step 6 is not met late.

**30 December 2026.** Step 4 is complete. The decisions that the design already contains are recorded in [docs/decisions/](../decisions/README.md):

- [0004](../decisions/0004-go-and-one-static-binary-per-platform.md): Go, and one static binary per platform.
- [0005](../decisions/0005-no-resident-component-on-servers.md): no resident component on servers.
- [0006](../decisions/0006-the-system-openssh-client.md): the system OpenSSH client.
- [0007](../decisions/0007-the-engine-api-over-ssh-and-fixed-scripts.md): the Docker Engine API over the SSH connection, and fixed scripts.
- [0008](../decisions/0008-convergence-from-observation.md): convergence from observation, without a journal.
- [0009](../decisions/0009-one-current-container-changed-by-one-durable-write.md): one current container per service, changed by one durable write.
- [0010](../decisions/0010-the-state-directory.md): the state directory as the only memory outside Docker.
- [0011](../decisions/0011-kernel-locks-held-by-ssh-sessions.md): locks as kernel locks held by a session of the SSH connection.
- [0012](../decisions/0012-one-shared-caddy-container-per-server.md): one shared Caddy container per server as the ingress.
- [0013](../decisions/0013-ingress-changes-as-activations-of-generations.md): every change of the ingress as one activation of a configuration generation.
- [0014](../decisions/0014-stateful-services-change-only-through-an-explicit-update.md): stateful services change only through an explicit update, and only one command deletes a volume.
- [0015](../decisions/0015-images-by-digest-and-version-tags-never-moved.md): images by digest, and version tags that are never moved.
- [0016](../decisions/0016-delivery-without-a-registry.md): delivery without a registry.
- [0017](../decisions/0017-hook-entries-recorded-in-a-gate.md): hook entries recorded in a gate.
- [0018](../decisions/0018-keyless-signing-of-release-artefacts.md): keyless signing of release artefacts.
- [0019](../decisions/0019-developer-certificate-of-origin.md): contributions under the Developer Certificate of Origin.
- [0020](../decisions/0020-pinned-tools-for-the-checks.md): the linter as the released binary, the other tools through `go tool`.
- [0021](../decisions/0021-requirement-coverage-through-a-list-that-only-shrinks.md): requirement coverage through a list that only shrinks.

The numbers 0002 and 0003 belong to the records of the YAML library and the terminal library.

**30 December 2026.** Step 3 is complete: [docs/design/threat-model.md](../design/threat-model.md) holds the threat model that SEC-033 asks for and the security design. Its section 8 lists open points for the maintainer to settle.

**31 December 2026.** [Proposal 0002](../proposals/0002-platforms-distribution-and-testing.md) is accepted. Steps 5 to 7, the check of the name and the repository settings that the release workflow needs follow it. Its remaining decisions are open decisions D-281 to D-292 in [docs/open-decisions.md](../open-decisions.md).

**31 December 2026.** Nine of the remaining decisions of [proposal 0002](../proposals/0002-platforms-distribution-and-testing.md) and open decision D-164 are answered, and the amendments that waited for them are made. For this plan they settle the following:

- The host suite in a Debian 13 virtual machine runs before every release and reports. It never blocks a release.
- The gate for macOS is the runner `xcode-27`, which runs macOS 27. The same tests run on `macos-26` and report without blocking.
- The complete matrix of the gate also runs once a week, without publishing.
- The Homebrew package is a formula that the release workflow writes from a template into the tap repository `brmnl/homebrew-tap` (DST-041). The repository is listed under "Repository settings" and is created together with the release workflow.
- The macOS binary carries no Developer ID signature and is not notarised in Release 1. The question is decided again after the first release, from what users report.

**31 December 2026.** R-3, R-7 and R-11 of the proposal are answered as well. The tests use no library for containers and keep the helper `internal/testserver`. The requirements of distribution keep their tier lines, so the release workflow of step 5 is built with milestone M12. The start time of DST-001 is measured as the median of 20 consecutive starts on the hosted runner of each platform, after one start that is not counted.
