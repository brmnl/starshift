# StarShift

StarShift (`starshift`) is a command-line tool that builds container images and deploys them to Linux servers over SSH, with Docker Engine on the servers and one shared Caddy container per server for HTTP and HTTPS traffic. It installs no agent on a server.

## Status

In development. There is no release yet. The specification, its test cases and the design of the engine are written; the implementation follows them. The program has one command so far, `version`. The steps up to the first release are in [docs/plans/0001-first-release.md](docs/plans/0001-first-release.md).

## Documentation

| Where | What |
|---|---|
| [docs/](docs/README.md) | Index of the documents and their conventions |
| [docs/install.md](docs/install.md) | Installation from a release: the verified download and the install script |
| [docs/spec/](docs/spec/00-overview.md) | The specification: commands, configuration, output, guarantees and their limits |
| [docs/cases/](docs/cases/) | Test cases, keyed to the requirements |
| [docs/design/](docs/design/design.md) | How the engine achieves the specified behaviour |
| [docs/spec/18-deferred-and-excluded.md](docs/spec/18-deferred-and-excluded.md) | What the first release does not contain |
| [docs/decisions/](docs/decisions/README.md) | Why things are the way they are |
| [CHANGELOG.md](CHANGELOG.md) | User-visible changes |

## Building from source

Go, at the version stated in `go.mod`, and `make` are needed, on Linux.

```
make build    # writes bin/starshift
make check    # runs the checks that continuous integration runs
```

## Taking part

Bug reports and feature requests are welcome as issues. Pull requests are accepted for issues labelled `help wanted`; see [CONTRIBUTING.md](CONTRIBUTING.md). Security vulnerabilities are reported privately; see [SECURITY.md](SECURITY.md).

## Licence

Apache License 2.0. See [LICENSE](LICENSE).
