# Installing starshift

`starshift` is one executable file per platform, released for Linux on amd64 and arm64 and for macOS on arm64 ([DST-001](spec/17-distribution-and-compatibility.md)). It needs no installation step of its own and no elevated rights when the target folder belongs to the user. On Windows, use the Linux binary in WSL2, as [wsl2.md](wsl2.md) describes.

These methods install it from a release of `github.com/brmnl/starshift`, in this order of preference ([DST-010](spec/17-distribution-and-compatibility.md)). Each installs the binary of the release unchanged. The platforms of a method are those of the operator machine, the machine that runs `starshift`; a method states nothing about servers, whose platforms the [compatibility matrix](compatibility.md) lists.

| Method | Platforms of the operator machine |
|---|---|
| 1. [Verified download of the release archive](#verified-download-of-the-release-archive), the standard way on every platform | Linux on amd64 and arm64, macOS on arm64 |
| 2. [The install script](#the-install-script) `install.sh`, which performs the same download and checks in one command | Linux on amd64 and arm64, macOS on arm64 |
| 3. [Homebrew](#homebrew-on-macos) | macOS on arm64 |
| 4. [The package `starshift-bin`](#arch-user-repository) of the Arch User Repository | Arch Linux on amd64 and arm64 |
| 5. [The `.deb` packages](#debian-and-ubuntu-packages) of each release | Debian and Ubuntu on amd64 and arm64 |
| 6. [The `.rpm` packages](#rpm-packages) of each release | Fedora and AlmaLinux on amd64 and arm64 |

The formula of Homebrew and `starshift-bin` follow each release without a pre-release identifier, once it is published. The packages are files of the release itself. The source archive of each release, [last on this page](#building-from-the-source-archive), builds the program without a network.

Whichever way, `starshift` does not update itself and never looks for a newer version ([DST-015](spec/17-distribution-and-compatibility.md)). In a CI pipeline, pin an exact version and verify it.

## Verified download of the release archive

`<version>` is the version of the release, such as `1.4.2`, `<os>` is `linux` or `darwin`, and `<arch>` is `amd64` or `arm64`. The release notes name the path of the release workflow and the tag reference that the verification needs.

1. Download the archive for the platform, `checksums.txt` and `checksums.txt.sigstore.json` from the release `v<version>` with a command-line program:

   ```
   base=https://github.com/brmnl/starshift/releases/download/v<version>
   curl -fsSLO "$base/starshift_<version>_<os>_<arch>.tar.gz"
   curl -fsSLO "$base/checksums.txt"
   curl -fsSLO "$base/checksums.txt.sigstore.json"
   ```

2. Verify the signature of the checksum file:

   ```
   cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json --certificate-identity https://github.com/brmnl/starshift/.github/workflows/release.yml@refs/tags/v<version> --certificate-oidc-issuer https://token.actions.githubusercontent.com
   ```

3. Verify the archive against the checksum file:

   ```
   sha256sum --check --ignore-missing checksums.txt
   ```

4. Unpack the archive and place the binary `starshift` in a folder on the `PATH`, for example `~/.local/bin`:

   ```
   tar -xzf starshift_<version>_<os>_<arch>.tar.gz starshift
   mkdir -p ~/.local/bin
   mv starshift ~/.local/bin/
   ```

In place of steps 2 and 3, the build provenance of the archive can be verified with the command line of GitHub:

```
gh attestation verify starshift_<version>_<os>_<arch>.tar.gz --repo brmnl/starshift --signer-workflow brmnl/starshift/.github/workflows/release.yml --source-ref refs/tags/v<version>
```

### macOS

The macOS binary carries no Developer ID signature and is not notarised. Gatekeeper therefore stops the first start of a binary that was downloaded through a browser. The supported ways on macOS are the steps above, with the download made by `curl`, and Homebrew ([DST-041](spec/17-distribution-and-compatibility.md)), below. No step here switches off or bypasses a security mechanism of the operating system.

## The install script

```
sh -c "$(curl -fsSL https://github.com/brmnl/starshift/releases/latest/download/install.sh)"
```

The script installs the latest release ([DST-045](spec/17-distribution-and-compatibility.md)). It downloads the archive of the platform and `checksums.txt` of that release over HTTPS, checks the archive against `checksums.txt`, and installs the binary of the archive unchanged:

- The checksum is always checked. Where `cosign` is installed, the script first verifies the signature of `checksums.txt` with the command of step 2 above. Without `cosign`, where `gh` is installed and logged in, it verifies the build provenance of the archive with the `gh attestation verify` command above. Where neither is installed, it says so: the checksum alone detects a damaged download, not a changed release. After a failed check nothing is installed.
- It installs into `~/.local/bin`, or into `/usr/local/bin` when run as `root`, and creates the folder if it is missing. It uses no `sudo` and changes no start-up file of a shell: when the folder is not on the `PATH`, it prints the line to add.
- An update replaces the binary by a rename in the same folder. When the installed binary already has the wanted version, the script says that it is up to date and changes nothing, so running it twice is harmless.
- When the `starshift` on the `PATH` was installed by Homebrew, `dpkg`, `rpm` or `pacman`, the script changes nothing and prints the command that updates it with that package manager.
- It installs no pre-release. A pre-release is installed with the verified download above.

### Reading the script before running it

GitHub serves a file of a release as a download, so a browser saves `install.sh` instead of showing it. To read it first, download it, read it, then run it:

```
curl -fsSL https://github.com/brmnl/starshift/releases/latest/download/install.sh -o install.sh
less install.sh
sh install.sh
```

To read it in a browser, open the file in the repository at the tag of the release, `https://github.com/brmnl/starshift/blob/v<version>/install.sh`, which is the same file that the release carries. `checksums.txt` of the release lists `install.sh`, so the downloaded script can be verified with steps 2 and 3 above.

### Options

| Option | Effect |
|---|---|
| `--version X.Y.Z` | Installs this version instead of the latest release |
| `--prefix DIR` | Installs into `DIR/bin`; `DIR` is an absolute path |
| `--quiet` | Prints only warnings and errors |
| `--help` | Prints the options |
| `--base-url URL` | For tests only: the address that stands in for `https://github.com/brmnl/starshift`. It starts with `https://`, or with `http://127.0.0.1` or `http://[::1]` for a server on the loopback address |

With the one-line command, options follow a name for the script:

```
sh -c "$(curl -fsSL https://github.com/brmnl/starshift/releases/latest/download/install.sh)" install.sh --version 1.4.2
```

The exit status is 0 when `starshift` is installed or already up to date, 1 when nothing was installed, and 2 for a usage error. Besides the utilities of POSIX, the script needs `curl`, `tar`, `gzip` and `sha256sum` or `shasum`.

In a CI pipeline, pin both the script and the version, and install `cosign` first, so that the signature is verified:

```
curl -fsSL https://github.com/brmnl/starshift/releases/download/v<version>/install.sh -o install.sh
sh install.sh --version <version>
```

## Homebrew on macOS

The formula `starshift` lies in the tap `brmnl/homebrew-tap`. Install it by its full name, so that Homebrew trusts this one formula and not the whole tap:

```
brew install brmnl/tap/starshift
```

The formula installs the binary of the release archive for macOS arm64 unchanged, the licence texts and the completion scripts for Bash, Zsh and Fish. It holds the SHA-256 checksum of the archive, and the installation fails when the download does not match. `brew upgrade starshift` installs a newer release.

## Arch User Repository

The package `starshift-bin` installs the binary of the release archive for x86_64 or aarch64 unchanged as `/usr/bin/starshift`, with the licence texts and the completion scripts. Its PKGBUILD holds the SHA-256 checksums of the archives, and the build fails when a download does not match. Build it with the tools of the distribution, after reading the PKGBUILD:

```
git clone https://aur.archlinux.org/starshift-bin.git
cd starshift-bin
makepkg --syncdeps --install
```

## Debian and Ubuntu packages

Every release carries the packages `starshift_<version>_amd64.deb` and `starshift_<version>_arm64.deb` ([DST-013](spec/17-distribution-and-compatibility.md)). `<version>` is written as in the tag, such as `1.5.0-rc.1`. A package carries no signature of its own: `checksums.txt`, which lists it, is signed. Verify the package as the archive, with steps 2 and 3 of the verified download, then install it with apt:

```
base=https://github.com/brmnl/starshift/releases/download/v<version>
curl -fsSLO "$base/starshift_<version>_<arch>.deb"
curl -fsSLO "$base/checksums.txt"
curl -fsSLO "$base/checksums.txt.sigstore.json"
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json --certificate-identity https://github.com/brmnl/starshift/.github/workflows/release.yml@refs/tags/v<version> --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --check --ignore-missing checksums.txt
sudo apt install ./starshift_<version>_<arch>.deb
```

In place of the commands `cosign` and `sha256sum`, the build provenance of the package can be verified:

```
gh attestation verify starshift_<version>_<arch>.deb --repo brmnl/starshift --signer-workflow brmnl/starshift/.github/workflows/release.yml --source-ref refs/tags/v<version>
```

The path that begins with `./` makes apt install the downloaded file. apt installs the OpenSSH client, on which the package depends, from the package sources of the system. The package installs `/usr/bin/starshift`, the completion scripts for Bash, Zsh and Fish, and the licence texts in `/usr/share/doc/starshift/copyright`. It runs no script at installation or removal, starts no service and adds no package source, so apt never updates it: an update is the installation of the package of a newer release, verified in the same way. `sudo apt remove starshift` removes it.

## RPM packages

Every release carries the packages `starshift-<version>-1.x86_64.rpm` and `starshift-<version>-1.aarch64.rpm` ([DST-042](spec/17-distribution-and-compatibility.md)). Verify the package as the archive, with steps 2 and 3 of the verified download, then install it with dnf:

```
base=https://github.com/brmnl/starshift/releases/download/v<version>
curl -fsSLO "$base/starshift-<version>-1.<arch>.rpm"
curl -fsSLO "$base/checksums.txt"
curl -fsSLO "$base/checksums.txt.sigstore.json"
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json --certificate-identity https://github.com/brmnl/starshift/.github/workflows/release.yml@refs/tags/v<version> --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --check --ignore-missing checksums.txt
sudo dnf install ./starshift-<version>-1.<arch>.rpm
```

`<arch>` is `x86_64` or `aarch64`. In place of the commands `cosign` and `sha256sum`, the build provenance of the package can be verified:

```
gh attestation verify starshift-<version>-1.<arch>.rpm --repo brmnl/starshift --signer-workflow brmnl/starshift/.github/workflows/release.yml --source-ref refs/tags/v<version>
```

The package carries no OpenPGP signature; `checksums.txt`, which lists it, is signed. dnf checks the digests of a package that its command line names and installs it without an OpenPGP signature; it states that it skipped the OpenPGP check for the package from `@commandline`. `rpm --install` of rpm 6, which the current release of Fedora ships, refuses a package without a signature, so use dnf. The package installs `/usr/bin/starshift`, the completion scripts for Bash, Zsh and Fish, and `LICENSE` and `NOTICE` in `/usr/share/licenses/starshift/`. It runs no script at installation or removal, starts no service and adds no package source: an update is the installation of the package of a newer release, verified in the same way. `sudo dnf remove starshift` removes it.

### What the release pipeline tests of the packages

Before a release is published, each package is checked against `checksums.txt`, installed, upgraded from a package of a lower version and removed, in containers of `debian:stable` and `ubuntu:latest` for the `.deb` packages and of `fedora:latest` and `almalinux:latest` for the `.rpm` packages, on amd64 and on arm64; after the removal no path of the package is left. These containers have no network, so the test installs the package without its dependency on the OpenSSH client, with `dpkg` and with `rpm` at the level of verification of dnf. The installation with `apt install` and `dnf install`, which fetches the dependency, is not tested yet.

## Building from the source archive

Every release carries `starshift_<version>_source.tar.gz`, listed in `checksums.txt`: the source at the tag with the modules in the folder `vendor/`. Verify it as step 3 of the verified download states, then build without a network with the Go version of `go.mod`:

```
tar -xzf starshift_<version>_source.tar.gz
cd starshift-<version>
go build -mod=vendor -trimpath ./cmd/starshift
```

A binary built this way reports the version `0.0.0-dev` and no revision, because the archive holds no data of version control. The commands that rebuild the released binary byte for byte from a checkout of the tag are those of [DST-007](spec/17-distribution-and-compatibility.md).
