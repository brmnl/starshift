# 07. TLS and request handling

This document defines how the ingress terminates TLS and handles requests: TLS modes and certificates, redirects, forwarded headers, access control, timeouts, limits, buffering, access logs, metrics, and `ingress hash-password`. The ingress itself, routing, the other keys under `ingress` and `routes`, how settings of the shared ingress take effect and the other `ingress` commands are in [06-ingress.md](06-ingress.md); secrets in [12-secrets.md](12-secrets.md); the model of findings in [14-operations.md](14-operations.md).

## 1. TLS modes and certificates

### TLS-001 The `tls` key of a route
**Tier:** Core

Each route shall have one TLS mode, set with the route key `tls` as a string, a boolean or a map. An invalid value makes the configuration invalid (exit class 3); the message names the service, the route and the key. Protocol versions and cipher suites are the defaults of the ingress.

| Mode | Meaning |
|---|---|
| `auto` | The default. The ingress obtains and renews a publicly trusted certificate for each host name (TLS-003). |
| `internal` | The ingress issues the certificate from a certificate authority that it runs on the server (TLS-012). |
| `files` | The ingress serves a certificate and a private key supplied through secrets (TLS-009). |
| `off` | The host name is served over HTTP only (TLS-013). |

| Form | Type | Allowed values |
|---|---|---|
| `tls: <mode>` | string | `auto`, `internal`, `"off"`. `files` alone is invalid. `off` is written in quotes; without them it is refused as in every string field ([01-configuration.md](01-configuration.md), CFG-007). |
| `tls: false` | boolean | `false` means `off`. `true` is invalid. |
| `tls.mode` | string, required in the map | `auto`, `internal`, `files`, `"off"` |
| `tls.certificate`, `tls.key` | secret reference ([12-secrets.md](12-secrets.md), SCT-009) | Both required with `files`, not allowed otherwise |

```yaml
routes:
  - hosts: [shop.example.com]
    tls:
      mode: files
      certificate: { secret: shop_cert }
      key: { secret: shop_key }
```

### TLS-002 Settings of a host name and settings of a route
**Tier:** Core

The route keys `tls`, `redirect_to_https`, `client_certificates` and `access_log` shall apply to a host name as a whole, whichever route receives the request; `basic_auth`, `allow_ips`, `timeouts`, `max_body_size` and `buffering` apply to the requests of their route. A route with several host names applies its settings of the host name to each of them. Where several routes of a project and environment name the same host name, the table applies.

Why: TLS is negotiated before the path of a request is known.

| A setting of the host name is set on | Result |
|---|---|
| None of the routes | Its default |
| One of the routes | It applies to all of them |
| Several routes, with the same value | That value |
| Several routes, with different values | Invalid configuration (exit class 3); the message names the host name and the routes |

A changed setting of a host name shall take effect for all routes of that host name on a server at once, with the first change of the ingress configuration ([06-ingress.md](06-ingress.md), ING-016) that the deployment makes there for a route of the host name. In a deployment that is limited to services ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-026), the table is applied to the routes of the selected services as configured together with the routes that the other services keep. Where this gives a host name different values of a setting, the deployment is refused in the preflight phase with `tls.host_setting_conflict` (`blocking`, exit class 4); the finding names the host name, the setting and the services. A route that a service keeps counts with the value that is in effect for it, whether a route set the value or it is the default, because the ingress configuration on the server holds the value only.

### TLS-003 Automatic certificates
**Tier:** Core

With `tls: auto` the ingress shall obtain a certificate for each host name of the route, serve it and renew it before it expires, without a command of `starshift`. Issuance runs in the background, is tried again with increasing pauses after a failure, and delays neither the start of the ingress nor a change of its configuration. Unless TLS-004 or TLS-008 changes it, the certificate authority is Let's Encrypt and a host name is validated by the HTTP challenge on port 80 or the TLS-ALPN challenge on port 443, so at least one of these ports of the public address shall reach the ingress. Certificates, their private keys and the account key are stored in the volume `starshift-ingress-data`.

| Condition | Result |
|---|---|
| `tls: auto`, set or by default, for `localhost` or a name that ends with `.localhost`, `.local`, `.internal` or `.home.arpa` | Invalid configuration (exit class 3). The message names the host name and the modes `internal`, `files` and `off` as the choices. |
| A host name that is an IP address, with any mode other than `"off"`, the default included | Invalid configuration (exit class 3). The message states that an IP address is served over HTTP only ([06-ingress.md](06-ingress.md), ING-021). |

An HTTPS request to an IP address is answered by no service ([18-deferred-and-excluded.md](18-deferred-and-excluded.md)).

### TLS-004 Issuer settings
**Tier:** Release 1

The key `ingress.acme` shall set the certificate authority for every route with `tls: auto` on the server. It is a setting of the shared ingress ([06-ingress.md](06-ingress.md), ING-010, ING-011), so a project cannot choose its own certificate authority on a shared server. An invalid value makes the configuration invalid (exit class 3).

