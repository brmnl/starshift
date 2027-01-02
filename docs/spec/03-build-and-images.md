# 03. Build and images

This document defines how `starshift` identifies, builds, checks and publishes images, how images reach servers with and without a registry, how registries are authenticated, how signatures are verified and which images stay on servers. It owns the keys `image`, `registry` and `build`, the keys `image` and `build` of a service, and the command `build`. Hooks are in [13-hooks.md](13-hooks.md), secret sources in [12-secrets.md](12-secrets.md), `deploy` and release records in [04-deployment-and-releases.md](04-deployment-and-releases.md).

| Term | Meaning |
|---|---|
| Repository | An image name without tag and without digest, for example `registry.example.com/acme/myapp` |
| Registry address | The first component of a repository when it contains a dot or a colon or is `localhost`: a DNS name or IP address with an optional port |
| Project image | The image named by the top-level key `image`. Every service uses it unless it names another image |
| Versioned image | An image identified by the version of the project: the project image, and the image of every service that has a `build` key |
| External image | The image of a service that has an `image` key and no `build` key: produced outside the project and referred to by tag or digest |
| Image ID | The identifier under which the local image store of the operator machine holds a built image |
| Release digest | The digest that identifies an image in a release (IMG-007) |

## 1. Images and registries

### IMG-001 Repository of the project image
**Tier:** Core
The top-level key `image` shall name the repository of the project image. Where `image` has no registry address and `registry.server` is set, the repository is `<registry.server>/<image>`. A versioned image whose repository has no registry address has no registry: it is delivered through the local registry (IMG-032) and is never resolved against Docker Hub, which is used for a versioned image only when it is written as `docker.io` in `image` or in `registry.server`.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `image` | string | The project name | A repository in Docker reference syntax, in lower case, without tag and without digest. The first component may be a registry address |

| Invalid, exit class 3 |
|---|
| A tag, a digest, a URL scheme or an upper-case letter in `image` |
| A registry address in `image` that differs from `registry.server` |

### IMG-002 Registry address and credentials
**Tier:** Core
The top-level key `registry` shall hold the address of the registry of the project image and the credentials for it. `username` and `password` are given together or not at all and apply to that registry, whether its address comes from `registry.server` or from `image`. A registry address on a loopback address is used as written on the operator machine and on every server and is not forwarded; `config validate` reports a warning for it.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `registry.server` | string | None | A DNS name or IP address with an optional port. No scheme and no path |
| `registry.username` | string, or `{ secret: <name> }` | None | A non-empty string, or a reference to a declared secret |
| `registry.password` | `{ secret: <name> }` | None | A reference to a declared secret |

| Invalid, exit class 3 |
|---|
| A value that is not allowed, such as an address with a scheme |
| A literal string as `password`; the message does not print it |
| A reference to a secret that is not declared; the message names it |
| Credentials without a registry address |

### IMG-003 Further registries and separate pull credentials
**Tier:** Release 1
A project shall be able to use images from several registries; credentials are selected by the registry address of each image. When `pull` is set for a registry, servers receive the `pull` credentials for it and never the main credentials, which are then used only on the operator machine; without `pull` the main credentials serve both. A registry without declared credentials is used without credentials by servers, and by Docker on the operator machine with what its own configuration provides (IMG-030).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `registry.additional` | map | `{}` | Keys are registry addresses. Each value is a map with `username`, `password` and optionally `pull` |
| `registry.pull` | map | None | `username` and `password`, in the forms of IMG-002 |
| `registry.additional.<address>.pull` | map | None | As `registry.pull` |

Docker Hub is written `docker.io`; the addresses `index.docker.io` and `registry-1.docker.io` are treated as `docker.io`. An address that is both the registry address of the project image, whether that address comes from `registry.server` or from `image` (IMG-002), and a key of `registry.additional` is invalid (exit class 3). Two keys of `registry.additional` that are one address are invalid in the same way. Addresses are compared without regard to case and with the addresses of Docker Hub treated as one.

### IMG-004 Clients of a registry and their trust
**Tier:** Core
A registry of the configuration is the registry of a versioned image, a registry named under `registry.additional`, or the registry of an external image. `starshift` contains no registry client: the clients of the first table contact such a registry, each with its own trust settings, which `starshift` never changes. No key and no option allows plain HTTP or switches certificate verification off for such a registry, and `starshift` shall pass no such option to a client; only the local registry (IMG-033) is used without TLS. A Docker Engine that lists a registry of the configuration as insecure produces the finding `docker.insecure_registry` with the severity `blocking`, as the second table states. The documentation shall state where each client finds the certificate of a private certificate authority; `starshift` installs none.

| Client | Contacts a registry to | Trust settings | Certificate of a private authority |
|---|---|---|---|
| Docker on the operator machine: the command-line client with Buildx, and the Docker Engine | Look up a version tag, push, confirm a push | Their own | In the trust settings of Docker on the operator machine |
| The builder | Read base images and cache | Those of the builder, which `starshift` does not read; a builder that runs in a Docker Engine uses those of that Engine | In the registry settings of the builder |
| cosign, when `starshift` runs it (IMG-041) | Verify a signature | The trust store of the operator machine | In that trust store |
| The Docker Engine of each server | Resolve a reference, pull | The settings of the daemon of that server | In `/etc/docker/certs.d/<registry address>/` on the server, or in the trust store of the server |

| `docker.insecure_registry` | Rule |
|---|---|
| Read | The registry settings that the Engine reports. For a server: before it is asked to resolve a reference or to pull, in `server check` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-044) and in `doctor` ([14-operations.md](14-operations.md), OPR-025). For the operator machine: with the prerequisites of a run that publishes to that registry (IMG-046) |
| Operation | Ends with exit class 4 before a request for that registry is sent to that Engine and before anything is changed on any server or in any registry |
| Checking command | Ends with exit class 7, as for every `blocking` finding ([14-operations.md](14-operations.md), OPR-023) |
| Message | Names the machine, the registry and the entry of the daemon settings, and the two ways forward: remove the entry, or use another registry |
| Override | None |
| Registry on a loopback address | Exempt |

### IMG-005 External image of a service
**Tier:** Core
A service with an `image` key and no `build` key shall run an external image. Its reference follows Docker's rules: without a registry address it refers to `docker.io`, and a single component refers to `docker.io/library/<name>`. A reference with a tag is resolved to its release digest once, when a release is created, as IMG-028 states for a version; a reference with a digest is used with that digest, and its tag is ignored. Servers pull an external image from its registry; the local registry never carries one, `starshift` never builds, tags or pushes one, and the check phase does not concern it.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `services.<name>.image` | string | The project image | Without `build`: a full image reference with a tag, a digest, or both; a reference with neither is invalid (exit class 3), and no `latest` is implied. With `build`: a repository, as in IMG-001 |

