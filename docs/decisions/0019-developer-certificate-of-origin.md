# 0019. Contributions under the Developer Certificate of Origin

**Status:** accepted
**Date:** 30 December 2026

## Context

`starshift` is released under the Apache License, Version 2.0 (DST-033), and contributions are accepted under the same licence ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Licence").

A project can ask each contributor to certify the origin of a change with a sign-off on every commit, or to sign a contributor licence agreement first. The specification decides for the sign-off and states that no contributor licence agreement is required (DST-034). It gives no reason.

## Decision

Contributions are accepted under the Developer Certificate of Origin, version 1.1. Every commit of a contribution carries a `Signed-off-by` line with the name and the e-mail address of the contributor, as `git commit -s` adds it. No contributor licence agreement exists.

## Consequences

- An automated check on every pull request fails when a commit has no sign-off (DST-034). It is part of the check `policy`, in the workflow `pr-policy.yml`.
- Every commit of a pull request carries the line ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Pull requests" and "Commits").
- A commit carries the sign-off of the person who submits it, and no other trailer or signature ([AGENTS.md](../../AGENTS.md), "Git").
- The repository requires a sign-off on commits that are made through the web interface. The settings are listed in [docs/plans/0001-first-release.md](../plans/0001-first-release.md), "Repository settings".
- The contribution guide has to explain the sign-off (DST-034).