| Key | Type | Default | Allowed values and effect |
|---|---|---|---|
| `ingress.acme.email` | string | none | An email address, given to the certificate authority as the account contact. Only with an email address is ZeroSSL used as a second certificate authority. |
| `ingress.acme.ca` | string | The production directory of Let's Encrypt | The `https` URL of an ACME directory, for example a staging directory or a private certificate authority |
| `ingress.acme.ca_root` | string | none | Path ([01-configuration.md](01-configuration.md), CFG-038) of a PEM file with the root certificate to trust when talking to `ca`. It also names the root of the certificates that `ca` issues: the certificate check after an activation (TLS-005) trusts it as well. Allowed only together with `ca`. |
| `ingress.acme.dns` | map | none | DNS validation (TLS-008) |

The file of `ca_root` is read on the operator machine at every run of `ingress setup` ([06-ingress.md](06-ingress.md), ING-041) and delivered as in TLS-011, so changed content under an unchanged path is applied by that run.

### TLS-005 First deployment while a certificate is pending
**Tier:** Core

The presence of a certificate shall never be a condition for a traffic switch, and a missing certificate shall never fail or revert a deployment. After a change of the ingress configuration that adds a host name with `tls: auto`, `starshift` shall wait up to `60s` until the ingress holds, for every added host name, a certificate whose validity period includes the current time. This is determined on the server, not by a connection from the operator machine: a process in the ingress container makes one TLS handshake with the HTTPS port of the ingress for the host name and verifies the certificate that it presents against the root certificates of the ingress image and, where `ingress.acme.ca_root` is set (TLS-004), the root certificate of that file. A certificate counts as held when it names the host name, its validity period includes the current time and its chain leads to one of these roots.

| After the wait | Result |
|---|---|
| Every certificate is present | The deployment continues without a remark. |
| A certificate is still pending | The deployment continues and ends as it otherwise would; the exit class is not affected. `tls.certificate_pending` (`warning`) names the host name, quotes at most 3 of the most recent issuance errors for it from the log of the ingress, and gives the result of a TCP connection from the operator machine to ports 80 and 443 of each address the name resolves to, limited to `5s` each. The result is `connected`, `refused`, `no answer within 5s` or the error of the operator machine. Where the name has no record, or cannot be resolved, the warning states that instead. |

While a certificate is pending, a TLS handshake for the host name fails and HTTP requests are redirected to HTTPS. Issuance continues in the background; a change of the ingress configuration, by any project, interrupts a certificate request in progress, which then starts again.

### TLS-006 Preflight checks for DNS and ports
**Tier:** Core

In the preflight phase of a deployment, for every host name with `tls: auto` for which the server holds no certificate yet, `starshift` shall resolve the name on the operator machine and compare the result with the address of the server in the inventory and the addresses assigned to its interfaces. The findings below are warnings and never block. Whether the ports can be reached from outside is tested by `doctor --reachability` ([11-networking.md](11-networking.md), NET-038).

The address of the inventory is the key `host` of the server: an IP address, or a name that is resolved on the operator machine in the same way. An address of a loopback interface is not an address of the server here, because every machine has it. A server that does not state the addresses of its interfaces is compared with the address of the inventory alone, and a finding says so. Each name is resolved once per command, as a complete name without the search domains of the operator machine, within `5s`. On a server without an ingress every host name with `tls: auto` has no certificate yet.

Why: a server can be behind address translation or another proxy, where the comparison does not apply.

| Observation | Finding |
|---|---|
| The name has neither an A nor an AAAA record | `tls.dns_no_record` |
| The name could not be resolved on the operator machine, for example because no name server answered, or no address of the server is known | `tls.dns_unresolved`. It states the cause. Nothing is stated about the records of the name. |
| No record of the name points to an address of the server | `tls.dns_mismatch` |
| An A record points to the server and an AAAA record to an address that is not one of the server's | `tls.dns_stale_aaaa`. It shows both records and states that the default certificate authority validates over IPv6 when an AAAA record exists and falls back to IPv4 only on a timeout. |
| The ingress does not publish ports 80 and 443 on a public address: `ingress.publish` is `false`, `ingress.bind` is `loopback`, or `ingress.http_port` or `ingress.https_port` differs from the default | `tls.challenge_ports`. It states that port 80 or 443 of the public address must be forwarded to the ingress. It is not reported while DNS validation is in effect on the server (TLS-008). |

### TLS-007 A host name served by several servers
**Tier:** Core

A route with `tls: auto` for a host name whose services are placed on more than one server of the environment shall make the configuration invalid (exit class 3), unless `ingress.acme.dns` is declared (TLS-008). The message names the host name, the servers and the three arrangements below. `tls: internal` is accepted as well; each server then has its own certificate authority. `starshift` shares no certificate storage between servers and copies no certificate that the ingress obtained from one server to another.

Why: with the HTTP and TLS-ALPN challenges the validation request reaches a server that did not start it, so issuance mostly fails and uses up the limits of the certificate authority.

| Arrangement | Configuration |
|---|---|
| TLS ends at a load balancer in front of the servers | `tls: "off"` on the route, with `ingress.trusted_proxies` (TLS-017, TLS-018) |
| Supplied certificates | `tls` with `mode: files` (TLS-009); the same pair is delivered to every server |
| DNS validation | `tls: auto` with `ingress.acme.dns` (TLS-008); each server obtains its own certificate |

