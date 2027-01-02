# Threat model and security design

What `starshift` protects, against whom, across which boundaries, and where the code enforces each security property. This document is the threat model that SEC-001 to SEC-003 and SEC-033 ask for. It owns no rule: every statement names its owner, which is a requirement of the specification ([16-security.md](../spec/16-security.md) and the documents it refers to), a section of [design.md](design.md), [locking.md](locking.md) or [ingress.md](ingress.md), or a fact `F-nnn` of [assumptions.md](assumptions.md). Where this document and an owner differ, the owner is right.

**Access to Docker on a server is equivalent to root access on that server** (SEC-005, F-137). Every section below rests on this statement.

## 1. Scope and method

| Subject | Statement |
|---|---|
| In scope | `starshift` as the specification states it, in the tiers Core and Release 1; the engine design; the release artefacts |
| Out of scope | What declared commands, builds and applications do, and vulnerabilities of Docker Engine, Caddy, the kernel and the applications (SEC-003, limits 4 and 13) |
| Method | Assets (section 2), actors (3), boundaries and data flows (4), threats per boundary (5), what is not protected (6), where each property is enforced (7), open points (8) |
| Maintenance | The document changes in the same release as any change that adds, removes or moves a boundary (SEC-001) |

The column "Test" of section 5 and section 7 uses these keys. P1 to P20 are the properties of SEC-027, Z1 to Z5 the fuzz targets of SEC-032, each in the order of its table. "Cases" are the cases of the named requirement in `docs/cases/`; they are no property of SEC-027.

| Key | Property of SEC-027 | Key | Property of SEC-027 or target of SEC-032 |
|---|---|---|---|
| P1 | Static commands execute nothing | P9 | File modes and absence of secrets in files |
| P2 | No privilege elevation, no daemon configuration | P10 | Pinned digests |
| P3 | No value in a shell command line | P11 | Network connections |
| P4 | Path validation | P12 | Trust cannot come from the repository |
| P5 | Safety settings | Z1 | Configuration loader, template rendering included |
| P6 | Refused engine configurations | Z2 | Parser of image references |
| P7 | The administration endpoint of the ingress | Z3 | Transfer of values to the fixed scripts |
| P8 | Reserved labels and ownership | Z4, Z5 | Generation of the ingress configuration; normalisation of paths |
| P13 | Host identity and the enforced SSH options | P17 | Separation of projects on a server |
| P14 | The engine of the server and its identity | P18 | The locks |
| P15 | What a started program is and receives | P19 | The setup script and restricted keys |
| P16 | Images by digest, registry transport and signatures | P20 | Release integrity and dependencies |

"Limit n" is limit n of SEC-003 (section 6.1).

## 2. Assets

A1 to A8 are the assets of SEC-001. A9, A11 and A12 are named because threats of section 5 concern them. A10 was the record of the confirmation of declared commands, which is withdrawn; the number is not used again.

| No. | Asset | Where it is | Owner |
|---|---|---|---|
| A1 | Root access to each server | Reachable through the account of the server entry and the Docker socket | SEC-001, SEC-005 |
| A2 | Keys of that account | Operator machine, CI system, SSH agent or hardware key; a key from a secret, and the opened form of a key file whose passphrase comes from a secret, only in the private agent of an invocation. Such a passphrase is a secret value (A3) and is, while the key is opened, also in the memory of the helper and of `ssh-add` | SEC-001, HST-019, HST-021, HST-054 |
| A3 | Secret values of applications | Their declared sources; the memory of `starshift` during a command; containers on servers | SEC-001, SCT-011, SCT-023 |
| A4 | TLS private keys, account keys of certificate authorities, credentials of a DNS provider, password hashes of routes | The data volume of the ingress on each server | SEC-001, TLS-011, ING-006 |
| A5 | Application data | Docker volumes and declared paths on servers | SEC-001, DAT-021 |
| A6 | Release records, records of services, the audit log | The state directory on each server | SEC-001, STA-001; [design.md](design.md), section 3 |
| A7 | Routing configuration | The ingress configuration and the pointer files on each server, which name the container that each service with a route forwards to | SEC-001, ING-014; [ingress.md](ingress.md), section 2 |
| A8 | Images | The registry and the image store of each server | SEC-001, IMG-008 |
| A9 | Host key records and engine identities | `.starshift/known_hosts` and `.starshift/engines` in the project; the variable `STARSHIFT_KNOWN_HOSTS`. Public data that decides which machine is accepted as a server | HST-023, HST-028, HST-034 |
| A11 | Release artefacts of `starshift`, with the fixed scripts, the pinned digest of the image of the local registry and the supported lines of the ingress image they contain | The releases of the repository | DST-001, DST-002, SEC-019 |
| A12 | The images of the ingress that the project publishes, and the line tags that name the newest image of each line | The repository `ghcr.io/brmnl/starshift-ingress` | DST-043, DST-044 |

## 3. Actors and trust

### 3.1 Actors

The nine actors of SEC-002, each with its attack paths and with the mitigations that SEC-002 names. "Threats" refers to section 5.

| Actor | Trusted for | Main attack paths | Mitigations | Threats |
|---|---|---|---|---|
| Contributor to the repository | Nothing while content is only read (SEC-010). What is deployed controls the application (limit 3) | A configuration that asks for privileged mode, the Docker socket or sensitive paths of the server; a hostile hook, secret command, build file or image; values crafted to inject commands | Unknown keys rejected (CFG-047); blocked settings and their display (SVC-042, SVC-043); SEC-010, SEC-011, SEC-015, SEC-018 | T-01 to T-14, T-42 |
| Compromised CI system | As an operator machine: completely (SEC-001) | The key and the secrets of the pipeline | SEC-006, SEC-007; secrets resolved only on need (SCT-011) | T-16, T-17 |
| Stolen key of an operator | Nothing; the key gives what it is accepted for (limit 2) | Use from another machine | Source addresses and expiry (SEC-007); keys in an agent or on a hardware key (HST-019); revocation per key (SEC-006) | T-15 |
| Compromised application container | Nothing ([design.md](design.md), section 1) | Escape to the server; movement to other containers; exhaustion of resources; the administration endpoint of the ingress | Safety settings (SVC-038); one network per project and environment (NET-008); the endpoint stays inside the ingress container (ING-009) | T-37 to T-41 |
| Another project on the same server | Everything on that server (SEC-004) | The shared Docker Engine, ingress, disk and published ports | Separate names and networks (NET-008); exclusive host names (ING-025); SEC-023, SEC-024 | T-26 to T-28, T-36, T-43 |
| Network attacker | Nothing | Impersonation of a server; published ports and the ingress; registry traffic | Host keys are never accepted automatically (HST-025, HST-026); nothing is published by default (NET-016); registry transport (IMG-004) | T-21, T-35, T-45 to T-47, T-49, T-50 |
| Hostile registry or image | Nothing. A digest proves identity only (limit 7) | Another image behind a tag; hostile content; labels that imitate ownership | Images run by digest (IMG-008); SEC-022; safety settings (SVC-038) | T-14, T-41, T-49 to T-53 |
| Unprivileged local user of a server | Nothing | Files of `starshift`; ports on the loopback interface | Access rights of the state directory (STA-003); no administration port published (ING-009); SEC-021; the credential of the local registry (IMG-033) | T-31 to T-33, T-53 |
| Another local user of the operator machine | Nothing | The port of the local registry on the loopback interface; sockets, temporary files and logs of `starshift` | The credential of the local registry (IMG-033); SEC-026 | T-18, T-53 |

