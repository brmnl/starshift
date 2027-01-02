# 11. Networking

This document defines the networks that `starshift` creates on a server, the names by which services reach each other, published ports, the treatment of IPv4 and IPv6, and the checks of address pools, firewalls and reachability. The ingress and its ports are defined in [06-ingress.md](06-ingress.md), the checks of a server and the required Docker Engine in [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-033, HST-044), findings and `doctor` in [14-operations.md](14-operations.md) (OPR-023), and what is not offered in [18-deferred-and-excluded.md](18-deferred-and-excluded.md).

| Term | Meaning |
|---|---|
| Engine | The Docker Engine of a server. |
| Edge, default, ingress network | The networks named in [00-overview.md](00-overview.md), section 4.1. |
| External network | A Docker network on a server that `starshift` did not create for the project and environment in hand. |
| Upstream alias | The name on an ingress network by which the ingress addresses one container (NET-012). |
| Gateway priority | The setting of an attachment that decides which network provides the default route of a container. The highest value wins. |
| Mapping | One entry of a `publish` list: one published port, one protocol, one exposure. |
| Binding | One address and port of the server on which the Engine accepts traffic for a mapping. |
| Server without IPv6 | A server whose kernel provides no IPv6: no IPv6 socket can be opened. A server on which IPv6 is only switched off by a kernel setting is a server with IPv6 (NET-027). |
| IPv6-only server | A server that has no IPv4 default route. |

## 1. Networks

### NET-001 Kinds and options of networks
**Tier:** Core
`starshift` shall create exactly three kinds of network, all local networks of the `bridge` driver, with the options below and no others: no address range, further driver option, address management driver or maximum transmission unit. It shall attach no container to the predefined networks `bridge`, `host` and `none`. A `/24` holds 253 containers: that is the limit for a project and environment on one server, both containers of a replacement counted.
Why: requesting the gateway mode keeps a default of the Docker daemon from making unpublished ports reachable from outside.

| | Edge network | Default network | Ingress network |
|---|---|---|---|
| Count on a server | One | One per project and environment | One per project and environment that has placed a service with a route there |
| Purpose | Default route and published ports of the ingress container | Connects the containers of the project and environment, gives them outbound connectivity and resolves service names | Carries requests from the ingress container to services with a route |
| Internal | No | No | Yes: no default route, no outbound connectivity |
| IPv4 subnet | A `/24`, requested by size from the address pools of the Engine | Same | Same |
| IPv6 subnet | A `/64`, requested by size, on a server with IPv6 (NET-026) | Same | Same |
| Gateway mode | `nat`, requested for both address families | `nat`, requested for both address families | Not set |

### NET-002 Creation of networks
**Tier:** Core
A network shall be created in the prepare phase by the first operation that needs it, and reused unchanged when it exists with the labels of the same project and environment. An object that has a needed name but is not owned shall never be used, changed or removed: it is the finding `name.collision` ([14-operations.md](14-operations.md), OPR-025), naming the network and, where it has one, its owner ([01-configuration.md](01-configuration.md), CFG-014, states which names coincide). If the creation of a network fails, the operation shall end with exit class 1; networks it created stay and are reused, and what is served is unchanged.

| Network | Created by |
|---|---|
| Edge network | The operation that creates the ingress on the server: `ingress setup`, or the first deployment that needs the ingress ([06-ingress.md](06-ingress.md), ING-012) |
| Default network | The first deployment of the project and environment to the server |
| Ingress network | The first deployment whose release places a service with a route on the server |

### NET-003 Existing networks whose options differ
**Tier:** Core
In the preflight phase and in `doctor --remote`, `starshift` shall compare every network that carries its labels with NET-001. It shall never re-create or modify a network, and never attach the ingress container to an ingress network that is not internal. The remedy named is to remove what uses the network (`remove`, or `ingress remove` for the edge network) and to create it again.

| Difference | Finding | Severity |
|---|---|---|
| An ingress network is not internal | `net.ingress_network_not_internal` | `blocking` |
| The edge network or a default network has, for an address family, a gateway mode in effect other than `nat` | `net.gateway_mode` | `blocking` |
| A network has no IPv6 on a server with IPv6 | `net.ipv6_network_mismatch` | `warning` |
| Any other difference | `net.network_options_differ` | `warning` |

### NET-004 Attachment of containers
**Tier:** Core
`starshift` shall attach containers as below. A service or task container gets all its networks at creation, and none is attached or detached afterwards. Its default route shall come from the default network, also after a restart of the server, and published ports follow it. The networks are part of the definition of a container: a change, such as the first route of a service or the loss of its last, takes effect with a new container, at the next deployment ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-002) or, for a stateful service, the next update ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-011).

| Container | Edge network | Default network | Ingress network | External networks |
|---|---|---|---|---|
| Ingress container | Yes, gateway priority 100 | No | Those of NET-005, priority 0 | No |
| Service with a route | No | Yes, priority 100 | Yes, priority 0 | Those of `network.external`, priority 0 |
| Service without a route | No | Yes, priority 100 | No | Those of `network.external`, priority 0 |
| Task | No | Yes, priority 100 | No | Those of its base service ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-002), priority 0 |

