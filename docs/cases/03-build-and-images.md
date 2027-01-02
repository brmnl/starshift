# Cases for 03. Build and images

Test cases for the requirements of [03-build-and-images.md](../spec/03-build-and-images.md).

| Case | Requirement | Case in one sentence |
|---|---|---|
| IMG-001-1 | IMG-001 | `image: acme/myapp` with `registry.server: registry.example.com`: the repository of the project image is `registry.example.com/acme/myapp`. |
| IMG-001-2 | IMG-001 | `project: myapp` without `image` and without `registry`: the repository is `myapp`, it has no registry, and the image is delivered through the local registry. |
| IMG-001-3 | IMG-001 | `image: registry.example.com/acme/myapp:latest`: `config validate` reports that `image` must not carry a tag and ends with exit class 3. |
| IMG-002-1 | IMG-002 | `registry.password: hunter2`: `config validate` reports that the password must be a secret reference, does not print the value and ends with exit class 3. |
| IMG-002-2 | IMG-002 | `registry.password: { secret: registry_password }` without a secret of that name: `config validate` names the undeclared secret and ends with exit class 3. |
| IMG-002-3 | IMG-002 | `registry.server: https://registry.example.com`: `config validate` reports that the address must not carry a scheme and ends with exit class 3. |
| IMG-003-1 | IMG-003 | A main registry with the `pull` user `server-pull`, `registry.additional` for `ghcr.io` with the user `acme-bot`, and a service with `image: ghcr.io/acme/worker:2.1`: the requests of a server for that image carry `acme-bot` and the value of its secret, and those for the project image carry `server-pull` and the value of the pull secret. |
| IMG-003-2 | IMG-003 | `registry.pull` is set: after a deployment the value of the main password has been sent to no server. |
| IMG-003-3 | IMG-003 | A service with `image: redis:7.4` and no entry for `docker.io`: the pull on a server carries no credentials. |
| IMG-003-4 | IMG-003 | `image: registry.example.com/acme/myapp` without `registry.server`, `registry.username` and `registry.password` set, and a key `Registry.Example.com` under `registry.additional`: `config validate` names the address as declared twice and ends with exit class 3. |
| IMG-003-5 | IMG-003 | `registry.additional` with the keys `docker.io` and `index.docker.io`: `config validate` names the address as declared twice and ends with exit class 3. |
| IMG-004-1 | IMG-004 | `registry.server: registry.example.com` with credentials and a targeted server whose daemon settings contain `"insecure-registries": ["registry.example.com"]`: `deploy` reports `docker.insecure_registry` with the server and the registry, sends no request for that registry to that server, changes no service and no daemon setting, and ends with exit class 4. |
| IMG-004-2 | IMG-004 | The same server: `server check` reports `docker.insecure_registry` with the severity `blocking` and ends with exit class 7. |
| IMG-004-3 | IMG-004 | A server whose daemon lists only `10.0.0.5:5000` as insecure, and no registry of the configuration at that address: `deploy` reports no `docker.insecure_registry`. |
| IMG-004-4 | IMG-004 | A registry whose certificate comes from a private authority that is installed on the operator machine and on no server: `deploy --version V` ends with exit class 4 before any lock is taken, with the untrusted certificate as the cause that the Engine of the server gives, and touches no service. |
| IMG-004-5 | IMG-004 | The Docker Engine of the operator machine lists `registry.example.com`, the registry of the project image, as insecure: `build` reports `docker.insecure_registry`, runs no hook, pushes nothing and ends with exit class 4. |
| IMG-005-1 | IMG-005 | A service with `image: redis:7.4`: the release holds `docker.io/library/redis@sha256:<digest>` for the service, and the server creates the container from that reference. |
| IMG-005-2 | IMG-005 | A service with `image: redis`: `config validate` reports that the reference needs a tag or a digest and ends with exit class 3. |
| IMG-005-3 | IMG-005 | A release created while `redis:7.4` resolved to digest A, and a tag that later moves to digest B: a rollback to the release uses digest A. |
| IMG-006-1 | IMG-006 | Project image `registry.example.com/acme/myapp`, a service `pdf` with `build.context: services/pdf` and a service `search` with `build: false`: `build` for version `V` builds and publishes `registry.example.com/acme/myapp:V` and `registry.example.com/acme/myapp-pdf:V` and does not build the image of `search`. |
| IMG-006-2 | IMG-006 | Two services that name the same repository with different `build.target` values: `config validate` names both services and ends with exit class 3. |
| IMG-006-3 | IMG-006 | A service with `build: false` and no tag `V` in its repository: `deploy` for version `V` reports the missing version before any lock is taken, changes no server and ends with exit class 4. |
| IMG-007-1 | IMG-007 | A build for `linux/amd64` with a provenance attestation into the containerd image store: the release digest is the digest of the image index, and `repository@sha256:<release digest>` resolves to that index in the registry. |
| IMG-007-2 | IMG-007 | A release deployed to one `linux/amd64` server and one `linux/arm64` server: both release records show the same release digest and the platform of their server. |
| IMG-008-1 | IMG-008 | After a deployment, the image of every container of the project is a reference with `@sha256:`, and no container was created from a tag. |
| IMG-008-2 | IMG-008 | A published version `V` with release digest A whose tag another party moves to digest B or deletes: a recorded release that is deployed again or rolled back to runs digest A. |
| IMG-008-3 | IMG-008 | After any sequence of commands, the only tags that `starshift` wrote in the repository of a versioned image are version tags. |
| IMG-008-4 | IMG-008 | `cache_to: [type=registry,ref=registry.example.com/acme/myapp-cache]` and two builds of different commits: the cache reference was written twice, and `registry.example.com/acme/myapp` holds exactly the two version tags. |
| IMG-009-1 | IMG-009 | An image built by another pipeline without any `dev.starshift.` label and published as version `V`: `deploy --version V` deploys it. |
| IMG-009-2 | IMG-009 | An image on a server with a label that names the project and no release record that names it: no clean-up of `starshift` removes it. |
| IMG-010-1 | IMG-010 | A clean Git work tree at commit `C` and no `STARSHIFT_VERSION`: `build` uses the version `C` in full. |
| IMG-010-2 | IMG-010 | `STARSHIFT_VERSION=1.8.0` and `build --version 1.8.1`: the version is `1.8.1`. |
| IMG-010-3 | IMG-010 | `STARSHIFT_VERSION=1.8.0` at commit `C`: the version is `1.8.0`, and the image carries the label `org.opencontainers.image.revision=C`. |
| IMG-010-4 | IMG-010 | A project folder outside a Git work tree and no version: `build` builds nothing and ends with exit class 4. |
| IMG-010-5 | IMG-010 | `build --version "release candidate"`: the command ends with exit class 2. |
| IMG-011-1 | IMG-011 | Commit `C` and a tracked file that is modified but not committed: the image holds the file as committed in `C`, the version is `C` without a suffix, and a notice names the modified path. |
| IMG-011-2 | IMG-011 | An untracked file `local.env` in the build context: the image does not contain `local.env`. |
| IMG-011-3 | IMG-011 | After a successful or a failed build: the snapshot directory no longer exists, and `git status` reports the same state as before. |
| IMG-011-4 | IMG-011 | A commit with a submodule under the build context: `build` builds nothing and ends with exit class 4. |
| IMG-011-5 | IMG-011 | A `pre-build` entry that runs the tests in `$STARSHIFT_SOURCE_DIR`, and a tracked file that is modified but not committed: the tests see the file as committed. |
| IMG-011-6 | IMG-011 | A commit whose `.gitattributes` gives `*.bin` the attribute `filter=lfs`, with `assets/logo.bin` in the build context and `tools/big.bin` outside it: the build proceeds, and a warning names `assets/logo.bin` and not `tools/big.bin`; a change of `.gitattributes` that is not committed changes nothing. |
| IMG-012-1 | IMG-012 | `build.source: working_tree` and a modified tracked file: `build` builds nothing, lists the path and ends with exit class 4. |
| IMG-012-2 | IMG-012 | The same state with `--allow-dirty` at commit `C`, started at 10:15:00 UTC on 29 December 2026: the image contains the modification, and the version is `C-dirty-20261229T101500Z`. |
| IMG-012-3 | IMG-012 | `build.source: commit` and `--working-tree` on a clean work tree at commit `C`: the image is built from the directory on disk, and the version is `C`. |
| IMG-013-1 | IMG-013 | `build.dockerfile: docker/Dockerfile` and `build.target: runtime`: the image is the result of the stage `runtime` of that file. |
| IMG-013-2 | IMG-013 | `build.source: commit` and a Dockerfile that exists on disk and is not committed: `build` reports that the Dockerfile is not part of the commit, starts no build and ends with exit class 4. |
| IMG-013-3 | IMG-013 | `build.args: { API_TOKEN: abc }`: `config validate` reports a warning that names `API_TOKEN` and ends with exit class 0. |
| IMG-013-4 | IMG-013 | `build.context: /srv/app`: `config validate` ends with exit class 3. |
| IMG-014-1 | IMG-014 | `build.secrets: [npm_token]` and a Dockerfile step that mounts the secret and writes it nowhere: the step reads the value, and neither the image history nor any layer contains it. |
| IMG-014-2 | IMG-014 | A Dockerfile step that copies the mounted secret to the file `/app/.npmrc` of the image: the build succeeds, the image contains the value in that file, and the build received the value in no build argument. |
| IMG-014-3 | IMG-014 | During a build with a build secret, the process list of the operator machine shows no argument that contains the value. |
| IMG-014-4 | IMG-014 | A build secret with the source `command: pass show ci/npm-token`: `config validate` does not execute the command. |
| IMG-014-5 | IMG-014 | A build secret whose value contains a NUL byte: `build` reports `secret.not_deliverable`, runs no hook, builds nothing and ends with exit class 4. |
| IMG-015-1 | IMG-015 | `build.ssh: [default]`, a running agent with a key that can read a private Git repository, and a build step that clones it with `--mount=type=ssh`: the step succeeds. |
| IMG-015-2 | IMG-015 | The same Dockerfile without `build.ssh`: the step fails, and `build` ends with exit class 1. |
| IMG-015-3 | IMG-015 | `build.ssh: [default]` and no `SSH_AUTH_SOCK`: no build starts, and `build` ends with exit class 4. |
| IMG-016-1 | IMG-016 | No `build.builder`: the build runs on the builder that `docker buildx` selects by default, and the list of builders is the same before and after. |
| IMG-016-2 | IMG-016 | `build.builder: arm-farm` and no builder of that name: `build` names the missing builder, creates none and ends with exit class 4. |
| IMG-016-3 | IMG-016 | `build.builder` names a builder that builds on another machine, and the project has no registry: `deploy` loads the image into the local image store, pushes it to the local registry and delivers it to the servers. |
| IMG-017-1 | IMG-017 | No `build.platforms` and an environment whose servers are all `linux/arm64`: `build` on an `amd64` operator machine starts the build for `linux/arm64` only. |
| IMG-017-2 | IMG-017 | `build.platforms: [linux/amd64, linux/arm64]` with the containerd image store: the published index lists image manifests for exactly these two platforms. |
| IMG-017-3 | IMG-017 | `build.platforms: [linux/riscv64]`: `config validate` ends with exit class 3. |
| IMG-018-1 | IMG-018 | `build.platforms: [linux/arm64]` and two servers without `platform`: both servers have the platform `linux/arm64`. |
| IMG-018-2 | IMG-018 | A server declared `linux/amd64` whose Docker Engine reports `linux/arm64`: `deploy` names both platforms, pulls nothing, changes nothing and ends with exit class 4. |
| IMG-018-3 | IMG-018 | The same wrong declaration and a server that cannot be reached: `config validate` ends with exit class 0 and opens no connection. |
| IMG-018-4 | IMG-018 | `build.platforms` with two entries and a server without `platform`: `config validate` names the server and ends with exit class 3. |
| IMG-019-1 | IMG-019 | `build.platforms: [linux/amd64, linux/arm64]` on an operator machine without the containerd image store: `build` runs no hook, builds nothing, names `build.platforms` and the containerd image store, and ends with exit class 4. |
| IMG-019-2 | IMG-019 | `build.sbom: true` on an operator machine without the containerd image store: `build` names `build.sbom` and ends with exit class 4 before any hook runs. |
| IMG-019-3 | IMG-019 | One platform `linux/arm64`, no attestation enabled, on an `amd64` operator machine without the containerd image store: the image is built and published, and it carries no attestation. |
| IMG-020-1 | IMG-020 | No cache keys: the build carries no cache import or export setting, and nothing but the image is written to a registry. |
| IMG-020-2 | IMG-020 | `cache_from` and `cache_to` of type `registry` for the same reference, and an empty builder: a second `build` reports unchanged steps as cached. |
| IMG-020-3 | IMG-020 | `cache_to: [type=registry,ref=registry.example.com/acme/myapp]`, the repository of the project image: `config validate` ends with exit class 3. |
| IMG-020-4 | IMG-020 | `image: docker.io/acme/myapp` and `cache_to: [type=registry,ref=index.docker.io/acme/myapp:buildcache]`: `config validate` reports that the cache destination is the repository of the project image and ends with exit class 3. |
| IMG-020-5 | IMG-020 | A warm cache and `build --no-cache`: every Dockerfile step is executed. |
| IMG-021-1 | IMG-021 | `build.sbom: true`, the containerd image store and a builder that supports attestations: the published index contains an attestation manifest with an SBOM for each platform. |
| IMG-021-2 | IMG-021 | `build.provenance: false`, `build.sbom: false` and one platform: the published image carries no attestation manifest. |
| IMG-021-3 | IMG-021 | `build.provenance` not set, a named builder of the driver `docker-container` and the containerd image store: the published image carries no provenance attestation; with `build.provenance: min` it carries one. |
| IMG-022-1 | IMG-022 | A valid project with a registry and a clean work tree at commit `C`: `build` creates the tag `C` in the repository, shows `repository@sha256:<digest>`, contacts no server and ends with exit class 0. |
| IMG-022-2 | IMG-022 | A Dockerfile with a failing step: `build` writes no tag and ends with exit class 1. |
| IMG-022-3 | IMG-022 | `deploy --version V --no-cache`: the command ends with exit class 2. |
| IMG-023-1 | IMG-023 | After the build phase and before the check phase has ended: the image is in the local image store of the operator machine, and the repository of the image holds neither a version tag nor a manifest of the build. |
| IMG-023-2 | IMG-023 | `build.args: { NOTE: "a; touch /tmp/x" }`: the build receives the value unchanged, and no file `/tmp/x` is created on the operator machine. |
| IMG-023-3 | IMG-023 | `cache_to: [type=registry,ref=registry.example.com/acme/myapp-cache]`, after the build phase and before the check phase has ended: the cache reference has been written, and `registry.example.com/acme/myapp` holds neither a version tag nor a manifest of the build. |
| IMG-024-1 | IMG-024 | A `post-build` hook that runs a scanner and exits with status 1: the repository has no tag for the version, the output names the hook, and `build` ends with exit class 1. |
| IMG-024-2 | IMG-024 | The same hook in `deploy`: the lock phase is not reached, and every server is unchanged. |
| IMG-024-3 | IMG-024 | A `post-build` hook that prints the reference it was given: it is the image ID that the output of `build` shows, and with the containerd image store it equals the release digest. |
| IMG-024-4 | IMG-024 | The cache destination of IMG-023-3 and a `post-build` hook that exits with status 1: the cache reference stays as the build wrote it, `registry.example.com/acme/myapp` has no tag for the version, and `build` ends with exit class 1. |
| IMG-025-1 | IMG-025 | A built image and no tag `V` in the registry: after the publish phase, tag `V` resolves to the release digest of the image. |
| IMG-025-2 | IMG-025 | A tag `V` that another build wrote with digest B during the check phase: nothing is pushed, tag `V` still resolves to B, and the command ends with exit class 4. |
| IMG-025-3 | IMG-025 | Two invocations that publish version `V` at the same moment with different images, on a registry without immutable tags: tag `V` names exactly one of the images, neither invocation moved a tag that it found, and an invocation whose check after the push found the other image ended with exit class 1 and named the tag. |
| IMG-025-4 | IMG-025 | The same two invocations on a registry that makes tags immutable: exactly one publishes, and the other ends with a non-zero exit class and names the tag and both images. |
| IMG-025-5 | IMG-025 | A tag `V` that already names the image that was built and checked: nothing is pushed, and `build` reports the release digest of the tag and ends with exit class 0. |
| IMG-025-6 | IMG-025 | The first publication into a repository that does not exist yet in the registry: the tag counts as absent, and the image is pushed. |
| IMG-026-1 | IMG-026 | A build for two platforms with attestations into the containerd image store: after the publish phase, the digest of the tagged index equals the image ID that the hooks checked. |
| IMG-026-2 | IMG-026 | An operator machine without the containerd image store: after the push, the image configuration that the manifest under tag `V` names has the image ID that the hooks were given, and the output shows the digest of that manifest as the release digest. |
| IMG-026-3 | IMG-026 | After the check phase, another build on the same Docker Engine gives the tag `<repository>:V` to a different local image: the registry receives the checked image under `V`, or the command ends with exit class 1; the other image is never reported as published. |
| IMG-026-4 | IMG-026 | A push that leaves a manifest of a single platform in the registry in place of the built index: the command ends with exit class 1 and names the tag. |
| IMG-027-1 | IMG-027 | Version `C` published with digest A: a second `build` at commit `C` starts no build, runs no hook, shows digest A as already published and ends with exit class 0. |
| IMG-027-2 | IMG-027 | Version `C` published with digest A: `deploy` at commit `C` without `--version` deploys digest A. |
| IMG-027-3 | IMG-027 | Version `C` published: `build --no-cache` at commit `C` builds nothing and ends with exit class 4. |
| IMG-027-4 | IMG-027 | Two versioned images of which only the first has tag `C`: only the second is built, and the hooks receive the registry reference of the first and the image ID of the second. |
| IMG-028-1 | IMG-028 | Version `1.8.0` published by `build` on a CI runner: `deploy --version 1.8.0` on a workstation with the OpenSSH client and without Docker and Git creates a release with the digest of `1.8.0` and proceeds. |
| IMG-028-2 | IMG-028 | No tag `1.9.0` in the repository: `deploy --version 1.9.0` takes no lock, changes no server and ends with exit class 4. |
| IMG-028-3 | IMG-028 | `service update db --version 1.8.0` for a stateful service that uses the project image, on an operator machine without Docker: the target takes the digest that tag `1.8.0` resolves to; without a tag `1.8.0` the command takes no lock and ends with exit class 4. |
| IMG-029-1 | IMG-029 | Version `V` built for `linux/amd64` only and a targeted server declared `linux/arm64`: `deploy --version V` takes no lock and ends with exit class 4, with a message that names the server and `linux/arm64`. |
| IMG-029-2 | IMG-029 | A release `R` that every targeted server holds, a registry that cannot be reached and no signature policy: `rollback` to `R` takes the image set and its platforms from the release records, contacts no registry and proceeds. |
| IMG-029-3 | IMG-029 | A rollback without a release identifier, and another operation that closes a new release with other images on a targeted server before the rollback takes the lock: the rollback finds another image set under the lock, changes nothing and ends with exit class 4. |
| IMG-029-4 | IMG-029 | A release with three services that use two images: the release record holds exactly two image references, each with `@sha256:`. |
| IMG-029-5 | IMG-029 | A stateful service `db` with `image: postgres:17.2` that exists with the recorded digest A, and a registry that cannot be reached: `deploy` without `--update-stateful` names digest A for `db`, warns that the tag could not be compared, leaves the container of `db` untouched and proceeds. |
| IMG-029-6 | IMG-029 | A signature policy and `deploy --version V --update-stateful db` for a stateful service that uses the project image: the image set holds the digest of version `V` for `db`, and that digest is verified before any lock is taken. |
| IMG-029-7 | IMG-029 | The services `web` and `worker` without `image` and `build`: the image is built once, pulled once per server, and both containers are created from the same digest. |
| IMG-029-8 | IMG-029 | A stateful service with an external image that offers only `linux/amd64`, on a server declared `linux/arm64`: `deploy` names the image and both platforms, creates nothing and ends with exit class 4. |
| IMG-029-9 | IMG-029 | A stateful service `db` whose container runs and whose record on the server is missing or cannot be read, and a registry that cannot be reached: `deploy` warns that the image of `db` was not checked, leaves the container of `db` untouched and proceeds. The same holds, without the warning, for an image that lacks the platform of the server. |
| IMG-030-1 | IMG-030 | Declared credentials and a Docker configuration without an entry for the registry: `build` pushes, and afterwards the Docker configuration of the user is byte for byte the same as before. |
| IMG-030-2 | IMG-030 | A registry password from a `command:` source that issues a token valid for `15m`: the command runs once, and the token serves the lookup of the tag and the push. |
| IMG-030-3 | IMG-030 | A wrong password: `build` ends with exit class 1, and the output does not contain the password. |
| IMG-030-4 | IMG-030 | A registry whose challenge names a token service at another host name: when `deploy --version V` resolves the version, the credentials reach that registry and its token service over HTTPS and no other destination. |
| IMG-030-5 | IMG-030 | A registry without declared credentials whose challenge names a token service: no credentials declared for another registry are sent to that token service. |
| IMG-031-1 | IMG-031 | A private registry and a server that has never been logged in to it: `deploy` makes the server pull the image, and afterwards no Docker client configuration on the server has an entry for the registry. |
| IMG-031-2 | IMG-031 | During a pull, the process list of the server shows no argument that contains the password. |
| IMG-031-3 | IMG-031 | Every targeted server holds all images of release `R`: `rollback` to `R` does not invoke the secret source of the pull credentials. |
| IMG-032-1 | IMG-032 | A project without `image` and `registry` and a server with no route to any registry: `deploy` on an operator machine with Docker makes the server run `127.0.0.1:15050/myapp@sha256:<release digest>` and ends with exit class 0. |
| IMG-032-2 | IMG-032 | A server that holds all layers of the image except one of `40 MiB`: the delivery of a new version makes it download only that layer and the manifests. |
| IMG-032-3 | IMG-032 | `registry.transfer.image: registry:3` without a digest: `config validate` ends with exit class 3. |
| IMG-033-1 | IMG-033 | During the publish phase of a deployment without a registry: the local registry listens on `127.0.0.1:15050` of the operator machine and on no other address. |
| IMG-033-2 | IMG-033 | After the publish phase: an upload of a blob and of a manifest to the local registry are refused, and a read of the pushed manifest by its digest succeeds. |
| IMG-033-3 | IMG-033 | An operator machine on which `localhost` resolves to `::1` first: the push and the delivery succeed, and every reference to the local registry uses `127.0.0.1`. |
| IMG-033-4 | IMG-033 | A local registry that is not ready within `30s`: the command ends with exit class 1, and the container is removed. |
| IMG-033-5 | IMG-033 | After a deployment without a registry: the local image store of the operator machine holds no tag that starts with `127.0.0.1:15050/`. |
| IMG-033-6 | IMG-033 | During the publish phase of a deployment without a registry: a read of the pushed manifest by its digest without a credential, and with a credential of an earlier invocation, is refused; the push of `starshift` and the pull of the server succeed. |
| IMG-033-7 | IMG-033 | After a deployment without a registry: the credential of the invocation is found in no file of the server, in no Docker client configuration of an account of the server and in no argument list of a process of the server or of the operator machine. |
| IMG-033-8 | IMG-033 | A local registry that answers a request without the credential, or that accepts an upload after the switch to read-only mode: the container is removed, and the command ends with exit class 1 before any server is contacted. |
| IMG-033-9 | IMG-033 | Before the first start of the local registry: the file of its access controller in the container holds one entry, for the user `starshift`, with a bcrypt hash; the log of the registry holds no password. |
| IMG-034-1 | IMG-034 | During a pull from the local registry: port `15050` on the server is bound to `127.0.0.1` only, and a connection to it from another machine is refused. |
| IMG-034-2 | IMG-034 | A server whose SSH server has `GatewayPorts yes`, and a client on another machine that requests a manifest on port `15050` of the server for the whole run: the client never receives a manifest or a layer, the forwarding is cancelled, no image is pulled on that server, no service is touched on any server, and the command ends with exit class 4. |
| IMG-034-3 | IMG-034 | A process on the server that answers on the forwarded port with other content: the pull by digest fails, and no container is created. |
| IMG-034-4 | IMG-034 | While the forwarding exists, a local user of the server reads a manifest through the port and attempts an upload: the read succeeds, and the upload is refused. |
| IMG-035-1 | IMG-035 | Project `shop`, environment `production`, version `V`, no registry: after `deploy`, the server holds the tag `starshift.invalid/shop-production/shop:V` for the image, and the container of the service was created from `127.0.0.1:15050/shop@sha256:<release digest>`. |
| IMG-035-2 | IMG-035 | `registry.transfer.port` changed from `15050` to `15060` between two deployments: both images carry tags of the same form, and a rollback to the first release creates its containers without a forwarding. |
| IMG-035-3 | IMG-035 | A second deployment of the same commit that produces another release digest: the tag of version `V` still names the first image, and the second image carries the tag `starshift.invalid/shop-production/shop:sha256-<hex>` with the 64 hexadecimal characters of its own release digest. |
| IMG-035-4 | IMG-035 | A server that holds the delivered image under its reference without a stable tag, as an invocation that ended after the pull leaves it: `deploy` requests no forwarding to that server and gives the image the tag of its version. |
| IMG-035-5 | IMG-035 | A server on which another party tagged other images with both `starshift.invalid/shop-production/shop:V` and `starshift.invalid/shop-production/shop:sha256-<hex>` of the image: neither tag is moved, the preflight phase fails on that server, no service is touched on any server, and the command ends with exit class 4. |
| IMG-036-1 | IMG-036 | A server whose daemon settings contain `"insecure-registries": ["10.0.0.5:5000"]` and whose Engine therefore reports no loopback range: `deploy` without a registry names the server and the entry `127.0.0.0/8`, leaves the daemon settings unchanged and every service running, and ends with exit class 4. |
| IMG-036-2 | IMG-036 | A server with `AllowTcpForwarding no`: the preflight reports that the server refuses remote forwarding, and the command ends with exit class 4. |
| IMG-036-3 | IMG-036 | A server on which another program listens on port `15050`: the message names the port and `registry.transfer.port`, and the command ends with exit class 4. |
| IMG-036-4 | IMG-036 | Three targeted servers of which two have such a condition: both are reported in one run. |
| IMG-036-5 | IMG-036 | A server whose key line carries `restrict` without `port-forwarding`: the message names the options `port-forwarding` and `permitlisten="127.0.0.1:15050"`, and the command ends with exit class 4. |
| IMG-037-1 | IMG-037 | After a successful deployment without a registry: `docker ps -a` on the operator machine shows no container named `starshift-transfer-*`, and port `15050` listens on no server. |
| IMG-037-2 | IMG-037 | A deployment without a registry that fails in the rollout phase: when the command has ended, the local registry and all forwardings are gone. |
| IMG-037-3 | IMG-037 | A deployment interrupted with SIGINT during a pull from the local registry: the local registry is removed, and the command ends with exit class 130. |
| IMG-037-4 | IMG-037 | A local registry left by an invocation that was killed with SIGKILL: the next deployment without a registry removes the container and proceeds. |
| IMG-037-5 | IMG-037 | A local registry left by an invocation that was killed with SIGKILL, and `status` run before the next deployment: `status` leaves the container and the runtime directory of the killed invocation in place, and the next deployment without a registry removes both, says so in a notice and proceeds. |
| IMG-037-6 | IMG-037 | A deployment without a registry that receives a second SIGINT after its local registry was marked: it ends at once with exit class 130, its runtime directory holds the marker alone, and the next deployment without a registry removes the registry and the directory, says so in a notice and proceeds. |
| IMG-037-7 | IMG-037 | A runtime directory of a killed invocation whose marker records the tag `127.0.0.1:<port>/app:1.0` of an image that also has the name `app:1.0`, and a second recorded tag that names another image: the next deployment without a registry removes the first tag and keeps the image, the second tag and its image, and says so in a notice. |
| IMG-038-1 | IMG-038 | A pull of an image with five layers of which three are complete, and the network between the operator machine and the server is cut: the command ends with exit class 4, the server still serves the previous release, and port `15050` no longer listens on the server. |
| IMG-038-2 | IMG-038 | After that, `deploy` runs again with the same source: the three complete layers are not downloaded again. |
| IMG-039-1 | IMG-039 | A project without a registry: `build` builds the image, runs the `post-build` hooks, shows the image ID and "not published", starts no local registry and ends with exit class 0. |
| IMG-039-2 | IMG-039 | A release `R` whose image was removed from the server with `docker image prune --all`: `rollback` to `R` touches no service and ends with exit class 4. |
| IMG-039-3 | IMG-039 | A release `R` whose image is on every targeted server: `rollback` to `R` on an operator machine without Docker proceeds. |
| IMG-039-4 | IMG-039 | A version `V` whose newest `succeeded` release records name different digests on two targeted servers, and no registry: `deploy --version V` touches no service and ends with exit class 4. |
| IMG-039-5 | IMG-039 | A project without a registry whose only service is stateful and uses the project image: the first `deploy` builds the image, delivers it through the local registry and creates the service. |
| IMG-040-1 | IMG-040 | `registry.verify` with `key` and `certificate_identity`: `config validate` ends with exit class 3. |
| IMG-040-2 | IMG-040 | A policy and a service with the external image `redis:7.4`: a deployment verifies the project image and not the external image. |
| IMG-040-3 | IMG-040 | A policy and a `deploy` that builds: the image is published and deployed without a run of cosign; a later `deploy --version` of the same version proceeds only when the image has been signed, and otherwise ends with exit class 4. |
| IMG-041-1 | IMG-041 | A policy and an image signed with the expected identity: `deploy --version V` runs cosign with the digest reference and proceeds. |
| IMG-041-2 | IMG-041 | A policy and an unsigned image: `deploy --version V` takes no lock, changes no server and ends with exit class 4. |
| IMG-041-3 | IMG-041 | A policy and no `cosign` program on the operator machine: `rollback` changes nothing and ends with exit class 4. |
| IMG-041-4 | IMG-041 | A policy and a cosign process that does not return within `60s`: the process is stopped, no lock is taken, no server is changed, and the command ends with exit class 4. |
| IMG-041-5 | IMG-041 | A policy and a release `R` on the targeted servers: `rollback` to `R` reads the release records without a lock, runs cosign with the digests that the records of `R` name, and takes the lock only after every image has passed. |
| IMG-042-1 | IMG-042 | Three targeted servers of which one cannot reach the registry: two servers hold the new image, all three still serve the previous release with unchanged containers, the third is reported with the unreachable registry, and the command ends with exit class 4. |
| IMG-042-2 | IMG-042 | A release `R` whose image is absent from one targeted server and deleted from the registry: `rollback` to `R` states that the image is neither on the server nor in the registry, changes nothing and ends with exit class 4. |
| IMG-042-3 | IMG-042 | A server that already holds the image: `deploy` starts no pull on that server. |
| IMG-042-4 | IMG-042 | An image that was removed from the server after the preflight phase and that is still in its registry: the creation of the container pulls it once more and succeeds. |
| IMG-043-1 | IMG-043 | Retention of 5 and seven successful deployments with distinct images, on a server with the containerd image store: the server holds the images of the current release and of the five releases before it, and not the image of the first. |
| IMG-043-2 | IMG-043 | Two environments of one project on one server that deployed the same release digest: when the retention of one no longer needs the image, it stays because the records of the other name it. |
| IMG-043-3 | IMG-043 | Kept images that no container uses: after `docker image prune -f` is run on the server by hand, they are still present. |
| IMG-043-4 | IMG-043 | An image that a running container of another project uses and that no release of this project names: retention, `prune` and `remove` of this project keep it. |
| IMG-043-5 | IMG-043 | No registry, and three deployments of which the first two built different release digests under the same version `V`: after `docker image prune -f` is run on the server by hand, the image of the second release is still present, and a rollback to that release succeeds. |
| IMG-043-6 | IMG-043 | A delivered image with its stable tag that retention or `remove` deletes: afterwards the server holds neither its digest reference nor its stable tag. |
| IMG-044-1 | IMG-044 | An image on the server that was pulled by hand and that no release record names: after a deployment finalises, it is still present. |
| IMG-044-2 | IMG-044 | An image of an expired release that a stopped container of another project still uses: after the deployment finalises, the image is still present, and the deployment ends with exit class 0. |
| IMG-044-3 | IMG-044 | A server with dangling images and stopped containers of other projects: `prune` removes none of them. |
| IMG-044-4 | IMG-044 | Twenty builds of which ten were deployed: after `prune` and `remove`, the repository in the registry holds the same tags and manifests as before. |
| IMG-044-5 | IMG-044 | A server without the containerd image store: retention deletes the release records beyond the limit and removes no image. |
| IMG-044-6 | IMG-044 | An image pulled in the preflight phase of a run that ended before it wrote a release record: later deployments and `prune` leave it on the server. |
| IMG-045-1 | IMG-045 | A server with a current release and two kept releases: `status --images` lists three images, one `active` and two `retained`, with the releases that use them. |
| IMG-045-2 | IMG-045 | A kept release whose image was removed by hand: `status --images` lists that image as `missing`. |
| IMG-046-1 | IMG-046 | An operator machine without Docker: `config validate` ends with exit class 0 and reports no missing program. |
| IMG-046-2 | IMG-046 | An operator machine without Docker and a project without a registry: `deploy` runs no hook, contacts no server and ends with exit class 4. |
| IMG-046-3 | IMG-046 | An operator machine without Git and the default `build.source: commit`: `build --version 1.2.3` states that the source snapshot needs Git, runs no hook, builds nothing and ends with exit class 4. |
| IMG-046-4 | IMG-046 | Two deployments without a registry started at the same time on one operator machine: with different values of `registry.transfer.port` each has its own local registry and both proceed; with the same value the second names the port and the key and ends with exit class 4. |
| IMG-047-1 | IMG-047 | An operator machine with the Docker command-line client and without Buildx: the message states that Buildx is missing and that `build` needs it, nothing is built, and the command ends with exit class 4. |
| IMG-047-2 | IMG-047 | An operator machine with neither Git nor Buildx and a default configuration: `build` reports both in the same run. |
| IMG-047-3 | IMG-047 | A signature policy and cosign 2.6.0: `deploy` names the installed and the required version and the key `registry.verify` and ends with exit class 4. |
