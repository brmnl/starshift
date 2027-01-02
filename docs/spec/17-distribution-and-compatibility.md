# 17. Distribution and compatibility

This document defines the release artefacts of `starshift` and their verification, the image of the ingress that the project publishes, installation and upgrades, what an operation needs on the operator machine, the supported platforms and versions, the versioned interfaces and their compatibility promises, the licence, and the documentation that ships. Server checks are in [02-servers-and-ssh.md](02-servers-and-ssh.md), image publishing in [03-build-and-images.md](03-build-and-images.md), exit classes and output in [15-cli-and-output.md](15-cli-and-output.md), the pinning of managed components in [16-security.md](16-security.md).

## 1. Release artefacts

The public source repository is `github.com/brmnl/starshift`. `<version>` stands for a version of `starshift` such as `1.4.2`, `<os>` for `linux` or `darwin`, `<arch>` for `amd64` or `arm64`. A release is tagged `v<version>`.

### DST-001 Self-contained binaries
**Tier:** Core
`starshift` shall be released as one executable file per platform of the table. A binary needs no language runtime and no further file of its own at run time: the configuration schema and the fixed scripts for servers are contained in it. The Linux binaries shall be statically linked; the macOS binary, which cannot be, shall be built without cgo and linked only against the system libraries that the Go toolchain links into such a build. The release pipeline shall fail when an uncompressed binary exceeds 32 MiB, when the median of 20 consecutive starts of `starshift version` on the hosted runner of the platform, after one start that is not counted, exceeds 50 ms, or when a binary is linked against a library that this requirement does not allow.

| Operating system | Architectures | Minimum |
|---|---|---|
| Linux | amd64, arm64 | Kernel 3.2 |
| macOS | arm64 | The major version of Tier 1 in DST-020: the one that the hosted runner `macos-latest` of GitHub runs at the time of the release |

### DST-002 Artefacts of a release
**Tier:** Core
Every release shall consist of the artefacts of the table, published as assets of the release `v<version>` of the repository `brmnl/starshift`. The image of the ingress is no artefact of a release: the project publishes it at other times and by another pipeline (DST-043, DST-044), and a release builds no image.

| Artefact | Content |
|---|---|
| `starshift_<version>_linux_amd64.tar.gz`, `starshift_<version>_linux_arm64.tar.gz`, `starshift_<version>_darwin_arm64.tar.gz` | The binary of the platform, the licence text and the notices file (DST-033), as the files `starshift`, `LICENSE` and `NOTICE` at the top level of the archive |
| `starshift_<version>_source.tar.gz` | The source archive: every file of the repository at the tag, with the folder `vendor/` that `go mod vendor` writes for the module, in the folder `starshift-<version>/` of the archive. `go build -mod=vendor ./cmd/starshift` builds the program from it without a network; before a release is published, the release pipeline shows this in a container without network. It is built reproducibly as the archives are (DST-007). It holds no binary, so it has no software bill of materials of its own (DST-005); `vendor/modules.txt` lists its modules |
| `install.sh` | The install script (DST-045) |
| `checksums.txt` | SHA-256 checksums (DST-003) |
| `checksums.txt.sigstore.json` | Signature bundle of `checksums.txt` (DST-004) |
| `starshift_<version>_amd64.deb`, `starshift_<version>_arm64.deb` | Debian and Ubuntu packages (DST-013) |
| `starshift-<version>-1.x86_64.rpm`, `starshift-<version>-1.aarch64.rpm` | RPM packages (DST-042) |
| One `<artefact>.spdx.json` per archive and package | Software bill of materials (DST-005) |
| Build provenance per archive and package | Attestation (DST-006) |
| `config-v<n>.schema.json` for each configuration format version that was ever published | JSON Schema (DST-036) |
| `<kind>-v<major>.schema.json` for each kind and major version of the JSON documents that the release writes | JSON Schema ([15-cli-and-output.md](15-cli-and-output.md), CLI-024) |

### DST-003 Checksums
**Tier:** Core
`checksums.txt` shall contain one line for every archive, package, software bill of materials and schema file of the release, for the source archive and for the install script, in the format that `sha256sum` writes: the SHA-256 checksum in hexadecimal, two spaces and the file name.

### DST-004 Signature
**Tier:** Core
The release pipeline shall sign `checksums.txt` with Sigstore keyless signing and publish the signature, the signing certificate and the proof of entry in the public transparency log together as the bundle `checksums.txt.sigstore.json`. The project shall hold no long-lived signing key.

| Field of the signing certificate | Value |
|---|---|
| Identity | `https://github.com/brmnl/starshift/.github/workflows/release.yml@refs/tags/v<version>` |
| Issuer | `https://token.actions.githubusercontent.com` |

### DST-005 Software bill of materials
**Tier:** Release 1
For every archive and package, the release shall contain a software bill of materials in SPDX JSON format. It lists every module that the binary contains, with its version and licence, and the version of the toolchain that built the binary.

### DST-006 Build provenance
**Tier:** Release 1
For every archive, package and software bill of materials, the release pipeline shall publish a signed build provenance attestation that states the source repository, the commit, the workflow that built the artefact and the digest of the artefact.

### DST-007 Reproducible-build check
**Tier:** Release 1
The content of a binary shall depend only on the source at the tag and on the version of the toolchain: no build time and no path of the build machine is embedded, and the version, commit and commit time that `starshift version` reports are derived from the tag. The archives, the source archive (DST-002), the bills of materials and `checksums.txt` shall depend on the same inputs only: every file in an archive has the commit time of the tag and the owner 0, and the files are in a fixed order. For every release, a separate job on a different build machine shall build the binaries and these files again from the tag; if the SHA-256 checksum of one of them differs, the release is not published. The documentation shall give the commands that rebuild a released binary from source and state that the result has the checksum of the released binary.

### DST-008 Verification of a download
**Tier:** Core
The documentation shall present the steps of the table, in this order, as the standard way to install from a release archive on every platform of DST-001, with the download made by a command-line program. It may offer the alternative to steps 2 and 3, always with `--signer-workflow` and `--source-ref`, whose values each release publishes (DST-040). It shall present no way to install that downloads a script and passes it to a shell, except the install script of DST-045, which it presents after these steps and never in their place, and no step that switches off, weakens or bypasses a security mechanism of the operating system. For macOS it shall state that the binary carries no Developer ID signature and is not notarised, that Gatekeeper therefore stops the first start of a binary that was downloaded through a browser, and that the supported ways are the steps of this table and Homebrew (DST-041).
Why: a check against the repository alone accepts an archive of any other release under the expected file name.

| Step | Action | Command |
|---|---|---|
| 1 | Download the archive for the platform, `checksums.txt` and `checksums.txt.sigstore.json` from the release `v<version>` with a command-line program such as `curl` | |
| 2 | Verify the signature of the checksum file | `cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json --certificate-identity https://github.com/brmnl/starshift/.github/workflows/release.yml@refs/tags/v<version> --certificate-oidc-issuer https://token.actions.githubusercontent.com` |
| 3 | Verify the archive against the checksum file | `sha256sum --check --ignore-missing checksums.txt` |
| 4 | Unpack the archive and place the binary `starshift` in a folder on the `PATH` | |
| Alternative to 2 and 3 | Verify the build provenance of the archive | `gh attestation verify starshift_<version>_<os>_<arch>.tar.gz --repo brmnl/starshift --signer-workflow brmnl/starshift/.github/workflows/release.yml --source-ref refs/tags/v<version>` |

