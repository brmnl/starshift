# Security policy

## Supported versions

Security fixes are released for the latest minor version. Before version 1.0.0, only the latest release is supported.

## Reporting a vulnerability

Report vulnerabilities privately. Do not open a public issue, discussion or pull request.

Use the "Report a vulnerability" button on the [Security tab](https://github.com/brmnl/starshift/security/advisories/new) of this repository. The report is visible only to the maintainers.

Include, as far as known:

- the version, from `starshift version`;
- what an attacker can do and what they need for it;
- steps to reproduce, with a minimal configuration;
- any suggested fix.

## What to expect

StarShift is an open-source project maintained on a voluntary basis. Reports are handled on a best-effort basis: the maintainers aim to acknowledge a report and to assess it as soon as they can, but no response time, fix or release date is guaranteed.

The project makes no promise that `starshift` is free of vulnerabilities.

Disclosure is coordinated with the reporter. A vulnerability is made public once a fixed release is available, or earlier or later where the reporter and the maintainers agree on it.

Fixes are published as a new release together with a security advisory. The advisory names the affected versions, the fixed version, the severity and what users need to do. Where a vulnerability lies in the ingress image, the project publishes an image with the corrected version, and the advisory names the precise tag of the image and `starshift ingress upgrade`. An advisory credits the reporter, unless the reporter prefers not to be named.

## No bug bounty

The project does not run a bug bounty programme and takes part in none. Reports are welcome, but they are not rewarded, financially or otherwise. Submitting a report does not create an obligation or an agreement of any kind.

## Scope

In scope: the `starshift` binary, its release artefacts, the ingress image that the project publishes and the workflows that build them.

Out of scope: vulnerabilities in Docker, Caddy, OpenSSH or other components that `starshift` drives, unless `starshift` uses them in an unsafe way. Report those to their own projects.

The security properties `starshift` claims, and those it explicitly does not claim, are stated in `docs/spec/16-security.md`.