### TLS-008 DNS validation with an operator-supplied image
**Tier:** Release 1

DNS validation shall need an operator-supplied ingress image that contains the module of the DNS provider ([06-ingress.md](06-ingress.md), ING-003) and the key `ingress.acme.dns`, a setting of the shared ingress. While it is in effect on a server, every `tls: auto` host name there is validated through DNS and by no other challenge, also a host name with client certificates (TLS-022), ports 80 and 443 need not be reachable from the certificate authority, and `tls.challenge_ports` is not reported.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `ingress.acme.dns.provider` | string | none, required | `[a-z0-9_]{1,64}`. The ingress image shall contain the Caddy module `dns.providers.<provider>`. |
| `ingress.acme.dns.arguments` | list | empty | 0 to 8 values, written after the provider name |
| `ingress.acme.dns.options` | map | empty | 0 to 16 entries, written as the sub-directives of the provider. A name matches `[a-z][a-z0-9_]{0,63}`. |

A value in `arguments` or `options` is a string of printable characters without a line break, `{`, `}`, a backslash, a double quote or a backquote, or a secret reference `{ secret: <name> }`.

| Value | Handling |
|---|---|
| String | Written into the ingress configuration as it is |
| Secret reference | Resolved at every run of `ingress setup` and delivered as a file (TLS-011), so a value replaced at its source is applied by the next run. The ingress configuration never holds the value: in its place stands the file placeholder of Caddy, `{file.<path>}`, which reads the delivered file whenever it is evaluated. A supported provider module shall evaluate placeholders in that argument or option, so that it reads the credential from the delivered file. |

`starshift` interprets nothing of the provider's settings. A configuration that the ingress refuses fails the command with nothing changed. One that it accepts can still fail when a certificate is requested, for example with a module that does not read the credential from the file; this shows as `tls.certificate_pending` (TLS-005).

| Check | Made by | Result when it fails |
|---|---|---|
| The image contains the module | The checks of an ingress image ([06-ingress.md](06-ingress.md), ING-003) | `ing.image_incompatible`, `blocking` |
| DNS validation is in effect on every server that serves a `tls: auto` host name served by several servers. For a server on which no ingress is installed, the check uses the settings with which the deployment creates it ([06-ingress.md](06-ingress.md), ING-012). | The preflight phase of a deployment | `tls.dns_validation_missing` (`blocking`), naming the server and `ingress setup`; exit class 4 |
| Such a host name is served by at most 5 servers | Validation of the configuration | `tls.many_servers` (`warning`): the default certificate authority issues at most 5 certificates per week for an identical set of names, and each server needs its own |

### TLS-009 Supplied certificates
**Tier:** Release 1

With `mode: files` the ingress shall serve the certificate and the private key that the two secret references name, and shall obtain no certificate for the host names of the route. `certificate` holds the certificate of the host name followed by any intermediate certificates, in PEM form; `key` holds the private key in PEM form, not encrypted. After the secrets are resolved and before anything on a server changes, `starshift` shall make the checks below on the operator machine; a finding names the route, the failed check, the names in the certificate and its expiry, and never shows key material. The pair is delivered to every server that serves the host name (TLS-011); renewing it is the task of whoever supplies it.

| Check | Result when it fails |
|---|---|
| Both values are well-formed PEM, and the key is not encrypted | `tls.certificate_invalid`, `blocking` |
| The private key belongs to the first certificate | `tls.certificate_invalid`, `blocking` |
| The current time lies within the validity period of the first certificate | `tls.certificate_invalid`, `blocking` |
| The names of the certificate cover every host name of the routes that use the pair; a wildcard name covers one label | `tls.certificate_invalid`, `blocking` |
| The certificate expires in more than 30 days | `tls.certificate_expiring`, `warning` |

### TLS-010 Rotation and state of certificates
**Tier:** Release 1

A changed pair shall be applied by `deploy`, for the routes of the release, with the first change of the ingress configuration that it makes on each server, and by `ingress setup --certificates` without a deployment ([06-ingress.md](06-ingress.md), ING-041). A pair that fails a check of TLS-009, or that the ingress rejects, never replaces a working one, and `starshift` never renews or replaces a supplied certificate by itself. `ingress status` (ING-040) shall show the certificate state of every host name of the project and environment.

| State | Meaning | Shown with it |
|---|---|---|
| `issued` | `auto`, a certificate is present | Issuer, expiry |
| `pending` | `auto`, no certificate is present | The most recent issuance errors |
| `supplied` | `files` | Names, expiry, identifier of the delivered pair |
| `internal` | `internal` | Expiry of the root certificate |
| `none` | `off` | Nothing |

In `ingress status` and `doctor` ([14-operations.md](14-operations.md), OPR-023), a supplied certificate that expires within 30 days is `tls.certificate_expiring` (`warning`), and one that has expired is `tls.certificate_expired` (`blocking`, exit class 7).