### NET-005 The ingress container and the ingress networks
**Tier:** Core
The ingress container shall be attached to the ingress network of a project and environment before the first readiness check of a service with a route, without a restart and without interrupting requests of other projects. It shall stay attached until `remove` removes the project and environment from the server; no deployment detaches it. An ingress container that is created anew shall be attached from its creation to every ingress network on the server that carries the labels of a project and environment (NET-002) and is internal (NET-003), also one whose project has no active route yet or none left: the set is taken from the networks on the server, not from the routes that the ingress serves ([06-ingress.md](06-ingress.md), ING-004, ING-043). Its default route and its published ports shall always belong to the edge network. Its attachments change under the server-wide lock ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-013).
Why: ingress networks are internal, and the edge attachment has the highest gateway priority; each property alone keeps the route and the ports on the edge network.

### NET-006 No packet forwarding in the ingress container
**Tier:** Core
The ingress container shall be created with `net.ipv4.ip_forward=0` and, on a server with IPv6, `net.ipv6.conf.all.forwarding=0` in its network namespace, so that it forwards nothing between its networks; on a server without IPv6 the second setting is omitted. `doctor --remote` shall report the finding `net.ingress_forwarding`, `warning`, when the running ingress container lacks a setting that applies to the server.

### NET-007 Removal of networks
**Tier:** Core
The default network and the ingress network of a project and environment shall be removed only when `remove` removes the whole project and environment from the server ([14-operations.md](14-operations.md), OPR-030), after its containers and after the ingress container was detached. No deployment removes a network, and both networks stay while a stateful service that `remove` left in place remains ([14-operations.md](14-operations.md), OPR-034). `starshift` shall detach no container that it did not create: a network with such a container is kept and reported as retained, naming the containers. The edge network is removed only with the ingress, by `ingress remove` ([06-ingress.md](06-ingress.md), ING-046); ING-018 there defines what follows an interrupted detachment.

## 2. Isolation

### NET-008 Separation between projects and environments
**Tier:** Core
Containers of different projects, or of different environments of one project, shall share no network that `starshift` created and cannot resolve each other's service names. A container shall reach a container port of another project or environment only if the port is published on the server (NET-010) or both are attached to the same external network (NET-024). Container ports that are not published shall not be reachable from outside the server. Inside one default network every container reaches every port; `starshift` filters nothing there.

### NET-009 Reach of the ingress container
**Tier:** Core
The ingress container shall share a network only with containers of services that have a route, never with a service without one, such as a database. The reverse direction is open: the ingress listens on its HTTP and HTTPS container ports on every network it is attached to, and so is reachable from every container of a service with a route, from every container on the edge network, and from the server at its container addresses. `ingress.publish: false` ([06-ingress.md](06-ingress.md), ING-005) removes only the HTTP and HTTPS ports published on the server: the metrics port, when metrics are enabled, stays published on its own binding ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-031). `starshift`, its output and its documentation shall not describe the setting as a restriction to the edge network.

### NET-010 Limits of the isolation
**Tier:** Core
NET-008 and NET-009 separate cooperating projects and are no security boundary against a hostile project on the same server; `starshift`, its output and its documentation shall not describe them as one. The documentation shall state the limits below, and that projects which do not trust each other belong on separate servers.

| Limit | Statement |
|---|---|
| Published ports | A port published with the exposure `public`, or on any address other than a loopback address, is reachable from every container on the server, of whatever project, through the addresses of the server. A port published with the exposure `loopback` is reachable only from processes that run on the server outside containers. |
| Services of the server | Every container reaches the gateway address of its network, also on an internal network. A service that runs on the server outside Docker and listens on all addresses is reachable from every container. |
| Shared components | All projects on a server share the kernel, the Engine and the ingress container. Access to the Engine is equivalent to full control of the server. |
| Same network | A container that holds the capability to send raw packets can impersonate other containers on its network. The default capabilities of application services ([08-services.md](08-services.md), SVC-038) do not include it. |
| Firewall rules of the Engine | The separation, and the confinement of ports published on loopback addresses, exist while the firewall rules that the Engine installed are intact. An action on the server that flushes or replaces them removes both until the Engine restores the rules. `starshift` does not detect this. |

## 3. Names and traffic between services

### NET-011 Service names on the default network
**Tier:** Core
Every service container shall carry the name of its service as an alias on the default network, and `starshift` shall set that alias on no other network; the name is the same for every release. Other containers of the project and environment reach the service by it through the name resolution of the Engine; on a network with IPv6 it resolves to an IPv4 and an IPv6 address. The host name of the container, by default the same name, is registered by the Engine on every network of the container (NET-012); this requirement holds for the default network only. A task container carries no service name and can resolve those of services. `starshift` shall set no resolver options: names outside the server go to the resolvers configured on the server.