### DST-009 Integrity of releases
**Tier:** Core
Artefacts shall be produced only by the release pipeline, from a tag of the repository `brmnl/starshift`, and images of the ingress only by the image pipeline, from a commit of its main branch (DST-044); none is built or uploaded by hand. A published artefact shall never be replaced, and a precise tag of the ingress image shall never be moved or deleted: a faulty release is marked as withdrawn in its release notes and followed by a new version, and a faulty image is withdrawn as DST-044 states. Every released version shall stay available for download, so that a version can be pinned. A version that is not meant for production use carries a pre-release identifier of Semantic Versioning, for example `1.5.0-rc.1`.
The release pipeline is rehearsed without signing or publishing: on a pull request that changes it and once a week, it builds and tests the files of a commit under the version `0.0.0`, which no release uses, and no job that signs, attests or publishes runs. The binaries of a rehearsal record the commit as their revision, and the release pipeline refuses a tag `v0.0.0`. A rehearsal needs no credential, holds no permission to write, creates no tag or release of the repository, and its files stay in the run; they are no artefacts.

### DST-043 The ingress image
**Tier:** Core
The project shall publish the image of the ingress as `ghcr.io/brmnl/starshift-ingress`, readable without an account. An image shall hold the program of Caddy at one exact version, built from the source of that version with the switch module of the project ([06-ingress.md](06-ingress.md), ING-049) at one exact version and with no other module beyond those of the Caddy distribution; in Release 1 it holds nothing else. An image shall be made of four inputs and nothing else: the source of Caddy as the module files of the switch module name it and record its checksums, the image of the Go toolchain and the image of Alpine, both by digest, and the switch module; the BuildKit that builds it is pinned by digest as well. Nothing shall be downloaded during the build beyond the modules that the module files record, and no package shall be installed: the base image holds the certificate authorities, and the ingress serves no files. Every build of the same inputs shall give the same bytes. Every image shall be one index for `linux/amd64` and `linux/arm64` and shall have the properties of the table. The documentation shall give the commands that verify the signature and the provenance of an image by its digest; when `starshift` itself verifies the signature is stated in [06-ingress.md](06-ingress.md) (ING-002).

| Property | Value |
|---|---|
| Line tag | `line-<n>`: names the newest published image of line `<n>` that is not withdrawn. Only the image pipeline moves it (DST-044) |
| Precise tag | `<Caddy version>-<module version>-<time>`, such as `2.11.9-1.0.0-20270104T0915Z`: the time is that of the commit that last changed what the image is built from, in UTC. The first number of the module version is the line. A precise tag is never moved and never deleted. No tag `latest` exists |
| Labels | `<Caddy version>-<module version>` as the version, the release time of the Caddy version as the time, the source repository and the licences, as OCI labels. They follow from the inputs alone, so the image of a pull request and that of the main branch are the same; the provenance names the commit |
| Base and program | Every base image is pinned by digest, and the digest is the one that the official registry lists for its tag. The program is built with a pinned toolchain, with every dependency checked against its recorded checksum, without the paths and the data of version control of the build machine, and carries no file capability. The image holds the programs that ING-003 names |
| Identical build | `SOURCE_DATE_EPOCH` is the release time of the Caddy version that the module proxy of Go states, and the times of the files in the image are set to it. The image of BuildKit that builds the image is named by tag and digest in `caddy/buildkit.Dockerfile` and runs in a container of its own, so the bytes do not depend on the Docker Engine of the build machine. Two builds of the same inputs on two build machines give the same digest for each platform |
| Same modules as the official program | The program holds every module of the official program of the same Caddy version, as the signed release of Caddy publishes it, with the same path, version and checksum, and the switch module as the one addition |
| Size | The build fails when the compressed image is more than 10 % larger than the official image of the same Caddy version |
| Signature | A Sigstore keyless signature of the digest, with the identity `https://github.com/brmnl/starshift/.github/workflows/ingress-image.yml@refs/heads/main` and the issuer `https://token.actions.githubusercontent.com` (DST-004) |
| Bill of materials and provenance | For the digest, stored with the image in the registry as signed attestations, as DST-005 and DST-006 state them for the artefacts of a release |

### DST-044 The image pipeline
**Tier:** Core
A workflow of the repository, the image pipeline, shall build and publish an image of the ingress (DST-043) without a manual step whenever the content from which the image is built has changed on the main branch and no image of that content is published, and shall move the tag of the line to it; no image is published by any other path, and no release of `starshift` is needed for one. Updates of the Caddy version, of the base images and of the toolchain shall be proposed automatically, at least daily, once the new version is 3 days old, and shall be merged without a manual step only when the gates of the first table have passed on them. The gates G4 to G8 are required checks of every pull request; G1 to G3 decide the automatic merge. When a gate fails, nothing is merged, and an issue of the repository names the pull request and the failed gate. On the main branch the image is built again on two build machines, and their digests for each platform must be equal (G7). Where the tree of `caddy/` of the content is the tree that the gates tested on the pull request of the content, the image is published only when its digest for each platform equals the digest that the gates tested there. Where the content holds another tree, as when two changes reach the main branch close together so that no pull request tested their combination, or where no record of the gates of that pull request is found, the image pipeline passes the gates G4 to G8 itself on the image that it built before anything is published: G6 then covers every line `FROM` of both files, and the full form of the traffic switch of the second table stands for the short form of G8. Either way, exactly the bytes that passed the gates are published, signed and attested. Before an image is published, the tests of the second table shall pass on the image that is then published, compared by digest. When the build or a test fails, nothing is published, no tag is created or moved, and the pipeline records the failure as an issue of the repository that names the change, the failed step and the run. An image shall be withdrawn by a change of the repository that lists its precise tag: the pipeline then moves the tag of the line to the newest image that is not listed and never moves it to a listed image; the precise tag of a withdrawn image stays. The list is the file `caddy/withdrawn-images.txt`, and the newest image of a line is the one whose precise tag holds the latest time. The version of the switch module in an image is a version that a tag `caddy/v<version>` of the repository names: an image is built only when that tag names a commit of the main branch whose switch module has the source of the content, and until the tag exists the pipeline publishes nothing and states that it waits. Only a run of the main branch signs and publishes; the run of a tag `caddy/v<version>` checks the tag and starts a run of the main branch. A published image changes no server ([16-security.md](16-security.md), SEC-009).

| Gate | Passes when |
|---|---|
| G1 Origin | The pull request is opened by Dependabot from a branch of the repository, and every commit is authored by Dependabot and committed by GitHub with a verified signature |
| G2 Only allowed changes | The checker of the base branch, never code of the pull request, finds that the module file and `go.sum` change only the versions of modules that they list already (no new module, no `replace`, no change of `go` or `toolchain`), and that the build file and `caddy/buildkit.Dockerfile` change only the tag and the digest of their lines `FROM`, with the image names unchanged; no other file changes |
| G3 Age | A new Caddy version was released at least 3 days before, as the module proxy of Go states it |
| G4 Authentic Caddy | The official release of the Caddy version from `github.com/caddyserver/caddy` carries a Sigstore signature of its checksum file with the identity `https://github.com/caddyserver/caddy/.github/workflows/release.yml@refs/tags/v<version>` and the issuer `https://token.actions.githubusercontent.com`, verified with the pinned `cosign`, and its archive of each platform matches the checksum file |
| G5 The same modules | The program of the image and the official program of G4 hold the same modules with the same path, version and checksum, with the switch module as the one addition, and every module matches the checksum database of Go |
| G6 Authentic base images | Each digest of the build file and of `caddy/buildkit.Dockerfile` is the one that the official registry lists for its tag, for a pull request that changes one of them |
| G7 Identical build | The image is built on two build machines, and the digests of each platform are equal |
| G8 Tests | Every check of the repository passes, the checks of the image and the short form of the traffic switch among them, against the image of G7 |

