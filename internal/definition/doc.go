// Package definition turns the effective configuration of a service into
// the complete definition of its container on one server, and computes
// the definition hash.
//
// # What a definition is
//
// A Definition is the rendered definition of the container of one service
// on one server (docs/spec/04-deployment-and-releases.md, REL-001 and
// REL-004): every setting that the configuration and the defaults of the
// specification state for the container, with the values of
// server_environment for that server resolved. A release record holds it
// in its JSON form, and it suffices to create the container without the
// configuration, apart from secret values. It names each secret that the
// service refers to and holds no secret value.
//
// A Definition is a function of the configuration, the server and the
// digest of the image, and of nothing else. What the image itself decides
// is left open in it: the user, the stop signal, the command, and whether
// the image declares a health check. Nothing of a server or a registry is
// needed to render it, so the definition hash of a service is known
// without an observation.
//
// A Container is a Definition together with what does not enter it: the
// names of the project, the environment, the service and the server, the
// release and its version, the reference of the image, and the readiness
// check that follows once it is known whether the image declares a health
// check (docs/spec/08-services.md, SVC-015). Its method Spec returns what
// the container is created from.
//
// # The definition hash
//
// The definition hash (REL-002) is written <n>:<hex>. <n> is the version
// of the hashing scheme, and <hex> the SHA-256 digest of the canonical
// form of the definition in 64 lower-case hexadecimal characters. The
// hash covers the whole Definition. The names and identifiers that a
// Container adds are no part of it, and neither are the release metadata
// variables of SVC-007, which Spec adds.
//
// The canonical form of scheme 1 is the JSON form of the definition,
// encoded in exactly one way:
//
//   - The text is UTF-8 and holds no white space outside strings.
//   - The members of every object stand in the ascending order of the
//     bytes of their names.
//   - A string stands in double quotes. A double quote and a backslash are
//     written with a backslash before them, a character below U+0020 as
//     \u00 and two lower-case hexadecimal digits, and every other
//     character as it is.
//   - A number is an integer in decimal digits, with a minus sign before a
//     negative one. A duration is a string in the form of the
//     configuration, such as "1m30s".
//   - The other values are true, false and null.
//
// Before a definition is encoded, it is brought into its normal form: the
// lists whose order decides nothing are sorted, and a list or map without
// content is empty and not null, except where null states that the image
// decides. Two definitions that describe the same container therefore
// have the same hash, whatever the order in which the configuration
// writes its maps.
//
// # Tasks
//
// BuildTask returns the definition of the container of one run of a task
// or of an ad hoc command (docs/spec/10-tasks-and-commands.md, TSK-002
// and TSK-003): the definition that Build renders for the base service,
// with the command of the task and with what a task does not take over
// left out. PlaceTask states the base service, the default server and the
// time limit of a task before a server is asked for the image.
//
// # What is not built yet
//
// Build refuses a service that uses a key whose part of the definition is
// not built, with an *UnsupportedError that names the key: routes, with
// the ingress network and the HTTP probe; secrets, the secrets that are
// delivered as files; files; assets; publish. Spec refuses a definition
// whose environment refers to a secret: its caller delivers none.
// SpecWith returns the specification of such a definition, with the
// values that its caller resolved. No key is left out silently.
// BuildTask refuses a task that would receive secret files or provisioned
// files; routes, assets and published ports of its base service are not
// taken over and do not refuse it.
//
// # The manifest of a release
//
// NewManifest returns the manifest hash of a release
// (docs/spec/04-deployment-and-releases.md, REL-001): the digest of one
// text that holds the project, the environment, the version, and for
// every application service its image digest, its rendered definition as
// the configuration states it for every server, and its map
// server_environment, unresolved. It refuses a service with a route: the
// routes of a release are not built.
//
// The package is pure: it reads no file and no environment variable,
// starts no program and opens no connection.
package definition