### TLS-011 Files delivered to the ingress
**Tier:** Release 1

Supplied certificates and keys, password hashes, certificate authority certificates for client certificates, the root certificate of a private ACME server and the secret values of a DNS provider shall be delivered as files into the volume `starshift-ingress-data`, below `/data/starshift/`, in a directory of the project and environment or, for settings of the shared ingress, of the server. Their content shall appear in no file of the ingress configuration, no record, no command line on the server, and neither in the audit log nor in the output of `starshift`. The volume holds private keys and other sensitive values in plain form, so its backups need the same protection as the keys. Delivery, comparison and removal: [ingress.md](../design/ingress.md), section 6.

| Property of a delivered file | Value |
|---|---|
| Owner and mode | User and group of the ingress container; `0400` |
| Path | Contains a random identifier of 12 hexadecimal digits and no hash of any content. No digest of a secret value is stored or shown ([12-secrets.md](12-secrets.md), SCT-023). |
| Change | Never. Unchanged content keeps its file and causes no change of the ingress configuration; changed content becomes a new file under a new identifier. |
| Removal | After the next successful change of the ingress configuration on the server, once neither the active generation of the ingress configuration nor a kept one names the file ([06-ingress.md](06-ingress.md), ING-014). This holds also for the files of a removed project and environment and of an interrupted command. |

### TLS-012 Internal certificate authority
**Tier:** Release 1

With `tls: internal` the ingress shall issue the certificate from a certificate authority that it creates and keeps in the volume `starshift-ingress-data`, shall contact no external service for it, and shall install the root certificate into no trust store. `ingress status --internal-ca` prints the root certificate of each selected server and never a private key; on a server where no route uses the mode no such authority exists, and the command ends with exit class 4 ([06-ingress.md](06-ingress.md), ING-040).

| Property | Value |
|---|---|
| Scope | One certificate authority per server; a host name served by several servers presents certificates of different authorities |
| Validity | Root certificate 10 years, intermediate certificate 7 days, certificate of a host name 12 hours; the ingress renews them |
| Trust | Clients do not trust the authority until its root certificate has been given to them; distributing it is outside `starshift` |
| Loss of the volume | A new authority with a new root certificate is created |

### TLS-013 Routes without TLS
**Tier:** Core

With `tls: "off"` the ingress shall serve the host name on the HTTP port only: it holds and obtains no certificate for the name and does not redirect, and a TLS connection for the name is handled as for an unknown host name ([06-ingress.md](06-ingress.md), ING-026). In the preflight phase `starshift` shall report `tls.plain_http` (`warning`) for each route with `tls: "off"` on a server whose ingress can be reached directly. The ingress counts as not reachable directly only in the two cases below; `ingress.trusted_proxies` does not suppress the finding.

Why: `ingress.trusted_proxies` decides whose forwarded headers are believed, not who can connect; a client can still send a plain request to a publicly bound ingress.

| Not reachable directly when | Value |
|---|---|
| The HTTP and HTTPS ports are not published | `ingress.publish: false` |
| The ports are bound to private addresses only | `ingress.bind` is `loopback`, or a list of only loopback addresses, private IPv4 addresses, unique local IPv6 addresses and link-local addresses |

## 2. Redirects and proxies in front of the ingress

### TLS-014 Redirect from HTTP to HTTPS
**Tier:** Core

For a host name with a TLS mode other than `off`, the ingress shall answer every request on the HTTP port with status 308 and a location with the same host name, path and query over HTTPS, unless `redirect_to_https` is `false`; the location contains the port when `ingress.https_port` is not 443. A redirect exists for exactly the configured host names: a request for an unknown host name is never redirected ([06-ingress.md](06-ingress.md), ING-026).

Why, for the refusal with client certificates: the HTTP port has no TLS handshake and would serve the routes to clients that present no certificate.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `redirect_to_https` | boolean | `true` | `true`; `false` serves the routes of the host name over HTTP as well as over HTTPS. A setting of the host name (TLS-002). |

| Combination | Result |
|---|---|
| `redirect_to_https`, with either value, on a route with `tls: "off"` | Invalid configuration (exit class 3): there is nothing to redirect to |
| `redirect_to_https: false` in effect on a host name that has `client_certificates`, also when the two keys are set on different routes of the host name | Invalid configuration (exit class 3); the message names the host name and the routes that set each key |

### TLS-015 Certificate challenges come first
**Tier:** Core

A challenge request of a certificate authority for a host name with `tls: auto` shall be answered although HTTP requests for the host name are redirected, although its routes have access control (section 3), although the service of the route is in maintenance mode ([06-ingress.md](06-ingress.md), ING-037), and although other host names are answered with 421. Each of the four cases is tested against an ACME test server.

### TLS-016 Forwarded headers
**Tier:** Core

When the ingress forwards a request to a service, it shall set the headers below itself and forward the `Host` header unchanged. By default no proxy is trusted: values of these headers that arrive with a request are discarded and replaced, and the address of the client is the address of the peer of the connection, so a client cannot make a service believe another address or scheme.