| Test before an image is published | On |
|---|---|
| The tests of the switch module, with the race detector | amd64 and arm64 |
| The properties of DST-043 that can be tested before publishing: the size, the start under the safety settings of ING-008 | Each architecture of the image |
| The acceptance test of the traffic switch ([06-ingress.md](06-ingress.md), ING-036) | amd64 and arm64, over IPv4 and over IPv6 |
| The tests of the ingress of `starshift`, at its newest release and at the main branch | amd64 |

## 2. Installation and upgrades

### DST-010 Installation methods
**Tier:** Core
The project shall provide the installation methods of the table; the priority is the order in which they are delivered and in which the documentation presents them. Every method shall install the binary of the release unchanged. A method states the platforms of the operator machine on which it installs `starshift`; it states nothing about the platforms of servers (DST-019).

| Priority | Method | Platforms | Tier | Defined in |
|---|---|---|---|---|
| 1 | Verified download of the release archive | All platforms of DST-001 | Core | DST-008, DST-011 |
| 2 | Install script of the release | All platforms of DST-001 | Core | DST-045 |
| 3 | Homebrew formula in the tap of the project | macOS arm64 | Release 1 | DST-041 |
| 4 | Package for Arch Linux in the Arch User Repository | Linux amd64, arm64 | Release 1 | DST-012 |
| 5 | Debian and Ubuntu packages as release assets | Linux amd64, arm64 | Release 1 | DST-013 |
| 6 | RPM packages as release assets | Linux amd64, arm64 | Release 1 | DST-042 |

The Homebrew formula (DST-041) and the package in the Arch User Repository (DST-012) are the channels outside GitHub; "every release" in those requirements means every release without a pre-release identifier. Every channel of a release follows one rule: it holds only files that the signed `checksums.txt` lists, checked against that file; it is updated only after the gate of the release pipeline has passed, and a channel outside GitHub only after the release is published; it is installed and tested before it is updated; the credentials of a channel are available only to the jobs that run for a tag `v<version>` of the main branch; a repeated run updates nothing twice and never returns a channel to an older version; and a channel that is not configured, or whose update fails, is reported without holding back or changing the release. In the tap the pipeline writes the formula `starshift` and no other file, and in the Arch User Repository it adds a commit only after the package passed its tests, never an empty one and never by force.

### DST-011 Installation from the release archive
**Tier:** Core
Installation from the archive shall need nothing but unpacking and copying one file. The binary works from any folder, has no installation step of its own and needs no elevated privileges when the target folder belongs to the user. On macOS this holds for an archive that was downloaded with a command-line program (DST-008).

### DST-012 Package for Arch Linux
**Tier:** Release 1
The project shall maintain a package named `starshift-bin` in the Arch User Repository, and the release pipeline shall update its definition for every release.

| Property | Value |
|---|---|
| Installs | The binary of the release archive for the architecture as `/usr/bin/starshift`, the licence text as `/usr/share/licenses/starshift-bin/LICENSE`, and the completion scripts for Bash, Zsh and Fish that this binary writes with `starshift completion` (CLI-039) when the package is built, as `/usr/share/bash-completion/completions/starshift`, `/usr/share/zsh/site-functions/_starshift` and `/usr/share/fish/vendor_completions.d/starshift.fish` |
| Integrity | The definition contains the SHA-256 checksum of each archive; the build fails when a downloaded archive does not match |
| Dependencies | The OpenSSH client; optional: Git, Docker with Buildx |

### DST-013 Debian and Ubuntu packages
**Tier:** Release 1
Every release shall contain packages in the `.deb` format for amd64 and arm64 that install on the Debian and Ubuntu releases of Tier 1 in DST-020. A package shall contain no script that runs at installation or removal, start no service and add no package source. It is listed in `checksums.txt` and verified like an archive (DST-008) before it is installed with the package manager. An upgrade is the installation of the package of a newer release; a package repository is not part of Release 1 ([18-deferred-and-excluded.md](18-deferred-and-excluded.md)).
The release pipeline builds the packages from the binaries of the archives. A package depends only on the inputs of DST-007 and on the version of the packaging tool, and the two build machines of DST-007 shall give the same bytes for it. Before a release is published, each package is installed, upgraded from a package of a lower version that the same run built, and removed in containers of the official images of the current stable release of Debian and of the current LTS release of Ubuntu, under the tags `debian:stable` and `ubuntu:latest`, on amd64 and on arm64; after the removal no path of the package is left.

| Property | Value |
|---|---|
| Installs | `/usr/bin/starshift`; the completion scripts that the same binary writes with `starshift completion` (CLI-039), as `/usr/share/bash-completion/completions/starshift`, `/usr/share/zsh/vendor-completions/_starshift` and `/usr/share/fish/vendor_completions.d/starshift.fish`; the licence text under `/usr/share/doc/starshift/`, in the file `copyright` that Debian Policy names, which holds the notices file of the archive, an empty line and the licence text (DST-033). The minimised images of Ubuntu keep no other file of that folder |
| Content | The binary and the texts of the copyright file are those of the archive of the same architecture, byte for byte. Every file belongs to root and has the commit time of the tag |
| Dependencies | The OpenSSH client; recommended: Git |
| Version and file name | The file name holds `<version>` as the tag writes it. The package records `<version>` with a tilde in place of the hyphen before the pre-release identifier, such as `1.5.0~rc.1`, so that the package manager orders a pre-release before its release |
| Signature | None of its own: `checksums.txt`, which lists the package, is signed (DST-004), and the project holds no key for packages |

### DST-041 Homebrew formula
**Tier:** Release 1
The project shall maintain a Homebrew tap, and the release pipeline shall update its formula `starshift` for every release. The formula shall install the binary of the release archive for macOS arm64 unchanged and shall contain no step that removes or changes an extended attribute, a signature or a security setting. The documentation shall give the command that installs the formula by its full name, so that a user trusts this one formula and not the whole tap.

| Property | Value |
|---|---|
| Installs | The binary of the release archive for macOS arm64, the licence text, completion scripts for Bash, Zsh and Fish |
| Integrity | The formula contains the SHA-256 checksum of the archive; the installation fails when the downloaded archive does not match |
| Dependencies | None: macOS ships the OpenSSH client. Optional: Git, Docker with Buildx |