### NET-012 Upstream alias and the names of a container
**Tier:** Core
Every container of a service with a route shall carry one upstream alias on the ingress network of its project and environment, set when the container is created, and no other alias there. The ingress shall address a container only by its upstream alias and the service port, never by a container name, a service name or an address. An upstream alias has at most 63 characters, the longest name that the name resolution of the Engine answers. `starshift` shall set and use the names of the table and no others. On every network of a container the Engine also registers the container name, the short container identifier and the host name ([08-services.md](08-services.md), SVC-013), by default the service name; `starshift` cannot withhold these names, and neither it nor the ingress shall use them. An upstream alias shall resolve to one container only for the whole life of that container, among the aliases and the registered names of all containers on the ingress networks of a server. `starshift` shall choose the suffix of a container with a route so that its upstream alias equals none of them. The preflight phase shall report the finding `net.upstream_name_collision`, `blocking`, naming the service and the other container, when the host name or the container name of a container with a route that the operation would create equals an upstream alias of another container on an ingress network of the server.
Why: the ingress container resolves names from the ingress networks of all projects, a container name can be longer than 63 characters, and container addresses change when a server restarts.

| Name | Network | Form | Longest | Used by |
|---|---|---|---|---|
| Upstream alias of an application service | Ingress network | `<service>-<release>-<suffix>`: the container name without `<project>-<environment>-` | 62 characters | The ingress |
| Upstream alias of a stateful service | Ingress network | `<service>-<suffix>`, with a suffix of four lower-case letters or digits chosen when the container is created | 37 characters | The ingress |
| Service name | Default network | `<service>` | 32 characters ([08-services.md](08-services.md), SVC-002) | Containers of the project and environment (NET-011) |
| Additional alias | Default network | An entry of `network.aliases` | 63 characters | Containers of the project and environment (NET-023) |
| External alias | Each external network of the service | `<project>-<environment>-<service>` | 63 characters | Containers on that network (NET-024) |
| Container name | Every network of the container: registered by the Engine, not set by `starshift` | [00-overview.md](00-overview.md), section 4.1 | No limit ([08-services.md](08-services.md), SVC-012) | Nothing |
| Host name, short container identifier | Every network of the container: registered by the Engine, not set by `starshift` | The host name of [08-services.md](08-services.md), SVC-013; the first 12 characters of the container identifier | 63 characters; 12 characters | Nothing |

### NET-013 Name resolution during a replacement
**Tier:** Core
While a service is replaced, its name shall resolve as below. Answers have a time to live of 600 seconds: a caller that caches them can hold the address of a stopped container that long. `starshift` shall not detach or re-attach a container to change its aliases, which would cut its connections. A service that must never resolve in two releases at once needs `replacement: stop-first` ([08-services.md](08-services.md), SVC-023).

| Replacement | The service name resolves to |
|---|---|
| Overlapping | Both containers, in an order that varies from query to query, from the start of the new container, which is before it is ready, until the old one has stopped. The stop signal does not end the resolution of the old container. A new container that fails is removed and resolves no longer. |
| Stop-first, which includes every stateful update and every service with a `publish` list | At most one container. Between the stop of the old container and the start of the new one the name does not resolve. |
| Any, after an interrupted run | Also a leftover that runs, until the next command that handles the service removes it. |

### NET-014 Guarantee for traffic between services
**Tier:** Core
The guarantee for traffic between services shall be exactly the following, and the documentation shall state it in these words. `starshift` shall claim no stronger guarantee in its output or documentation.

> Traffic between services that does not pass through the ingress is addressed by a stable service name inside the default network of the project and environment. During a replacement `starshift` orders start, readiness check, stop and drain, but it does not guarantee that no request between services fails. Callers must tolerate connection errors and retry idempotent requests. Only HTTP requests routed through the ingress carry the guarantee for the replacement of a routed HTTP service.

### NET-015 Contract for callers and callees
**Tier:** Core
The documentation shall state this contract for services that call each other over the default network.

| Party | Rule |
|---|---|
| Caller | Address the callee by its service name, never by a container name or an address. |
| Caller | Expect refused and reset connections, time-outs and failed name resolution while the callee is replaced. |
| Caller | Retry idempotent requests with a delay between attempts, and resolve the name again for each new connection. |
| Caller | Keep a resolved address no longer than the connection that used it. Limit the lifetime of pooled or kept-alive connections, or re-establish them on error. |
| Caller | If the first address refuses the connection, try the other addresses of the answer. This covers a callee that listens on IPv4 only while its name also resolves to an IPv6 address. |
| Caller | Protect requests that are not idempotent by means of the application, for example an idempotency key. |
| Callee | On the stop signal, accept no new connections and finish requests in progress within the stop timeout (default `30s`). |
| Callee | Listen on IPv4 and IPv6 where the runtime allows it. |

## 4. Published ports

### NET-016 Nothing is published by default
**Tier:** Core
A service container shall publish no port on the server unless the service has a `publish` list; the keys `port` and `routes` publish nothing. A task container never publishes a port. HTTP and HTTPS reach services only through the ingress, whose published ports are defined in [06-ingress.md](06-ingress.md) (ING-005) and [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-031).