### 3.2 Components and other parties

| Component or party | Trusted for | Not trusted for | Owner |
|---|---|---|---|
| The `starshift` process, its user and declared commands on the operator machine | Completely: plan, order of requests, secrets in memory, keys | Surviving, or reporting an outcome after an interruption | SEC-001; [design.md](design.md), section 1 |
| SSH configuration of the operator, with the operator profile | As the operator's own, also where it runs a program while connecting | Weakening an enforced option | HST-010, HST-012 |
| SSH connection | Authenticity, integrity | Staying up | SEC-001; [design.md](design.md), section 1 |
| Jump server | Relaying encrypted traffic | Reading or changing it; no command runs on it and no agent is forwarded to it | SEC-001, HST-015 |
| Server account | Everything | Nothing is withheld | SEC-005; [design.md](design.md), section 1 |
| Docker daemon of a server | The cited behaviour | Durability across a power failure; a time bound for an unanswered request | [design.md](design.md), section 1 |
| Ingress container | Loading a configuration as a whole or not at all; through the switch module, admitting every request to one container and counting it until it has ended | Refusing a late reload; remembering the counts across a restart | [design.md](design.md), section 1; [ingress.md](ingress.md), section 3.1 |
| Service, task and hook containers | Nothing | Access to the state directory or the Docker socket | [design.md](design.md), section 1 |
| State directory | The only memory outside Docker | Proof of anything (limit 8); content written without the check of [locking.md](locking.md), section 5 | [design.md](design.md), section 1 |
| Registry | The image that a tag names at the moment a release is created (IMG-005, IMG-028). For the image of the ingress: the digest that a line tag or a fixed precise tag names at the moment an ingress is created or upgraded, where the operator machine has no `cosign` to verify its signature (ING-002) | The content behind a tag afterwards: servers pull and run by digest (IMG-008), and the ingress runs from the digest that the server records (ING-002) | SEC-001, IMG-004 |
| Certificate authority, DNS provider | Certificates for the host names of routes (TLS-003, TLS-008) | Anything else: the ingress connects to them only to obtain and renew certificates (SEC-020) | SEC-020 |
| Release pipeline | Being the only producer of release artefacts (DST-009) | Being believed without verification of a download (DST-008) | DST-004, DST-009 |
| Image pipeline | Being the only producer of images of the ingress and the only mover of a line tag; publishing an image only after its tests have passed (DST-044) | Finding every fault of an update that is merged without a person: the tests are the only gate | DST-043, DST-044 |

## 4. Trust boundaries and data flows

```
  release pipeline -D14 (B12)-+          repository content -D1 (B1)-+
                              v                                      v
                +----------------------------------------------------------------+
  secret  -D2-> | Operator machine or CI system (B2, B3)                         |
  sources       |   starshift -D3-> sh: hook entries, secret commands            |
                |   starshift ----> ssh, docker, git, cosign: argument lists     |
                +--------+------------------------------------+------------------+
                         | B4: SSH, through jump servers      | B9
                         | D4  constant commands, scripts     | D8 push, tag lookup
                         | D5  Engine API requests            v
                         | D13 answers of the server    +------------+
                         | D10 forwarding to the local  | registries |
                         |     registry (B10)           +------------+
                         v                                    ^
                +------------------------------------+        | B9
                | Server: one trust zone (B5, B7)    |        | D9 pull by digest
                |   sshd -> bash: lock session and   |        |
                |     fixed scripts -D6-> state      |        |
                |     directory                      |        |
                |   sshd -> docker system dial-stdio |        |
                |     -> Docker daemon --------------+--------+
                |   Docker daemon -D7-> ingress      |
                |     container                      |
                |   B6: service, task and hook       |
                |     containers                     |
                +------+----------------------+------+
                       ^                      |
                       | B8                   | B11
                       | D11 requests         | D12 certificates
                Internet clients       certificate authority, DNS provider
```

B1 to B10 are the boundaries of SEC-001, in its order, and SEC-001 states the protection and the limit of each. B11 and B12 are flows that SEC-020 and DST-008 state.

| No. | Boundary | What crosses it | Protection, with its owner |
|---|---|---|---|
| B1 | Content of a repository to `starshift` | Configuration, template, hook scripts, build files, and the files of A9 | SEC-010, SEC-011 and SEC-013; unknown keys are rejected (CFG-047) |
| B2 | Operator machine | Secrets in memory, keys, declared commands | None against its user or a declared command (SEC-001); files as SEC-026 states |
| B3 | CI system | The key and the secrets of a pipeline | The access controls of the CI system; one key per pipeline (SEC-006, SEC-007) |
| B4 | Connection to a server | Constant remote commands, fixed scripts with their values, Engine API requests with secret values, answers of the server, image data of B10 | The host key is verified at every hop, no agent is forwarded (HST-012, HST-016, HST-022); [design.md](design.md), section 2 |
| B5 | Account on a server | Everything | None (SEC-005) |
| B6 | Container to server | Processes of applications; mounts; published ports | Safety settings and named exceptions (SVC-038, SVC-042); refused engine configurations (HST-033). The kernel is shared |
| B7 | Project to project on one server | The shared Engine, ingress, disk and kernel | Separate names and networks (NET-008), exclusive host names (ING-025), SEC-023. No security boundary (SEC-004) |
| B8 | Internet to ingress | Requests on the HTTP and HTTPS ports, and on the metrics port where metrics are enabled | Nothing else is published; the administration endpoint is published on no interface (ING-005, ING-009, TLS-031) |
| B9 | Registry | Manifests, layers, credentials | Pull and run by digest; the transport and trust settings of each client (IMG-004, IMG-008) |
| B10 | Local registry and its forwarding | Image data | SEC-021 |
| B11 | Ingress to certificate authority and DNS provider | Certificate requests; the credentials of a DNS provider | Connections for this purpose only (SEC-020; TLS-003, TLS-008); the material rests in the data volume (TLS-011) |
| B12 | Release pipeline to operator machine | The binary, its checksums and their signature; the Homebrew formula and the package of the Arch User Repository, which name the archives by checksum | DST-003, DST-004, DST-008, DST-009, DST-010, DST-045; SEC-031; T-61 |
| B13 | Image pipeline and the registry of the ingress image to a server | The digest that a line tag names; manifests and layers of the image of the ingress | The digest is asked once, when an ingress is created or upgraded, and recorded on the server (ING-002). Its signature is verified against the identity of the image workflow where `cosign` is installed on the operator machine (ING-002, DST-043). Base images by digest, dependencies by recorded checksum, no module beyond Caddy and the switch module, and only the publishing job writes to the registry (DST-043, DST-044, SEC-030, SEC-031) |

