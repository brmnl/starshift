# AGENTS.md

`starshift` is a command-line tool, written in Go, that deploys container images to Linux servers over SSH. The specification in `docs/spec/` is the source of truth for behaviour.

## Commands

```
make check                               # format, lint, tests, vulnerabilities, modules, requirement coverage
go test -race ./internal/planner/...     # one package
go test -race -run TestName ./internal/x # one test
make integration                         # needs Docker; run before changing anything under internal/engine or internal/ingress
make fmt                                 # format
```

## Where to look

Read the relevant file before changing that area.

- `docs/README.md`: what the documents are and how they are changed.
- `docs/spec/00-overview.md`: concepts, names, lifecycle, exit classes. Then the file for the area.
- `docs/cases/`: the test cases of each requirement, in the file with the same name as its specification document.
- `docs/design/`: how the engine works (`design.md`, `locking.md`, `ingress.md`), the threat model and the security design (`threat-model.md`), and the facts about external components (`assumptions.md`).
- `CONTRIBUTING.md`: engineering rules, testing rules, commit format.
- `docs/decisions/`: why things are the way they are.
- `docs/plans/`: work in progress that spans several pull requests.
- `docs/open-decisions.md`: questions that wait for the maintainer. A new question is entered there, and the work continues with the nearest reading.
- `docs/proposals/`: changes in behaviour, written before the code.

## Rules of the project

The tests of `internal/rules` check the first four rules on the source code, as far as the syntax shows them, and the rules stay a subject of review. No tool checks the fifth rule. For the sixth, `internal/tools/speccheck` (`make check`) checks only that every `// Spec:` comment names a requirement and that every Core requirement has a test or is listed as not complete; whether each test of a requirement carries the comment is checked in review.

- No value is interpolated into a shell command line. Start programs with `exec.CommandContext` and an argument slice.
- Docker Engine on a server is reached only through the interface in `internal/engine`. The `docker` program on the operator machine is started only by `internal/localdocker`. Test fixtures are the one other place that starts `docker`.
- Secrets use the `secret.Value` type. Never log, print or format one.
- `internal/planner` performs no input or output. It reaches the package `os` only through `internal/config`, whose types it uses.
- A change in behaviour changes the specification in the same pull request.
- Every test of a requirement carries a `// Spec: XXX-000` comment.

## Done means

- `make check` passes, and the output is shown.
- New behaviour has a test; a fixed bug has a test that failed before the fix.
- `CHANGELOG.md` has an entry for user-visible changes.

## Git

- One purpose per pull request. Commit subject: `area: short description`.
- Commits are signed off by the person submitting them (`git commit -s`). Add no other trailers.

## Boundaries

- **Always:** work on a branch; keep changes small; write in British English, neutral wording, no em dashes.
- **Ask first:** adding or upgrading a dependency; changing CI workflows, release or signing configuration; changing a requirement in the specification; deleting tests.
- **Never:** commit secrets or credentials; connect to servers that are not test fixtures; run destructive Docker commands outside the test environment; push to the main branch; disable a check to make it pass.

## Plans

Work that spans several pull requests needs a plan in `docs/plans/` before code is written. Update the plan's checklist as steps complete.
