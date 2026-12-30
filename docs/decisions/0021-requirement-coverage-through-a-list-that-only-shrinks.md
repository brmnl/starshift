# 0021. Requirement coverage is enforced through a list that only shrinks

**Status:** accepted
**Date:** 30 December 2026

## Context

Every requirement of the specification has an identifier and at least one test case in `docs/cases/` ([docs/README.md](../README.md), "Conventions"). Every requirement is to have at least one test that names its identifier in a comment of the form `// Spec: ING-014` ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Testing").

The specification exists before the code. After the project setup, the Core tier had 508 requirements, and tests existed for 16 of them ([docs/plans/0001-first-release.md](../plans/0001-first-release.md), "State after step 1").

[CONTRIBUTING.md](../../CONTRIBUTING.md), "Testing", states how the link between requirements and tests is enforced. The documents do not state which other ways were considered.

## Decision

- `internal/tools/speccheck/pending.txt` lists the Core requirements that are not complete. An entry is marked `partial` when its requirement has tests and not all of its cases are covered. It is removed when they are.
- The check `speccheck`, part of `make check`, fails when a Core requirement has no test and is not on the list, when a `// Spec:` comment names no requirement, and when the list does not match the tests.
- The list only shrinks. In CI, `speccheck` compares the list with that of the base commit and fails when an entry was added for a requirement that existed, or when an entry lost its mark `partial`.

## Consequences

- The list is the measure of progress. A milestone is complete when its requirements have left the list or are marked `partial` for a stated reason ([docs/plans/0002-implementation-and-tests.md](../plans/0002-implementation-and-tests.md), "Rules of the order").
- A requirement that has left the list cannot be put back. A test of a requirement is deleted only after that was asked for ([AGENTS.md](../../AGENTS.md), "Boundaries").
- An entry can be added only for a requirement that is new in the specification.
- The check covers the Core tier. Requirements of the Release 1 tier are not on the list.
- `speccheck` finds that a test names a requirement. Whether all cases of the requirement in `docs/cases/` are covered, which decides between `partial` and removal, is not checked by the tool.
