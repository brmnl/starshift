# Decision records

One page per significant technical decision. A record states why the project is the way it is, so that the question is not opened again without new facts.

## When a record is needed

- A dependency is added or replaced ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Dependencies").
- A choice is made between designs that differ in what they guarantee, cost or exclude.
- A choice binds later work, such as a format, a protocol or a tool of the build.

A change in behaviour needs a proposal in [docs/proposals/](../proposals/README.md), not a decision record. A fact about an external component belongs in [docs/design/assumptions.md](../design/assumptions.md).

## File name

`NNNN-short-title.md`, with a four-digit number in the order of acceptance and a title in lower case with hyphens. A number is never reused.

## Format

```
# NNNN. Title

**Status:** accepted
**Date:** 30 December 2026

## Context

What makes a decision necessary: the requirements, the constraints and the
options that exist. Requirements are named by their identifiers and facts by
their entries in docs/design/assumptions.md.

## Decision

What is decided, in the present tense.

## Consequences

What follows from the decision: what becomes easier, what becomes harder,
what is excluded and what has to be watched.
```

The status is `proposed` while a record is under discussion, `accepted` once it is merged with that status, and `superseded by NNNN` when a later record replaces it.

## Changing a decision

An accepted record is never edited, apart from its status line. A decision is changed by a new record that names the record it supersedes.

## Records

| Record | Decision |
|---|---|
| [0001](0001-cobra-for-the-command-line.md) | The command line is built with cobra |