### IMG-006 Further versioned images
**Tier:** Release 1
A service with a `build` key shall have its own versioned image, built and published with the same version as the project image. `build: false`, on a service or at the top level, declares a versioned image that `starshift` never builds and that must exist under the version being deployed (IMG-028). A key that is absent from the `build` map of a service takes its default and does not inherit the value of the top-level `build` key. Services that name the same repository with `build` share one build; credentials are selected by the registry address (IMG-003).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `services.<name>.build` | map, or `false` | Absent | The keys of IMG-013 to IMG-021 except `source`, `allow_dirty` and `builder`, which exist only at the top level |
| `services.<name>.image` (with `build`) | string | `<repository of the project image>-<service name>` | A repository, as in IMG-001. Required when `build` is `false` |

| Invalid, exit class 3 |
|---|
| Services that name the same repository with different `build` values; the message names the services |
| A versioned image with `build: false` and no registry |

## 2. Image identity

### IMG-007 The release digest
**Tier:** Core
The release digest of an image shall be the SHA-256 digest of the exact bytes of its top-level descriptor as the registry holds it: the image index when the image is an index, which is the case for an image with several platforms or with attestations, and otherwise the single image manifest. It is the only digest in references on servers and in release records, which also hold the platform of each service on the server ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-004). A built image has a release digest only when its push has completed (IMG-026); until then it is identified by its image ID. `starshift` shall accept OCI image indexes, OCI image manifests, Docker manifest lists and Docker version 2 schema 2 manifests.

### IMG-008 Digest references and tags
**Tier:** Core
Every pull that `starshift` requests on a server and every container that it creates shall use a reference of the form `repository@sha256:<release digest>`; this includes the ingress image ([06-ingress.md](06-ingress.md), ING-002). The digest of the ingress image is the one that the server records. It is established when the ingress is created or upgraded: `starshift` asks the registry, through the Docker Engine of the server, which digest the tag of the supported line or a fixed precise tag names (ING-002, ING-003). The question pulls nothing, and the pull that follows names the digest. `starshift` shall never pull or run by tag on a server, and the only tags it sets there are those of IMG-035 and IMG-043, which it never moves and never runs. In the repository of an image that it deploys, the only tag `starshift` writes is the version tag of IMG-025: it creates no `latest` and no tag per environment. A cache destination of type `registry` (IMG-020) is outside this rule: every build overwrites it, in a repository that holds no deployed image and from which no server pulls.

### IMG-009 No label is required on an image
**Tier:** Core
`starshift` shall determine which images belong to a project and environment from the release records on the server, by digest, and never from labels or names of images. An image needs no label to be deployed, and an image built outside `starshift` is deployable as it is.

## 3. Version and source

### IMG-010 Version
**Tier:** Core
Every build shall have exactly one version, used for all versioned images of the project and taken from the first of these that is present: the option `--version` of `build`; the environment variable `STARSHIFT_VERSION` ([15-cli-and-output.md](15-cli-and-output.md), CLI-010); the full identifier of the Git commit that is built, 40 hexadecimal characters for a SHA-1 repository. A version shall match `[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}`. `starshift` shall add to every image it builds the labels `org.opencontainers.image.version`, with the version, and `org.opencontainers.image.revision`, with the Git commit identifier when one is known.

| Case | Result |
|---|---|
| The value does not match the pattern | Usage error, exit class 2 |
| The working tree is built with uncommitted changes (IMG-012) and the version comes from the Git commit | The version is `<commit>-dirty-<time>`; `<time>` is the UTC start time of the operation as `YYYYMMDDTHHMMSSZ` |
| No version is given, and the configuration file is not inside a Git work tree or Git is not installed | Exit class 4; the message states that a version must be supplied |
| `deploy --version`, `service update --version` | Selects an existing version and builds nothing (IMG-028). A deployment that builds takes its version from `STARSHIFT_VERSION` or the commit only |

### IMG-011 Build from a snapshot of the commit
**Tier:** Core
With `build.source: commit`, the default, `starshift` shall build from a snapshot of the commit that is checked out, and not from the working tree.

| Subject | Rule |
|---|---|
| Content | The files of the commit as the archive facility of Git produces them; paths with the attribute `export-ignore` are omitted. The commit need not be pushed anywhere |
| Location | A private temporary directory on the operator machine, readable only by the invoking user; removed when the command ends, whatever the outcome |
| Side effects | None on the working tree, the index, the Git directory or any reference; no Git hook runs |
| Build inputs | The build context is the directory of the snapshot that corresponds to `build.context`; the Dockerfile and the `.dockerignore` file are read from the snapshot |
| Moment | Created before the `pre-build` hooks run. Entries at `pre-build` receive the absolute path of the directory that is built in the variable `STARSHIFT_SOURCE_DIR`: the snapshot, or with a working-tree build the folder of the configuration file |
| Uncommitted changes or untracked files in the working tree | The build proceeds; a notice states how many paths are not included and lists up to 20 of them |
| A submodule inside the build context | Refused, exit class 4; the message states that `build.source: working_tree` is needed |
| Files with the attribute `filter=lfs` in the build context | Warning that their content depends on the large-file objects available on the operator machine; it names up to 20 of them. The attributes are those of the commit, which the archive facility of Git reads |
| The configuration file is not inside a Git work tree | Refused, exit class 4; the message names `build.source: working_tree` |

### IMG-012 Working-tree builds and uncommitted changes
**Tier:** Core
With `build.source: working_tree`, or with the option `--working-tree`, `starshift` shall build from the directory as it is on disk; files excluded by Git but not by `.dockerignore` are then part of the build context. Both keys exist only in the top-level `build` key and apply to all versioned images; `build.allow_dirty` can be set for single environments ([01-configuration.md](01-configuration.md), CFG-023).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `build.source` | string | `commit` | `commit`, `working_tree` |
| `build.allow_dirty` | boolean | `false` | `true`, `false` |

| Working tree | Result |
|---|---|
| A Git work tree with uncommitted changes or untracked files | Refused, exit class 4, with a list of up to 20 of the paths |
| The same, with `build.allow_dirty: true` or `--allow-dirty` | Built; a warning lists the paths, and the version carries the `-dirty-<time>` suffix of IMG-010 unless a version was supplied |
| Not a Git work tree | Built without the check for uncommitted changes; a version must be supplied (IMG-010) |

