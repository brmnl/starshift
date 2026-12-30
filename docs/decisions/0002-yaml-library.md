# 0002. go.yaml.in/yaml/v4 for the configuration file

**Status:** accepted
**Date:** 30 December 2026

## Context

The configuration of a project is one YAML file. The specification accepts a subset of YAML and rejects everything else (CFG-005): one document, a map at the top level, scalar keys, no duplicate keys, no explicit tags and no directives. It bounds the size and the structure of the file and the time that parsing may take (CFG-006), and every diagnostic carries the line and the column of the key or value concerned (CFG-034). The type of a value follows from the definition of its key and never from the implicit typing of YAML (CFG-007).

The Go standard library has no YAML parser. Writing one for this project would be a large piece of work in a format that is known for its corner cases.

The project allows at most eight direct runtime dependencies, and each needs a decision record ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Dependencies"). SEC-030 states the conditions for a dependency and asks that the reason for it and a plan for replacing it are recorded.

The facts about the candidates:

- `go.yaml.in/yaml/v4` v4.0.0 is the maintained library of the YAML organisation. It has the Apache-2.0 licence and no requirements of its own. It reads a document into nodes that carry line and column, and it lets a caller replace its limit on nesting depth (F-450).
- Its loader has two limits by default, a nesting depth of 10,000 and a ratio of aliased values that applies only when Go values are constructed. It has no limit on the size of the text or on the number of documents, anchors, aliases or values, and it does not reject duplicate keys in a tree of nodes (F-450).
- It keeps forms of YAML 1.1 when it gives types to scalars: `yes`, `no`, `on` and `off` as booleans and `0777` as an octal number (F-451).
- `gopkg.in/yaml.v3` is archived and unmaintained; versions 2 and 3 of the maintained fork receive security fixes only (F-452).

## Decision

The configuration file is read with `go.yaml.in/yaml/v4`, major version 4, starting with v4.0.0. It is a direct runtime dependency, the second of at most eight. Only the package `internal/config` imports it, and only the root package of the module.

The library is used for one thing: to turn the text into a tree of nodes with positions. `internal/config` loads into `yaml.Node` and never into Go values. Everything that the specification demands beyond YAML syntax is enforced by `internal/config` on that tree.

## Consequences

- The reason for the dependency: the alternative is a YAML parser of the project, with block and flow styles, five kinds of scalars, anchors and the rules of indentation. That is a substantial amount of own code that would need its own tests.
- The conditions of SEC-030 hold, as read in the module at v4.0.0 on 30 December 2026. The module is maintained by the YAML organisation, and the version is dated 4 November 2026. Its licence is Apache-2.0. It is written in Go without cgo, so the binaries stay statically linked (DST-001). It requires no other module.
- What would replace it: another parser behind the function `Parse` of `internal/config`, which is the only place that sees the types of the library. No other package changes, because none imports the module. The tests of CFG-005, CFG-006 and CFG-009 and the fuzz test of the loader state what a replacement has to do.
- The limits of CFG-006 are the project's own. The size and the encoding are checked before the library sees the text. The nesting depth is checked twice: a `LoaderLimitsPlugin` of the project stops the library at 32 levels of flow collections or of block indentation, and the exact depth is checked when the tree is expanded. The numbers of anchors, alias references and values are counted on the tree. The default limits of the library are never relied on.
- Aliases and merge keys are expanded by `internal/config`, with shared content and a running count, so that an expansion beyond the limit on values stops after a bounded amount of work. The merge of the library is not used: it runs only when Go values are constructed.
- The subset of CFG-005 is enforced on the tree: the number of documents, the kind of the top level, the kind of every key, duplicate keys with both lines, explicit tags, and directives. The library would accept each of these.
- The forms of YAML 1.1 have no effect (F-451). The library gives every scalar an implicit type, and `internal/config` ignores it: it keeps the text of the scalar as written and whether the scalar is plain, quoted or a block scalar. `yes` and `0777` therefore reach the typing of CFG-007 as the texts `yes` and `0777`, which is what CFG-005 and CFG-007 demand. A key is always the text of its scalar.
- The library has no call for each value that it reads, so the limit on values applies after the library has returned. A text of 1 MiB that consists of about one million empty flow entries took the library between 0.8 s and 1.2 s on a current development machine, which is at the bound of `1s` in CFG-006. A text within the limits took about 0.2 s. This has to be measured again on the supported platforms before the first release, and after every upgrade of the library.
- A fault inside the library is a panic. `internal/config` turns it into a diagnostic about a text that cannot be parsed, because the text comes from a file of the project and must not end the process.
- Messages of syntax errors are those of the library, with its line and column. They are no stable interface (CLI-027).
- The allow-list of dependencies in `.golangci.yml` names the root package of the module. An import of one of its plugin packages fails the lint check.
- An upgrade of the library is a change of a dependency and is asked for first ([AGENTS.md](../../AGENTS.md)). The same tests show whether an upgrade changes what is accepted.