### NET-017 The `publish` key
**Tier:** Release 1
A service shall publish ports on the server only through its key `publish`, a list of 0 to 32 mappings; application services and stateful services accept it, tasks do not. A mapping publishes one port with one protocol: TCP and UDP need two mappings, and neither a port range nor a short string form is accepted. A violation makes the configuration invalid (exit class 3); the message names the service, the index of the mapping and the key, and for a missing `exposure` the three choices.

| Key | Type | Default | Allowed values and effect |
|---|---|---|---|
| `published` | integer | none, required | 1 to 65535. The port on the server. |
| `target` | integer | the value of `published` | 1 to 65535. The port inside the container. |
| `protocol` | string | `tcp` | `tcp`, `udp` |
| `exposure` | string or list of strings | none, required | `public`, `loopback`, or a list of 1 to 16 IP addresses (NET-018) |

```yaml
services:
  db:
    stateful: true
    publish:
      - published: 5432
        exposure: loopback
  dns:
    publish:
      - { published: 53, target: 5353, protocol: udp, exposure: public }
      - { published: 53, target: 5353, protocol: tcp, exposure: public }
      - { published: 9153, exposure: ["10.0.0.5", "fd00:10::5"] }
```

### NET-018 Exposure of a mapping
**Tier:** Release 1
The `exposure` of a mapping shall determine the addresses of the server on which the port is published. `starshift` shall pass explicit addresses to the Engine, one binding each, and never create a binding without an address. An invalid address list makes the configuration invalid (exit class 3). The plan of `deploy` ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-013) shall list, per server, every mapping with its protocol, published port, target port and bindings, and mark a mapping whose bindings cover one address family only.

| `exposure` | Bindings |
|---|---|
| `public` | `0.0.0.0` and `::`: every address of the server, in both address families. Whether a connection succeeds also depends on the process in the container (NET-029). |
| `loopback` | `127.0.0.1` and `::1` |
| A list of addresses | One binding per listed address. A list that covers one address family publishes on that family only. |

On a server without IPv6 or without the address `::1`, NET-027 applies.

| Entry of an address list | Rule |
|---|---|
| Form | An IPv4 or IPv6 address literal without brackets, port, prefix length or zone identifier. Both families may be mixed. |
| `0.0.0.0`, `::` | Accepted: every address of that family. |
| Invalid | A duplicate entry, a multicast address, the IPv4 broadcast address, an empty list. |

### NET-019 Collisions in the configuration
**Tier:** Release 1
A configuration in which two mappings collide shall be invalid (exit class 3); the message names both mappings, or the mapping and the ingress. Two mappings collide when they have the same protocol and `published` port, are placed on a common server, and their bindings overlap: the same address in both, or `0.0.0.0` or `::` in one and any address of that family in the other. A configuration without an `ingress` key states no ports of the ingress; its mappings are compared with them in the preflight phase only (NET-020).

| Compared in the validate phase |
|---|
| Two mappings of one service |
| Mappings of different services that their `servers` keys place on a common server |
| Where the configuration has an `ingress` key: a mapping and the ports of the ingress, on every server on which the configuration places a service with a route. These are the HTTP and HTTPS ports unless `ingress.publish` is `false`, and the metrics port when metrics are enabled, each on the addresses of its own binding. |

### NET-020 Collisions on the server
**Tier:** Release 1
In the preflight phase `starshift` shall check every binding that the operation would create on a targeted server against the state of that server. The bindings of the container that is replaced do not count; those of the ingress container do, as do the ports of an ingress that the operation would create. A finding names the server, the mapping and the container or listening socket that holds the port. The assignment check applies to specific addresses only: the entries `0.0.0.0` and `::` of an address list (NET-018) name every address of a family and are exempt, and whether the server has that address family follows NET-027. A port taken after the preflight phase makes the start of the new container fail, with the failure handling of a stop-first replacement ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-016).

| Condition | Finding | Severity |
|---|---|---|
| Another container on the server, of any project or not created by `starshift`, publishes an overlapping binding | `net.port_in_use` | `blocking` |
| A process on the server outside Docker listens on the port and protocol on an overlapping address | `net.port_in_use` | `blocking` |
| A listed address other than `0.0.0.0` and `::` is not assigned to any interface of the server | `net.address_not_assigned` | `blocking` |

### NET-021 Replacement of a service that publishes a port
**Tier:** Release 1
A service with a `publish` list shall be replaced stop-first, also when it has routes, because one container at a time can bind a port of the server; [08-services.md](08-services.md) (SVC-024) refuses an explicit `replacement: overlap`. The guarantee of [00-overview.md](00-overview.md), section 6.1, does not apply to it: its routes answer with status 503 as [06-ingress.md](06-ingress.md) (ING-024) defines. `starshift` shall neither probe a published port for readiness nor hold it back until readiness. The plan of `deploy` marks each such service as interrupted ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-016). On a stateful service a changed `publish` list takes effect only with its update ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-011). The documentation shall state:

> Replacing a service that publishes a port on the server stops the old container before the new one starts. Connections are dropped, and the port is unavailable until the process in the new container listens, which can be before its readiness check has passed. Use HTTP routing through the ingress or an external load balancer if this is unacceptable.

### NET-022 Verification of bindings after start
**Tier:** Release 1
After a container with a `publish` list has started, `starshift` shall compare the bindings that the Engine reports for it with those of NET-018 and NET-027. A missing, additional or different binding is the finding `net.binding_mismatch`, `blocking`: the new container counts as not ready, and the replacement fails with the handling and exit class of [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-030).

## 5. Further network settings of a service

### NET-023 Additional aliases
**Tier:** Release 1
A service may declare further names under which it is reachable. Each alias shall be set on the default network only, in addition to the service name, and behaves like it in NET-011 and NET-013. An alias that equals the name of a service of the project, that two services declare, or that violates the form below makes the configuration invalid (exit class 3).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `network.aliases` | list of strings | empty | 0 to 16 entries of 1 to 63 characters: lower-case letters, digits and hyphens, starting and ending with a letter or digit |

### NET-024 Attachment to external networks
**Tier:** Release 1
A service may be attached to networks that exist on the server; `starshift` shall never create, change or remove an external network. The attachment has gateway priority 0, so the default route and the published ports stay on the default network, and carries the alias `<project>-<environment>-<service>`, the same for every release; `starshift` sets neither the bare service name nor the aliases of NET-023 as an alias there. The names that the Engine registers (NET-012) exist on an external network as well: the host name, by default the bare service name, resolves there to every container on the network that has it, and `starshift` guarantees nothing for it. A longer alias than 63 characters would not be resolved: a service whose alias would be longer and that names an external network makes the configuration invalid (exit class 3). The default network of another project and environment may be named: this joins the two deliberately, and NET-008 no longer separates them. What is reachable through an external network depends on its own options.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `network.external` | list of strings | empty | 0 to 8 names of Docker networks. Invalid (exit class 3): `bridge`, `host`, `none`, `starshift-edge`, and the default and ingress network of the same project and environment. |

| Condition in the preflight phase, on a server on which the service is placed | Finding | Severity |
|---|---|---|
| The network does not exist on the server | `net.external_network_missing` | `blocking` |
| The network is not a local network of the `bridge` driver | `net.external_network_unsupported` | `blocking` |
| The network is an ingress network of any project, or the edge network | `net.external_network_reserved` | `blocking` |

The check covers every container that the operation would create, task containers included, and the networks of the definition from which that container is created, also where the definition comes from a record, as in a rollback. An ingress network and the edge network are recognised by their labels and their names. A container that the operation does not create is not checked.

### NET-025 Network settings that are refused
**Tier:** Core
A service shall accept no network settings other than `publish`, `network.aliases` and `network.external`. The keys below, and an unknown key under `network`, make the configuration invalid (exit class 3); the message names the key.

| Key | The message also |
|---|---|
| `ports` | Refers to `publish` |
| `networks` | Refers to `network` |
| `links` | States that services reach each other by service name |
| `network_mode`, `expose`, `dns`, `dns_search`, `dns_opt`, `extra_hosts`, `mac_address`, `ipv4_address`, `ipv6_address` | States that the setting is not offered |

## 6. IPv4 and IPv6

### NET-026 Dual-stack networks
**Tier:** Core
Every network that `starshift` creates shall have IPv4 and, on a server with IPv6, IPv6; no setting is needed and none switches either off. The IPv6 subnet comes from the address pools of the Engine, by default a unique local prefix, and `starshift` shall need and make no change to the configuration of the Docker daemon. In both address families, outbound traffic of containers leaves with an address of the server, and a connection from outside to a published port, the ports of the ingress included, arrives with the address of the client.
Why: IPv4 is kept on every server because many applications listen on IPv4 only.

### NET-027 Servers without IPv6 or without `::1`
**Tier:** Core
On a server without IPv6, `starshift` shall create its networks with IPv4 only and report the finding `net.ipv6_kernel_disabled`, `info`; the operation continues. If the server has IPv6 later, existing networks stay as they are and NET-003 reports them. On a server with IPv6 on which a kernel setting switches IPv6 off, so that the address `::1` is not assigned and cannot be bound, a binding with the exposure `loopback`, of a mapping or of the ingress, shall be created for `127.0.0.1` only, with the finding `net.ipv6_loopback_unavailable`, `info`; everything else is as on any server with IPv6.

| On a server without IPv6 | Effect |
|---|---|
| `exposure: public` | The binding `0.0.0.0` only |
| `exposure: loopback` | The binding `127.0.0.1` only |
| An IPv6 address in an address list, `::` included | `net.address_not_assigned` (NET-020) |
| Ports of the ingress | Published on IPv4 only ([06-ingress.md](06-ingress.md), ING-005) |
| IPv6 forwarding setting of the ingress container | Omitted (NET-006) |