| No. | Flow | How the data travels | Owner |
|---|---|---|---|
| D1 | Repository to `starshift` | Read as data; loading starts no process and opens no connection | CFG-036, SEC-010 |
| D2 | Secret sources to `starshift` | Resolved on need, once per invocation, held in memory only | SCT-011 |
| D3 | `starshift` to a declared command | The text unchanged as the one operand of `/bin/sh -c --`; context and secrets in the environment | SEC-015, HKS-005, HKS-006, SCT-004, SCT-005 |
| D4 | `starshift` to the SSH server | One of a fixed set of constant remote commands; every value on standard input | HST-036; [design.md](design.md), section 2, item 4 |
| D5 | `starshift` to the Docker daemon | Engine API requests over the engine stream; secrets as the environment of a container or as uploaded files; registry credentials with each request | HST-032, SCT-016, SCT-018, IMG-031 |
| D6 | Fixed scripts to the state directory | Durable replacement after the check of the lock | [design.md](design.md), section 3.2; [locking.md](locking.md), section 5 |
| D7 | `starshift` to the ingress container | Exec and archive upload through the Engine API, by identifier. The requests to the switch module are made by exec, at the loopback address of the container | [ingress.md](ingress.md), sections 3 and 6 |
| D8 | Operator machine to registry | Push and tag lookup by Docker, verification by cosign, with declared credentials in a temporary directory | IMG-025, IMG-030, SCT-022 |
| D9 | Docker daemon of a server to registry | Pull by digest | IMG-008, IMG-042 |
| D10 | Docker daemon of a server to the local registry | One reverse forwarding inside the SSH connection, loopback at both ends | IMG-034, HST-016 |
| D11 | Internet to service containers | Through the ingress, to the upstream alias of one container on the ingress network of its project, which the pointer file of the service names | ING-005, ING-049, NET-012; [ingress.md](ingress.md), section 2 |
| D12 | Ingress to certificate authority | Opened by the ingress container | SEC-020, TLS-003 |
| D13 | Server to `starshift` | Parsed as data, never executed; control characters replaced in messages | SEC-017, SCT-015 |
| D14 | Release pipeline to operator machine | A download that the user verifies, or that the install script verifies | DST-008, DST-045 |
| D15 | Docker daemon of a server to the registry of the ingress image | The question which digest a tag names, which pulls nothing, and the pull by that digest | ING-002, SEC-020; [ingress.md](ingress.md), section 7.6 |
| D16 | Operator machine to the registry of the ingress image | The verification of the signature of a digest by `cosign`, where it is installed | ING-002, DST-043 |

## 5. Threats

"Cases" in the column "Test" means that the mitigation has cases and no property in SEC-027. "None stated" means that the documents name no residual risk.

### 5.1 Content of a repository (B1)

| No. | Threat | The attacker needs | Mitigation | Test | Residual risk |
|---|---|---|---|---|---|
| T-01 | A configuration or template starts a program, opens a connection, reads a secret, writes a file or exhausts the loader when it is loaded, rendered, validated or completed | A change to the repository, and an operator who runs a static command | SEC-010, CFG-036, CFG-006, CFG-020, CFG-021, CLI-040; section 7, row 1 | P1, Z1 | Rendering has no memory limit, and a template is code of the project (CFG-021) |
| T-02 | A hook entry, `pre_update` entry or secret command acts against the operator machine or a server | A change to the repository, and an operator who runs a command that runs declared commands | A declared command runs only after validation, only when the configuration names it, and on a server only in a container (SEC-011, HKS-003); a static command runs none (SEC-010); the documentation states that such a command belongs in a repository that the user trusts (SEC-011) | P1; cases of SEC-011 and HKS-003 | Limit 4. Accepted: no question precedes a declared command, so a hostile one runs with all privileges of the user as soon as an operator or a pipeline starts such a command. The control is the trust of the user in the repository |
| T-03 | A hostile build file or build context | A change to the repository, and an operator or pipeline that builds | The build runs in Docker on the operator machine or in the named builder (SEC-011, IMG-016); build secrets arrive only as secret mounts (IMG-014, SCT-030) | P9 for the delivery of build secrets | Limit 4. What a build step does with a mounted secret is not detected (IMG-014) |
| T-04 | A value is read as shell code or as an option of a program | A value in the configuration, on the command line, in the environment, in a secret or in an answer of a server | SEC-015, SEC-016, SEC-017, HST-014, HST-036; [design.md](design.md), section 2, item 4 | P3, Z2, Z3 | A validated name can be an argument of a utility that a fixed script starts (SEC-015) |
| T-05 | A value leaves its field in the ingress configuration | A route setting in the configuration | SEC-017; no generated file holds an environment placeholder ([ingress.md](ingress.md), section 2; F-626) | Z4 | Operator-defined text is passed to Caddy as written and is as trusted as the whole ingress of the server (SEC-003, limit 14; SEC-004). Text whose braces do not balance is refused at validation (ING-013) |
| T-06 | Privileged mode, the process namespace of the server, a mount of the Docker socket, or weaker safety settings | A change to the configuration that is deployed | CFG-047, SVC-038, SVC-042; shown in `config show` and in the plan (SVC-043) | P5 | Limit 3: an accepted exception gives control of the server |
| T-07 | A bind mount of a sensitive path of the server | The same | SEC-018, CFG-039 | P4, Z5 | The list prevents mistakes and is no boundary (SEC-018) |
| T-08 | A path leaves the project root on the operator machine | A path value in the configuration | CFG-038; section 7, row 6 | P4, Z5 | A secret with the source `file` can name any file of the user by an absolute path (SCT-003): limit 4 |
| T-09 | A file or an environment variable of the operator machine is read into what is deployed | A change to the configuration, and an operator or pipeline that deploys it | Static commands read no source (SEC-010); sources are read only on need (SCT-011); a sensitive variable name causes a warning (CFG-018); the source variable of a secret is withheld from declared commands (HKS-006, SCT-005); the documentation states that such a command reads the variables and files that the configuration names (SEC-011) | None | Limits 3 and 4. Accepted: no question precedes the reading of a variable or a file that the configuration names, so a value of the operator machine that a hostile configuration names reaches what is deployed. The control is the trust of the user in the repository |
| T-10 | A setting weakens the SSH connection: a proxy command, raw options, agent forwarding, another configuration file | A change to the configuration | SEC-013, HST-014; enforced options (HST-012) | Cases of SEC-013 and HST-012 | With the operator profile the SSH configuration of the operator stays in effect (HST-012) |
| T-11 | A program named `ssh`, `docker`, `git` or `sh` in the project folder is started | A file in the repository, and a `PATH` with a relative or empty entry | SEC-014 | Cases of SEC-014 | None stated |
| T-12 | An alias, a variable or a nested invocation confirms, grants trust or skips a check | The configuration, or the environment of a pipeline | HKS-025, HKS-021, CLI-005, CLI-012 | P12 | Words after `--` in an alias value are not covered (HKS-025) |
| T-13 | The repository changes the address of a server together with the records of A9 | A change to `servers` and to `.starshift/` that is deployed | The servers and their accounts are shown (HST-005). Limit 3 names the protection of the deployed branch as the control | None | The secrets and credentials of a deployment reach the machine that the changed records accept. No confirmation is asked for a changed address or record: a CI system keeps no memory of an earlier run, and whoever can change the deployed branch decides what is deployed anyway. Limit 3 states this, and names the review of changes under `servers` and `.starshift/` as part of the control |
| T-14 | Reserved labels, set by the configuration or carried by an image, imitate ownership | A label in the configuration or in an image | SEC-022; labels are fixed for the life of an object ([design.md](design.md), section 4.1; F-113) | P8 | An image whose reserved labels all apply causes a warning only (SEC-022) |