### DST-042 RPM packages
**Tier:** Release 1
Every release shall contain packages in the `.rpm` format for x86_64 and aarch64 that install on the RPM-based distributions of Tier 1 in DST-020. A package shall contain no script that runs at installation or removal, start no service and add no package source. It is listed in `checksums.txt` and verified like an archive (DST-008) before it is installed with the package manager; an upgrade is the installation of the package of a newer release. A package repository is not part of Release 1 ([18-deferred-and-excluded.md](18-deferred-and-excluded.md)), and the package states nothing about RPM-based distributions as servers (DST-019).
The packages are built and compared as DST-013 states for the `.deb` packages, and tested in the same way in containers of the official images of the current release of Fedora and of AlmaLinux, under the tags `fedora:latest` and `almalinux:latest`. The documented installation is `dnf install ./<file>`: dnf checks the digests of a package that its command line names and installs it without an OpenPGP signature, while `rpm --install` of rpm 6, which the current release of Fedora ships, refuses a package without one unless an option switches that check off, which the documentation does not name (DST-008).

| Property | Value |
|---|---|
| Installs | `/usr/bin/starshift`; the completion scripts that the same binary writes with `starshift completion` (CLI-039), as `/usr/share/bash-completion/completions/starshift`, `/usr/share/zsh/site-functions/_starshift` and `/usr/share/fish/vendor_completions.d/starshift.fish`; the licence text and the notices file of the archive (DST-033) as `LICENSE` and `NOTICE` under `/usr/share/licenses/starshift/`, marked as licence files. The package owns that folder, so that its removal removes it |
| Content | The binary, the licence text and the notices file are those of the archive of the same architecture, byte for byte. Every file belongs to root and has the commit time of the tag |
| Dependencies | The OpenSSH client; recommended: Git |
| Version and file name | The file name holds `<version>` as the tag writes it. The package records the release `1` and `<version>` with a tilde in place of the hyphen before the pre-release identifier and an underscore in place of each further hyphen, such as `1.5.0~rc.1`, so that the package manager orders a pre-release before its release |
| Signature | None of its own, as for a `.deb` package (DST-013) |

### DST-045 Install script
**Tier:** Core
Every release shall carry the file `install.sh` of the repository at its tag, a script for the POSIX shell, which the documentation presents after the steps of DST-008 as a further way to install, with the command of the first table and with the steps that download the script, show it and then run it. The script shall install the binary of the archive of the platform from the same release unchanged, as the second table states, and change nothing else; besides the utilities of POSIX it needs `curl`, `tar`, `gzip` and `sha256sum` or `shasum`. Before every release the pipeline shall run the tests of the third table with the files of that release, served on the loopback address of the runner, and publish no release while one of them fails.
Why: a person who installs with one command gets the checksum of DST-008 always, and its signature wherever `cosign` is present, instead of a download without any check.

| Documented command |
|---|
| `sh -c "$(curl -fsSL https://github.com/brmnl/starshift/releases/latest/download/install.sh)"` |

| Subject | Behaviour |
|---|---|
| Form | Written for the POSIX shell, with no feature of Bash, under `set -eu`. The whole script is one function, called on the last line, so that a download that was cut off runs nothing |
| Downloads | Only over HTTPS with TLS 1.2 or later, redirects included (`curl --proto '=https' --tlsv1.2 -fsSL`); only `--base-url` of a test admits plain HTTP, to the loopback address. The files go into a temporary folder that is removed when the script ends, also after an error or a signal |
| Platform | From `uname`: Linux on amd64 and arm64 and macOS on arm64, also in a shell under Rosetta; any other platform is refused with a message that names it and the platforms of DST-001, with exit status 1 |
| Version | The latest release, found where the address `releases/latest` of the repository leads, without the API of GitHub; or the version of `--version X.Y.Z`, with or without a leading `v`. A pre-release is never installed: a version with a pre-release identifier is refused, and so is a latest release that carries one |
| Verification | The archive is always checked against `checksums.txt` of the same release. Where `cosign` is on the `PATH`, the signature of `checksums.txt` is verified first, with the command of step 2 of DST-008; otherwise, where `gh` is on the `PATH` and logged in, the provenance of the archive with the command of the alternative of DST-008. Where neither is, the script states on standard error that only the checksum was checked and that this detects a damaged download, not a changed release. The unpacked binary is started once with `version --short` and has to report the version. After a failed check nothing is installed |
| Target folder | `~/.local/bin`, or `/usr/local/bin` when run as `root`; `--prefix DIR` installs into `DIR/bin`, and `DIR` is an absolute path. A missing target folder is created with mode 0755. The script raises no rights and starts no `sudo`; a folder that the account cannot write is refused |
| `PATH` | When the target folder is not on the `PATH`, or the `PATH` finds another `starshift` first, the script says so on standard error and shows what to change. It changes no start-up file of a shell |
| Update | The binary is written to a temporary file in the target folder and renamed to `starshift`, so that the folder holds the old or the new binary at any time. When the installed binary already reports the wanted version with `starshift version --short`, the script says that it is up to date, downloads no archive and changes nothing |
| Other package manager | When the `starshift` that the `PATH` finds, or the one in the target folder, belongs to Homebrew, `dpkg`, `rpm` or `pacman`, the script changes nothing and names the command that updates it with that package manager. It ends with exit status 0 when that binary already has the wanted version, and 1 otherwise |
| Options | `--help`, `--version X.Y.Z`, `--prefix DIR`, `--quiet`, which leaves only warnings and errors, and `--base-url URL`, documented as for tests only: it replaces `https://github.com/brmnl/starshift` as the address of the releases and starts with `https://`, or with `http://127.0.0.1` or `http://[::1]` for a server on the loopback address. The identity that `cosign` checks stays that of DST-004. The script asks nothing |
| Exit status | 0 when `starshift` is installed or up to date, 1 when nothing was installed, 2 for a usage error |

| Test before a release | On |
|---|---|
| A fresh installation: the installed binary equals the binary of the archive and reports the version; the script states that only the checksum was checked | Linux amd64 and arm64 in containers of the current releases of Debian, Fedora and AlmaLinux of Tier 1 in DST-020, Linux amd64 in a container of Arch Linux, each as `root`; macOS on the runner `macos-latest` |
| A second run, and a run with the version pinned: up to date, nothing changed | The same |
| An update of an older binary: a new file replaces it | The same |
| A fresh installation from the signed files, once verified with `cosign` and once with `gh` | Linux amd64 and arm64 and macOS arm64 on the runners |
| For a version with a pre-release identifier, which the script never installs, in place of the other rows: the script refuses the version as the latest release with exit status 1 and as `--version` with exit status 2, and installs nothing | Where each of the other rows runs |

### DST-015 Explicit upgrades and no resident process
**Tier:** Core
`starshift` shall be upgraded only by installing another version by a method of DST-010: it has no command that replaces its own binary, never checks whether a newer version exists and contacts no network for that purpose. `starshift` shall install and start no resident process (daemon, agent or scheduled job) on the operator machine or on a server, and after a command that ran to its end no process that `starshift` started remains on the operator machine. What an interrupted command can leave, and the processes of `exec` and of tasks that keep running on a server, are stated in [00-overview.md](00-overview.md), sections 6.4 and 6.5. The documentation shall recommend that CI pipelines pin an exact version and verify it.

### DST-016 Files on the operator machine
**Tier:** Core
Outside the project, `starshift` shall keep its own files only in the folders of the table; their content and modes are in [16-security.md](16-security.md) (SEC-026), the files of the project folder `.starshift/` in [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-023, HST-034), the log files in [15-cli-and-output.md](15-cli-and-output.md) (CLI-034). It shall change no start-up file of a shell and no other file of the home directory, except where a command exists for that purpose. The folders and their defaults are the same on Linux and on macOS. Removing the binary and these folders removes `starshift` from the operator machine completely and has no effect on any server.