| Header | Value |
|---|---|
| `X-Forwarded-For` | The address of the client, IPv4 or IPv6 |
| `X-Forwarded-Proto` | `http` or `https`, as the client connected |
| `X-Forwarded-Host` | The host name sent by the client |

### TLS-017 Operation behind another proxy or load balancer
**Tier:** Release 1

The ingress shall work behind a proxy or load balancer through the settings below, of which `ingress.bind`, `ingress.publish`, `ingress.http_port`, `ingress.https_port` and `ingress.http3` are defined in [06-ingress.md](06-ingress.md) (ING-010); no separate mode exists. With `tls: "off"` the ingress does not redirect to HTTPS, which is the task of the proxy in front. `ingress.trusted_proxies` keeps no client away from the ingress: where requests shall arrive only through the proxy, `ingress.bind`, `ingress.publish` or a firewall outside `starshift` restricts access, and until then `tls.plain_http` and `tls.auth_plain_http` are reported. Where a load balancer forwards only TCP, `ingress.http3` should be `false`.

| Arrangement | Settings |
|---|---|
| A load balancer on another machine terminates TLS and forwards HTTP to the servers | Routes with `tls: "off"`. `ingress.trusted_proxies` with the addresses of the load balancer. `ingress.bind` with the private address of each server, where one exists. `ingress.health_host` for the health check of the load balancer ([06-ingress.md](06-ingress.md), ING-028). |
| A load balancer forwards TCP without terminating TLS | Routes with `mode: files`, or with `tls: auto` on a single server or with DNS validation. No trusted proxies: the ingress sees the connection as it arrives. |
| A proxy in a container on the same server | `ingress.publish: false`. The proxy is attached to the network `starshift-edge` and reaches the ingress as `starshift-ingress`. Routes with `tls: "off"`. `ingress.trusted_proxies` with the subnets of that network. |
| A proxy installed on the server outside Docker | `ingress.bind: loopback`, with `ingress.http_port` and `ingress.https_port` set to ports that the proxy does not use. Routes with `tls: "off"`. `ingress.trusted_proxies` with the address from which the connections of the proxy arrive at the ingress. |

### TLS-018 Trusted proxies
**Tier:** Release 1

The key `ingress.trusted_proxies`, a setting of the shared ingress ([06-ingress.md](06-ingress.md), ING-010), shall name the proxies whose forwarded headers the ingress believes. When the peer of a connection is in the list, the values of `X-Forwarded-For`, `X-Forwarded-Proto` and `X-Forwarded-Host` that arrive with the request are kept, the address of the peer is added to `X-Forwarded-For`, and the address of the client is the right-most address in `X-Forwarded-For` that is not itself in the list. When the peer is not in the list, TLS-016 applies unchanged. The address of the client determined in this way is the one that `allow_ips` uses (TLS-021) and that the access log shows (TLS-028).

Why: a reading that takes the left-most address can be forged and is not offered.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `ingress.trusted_proxies` | list of strings | empty | 0 to 64 IP addresses or address ranges in prefix notation. A range with the prefix length 0 is invalid, so no setting trusts every peer. An invalid entry makes the configuration invalid (exit class 3), and the message names it. |

## 3. Access control

### TLS-019 Basic authentication
**Tier:** Release 1

The route key `basic_auth` shall protect a route with HTTP basic authentication: a request without valid credentials is answered with status 401 and the header `WWW-Authenticate: Basic realm="restricted"`. Only hashes are accepted, each through a secret reference; all entries of one route shall use the same kind of hash, and `starshift` never accepts, stores or transmits a password. Hashes are delivered as files (TLS-011) and do not appear in the ingress configuration. Where recorded routes are restored ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-040), the record names the secret and its value is resolved at that time ([12-secrets.md](12-secrets.md), SCT-026). The hash is verified on every request and failed attempts are not limited.

Why (`tls.hash_cost`): a hash of high cost takes considerable processor time for every request in the shared ingress.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `basic_auth` | list of maps | none | 1 to 64 entries |
| `basic_auth[].user` | string | none, required | 1 to 64 printable characters without `:`, spaces or line breaks; unique within the list |
| `basic_auth[].password_hash` | secret reference ([12-secrets.md](12-secrets.md), SCT-009) | none, required | The value of the secret is a bcrypt hash (starting with `$2a$`, `$2b$` or `$2y$`) or an argon2id hash (starting with `$argon2id$`) |

| Condition | Result |
|---|---|
| `password_hash` is a string, whether a hash or a password, and not a secret reference | Invalid configuration (exit class 3); the message states that a secret reference to a hash is required and names `ingress hash-password` |
| The value of the secret is not a hash of one of the two kinds | `tls.hash_invalid`, `blocking`; it names the route and the user and does not show the value |
| The entries of one route mix bcrypt and argon2id | `tls.hash_invalid`, `blocking` |
| A bcrypt hash has a cost above 12 | `tls.hash_cost`, `warning`. The recommended cost is 10. |
| The host name has `redirect_to_https: false`, or has `tls: "off"` on a server whose ingress can be reached directly (TLS-013) | `tls.auth_plain_http`, `warning`: the password travels in plain form. `ingress.trusted_proxies` does not suppress it. |