### NET-028 IPv6-only servers
**Tier:** Core
`starshift` shall work on a server that is reachable over IPv6 only: the SSH connection uses IPv6 ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-018), and published ports and the ingress are reachable from outside over IPv6. Container networks are dual-stack as in NET-026; their IPv4 addresses are private to the server and serve traffic between containers. Containers have outbound IPv4 connectivity only if the server has it; translation between address families is supplied by whoever operates the network, and that every targeted server can obtain the images is established in the preflight phase ([03-build-and-images.md](03-build-and-images.md), IMG-042).

### NET-029 Equivalent bindings on both address families
**Tier:** Core
What is bound over IPv4 shall be bound over IPv6, and what is not shall not, unless an address list states otherwise or NET-027 applies; this covers the ports of the ingress and mappings with the exposure `public` or `loopback`. `starshift` shall verify the conditions below whenever it creates the container. The claim is limited to bindings: a process that listens on IPv4 only is not reachable over IPv6 through a published port, although the binding exists, and `starshift` does not inspect listening sockets in a container. The documentation shall state that a service which is published directly must listen on both address families; NET-038 shows such a port as `unreachable` over IPv6.

| Condition | When it fails |
|---|---|
| The network that provides the default route of the container has IPv6, on a server with IPv6 | `net.ipv6_network_mismatch` (NET-003) |
| The bindings that the Engine reports contain the expected address of each family | `net.binding_mismatch` (NET-022; for the ingress, [06-ingress.md](06-ingress.md), ING-005) |

## 7. Address pools

### NET-030 Capacity of the address pools
**Tier:** Core
In the preflight phase `starshift` shall determine, per targeted server, how many networks the operation will create (0 to 3) and whether the address pools of the Engine can supply them, counting as free exactly what the Engine can allocate. Free are the `/24` blocks of the IPv4 pools that overlap neither a subnet in use nor a reserved range and, where IPv6 pools are configured, the `/64` blocks that overlap no subnet in use; the automatic unique local pool of the Engine suffices. A finding states the pools, the number of free and of needed blocks, and the address pool setting of the Engine as the remedy, which `starshift` does not change.

| Address space of the server | Reserved |
|---|---|
| Each name server address of the resolver configuration | Yes, as a single address |
| The destination of each IPv4 route with link scope and a destination other than `0.0.0.0/0` that does not belong to a Docker network: the networks to which the server is directly connected, such as a private network or the interface of a virtual private network | Yes |
| Default routes, routes through a gateway, all IPv6 routes | No |

| Condition | Finding | Severity |
|---|---|---|
| Fewer blocks are free than networks are to be created | `net.pool_exhausted` | `blocking` |
| Fewer than 8 blocks would remain free after the operation | `net.pool_low` | `warning` |

### NET-031 Overlap with the address space of the server
**Tier:** Release 1
`starshift` shall detect overlaps between Docker networks and the reserved ranges of NET-030, as below. A network that was just created with an overlapping subnet, and to which no container is attached yet, shall be removed again; the operation ends with exit class 1, and the finding names the subnet and the route or name server address. Default routes, routes through a gateway and IPv6 routes never produce a finding. The documentation shall state the limit that follows: where a remote network is reached through a gateway and its address space lies inside an address pool of the Engine, a network can receive that space, `starshift` does not report it, and containers on that network cannot reach the remote network; the remedy is the address pool setting of the Engine.

| When | Condition | Finding | Severity |
|---|---|---|---|
| Preflight phase, `doctor --remote` | The subnet of an existing Docker network overlaps a reserved range | `net.route_overlap` | `warning` |
| Preflight phase, `doctor --remote` | An address pool of the Engine overlaps a reserved range | `net.pool_route_overlap` | `info` |
| Prepare phase, directly after a network was created | Its subnet overlaps a reserved range that existed before the creation | `net.route_overlap` | `blocking` |

## 8. Firewall and reachability

### NET-032 Firewall management of the Engine
**Tier:** Core
`starshift` shall read the firewall backend that the Engine reports and act as below. The key `allow_unmanaged_firewall: true` of a server entry ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-002) states that whoever operates the server supplies the firewall rules by other means: it lowers the third row to a `warning` that names the key, and affects no other row. `starshift` shall never change the backend or switch the firewall management of the Engine on or off. The backend itself is shown by the item `docker.firewall_backend` of `server check` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-044).
Why: without the rules of the Engine neither the separation of section 2 nor the confinement of published ports exists, and container ports can be reachable from the network of the server.

| Observed | Finding | Severity and effect |
|---|---|---|
| The backend `iptables` | None | Supported |
| The backend `nftables` | `net.firewall_backend_experimental` | `warning`, stating that sections 2 and 4 are not verified on this backend. The operation continues. |
| The firewall management of the Engine is switched off, positively established from what the Engine reports about its configuration | `net.firewall_backend_none`, naming the key `allow_unmanaged_firewall` | `blocking` in `server check`, in `doctor --remote` and in the preflight phase of every operation that creates a network or a container on the server, which includes every container that publishes a port and the ingress container. `warning` in the preflight phase of any other operation. |
| No backend is reported, or the report cannot be interpreted | `net.firewall_backend_none` | `warning` with the result `warn`, not `unknown`, stating that the backend could not be determined and that isolation and port publishing cannot be relied on. The operation continues. |

