# Configuration keys

Every key of the configuration format, version 1, with its type, its default, the values that it accepts and its meaning. The list is written from the definitions with which `starshift config validate` checks a file; the JSON Schema of the same definitions is [config-v1.schema.json](schemas/config-v1.schema.json). [01-configuration.md](../spec/01-configuration.md) describes the format itself: the merging of environments, variables, template files and the notations of durations and sizes.

- A key path joins the names of the maps with full stops. A part in angle brackets stands for a name that the file chooses, and `[]` for each item of a list.
- The column "Accepted" holds a dash where every value of the type is accepted. A condition on another key stands under "Meaning".
- The column "Default" states what applies without the key. It holds a dash for an item of a list and for an entry under a name, which exist only where the file writes them.
- A key that has the form of another key takes the keys that are listed below that one.
- A key can be valid although the installed version does not act on it yet. A command that would have to act on it then refuses the configuration, and `starshift deploy --dry-run` lists such a feature as not planned.

## `version`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `version` | integer | Required | an integer of 1 | The version of the configuration format. |

## `minimum_tool_version`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `minimum_tool_version` | string | Without the key every version that reads the format may use the file | a version of the form MAJOR.MINOR or MAJOR.MINOR.PATCH | The lowest version of starshift that may use the file. An older one stops with a message that names both versions. |

## `project`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `project` | string | Required | 1 to 32 characters: lower-case letters a to z, digits and hyphens; the name starts with a letter and ends with a letter or a digit | The name of the project. It is a part of the name of every container, volume and network on the servers, so a changed name creates another set of them. The name starshift is reserved. |

## `environments`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `environments` | map | Without the key the project has the one environment default | Each key is 1 to 32 characters: lower-case letters a to z, digits and hyphens; the name starts with a letter and ends with a letter or a digit | The environments of the project, such as staging and production. Each one is the rest of the file with its own entry merged over it. |
| `environments.<name>` | map | - | - | The entry of one environment. It takes the top-level keys that differ there. Maps are merged key by key, a list or a scalar replaces the one of the base, and a key without a value removes the key. An environment that equals the base is written {}. |
| `environments.<name>.confirm` | boolean | false | true or false | Every command that changes the servers of this environment asks for confirmation first. |

## `x-<name>`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `x-<name>` | any | - | - | An extension key. It is ignored, and holds fragments that anchors of the file refer to. |

## `image`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `image` | string | the name of the project | a repository in lower case, without a tag, a digest and a scheme, such as registry.example/team/app | The repository of the image of the project, with the address of its registry or without one. An image without a registry is delivered to the servers through a local registry. |

## `registry`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `registry` | map | No default | - | The registry of the image of the project, and further registries. |
| `registry.server` | string | No default | a DNS name or an IP address with an optional port, without a scheme and without a path | The address of the registry of the image of the project. Docker Hub is written docker.io. |
| `registry.username` | string or secret reference | No default | a string that is not empty, or a secret reference of the form { secret: \<name> } | The user name for the registry, given together with password. |
| `registry.password` | secret reference | No default | a secret reference of the form { secret: \<name> } | The password or the access token for the registry, as a reference to a declared secret. |
| `registry.pull` | map | Without the key the servers use the credentials of the registry | - | Separate credentials with which the servers pull. The other credentials then stay on the operator machine. |
| `registry.pull.username` | string or secret reference | No default | a string that is not empty, or a secret reference of the form { secret: \<name> } | The user name with which the servers pull. |
| `registry.pull.password` | secret reference | No default | a secret reference of the form { secret: \<name> } | The password with which the servers pull, as a reference to a declared secret. |
| `registry.additional` | map | empty | Each key is a DNS name or an IP address with an optional port, without a scheme and without a path | Further registries by their address, each with its credentials. Those of an image are selected by the address of its registry. |
| `registry.additional.<address>` | map | - | - | The credentials of one further registry. |
| `registry.additional.<address>.username` | string or secret reference | No default | a string that is not empty, or a secret reference of the form { secret: \<name> } | The user name for this registry, given together with password. |
| `registry.additional.<address>.password` | secret reference | No default | a secret reference of the form { secret: \<name> } | The password for this registry, as a reference to a declared secret. |
| `registry.additional.<address>.pull` | map | Without the key the servers use the credentials of the registry | - | Separate credentials with which the servers pull from this registry. |
| `registry.additional.<address>.pull.username` | string or secret reference | No default | a string that is not empty, or a secret reference of the form { secret: \<name> } | The user name with which the servers pull from this registry. |
| `registry.additional.<address>.pull.password` | secret reference | No default | a secret reference of the form { secret: \<name> } | The password with which the servers pull from this registry, as a reference to a declared secret. |
| `registry.transfer` | map | Without the map the defaults of its keys apply | - | The local registry that delivers an image without a registry. It is no registry of the project. |
| `registry.transfer.port` | integer | 15050 | an integer from 1024 to 65535 | The port of the local registry on 127.0.0.1 of the operator machine, and of its forwarding on 127.0.0.1 of each server. |
| `registry.transfer.image` | string | an image that each release of starshift fixes by its digest | an image reference with a digest, such as registry.example/team/app@sha256:\<digest> | The image of the local registry. |
| `registry.verify` | map | Without the key no signature is verified | - | The signature policy for versioned images that the run did not build itself. It has either key, or one of the two identity keys together with one of the two issuer keys. |
| `registry.verify.key` | string | No default | a relative path with / as the separator, without a NUL character and a line break | The path of a public key file, from the folder of the configuration file. |
| `registry.verify.certificate_identity` | string | No default | a string that is not empty | The expected identity of the signing certificate. |
| `registry.verify.certificate_identity_regexp` | string | No default | a string that is not empty | A regular expression for the identity of the signing certificate. |
| `registry.verify.certificate_oidc_issuer` | string | No default | a string that is not empty | The expected issuer of the signing certificate. |
| `registry.verify.certificate_oidc_issuer_regexp` | string | No default | a string that is not empty | A regular expression for the issuer of the signing certificate. |
| `registry.verify.trusted_root` | string | No default | a relative path with / as the separator, without a NUL character and a line break | The path of a trusted root file, from the folder of the configuration file. |
| `registry.verify.timeout` | duration | 60s | a duration from 1s to 10m | The longest time for the verification of one image. |

