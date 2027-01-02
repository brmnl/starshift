# Cases for 07. TLS and request handling

Test cases for the requirements of [07-tls-and-request-handling.md](../spec/07-tls-and-request-handling.md).

| Case | Requirement | Case in one sentence |
|---|---|---|
| TLS-001-1 | TLS-001 | A configuration with four routes (no `tls` key, `tls: internal`, the map form with `mode: files` and the declared secrets `shop_cert` and `shop_key`, `tls: "off"`): `config validate` ends with exit class 0. |
| TLS-001-2 | TLS-001 | `tls: files`, `tls: { mode: files, certificate: { secret: c } }`, `tls: { mode: auto, key: { secret: k } }`, `tls: strict` and `tls: true`: each ends `config validate` with exit class 3, and the message names the service, the route and the key. |
| TLS-001-3 | TLS-001 | `tls: false` on a route: `config show` shows the mode `off`. |
| TLS-001-4 | TLS-001 | `tls: off` written without quotes: `config validate` ends with exit class 3, and the message asks for the value to be quoted. |
| TLS-002-1 | TLS-002 | A route for `example.com` with `tls: internal` in service `web` and a route for `example.com` with `paths: [/api]` and no `tls` key in service `api`: after the deployment both routes are served with the internal certificate. |
| TLS-002-2 | TLS-002 | The same two routes with `tls: internal` on the first and `tls: "off"` on the second: `config validate` ends with exit class 3 and names `example.com` and both routes. |
| TLS-002-3 | TLS-002 | Services `web` and `api` deployed with routes for `example.com` that both set `tls: internal`, then both changed to the map form with `mode: files`: during `deploy`, from the first change of the ingress configuration for a route of `example.com` every request to `example.com` on either path is served with the supplied certificate, and none with the internal one. |
| TLS-002-4 | TLS-002 | The same changed configuration with `deploy --services web`: the preflight phase reports `tls.host_setting_conflict`, which names `example.com`, the setting `tls`, `web` and `api`; nothing changes on the server, and the command ends with exit class 4. |
| TLS-003-1 | TLS-003 | A route without a `tls` key for a public host name that resolves to the server, with ports 80 and 443 reachable: after the first deployment HTTPS requests for the host name succeed with a certificate that a standard client trusts. |
| TLS-003-2 | TLS-003 | An issued certificate close to its expiry and no command of `starshift`: the ingress renews the certificate, and requests are served without interruption. |
| TLS-003-3 | TLS-003 | A route with `hosts: [app.internal]` and no `tls` key: `config validate` ends with exit class 3, and the message suggests `tls: internal`. |
| TLS-003-4 | TLS-003 | A route with `hosts: ["192.0.2.10"]` and `tls: auto`, `tls: internal`, `mode: files` or no `tls` key: `config validate` ends with exit class 3, and the message names `tls: "off"` as the only choice. |
| TLS-003-5 | TLS-003 | A route with `hosts: ["192.0.2.10"]` and `tls: "off"` on a server that also has routes with certificates: a client that requests `https://192.0.2.10/` receives no response from any service. |
| TLS-004-1 | TLS-004 | `ingress.acme.ca` set to a staging directory and applied with `ingress setup`: the certificate served for a newly deployed host name is issued by the staging authority. |
| TLS-004-2 | TLS-004 | `ingress.acme.ca_root` without `ingress.acme.ca`, or `ingress.acme.ca: http://ca.example.com/dir`: `config validate` ends with exit class 3. |
| TLS-004-3 | TLS-004 | A private ACME test server with its own root certificate, named by `ca` and `ca_root`: the certificate of a deployed route with `tls: auto` is issued by the test server. |
| TLS-005-1 | TLS-005 | A new host name whose DNS record points to the server and an ACME test server that issues within `5s`: the deployment waits until the certificate is present, reports no finding and ends with exit class 0. |
| TLS-005-2 | TLS-005 | A new host name without a DNS record: the service is started and switched as usual, after `60s` `tls.certificate_pending` names the host name and quotes an issuance error, the command ends with exit class 0, the release record is `succeeded` and nothing was reverted. |
| TLS-005-3 | TLS-005 | A pending certificate and a DNS record that is corrected later, without a further command: the ingress obtains the certificate, and `ingress status` then shows the state `issued`. |
| TLS-005-4 | TLS-005 | A certificate that is pending after the wait, and a host name with an IPv4 and an IPv6 address, of which the first refuses port 443 and the second does not answer: `tls.certificate_pending` states the result for the ports 80 and 443 of each address, and the command ends with exit class 0. With a certificate that is present no connection is opened. |
| TLS-006-1 | TLS-006 | A host name with an A record for the server and an AAAA record for another machine: in the preflight phase of `deploy`, `tls.dns_stale_aaaa` shows both records, and the deployment proceeds. |
| TLS-006-2 | TLS-006 | A host name without any DNS record: `deploy` shows `tls.dns_no_record` in the preflight phase and proceeds. |
| TLS-006-3 | TLS-006 | A host name for which the server already holds a certificate: `deploy` makes no DNS check for that name. |
| TLS-006-4 | TLS-006 | `ingress.https_port: 8443` in effect and a route with `tls: auto`: in the preflight phase `tls.challenge_ports` states that port 80 or 443 of the public address must be forwarded to the ingress. |
| TLS-006-5 | TLS-006 | DNS validation and `ingress.publish: false` in effect on a server, and a new host name with `tls: auto`: the preflight phase of `deploy` does not report `tls.challenge_ports`. |
| TLS-006-6 | TLS-006 | A name server that does not answer for a new host name with `tls: auto`: in the preflight phase of `deploy`, `tls.dns_unresolved` names the host name and the cause, no finding states anything about its records, and the deployment proceeds. |
| TLS-007-1 | TLS-007 | A service placed on servers `s1` and `s2` with a route for `example.com` and no `tls` key: `config validate` ends with exit class 3, and the message names `example.com`, both servers and the three arrangements. |
| TLS-007-2 | TLS-007 | The same service with `tls: "off"` on the route, with `mode: files`, or with `ingress.acme.dns` set: `config validate` ends with exit class 0. |
| TLS-007-3 | TLS-007 | The same service placed on `s1` only: `config validate` ends with exit class 0. |
| TLS-008-1 | TLS-008 | An operator-supplied image with the module `exampledns`, `ingress.acme.dns` with the argument `{ secret: dns_api_token }` applied with `ingress setup` on `s1` and `s2`, and a service on both servers with a route for `example.com`: each server obtains its own certificate, and no request of the certificate authority reaches port 80 or 443. |
| TLS-008-2 | TLS-008 | The same configuration with the image of the supported line, which holds no module of a DNS provider, on `s2`: in the preflight phase of `deploy`, `tls.dns_validation_missing` names `s2`, nothing changes on either server, and the command ends with exit class 4. |
| TLS-008-3 | TLS-008 | The same configuration in effect: a search of every file of the ingress configuration on the server finds neither the value of `dns_api_token` nor a digest of it; the configuration holds a file placeholder in its place. |
| TLS-008-4 | TLS-008 | A service on 6 servers with `tls: auto` and DNS validation: `config validate` ends with exit class 0 and shows `tls.many_servers`. |
| TLS-008-5 | TLS-008 | A provider module that does not evaluate placeholders in the option that holds a secret reference, and so does not read the credential from the delivered file: `ingress setup` ends with exit class 0, and a deployment of a new host name ends with exit class 0 and reports `tls.certificate_pending` with the issuance error. |
| TLS-008-6 | TLS-008 | The configuration of TLS-008-1 with a third server `s3` on which no ingress is installed and which also serves `example.com`: the preflight phase of `deploy` reports no `tls.dns_validation_missing` for `s3`, and the deployment creates the ingress there with DNS validation in effect. |
| TLS-009-1 | TLS-009 | A route with `mode: files` and a valid pair for `shop.example.com`, deployed to two servers: both answer HTTPS requests for `shop.example.com` with the supplied certificate, and on each server the key file is readable only by the user of the ingress container. |
| TLS-009-2 | TLS-009 | A key that does not belong to the certificate: in the preflight phase of `deploy`, `tls.certificate_invalid` names the route and the check, nothing changes on any server, and the command ends with exit class 4. |
| TLS-009-3 | TLS-009 | A certificate for `shop.example.com` and a route that also lists `www.shop.example.com`: in the preflight phase `tls.certificate_invalid` names the host name that is not covered. |
| TLS-009-4 | TLS-009 | A certificate that expires in 10 days: `deploy` shows `tls.certificate_expiring` with the expiry date and proceeds. |
| TLS-009-5 | TLS-009 | A deployed route with a supplied certificate: a search of the state directory on the server, including the release records and the ingress configuration, does not find the private key. |
| TLS-010-1 | TLS-010 | A deployed route with a supplied certificate and a renewed pair in the secret source: after `ingress setup --certificates` HTTPS requests are answered with the new certificate serial number, no service container was created or stopped, and the command ends with exit class 0. |
| TLS-010-2 | TLS-010 | The same route under load while the certificate is rotated: no request fails, apart from the limits of a change of the ingress configuration. |
| TLS-010-3 | TLS-010 | A renewed certificate with a key that does not belong to it: `ingress setup --certificates` reports `tls.certificate_invalid`, the previous certificate is still served, and the command ends with exit class 4. |
| TLS-010-4 | TLS-010 | Unchanged secrets: `ingress setup --certificates` changes nothing in the ingress configuration and ends with exit class 0. |
| TLS-010-5 | TLS-010 | A supplied certificate that expired yesterday: `ingress status` reports `tls.certificate_expired` with the host name and ends with exit class 7. |
| TLS-011-1 | TLS-011 | A delivered private key, inspected inside the ingress container: its mode is `0400`, and its user is the user of the ingress container. |
| TLS-011-2 | TLS-011 | A certificate rotated 7 times by 7 changes of the ingress configuration: the directory of the project and environment in the volume holds the pairs that the active generation and the 5 kept generations name, and no older pair. |
| TLS-011-3 | TLS-011 | A delivery in progress: no command line of a process on the server contains key material. |
| TLS-011-4 | TLS-011 | A project with a supplied certificate removed with `remove`: its delivered files exist while a kept generation names them and no longer exist after the first successful change of the ingress configuration on the server after which no kept generation names them. |
| TLS-011-5 | TLS-011 | A deployed project with a supplied pair, a `basic_auth` hash from a secret and a DNS provider token: a search of the ingress configuration, all records, the audit log and the paths in the volume for the SHA-256 hash of each of these values and of the certificate, and for every prefix of it of 8 or more hexadecimal digits, finds none. |
| TLS-011-6 | TLS-011 | A delivered password hash that has not changed: after another deployment the file has the same identifier, and the ingress configuration was not changed because of it. |
| TLS-011-7 | TLS-011 | A secret whose value was replaced at its source: no command line on the server contains the value, the new content is delivered under a new identifier, and the previous file stays until no kept generation names it. |
| TLS-011-8 | TLS-011 | A command that delivered a file and was interrupted before the ingress configuration named it: after the next successful change of the ingress configuration on the server the file no longer exists. |
| TLS-011-9 | TLS-011 | A route with a supplied certificate and basic authentication: a search of every file of the active generation of the ingress configuration finds neither the private key nor a password hash. |
| TLS-012-1 | TLS-012 | A route with `hosts: [intranet.example.internal]` and `tls: internal`: HTTPS requests succeed for a client that trusts the certificate printed by `ingress status --internal-ca` and fail certificate verification for a client that does not. |
| TLS-012-2 | TLS-012 | The same route after the ingress container was replaced: `ingress status --internal-ca` prints the same root certificate as before. |
| TLS-012-3 | TLS-012 | A server without a route in the mode `internal`: `ingress status --internal-ca` prints nothing on standard output, a message on standard error, and ends with exit class 4. |
| TLS-013-1 | TLS-013 | A route with `tls: "off"` for `app.example.com`: a request for `http://app.example.com/` is answered by the service, and the answer is not a redirect. |
| TLS-013-2 | TLS-013 | The same route after an hour: the volume `starshift-ingress-data` holds no certificate for the host name. |
| TLS-013-3 | TLS-013 | The same route on an ingress with `bind: public` and no trusted proxies: in the preflight phase of `deploy`, `tls.plain_http` names the route, and the deployment proceeds. |
| TLS-013-4 | TLS-013 | The same route on an ingress with `bind: public` and `trusted_proxies: ["10.0.0.5"]` in effect: `tls.plain_http` is reported as well. |
| TLS-013-5 | TLS-013 | The same route on an ingress with `bind: ["10.0.0.2"]`, with `bind: loopback` or with `publish: false`: `tls.plain_http` is not reported. |
| TLS-014-1 | TLS-014 | A route for `example.com` with the default settings: a request for `http://example.com/a/b?c=1` is answered with status 308 and the location `https://example.com/a/b?c=1`. |
| TLS-014-2 | TLS-014 | The same route with `redirect_to_https: false`: the same request is answered by the service over HTTP, and HTTPS requests are answered as well. |
| TLS-014-3 | TLS-014 | `ingress.https_port: 8443` in effect: a request for `http://example.com/` on the HTTP port is answered with the location `https://example.com:8443/`. |
| TLS-014-4 | TLS-014 | A route with `tls: "off"` and `redirect_to_https: true`: `config validate` ends with exit class 3. |
| TLS-014-5 | TLS-014 | A request on the HTTP port for a host name that no route names: the answer is status 421 and not a redirect. |
| TLS-014-6 | TLS-014 | A route for `example.com` with `client_certificates` and `redirect_to_https: false`: `config validate` ends with exit class 3 and names the host name and both keys. |
| TLS-014-7 | TLS-014 | A route for `example.com` with `client_certificates` in service `web` and a route for `example.com` with `paths: [/api]` and `redirect_to_https: false` in service `api`: `config validate` ends with exit class 3 and names `example.com` and both routes. |
| TLS-014-8 | TLS-014 | A deployed host name with `client_certificates`: a client without a certificate that requests any of its routes on the HTTP port receives status 308, and no service receives the request. |
| TLS-015-1 | TLS-015 | A new host name whose only route has `basic_auth` and an `allow_ips` list that excludes the certificate authority, with an ACME test server that uses the HTTP challenge only: the certificate is issued. |
| TLS-015-2 | TLS-015 | A service in maintenance mode whose certificate is due for renewal: the renewal through the HTTP challenge succeeds. |
| TLS-015-3 | TLS-015 | A new host name with the default redirect and an ACME test server that uses the HTTP challenge only: the challenge request on port 80 is answered and not redirected, and the certificate is issued. |
| TLS-015-4 | TLS-015 | A server that answers requests for unknown host names on port 80 with 421, and a new host name with `tls: auto`: the challenge request for the new host name is answered, and the certificate is issued. |
| TLS-016-1 | TLS-016 | A route with the default settings and a client at `198.51.100.7` that sends an HTTPS request with `X-Forwarded-For: 10.0.0.1` and `X-Forwarded-Proto: http`: the service receives `X-Forwarded-For: 198.51.100.7` and `X-Forwarded-Proto: https`. |
| TLS-016-2 | TLS-016 | A client that connects over IPv6: `X-Forwarded-For`, as the service reads it, contains the IPv6 address of the client. |
| TLS-017-1 | TLS-017 | A load balancer at `10.0.0.5` that terminates TLS, routes with `tls: "off"` and `ingress.trusted_proxies: ["10.0.0.5"]` in effect: a request for `https://example.com/` through the load balancer is answered by the service, which receives `X-Forwarded-Proto: https` as the load balancer set it, and the ingress sends no redirect. |
| TLS-017-2 | TLS-017 | `ingress.publish: false` and a proxy container attached to `starshift-edge` that forwards a request with `Host: example.com` to `http://starshift-ingress/`: the service of the route answers. |
| TLS-017-3 | TLS-017 | The first arrangement with `ingress.health_host` in effect: the health check of the load balancer with that host name to port 80 of a server is answered with 200. |
| TLS-018-1 | TLS-018 | `trusted_proxies: ["10.0.0.5"]` in effect and a request from `10.0.0.5` with `X-Forwarded-For: 203.0.113.9`: the service receives `X-Forwarded-For: 203.0.113.9, 10.0.0.5`, and the access log shows the client address `203.0.113.9`. |
| TLS-018-2 | TLS-018 | The same setting and a request from `198.51.100.7` with `X-Forwarded-For: 203.0.113.9`: the service receives `X-Forwarded-For: 198.51.100.7`. |
| TLS-018-3 | TLS-018 | The same setting and a request from `10.0.0.5` with `X-Forwarded-For: 192.0.2.1, 203.0.113.9`, where the client sent `192.0.2.1`: the client address is `203.0.113.9`. |
| TLS-018-4 | TLS-018 | `trusted_proxies: ["0.0.0.0/0"]` or `trusted_proxies: ["10.0.0.0/33"]`: `config validate` ends with exit class 3 and names the entry. |
| TLS-019-1 | TLS-019 | A route with `basic_auth` for `alice` and a bcrypt hash of `s3cret` from a secret: a request without credentials is answered with 401 and the header `WWW-Authenticate: Basic realm="restricted"`; a request with `alice` and `s3cret` is answered by the service. |
| TLS-019-2 | TLS-019 | `password_hash: s3cret`, and `password_hash` with a valid bcrypt hash written as a string: each ends `config validate` with exit class 3, and the message states that a secret reference to a hash is required and names `ingress hash-password`. |
| TLS-019-3 | TLS-019 | A secret whose value is not a hash: in the preflight phase of `deploy`, `tls.hash_invalid` names the route and the user without showing the value, and the command ends with exit class 4. |
| TLS-019-4 | TLS-019 | A secret that holds a bcrypt hash with cost 14: `deploy` shows `tls.hash_cost` and proceeds. |
| TLS-019-5 | TLS-019 | A route with `tls: "off"` and `basic_auth` on an ingress with `bind: public` and `trusted_proxies: ["10.0.0.5"]` in effect: in the preflight phase `tls.auth_plain_http` names the route, and the deployment proceeds. |
| TLS-019-6 | TLS-019 | The same route on an ingress with `bind: ["10.0.0.2"]`: `tls.auth_plain_http` is not reported. |
| TLS-019-7 | TLS-019 | A route whose `basic_auth` has `alice` with a secret that holds a bcrypt hash and `bob` with a secret that holds an argon2id hash: `deploy` reports `tls.hash_invalid` in the preflight phase and ends with exit class 4. |
| TLS-019-8 | TLS-019 | A route with `basic_auth` on a host name with `tls: auto` and `redirect_to_https: false`: in the preflight phase `tls.auth_plain_http` names the route, and the deployment proceeds. |
| TLS-019-9 | TLS-019 | A release whose route has `basic_auth` for `alice` from the secret `auth_hash`, which holds a hash of `s3cret`, a later release without `basic_auth`, and the value of `auth_hash` replaced at its source by a hash of `n3w`: after `rollback` to the first release a request with `alice` and `n3w` is answered by the service, and one with `alice` and `s3cret` is answered with 401. |
| TLS-020-1 | TLS-020 | The password `s3cret` on standard input: `ingress hash-password` prints a hash that starts with `$2` and encodes cost 10, ends with exit class 0, and a route whose `password_hash` refers to a secret that holds the printed hash accepts `s3cret`. |
| TLS-020-2 | TLS-020 | `ingress hash-password --algorithm argon2id`: the output starts with `$argon2id$`. |
| TLS-020-3 | TLS-020 | An empty standard input: `ingress hash-password` prints nothing on standard output and ends with exit class 2. |
| TLS-020-4 | TLS-020 | `ingress hash-password --algorithm md5`, or two different entries on a terminal: nothing is printed on standard output, and the command ends with exit class 2. |
| TLS-021-1 | TLS-021 | A route with `allow_ips: ["203.0.113.0/24", "2001:db8:1::/48"]`: requests from `203.0.113.9` and from `2001:db8:1::5` are answered by the service, and a request from `198.51.100.7` receives 403. |
| TLS-021-2 | TLS-021 | The same route without trusted proxies: a request from `198.51.100.7` with the header `X-Forwarded-For: 203.0.113.9` receives 403. |
| TLS-021-3 | TLS-021 | `allow_ips: []` or `allow_ips: ["203.0.113.0/40"]`: `config validate` ends with exit class 3. |
| TLS-022-1 | TLS-022 | A host name with `client_certificates` and a client with a certificate that the listed authority issued: a request for a route of the host name is answered by the service. |
| TLS-022-2 | TLS-022 | The same host name and a client without a certificate, or with a certificate of another authority: the TLS handshake fails, and the service receives nothing. |
| TLS-022-3 | TLS-022 | Host name A with `client_certificates` and host name B without, on one server: a client that connects with the server name B and sends `Host: A` receives 421. |
| TLS-022-4 | TLS-022 | `client_certificates` on a route with `tls: "off"`: `config validate` ends with exit class 3. |
| TLS-022-5 | TLS-022 | A host name with `tls: auto` and `client_certificates`, no DNS validation in effect and an ACME test server: the renewal of the certificate succeeds through the HTTP challenge. |
| TLS-022-6 | TLS-022 | A host name with `tls: auto` and `client_certificates` on a server with DNS validation in effect: issuance and a later renewal against an ACME test server succeed through the DNS challenge, and no request of the test server reaches port 80 or 443. |
| TLS-022-7 | TLS-022 | A service placed on `s1` and `s2` with a route that has `tls: auto` and `client_certificates`, and `ingress.acme.dns` set: `config validate` ends with exit class 0. |
| TLS-022-8 | TLS-022 | A host name with `tls: auto` and `client_certificates`, no DNS validation and `ingress.http_port: 8080` in effect: in the preflight phase `tls.challenge_ports` is reported, and the deployment proceeds. |
| TLS-023-1 | TLS-023 | A route with `allow_ips` and `basic_auth`: a request from an address that is not allowed, with valid credentials, receives 403. |
| TLS-023-2 | TLS-023 | The same route: a request from an allowed address without credentials receives 401. |
| TLS-023-3 | TLS-023 | A route with `basic_auth` on a host name with the default redirect: an HTTP request without credentials receives 308 without a `WWW-Authenticate` header. |
| TLS-023-4 | TLS-023 | A route with `basic_auth` whose service is in maintenance mode: an HTTPS request without credentials receives 503. |
| TLS-024-1 | TLS-024 | The default settings and a client that opens a connection and sends one header byte every `10s`: the ingress closes the connection after about `1m`. |
| TLS-024-2 | TLS-024 | The default settings and a client that uploads `2 GiB` at a low but steady rate for `20m`: the upload completes. |
| TLS-024-3 | TLS-024 | The default settings and a service that keeps a server-sent event stream open, sends nothing for `5m` and then sends an event: the client receives the event on the same stream. |
| TLS-024-4 | TLS-024 | `ingress.timeouts.idle: 30s` in effect and a client that leaves a connection without requests for `40s`: the ingress has closed the connection. |
| TLS-024-5 | TLS-024 | `ingress.timeouts.read_header: 2h`: `config validate` ends with exit class 3. |
| TLS-025-1 | TLS-025 | A route with `timeouts.response_header: 5s` and a request that the service answers after `10s`: the ingress answers with 504 after about `5s`. |
| TLS-025-2 | TLS-025 | The same route and a request whose response starts after `1s` and then streams for `10m`: the full response arrives. |
| TLS-025-3 | TLS-025 | A route with the default settings and a request that the service answers after `3m`: the response arrives. |
| TLS-025-4 | TLS-025 | A route with `timeouts.connect: 20s` whose container accepts no connection and does not refuse it: the answer is 502 after about `20s`, later than `5s`. |
| TLS-026-1 | TLS-026 | A route with `max_body_size: 10MiB` and a request with a body of `20 MiB`: the answer is 413, and the service does not receive the complete body. |
| TLS-026-2 | TLS-026 | The same route and a request with a body of `5 MiB`: the service answers. |
| TLS-026-3 | TLS-026 | A route without `max_body_size` and a request with a body of `5 GiB`: the body is forwarded to the service as it arrives. |
| TLS-027-1 | TLS-027 | A route with `buffering.request: 1MiB` and a client that sends a body of `100 KiB` over `30s`: the service receives the first byte of the request only after the client has sent the whole body. |
| TLS-027-2 | TLS-027 | A route without `buffering` and the same client: the service receives the start of the request at once and the body over `30s`. |
| TLS-027-3 | TLS-027 | A route without `buffering` and a service that sends a response in 10 parts, one per second: the parts reach the client about one second apart. |
| TLS-027-4 | TLS-027 | A route with `buffering.request: 1MiB` and an upload of `100 KiB` over `30s` that begins before a traffic switch and ends after the old container was retired: the upload ends with an answer of a service or with status 502, and every request that began after the switch is answered by the new container. |
| TLS-028-1 | TLS-028 | A deployed route with the default settings and a request for `/a?b=1`: `ingress logs --tail 5` shows one JSON entry with the host name, the method, `/a?b=1`, the status, the client address and the project, environment and service of the route. |
| TLS-028-2 | TLS-028 | `access_log: false` on a route of host name A and the default on host name B: of requests to both, only the request to B appears in the log. |
| TLS-028-3 | TLS-028 | `ingress.access_log: false` in effect: requests to any route on the server write no access log entry, and the error messages of the ingress still appear. |
| TLS-029-1 | TLS-029 | A route with the default settings and a request with the headers `Authorization: Bearer abc`, `Cookie: s=1` and `User-Agent: test`: the log entry contains none of the three values. |
| TLS-029-2 | TLS-029 | A route with `access_log: { request_headers: [User-Agent, Referer], mask_client_address: true, redact_query: true }` and a request for `/a?token=xyz` with `User-Agent: test` from `203.0.113.77`: the entry contains the user agent, the path `/a` without `token=xyz`, and the address `203.0.113.0`. |
| TLS-029-3 | TLS-029 | `request_headers: [Cookie]`: `config validate` ends with exit class 3 and names the header. |
| TLS-030-1 | TLS-030 | An ingress created with the defaults: the inspection of the container shows the log driver `local` with a maximum size of `20 MiB` and 5 files. |
| TLS-030-2 | TLS-030 | An ingress that has written `500 MiB` of access log entries: its log takes at most about `100 MiB` on the disk, and `ingress logs --tail 10` still shows the latest entries. |
| TLS-031-1 | TLS-031 | `ingress.metrics.enabled: true` with the defaults, applied with `ingress setup`: a process on the server that requests `http://127.0.0.1:9180/metrics` receives metrics in the Prometheus text format. |
| TLS-031-2 | TLS-031 | The same server: a connection from another machine to port 9180 of the public address of the server does not succeed. |
| TLS-031-3 | TLS-031 | The same server: a process in a service container that requests `http://starshift-ingress:9180/metrics` over its ingress network receives 403. |
| TLS-031-4 | TLS-031 | `ingress.metrics` with `enabled: true`, `bind: ["10.0.0.2"]` and `allow: ["10.0.0.9"]`: a scraper at `10.0.0.9` that requests `http://10.0.0.2:9180/metrics` receives the metrics, and a request from `10.0.0.10` receives 403. |
| TLS-031-5 | TLS-031 | `ingress.metrics.bind: public` or `ingress.metrics.bind: ["203.0.113.4"]`: `config validate` ends with exit class 3. |
| TLS-031-6 | TLS-031 | Metrics disabled: the ingress container has no binding for port 9180 and no listener on it. |
| TLS-031-7 | TLS-031 | `ingress.publish: false` and `ingress.metrics.enabled: true` with the other defaults: the ingress container has bindings for port 9180 on the loopback addresses of the server and none for the HTTP and HTTPS ports, and a process on the server receives the metrics from `http://127.0.0.1:9180/metrics`. |
| TLS-031-8 | TLS-031 | `ingress.metrics.port: 2019` with metrics enabled: port 2019 of the loopback addresses of the server is bound to port 9180 of the ingress container, and `http://127.0.0.1:2019/metrics` returns the metrics. |
| TLS-031-9 | TLS-031 | `ingress.http_port: 8080` and `ingress.metrics.port: 8080`: `config validate` ends with exit class 3; with `ingress.metrics.port: 80` instead it ends with exit class 0. |
| TLS-032-1 | TLS-032 | A deployment with one route whose supplied certificate does not match its key and another route whose host name has no DNS record: the preflight phase reports both `tls.certificate_invalid` and `tls.dns_no_record`, nothing changes on any server, and the command ends with exit class 4. |
| TLS-032-2 | TLS-032 | A deployment whose only findings are `tls.dns_mismatch` and `tls.hash_cost`: both are shown, and the command ends with exit class 0. |