## 4. Build settings

### IMG-013 Context, Dockerfile, target, arguments and labels
**Tier:** Core
The `build` key, at the top level and in a service, shall accept the keys of the table. Before the build starts, `starshift` shall check that the context directory and the Dockerfile exist in the source that is built, in the snapshot for `source: commit` and on disk for `source: working_tree`; a missing one ends the command with exit class 4, and nothing is built. `config validate` shall report a warning for an argument whose name contains `PASSWORD`, `SECRET`, `TOKEN` or `KEY` in any letter case, and name `build.secrets` as the alternative.
Why: build arguments are recorded in the image history and are not secret.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `build` | map, or `false` | `{}` | `false` disables building (IMG-006) |
| `build.context` | string | `.` | A relative path to a directory, from the folder of the configuration file |
| `build.dockerfile` | string | `Dockerfile` | A relative path to a file, from the build context |
| `build.target` | string | None: the last stage | The name of a stage in the Dockerfile |
| `build.args` | map of string to string | `{}` | Build arguments |
| `build.labels` | map of string to string | `{}` | Labels added to the image |

| Invalid, exit class 3 |
|---|
| An absolute path in `context` or `dockerfile` |
| With `build.source: commit`, a context outside the Git work tree |
| A label key in the `dev.starshift.` namespace, or one of the two labels of IMG-010 |
| A secret reference as a value in `args` or `labels` |

### IMG-014 Build secrets
**Tier:** Core
`build.secrets` shall make the listed secrets available to build steps as BuildKit secrets whose identifier is the secret name; a Dockerfile step reads one with `RUN --mount=type=secret,id=<name>`. `starshift` shall resolve them only for an operation that builds, at the time that [12-secrets.md](12-secrets.md) (SCT-013) states, and pass each value through the environment of the build process: never as a build argument, in a command-line argument, in a file, in the build log of `starshift` or in a provenance attestation. This delivery adds a value to no layer and to no entry of the image history. What a build step does with a value that it reads is determined by the build file and cannot be detected; the documentation shall say so.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `build.secrets` | list of strings | `[]` | Names of secrets declared under the top-level key `secrets` |

| Condition | Result |
|---|---|
| A name that is not declared | Invalid, exit class 3 |
| A secret that cannot be resolved | Exit class 4 before any hook runs and before the build starts ([12-secrets.md](12-secrets.md), SCT-013) |
| A value that cannot be delivered to a build: it contains a NUL byte, it is larger than 64 KiB, or the build secrets of one build are larger than 256 KiB together | `secret.not_deliverable` ([12-secrets.md](12-secrets.md), SCT-014), with the same result |

### IMG-015 SSH agent for build steps
**Tier:** Release 1
With `build.ssh: [default]`, build steps that declare `RUN --mount=type=ssh` shall be able to use the SSH agent named by `SSH_AUTH_SOCK` for the duration of the step; no key material is copied into the build. When `SSH_AUTH_SOCK` is not set, the command ends with exit class 4 before the build starts. The setting concerns the build only: agent forwarding on connections to servers is always off ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-016).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `build.ssh` | list of strings | `[]` | The single entry `default`; any other entry is invalid (exit class 3) |

### IMG-016 Builder
**Tier:** Core
`starshift` shall build on the operator machine with the builder that Buildx selects by default, or with the existing builder that `build.builder` names, of any driver, including one that builds on another machine. It shall never create, change, start or remove a builder and shall never use a server of the inventory as a builder on its own initiative. A named builder that does not exist or cannot be used ends the command with exit class 4 before the `pre-build` hooks run. With a builder of another driver than `docker`, the whole image is loaded into the local image store after every build.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `build.builder` | string | None: the builder that Buildx selects by default | The name of an existing Buildx builder. Top level only |

### IMG-017 Build platforms
**Tier:** Core
`starshift` shall always pass the platforms explicitly to the build: those of `build.platforms`, or, when the key is not set, the platforms of all servers of the selected environment that run a service or task using the image (IMG-018). A build for more than one platform produces one image index and needs the image store of IMG-019. The images of the platforms of one index are separate build results and may differ in their files; nothing in a release assumes that they are equal, and the list of asset files of a service is kept per platform ([08-services.md](08-services.md), SVC-047). A platform that the builder cannot build fails the build with exit class 1; `starshift` installs no emulator.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `build.platforms` | list of strings | Derived, see above | `linux/amd64`, `linux/arm64`. Any other value, an empty list and a duplicate entry are invalid (exit class 3) |

### IMG-018 Platform of a server
**Tier:** Core
The platform of each server shall be declared in the configuration and is never inferred during validation: `config validate` checks the declarations and contacts no server, `init` writes no `platform`, and `server check` reports the architecture of each server ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-044). In the preflight phase `starshift` shall compare the declared platform with the operating system and architecture that the Docker Engine of the server reports; a difference ends the command with exit class 4 before any image is pulled and before any service on any server is touched, and the message names the server and both platforms.

| Order | The platform of a server is |
|---|---|
| 1 | The key `platform` of its entry in `servers`, when it is set |
| 2 | Otherwise the single entry of the top-level `build.platforms`, when that list has exactly one entry |
| 3 | Otherwise `linux/amd64`, when the top-level `build.platforms` is not set |

The key `platform` is listed with the other keys of a server in [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-002); its values are `linux/amd64` and `linux/arm64`. When the top-level `build.platforms` has several entries, a server without `platform` is invalid (exit class 3), and the message names the server.

### IMG-019 Image store of the operator machine
**Tier:** Core
An image for more than one platform, and an image with an attestation, shall be built only where the Docker Engine of the operator machine uses the containerd image store. Otherwise the command shall end with exit class 4 before the `pre-build` hooks run; the message names the key that causes the need and the two ways forward: switch the containerd image store on, or build for one platform without attestations. A builder named with `build.builder` does not replace the containerd image store, because every build is loaded into the local image store (IMG-023). An image for a single platform, also for a platform other than that of the operator machine, needs no particular image store.
Why: an image is checked in the local image store before it is published, and only the containerd image store holds an image index.

| Build | Without the containerd image store | With it |
|---|---|---|
| One platform, no attestation enabled | Built; the image carries no attestation | Built |
| More than one platform (`build.platforms`, or derived from the servers) | Refused, exit class 4 | Built as one image index |
| `build.provenance` set to a value other than `false`, or `build.sbom: true` | Refused, exit class 4 | Built with the attestation |

