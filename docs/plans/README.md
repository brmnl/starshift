# Plans

A plan is written for work that spans several pull requests, before the code is written. It is self-contained: someone new to the work can continue from the plan alone.

## File name

`NNNN-short-title.md`, with a four-digit number in the order of creation and a title in lower case with hyphens. A number is never reused.

## Format

```
# NNNN. Title

## Goal

What is true when the work is complete, and what is not part of it.

## Steps

- [x] 1. A step that is complete.
- [ ] 2. A step that is open. Each step can be reviewed on its own.

## Open points

What is not settled yet, and what settles each point.

## Progress and decisions

Dated entries, the newest last: what was done, what was decided and why.
```

## Rules

- The checklist is updated in the pull request that completes a step.
- A decision that binds later work is also written as a record in [docs/decisions/](../decisions/README.md). The plan links to it.
- A plan states only what is not found elsewhere. It links to requirements, design sections and issues and does not restate them.
- A plan is removed when the work is complete. What must outlive it is by then in the specification, the design, a decision record or the changelog.

## Plans

| Plan | Goal |
|---|---|
| [0001](0001-first-release.md) | The first public release |
| [0002](0002-implementation-and-tests.md) | How the Core tier is built and tested |
| [0003](0003-switch-module-and-ingress-image.md) | The switch module for Caddy, the image of the ingress with its pipeline, and the traffic switch of `starshift` through them |
| [0004](0004-ingress-commands-and-withdrawal-of-routes.md) | The commands of the shared ingress in the Core tier, the withdrawal of routes in `remove`, and the routes of stateful services |