### 5.2 Operator machine and CI system (B2, B3)

| No. | Threat | The attacker needs | Mitigation | Test | Residual risk |
|---|---|---|---|---|---|
| T-15 | A stolen key of an operator is used from another machine | The private key, or access to an agent that holds it | SEC-007, HST-019; one key per operator and pipeline (SEC-006) | Cases of SEC-007 | Limits 2 and 12 |
| T-16 | A compromised CI system uses the key and the secrets of its pipeline | Control of a pipeline run | SEC-006, SEC-007; SCT-011, SCT-012 | Cases of SEC-007 and SCT-012 | Limit 2 |
| T-17 | A secret value appears in output, a log, a record, a process argument, a file or a core dump | Read access to one of these places | SCT-027, SCT-028, SCT-030, SCT-022, SEC-026, STA-001; HST-054 for the passphrase of a key; section 7, row 5 | P9 | The limits of redaction (SCT-029); a kept log tail holds what its container printed (SCT-023) |
| T-18 | Another user of the operator machine reads sockets, temporary files or logs | A local account on the operator machine | SEC-026, HST-011, HST-017, HST-021, HST-054; the local registry answers only requests with the credential of the invocation (IMG-033) | P9 | The registry receives the credential as a bcrypt entry of the file of its access controller, which `starshift` supplies before the first start (F-1100, F-1101; SEC-026) |
| T-19 | A declared command receives more than its inputs: the environment of `starshift`, other secrets, the SSH agent, a connection or the lock | A declared command | HKS-006, HKS-008, SCT-005, SCT-010, SEC-011 | Cases of HKS-006 and SCT-005 | Limit 4: it runs with all privileges of the user |
| T-20 | The SSH configuration of the operator sends variables to a server or opens forwardings | A setting in that configuration, with the operator profile | HST-012, HST-013, HST-016; [design.md](design.md), section 2, items 1, 2 and 6 (F-001, F-481, F-488, F-489) | P11 for listeners; cases of HST-013 and HST-016 | Directives that run a program while connecting stay in effect (HST-012) |
| T-56 | The passphrase of an SSH key is read on its way from its secret to OpenSSH | Read access to the process list, to the environment of processes or to the runtime directory, or a local account on the operator machine | HST-054: the value is in no argument, no environment variable and no file. The process list shows `ssh-add` with the path of the key file or `-`, and the helper with the question of `ssh-add`, which names that path; the environment of both shows the path of the link and the socket of the private agent. The runtime directory (mode 0700, HST-011) holds a link and a socket and no value; the socket exists only while `ssh-add` runs and answers one question. No question reaches a terminal (F-798). [design.md](design.md), section 2, item 8 | P9 for files; cases of HST-054 | Root and every process of the user, a declared command included (limit 4), can connect to the socket while it exists, read the memory of `starshift`, of the helper and of `ssh-add`, read the source of the secret, or use the private agent (F-802). A passphrase that is stored beside its key file, as in the secrets of one pipeline, protects the key only against a party that obtains the file and not the secret (T-16) |

### 5.3 Connection to a server (B4)

| No. | Threat | The attacker needs | Mitigation | Test | Residual risk |
|---|---|---|---|---|---|
| T-21 | Impersonation of a server or of a jump server | A position on the network path | HST-022, HST-024, HST-025, HST-026; [design.md](design.md), section 2, items 1 and 3 (F-013, F-014) | Cases of HST-022, HST-024, HST-025 and HST-026 | `server trust --accept-new` records keys without comparison (HST-031); otherwise the comparison of fingerprints is an act of the operator (HST-029) |
| T-22 | A jump server reads or changes traffic, or uses the agent of the operator | Control of a jump server | HST-015, HST-016, HST-022; [design.md](design.md), section 2, item 3 (F-715, F-716, F-2900, F-2901) | Cases of HST-012, HST-015 and HST-026 | It can cut the connection (SEC-001) |
| T-23 | Another Docker Engine answers in place of the engine of the server | A changed environment or Docker context of the account, a relayed socket, or a cloned machine | HST-032, HST-034, HST-035; [design.md](design.md), section 2, items 4 and 5 (F-105 to F-107, F-112) | Cases of HST-032, HST-034 and HST-035 | None stated |
| T-24 | Data from a server is executed, selects a secret source, or changes the terminal of the operator | Control of a server, or of a container that writes output | SEC-017, SCT-015, OPR-021; clean sessions (HST-032) | P3 in part; cases of SEC-017 | Raw output that the operator asks for is passed unchanged (TSK-027, HST-050). A changed record can name a secret only where the local configuration gives that secret to the same service on the same server (SCT-026) |
| T-25 | A cut connection leaves a server in an unknown state | The network path, or the end of the process | The connection is not trusted for staying up (SEC-001); [design.md](design.md), sections 5.7, 8 and 10; [locking.md](locking.md), sections 3 and 5 | Fault injection ([plan 0002](../plans/0002-implementation-and-tests.md), "Fault injection") | [design.md](design.md), section 11 |

### 5.4 Account, state and other users of a server (B5, B7, B10)