### TLS-020 `starshift ingress hash-password`
**Tier:** Release 1

`starshift ingress hash-password [--algorithm <name>]` shall print a password hash for `basic_auth` and a line break on standard output, and nothing else. It runs on the operator machine only: it reads no configuration, contacts no server, resolves no secret and runs no hook. On a terminal it asks for the password twice without showing it; without a terminal it reads the password from standard input up to the first line break. The password is written to no log file and not to the audit log. `starshift` stores the hash nowhere: the user places it in a secret source ([12-secrets.md](12-secrets.md), SCT-001), and `password_hash` refers to that secret (TLS-019).

| Option | Value | Default | Effect |
|---|---|---|---|
| `--algorithm <name>` | `bcrypt` or `argon2id` | `bcrypt` | The kind of hash. A bcrypt hash has cost 10. |

| Outcome | Exit class |
|---|---|
| A hash was printed | 0 |
| The password is empty, the two entries differ, or the algorithm name is unknown; nothing is printed on standard output | 2 |

### TLS-021 Address allow-lists
**Tier:** Release 1

The route key `allow_ips` shall limit a route to clients at the listed addresses: a request whose client address is not in the list is answered with status 403. The client address is the address of the peer of the connection, or the address determined from forwarded headers when the peer is a trusted proxy (TLS-018). A client that connects over IPv6 is matched by its IPv6 address, so a list that is meant to admit a network names its ranges of both address families.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `allow_ips` | list of strings | none: every address | 1 to 256 IP addresses or address ranges in prefix notation, IPv4 and IPv6. An empty list or an invalid entry makes the configuration invalid (exit class 3). |

### TLS-022 Client certificates
**Tier:** Release 1

The key `client_certificates`, a setting of the host name (TLS-002), shall make the ingress require in the TLS handshake a client certificate that one of the listed certificate authorities issued; a client without one does not complete the handshake, and no weaker mode exists. The file is read on the operator machine, shall be well-formed PEM with at least one certificate (otherwise exit class 3) and is delivered as in TLS-011. The `Host` header of a request shall name the host name of the TLS connection; otherwise the answer is 421 ([06-ingress.md](06-ingress.md), ING-026).

Why: a client admitted for one host name cannot reach another through it. The TLS-ALPN challenge is itself a TLS handshake and is not relied on where a handshake requires a client certificate.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `client_certificates.ca` | string | none, required | Path ([01-configuration.md](01-configuration.md), CFG-038) of a PEM file with one or more certificate authority certificates |

| Combination | Result |
|---|---|
| With `tls: "off"` | Invalid configuration (exit class 3) |
| With `redirect_to_https: false` in effect on the host name | Invalid configuration (exit class 3, TLS-014). HTTP requests for the host name are always answered with the redirect and never reach a service. |
| With `tls: auto`, and DNS validation in effect on the server (TLS-008) | The DNS challenge takes precedence and is used, as for every other host name of the server |
| With `tls: auto`, without DNS validation | Only the HTTP challenge is used. Port 80 has to reach the ingress, and `tls.challenge_ports` applies when it does not. |

### TLS-023 Order of evaluation
**Tier:** Release 1

For a request, the ingress shall apply the settings in the order below and stop at the first that produces an answer. Credentials are therefore never asked for over HTTP on a host name that redirects to HTTPS, and an address that is not allowed is refused before a password hash is computed. Readiness probes do not pass through routes, and the health-check host name has no access control ([06-ingress.md](06-ingress.md), ING-031, ING-028).

| Order | Setting | Answer |
|---|---|---|
| 1 | A certificate challenge (TLS-015) | The answer to the challenge |
| 2 | The TLS handshake, including `client_certificates` | A failed handshake |
| 3 | An unknown host name, or a `Host` header that differs from the TLS server name | 421 |
| 4 | An HTTP request for a host name with a redirect | 308 |
| 5 | Selection of the route by path; no route | 404 |
| 6 | A route whose service is in maintenance mode, stopped on purpose or being replaced ([06-ingress.md](06-ingress.md), ING-024) | 503 |
| 7 | `allow_ips` | 403 |
| 8 | `basic_auth` | 401 |
| 9 | `max_body_size`, the snippets of the route ([06-ingress.md](06-ingress.md), ING-013), then the admission of the request to the current container of the service (ING-049) and the forwarding to it | 413, or the answer of the service |

## 4. Timeouts, limits and buffering

### TLS-024 Timeouts and limits for clients
**Tier:** Core

Timeouts for client connections and the limit on the request header shall be settings of the shared ingress ([06-ingress.md](06-ingress.md), ING-010) with the keys below. The defaults are written into the ingress configuration explicitly, so that another version of the ingress does not change them. No limit exists on the total duration of a request or a response: the two idle limits end a transfer that has stalled, not a response stream on which the service sends nothing for a time, and not an open WebSocket connection.