| Purpose | Folder | Default |
|---|---|---|
| State: operation logs | `$XDG_STATE_HOME/starshift/` | `~/.local/state/starshift/` |
| Cache: data that can be recreated | `$XDG_CACHE_HOME/starshift/` | `~/.cache/starshift/` |
| Run time: sockets and temporary files of a running command | `$XDG_RUNTIME_DIR/starshift/` | A private folder in the directory that `TMPDIR` names, otherwise in `/tmp`. macOS sets no `XDG_RUNTIME_DIR`, so this default applies there |

## 3. Prerequisites on the operator machine

### DST-017 Prerequisites per operation
**Tier:** Core
`starshift` shall need other programs on the operator machine only for the operations of the table; each row adds to the rows above that apply. Programs that hooks and secret commands call, such as a scanner or the command line of a password manager, are prerequisites of the project, not of `starshift`. On macOS the Docker Engine of the rows on builds runs in a virtual machine that a product of the user provides: `starshift` installs, starts and configures no such product, and delivery through the local registry needs a container port published on `127.0.0.1` to be reachable from the operator machine and from that engine.

| Operation | Needs |
|---|---|
| The static commands ([00-overview.md](00-overview.md), section 9) and the help of every command | Nothing |
| Every command that contacts a server | The OpenSSH client 8.9 or later ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-009) |
| `build`, and `deploy` when it builds | The Docker command line with Buildx and a Docker Engine that it reaches, into whose image store the image is built. Git, whenever the source or the version is taken from Git: by default also with a supplied version, but not for a working-tree build with a supplied version outside a Git work tree. Versions and further conditions: [03-build-and-images.md](03-build-and-images.md) (IMG-046) |
| `deploy` when it builds, without a registry | A Docker Engine on the operator machine that runs the local registry ([03-build-and-images.md](03-build-and-images.md), IMG-033, IMG-046) |
| `deploy --version` with an existing version, and `rollback`, with or without a registry | The OpenSSH client only: neither Docker nor Git ([03-build-and-images.md](03-build-and-images.md), IMG-028, IMG-039) |
| An operation that verifies signatures under `registry.verify` ([03-build-and-images.md](03-build-and-images.md), IMG-041), and no other operation; a deployment that builds its image verifies none | cosign, at the minimum version of IMG-046 |
| An operation that runs a hook entry or a secret command on the operator machine | `/bin/sh` ([13-hooks.md](13-hooks.md), HKS-005; [12-secrets.md](12-secrets.md), SCT-004) |

### DST-018 Checking of prerequisites
**Tier:** Core
`starshift` shall check only the prerequisites of the operation that is being run, after the configuration has been validated and before it runs a hook, contacts a server or starts a build. When one is missing or too old, the command shall end with exit class 4 and shall have changed nothing. The message names the program, the minimum version, the version found if any, the part of the operation that needs it and, where a configuration key causes the need, that key. The messages for the prerequisites of images, all reported in one run, are in [03-build-and-images.md](03-build-and-images.md) (IMG-047); `doctor` reports the state of all prerequisites ([14-operations.md](14-operations.md), OPR-024).

## 4. Supported platforms and versions

### DST-019 Server platforms
**Tier:** Core
Servers shall be supported in the two tiers of the first table. A server belongs to Tier 2 because of what `server check` observes: `starshift` shall not refuse a server because of the name or version of its distribution. Before every release the suites of the second table shall run, and the compatibility matrix (DST-022) and the release notes (DST-040) shall give every Tier 1 combination of distribution and architecture the state of verification that the suites of that release established, and no other. Changes to the tiers are announced in the release notes.

| Tier | Platforms | Commitment |
|---|---|---|
| Tier 1 | Debian 13, Ubuntu 24.04 LTS and Ubuntu 26.04 LTS on amd64 and arm64, with Docker Engine from the official package repository of Docker at a supported version (DST-021), not in rootless mode, with cgroup version 2, the systemd cgroup driver and AppArmor enabled | Before every release the suites of the second table run, each for the distributions and architectures that its row names, and a release is not published while one of them fails. `server setup` installs Docker Engine ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-045). A defect on a Tier 1 platform blocks a release, whatever the state of verification of that platform |
| Tier 2 | Any other Linux server on amd64 or arm64 on which `server check` reports no finding of severity `blocking` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-044), a server with a Tier 1 distribution whose engine does not use the systemd cgroup driver or on which AppArmor is not active included. A `warning`, such as the one that the server is outside Tier 1, does not exclude a server | Expected to work, not tested for releases. `server setup` prepares the state directory and provides no installation of Docker Engine ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-045). A defect that can be reproduced on Tier 1 is a defect of `starshift`; any other is documented as a known limitation |
| Not supported | Rootless Docker, container engines other than Docker Engine, cgroup version 1, 32-bit systems, and operating systems other than Linux, Windows and macOS among them | `server check` and the preflight phase refuse them ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-033, HST-044); [18-deferred-and-excluded.md](18-deferred-and-excluded.md) lists them |

| Suite | What it verifies | Against | Runs for | State it establishes |
|---|---|---|---|---|
| Container suite | Deployments, rollback, the traffic switch under load with counted failures, recovery after an interruption, locks, secrets, hooks, and several projects on one server | Several independent servers, each a container with the packages, the shell and the utilities of the distribution, an SSH server and a Docker Engine of its own; dual-stack servers and servers reachable over IPv6 only; a registry and a certificate authority inside the test environment | Every Tier 1 distribution on amd64 and on arm64, with Docker Engine at the minimum and at the newest supported version and with the image that the tag of each supported line of the ingress names (DST-021) | Verified in a container userspace |
| Host suite | `server setup` installing Docker Engine, the Docker service under the init system, the restart of the daemon and what survives it, AppArmor where it is active, a firewall on the host, the modes and owners of the state directory, `server check`, and a deployment | An installation of the distribution with its own init system and kernel, reached over SSH | The current LTS release of Ubuntu on amd64 and on arm64, on the hosted runners of DST-020. Ubuntu 24.04 LTS is verified by the container suite alone | Verified on a host |
| Neither | | | Whatever neither suite ran for | Not verified |

### DST-020 Platforms of the operator machine
**Tier:** Core
The operator machine shall be supported on Linux and on macOS at the levels of the table, whose states of verification are those of DST-019. Any CI system that can run a binary of DST-001 is supported; `starshift` needs no integration that is specific to one CI system. Tier 1 holds the current version of each platform at the time of the release, as the table names it, and no older version is tested for a release; an older version of a distribution of Tier 1, such as Ubuntu 24.04 LTS, is Tier 2. On macOS only arm64 is supported, from the major version of Tier 1 on; a newer major version is Tier 2, and an older one is not supported. GitHub offers no label `ubuntu-latest` for arm64, so the workflows name the label of the current LTS release of Ubuntu for arm64 and change it with each new LTS release. Native Windows is deferred ([18-deferred-and-excluded.md](18-deferred-and-excluded.md)): no binary for Windows shall be published, and the documentation shall name the Linux binary in WSL2 as the way to use `starshift` on Windows, state that WSL2 is no build target and has no tests of its own, and state its known limits.