### IMG-020 Build cache
**Tier:** Release 1
By default `starshift` shall pass no cache settings, so that the builder uses its own local cache; external cache is used only when it is configured. The option `--no-cache` of `build` and `deploy` builds without reusing cached layers, and `--pull` makes the build check for newer versions of the base images; both are off by default. A cache destination that the builder cannot write fails the build with exit class 1: the default builder writes one only with the containerd image store.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `build.cache_from` | list of strings | `[]` | Cache sources in Buildx syntax, of type `registry`, `local` or `gha` |
| `build.cache_to` | list of strings | `[]` | Cache destinations in Buildx syntax, of type `registry`, `local` or `gha` |

| Invalid, exit class 3 |
|---|
| An entry of type `inline` or of any other type |
| A `registry` entry whose `ref` is the repository of a versioned image of the project. Both are compared in normalised form: without tag and digest, in lower case, with the registry address and default path of Docker's reference rules (IMG-005) and with the addresses of Docker Hub treated as one (IMG-003) |

### IMG-021 Provenance and SBOM attestations
**Tier:** Release 1
`starshift` shall pass `build.provenance` and `build.sbom` to the build and shall neither sign nor interpret the attestations. An attestation that is enabled needs the image store of IMG-019, and a builder that cannot produce it fails the build with exit class 1. While `build.provenance` is not set, the image carries a provenance attestation only when the default builder builds it into the containerd image store; a set value gives the same result with every builder. `config validate` shall report a warning when `provenance: max` is combined with a non-empty `build.args`, because that mode records the values of build arguments; build secrets are never recorded.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `build.provenance` | boolean or string | Not set: the default of the builder applies | `true`, `false`, `min`, `max` |
| `build.sbom` | boolean | `false` | `true`, `false` |

## 5. Build, check and publish

### IMG-022 `starshift build`
**Tier:** Core
`starshift build` shall run the phases validate, build, check and publish for the versioned images of the project and shall contact no server. The output of the build is shown as it is produced and is not part of a structured result ([15-cli-and-output.md](15-cli-and-output.md), CLI-023). On success the command reports, in text and in the structured result, the version and for each image: the repository; the image ID, when it was built in this invocation; the reference `repository@sha256:<release digest>`, when it is published; the media type; the platforms; whether it was built in this invocation or was already published; and whether it is published. The options `--working-tree`, `--allow-dirty`, `--no-cache` and `--pull` are also accepted by `deploy` when it builds ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-011); with `deploy --version` they are a usage error (exit class 2).

```
starshift build [--services <selection>] [--version <version>] [--working-tree]
             [--allow-dirty] [--no-cache] [--pull] [--skip-hook <name>]...
```

| Option | Value | Default | Effect |
|---|---|---|---|
| `--services` | A selection | All versioned images with building enabled | Builds only the versioned images that the selected services use |
| `--version` | A version | IMG-010 | The version of the build |
| `--working-tree` | None | Off | Builds from the directory on disk for this invocation (IMG-012) |
| `--allow-dirty` | None | Off | Allows a working-tree build with uncommitted changes (IMG-012) |
| `--no-cache` | None | Off | Does not reuse cached layers (IMG-020) |
| `--pull` | None | Off | Checks for newer base images (IMG-020) |
| `--skip-hook` | A hook point or the name of an entry; repeatable | None | Skips it ([13-hooks.md](13-hooks.md), HKS-019) |

| Order | Step |
|---|---|
| 1 | Validate the configuration |
| 2 | Check the prerequisites of the operator machine (IMG-046) |
| 3 | Determine the version and prepare the source (IMG-010 to IMG-012) |
| 4 | Determine which images are already published (IMG-027) |
| 5 | Run the `pre-build` hooks |
| 6 | Build each image into the local image store (IMG-023) |
| 7 | Run the `post-build` hooks (IMG-024) |
| 8 | Push each image with its version tag (IMG-025, IMG-026) |

| Outcome | Exit class |
|---|---|
| All images published, or already published | 0 |
| No registry is configured: images built and checked, nothing published (IMG-039) | 0 |
| The build failed, a hook failed, a push failed, a registry could not be reached or rejected the credentials, or the published image is not the checked one (IMG-026) | 1 |
| Invalid option or version | 2 |
| Invalid configuration | 3 |
| Missing prerequisite, refused source, a version tag that names another image (IMG-025), a published version with `--no-cache` or `--pull` (IMG-027) | 4 |
| Interrupted by a signal: the build process is stopped and nothing further is published | 130 or 143 |

### IMG-023 Build phase
**Tier:** Core
`starshift` shall build each image by running `docker buildx build` on the operator machine with the settings of section 4 and shall load the result into the local image store of the operator machine; no setting changes where the result goes. Every value from the configuration is passed as a separate argument or through the environment, and none is interpreted by a shell. From the end of the build `starshift` identifies the image by its image ID; in the local image store the image carries the name `<repository>:<version>`, which a later build of the same version moves there and in no registry. No image and no version tag is sent to a registry in this phase; a configured cache destination (IMG-020) is outside this rule, and the build writes it in this phase, before the checks run. `starshift` removes no image from the local image store: built images stay there until the user removes them.

### IMG-024 Check phase
**Tier:** Core
After all images are built, `starshift` shall run the `post-build` hooks once and give each entry, for every versioned image, a reference to the local image by its image ID, the repository, the version and the platforms, in the variables that [13-hooks.md](13-hooks.md) (HKS-007) lists. At `post-build`, `STARSHIFT_IMAGE` and the entries of `STARSHIFT_IMAGES` name local images, and `STARSHIFT_IMAGE_DIGEST` is empty, because an image has no release digest until it is published; for an image that was already published (IMG-027) the reference is `repository@sha256:<release digest>`. The hooks act on the image that is published afterwards (IMG-026): scanning, export of an SBOM and image tests belong here. When every image of the invocation was already published, neither the `pre-build` nor the `post-build` hooks run.

| Where | When a `post-build` hook fails |
|---|---|
| Registry | No image is pushed and no version tag is written, for any image. What the build wrote to a configured cache destination (IMG-020) stays |
| Servers | No release is created, no lock is taken, no server is changed |
| Operator machine | The built images stay in the local image store |
| Command | Reports the hook that failed and ends with exit class 1 |

### IMG-025 Publish phase and protection of version tags
**Tier:** Core
When the `post-build` hooks have passed for all images, `starshift` shall publish each built image by pushing it to its repository under the tag `<version>`, after it has looked up that tag in the registry. Publication of an image is complete when the tag resolves to the release digest and IMG-026 holds. `starshift` shall never move a version tag that it finds, and no option overrides this. When one of several pushes fails, the command ends with exit class 1 and reports which images are published; running it again completes the publication (IMG-027).