| No. | Threat | The attacker needs | Mitigation | Test | Residual risk |
|---|---|---|---|---|---|
| T-26 | An account with Docker access, or another project on the server, reads or changes everything there, secrets and data included | An account that can use Docker Engine on the server | None. Recommended: separate servers or virtual machines (SEC-004); a dedicated account and one key per operator (SEC-006) | None | Limits 1, 6 and 8 |
| T-27 | Forged labels or names make `starshift` change or delete a foreign object | Docker access, or an image with labels | SEC-022, SEC-023, SEC-024; [design.md](design.md), section 4.3, R1 and R2; [ingress.md](ingress.md), section 7.1 | P8 | Limit 8: an object with the complete reserved labels counts as created by `starshift` |
| T-28 | A changed record on one server obtains secrets that the configuration gives to other services or servers | Docker access on one server, and a later `rollback`, `recover`, `service start` or `service restart` | The names come from the record, and a named secret is delivered only where the configuration on the operator machine gives it to the same service on the same server; no record supplies a command, a path or a variable (SCT-015, SCT-026, REL-039) | Cases of SCT-026 | A changed record can change the form in which a service receives a secret that it receives anyway, on a server whose containers the same account can read in full (limit 1) |
| T-29 | `starshift` elevates privileges or changes system settings | An error in `starshift` | SEC-008, SEC-009, HST-049, NET-033 | P2 | `server setup --apply` runs its script as `root` (HST-048) |
| T-30 | A file that `starshift` left on a server is executed, or a link in the state directory redirects a write | Write access to the state directory, which Docker access gives (STA-003) | SEC-025, SEC-018, STA-002; HST-047, step 6; [design.md](design.md), section 3.2 | P4, P9 | Limit 8 |
| T-31 | An unprivileged local user of a server reads or changes files of `starshift` | A local account without Docker access | STA-003, SEC-025 | P9 | None stated |
| T-32 | An unprivileged local user reads images through the forwarded port, or offers other content on it | A local account, during a delivery without a registry | SEC-021, IMG-033, IMG-034; a port in use is refused (IMG-036); [design.md](design.md), section 2, item 6 | P11 | Limit 11 |
| T-33 | The forwarding listens on every address of the server | An SSH server that binds the wildcard address (F-503) | The listener is verified before image data pass; otherwise the forwarding is cancelled and the deployment refused (IMG-034, HST-016, SEC-021) | P11 | None stated |
| T-34 | Two operations, or an earlier holder of a lock, change the same objects | Two invocations, or a lost lock session | STA-008, STA-013; [locking.md](locking.md), sections 5 and 10; [design.md](design.md), section 10, invariant 1 | Fault injection ([plan 0002](../plans/0002-implementation-and-tests.md)) | Limit 9; the locks are advisory ([locking.md](locking.md), section 9) |
| T-35 | The setup script installs Docker from a forged source or runs downloaded code | The network path between the server and a package source | The fingerprint of the signing key, `Signed-By`, and no downloaded script (HST-047) | P11; cases of HST-047 | Without `gpg` the key rests on the HTTPS connection; the preview and the installation are separate runs (HST-047) |
| T-36 | The audit log or a record is changed, deleted or written with a false operator | Access to the state directory | None: no tamper resistance is claimed (STA-027) | None | Limit 8 |
| T-57 | A pointer file is changed, so that the routes of a service forward to another container | Write access to the state directory of the server | The files are written only by the account that writes the ingress configuration, under the locks, and the ingress container mounts their directory read-only (ING-006). The module forms the path of a file itself, from two names without a path separator, and accepts as content only one host name: a file can name a container on an ingress network of the server and nothing else, and the port comes from the configuration ([ingress.md](ingress.md), section 2) | Cases of ING-006, ING-019 and ING-049 | Limits 1 and 8: an account with access to the state directory controls the routing of the server, as it controls the ingress configuration |

### 5.5 Containers (B6, B7)

| No. | Threat | The attacker needs | Mitigation | Test | Residual risk |
|---|---|---|---|---|---|
| T-37 | A compromised container escapes to the server | Code execution in a container | SVC-038, SVC-042, HST-033; for the ingress container ING-006 and ING-008 | P5, P6 | Limits 5 and 13 |
| T-38 | A compromised container reaches containers of other services or projects | The same | NET-008, NET-009, NET-016, NET-032 | Cases of NET-008 and NET-016 | The limits of NET-010; limit 1 |
| T-39 | A compromised container reaches the administration endpoint of the ingress, the requests of the switch module among them, or changes routes | The same, in a service with a route | ING-009; no generation has an `admin` section ([ingress.md](ingress.md), section 2; F-329, F-330). The requests of the module are served on that endpoint only: a request for one of their paths on the HTTP or HTTPS port is an ordinary request to a route | P7 | None stated |
| T-58 | The requests of the switch module are used to move traffic or to read the state of other projects | Access to the administration endpoint, which needs the Docker Engine of the server | None beyond ING-009: whoever reaches the endpoint can already replace the whole configuration of the ingress, and has full control of the server (SEC-005). "load" makes the ingress read a file that the caller cannot write through it; "idle" and "state" read. The requests add no power ([ingress.md](ingress.md), section 3.1) | P7 | Limit 1 |
| T-40 | A compromised container exhausts processes, memory or processor time | The same | The process limit (SVC-038); `mem_limit` and `cpus` (SVC-036) | P5 for the process limit | Limit 5: memory and CPU are unlimited unless a service sets limits |
| T-41 | An image leads a delivered secret or a provisioned file through a link into a volume | An image that the project deploys | SCT-019, DAT-033; [design.md](design.md), section 4.3, R3, step 3 (F-074, F-076, F-077) | P4 | None stated |
| T-42 | A hook entry with `in: release`, or a task, acts on the server outside a container | A declared command | SEC-011, HKS-010; [design.md](design.md), section 1 | Cases of SEC-011 | The entry has the environment, secrets and networks of its base service (HKS-010) |
| T-43 | Another project takes a host name, or changes the settings of the shared ingress | A deployment or `ingress setup` of that project | ING-025, ING-026; the server-wide lock (SEC-023, STA-013); [ingress.md](ingress.md), section 4.2, step A2 | Cases of ING-025 | Limit 1; the settings of the shared ingress apply to every project (ING-010) |
| T-44 | Secrets at rest on a server are read | Docker access, root access or a backup | Secrets rest only in containers and in the storage of the ingress (SCT-018, SCT-023, TLS-011), not in the state directory (STA-001) | P9 | Limit 6: nothing is encrypted at rest (SCT-032) |

### 5.6 Internet, ingress and certificate authority (B8, B11)

| No. | Threat | The attacker needs | Mitigation | Test | Residual risk |
|---|---|---|---|---|---|
| T-45 | A port other than the HTTP, HTTPS and metrics ports, or the administration endpoint, is reachable from outside | Network access to the server | ING-005, ING-009, NET-016, TLS-031 | P7; cases of ING-005 and NET-016 | Limit 10 |
| T-46 | A request for an unknown host name reaches a service or causes a certificate to be issued | Network access to the ingress | ING-026; the global option `on_demand_tls` is refused (ING-013) | Cases of ING-026 | None stated |
| T-47 | Passwords of basic authentication are guessed | Network access to a route | Only hashes are accepted and delivered (TLS-019) | Cases of TLS-019 | Failed attempts are not limited (TLS-019) |
| T-48 | `starshift`, or a component on its behalf, connects to a destination outside the stated purposes | An error in `starshift`, or a hostile component | SEC-020, CLI-038, DST-015 | P11 | The connections of declared commands, builds and applications are outside SEC-020. A name server that the operator machine asks learns the host names of routes with `tls: auto` (TLS-006). A machine that a DNS record names in error receives an empty TCP connection while the certificate is pending (TLS-005) |

### 5.7 Registries and images (B9, B10, B13)