| Level | Platforms | Commitment |
|---|---|---|
| Tier 1, verified on a host | The current LTS release of Ubuntu, the one that the hosted runner `ubuntu-latest` of GitHub runs, on amd64 and arm64 | The test suite for the operator machine runs natively on each before every release, with deployments to servers in containers. A defect blocks a release |
| Tier 1, verified on a host without deployment | macOS on arm64, the major version that the hosted runner `macos-latest` of GitHub runs | The unit tests and the tests of the command line, of the static commands, of the handling of the OpenSSH client, of file modes and of folders run natively before every release, and connect to nothing outside their runner. Deployment, build and delivery through the local registry are verified on Linux only. A defect blocks a release |
| Tier 1, verified in a container userspace | The current stable release of Debian, the current release of Fedora and the current release of AlmaLinux, which is compatible with Enterprise Linux, each on amd64 and arm64, and Arch Linux on amd64, each as the official container image under the tag `debian:stable`, `fedora:latest`, `almalinux:latest` or `archlinux:latest` holds it | The test suite for the operator machine runs in a container with the userspace of the distribution before every release, with the installation, the upgrade and the removal of the package of that distribution. A defect blocks a release |
| Tier 2 | Any other Linux distribution with kernel 3.2 or later and the OpenSSH client 8.9 or later, older releases of the distributions of Tier 1, Ubuntu 24.04 LTS, Arch Linux on arm64, distributions derived from Arch Linux and a Linux distribution in WSL2 among them; macOS on arm64 in a major version newer than that of Tier 1 | Expected to work, not tested for releases |

### DST-021 Supported versions of components
**Tier:** Core
The components of the table shall be supported from the stated version on; a version below a minimum is refused as the document in the last column states. The statements of this specification about these components were verified for the versions named in [assumptions.md](../design/assumptions.md). The container suite of every release (DST-019) shall run against the minimum and against the newest supported version of Docker Engine and of the other components of a server that have a version, and against the newest image of each supported line of the ingress, and the test suite for the operator machine against the minimum version of the OpenSSH client and of Buildx in a container and against the versions that the platforms of DST-020 ship.

| Component | Where | Supported | Stated in |
|---|---|---|---|
| Docker Engine | Server | 29.8.2 or later; an older engine is refused, and no version below it is accepted with a warning | [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-033) |
| Ingress image (Caddy with the switch module) | Server | The supported lines of the release, and Caddy at the minimum supported version or later | [06-ingress.md](06-ingress.md) (ING-002) |
| Bash; `sync` of the core utilities; `flock` of util-linux | Server | Bash 4.0 or later; GNU coreutils 8.24 or later, or the implementation of the core utilities that a Tier 1 distribution ships in its place; `flock` present | [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-037) |
| OpenSSH client | Operator machine | 8.9 or later | [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-009) |
| Docker command line and Buildx | Operator machine | The minimum version of Buildx | [03-build-and-images.md](03-build-and-images.md) (IMG-046) |

### DST-022 Compatibility matrix
**Tier:** Release 1
The documentation of every release shall contain a compatibility matrix with at least the rows of the table. Its values shall be those that the release enforces.

| Row | Content |
|---|---|
| Docker Engine on servers | Minimum version, versions tested |
| Ingress image | The repository, the supported lines, the minimum supported version of Caddy, and, for information, the precise tag and the digest of the image that the tag of each line named when the release was tested |
| OpenSSH client | Minimum version, versions tested |
| Docker and Buildx on the operator machine | Minimum versions, versions tested |
| Bash and core utilities on servers | Minimum versions of Bash and of GNU coreutils, and the implementations of the core utilities that were tested |
| Server platforms | Tier 1 distributions and architectures, each with its state of verification for this release (DST-019) and the runner image and kernel on which it was established |
| Platforms of the operator machine | Tier 1 and Tier 2 platforms, each Tier 1 platform with its state of verification (DST-020); for macOS the version tested and the statement that deployments are verified on Linux only; for Windows the reference to WSL2 |
| Configuration format | Versions accepted |
| State format | Versions read and written |
| JSON output | Schema versions produced |

## 5. Versioning

### DST-023 Semantic Versioning
**Tier:** Core
Versions of `starshift` shall follow Semantic Versioning 2.0.0, with breaking changes to an interface of DST-024 limited as the table states. Versions are `0.y.z` until all four interfaces are declared stable; `1.0.0` is the first version with that declaration. A patch version contains fixes only.

| Versions | A breaking change happens |
|---|---|
| `0.y.z` | Only in a new minor version, never in a patch version, and is listed in the release notes |
| From `1.0.0` | Only in a new major version |

### DST-024 Versioned interfaces
**Tier:** Core
`starshift` shall have the four public interfaces of the table, each versioned and each with a defined meaning of a breaking change. The reserved labels ([00-overview.md](00-overview.md), section 4.4) and the schemes of the manifest hash and of the definition hash ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-001, REL-002) are part of the state format. Text written for people, such as progress lines, tables and messages, is not an interface and may change in any version. There is no programming interface: `starshift` cannot be used as a library.

| Interface | Version marker | Compatible change | Breaking change |
|---|---|---|---|
| Commands, options, recognised environment variables ([15-cli-and-output.md](15-cli-and-output.md), CLI-010) and exit classes (CLI-027) | The version of `starshift` | New commands, new options, new values of an option; a new option changes nothing when it is not given | Removing or renaming a command, option or variable, or changing its meaning; changing a default so that the effect on servers differs; changing the meaning of an exit class |
| Configuration format | The integer `version` in the configuration file ([01-configuration.md](01-configuration.md), CFG-011, CFG-013) | New optional keys whose default keeps the earlier behaviour; new allowed values | Removing or renaming a key; changing the meaning or the default of a key. These need a new format version |
| JSON output | The schema identifier in every JSON document ([15-cli-and-output.md](15-cli-and-output.md), CLI-024) | New fields; consumers ignore fields they do not know | Removing or renaming a field; changing its type or meaning. These need a new schema version |
| State format | The integer format version of the state directory and of each record ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-004) | New fields; readers ignore fields they do not know; a final record is never rewritten. Within one major version a newer version reads and writes the state that every older one wrote, without a migration step | Anything an earlier reader would misread. This needs a new format version and an explicit upgrade, which Release 1 does not have |

### DST-025 Deprecation
**Tier:** Release 1
Before a command, an option, an environment variable, a key, a value or a format version is removed, it shall be deprecated: the release notes of the version that introduces the deprecation announce it, the help marks the item, and the item keeps working with unchanged behaviour for at least two minor versions and at least six months, and from `1.0.0` until the next major version. From that version on, every use shall produce one warning that names the item, the replacement and the first version without the item, on standard error and in JSON output with the code `deprecated.<element>` ([15-cli-and-output.md](15-cli-and-output.md), CLI-031), without changing the exit class. A version that introduces a new configuration format version shall accept the previous one until the next major version at the earliest, and `starshift` shall never rewrite a configuration file to another format version. A removed name of a hook point, key or command is not kept as a hidden alias: its use is an error that names the replacement.

