# 0001. First release

## Goal

The first public release of `starshift`: the Core tier and then the Release 1 tier of the specification are implemented and tested, and a release is published as [docs/spec/17-distribution-and-compatibility.md](../spec/17-distribution-and-compatibility.md) defines it.

Not part of this plan: what [docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md) lists. Step 7 names the order in which the deferred subjects are taken up afterwards.

## Steps

- [x] 1. Initial project setup: the Go module, the root command and `version`, the checks of `make check`, the workflows, and the folders for decisions, proposals and plans.
- [ ] 2. The implementation and test plan: the order in which the Core requirements are built, the test levels, how fault-injection tests interrupt an operation at every step boundary, milestones and issues.
- [ ] 3. The threat model and the security design.
- [ ] 4. Decision records for the decisions that the design already contains.
- [ ] 5. Implementation of the Core tier, then of the Release 1 tier.
- [ ] 6. Gate before the first public release: the acceptance test of the traffic switch (ING-036) is run, and the number of requests that failed before they reached an upstream is looked at. If it is not close to zero, the traffic switch gets another mechanism behind its internal interface ([docs/design/ingress.md](../design/ingress.md), section 4) before the release. See [docs/known-issues.md](../known-issues.md), entry 1.
- [ ] 7. After the first release, in this order: macOS as a platform of the operator machine; Windows as a platform of the operator machine; the other rows of [docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 1.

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

### Questions on the specification

The setup met these questions while it built `version`. The code holds the reading stated here, and each affected requirement stays `partial` in the list. Each question is answered by the maintainer; an answer that differs changes the code, and one that changes a requirement changes the specification.

| Requirement | Question | Reading in the code |
|---|---|---|
| CLI-041, CFG-012 | Which version number a build reports that was not made from a release tag | `0.0.0-dev` |
| CLI-041, DST-007 | CLI-041 names `built_at` the build time. DST-007 states that no build time is embedded and that the commit time is reported | The commit time; `null` when the build recorded none |
| CLI-041, ING-002 | What `ingress` holds while no Caddy version has passed the acceptance test of ING-036 and no image digest is recorded in [docs/design/assumptions.md](../design/assumptions.md) | `null` |
| CLI-041 | Whether `schemas` lists every schema identifier of the specification or those that the build writes | Those that the build writes |
| CLI-041, CLI-016 | Whether `--short` together with JSON output is an error | A usage error, `usage.conflicting_options`, also when `STARSHIFT_OUTPUT` selects JSON |
| CLI-002, CLI-031 | Which error code a command line without a command has | `usage.unknown_command` |
| CLI-003, CLI-031 | Which error code an argument has that a command does not take | `usage.invalid_value` |
| CLI-002 | Whether `--help` after a word that is no command prints the overview or is a usage error | The overview |
| CLI-010 | Whether an invalid value of `STARSHIFT_OUTPUT` is an error when `--output` is given | An error |
| CLI-016, CLI-030 | Whether an error is also written as text to standard error when the result is a JSON document | Written to both |
| CLI-004, CLI-039 | The completion scripts of cobra request candidates through a hidden command, which CLI-004 does not allow as it stands | The hidden command cannot be reached. To be settled before CLI-039 is built |

### External components

- **HST-047.** The `apt-get` options that enforce "no removal, no upgrade" differ between distribution releases. The setup script is run on every Tier 1 release of DST-019, with a transaction that needs one extra package, before the requirement leaves the list. The facts are F-641 to F-646 in [docs/design/assumptions.md](../design/assumptions.md).
- **Open points of the assumptions.** The section "Open points" of [docs/design/assumptions.md](../design/assumptions.md) holds what is not confirmed yet, with what settles each point. It has 100 points: OpenSSH 12, Docker Engine and its API 22, Docker networking and firewall 11, BuildKit, Buildx and image formats 11, registries 12, Caddy 11, ACME and certificates 3, Linux 11, Go and release tooling 7. A point is settled by the test or the reading that it names, before the first requirement that relies on its fact is implemented; the status of the fact is then updated and the point removed. Step 2 assigns each point to the part of the implementation that needs it.
- **Known issues.** The entries of [docs/known-issues.md](../known-issues.md) are checked again before each release, and the date in the column "Last checked" is updated.

### Project

- **Name.** Before the first release, the name "StarShift" is checked in the package managers through which the tool is distributed (DST-010) and in trade mark registers.
- **Notices.** [NOTICE](../../NOTICE) holds the notice of the project. The licence texts and notices of the modules that a binary contains are added with the release artefacts (DST-002, DST-005).
- **Scorecard badge.** The README gets the badge of the OpenSSF Scorecard after the workflow `scorecard.yml` has published its first result.
- **Closing pull requests automatically.** No workflow closes a pull request that does not meet the contribution rules. The check `policy` fails on it, and the maintainer closes it. A workflow for this is added only if such pull requests become frequent.
- **Tool updates.** The version of `golangci-lint` in the `Makefile` is raised by hand, together with `tools/golangci-lint-checksums.txt`. Whether Dependabot updates the modules of `tools/go.mod`, which are required only through `tool` lines, is seen at its first weekly run.

### Repository settings

These settings are set by hand on GitHub. The repository belongs to a personal account. A setting marked "to confirm" could not be confirmed for such an account from the documentation alone.

General:

- [ ] Description and topics are set.
- [ ] Wikis and Projects are off. Issues are on.
- [ ] Discussions are on, with a category for questions and answers. The issue forms link to it.
- [ ] Only squash merging is allowed, with the pull request title and description as the default message.
- [ ] Head branches are deleted automatically. Auto-merge is allowed.
- [ ] Sign-off is required on web-based commits. To confirm: that the commit of a squash merge then carries a `Signed-off-by` line.
- [ ] Releases are immutable.

Rules for the branch `main`, as a ruleset:

- [ ] Deletion and force pushes are blocked. A linear history is required.
- [ ] A pull request is required, with no required approval while there is one maintainer, and with resolved conversations.
- [ ] The status checks `required` (workflow `ci.yml`) and `policy` (workflow `pr-policy.yml`) are required.
- [ ] Code scanning results are required.
- [ ] Administrators may bypass, for pull requests only.

Rules for the tags `v*`, as a ruleset:

- [ ] Creation is restricted to administrators. Update, deletion and force pushes are blocked.

Actions:

- [ ] The default permissions of the workflow token are read-only.
- [ ] Actions may not create or approve pull requests.
- [ ] Allowed actions: those of GitHub, and `ossf/scorecard-action` and `zizmorcore/zizmor-action`.
- [ ] Actions must be pinned to a full commit hash.
- [ ] Workflows of pull requests from forks need approval for all external contributors.

Security:

- [ ] The dependency graph, Dependabot alerts and Dependabot security updates are on.
- [ ] Secret scanning and push protection are on.
- [ ] Private vulnerability reporting is on. [SECURITY.md](../../SECURITY.md) points to it.
- [ ] The default setup of code scanning stays off: the workflow `codeql.yml` does the scanning.
- [ ] To confirm: a limit of one open pull request for accounts without write access, under the interaction limits.

Done:

- [x] The labels exist (30 December 2026).

## Progress and decisions

**30 December 2026.** Step 1 is complete.

- The repository has no code of conduct file.
- Requirement coverage is enforced through the list of Core requirements that are not complete; `speccheck` fails when the list grows.
- `golangci-lint` runs as the released binary, verified against committed checksums, as its documentation recommends. `govulncheck` and `actionlint` are pinned in `tools/go.mod` and run through `go tool`.
- The workflow that checks pull requests against the contribution rules counts only issues of this repository and ignores merge commits in the sign-off check.
- Every action in the workflows is pinned to the commit of a release that was at least seven days old on this date.
EOF