| No. | Threat | The attacker needs | Mitigation | Test | Residual risk |
|---|---|---|---|---|---|
| T-49 | A registry or a network attacker offers another image behind a tag | Control of a registry, or of the path to it | IMG-007, IMG-008, IMG-025, IMG-026, IMG-029; a signature policy where declared (IMG-040, IMG-041) | P10 for managed components; cases of IMG-008 | Limit 7. A tag is trusted once, when a release is created (IMG-005, IMG-028). The policy covers neither external images nor images that the run built (IMG-040). Two publishers at the same moment are not excluded (IMG-025) |
| T-50 | Registry traffic without TLS, or without verification of the certificate | The network path to a registry | No key or option allows it, and an Engine that lists the registry as insecure is refused (IMG-004) | Cases of IMG-004 | Each client keeps its own trust settings (IMG-004) |
| T-51 | Registry credentials are stored on a server, or sent to another registry | Docker access on a server; a second registry | IMG-030, IMG-031, SCT-022; separate pull credentials (IMG-003) | P9 | Without `pull`, servers receive the main credentials with each request (IMG-003) |
| T-52 | The image of a managed component is replaced behind its tag | Control of its registry | SEC-019, ING-002, ING-003, IMG-032: the image of the local registry runs from the digest of the release, and an ingress from the digest that its server records, so a moved tag changes nothing that runs | P10 | Limit 13. A fix of the local registry arrives with a new pin, a fix of the ingress with a new image, each applied by an explicit command (SEC-009, SEC-029). For the moment at which an ingress is created or upgraded: T-59 |
| T-59 | The tag of a line is moved to another image, so that new servers and upgraded servers run it | Control of the registry of the ingress image, of the account that owns the package, or of the publishing job | Only the image pipeline moves a line tag (DST-044). The digest is asked once and recorded (ING-002). Where `cosign` is installed on the operator machine, the signature of the digest is verified against the identity of the image workflow, the plan and the output state the result, and an image whose signature is not confirmed is refused (ING-002, DST-043) | Cases of ING-002 and DST-043 | Without `cosign` the image is installed and stated as not verified: the registry is then trusted for the digest behind the tag, and it offers no tags that cannot be moved (F-285). An operator who wants the check installs `cosign`, or fixes an image by digest after verifying it (ING-003). A signature proves that the image workflow built the image, not that the image is free of faults: T-60 |
| T-53 | Content is pushed to the local registry, or changed in it, while servers can reach it | A local user of a server or of the operator machine | The registry is read-only before the first forwarding (IMG-033, F-607); servers pull by digest (IMG-034) | P11 | Read-only mode is set in the configuration file of the registry, which the defect of [known-issues.md](../known-issues.md), entry 5, does not concern; a test confirms it against the pinned image (F-1102). Before that moment the registry accepts a push only with the credential of the invocation (IMG-033), which no other program and no other local user holds; the registry receives the credential as a bcrypt entry of the file of its access controller, which `starshift` supplies before the first start (F-1100, F-1101; SEC-026) |

### 5.8 Release pipeline and image pipeline (B12, B13)

| No. | Threat | The attacker needs | Mitigation | Test | Residual risk |
|---|---|---|---|---|---|
| T-54 | A forged or replaced release artefact is installed | Control of the download path | DST-003, DST-004, DST-008, DST-009, DST-045; in Release 1 also DST-006 and DST-007 | Cases of DST-003 to DST-009 and of DST-045 | The verification is a documented step of the user (DST-008). The install script (DST-045) always checks the checksum, which comes from the same place as the archive; it verifies the signature or the provenance only where `cosign` or a logged-in `gh` is installed, and says when it did not |
| T-55 | A pipeline or a dependency is compromised | A change to a workflow, to a third-party step or to a module | SEC-030, SEC-031; no long-lived signing key (DST-004), and the image pipeline signs with the token of its own run under the identity of its workflow on the main branch (DST-043); the rehearsal of the release pipeline on a pull request holds the permission to read the content at most, and no job that signs, attests or publishes runs there (DST-009); [CONTRIBUTING.md](../../CONTRIBUTING.md), "Security" | Cases of SEC-030 and SEC-031 | No promise that `starshift` is free of vulnerabilities (SEC-029) |
| T-61 | A key of a channel outside GitHub is stolen or misused: the deploy key of the Homebrew tap (`HOMEBREW_TAP_KEY`) or the SSH key of the account of the Arch User Repository (`AUR_SSH_KEY`) | A change to the release workflow that reaches a run for a tag `v*` of the main branch, control of a third-party step or of a tool of the jobs that hold a key, or access to the settings of the repository | DST-010: the keys exist only in the environment `release`, which admits the tags `v*` only and whose settings the job `settings` checks; only the jobs `homebrew-publish` and `aur-publish` read them, each for a tag `v*` only, which a test in `internal/rules` checks, and no rehearsal sees them (DST-009, SEC-031). Each job pushes only the formula or the PKGBUILD and `.SRCINFO` that it wrote again from the signed `checksums.txt` of the published release and that equal the files that were tested; the AUR is reached over SSH with a pinned host key fingerprint (F-1131), the tap with the published host key of github.com (F-1130). The formula and the PKGBUILD carry the checksums of the archives, so a user who installs through a channel gets the archive of the release or an error (DST-012, DST-041) | Cases of DST-010, DST-012 and DST-041 | The deploy key can write any file of the tap `brmnl/homebrew-tap`, which may later hold the formulae of other projects, and the AUR key can change every package of that account. Neither adds much beyond the release job itself: whoever runs code in a job that holds a key already runs code where the release is signed and published, with the token and the identity that make the release trusted (T-55), and the formula and the package name the archives of that release by checksum. What a key adds is reach beyond one release: a formula or a package that points to another address with a matching checksum, pushed with the key outside a release, is not covered by the signature of a release. A user who installs by Homebrew or from the AUR trusts the tap or the package and does not see `checksums.txt.sigstore.json`; the verification of DST-008 stays the way to check a download. A stolen key is revoked in the tap or in the AUR account, and the formula or the package is restored from the release |
| T-60 | An update of Caddy, of a base image or of the toolchain that is faulty or hostile is merged, built and published without a person | A release of an upstream project, or control of one | The tests of DST-044 pass on the image before it is published, compared by digest. The build fails when the program holds a Go module beyond those of the Caddy version and the switch module (SEC-030, DST-043). Dependencies are checked against recorded checksums, and base images are pinned by digest (SEC-031). A faulty image is withdrawn by a change of the repository (DST-044). No server changes by itself: a published image reaches a running server only by `ingress upgrade` (SEC-009) | Cases of DST-043, DST-044 and SEC-030 | The tests are the only gate, and no waiting period applies to these updates. A fault that the tests do not find reaches new servers, and operators who upgrade, until the image is withdrawn. Limit 13 |

## 6. What is not protected

This section adds no limit. Each row is a limit or a recommendation, never a property that `starshift` guarantees (SEC-003).

### 6.1 The limits of SEC-003