### DST-026 Stricter validation
**Tier:** Release 1
When a version of `starshift` rejects a configuration that an earlier version accepted, or refuses an operation that an earlier version performed, the message shall state the rule, the choices that satisfy it and, where one exists, the command that applies the choice to what is already deployed. The change shall be listed in the release notes as a breaking change and be preceded by a deprecation warning (DST-025), unless it closes a vulnerability: it may then appear in any version, and the security advisory explains it. `starshift` shall never ignore a key that it does not know or no longer supports: apart from the extension keys `x-<name>`, such a key is an error ([01-configuration.md](01-configuration.md), CFG-010, CFG-047). It shall never relax a security check silently to keep an older configuration working.

### DST-027 State format versions that are not supported
**Tier:** Core
Before a command changes anything on a server, it shall compare the format version of the state directory ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-004) with the versions it supports and act as the table states. `starshift` shall never drop a field of a record that it does not understand and shall never change the state format as a side effect of another command. After an upgrade that did not change the state format, an older version of the same major version can be used again.

| State format of the server | Commands that only read | Commands that change state |
|---|---|---|
| One that this version of `starshift` reads and writes | Work | Work |
| Newer than this version supports | Show what they can interpret, with a warning that names the minimum version of `starshift` recorded in the state directory | Refused with exit class 4 and the code `state.unsupported_format` ([15-cli-and-output.md](15-cli-and-output.md), CLI-031); the message names that minimum version; nothing is changed |
| Older than this version writes; this does not arise in Release 1, which has one state format and no upgrade command | Work | Work in the older format if this version still writes it; otherwise refused with exit class 4, naming the versions of `starshift` that write it |

### DST-028 Effect of a new version on servers
**Tier:** Core
Installing or running another version of `starshift` shall not, by itself, change what runs on a server: commands that only read change nothing with any version, and no stateful service is updated and no ingress is replaced because the version of `starshift` changed ([16-security.md](16-security.md), SEC-009). A difference between the version that created an object and the version that inspects it is not drift ([14-operations.md](14-operations.md), OPR-010); a definition hash of an earlier scheme version is compared as [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-002) states, so that a new version of `starshift` alone never makes a container count as changed. Operators who work on the same server may use different versions of `starshift` as long as each supports the state format of the server (DST-027).

## 6. Migration guidance

### DST-029 Guide for migration from manual Docker
**Tier:** Release 1
The documentation shall contain a guide for moving a service that is run with plain Docker commands to `starshift`, with at least the parts of the table.

| Part | Content |
|---|---|
| Mapping table | The common options of `docker run` and their keys: image, command and entry point, environment variables, published ports (`routes` for HTTP, `publish` for other protocols), volumes, restart policy, health check, labels |
| No setting | What `starshift` chooses itself: container names, networks and the reserved labels |
| Procedure | The procedure of DST-032 |

### DST-030 Guide for migration from Docker Compose
**Tier:** Release 1
The documentation shall contain a guide for moving a project from Docker Compose to `starshift`, with at least the rows of the first table, the settings of the second table, each with its reason and the alternative where one exists, and a worked example that converts a typical file with a web service and a database. `starshift` shall not read Compose files: key names follow Docker Compose where the meaning is identical, with the exceptions that the mapping table lists, and the guide shall state that the shared names are for familiarity and do not make a Compose file valid input. The guide shall state how the replacement of a routed application service differs, with a reference to [00-overview.md](00-overview.md), section 6.1.

| Docker Compose | `starshift` |
|---|---|
| `services.<name>` | `services.<name>`; a database or similar service also with `stateful: true` |
| `image` | `image`, for the project or per service; servers run the image by digest |
| `build` | `build`; the image is built where `starshift` runs, never on a server |
| `command`, `entrypoint` | The same keys |
| `environment` | `environment`; sensitive values through `secrets` |
| `secrets` | The top-level key `secrets` with a source per secret, delivered as an environment variable or as a file under `/run/secrets/<name>` |
| `healthcheck` | `health`, with `interval`, `timeout`, `retries` and `start_period` |
| `ports` for HTTP and HTTPS | `routes`; the ingress publishes the configured HTTP and HTTPS ports, by default 80 and 443 |
| `ports` for other protocols | `publish` |
| Named `volumes` | `volumes`; an existing volume through an explicit reference |
| `restart` | `restart`, by default `unless-stopped` |
| `stop_grace_period` | `stop_timeout` |
| `depends_on` | `needs`, which orders replacements and never starts or restarts another service |
| `cap_add`, `cap_drop` | The same keys, within the permitted set; application services start with all capabilities dropped ([08-services.md](08-services.md), SVC-039) |
| `privileged`, `pid: host`, a mount of the Docker socket | The same settings, each only together with its named exception ([08-services.md](08-services.md), SVC-042) |
| `networks` | No setting in the common case; `starshift` creates the networks of a project and environment |
| `docker compose run` for one-off commands | `tasks` and `starshift run` |
| Top-level keys with the prefix `x-` | The same: accepted and ignored at the top level, for fragments that anchors refer to; at no other level |

| Setting without an equivalent | Reason |
|---|---|
| `develop`, `pull_policy: build` | They serve local development; servers hold no source |
| Bind mounts with relative paths | A relative path refers to the machine that runs Docker Compose; servers have no project folder |
| `container_name` | Names are generated, so that two releases can run side by side |
| `env_file` and automatic reading of a `.env` file | Values come from the environment of the operator machine through `${VAR}`, or from `secrets` |
| `profiles` | The configuration and the environment determine which services run, not options of a command |
| `network_mode: host`, `devices` | Not offered: they would give a container the network or the devices of the server |
| `deploy` and its sub-keys, `scale` | They describe another orchestrator or several replicas per server ([18-deferred-and-excluded.md](18-deferred-and-excluded.md)) |
| `depends_on` with `restart: true` | `starshift` never restarts a service because another service was replaced |
| `links`, `extends` | Not part of the configuration format |

### DST-031 Reuse of existing resources through explicit references
**Tier:** Release 1
The migration guides shall describe how a project uses the existing resources of the table, each through an explicit reference in the configuration. A resource used through a reference stays outside the management of `starshift`: it is never labelled, changed or deleted, by any command ([16-security.md](16-security.md), SEC-024).

| Existing resource | How it is used |
|---|---|
| A Docker volume with data | Declared with `external: true` in the service that mounts it ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-023) |
| A registry and the images in it | Named under `image` and `registry`; an existing image is deployed with `deploy --version` ([03-build-and-images.md](03-build-and-images.md), IMG-028) |
| A database or another service operated outside `starshift` | Reached through its address, given as an environment variable or a secret |
| A Docker network operated outside `starshift` | Named as an external network ([11-networking.md](11-networking.md), NET-024) |

### DST-032 Migration without adoption
**Tier:** Release 1
`starshift` shall offer no command that takes over containers, networks or volumes that it did not create, and none that converts a deployment made by other means; an object that has a needed name and was not created by `starshift` refuses the operation with the finding `name.collision` ([16-security.md](16-security.md), SEC-024). Migration is a new deployment beside the existing one, followed by removal of the existing one by its own means. The migration guides shall describe the procedure of the first table and state, as the second table does, when the interruption of step 3 can be avoided.

| Step | Action |
|---|---|
| 1 | Check the server with `server check` |
| 2 | Write the configuration, with explicit references to the resources that are kept (DST-031) |
| 3 | Free what the new deployment needs exclusively. A container that publishes port 80 or 443 has to stop before the ingress can start ([06-ingress.md](06-ingress.md), ING-005); requests fail from that stop to the first successful deployment. A database container has to stop before the stateful service starts on the same volume, which is refused while another container uses the volume for writing ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-028) |
| 4 | Deploy with `deploy` |
| 5 | Remove the earlier containers with the means that created them |