| The tag `<version>` in the registry before the push | Action | Exit class |
|---|---|---|
| Absent; a repository that does not exist yet counts as absent | The image is pushed with the tag | 0 when the push and the check of IMG-026 succeed |
| Names the image that was built and checked, by the comparison of IMG-026 | Nothing is pushed; the release digest of the tag is used | 0 |
| Names another image | Nothing is pushed and the tag is unchanged; the message names the tag, its digest and the built image | 4 |
| Cannot be looked up | Nothing is pushed | 1 |

The protection has a limit, which the documentation shall state together with the recommendation to make tags immutable in the repositories of versioned images. No registry request creates a tag only when it is absent: when two publishers push the same tag with different images at the same moment, the registry keeps the push that arrives last. A publisher whose check after the push (IMG-026) finds the other image ends with exit class 1 and names the tag; one whose check ran before the other push arrived reports success, although the tag then names the other image. Its release still holds its own digest, and servers run that digest (IMG-008).

### IMG-026 Identity of the checked and the published image
**Tier:** Core
`starshift` shall publish exactly the image that the `post-build` hooks checked: it pushes the image with the image ID recorded at the end of the build and no other, and it pushes an image index whole, never a single platform of it. The release digest is the digest that the completed push reports. After the push `starshift` shall confirm that the registry holds `repository@sha256:<release digest>`, that the version tag resolves to it, and that it is the checked image, as the table states; a difference ends the command with exit class 1 and names the tag to correct. Without the containerd image store an image has no release digest before its push.

| Image store of the operator machine | The published image is the checked one when |
|---|---|
| Containerd image store | The release digest equals the image ID |
| Any other | The image configuration that the pushed manifest names has the image ID as its digest |

### IMG-027 A version that is already published
**Tier:** Core
Before building, `starshift` shall look up, for each versioned image that has a registry, whether the version tag already exists in its repository.
Why: a second build of the same source can produce another release digest, and one version shall name one image.

| The version tag | Result |
|---|---|
| Exists | The image is not built again; the published release digest is used, and the output states that the version was already published |
| Exists, and `--no-cache` or `--pull` was given | Exit class 4 before anything is built; the message states that a published version cannot be replaced and that a new version is needed |
| Does not exist | The image is built |

The rule does not apply to an image without a registry (IMG-039).

## 6. Deploying an existing version

### IMG-028 Resolving a version to digests
**Tier:** Core
`starshift deploy --version <version>` shall deploy images that already exist and shall build nothing, so that building and deploying can run on different machines when a registry is used; `service update --version <version>` ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-011) takes the image of an existing version in the same way, with the same results; the image may have been built by any means (IMG-009). Before the lock phase, `starshift` shall have the Docker Engine of one targeted server resolve `<repository>:<version>` to its release digest for every versioned image that has a registry, once, with the credentials of IMG-031, which are resolved for this ([12-secrets.md](12-secrets.md), SCT-013), and after the check of IMG-004. The operator machine needs neither Docker nor Git for this, and the tag is not used afterwards: the release holds the digests. Versioned images with `build: false` are resolved in the same way in every deployment, with the version of that deployment; without a registry a version is resolved from the release records (IMG-039).

| Condition | Result |
|---|---|
| The version tag does not exist in the repository of a versioned image that the command needs | Exit class 4 before any lock is taken; the message names the repository and the version |
| The registry cannot be reached from the server, or rejects the credentials | Exit class 4 in the same way, with the cause that the Engine gives |

### IMG-029 Image set of an operation and platform coverage
**Tier:** Core
The image set of an operation shall hold one release digest for every image from which the operation will create a container, taken as the first table states, and is fixed when the release is created: no later phase resolves a tag. An image that several services use is in the set once, is built once and is pulled once per server. Where digests come from records on servers, `starshift` reads them without a lock before the set is fixed, determines the set again once it holds the locks, and ends with exit class 4 before any change when the two differ, stating that the servers changed in the meantime. When the set is fixed, `starshift` shall check that each image offers the declared platform (IMG-018) of every targeted server that needs it; a missing platform ends the command with exit class 4 before any lock is taken, and the message names the image, the server, the platform and `build.platforms`.

| Image | Digest in the set |
|---|---|
| Versioned image built in this run | The release digest of its push (IMG-026) |
| Versioned image of an existing version | IMG-028 |
| External image | IMG-005 |
| Stateful service that exists on its server and is not updated | The digest of its record ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-004, DAT-009). Its tag is resolved only to report a pending update: a registry that cannot be reached or a tag that no longer exists gives a warning for the service and never fails a deployment |
| Stateful service that the operation creates or updates | The digest of the target, as [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md) (DAT-003) states |
| Every image of a `rollback` | The digests of the release record |

| Image | Its platforms are read from |
|---|---|
| A built image | The build |
| An image resolved in a registry | Its index, without the entries that are attestations, or its configuration when it is a single manifest |
| A digest taken from a record on a server | The platform in that record; no registry is contacted |

## 7. Registry authentication

### IMG-030 Authentication on the operator machine
**Tier:** Core
On the operator machine, the declared credentials of a registry shall be used for every action on that registry that `starshift` starts there: reading during the build, looking up a tag, pushing, and verifying a signature. `starshift` has no login and no logout command.

| Subject | Rule |
|---|---|
| Resolution | From their secret sources only for an operation that needs them, at most once per invocation, at the time that [12-secrets.md](12-secrets.md) (SCT-013) states |
| Hand-over | To Docker and to cosign, for the invocation only and for the address of that registry only, as [12-secrets.md](12-secrets.md) (SCT-022) defines. The Docker configuration of the invoking user is not changed, and no credential is left on disk when the command ends, whatever the outcome |
| Disclosure | Never in a command-line argument, in output, in the operation log or in a release record |
| Token service | Docker and cosign send the credentials to the registry and to the token service that it names in its challenge ([16-security.md](16-security.md), SEC-020). Credentials declared for one registry are never handed over for another |
| Other registries | Credentials that the Docker configuration of the operator machine holds for other registries, for example for base images, stay usable by the build |
| No declared credentials | Docker uses whatever the Docker configuration of the operator machine provides for the registry |

### IMG-031 Credentials are sent with each request of a server
**Tier:** Core
When a server resolves a reference in a registry with declared credentials, or pulls from it, `starshift` shall send the credentials with that request through the Docker Engine API, the `pull` credentials when they are declared (IMG-003). Nothing of them is stored on the server or put into a command line there ([12-secrets.md](12-secrets.md), SCT-022). Credentials for a registry are resolved only when at least one server has to contact it.