| Key | Type | Default | Allowed values | Effect |
|---|---|---|---|---|
| `ingress.timeouts.read_header` | duration | `1m` | `0s` to `1h`; `0s` turns the limit off | Longest time to receive the header of a request |
| `ingress.timeouts.read_body_idle` | duration | `1m` | As above | Longest pause in which a client that is sending a request body sends nothing |
| `ingress.timeouts.write_idle` | duration | `1m` | As above | Longest pause in which a client accepts nothing of a response that is being written to it |
| `ingress.timeouts.idle` | duration | `5m` | As above | Longest time a connection without a request in progress is kept open |
| `ingress.max_header_size` | size | `16 KiB` | `1 KiB` to `1 MiB` | Largest request header |

An invalid value makes the configuration invalid (exit class 3).

An ingress that was created before these settings were applied gets the defaults with the next change of its configuration, which is a reload ([06-ingress.md](06-ingress.md), ING-016) like the one of an added route. Its behaviour does not change: the defaults are the values that its version of the ingress uses on its own.

### TLS-025 Timeouts towards the service
**Tier:** Core

The route key `timeouts` shall set how long the ingress waits for the service. By default it waits for a response without limit; a service that must not keep clients waiting sets `response_header`. That limit ends when the service starts to answer, so it cuts no download, server-sent event stream or WebSocket connection. An invalid value makes the configuration invalid (exit class 3).

| Key | Type | Default | Allowed values | Effect |
|---|---|---|---|---|
| `timeouts.connect` | duration | `3s` | `100ms` to `1m` | Longest time for one attempt to open a connection to the container. New attempts begin for `5s` ([06-ingress.md](06-ingress.md), ING-023); an attempt that has begun lasts up to this timeout, so the answer 502 can come later than `5s`. |
| `timeouts.response_header` | duration | `0s`: no limit | `0s` to `24h` | Longest time between the end of sending the request and the start of the response. When it passes, the answer is 504. |

### TLS-026 Limit on the size of a request body
**Tier:** Release 1

When a route sets `max_body_size`, the ingress shall refuse a request with a larger body with status 413: a request that declares a larger body before the body is read, a body of unknown length when it reaches the limit. The size of responses is not limited.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `max_body_size` | size | none: no limit | `1 KiB` or more |

### TLS-027 Buffering
**Tier:** Release 1

By default the ingress shall buffer nothing: a request body is forwarded to the service as it arrives, and a response to the client as the service sends it. The route key `buffering` turns buffering on for a route; buffers are held in the memory of the shared ingress for every request in progress on the route. A route that carries server-sent events or other streams shall not set `buffering.response`, which delays them; `starshift` does not check this. A request whose body is still being buffered at a traffic switch can fail ([06-ingress.md](06-ingress.md), ING-035, limit 2). An invalid value makes the configuration invalid (exit class 3).

| Key | Type | Default | Allowed values | Effect |
|---|---|---|---|---|
| `buffering.request` | size | none: off | `1 KiB` or more | The ingress reads up to this much of a request body into memory before it opens the request to the service; the rest of a larger body is forwarded as it arrives. This protects a service with few workers from clients that send slowly. |
| `buffering.response` | size | none: off | `1 KiB` or more | The ingress reads up to this much of a response body into memory before it starts to send the response to the client |

## 5. Access logs and metrics

### TLS-028 Access logs
**Tier:** Core

The ingress shall write one access log entry for every request to a configured host name, and none for a request to an unknown host name. An entry is one JSON object on one line, written to the standard error stream of the ingress container together with the messages of the ingress itself, and read with `ingress logs` ([06-ingress.md](06-ingress.md), ING-045) or with the tools of the Docker Engine. An entry contains the fields below.

| Key | Level | Type | Default | Effect |
|---|---|---|---|---|
| `ingress.access_log` | Setting of the shared ingress | boolean | `true` | `false` turns access logging off for every project on the server; the messages of the ingress itself are still written |
| `access_log` | Setting of the host name (route key) | boolean or map | `true` | `false` turns it off for the host name; a map sets the options of TLS-029 |

| Fields of an entry |
|---|
| Time; host name; method; path and query; protocol; status; size of the response; duration |
| Address of the peer and address of the client (TLS-018); TLS version, where TLS was used |
| `project`, `environment` and `service` of the route that received the request |

### TLS-029 Content of access log entries
**Tier:** Core

By default an access log entry shall contain no request header and no response header, the query, and the address of the client in full. The map form of the route key `access_log`, a setting of the host name (TLS-002), selects what is included. An invalid value makes the configuration invalid (exit class 3).

Why: credentials, cookies and tokens that travel in headers stay out of the log; a service that receives tokens in the query should set `redact_query`.

| Key | Type | Default | Allowed values and effect |
|---|---|---|---|
| `access_log.enabled` | boolean | `true` | `false` turns access logging off for the host name |
| `access_log.request_headers` | list of strings | empty | 0 to 32 names of request headers to include |
| `access_log.response_headers` | list of strings | empty | 0 to 32 names of response headers to include |
| `access_log.mask_client_address` | boolean | `false` | `true` writes every address field with the last 8 bits of an IPv4 address and the last 80 bits of an IPv6 address set to zero |
| `access_log.redact_query` | boolean | `false` | `true` writes the path without the query |

