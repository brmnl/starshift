# 0007. The Docker Engine API over the SSH connection, and fixed scripts

**Status:** accepted
**Date:** 30 December 2026

## Context

`starshift` has to create, inspect and remove containers, networks, volumes and images on a server, and to read and change files there. It reaches the server only over SSH (record [0006](0006-the-system-openssh-client.md)) and keeps no program of its own there (record [0005](0005-no-resident-component-on-servers.md)).

Docker on a server can be driven in three ways: by `docker` command lines run on the server, by the Engine API on a TCP port, or by the Engine API carried over the SSH connection. The specification rules out the first two. No shell command line is built from a value (SEC-015), no Docker command line is run on a server except one relay command, and the API is never reached through a TCP port (HST-032; [docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2).

The facts behind the third way: `docker system dial-stdio` uses the normal client of the `docker` program, so that `--host` names the engine (F-105), and variables of the account could select another endpoint or other settings (F-102, F-106, F-107). The Go client of the Moby project offers `WithDialContext` and `DialHijack` (F-446).

## Decision

- Docker is driven through the Engine API, over sessions of the shared SSH connection. Each session runs one constant command: `docker --host unix:///var/run/docker.sock system dial-stdio`, started through `env -u` so that no variable of the account selects another endpoint. The `docker` program on the server is only this relay (HST-032; [docs/design/design.md](../design/design.md), section 2, item 4).
- `starshift` speaks the API with the Go client of the Moby project, `github.com/moby/moby/client` ([docs/design/design.md](../design/design.md), section 1).
- Everything else on a server is done by fixed scripts: `bash` with a constant text, and every value on standard input (HST-036). This covers the state directory, the locks, the files of the ingress configuration, the checks of a server and `server setup`.
- All Docker access goes through the one interface in `internal/engine`, and the scripts live in one package ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Rules specific to this project").

## Consequences

- No value reaches a shell command line on a server. With the API, values travel in the request. With a script, they travel as data (SEC-015).
- `starshift` creates every container itself, and the guarantees of a replacement depend on that. Another program that runs the services from files of its own on servers is therefore excluded as the engine ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2).
- A server needs the `docker` program and an engine on `/var/run/docker.sock`; another socket is not supported. Text that the start-up files of the login shell print ends an API session with an error (HST-032).
- A forced command on the key of the account cannot be used: the API stream and the fixed scripts cannot run under one forced command (SEC-007; [docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2).
- What the daemon does with a request whose client is gone differs by request. The design sends each kind of request only where that behaviour is wanted ([docs/design/design.md](../design/design.md), section 2, item 7).
- The client of the Moby project is not a dependency yet. It is a module of major version 0 with requirements of its own (F-446, F-447). Adding it is asked for first ([AGENTS.md](../../AGENTS.md)), and the conditions of SEC-030 are met before it is added.