| Deployment | Interruption |
|---|---|
| A service without data of its own on the server, or with its data in a service operated outside the server that the old and the new deployment can both use | Avoidable: deploy to a new server first, then move the DNS records. Both servers have to serve until the cached DNS answers of clients have expired |
| Data in a volume or in a path of the server | Not avoidable in this way: `starshift` moves no data ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-045, [18-deferred-and-excluded.md](18-deferred-and-excluded.md)), and two servers that both accept writes produce diverging data. The guides describe the steps in general terms (stop writes on the old deployment, transfer the data with the tools of the data service, start the stateful service on the new server on the transferred data, move the traffic) and state that writes are interrupted unless the data service itself offers replication |

## 7. Licence and contributions

### DST-033 Licence
**Tier:** Core
`starshift` shall be released under the Apache License, Version 2.0 (SPDX identifier `Apache-2.0`), with the licence text in a file named `LICENSE` in the repository. Every archive and package shall contain the licence text and a notices file with the licence texts of the dependencies that the binary contains. Dependencies are limited to the licences listed in [16-security.md](16-security.md) (SEC-030).

### DST-034 Contributions under the Developer Certificate of Origin
**Tier:** Core
Contributions shall be accepted under the Developer Certificate of Origin, version 1.1: every commit of a contribution carries a `Signed-off-by` line with the name and e-mail address of the contributor, and an automated check on every proposed change fails when a commit lacks it. No contributor licence agreement is required. The contribution guide of the repository explains the sign-off and asks that a new feature is discussed in an issue before a change is proposed.

## 8. Documentation

### DST-035 Quick start
**Tier:** Core
The documentation shall contain a quick start that leads from a fresh Tier 1 server and a sample web application to a deployment served over HTTPS, in the steps of the table, and shall state the exit class that each step is expected to have. It shall explain that class 7 of the two steps on the fresh server is the expected result and not a failure of the quick start. An automated test shall run every command of the quick start against a fresh Tier 1 server that is verified on a host (DST-019), with a certificate from a certificate authority inside the test environment, before every release and require exactly these classes. From Release 1 on, the quick start may name `server setup --apply` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-048) in place of the printed script.

| Step | Expected exit class |
|---|---|
| Verified installation (DST-008) | Every verification succeeds |
| `starshift init` | 0 |
| `starshift server trust`, with the fingerprint confirmed | 0 |
| `starshift server check` on the fresh server | 7, with a `blocking` finding for the missing Docker Engine ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-043, HST-044) |
| `starshift server setup --grant-docker-access`, which prints the script of the pending steps | 7, because steps are pending (HST-045) |
| The printed script, run as `root` on the server (HST-047) | Exit status 0 of the script |
| `starshift server check` after the preparation, which also records the engine identity (HST-034) | 0 |
| The first `starshift deploy`, without a registry | 0 |
| `starshift status` | 0 |
| The second `starshift deploy`, after a change | 0 |
| `starshift rollback` | 0 |

### DST-036 Reference generated from the source of validation
**Tier:** Release 1
The reference of the configuration format, which lists every key with its type, default, allowed values and meaning, and a JSON Schema of each supported configuration format version shall be generated from the definitions that `starshift` uses to validate a configuration; the reference of commands and options from the definitions that produce the help output. The schema is published as a release asset; every release carries the schema of each format version that was ever published, and the schema of a version that the release no longer reads is carried unchanged. Its content, address and authority are stated in [01-configuration.md](01-configuration.md) (CFG-046). The release pipeline shall fail when the published reference or schema differs from what the definitions of that version generate. It shall check every configuration example in the documentation with `starshift config validate`.

### DST-037 Guides for common cases
**Tier:** Release 1
The documentation shall contain a guide for each of these cases: a routed HTTP service; a background worker without a route; a task that runs before the traffic switch, such as a database migration; a database or cache as a stateful service; deployment of an image built elsewhere; deployment to several servers in batches; a service that publishes a TCP or UDP port; use of a database operated outside `starshift`; use in a CI pipeline; servers reachable over IPv6 only. Each guide shall state the limits that apply to its case, with a reference to [00-overview.md](00-overview.md), section 6.

### DST-038 Troubleshooting and manual recovery with standard tools
**Tier:** Core
The documentation shall contain a troubleshooting guide that covers, for each exit class other than 0, what the class means, how to find the cause, and which command continues or reverts. It shall contain a guide for manual recovery that shows how to manage a deployment without `starshift`, with Docker commands and the standard utilities of the server only, and covers at least the subjects of the table. An automated test shall run the steps of the guide for manual recovery before every release, on a server on which `starshift` is not available.

| Subject of the guide for manual recovery |
|---|
| Listing everything that belongs to a project and environment through the labels of [00-overview.md](00-overview.md), section 4.4 |
| Finding the current and the previous release in the state directory ([design.md](../design/design.md), section 3.1) and reading a release record |
| Reading the log of a container and restarting it |
| Returning to the previous release by hand, including the change of the ingress configuration and its validation and reload with the commands of Caddy |
| Reading the ingress configuration and the state of certificates |
| Finding out which operation holds the lock, and reading the audit log ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-016, STA-025) |
| Repairing, or removing by hand, a release record that cannot be read, and what is lost when it is removed. While such a record is newer than the newest readable `succeeded` record, the current release of the server is `unknown` and commands that need it are refused ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-006) |
| What to do when the next command of `starshift` finds the result of manual changes |

### DST-039 Uninstall
**Tier:** Release 1
The documentation shall describe how to remove `starshift` from the operator machine and from a server, as the table states. The guide shall list everything that `starshift` creates on a server, state which steps delete certificates or data, and state that Docker Engine is not removed.

| From | Steps |
|---|---|
| The operator machine | Removal of the binary or package and of the folders of DST-016. This has no effect on servers |
| A server | `remove` for each project and environment ([14-operations.md](14-operations.md), OPR-030), `volume remove` for their volumes ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-040), `ingress remove` for the ingress ([06-ingress.md](06-ingress.md), ING-046), `volume remove --ingress` for the volumes of the ingress (DAT-043), then the documented file operation that removes what remains: the state directory with its lock files, which no command of `starshift` removes ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-006) |

### DST-040 Release notes and upgrade notes
**Tier:** Core
Every release shall have release notes that state the items of the table. The documentation of every released version shall stay available.

| Item of the release notes |
|---|
| New capabilities, fixes and security fixes, the latter with a reference to their advisories |
| Breaking changes and deprecations, each with the replacement |
| The pinned version and digest of the image of the local registry, and the supported lines of the ingress image ([16-security.md](16-security.md), SEC-019), and whether either changed |
| The path of the release workflow and the tag reference of the release, which the verification commands of DST-008 need |
| The configuration format versions, state format versions and JSON schema versions that the release supports, and whether the release changes the state format |
| The steps to upgrade from the previous minor version, including any explicit state upgrade |
| Whether a return to the previous version of `starshift` is possible after the upgrade, and how |
| The state of verification of every Tier 1 platform of servers and of the operator machine for this release (DST-019, DST-020), and what was not verified |