## 8. Delivery without a registry

### IMG-032 Delivery through the local registry
**Tier:** Core
Every versioned image whose repository has no registry address (IMG-001) shall be delivered through the local registry; no setting enables this. In the publish phase of a deployment that builds, `starshift` pushes the image to the local registry on the operator machine (IMG-033); in the preflight phase each targeted server that lacks the image pulls it by digest through its SSH connection (IMG-034) and downloads only the layers it does not hold. On a server the image has the reference `127.0.0.1:<port>/<image>@sha256:<release digest>`, a name that stays valid after the delivery has ended. External images are not delivered this way, and `registry.transfer` configures no registry of the project.

| Key | Type | Default | Allowed values | Effect |
|---|---|---|---|---|
| `registry.transfer.port` | integer | `15050` | 1024 to 65535 | The port of the local registry on `127.0.0.1` of the operator machine, and of the forwarding on `127.0.0.1` of each server |
| `registry.transfer.image` | string | A reference pinned by digest, fixed in each release of `starshift` | An image reference with a digest; one without is invalid (exit class 3) | The image of the local registry: the official `registry` image of the Distribution project, major version 3, listed with the managed components in [16-security.md](16-security.md) (SEC-019) |

### IMG-033 The local registry on the operator machine
**Tier:** Core
`starshift` shall run the local registry as one container in the Docker Engine of the operator machine, as the table states, and shall address it as `127.0.0.1:<port>` on the operator machine and on servers, never as `localhost`. Before the first forwarding is requested, the registry shall be read-only: it serves reads and refuses every upload, every change of a tag and every deletion. The registry shall answer a request only when it carries a random credential that `starshift` creates for the one invocation and holds as a secret value; `starshift` sends the credential with its own push and with each pull request to the Docker Engine of a server, where it is stored nowhere ([12-secrets.md](12-secrets.md), SCT-022).
Why: `localhost` can resolve to an address on which the registry does not listen, a registry that servers can reach must not accept content, and another local user of the operator machine or of a server can reach the port of the registry.

| Subject | Rule |
|---|---|
| Container | Created from `registry.transfer.image` in the publish phase; name `starshift-transfer-<operation>`, label `dev.starshift.operation` |
| Listener | `127.0.0.1:<registry.transfer.port>` of the operator machine and no other address |
| Storage | Inside the container; removed with it |
| Access | Plain HTTP from the loopback interface of the operator machine and, during a pull, of the targeted servers, with the credential of the invocation. A request without it is refused, whoever sends it |
| Start | A registry that is not ready within `30s` ends the command with exit class 1; the container is removed |
| Push | The Docker Engine of the operator machine pushes each image under `<image>:<version>`, and IMG-026 applies. A failed push ends the command with exit class 1; the message states that delivery without a registry needs a Docker Engine on the operator machine that reaches a port published on `127.0.0.1` |
| Read-only mode | Set after the last push through the configuration file of the registry, which `starshift` supplies, followed by a restart of the registry. `starshift` sets no option of the registry through its environment |
| Local image store | The tag `127.0.0.1:<port>/<image>:<version>`, which the push needs there, is removed after the push. The built image keeps the name `<image>:<version>` that the build gives it there (IMG-023), so removing the tag removes no image. A tag that a killed invocation left is removed as IMG-037 states |
| Credential | The user name `starshift` and a password of 32 random bytes in the URL-safe base-64 encoding, created for the invocation. The registry checks it with its access controller `htpasswd`, whose file holds the bcrypt hash of the password at the lowest cost, because the password has 256 bits of entropy; the file is supplied before the first start, so that the registry never creates a password of its own. Where it rests is stated in [16-security.md](16-security.md) (SEC-026) |
| Checks | Before the first push: a request without the credential is refused and one with it is answered. After the switch to read-only mode and before the first forwarding: an upload with the credential is refused. A check that fails removes the container and ends the command with exit class 1 |

### IMG-034 Reaching the local registry from a server
**Tier:** Core
In the preflight phase, for every targeted server that does not hold the image under its reference, `starshift` shall request one remote forwarding on its SSH connection to that server, from `127.0.0.1:<registry.transfer.port>` on the server to the local registry; after the verification below, the server pulls `127.0.0.1:<port>/<image>@sha256:<release digest>` through the Docker Engine API. The forwarding names `127.0.0.1` explicitly and is the only forwarding `starshift` ever creates ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-016); image content travels inside the SSH connection, also through jump servers. The local registry shall serve no image data through a forwarding before `starshift` has verified on the server that the listener of that forwarding is bound to `127.0.0.1` only. Where the listener is bound to any other address, `starshift` shall cancel the forwarding at once, and the deployment is refused with exit class 4 before any service on any server is touched (IMG-036). While a verified forwarding exists, every local user of the server can read the images of the local registry through the port ([16-security.md](16-security.md), SEC-021); the pull is by digest, so content that another process offers on the port is not accepted. A project whose images must stay confidential from other users of its servers should use a registry.

### IMG-035 Stable tag of a delivered image
**Tier:** Core
After a server has pulled an image from the local registry, `starshift` shall give the image the tag `starshift.invalid/<project>-<environment>/<image>:<version>` on that server ([00-overview.md](00-overview.md), section 4.1). The tag is set once and never moved: where it already names another image of the same version (IMG-039), the image pulled later receives the tag `starshift.invalid/<project>-<environment>/<image>:sha256-<hex>` instead, where `<hex>` is the 64 hexadecimal characters of its release digest. Every delivered image on a server thus carries exactly one such tag. `starshift` never pushes such a tag and never creates a container from it. An image that a server holds from the local registry without such a tag, because an earlier invocation ended after the pull, receives it from the next deployment that delivers the image. Where both tags already name other images, which only another party can cause, no tag is moved: the preflight phase fails on that server with exit class 4, and no service on any server is touched.
Why: the tag does not change with the port, cannot be pulled from a public registry by accident, and keeps an image that no container uses through `docker image prune` without `--all`.

### IMG-036 Servers that cannot pull from the local registry
**Tier:** Core
Before the pull on each server, `starshift` shall detect the conditions of the table. Each ends the preflight phase with exit class 4 before any service on any server is touched; the conditions found on all targeted servers are collected and reported together, one message per server and condition, and each message states the two ways forward: change the named setting, or configure a registry. `starshift` shall read the registry settings that the Docker Engine of the server reports and shall change neither the settings of the Docker daemon or of the SSH server nor firewall rules. `doctor` reports the same conditions for the servers it checks ([14-operations.md](14-operations.md), OPR-025).