### NET-033 No changes to firewall rules
**Tier:** Core
`starshift` shall never add, change or remove firewall rules on a server, and never change the configuration of a firewall front end, kernel network settings of the server or the configuration of the Docker daemon. This holds for every command, `server setup` included: `starshift` detects and reports only. A finding may name a remedy, which whoever operates the server carries out; until then the same command reports the same finding.

### NET-034 Firewall front ends
**Tier:** Release 1
`starshift` shall detect whether UFW or firewalld is active on a server and report the finding `net.firewall_frontend`. It names the front end and the affected mappings with their bindings, and states that the rules of the front end do not apply to published ports, so that a port published on an address other than loopback is reachable although the front end denies it, and that rules which restrict published ports belong in the place the Engine reserves for them (the chain `DOCKER-USER` with the backend `iptables`). The `info` text names the ports of the ingress as published by design.

| Condition | Severity |
|---|---|
| A front end is active, and the operation or the current configuration has a mapping on the server whose bindings include an address other than loopback | `warning` |
| A front end is active and there is no such mapping | `info` |

### NET-035 Missing global IPv6 address
**Tier:** Release 1
On a server with IPv6 on which no interface outside Docker has a global unicast IPv6 address, `starshift` shall report the finding `net.ipv6_no_global_address`, `info`. It states that the ports of the ingress and the mappings with the exposure `public` are bound for IPv6 but cannot be reached over IPv6 from outside the server.

### NET-036 IPv6 default route from router advertisements
**Tier:** Core
`starshift` shall detect on each targeted server the hazard that the IPv6 default route was installed from a router advertisement while the setting `accept_ra` of its interface is 1; the values 0 and 2 are no hazard. The finding `net.ipv6_route_hazard` states the interface, the values of `accept_ra` and of IPv6 forwarding, and the two remedies, neither of which `starshift` applies: set `accept_ra` to 2 for the interface, or configure the default route statically. The option `--allow-ipv6-route-hazard` of `deploy`, `rollback` and `ingress setup` lowers the finding from `blocking` to a `warning` that names the option, for that invocation; it is accepted only on the command line, not in an alias ([13-hooks.md](13-hooks.md), HKS-027).
Why: a network with IPv6 switches IPv6 forwarding on; the kernel then removes such a route and takes no other from an advertisement, and an IPv6-only server becomes unreachable.

`deploy`, `rollback` and `ingress setup` make the check, because they are the operations that can create a network, on each targeted server. They make it in the preflight phase when the plan is known, before a confirmation and before an image is pulled. The networks that count are the default network, the ingress network of the project and environment, and the edge network of the ingress. A server is IPv6-only when it has no IPv4 default route. The address family of the connection is the one that the SSH server of the targeted server states; behind a jump server that is the family of the last hop. Where it states none, the finding is treated as for IPv6. A server that does not state its routes refuses the operation with exit class 4.

| Condition | Severity |
|---|---|
| The hazard exists, the operation would create a network on the server, and the server is IPv6-only or the SSH connection of the operation reaches it over IPv6 | `blocking` |
| The hazard exists in any other case | `warning` |

### NET-037 Summary of exposure
**Tier:** Release 1
`doctor --remote` shall print, per server, a summary of what the project and environment expose there, built from the state of the server and not from the configuration alone. A binding that does not match the configuration is the finding `net.binding_mismatch`, `warning`.

| Content of the summary |
|---|
| The firewall backend of the Engine, and active firewall front ends |
| Whether the server has IPv6, and its global addresses per address family |
| Every binding of the ingress container and of every service container of the project and environment, with protocol, port and address, as the Engine reports it |
| For each binding, whether it matches the configuration |

### NET-038 Reachability check from outside
**Tier:** Release 1
`doctor --reachability` shall test from the operator machine whether published TCP ports are reachable, by TCP connections that carry no data, with a time limit of `5s` per attempt; without the option no connection to a published port is opened. Before it probes, it shall read from each server the bindings of every container of any project and, where the server reveals them, the listening sockets outside Docker; it takes no lock and changes nothing. A probe tests an endpoint (one address, port and protocol) and is attributed to a mapping only through the bindings read. A result that differs from the expected one is the finding `net.reachability`, `warning`, which alone does not change the exit class ([14-operations.md](14-operations.md), OPR-023). The output shall state the vantage point (the operator machine, and the source address family of the probes) and that the result says nothing about reachability from other places, and shall end with the number of results of each kind.
Why: a connection without data cannot tell which listener answered, and a probe from the operator machine does not prove what other clients see.

| Target on a server | Exposure |
|---|---|
| The HTTP and HTTPS ports of the ingress over TCP, unless `ingress.publish` is `false` | That of its `bind` setting ([06-ingress.md](06-ingress.md), ING-010) |
| The metrics port of the ingress, when metrics are enabled | That of its own binding ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-031) |
| Every TCP mapping of the services that the configuration places on the server | Its `exposure` |