## `build`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `build` | boolean or map | empty | false, or a map | How the image of the project is built. With false it is never built and has to exist in its registry under the version that is deployed. |
| `build.source` | string | commit | one of commit and working_tree | What is built: a snapshot of the current commit, or the files of the working tree as they are on disk. |
| `build.allow_dirty` | boolean | false | true or false | A working tree with uncommitted changes may be built. It applies to builds from the working tree. |
| `build.context` | string | "." | a relative path with / as the separator, without a NUL character and a line break | The folder that is the context of the build, from the folder of the configuration file. |
| `build.dockerfile` | string | Dockerfile | a relative path with / as the separator, without a NUL character and a line break | The path of the build file, from the context of the build. |
| `build.target` | string | Without the key the last stage is built | a string that is not empty | The stage of the build file that is built. |
| `build.args` | map | empty | Each key is a string that is not empty | Arguments of the build. They are recorded in the history of the image and are not secret: a secret belongs under build.secrets. |
| `build.labels` | map | empty | Each key is a label key of 1 to 255 characters | Labels that are added to the image. A name that starts with dev.starshift. is not accepted. |
| `build.secrets` | list | empty | - | The secrets that the steps of the build may read, each with RUN --mount=type=secret,id=\<name>. |
| `build.ssh` | list | empty | a list of at most 1 entry | With \[default], the steps of the build that declare it may use the SSH agent of the operator machine. |
| `build.builder` | string | Without the key the builder that Buildx selects is used | a string that is not empty | The name of an existing Buildx builder. |
| `build.platforms` | list | the platforms of the servers that run the image | a list of 1 to 2 entries | The platforms for which the image is built, none twice. |
| `build.cache_from` | list | empty | - | Sources of an external build cache in the syntax of Buildx, of the type registry, local or gha. |
| `build.cache_to` | list | empty | - | Destinations of an external build cache in the syntax of Buildx, of the type registry, local or gha. |
| `build.provenance` | boolean or string | Without the key the default of the builder applies | true or false, or one of min and max | The provenance attestation of the image. The mode max records the values of build arguments. |
| `build.sbom` | boolean | false | true or false | A software bill of materials is attached to the image. |

