# 0012. One shared Caddy container per server as the ingress

**Status:** accepted
**Date:** 30 December 2026

## Context

Services with a route receive HTTP and HTTPS traffic from outside the server. Something on the server has to hold the published ports, terminate HTTP and HTTPS and forward each request to the container of the right service.

The principles of the specification leave this work to an existing component: Docker Engine, BuildKit, OpenSSH and Caddy do the work, and `starshift` adds no proxy of its own ([docs/spec/00-overview.md](../spec/00-overview.md), section 1). An own proxy and integrations with other proxies are excluded ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2).

The documents name Caddy as the ingress and one shared container per server as its form. They do not state why Caddy was chosen, or why the ingress is shared and not one per project.

## Decision

- A server runs at most one ingress container, `starshift-ingress`. It is a Caddy container that all projects and environments on the server share, and `starshift` runs no other proxy (ING-001).
- The container is created from an image that is referenced by digest. Each release of `starshift` names one tested Caddy version, which has passed the acceptance test of ING-036 (ING-002).
- The ingress belongs to no project. It holds the published ports on the edge network and is attached to the internal ingress network of every project and environment on the server ([docs/design/ingress.md](../design/ingress.md), section 7.1).
- A deployment creates the ingress on a server that has none (ING-012). The settings of an existing ingress change only through `ingress setup` and `ingress upgrade`; a project operation changes only its own routes and delivered files (ING-011).
- The administration endpoint of Caddy stays on the loopback address of the container and is reached only by a process started inside it (ING-009).

## Consequences

- Changes of the ingress, by whatever project, are made one after another under a server-wide lock (STA-013, ING-017).
- Every change of the ingress configuration acts on the connections of every project on the server. Proxied WebSocket connections are closed, and clients reconnect (ING-034; ING-035, limit 1; [docs/known-issues.md](../known-issues.md), entry 2).
- Replacing the ingress container interrupts every project on the server, because the published ports can be held by one container at a time. Nothing listens in between, and no second ingress container is kept (ING-043, ING-044).
- Settings of the ingress apply to every project on the server, the certificate authority among them. A host name can have routes in one project and environment only ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 1; [docs/design/ingress.md](../design/ingress.md), section 4.2, step A2).
- A project operation does not repair an ingress that does not run. It is refused and names `ingress setup` (ING-001).
- The guarantee for the replacement of a routed service depends on how Caddy loads a configuration (record [0013](0013-ingress-changes-as-activations-of-generations.md); [docs/known-issues.md](../known-issues.md), entry 1). A Caddy version is named as tested only after the acceptance test has passed with it (ING-036).
- An ingress image that an operator supplies is given by digest and must contain the programs that `starshift` runs in the container (ING-003).