| No. | Limit | Why | Related owner |
|---|---|---|---|
| 1 | A server is one trust zone. Every account that can deploy to it is equivalent to `root` there and can read and change everything of every project, secrets and data included. Separate networks, names and labels prevent accidents only | The account uses the Docker socket (F-137) | SEC-004, SEC-005 |
| 2 | A stolen or misused key gives root access to every server that accepts it | The same | SEC-005 |
| 3 | Whoever can change the deployed configuration or the code of an image controls that application and, through an accepted named exception, the server. The protection of the deployed branch is the control | A container with a blocked setting can take control of the server (SVC-042) | SVC-042 |
| 4 | Declared commands are not sandboxed, and no question precedes them: a command that deploys, rolls back or runs a task executes them and reads the environment variables and files that the configuration names, the sources of secrets among them. `starshift` examines neither the content of a script nor the build file or the build context. The control is that `starshift` is used only in a repository that the user trusts | They run with all privileges of the user, and the user starts the command on purpose (SEC-011) | SEC-010, SEC-011 |
| 5 | Containers share the kernel of the server. Safety settings reduce the risk of an escape and do not remove it; `root` in a container is `root` on the server after an escape. Memory and CPU are unlimited unless a service sets limits | The kernel is shared (SEC-001) | SVC-038 |
| 6 | Secrets are stored unencrypted on servers. Backups of the data directory of Docker and of the data volume of the ingress contain them | No encryption at rest is offered (SCT-032) | SCT-023 |
| 7 | A pinned digest proves identity, not safety | The digest is the identity of an image and says nothing else about it (IMG-007) | IMG-008 |
| 8 | Labels, records and the audit log on a server are no proof. An object with the reserved labels is treated as created by `starshift` | Any account with Docker access can set any label and change any file (SEC-023, STA-027) | SEC-023, STA-027 |
| 9 | The locks bind invocations of `starshift` only. `exec`, `server exec` and `server shell` take no lock and ignore a freeze. What is changed through them or outside `starshift` is drift: reported, not prevented | The locks are advisory ([locking.md](locking.md), section 9; F-403) | STA-015 |
| 10 | The rules of common firewall front ends do not filter published ports | `starshift` never changes firewall rules; it detects and reports (NET-033) | NET-034 |
| 11 | During delivery through the local registry, the forwarded port is open to every local user of the server | A listener on a loopback address has no access control (SEC-021) | SEC-021 |
| 12 | The handling of keys is a recommendation that `starshift` cannot verify: one key per operator and pipeline, restriction, expiry, storage in an agent or on a hardware key | `starshift` does not read, copy or store keys of the operator (HST-019) | SEC-006, SEC-007 |
| 13 | Vulnerabilities in Docker Engine, Caddy, the kernel and the applications are outside the control of `starshift` | These components do the work, and `starshift` orchestrates them ([00-overview.md](../spec/00-overview.md), section 1) | SEC-029 |
| 14 | Caddyfile text that the configuration adds to the ingress, global options and snippets, is as trusted as the whole ingress of the server: it acts on the requests of every project on the server and is not confined to the route that imports it. Whoever may deploy to a server is trusted with its ingress | The text is passed to Caddy as written, into the ingress that all projects of a server share (ING-013) | SEC-004, ING-013 |

### 6.2 One server is one trust zone

Separate servers or virtual machines are recommended for parties that do not trust each other. Sharing a server is suitable only for projects under one administration. The names of the projects and environments on a server are not confidential among the accounts that can deploy to it, and the fact that `starshift` shows only the selected project and environment is no protection (SEC-004).

### 6.3 Further limits that their owners state

| Limit | Owner |
|---|---|
| Redaction is a safeguard against accidental disclosure and no guarantee | SCT-029 |
| The list of protected paths prevents mistakes and is no security boundary | SEC-018 |
| The separation of networks is no boundary against a hostile project, and it exists only while the firewall rules of the Engine are intact | NET-010 |
| Restricting options of a key prevent neither commands nor a shell without a terminal | SEC-007 |
| The limits on rendering do not make the template of an untrusted project safe to render | CFG-021 |
| The audit log has no tamper resistance; `operator` is declared and not verified | STA-027 |
| The protection of version tags does not hold against two publishers at the same moment | IMG-025 |
| The package rules of the setup script do not guarantee that the installed transaction equals the previewed one | HST-047 |
| Every account with access to the state directory can change its files; the check of a file change protects against earlier holders only | [locking.md](locking.md), section 9 |
| Containers started or changed outside `starshift` are reported as drift and are not protected against | [design.md](design.md), section 11, limit 7; [00-overview.md](../spec/00-overview.md), section 6.5, No. 6 |
| Processes started by `exec`, and tasks whose `run` lost its connection, keep running on the server | [00-overview.md](../spec/00-overview.md), section 6.5, No. 7 |
| The design assumes that a daemon carries out or rejects a received request without unbounded delay, and claims no more | [design.md](design.md), section 11, limit 6 |
| An acknowledged change is not durable across a power failure of the server | [design.md](design.md), section 11, limit 10; [00-overview.md](../spec/00-overview.md), section 6.5, No. 9 |
| The deletion of an interrupted `volume remove` can be carried out late and then deletes a volume created meanwhile under the same name | [design.md](design.md), section 11, limit 9; [00-overview.md](../spec/00-overview.md), section 6.5, No. 8 |
| Two projects that declare the same external volume and are deployed at the same moment are not excluded from each other | [design.md](design.md), section 11, limit 11; [00-overview.md](../spec/00-overview.md), section 6.5, No. 10 |
| Delivery through the local registry needs remote forwarding, and during the pull the forwarded port is open to every local user of the server | [00-overview.md](../spec/00-overview.md), section 6.5, No. 13 |

## 7. Security design

Where each property is enforced. The packages are those of [plan 0002](../plans/0002-implementation-and-tests.md), "Packages"; "rule n" is rule n of [CONTRIBUTING.md](../../CONTRIBUTING.md), "Rules specific to this project". The level is the lowest level of plan 0002, "Test levels", whose description covers what the test needs. Plan 0002 assigns the properties of SEC-027 to milestones and refers to this table for their levels; the milestone is the one that completes the requirement.

