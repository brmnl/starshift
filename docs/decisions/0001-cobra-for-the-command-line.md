# 0001. cobra for the command line

**Status:** accepted
**Date:** 30 December 2026

## Context

The specification defines a command line with commands and subcommands, long options with a few short forms, global options that are accepted before and after the command name, help for every command, and completion scripts for three shells (CLI-001, CLI-002, CLI-006, CLI-039, CLI-042).

The Go standard library parses options. It has no commands, no subcommands and no completion scripts.

The project allows at most eight direct runtime dependencies, and each needs a decision record ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Dependencies"). [docs/design/design.md](../design/design.md), section 1, names cobra as the library of the command line.

## Decision

The command line is built with cobra (`github.com/spf13/cobra`), major version 1. It is a direct runtime dependency, the first of at most eight. Only the package `internal/cli` imports it.

## Consequences

- cobra brings its flag package and one package for Windows as indirect dependencies. Packages of this project do not import them. Importing the flag package would make it a second direct dependency and would need a record of its own.
- cobra accepts more than the specification allows: a `help` command, a default `completion` command, a hidden command that completion scripts call, and its own wording of errors. `internal/cli` therefore checks every command line against the grammar of CLI-001 before cobra sees it, and writes the help and the errors itself. cobra parses the options and starts the command.
- The completion scripts of CLI-039 will come from cobra. They request candidates through a hidden command, which CLI-004 does not allow as it stands. This is settled before CLI-039 is built ([docs/plans/0001-first-release.md](../plans/0001-first-release.md)).
- The allow-list of dependencies in `.golangci.yml` names cobra. An import of any other module fails the lint check.
- An upgrade of cobra is a change of a dependency and is asked for first ([AGENTS.md](../../AGENTS.md)).
