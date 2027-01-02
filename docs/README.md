# StarShift documentation

StarShift (`starshift`) is a command-line tool that builds container images and deploys them to Linux servers over SSH, with Docker Engine on the servers and one shared Caddy container per server for HTTP and HTTPS traffic. It installs no agent on a server.

This folder holds what is to be built and how.

| Folder | Content | Read it to |
|---|---|---|
| [spec/](spec/) | The specification: what a user can observe. 689 requirements in 17 documents, an overview, and the list of what is deferred or excluded | Know what a command, a configuration key or a guarantee is |
| [cases/](cases/) | Test cases, one line each, keyed to the requirements. One file per specification document | Write or check the tests of a requirement |
| [design/](design/) | How the engine achieves the specified behaviour, the threat model and the security design, and the facts about external components that the documents rely on | Implement or change the engine |
| [reference/](reference/) | What is written from the code and published with every release: the list of error codes, each with its exit class, its meaning and its typical next action; [the keys of the configuration](reference/configuration.md) with type, default, accepted values and meaning; [the commands](reference/commands.md) with their options, examples and exit classes; and in [reference/schemas/](reference/schemas/) one JSON Schema file for each kind and major version of the JSON documents, named `<kind>-v<major>.schema.json`, and the schema of the configuration format, `config-v<n>.schema.json`. A test fails when a file differs from the code; `go test ./internal/exit -update` writes the list again, `go test ./internal/cli -update` the commands and the schema files of the documents, and `go test ./internal/config -update` the keys and the schema of the configuration format | Look up an error code, a command, an option, the members of a JSON document or a key of the configuration |
| [install.md](install.md) | The installation from a release on each platform: the verified download of the archive, the install script `install.sh`, Homebrew, the package `starshift-bin` of the Arch User Repository, the `.deb` and `.rpm` packages, and the source archive | Install `starshift` |
| [wsl2.md](wsl2.md) | The use of the Linux binary in WSL2 on Windows, and its known limits | Use `starshift` on Windows |
| [compatibility.md](compatibility.md) | The compatibility matrix: the supported versions of the components, and every platform of Tier 1 with the state of verification that the release workflow establishes | Know what a release supports and what it verified |
| [guides/](guides/) | Procedures for operators that `starshift` does not carry out by itself | Move a stateful service to another server, or go on after the loss of a server |
| [known-issues.md](known-issues.md) | Behaviour of external components that affects a guarantee and is checked again before each release | Know what to recheck before a release |
| [open-decisions.md](open-decisions.md) | Questions that wait for an answer of the maintainer, each with its options and a recommendation | Answer them, or see which reading the code holds meanwhile |
| [decisions/](decisions/README.md) | Decision records: one page per significant technical decision, with its context and consequences | Know why something is the way it is |
| [proposals/](proposals/README.md) | Proposals: one short document per change in behaviour, written before the code | Change what a user can observe |
| [plans/](plans/README.md) | Plans for work that spans several pull requests, with a checklist of steps | Continue work in progress |

## Where to start

1. [spec/00-overview.md](spec/00-overview.md): principles, concepts, names, the lifecycle of a deployment, guarantees and limits, exit classes. It contains no requirements and links to the owner of every rule it summarises.
2. The specification document of the subject at hand. The overview lists the documents with their subjects.
3. [design/design.md](design/design.md) before work on the engine, then [design/locking.md](design/locking.md) and [design/ingress.md](design/ingress.md).
4. [design/threat-model.md](design/threat-model.md) before work on anything that crosses a trust boundary: what is protected, against whom, what is not, and where the code enforces each security property.

## Specification

| Document | Prefix | Requirements |
|---|---|---|
| [00-overview.md](spec/00-overview.md) | none | none |
| [01-configuration.md](spec/01-configuration.md) | `CFG` | 47 |
| [02-servers-and-ssh.md](spec/02-servers-and-ssh.md) | `HST` | 54 |
| [03-build-and-images.md](spec/03-build-and-images.md) | `IMG` | 47 |
| [04-deployment-and-releases.md](spec/04-deployment-and-releases.md) | `REL` | 43 |
| [05-state-locking-and-recovery.md](spec/05-state-locking-and-recovery.md) | `STA` | 28 |
| [06-ingress.md](spec/06-ingress.md) | `ING` | 49 |
| [07-tls-and-request-handling.md](spec/07-tls-and-request-handling.md) | `TLS` | 32 |
| [08-services.md](spec/08-services.md) | `SVC` | 54 |
| [09-stateful-services-and-storage.md](spec/09-stateful-services-and-storage.md) | `DAT` | 45 |
| [10-tasks-and-commands.md](spec/10-tasks-and-commands.md) | `TSK` | 32 |
| [11-networking.md](spec/11-networking.md) | `NET` | 41 |
| [12-secrets.md](spec/12-secrets.md) | `SCT` | 33 |
| [13-hooks.md](spec/13-hooks.md) | `HKS` | 27 |
| [14-operations.md](spec/14-operations.md) | `OPR` | 39 |
| [15-cli-and-output.md](spec/15-cli-and-output.md) | `CLI` | 42 |
| [16-security.md](spec/16-security.md) | `SEC` | 32 |
| [17-distribution-and-compatibility.md](spec/17-distribution-and-compatibility.md) | `DST` | 44 |
| [18-deferred-and-excluded.md](spec/18-deferred-and-excluded.md) | none | none |

Two indexes cover the whole specification: every configuration key with its owning requirement (CFG-047 in `01`), and every command with its owning requirement (CLI-042 in `15`).

## Conventions

- **One owner per rule.** Each rule is stated once, in the document that owns its subject. Other documents link to the requirement and do not restate it.
- **Behaviour and mechanism are separate.** `spec/` states only what a user can observe: commands, options, configuration, output, exit classes, guarantees and their limits. State files, locks and internal sequences are in `design/`.
- **Requirements.** A heading with a permanent identifier and a short title, a tier, then one to four sentences with "shall". A table directly below a requirement belongs to it. "Shall" is mandatory, "should" a recommendation, "may" a permitted option.
- **Identifiers.** A three-letter prefix that names the document and a three-digit number, such as `ING-012`. An identifier is never reused for another rule.
- **Tiers.** `Core` is needed for the first usable version. `Release 1` is built after the core. What is outside Release 1 is in `spec/18-deferred-and-excluded.md` and is no requirement.
- **Cases.** A case has the identifier of its requirement and a number, such as `ING-012-3`. Every requirement has at least one case.
- **Facts.** A statement in the design about Docker Engine, BuildKit, registries, Caddy, ACME, OpenSSH, Linux or Go refers to an entry `F-nnn` of [design/assumptions.md](design/assumptions.md), which gives the source and the date it was checked.

## Changing a document

A change to a rule is made in its owning document, together with its cases. A new requirement takes the next free number of its document. A new configuration key or command is also added to its index. A statement about an external component needs an entry in `design/assumptions.md` first.
