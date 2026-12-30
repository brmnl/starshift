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

| Step | Target |
|---|---|
| Acknowledgement of the report | Within 3 working days |
| Assessment and a plan | Within 14 days |
| Public disclosure | When a fixed release is available, and no later than 90 days after the report unless agreed otherwise |

Fixes are published as a new release together with a security advisory that credits the reporter, unless the reporter prefers not to be named.

## Scope

In scope: the `starshift` binary, its release artefacts and the workflows that build them.

Out of scope: vulnerabilities in Docker, Caddy, OpenSSH or other components that `starshift` drives, unless `starshift` uses them in an unsafe way. Report those to their own projects.

The security properties `starshift` claims, and those it explicitly does not claim, are stated in `docs/spec/16-security.md`.