A header name consists of letters, digits and hyphens. `Authorization`, `Proxy-Authorization`, `Cookie` and `Set-Cookie` can never be included; naming one of them makes the configuration invalid (exit class 3), and the message names the header. An included header stands in an entry as the field `request_header.<name>` or `response_header.<name>`, with the value that the request carried or that the service sent in its response; a response that the ingress answers itself, such as 503 or 404, has no such field.

### TLS-030 Rotation of the ingress log
**Tier:** Core

The log of the ingress container shall be kept and rotated by the Docker Engine: the container is created with the log driver `local` and the two settings below, and rotated files are compressed. Both keys are settings of the shared ingress that take effect when the ingress container is created or replaced ([06-ingress.md](06-ingress.md), ING-010). `starshift` reads no log file directly. With the defaults the log takes at most about `100 MiB` on a server.

| Key | Type | Default | Allowed values | Effect |
|---|---|---|---|---|
| `ingress.log_max_size` | size | `20 MiB` | `1 MiB` to `1 GiB` | Size at which a log file is rotated |
| `ingress.log_max_files` | integer | 5 | 1 to 100 | Number of files kept |

### TLS-031 Metrics
**Tier:** Release 1

With `ingress.metrics.enabled: true` the ingress shall serve its metrics in the Prometheus text format at the path `/metrics` on a listener of its own, never on a host name of a route and never on the HTTP or HTTPS port. The listener answers only a peer in the network `starshift-edge`, which is how a request to a loopback binding of the server arrives, or in `allow`; every other request, also from a container of a project over its ingress network, receives 403. Metrics carry no label for the host name. The keys are settings of the shared ingress and take effect when the ingress container is replaced ([06-ingress.md](06-ingress.md), ING-010).

Why: without that label the number of series does not grow with the number of host names. The metrics describe the traffic of every project on the server, so whoever reads them learns the request rates and status codes of all.

| Key | Type | Default | Allowed values | Effect |
|---|---|---|---|---|
| `ingress.metrics.enabled` | boolean | `false` | `true`, `false` | Turns the metrics on |
| `ingress.metrics.port` | integer | 9180 | 1 to 65535, different from `ingress.http_port` and `ingress.https_port` | The port published on the server. Inside the container the listener always has port 9180. The port takes part in the collision checks for published ports ([11-networking.md](11-networking.md), NET-019, NET-020). |
| `ingress.metrics.bind` | string or list of strings | `loopback` | `loopback`, which binds what [11-networking.md](11-networking.md) (NET-027) states for that exposure, or a list of 1 to 16 addresses, each a loopback address, a private IPv4 address, a unique local IPv6 address or a link-local address. `public`, `0.0.0.0`, `::` and a public address make the configuration invalid (exit class 3). | The addresses of the server on which the port is published, independent of `ingress.publish` ([06-ingress.md](06-ingress.md), ING-005; [11-networking.md](11-networking.md), NET-009): with `publish: false` it is the only published port of the ingress container |
| `ingress.metrics.allow` | list of strings | empty | 0 to 32 IP addresses or address ranges in prefix notation | Peers outside the network `starshift-edge` that may read the metrics |

## 6. Findings of this document

### TLS-032 Findings of TLS and request handling
**Tier:** Core

The checks of this document shall be reported as findings ([14-operations.md](14-operations.md), OPR-023) with the identifiers and severities below; that document states how a severity acts on the exit class. A finding never contains a private key, a password hash or the value of a secret.

| Identifier | Severity | Reported by | Requirement |
|---|---|---|---|
| `tls.host_setting_conflict` | `blocking` | Preflight phase | TLS-002 |
| `tls.certificate_pending` | `warning` | A deployment, after the wait for certificates | TLS-005 |
| `tls.dns_no_record` | `warning` | Preflight phase | TLS-006 |
| `tls.dns_unresolved` | `warning` | Preflight phase | TLS-006 |
| `tls.dns_mismatch` | `warning` | Preflight phase | TLS-006 |
| `tls.dns_stale_aaaa` | `warning` | Preflight phase | TLS-006 |
| `tls.challenge_ports` | `warning` | Preflight phase | TLS-006, TLS-022 |
| `tls.dns_validation_missing` | `blocking` | Preflight phase | TLS-008 |
| `tls.many_servers` | `warning` | Validation of the configuration | TLS-008 |
| `tls.certificate_invalid` | `blocking` | Preflight phase, `ingress setup --certificates` | TLS-009 |
| `tls.certificate_expiring` | `warning` | Preflight phase, `ingress setup --certificates`, `ingress status`, `doctor` | TLS-009, TLS-010 |
| `tls.certificate_expired` | `blocking` | `ingress status`, `doctor` | TLS-010 |
| `tls.plain_http` | `warning` | Preflight phase | TLS-013 |
| `tls.hash_invalid` | `blocking` | Preflight phase | TLS-019 |
| `tls.hash_cost` | `warning` | Preflight phase | TLS-019 |
| `tls.auth_plain_http` | `warning` | Preflight phase | TLS-019 |