| Condition | The message names |
|---|---|
| The SSH server refuses the remote forwarding, for example through `AllowTcpForwarding`, `DisableForwarding`, `PermitListen` or a restriction on the key | The server, the refusal and the settings that cause it; for a restricted key, the options `port-forwarding` and `permitlisten="127.0.0.1:<port>"` |
| The port `registry.transfer.port` is in use on the server, by another program or by another deployment | The server, the port and the key `registry.transfer.port` |
| The forwarding is not bound to `127.0.0.1` only (IMG-034) | The server and the setting `GatewayPorts` of the SSH server |
| The registry settings of the Docker Engine of the server do not cover `127.0.0.1`, so that it does not accept a registry without TLS there | The server, and the entry `127.0.0.0/8` to add to `insecure-registries` |

### IMG-037 Clean-up after a delivery
**Tier:** Core
`starshift` shall cancel every forwarding and shall remove the container of the local registry with its storage as soon as every targeted server holds the images, and in every case before the command ends: on success, on failure and on interruption by SIGINT or SIGTERM. On servers nothing remains of the delivery except the images: no process, no file and no listening socket. A local registry that a killed invocation left behind shall be removed by the next invocation on that operator machine that uses the local registry, provided that the invocation that created it no longer runs; a forwarding ends with its SSH connection, so a server needs no clean-up. The private directory of the killed invocation names its local registry and shows that the invocation has ended ([16-security.md](16-security.md), SEC-026), so an invocation that uses no local registry leaves that directory in place, and the invocation that removes the registry says so in a notice. A local registry that another user of the operator machine left is not removed, because the directory of that user cannot be read; while it holds the port, IMG-046 reports the port as in use. An invocation that ends at once, after a second signal or at the limit of its orderly stop ([15-cli-and-output.md](15-cli-and-output.md), CLI-032, CLI-033), does not wait for the removal: its private directory keeps the marker of its local registry and nothing else, and the registry is removed as one that a killed invocation left. The tag `127.0.0.1:<port>/<image>:<version>` that the push of such an invocation left in the local image store (IMG-033) is removed together with its registry where it is known to be that of the push: the directory records it with the image before the tag is set, the tag still names that image, and no local registry holds the port, so no running push uses the name. A tag that names another image is left; a tag that is the last name of its image stays, because no image is removed from the local image store (IMG-023), and a notice names it.

### IMG-038 Loss of the connection during a pull
**Tier:** Core
All pulls from the local registry shall happen in the preflight phase, and the connection to a server must last for the whole pull. When it is lost, the pull on that server ends, layers that were downloaded completely stay on the server, no service on any server has been changed, and the command ends with exit class 4; [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-032) states this boundary and [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md) (STA-012) what happens to the lock. Running the deployment again transfers only what is still missing. After the preflight phase nothing depends on the local registry, with the exception stated in IMG-042.

### IMG-039 Limits of deployment without a registry
**Tier:** Core
For versioned images without a registry, `starshift` shall enforce the limits of the table with the stated result.

| Limit | Behaviour |
|---|---|
| Building and deploying happen in one command on one operator machine with Docker | `build` runs the build and check phases, publishes nothing, says so in its output and ends with exit class 0. Its result is not deployed later: `deploy` builds again |
| Every deployment builds; IMG-027 does not apply | Two deployments of the same commit can produce two release digests, both under the same version. For a project whose services are all stateful, [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md) (DAT-005) states when a deployment builds |
| The Docker Engine of the operator machine must accept a registry without TLS on `127.0.0.1` and reach a port published there | The first is a prerequisite (IMG-046); a push that fails is reported as IMG-033 states |
| The image of the local registry must be on the operator machine or be pulled once from its public registry | Prerequisite (IMG-046) |
| An existing version can be deployed again only while its images are on the servers | `deploy --version <version>` takes the digests from the newest `succeeded` release record with that version on the targeted servers and starts no local registry. A version without such a record, or with different digests on different targeted servers, ends the command with exit class 4 before any service is touched |
| Rollback needs the image on the server | A rollback to a release whose image is absent from a targeted server ends in the preflight phase with exit class 4, before any change; the message states that the image must be built and deployed again |
| A server obtains the image only while a deployment runs | A server that lost its images, and a server added to the inventory, receive them with the next `deploy` |
| All servers download through the uplink of the operator machine, which stays connected for the whole pull | Not enforced; the time of a delivery grows with the number of servers |
| Signature verification is not available | `registry.verify` without any versioned image that has a registry is invalid (exit class 3) |

## 9. Signature verification

### IMG-040 Signature policy
**Tier:** Release 1
A project may declare a signature policy under `registry.verify`; without the key no signature is verified. A policy shall contain either `key`, or exactly one of the two identity keys together with exactly one of the two issuer keys; any other combination is invalid (exit class 3). The policy applies to every versioned image that has a registry and that the run did not build itself: the images of `deploy --version`, of a `rollback` and of `service update`. An image that the run built, checked and published itself is identified by its release digest (IMG-026) and is not verified against a signature; external images are not covered. `starshift` does not sign: a signature can be made only when the image is in its registry, by the user after `build` or by a `pre-deploy` entry ([13-hooks.md](13-hooks.md), HKS-024).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `registry.verify.key` | string | None | A relative path, from the folder of the configuration file, to a public key file |
| `registry.verify.certificate_identity` | string | None | The expected identity of the signing certificate |
| `registry.verify.certificate_identity_regexp` | string | None | A regular expression for the identity |
| `registry.verify.certificate_oidc_issuer` | string | None | The expected issuer |
| `registry.verify.certificate_oidc_issuer_regexp` | string | None | A regular expression for the issuer |
| `registry.verify.trusted_root` | string | None | A relative path to a trusted root file |
| `registry.verify.timeout` | duration | `60s` | `1s` to `10m`, per image |

### IMG-041 Verification with cosign
**Tier:** Release 1
When a policy is declared, `starshift` shall verify every image of the image set (IMG-029) that the policy covers (IMG-040) by running `cosign verify`, with cosign 3.0.0 or later found through `PATH`, the policy values as separate arguments, the reference `repository@sha256:<release digest>` and the credentials of IMG-030. This holds for every `deploy --version`, every rollback and every `service update`. Verification runs on the operator machine after the image set is fixed and before the lock phase, and the set is compared again under the locks (IMG-029). An image is verified only when cosign exits with status 0 within the timeout; every other result ends the command with exit class 4 before any lock is taken and before any server is changed.