| No. | Property | Package | Mechanism | Test, level, milestone |
|---|---|---|---|---|
| 1 | Static commands execute nothing (SEC-010; rule 7) | `internal/config`, `internal/cli` | Loading, substitution, rendering and validation have no side effects (CFG-036). The code of a static command cannot reach the code that starts programs or opens connections (SEC-027) | P1, Z1. Level 1: the structural check and the fuzz test. Level 4: the trace of processes, files and sockets. M2 |
| 2 | No value in a shell command line (SEC-015, SEC-016; rule 1) | `internal/transport`, `internal/script`, and every package that starts a program | Programs start with `exec.CommandContext`, an argument slice, an explicit environment, a deadline and `--` before operands. The remote command of a session is one of a fixed set of constants, and values follow on standard input (HST-036; [design.md](design.md), section 2, item 4) | P3, Z2, Z3. Level 1: fuzzing. Level 2: the fixed scripts run unchanged with the real `bash`. Level 4: recording of the remote commands. M3 |
| 3 | A shell in three places only (rule 2) | `internal/hook`, `internal/secret`, `internal/script` | Hook entries and secret commands are text for `sh`, passed unchanged, with context in the environment (HKS-005, SCT-004). Values reach a fixed script on standard input, never through its text | P3. Level 1: the test of the source in `internal/rules` that names the packages which use a shell and the form in which each starts it. It reads the syntax only, so the rule stays a subject of review |
| 4 | One interface to Docker Engine (rule 3; HST-032) | `internal/engine` | No other package talks to the Docker Engine of a server. Requests travel over the engine stream, whose remote command is a constant, and name objects by identifier ([design.md](design.md), sections 2 and 4.3, R1) | Level 1: the test of the package imports (plan 0002, "Fault injection"). Level 3: contract tests. M3 |
| 5 | Secrets are a distinct type (rule 4; SCT-027, SCT-030) | `internal/secret`, `internal/output` | `secret.Value` renders only as `[redacted]` in logs, formatted output and serialisation. Relayed output passes the filter of SCT-028. No secret is in an argument list. The program sets the limit of the size of a core file of its process to 0 at its start, in `cmd/starshift` through `internal/secret` (F-1200) | P9. Level 1: the type and the filter. Level 4: the search for marker values. M7 |
| 6 | Paths (rule 6; CFG-038, SEC-018) | `internal/config`; `internal/script` and `internal/state` for the state directory | A path from the configuration or from a server is validated with `filepath.IsLocal` and opened through `os.Root`. A fixed script writes nothing where a component of a path in the state directory is a link or no directory (SEC-018) | P4, Z5. Level 1. Level 2 for the state directory. Level 4 for destinations in containers. M3 |
| 7 | No privilege elevation (SEC-008) | `internal/script`, `internal/transport` | `sudo -n` occurs in one constant remote command, which only `server setup --apply` uses (HST-036, HST-048) | P2. Levels 4 and 5: recording across the acceptance suite. M3 |
| 8 | Host identity and enforced options (HST-012, HST-022) | `internal/transport` | The generated file of each server given with `-F`, the enforced `-o` options, the minimal environment, control sockets in the runtime directory only ([design.md](design.md), section 2, items 1 to 3) | No property in SEC-027: P13. Levels 1, 3 and 4. M3 |
| 9 | One forwarding, verified before use (SEC-021) | `internal/transport`, `internal/build` | A control command with `-F none`; the listener address is verified before image data pass ([design.md](design.md), section 2, item 6) | P11. Level 4. M10 |
| 10 | Only the holder of a lock changes state | `internal/lock`, `internal/script`, `internal/state` | The lock session and the check of every file change ([locking.md](locking.md), sections 3 and 5); durable replacement ([design.md](design.md), section 3.2) | Level 2: fault injection. M4 |
| 11 | Safety settings (SVC-038, SVC-042) | `internal/config`, `internal/planner` | A blocked setting without its exception is invalid. The planner produces the definition of a container without input or output (rule 5), and the plan shows weaker settings (SVC-043) | P5. Level 1: stored expected definitions. M5 |
| 12 | Refused engine configurations (HST-033) | `internal/engine` | Read from the engine in the preflight phase, before the first change on any server | P6. Level 2 with recorded responses; level 3. M3 |
| 13 | Reserved labels and ownership (SEC-022 to SEC-024) | `internal/config`, `internal/deploy`, `internal/ingress`, `internal/engine` | A reserved label in the configuration is invalid. Every reserved label that applies is set explicitly. An object is selected by label and changed by identifier, under the lock of its class | P8. Levels 2 and 4. M5 |
| 14 | The administration endpoint (ING-009) | `internal/ingress` | No generation has an `admin` section, no binding refers to port 2019, and the endpoint is reached only by exec through `internal/engine`. The switch module serves its requests on that endpoint only ([ingress.md](ingress.md), sections 2 and 3) | P7. Level 4. M6 |
| 15 | Values in the ingress configuration (SEC-017) | `internal/ingress` | Each value is written in the encoding of the Caddy configuration; no generated file holds an environment placeholder | Z4. Level 1. M6 |
| 16 | Files and their modes (SEC-025, SEC-026) | `internal/state`, `internal/script`; on the operator machine `internal/output`, `internal/transport` | State files are data without an execute bit, and no script is stored on a server. One private directory per invocation, with the modes `0700` and `0600` | P9. Levels 2 and 4. M3, M4 |
| 17 | Pinned digests (SEC-019) | `internal/ingress`, `internal/build` | The digest of the image of the local registry is a constant of the release. The digest of the ingress image is the one that `settings.json` records: it is established when the ingress is created or upgraded, and every creation and replacement of the ingress container uses it ([ingress.md](ingress.md), section 7.6) | P10. Level 4. M6 |
| 18 | Network connections (SEC-020) | `internal/transport`, `internal/build` | The binary contains no registry client and no SSH implementation (SEC-020, HST-009): connections are opened by `ssh`, by Docker and by the components on servers | P11. Level 4. M3 |
| 19 | Trust cannot come from the repository (SEC-011) | `internal/cli`, `internal/hook` | Options that count only when typed (CLI-005), alias values without them (HKS-025), refusal of nested changing commands (HKS-021) | P12. Levels 1 and 2. M9 |
| 20 | Secret sources come from the local configuration only (SCT-015), and a server receives only the secrets that the local configuration gives to a service on it (SCT-026) | `internal/secret`, `internal/state`, `internal/planner` | A record supplies the names of secrets and the form of delivery, never a command, a path or a variable. Before a secret is resolved for a server, each name of a record is compared with the secrets that the local configuration gives to that service on that server, and a name beyond them refuses the command; a deployment instead withholds the definition that a failed stop-first replacement would return to, and resolves nothing for it (REL-016) | Cases of SCT-015 and SCT-026. Level 2. M7 |
| 21 | Dependencies (SEC-030, SEC-031) | The linter configuration and `make check` | The allow-list of direct dependencies; the vulnerability check; verification of the modules ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Checks") | P20. `make check`. M12 |
| 22 | A started program receives the standard streams only (SEC-011) | `internal/subprocess`, called at the start of the program | Every descriptor above the standard streams that was open when `starshift` was started is marked close-on-exec before anything else happens. The files that `starshift` opens itself carry the mark from their creation, and no place hands a further file to a program (F-850) | P15. Level 1: a file that the parent of a test process left open is open in no program that the process starts. M9 |

## 8. Open points

No finding waits for the maintainer. Each answered finding is removed, and its answer is in the document that owns its subject, as the table states.

| Answered | Where the answer is |
|---|---|
| O-01, O-06 | The confirmation of declared commands is withdrawn (SEC-012): limit 4 (section 6.1), T-02 and T-09 |
| O-02 | No confirmation is asked for a changed address or trust record: limit 3 of SEC-003 and T-13 |
| O-03 | Operator-defined Caddyfile text stays allowed and is as trusted as the whole ingress of the server: limit 14 of SEC-003 (section 6.1), SEC-004, ING-013, which also refuses text whose braces do not balance, and T-05. The fact on the syntax is F-980 to F-984 of [assumptions.md](assumptions.md) |
| O-04 | A secret that a record names is delivered only where the local configuration gives it to that service on that server: SCT-026, SCT-010, T-28 and row 20 of section 7 |
| O-05 | Settled by F-1100, F-1101 and SEC-026: the local registry answers only requests with a random credential of the invocation, which it receives as a bcrypt entry of the file of its access controller, supplied before its first start; `starshift` sends the credential with its own push and with each pull request to the engine of a server, where it is stored nowhere (IMG-033, SEC-002, SEC-021, T-18, T-53) |
| O-07 | SEC-027 states from which release a property that rests on a Release 1 requirement is tested |
| O-08 | The read-only mode of the local registry is set in its configuration file (IMG-033, F-607): [known-issues.md](../known-issues.md), entry 5 |
| O-09 | SEC-027 has the properties P13 to P20 |
| O-10 | Cases SCT-030-5 and SEC-011-8; the rules on shells, on the Docker interface and on the secret type are tests of the source in `internal/rules` |
| O-11 | Plan 0002, "Test levels", refers to section 7 for the level of each property and names the package of each fuzz target |
| C-1 to C-9 | Each pair of statements was made to agree in the document that was wrong: SEC-014, [known-issues.md](../known-issues.md), [design.md](design.md) (sections 2 and 3.3), SEC-026, [ingress.md](ingress.md) (section 7.1), SEC-015, and rules 2 and 3 of [CONTRIBUTING.md](../../CONTRIBUTING.md) |
