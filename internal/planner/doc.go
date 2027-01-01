// Package planner turns the configuration and what was observed on the
// servers into the plan of a deployment
// (docs/spec/04-deployment-and-releases.md, REL-013): what the operation
// will do for every application service on every targeted server, in
// which order, and in which batches.
//
// # No input and no output
//
// The planner performs no input or output: it reads no file, writes no
// log, starts no process and opens no connection. Everything that it
// needs is in the Request, as plain values, and everything that it
// returns is a plain value. It never guesses: where a server could not be
// observed, the plan says so and states nothing about that server.
//
// The package imports the configuration, the inventory and the
// definition of a container, and the formats of the state directory. It
// does not import the packages that act: the run of a release on a
// server, the engine and the output of a command. The package handoff
// converts between the values of the planner and the values of those
// packages.
//
// # The steps of a command
//
// A deployment computes its plan in the preflight phase, under the lock:
//
//   - It reads the release records of every targeted server and calls
//     Prepare. Prepare decides whether the run creates a new release or
//     continues one (REL-003), builds the definition of every selected
//     service on every server, and computes the order of the services on
//     each server (docs/spec/08-services.md, SVC-031) and the order of the
//     servers (REL-027). The result is a Draft with one Run for each
//     observed server.
//   - It compares every selected member of every run with what its server
//     holds, and every stateful service of the run whose definition the
//     run holds, and calls Draft.Plan with the results. The plan states
//     one action with its reason for every application service on every
//     server, what the run does for every stateful service (REL-023), the
//     servers that are unchanged (REL-019), and the batches of the other
//     servers (REL-010, REL-027).
//   - It shows Plan.Text, asks with Plan.Impact where the plan needs a
//     confirmation (docs/spec/15-cli-and-output.md, CLI-014), and writes
//     Plan.Document as the member plan of its JSON document (CLI-023).
//   - It gives Plan.Run of each server on which the plan holds a change
//     to the run of that server.
//
// A command that asked for a confirmation before it took the lock
// computes the plan a second time under the lock and calls Confirmed with
// both plans. Offline returns the plan of deploy --dry-run --offline
// (REL-042), for which no server is read.
//
// # The plan of a rollback
//
// A rollback is a deployment whose input is a stored record (REL-038).
// Its plan takes the same steps with other functions:
//
//   - The command reads every release record of every targeted server
//     and calls PrepareRollback. It resolves the target once: the release
//     that the command line names, or the previous release of the
//     targeted servers, which must be one release (REL-006). On each
//     server it finds the record to restore from, and takes the stored
//     definition of every service from that record, never from the
//     configuration (REL-040). The configuration gives the order of the
//     services, the batches, the hooks and the declared secrets.
//   - The command compares every selected member of every run, as for a
//     deployment, and calls RollbackDraft.Plan. The Rollback that it
//     returns holds a Plan with one action for every service, and beside
//     it the target, the records that are restored from, the checks of
//     REL-039 with their results, and what a rollback never restores.
//   - A check that the records decide and that fails on a server gives
//     the server the state refused and the plan a refusal, an error of
//     the class refused that names the server. A command reports every
//     refusal and changes nothing.
//   - The command shows Rollback.Text, asks with Rollback.Impact, which
//     always needs a confirmation, and checks the plan that it computed
//     under the lock against the one that it showed with
//     RollbackConfirmed.
//
// A check states what the command found. The planner decides the source
// record, and that every secret which a recorded definition names is
// declared and is given by the configuration to the same service on the
// same server (docs/spec/12-secrets.md, SCT-026). A command states in
// Past whether a server passed the server checks and what it found when
// it looked for each image. A check that the command completes in its
// preflight phase, after the plan was shown, is stated as pending: the
// pull of an image that a server does not hold, and the resolution of
// the secrets. A check whose subject is not built yet is stated as not
// made, with the reason: the hook entries with an unknown outcome, and
// the host names of routes. The return of "recover --abort" to the
// current release is not planned.
//
// # What is not planned yet
//
// The planner covers application services with and without a route, the
// creation of stateful services, and an existing version. Every plan names what it
// does not plan in Plan.NotPlanned, each with the milestone that builds
// it: parts of routes and of the ingress, the secrets of a stateful service, the warnings
// about volume paths of images, hooks and builds, and of the Release 1
// tier the update of a stateful service and the check for a second
// instance of one, the removal of a service that is no longer declared,
// the parallel replacement of the services of one server, the check of
// needed services that a run does not replace, and the further content of
// the observed dry run. A service that uses a key of one of these
// features has the action not_planned, and its server has no run.
//
// A stateful service is created where its server lacks it, created again
// from its record where its container is gone, and otherwise left as it
// is: what differs in the configuration is listed as not applied. A run
// handles a stateful service only where the command gave its image by its
// digest and compared the service; every other one is listed and left as
// it is. A service that the records of a server name and that the
// configuration no longer places there has the action remove, as REL-022
// states, and its run names the removal; the run of a server carries out
// none yet.
package planner