| Result | Exit class |
|---|---|
| `cosign` is not installed or is older than 3.0.0 | 4 |
| The key file or the trusted root file does not exist | 4 |
| cosign exits with another status than 0, also when the registry or the trust material cannot be reached | 4 |
| cosign does not finish within `registry.verify.timeout`; the process is stopped | 4 |

No option skips verification: a project stops verifying only by removing `registry.verify`, so a rollback with a policy needs the registry to be reachable and the image to be signed. `starshift` installs nothing on servers for verification, and the policy does not restrict what a server can run by other means.

## 10. Images on servers

### IMG-042 Every targeted server holds every image before the rollout
**Tier:** Core
In the preflight phase `starshift` shall make sure that every targeted server holds every image of the image set from which the operation will create a container on that server; no service on any server is touched before this holds for all targeted servers. Servers are processed concurrently within the limits of [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-039), a failure on one does not cancel the work on the others, and pull progress is reported per server. When an image cannot be made available on at least one targeted server, the command ends with exit class 4 with one message per failing server that names the image and the cause; layers already downloaded stay, and a repeated run continues from them.

| Step, per image and server | Rule |
|---|---|
| 1. Look up | `repository@sha256:<release digest>` in the Docker Engine of the server. An image that is present is not pulled again, and its registry is not contacted: a rollback succeeds while the registry is unavailable when every targeted server holds the images |
| 2. Pull, when absent | Exactly that reference: from its registry with the credentials of IMG-031, after the check of IMG-004, or from the local registry (IMG-034) |
| 3. Confirm | The reference resolves, and the operating system and architecture of the image selected on the server equal the declared platform of the server |
| Later, when a container is created and the image is missing | It is pulled once more by the same reference. Where that pull fails, as for an image of a local registry that has been removed, the service fails ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-030) |

### IMG-043 Images that are kept
**Tier:** Core
`starshift` shall never remove from a server an image of the table. Kept images shall still be on the server after another party runs `docker image prune` without `--all` there; for this purpose `starshift` may give a kept image one tag of its own on the server, which for a delivered image is the tag that IMG-035 gives it, also when two images share a version, and which is removed together with the image. When a kept image has been removed by other means, the next operation that needs it obtains it again in its preflight phase (IMG-042) or fails there before any change.

| Kept |
|---|
| An image that a release record kept on the server names, for any project and environment: the current release, the previous `succeeded` releases kept for rollback (5 by default, [04-deployment-and-releases.md](04-deployment-and-releases.md), REL-008), and the release of an interrupted run |
| An image that the record of a stateful service on the server names ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-004), whether or not a release record names it |
| An image from which any container on the server was created, running or stopped, of this or another project, whether or not `starshift` created it |
| The ingress image in use |

### IMG-044 Removal of images that are no longer needed
**Tier:** Core
When retention ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-008), `prune` or `remove` ([14-operations.md](14-operations.md), OPR-036, OPR-030) deletes a release record on a server, `starshift` shall remove from that server each image that the deleted record names and that IMG-043 does not keep. [16-security.md](16-security.md) (SEC-023) states the ownership rule for images.

| Subject | Rule |
|---|---|
| Manner | By the reference `repository@sha256:<release digest>` and the tag of IMG-043, one image at a time, without force |
| The Docker Engine refuses, for example because a container uses the image | Skipped without error |
| Any other failure | A warning; the exit class of the deployment is unchanged |
| Server without the containerd image store | No image is removed there ([00-overview.md](00-overview.md), section 6.5) |
| Never | A prune operation of Docker, on a server or on the operator machine ([14-operations.md](14-operations.md), OPR-039); the removal of an image that no release record of the project and environment names, whatever its name or labels; the deletion of a tag or a manifest in a registry |

An image that no release record names any more is not removed by a later run: this holds for an image whose removal was skipped or failed, for an image pulled by a run that ended before it wrote a release record, and for a former image of a stateful service. Such an image stays until it is removed with Docker.

### IMG-045 Image inventory of a server
**Tier:** Release 1
The images that IMG-043 keeps and those that IMG-044 may remove shall be visible per server: `status --images` lists each image that the release records of a project and environment name, with its reference, the releases that use it, its size and its state ([14-operations.md](14-operations.md), OPR-015), and the plan of `prune` lists what it would remove (OPR-038). The states of an image on a server are `active`, `retained`, `prunable` and `missing`, as OPR-015 defines them; no other name is used for them.

## 11. Prerequisites on the operator machine

### IMG-046 Prerequisites for images
**Tier:** Core
The programs that an operation needs on the operator machine are listed in [17-distribution-and-compatibility.md](17-distribution-and-compatibility.md) (DST-017). `starshift` shall require in addition the versions and conditions of the table, and only for the operation that needs them.

| Operation | Needs |
|---|---|
| `build`, and `deploy` when it builds | Buildx 0.31.0 or later, and a usable builder (IMG-016). Git also for the check for uncommitted changes of a working-tree build in a Git work tree (IMG-012) |
| The same, for more than one platform or with an attestation | The containerd image store (IMG-019) |
| The same, with a registry | A Docker Engine that does not list the registry as insecure (IMG-004) |
| `deploy` when it builds, without a registry | A Docker Engine on the operator machine that can run the local registry, that holds the image `registry.transfer.image` or can pull it, and whose registry settings cover `127.0.0.1`; the port `registry.transfer.port` is free on `127.0.0.1` |
| `deploy --version`, `rollback` and `service update` with a signature policy | cosign 3.0.0 or later |
| `build.ssh` | A running SSH agent named by `SSH_AUTH_SOCK` |

### IMG-047 Reporting a missing prerequisite
**Tier:** Core
The conditions of IMG-046 shall be checked together with the programs and reported as [17-distribution-and-compatibility.md](17-distribution-and-compatibility.md) (DST-018) states for a missing program: with exit class 4 and nothing changed. All missing prerequisites of the operation shall be reported in one run, and each condition of the table has its own message, which names the operation that needs it and, where there is one, the configuration key that causes the need.

| Condition |
|---|
| The Docker Engine of the operator machine cannot be reached |
| The named builder does not exist or cannot be used |
| The project is not in a Git work tree, and a commit is needed |
| The containerd image store is needed (IMG-019) and not in use |
| The image of the local registry is absent and cannot be pulled |
| The registry settings of the Docker Engine of the operator machine do not cover `127.0.0.1`; the message names the entry `127.0.0.0/8` |
| The port `registry.transfer.port` is in use on `127.0.0.1` of the operator machine; the message names the port and the key |
| No SSH agent is available for `build.ssh` |