| Exposure | Addresses probed, per address family | Expected |
|---|---|---|
| `public`, or a list that contains `0.0.0.0` or `::` | The addresses of that family to which the address of the server in the inventory resolves on the operator machine; if there are none, the global addresses of the server of that family that are not private, unique local, link-local or loopback | `reachable` |
| `loopback` | The same addresses as for `public` | `unreachable`, unless another binding or a listening socket read from the server covers the endpoint |
| A list of specific addresses | The listed addresses of that family | `reachable` for an address that is not private, unique local, link-local or loopback; no expectation for the others, whose result is shown |

| Result | Reported when |
|---|---|
| `reachable` | The TCP connection was established. |
| `unreachable` | The attempt was refused or timed out. |
| `not verifiable`, with the reason; never counted as a pass | The operator machine has no connectivity for the address family; the server has no address of that family that can be probed from outside; the mapping uses UDP, which includes the UDP port of the ingress; or the mapping has the exposure `loopback` and the bindings of the server could not be read. |

| Situation | Treatment |
|---|---|
| An endpoint is covered by a binding other than the tested mapping | Expected `reachable`; shown once, attributed to that binding, and never counted against the tested mapping |
| An endpoint that is expected `reachable` is `unreachable` | `net.reachability` |
| An endpoint of a `loopback` mapping is `reachable`, and no binding and no listening socket read from the server covers it | `net.reachability`, stating that the endpoint answers, that the listener which answered cannot be identified, and which bindings the server reports for the port |

## 9. Several servers

### NET-039 No networking between servers
**Tier:** Core
`starshift` shall create no network that spans servers and provide no name resolution across servers: a service name resolves only to containers on the same server. A service on another server is reached at an address of that server, through a port it publishes there or a route of the ingress there; for a stateful service, which runs on one server, that is its published port with an exposure that fits the network between the servers, such as the address of a private interface. Every server with a service that has a route runs its own ingress, and `starshift` distributes no requests between servers.

### NET-040 Networking supplied from outside
**Tier:** Core
Load balancers, private networks, virtual private networks, name services and firewalls outside the servers remain under the control of whoever operates them: `starshift` shall work with them and shall not create, configure, contact or remove them, and manages no name records. A load balancer in front of several servers forwards to the ingress of each; [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-017, TLS-018) defines operation behind such a proxy. A private address of a server can be an address of a mapping (NET-018) or of the ingress ([06-ingress.md](06-ingress.md), ING-010). NET-030 and NET-031 take the subnets of such networks into account where the server is directly connected to them.

## 10. Findings

### NET-041 Index of network findings
**Tier:** Core
The checks of this document shall be reported as findings in the model of [14-operations.md](14-operations.md) (OPR-023), by the preflight phase of every operation that creates containers or networks, by `server check` and by `doctor --remote`. A `blocking` finding of the preflight phase ends the operation with exit class 4 before anything on a server changes; where one arises later, the requirement that defines it states the exit class.

| Finding | Requirement | Severity |
|---|---|---|
| `name.collision` | NET-002; defined in [14-operations.md](14-operations.md) (OPR-025) | `blocking` |
| `net.ingress_network_not_internal` | NET-003 | `blocking` |
| `net.gateway_mode` | NET-003 | `blocking` |
| `net.ipv6_network_mismatch` | NET-003, NET-029 | `warning` |
| `net.network_options_differ` | NET-003 | `warning` |
| `net.ingress_forwarding` | NET-006 | `warning` |
| `net.upstream_name_collision` | NET-012 | `blocking` |
| `net.port_in_use` | NET-020 | `blocking` |
| `net.address_not_assigned` | NET-020, NET-027 | `blocking` |
| `net.binding_mismatch` | NET-022, NET-029, NET-037 | `blocking` during an operation; `warning` in `doctor` |
| `net.external_network_missing` | NET-024 | `blocking` |
| `net.external_network_unsupported` | NET-024 | `blocking` |
| `net.external_network_reserved` | NET-024 | `blocking` |
| `net.ipv6_kernel_disabled` | NET-027 | `info` |
| `net.ipv6_loopback_unavailable` | NET-027 | `info` |
| `net.pool_exhausted` | NET-030 | `blocking` |
| `net.pool_low` | NET-030 | `warning` |
| `net.route_overlap` | NET-031 | `warning`; `blocking` in the prepare phase |
| `net.pool_route_overlap` | NET-031 | `info` |
| `net.firewall_backend_experimental` | NET-032 | `warning` |
| `net.firewall_backend_none` | NET-032 | `blocking` or `warning` |
| `net.firewall_frontend` | NET-034 | `warning` or `info` |
| `net.ipv6_no_global_address` | NET-035 | `info` |
| `net.ipv6_route_hazard` | NET-036 | `blocking` or `warning` |
| `net.reachability` | NET-038 | `warning` |