## `servers`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `servers` | map | Required | Each key is 1 to 63 characters: lower-case letters, digits and hyphens; the name starts and ends with a letter or a digit | The servers of the project by name. At least one is required in every environment. A string is the short form of an entry that has a host only. |
| `servers.<name>` | string or map | - | a host name or an IP address without brackets: 1 to 253 characters from letters, digits, ., -, _ and :, the first not -, or a map | One server. The name is used in the configuration, on the command line and in the output. |
| `servers.<name>.host` | string | Required | a host name or an IP address without brackets: 1 to 253 characters from letters, digits, ., -, _ and :, the first not - | The address of the server. An IPv6 address is written in quotes and without brackets. |
| `servers.<name>.user` | string | No default | the name of an account: 1 to 32 characters from letters, digits, _, . and -, the first a letter, a digit or _ | The account with which starshift logs in. |
| `servers.<name>.port` | integer | 22, or with the operator profile the port that the SSH configuration of the operator sets | an integer from 1 to 65535 | The port of the SSH service. |
| `servers.<name>.jump` | string or list | Without the key the server is reached directly | a jump server of the form \[user@]host\[:port], with an IPv6 address in square brackets and a port from 1 to 65535, or a list of 1 to 4 entries | The jump servers through which the server is reached, in the order in which they are passed. |
| `servers.<name>.groups` | list | empty | - | The groups of the server, none twice. A service names a group to run on all its servers. |
| `servers.<name>.platform` | string | the single entry of build.platforms, or linux/amd64 where build.platforms is not set | one of linux/amd64 and linux/arm64 | The platform of the server. |
| `servers.<name>.allow_unmanaged_firewall` | boolean | false | true or false | Accepts a server whose Docker Engine manages no firewall rules. |
| `servers.<name>.identity` | map | Without the key the identities of the SSH client of the operator machine are offered | - | The one identity that is offered to the server and to its jump servers. It has exactly one of file and secret. |
| `servers.<name>.identity.file` | string | No default | an absolute path or a path that starts with ~/, without control characters | The path of a private key file on the operator machine. The characters ${ are not accepted. |
| `servers.<name>.identity.secret` | string | No default | the name of a secret: at most 64 letters, digits and underscores, the first no digit | The name of a declared secret whose value is a private key. |
| `servers.<name>.identity.certificate_secret` | string | No default | the name of a secret: at most 64 letters, digits and underscores, the first no digit | The name of a declared secret whose value is the user certificate of the key. It is used together with secret. |
| `servers.<name>.identity.passphrase_secret` | string | No default | the name of a secret: at most 64 letters, digits and underscores, the first no digit | The name of a declared secret whose value is the passphrase of the key. |

## `secrets`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `secrets` | map | No default | Each key is the name of a secret: at most 64 letters, digits and underscores, the first no digit | The secrets of the project by name, each with the place where its value is read. The file never holds a value. In an environment, a definition replaces the one of the base as a whole. |
| `secrets.<name>` | map | - | - | One secret. It has exactly one source: command, environment or file. |
| `secrets.<name>.command` | string | No default | a string that is not empty | Source: a command that runs on the operator machine and prints the value. |
| `secrets.<name>.environment` | string | No default | the name of a variable: letters, digits and underscores, the first no digit | Source: an environment variable of the operator machine. |
| `secrets.<name>.file` | string | No default | a path with / as the separator, without a NUL character and a line break | Source: a file on the operator machine. |
| `secrets.<name>.format` | string | text | one of text, binary and json | How the content of the source is read. The format binary is not accepted with environment, and json needs field. |
| `secrets.<name>.field` | string | No default | a JSON Pointer such as /data/username | The string that is selected from a JSON document. It is required with the format json and not accepted otherwise. |
| `secrets.<name>.decode` | string | Without the key the value is taken as it is | base64 | The value is decoded after it was read. |
| `secrets.<name>.timeout` | duration | 30s for a command. The key is not accepted with another source | a duration from 1s to 10m | The longest time for the command. |
| `secrets.<name>.pass_environment` | list | empty for a command. The key is not accepted with another source | - | The environment variables that the command receives: names, or a prefix followed by \*. |

## `services`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `services` | map | Required | Each key is 1 to 32 characters: lower-case letters a to z, digits and hyphens; the name starts with a letter and ends with a letter or a digit | The services of the project by name. At least one is required in every environment. |
| `services.<name>` | map | - | - | One service: an image that runs as one container on each of its servers. |
| `services.<name>.enabled` | boolean | true | true or false | With false the service is no part of a deployment to the environment. |
| `services.<name>.image` | string | the image of the project, and with build its repository followed by a hyphen and the name of the service | an image reference such as registry.example/team/app:1.4, with or without a digest | The image of the service. Without build it names an external image with a tag or a digest. With build it names the repository of a versioned image of its own. |
| `services.<name>.build` | boolean or map | Without the key the service has no image that is built for it alone | false, or a map | The service has a versioned image of its own, built with these settings. With false it is never built and has to exist in its registry. It has the form of `build`, without `source`, `allow_dirty`, `builder`. |
| `services.<name>.command` | string or list | that of the image | a string that is not empty, or a list of at least 1 entry | Replaces the command of the image. A list is passed as written. A string is split into arguments, and no shell interprets it. |
| `services.<name>.entrypoint` | string or list | that of the image | a string that is not empty, or a list | Replaces the entry point of the image. An empty list removes it. The command of the image is then not used. |
| `services.<name>.working_dir` | string | that of the image | an absolute path without a .. component, a NUL character and a line break | The working directory in the container. |
| `services.<name>.environment` | map | No default | Each key is the name of a variable: letters, digits and underscores, the first no digit | The environment variables of the container. A value is a string or a reference to a secret. Names that start with STARSHIFT_ are reserved. |
| `services.<name>.server_environment` | map | No default | Each key is 1 to 63 characters: lower-case letters, digits and hyphens; the name starts and ends with a letter or a digit | Environment variables for single servers or groups, by the name of the server or the group. The entry of a server wins over that of a group. |
| `services.<name>.secrets` | list | No default | - | The secrets that the container receives as files. |
| `services.<name>.secrets[]` | string or map | - | the name of a secret: at most 64 letters, digits and underscores, the first no digit, or a map | One secret as a file. A name alone stands for a map with source only. |
| `services.<name>.secrets[].source` | string | Required | the name of a secret: at most 64 letters, digits and underscores, the first no digit | The name of a declared secret. |
| `services.<name>.secrets[].target` | string | the name of the secret | a file name without /, or an absolute path that does not end with /; no component is . or . | The name of the file under /run/secrets, or an absolute path in the container. |
| `services.<name>.secrets[].mode` | string | "0400" | one of 0400, 0440, 0444 and 0404 | The access rights of the file, written in quotes. |
| `services.<name>.port` | integer | No default | an integer from 1 to 65535 | The TCP port on which the service listens in its container. A service with a route needs it. It publishes nothing on the server. |
| `services.<name>.servers` | list | Without the key the service runs on the only server. With several servers the key is required | - | The servers and groups on which the service runs. A stateful service runs on exactly one server. |
| `services.<name>.hostname` | string | the name of the service | 1 to 63 characters: lower-case letters, digits and hyphens, starting and ending with a letter or a digit | The host name of the container. |
| `services.<name>.labels` | map | empty | Each key is a label key of 1 to 255 characters | Labels of the container. A name that starts with dev.starshift. is not accepted. |
| `services.<name>.routes` | list | Without the key the service receives no traffic from the ingress | a list of 1 to 64 entries | The host names and paths under which the ingress reaches the service. |
| `services.<name>.routes[]` | map | - | - | One route. |
| `services.<name>.routes[].hosts` | list | Required | a list of 1 to 32 entries | The host names of the route. |
| `services.<name>.routes[].paths` | list | Without the key the route receives every path | a list of 1 to 32 entries | The path prefixes of the route. |
| `services.<name>.routes[].strip_prefix` | boolean | false | true or false | The matched path prefix is removed before the request reaches the service. It is used together with paths. |
| `services.<name>.routes[].port` | integer | the port of the service | an integer from 1 to 65535 | The port of the container to which the requests of the route go. |
| `services.<name>.routes[].snippets` | list | empty | - | The names of snippets of ingress.snippets that the route uses. |
| `services.<name>.routes[].tls` | boolean or string or map | auto | false, or one of auto, internal and "off", or a map | The certificate of the host names. With auto the ingress obtains a publicly trusted one, with internal it issues one itself, and with false or "off" the host names are served over HTTP only. A supplied certificate needs the map. |
| `services.<name>.routes[].tls.mode` | string | Required | one of auto, internal, files and "off" | Where the certificate comes from. The mode files needs certificate and key. |
| `services.<name>.routes[].tls.certificate` | secret reference | Required with the mode files, and not accepted otherwise | a secret reference of the form { secret: \<name> } | The supplied certificate, as a reference to a declared secret. |
| `services.<name>.routes[].tls.key` | secret reference | Required with the mode files, and not accepted otherwise | a secret reference of the form { secret: \<name> } | The private key of the supplied certificate, as a reference to a declared secret. |
| `services.<name>.routes[].redirect_to_https` | boolean | true where the host names have a certificate. The key is not accepted where TLS is off | true or false | HTTP requests are redirected to HTTPS. With false the route is served over both. |
| `services.<name>.routes[].basic_auth` | list | Without the key no password is asked for | a list of 1 to 64 entries | The users that may use the route, each with a password. |
| `services.<name>.routes[].basic_auth[]` | map | - | - | One user of the route. |
| `services.<name>.routes[].basic_auth[].user` | string | Required | 1 to 64 printable characters without :, spaces and line breaks | The name of the user, once in the list. |
| `services.<name>.routes[].basic_auth[].password_hash` | secret reference | Required | a secret reference of the form { secret: \<name> } | A bcrypt or argon2id hash of the password, as a reference to a declared secret. |
| `services.<name>.routes[].allow_ips` | list | Without the key every address is allowed | a list of 1 to 256 entries | The addresses and address ranges from which the route may be used. |
| `services.<name>.routes[].client_certificates` | map | Without the key no client certificate is asked for | - | Clients of the host names have to present a certificate. |
| `services.<name>.routes[].client_certificates.ca` | string | Required | a relative path with / as the separator, without a NUL character and a line break | The path of a PEM file with the certificate authorities of the clients, from the folder of the configuration file. |
| `services.<name>.routes[].timeouts` | map | Without the map the defaults of its keys apply | - | The time limits of the ingress towards the service. |
| `services.<name>.routes[].timeouts.connect` | duration | 3s | a duration from 100ms to 1m | The longest time for one attempt to open a connection to the container. |
| `services.<name>.routes[].timeouts.response_header` | duration | 0s | a duration from 0s to 24h | The longest time between the end of a request and the start of its response. 0s means no limit. |
| `services.<name>.routes[].max_body_size` | size | Without the key there is no limit | a size of 1KiB or more | The largest request body. |
| `services.<name>.routes[].buffering` | map | Without the key nothing is buffered | - | How much of a body the ingress reads into memory before it passes it on. |
| `services.<name>.routes[].buffering.request` | size | Without the key request bodies are not buffered | a size of 1KiB or more | How much of a request body is read before the request goes to the service. |
| `services.<name>.routes[].buffering.response` | size | Without the key response bodies are not buffered | a size of 1KiB or more | How much of a response body is read before the response goes to the client. |
| `services.<name>.routes[].access_log` | boolean or map | true | true or false, or a map | The access log of the host names. With false there is none, and a map sets its content. |
| `services.<name>.routes[].access_log.enabled` | boolean | true | true or false | Requests are written to the access log. |
| `services.<name>.routes[].access_log.request_headers` | list | empty | a list of at most 32 entries | The names of request headers that the log includes. |
| `services.<name>.routes[].access_log.response_headers` | list | empty | a list of at most 32 entries | The names of response headers that the log includes. |
| `services.<name>.routes[].access_log.mask_client_address` | boolean | false | true or false | The last part of every address is written as zero. |
| `services.<name>.routes[].access_log.redact_query` | boolean | false | true or false | The path is written without its query. |
| `services.<name>.health` | map | Without the map the defaults of its keys apply | - | How starshift finds out that a container is ready: by an HTTP request to a service with a route, by a command, by the health check of the image, or by a period in which it keeps running. |
| `services.<name>.health.path` | string | /, where the HTTP request is used | a path with an optional query that starts with / and has at most 1024 characters, without white space and control characters | The path of the HTTP request. |
| `services.<name>.health.port` | integer | the port of the service, where the HTTP request is used | an integer from 1 to 65535 | The port of the HTTP request. |
| `services.<name>.health.method` | string | GET, where the HTTP request is used | one of GET and HEAD | The method of the HTTP request. |
| `services.<name>.health.headers` | map | empty, where the HTTP request is used | Each key is the name of a request header, without control characters | Headers of the HTTP request, with plain values only. |
| `services.<name>.health.status` | string or list | "200-399", where the HTTP request is used | a status code from 100 to 599, or a range of two such codes such as "200-399", or a list | The status codes that mean ready: one code, a range such as "200-399", or a list of both. |
| `services.<name>.health.passes` | integer | 1, where the HTTP request is used | an integer from 1 to 10 | How many requests in a row have to succeed. |
| `services.<name>.health.interval` | duration | 1s for the HTTP request and 30s for a command. Otherwise that of the health check of the image | a duration from 100ms to 10m | The time between two checks. An HTTP request accepts 100ms to 60s, and a command 1s to 10m. |
| `services.<name>.health.timeout` | duration | 5s for the HTTP request and for a command. Otherwise that of the health check of the image | a duration from 100ms to 1m | The time for one check. A command accepts 1s to 60s. |
| `services.<name>.health.command` | string or list | Without the key the HTTP request, the health check of the image or the running period decides | a string that is not empty, or a list of at least 1 entry | A command that runs in the container and ends with 0 when the service is ready. A string is run by the shell of the image. |
| `services.<name>.health.retries` | integer | 3 for a command. Otherwise that of the health check of the image | an integer from 1 to 20 | After how many failures in a row the container is unhealthy. |
| `services.<name>.health.start_period` | duration | the readiness timeout of the service for a command. Otherwise that of the health check of the image | a duration from 0s to 1h | The time after the start in which failures do not count. |
| `services.<name>.health.start_interval` | duration | 1s for a command | a duration from 1s to 1m | The time between two checks in the start period. |
| `services.<name>.health.disable` | boolean | false | true or false | The health check of the image is not used. It is not accepted together with health.command. |
| `services.<name>.health.stable_period` | duration | 10s, or half of the readiness timeout where that is shorter, and never less than 1s | a duration from 1s to 10m | How long a container without any other check has to run until it is ready. It is shorter than the readiness timeout. |
| `services.<name>.health.readiness_timeout` | duration | deploy.readiness_timeout | a duration from 1s to 1h | The longest wait for a new container to become ready. |
| `services.<name>.replacement` | string | overlap. A stateful service is always stopped first, and the key is not accepted there | one of overlap and stop-first | How a container is replaced. With overlap the new one is ready before the old one stops. With stop-first the old one stops first, and the service is interrupted. |
| `services.<name>.stop_signal` | string | the stop signal of the image, otherwise SIGTERM | the name of a signal such as SIGTERM, SIGINT or SIGQUIT; SIGKILL and SIGSTOP are not accepted | The signal that asks the process to stop. |
| `services.<name>.stop_timeout` | duration | deploy.stop_timeout | a duration from 1s to 1h, in whole seconds | The time between the stop signal and a forced kill. |
| `services.<name>.drain_timeout` | duration | deploy.drain_timeout for a service with a route | a duration from 0s to 1h | The longest wait for requests in progress on a container that is replaced. 0s means no wait. It is accepted on a service with a route. |
| `services.<name>.init` | boolean | false | true or false | The init process of Docker runs in the container. |
| `services.<name>.restart` | string | unless-stopped | one of "no", always, unless-stopped, on-failure and on-failure:\<n> with \<n> from 1 to 100 | When Docker starts the container again after its process has ended. The word no is written in quotes. |
| `services.<name>.needs` | list | empty | - | Other services of the project that have to be ready before this one is started. |
| `services.<name>.logging` | map | Without the map the defaults of its keys apply | - | Where the log of the container goes, and how large it becomes. |
| `services.<name>.logging.driver` | string | local | one of local, json-file, journald and engine-default | The logging driver. With engine-default the setting of the Docker Engine of the server applies, and starshift does not limit the size of the log. |
| `services.<name>.logging.options` | map | The defaults depend on the driver. The driver json-file needs max-size | - | Options of the driver. The drivers local and json-file take max-size, max-file and compress, and journald takes tag. |
| `services.<name>.mem_limit` | size | Without the key there is no limit | a size of 6MiB or more | The memory that the container can use. |
| `services.<name>.cpus` | number | Without the key there is no limit | a decimal number greater than 0 with at most two decimal places, such as 1.5 | The processor time that the container can use: 1.5 stands for one and a half processors. |
| `services.<name>.no_new_privileges` | boolean | true | true or false | Processes cannot gain privileges, so su and sudo do not work. |
| `services.<name>.pids_limit` | integer or string | 4096 | an integer from 1 to 4194304, or unlimited | The largest number of processes and threads in the container. |
| `services.<name>.cap_drop` | list | \[ALL], and for a stateful service empty | - | The capabilities that are taken away from the container: ALL, or names of the default set of Docker. |
| `services.<name>.cap_add` | list | empty | - | The capabilities that are given to the container. |
| `services.<name>.read_only` | boolean | false | true or false | The root file system of the container is read-only. |
| `services.<name>.tmpfs` | list | empty | - | File systems in memory. Their content is lost when the container stops. |
| `services.<name>.tmpfs[]` | string or map | - | an absolute path other than /, without a .. component, a NUL character and a line break, or a map | One file system in memory. A path alone stands for a map with path only. |
| `services.<name>.tmpfs[].path` | string | Required | an absolute path other than /, without a .. component, a NUL character and a line break | The path in the container. |
| `services.<name>.tmpfs[].size` | size | Without the key the default of the kernel applies, half of the memory of the server | a size such as 512MiB | The largest size of the file system. |
| `services.<name>.user` | string | that of the image | \<user> or \<user>:\<group>, each part a numeric identifier or a name, without white space | The user, and optionally the group, of the process in the container. |
| `services.<name>.exceptions` | list | empty | - | The blocked settings that this service may use. |
| `services.<name>.privileged` | boolean | false | true or false | The container runs in privileged mode, with full access to the server. It needs the exception privileged. |
| `services.<name>.pid` | string | Without the key the container has a process namespace of its own | host | The container uses the process namespace of the server. It needs the exception host_pid. |
| `services.<name>.assets` | string or map | Without the key no files of earlier releases are kept | an absolute path other than /, without a . or .. component, a NUL character and a line break, or a map | A folder of the image with files that browsers load, such as scripts and styles. The files of earlier releases stay available after a deployment. |
| `services.<name>.assets.path` | string | Required | an absolute path other than /, without a . or .. component, a NUL character and a line break | The path of the folder in the image. |
| `services.<name>.assets.keep_releases` | integer | 2, or deploy.keep_releases where that is lower | an integer from 0 to 100 | The number of earlier releases whose files are kept, at most deploy.keep_releases. |
| `services.<name>.stateful` | boolean | false | true or false | The service holds data, such as a database. A deployment creates it where it is missing and otherwise leaves it as it is. Only an explicit update changes it. |
| `services.<name>.pre_update` | list | empty for a stateful service. The key is not accepted on another one | - | Commands that run on the operator machine before an update replaces the stateful service, such as a backup. They take the form of hook entries. It has the form of `hooks.<hook point>`. |
| `services.<name>.volumes` | list | No default | - | The volumes and bind mounts of the container. |
| `services.<name>.volumes[]` | string or map | - | SOURCE:TARGET or SOURCE:TARGET:ACCESS: SOURCE is the name of a managed volume or an absolute, normalised path on the server, TARGET an absolute, normalised path in the container other than /, and ACCESS ro or rw, or a map | One volume or bind mount. |
| `services.<name>.volumes[].type` | string | bind where source starts with /, otherwise volume | one of volume and bind | A volume of Docker, or a path of the server. |
| `services.<name>.volumes[].source` | string | Required | the name of a volume, or an absolute, normalised path on the server for a bind mount | The name of the volume, or the absolute path on the server. |
| `services.<name>.volumes[].target` | string | Required | an absolute, normalised path in the container other than / | The path in the container. |
| `services.<name>.volumes[].read_only` | boolean | false | true or false | The container can only read the content. |
| `services.<name>.volumes[].external` | boolean | false | true or false | The volume exists already and is not managed by starshift. |
| `services.<name>.volumes[].shared` | boolean | false | true or false | Several containers may write to it at the same time. |
| `services.<name>.files` | list | No default | - | Files that are placed in the container. |
| `services.<name>.files[]` | map | - | - | One file. It has exactly one of source and content. |
| `services.<name>.files[].source` | string | No default | a relative path with / as the separator, without a NUL character and a line break | The path of the file, from the folder of the configuration file. |
| `services.<name>.files[].content` | string | No default | - | The text of the file. |
| `services.<name>.files[].target` | string | Required | an absolute, normalised path in the container | The path in the container. |
| `services.<name>.files[].mode` | string | "0444" | three or four octal digits in quotes, such as "0440" | The access rights of the file, written in quotes. |
| `services.<name>.publish` | list | No default | a list of at most 32 entries | Ports of the container that are published on the server, without the ingress. |
| `services.<name>.publish[]` | map | - | - | One published port. |
| `services.<name>.publish[].published` | integer | Required | an integer from 1 to 65535 | The port on the server. |
| `services.<name>.publish[].target` | integer | the value of published | an integer from 1 to 65535 | The port in the container. |
| `services.<name>.publish[].protocol` | string | tcp | one of tcp and udp | The protocol of the port. |
| `services.<name>.publish[].exposure` | string or list | Required | one of public and loopback, or a list of 1 to 16 entries | The addresses of the server on which the port is open: all of them, the loopback address only, or a list of addresses. |
| `services.<name>.network` | map | Without the map the defaults of its keys apply | - | Further names and networks of the container. |
| `services.<name>.network.aliases` | list | empty | a list of at most 16 entries | Further names under which the other services of the project reach this one. |
| `services.<name>.network.external` | list | empty | a list of at most 8 entries | Existing Docker networks that the container joins. |

## `tasks`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `tasks` | map | No default | Each key is 1 to 32 characters: lower-case letters a to z, digits and hyphens; the name starts with a letter and ends with a letter or a digit | Commands of the project by name, such as a migration. Each runs in a container of its own with the settings of a service. |
| `tasks.<name>` | map | - | - | One task. Its name is not that of a service. |
| `tasks.<name>.service` | string | Required | 1 to 32 characters: lower-case letters a to z, digits and hyphens; the name starts with a letter and ends with a letter or a digit | The service whose image and settings the task uses. |
| `tasks.<name>.command` | string or list | Required | a string that is not empty, or a list of at least 1 entry | The command of the task, in the forms of the command of a service. It has the form of `services.<name>.command`. |
| `tasks.<name>.entrypoint` | string or list | that of the service of the task | a string that is not empty, or a list | Replaces the entry point, in the forms of the entry point of a service. It has the form of `services.<name>.entrypoint`. |
| `tasks.<name>.environment` | map | empty | Each key is the name of a variable: letters, digits and underscores, the first no digit | Environment variables that are added to those of the service, or replace them. It has the form of `services.<name>.environment`. |
| `tasks.<name>.secrets` | list | that of the service of the task | - | The secrets that the container receives as files. The list replaces that of the service. It has the form of `services.<name>.secrets`. |
| `tasks.<name>.volumes` | list | that of the service of the task | - | The volumes and bind mounts of the container. The list replaces that of the service. It has the form of `services.<name>.volumes`. |
| `tasks.<name>.files` | list | that of the service of the task | - | The files that are placed in the container. The list replaces that of the service. It has the form of `services.<name>.files`. |
| `tasks.<name>.server` | string | the first server of the service, in the order of the inventory | 1 to 63 characters: lower-case letters, digits and hyphens; the name starts and ends with a letter or a digit | The server on which the task runs, one of those of the service. |
| `tasks.<name>.timeout` | duration | 10m | a duration from 1s to 24h, or 0s | The longest time for the task. 0s means no limit. |

## `hooks`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `hooks` | map | Without the map the defaults of its keys apply | Each key is a hook point: pre-build, post-build, pre-deploy, pre-switch, pre-batch, post-batch, post-deploy, on-failure and finally | Commands that run at fixed points of a command, by the name of the point. |
| `hooks.<hook point>` | list | empty | - | The entries of this hook point. They run in their order. |
| `hooks.<hook point>[]` | string or map | - | a string that is not empty, or a map | One entry. A string stands for a map with run only. |
| `hooks.<hook point>[].run` | string | Required | a string that is not empty | The command string, which may have several lines. |
| `hooks.<hook point>[].name` | string | No default | the name of an entry: at most 63 lower-case letters, digits, underscores and hyphens, the first a letter | The name of the entry, once in the configuration. It is no name of a hook point. |
| `hooks.<hook point>[].in` | string | local | one of local and release | Where the entry runs: on the operator machine, or in a container of the new release. The value release is accepted at pre-switch only. |
| `hooks.<hook point>[].service` | string | the only application service, where in is release | 1 to 32 characters: lower-case letters a to z, digits and hyphens; the name starts with a letter and ends with a letter or a digit | The service whose container runs the entry. It is accepted with in: release. |
| `hooks.<hook point>[].timeout` | duration | 10m, and 60s at on-failure and finally | a duration from 1s to 24h | The longest time for the entry. At on-failure and finally at most 5m. |
| `hooks.<hook point>[].secrets` | list | empty | - | The names of declared secrets that the entry receives, none twice. |
| `hooks.<hook point>[].pass_environment` | list | empty for an entry on the operator machine. The key is not accepted with in: release | - | The environment variables that the entry receives: names, or a prefix followed by \*. |
| `hooks.<hook point>[].required` | boolean | false | true or false | The entry cannot be skipped. |

## `aliases`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `aliases` | map | empty | Each key is the name of an alias: at most 32 lower-case letters, digits and hyphens, the first a letter | Short names for commands of starshift with their options. A value holds no option that confirms or skips a check. |

## `ingress`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `ingress` | map | Without the map the defaults of its keys apply | - | The settings of the ingress, which all projects on a server share. |
| `ingress.image` | string | an image that each release of starshift fixes by its digest | an image reference with a digest, such as registry.example/team/app@sha256:\<digest> | The image of the ingress. |
| `ingress.publish` | boolean | true | true or false | The ports of the ingress are published on the server. |
| `ingress.bind` | string or list | public | one of public and loopback, or a list of 1 to 16 entries | The addresses of the server on which the ingress is reached: all of them, the loopback address only, or a list of addresses. |
| `ingress.http_port` | integer | 80 | an integer from 1 to 65535 | The port for HTTP. |
| `ingress.https_port` | integer | 443 | an integer from 1 to 65535 | The port for HTTPS. It differs from http_port. |
| `ingress.http3` | boolean | the value of ingress.publish | true or false | HTTP/3 is offered. |
| `ingress.stop_timeout` | duration | 30s | a duration from 1s to 10m | The time between the stop signal to the ingress and a forced kill. |
| `ingress.mem_limit` | size | Without the key there is no limit | a size of 64MiB or more | The memory that the ingress can use. |
| `ingress.stream_close_delay` | duration | 0s | a duration from 0s to 1h | How long long-lived connections stay open after a change of the configuration of the ingress. |
| `ingress.health_host` | string | Without the key the ingress answers under no such name | a DNS name of at most 253 characters, or an IPv4 or IPv6 address without brackets; no port, scheme, path, trailing dot and \* | A host name under which the ingress answers requests about its own health. |
| `ingress.log_level` | string | info | one of debug, info, warn and error | The level of the messages of the ingress itself. |
| `ingress.global_options` | string | No default | text of at most 16KiB whose braces balance and in which no line starts with one of the options admin, persist_config, auto_https, servers, metrics, email, acme_ca, acme_ca_root, acme_dns, default_bind, http_port, https_port, storage, log, debug, grace_period, shutdown_delay and on_demand_tls | Caddyfile text that is added to the global options that starshift generates. |
| `ingress.snippets` | map | No default | a map of at most 32 entries. Each key is the name of a snippet: 1 to 32 lower-case letters, digits and underscores, the first a letter | Named pieces of Caddyfile text that routes refer to. |
| `ingress.acme` | map | Without the map the defaults of its keys apply | - | How the ingress obtains publicly trusted certificates. |
| `ingress.acme.email` | string | No default | an email address | The contact address of the account at the certificate authority. Only with it is a second certificate authority used. |
| `ingress.acme.ca` | string | the production directory of Let's Encrypt | the https URL of an ACME directory | The directory of the certificate authority, such as that of a staging service or of a private authority. |
| `ingress.acme.ca_root` | string | No default | a relative path with / as the separator, without a NUL character and a line break | The path of a PEM file with the root certificate of ca, from the folder of the configuration file. It is used together with ca. |
| `ingress.acme.dns` | map | Without the key certificates are not validated through DNS records | - | Validation through DNS records, with an image of the ingress that holds the module of the provider. |
| `ingress.acme.dns.provider` | string | Required | the name of a DNS provider: 1 to 64 lower-case letters, digits and underscores | The name of the DNS provider, as the module of the ingress names it. |
| `ingress.acme.dns.arguments` | list | empty | a list of at most 8 entries | Values that are written after the name of the provider: strings or references to secrets. |
| `ingress.acme.dns.options` | map | empty | a map of at most 16 entries. Each key is the name of an option: 1 to 64 lower-case letters, digits and underscores, the first a letter | Options of the provider by name: strings or references to secrets. |
| `ingress.trusted_proxies` | list | empty | a list of at most 64 entries | The addresses and address ranges of proxies in front of the ingress, whose statement about the client is trusted. |
| `ingress.timeouts` | map | Without the map the defaults of its keys apply | - | The time limits of the ingress towards clients. |
| `ingress.timeouts.read_header` | duration | 1m | a duration from 0s to 1h | The longest time to receive the header of a request. 0s turns the limit off. |
| `ingress.timeouts.read_body_idle` | duration | 1m | a duration from 0s to 1h | The longest pause of a client that sends a request body. 0s turns the limit off. |
| `ingress.timeouts.write_idle` | duration | 1m | a duration from 0s to 1h | The longest pause in which a client accepts nothing of a response. 0s turns the limit off. |
| `ingress.timeouts.idle` | duration | 5m | a duration from 0s to 1h | The longest time for which a connection without a request stays open. 0s turns the limit off. |
| `ingress.max_header_size` | size | 16KiB | a size from 1KiB to 1MiB | The largest request header. |
| `ingress.access_log` | boolean | true | true or false | Access logs are written. With false there is none for any project on the server. |
| `ingress.log_max_size` | size | 20MiB | a size from 1MiB to 1GiB | The size at which a log file of the ingress is rotated. |
| `ingress.log_max_files` | integer | 5 | an integer from 1 to 100 | The number of log files of the ingress that are kept. |
| `ingress.metrics` | map | Without the map the defaults of its keys apply | - | The metrics of the ingress. |
| `ingress.metrics.enabled` | boolean | false | true or false | The metrics are offered. |
| `ingress.metrics.port` | integer | 9180 | an integer from 1 to 65535 | The port of the metrics on the server. It differs from the other ports of the ingress. |
| `ingress.metrics.bind` | string or list | loopback | loopback, or a list of 1 to 16 entries | The addresses of the server on which the metrics are reached: the loopback address, or a list of addresses that are not public. |
| `ingress.metrics.allow` | list | empty | a list of at most 32 entries | The addresses and address ranges that may read the metrics. |

## `deploy`

| Key | Type | Default | Accepted | Meaning |
|---|---|---|---|---|
| `deploy` | map | Without the map the defaults of its keys apply | - | The settings of deployments. |
| `deploy.readiness_timeout` | duration | 30s | a duration from 1s to 1h | The longest wait for a new container to become ready. |
| `deploy.drain_timeout` | duration | 30s | a duration from 0s to 1h | The longest wait for requests in progress on a container that is replaced. 0s means no wait. |
| `deploy.stop_timeout` | duration | 30s | a duration from 1s to 1h, in whole seconds | The time between the stop signal and a forced kill. |
| `deploy.keep_releases` | integer | 5 | an integer from 1 to 100 | The number of earlier releases that are kept on each server for a rollback. |
| `deploy.batch_size` | integer or string | 100% | an integer of 1 or more, or a percentage from 1% to 100% | The number of servers that are changed at the same time, or a percentage of them. |
| `deploy.batch_pause` | duration | 0s | a duration from 0s to 24h | The pause between two batches of servers. |
| `deploy.parallel_services` | boolean | false | true or false | The services of one server are replaced at the same time, and not one after another. |
