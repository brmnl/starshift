# Proposals

One short document per change in behaviour. A proposal is written before the code, so that the change is agreed while it is still cheap to alter.

## When a proposal is needed

A proposal is needed when a change alters what a user can observe: a command, an option, a configuration key, output, an exit class, a guarantee or one of its limits. That is every change to a requirement in [docs/spec/](../spec/00-overview.md).

No proposal is needed for a correction of wording that changes no behaviour, for a change inside the engine that keeps the specified behaviour, or for a technical decision, which is a record in [docs/decisions/](../decisions/README.md).

## File name

`NNNN-short-title.md`, with a four-digit number in the order of creation and a title in lower case with hyphens. A number is never reused.

## Format

```
# NNNN. Title

**Status:** proposed
**Issue:** #123

## Problem

What cannot be done today, or what goes wrong, and for whom.

## Proposed behaviour

What a user observes after the change: commands, options, configuration
keys, output, exit classes, guarantees and their limits.

## Specification changes

Each requirement that is added, changed or removed, with its identifier and
its new text, and the test cases that change with it. A new requirement
takes the next free number of its document.

## Alternatives considered

The other ways to solve the problem, including what is possible today, and
why each was not chosen.
```

The status is `proposed`, then `accepted` or `rejected`. A rejected proposal is kept, with the reason.

## How a proposal proceeds

1. The proposal is opened as a pull request, for an issue that describes the problem.
2. It is merged before the code, or together with it. The pull request that implements it changes the specification and the test cases in the same change ([docs/README.md](../README.md), "Changing a document").
3. A requirement of the specification changes only with the agreement of the maintainer.

## Proposals

| Proposal | Subject | Status |
|---|---|---|
| [0001](0001-traffic-switch-by-upstream-file.md) | The traffic switch replaces an upstream file and reloads nothing | rejected on 31 December 2026; replaced by proposal 0003 |
| [0002](0002-platforms-distribution-and-testing.md) | macOS on arm64 as a platform of the operator machine, the distribution of a release, and the tests on hosted runners with three states of verification | accepted on 31 December 2026; R-1, R-2, R-4 to R-6, R-8 to R-10 and R-12 are answered and carried out; R-3, R-7 and R-11 are open decisions D-283, D-287 and D-291 |
| [0003](0003-traffic-switch-by-a-caddy-module.md) | The traffic switch is made by a module of the project for Caddy, in an image of the ingress that the project publishes by a pipeline of its own; `starshift` supports a line of images and fixes none | accepted on 31 December 2026; R-1 to R-4 are answered and carried out in the documents; the work is in [plan 0003](../plans/0003-switch-module-and-ingress-image.md) |
