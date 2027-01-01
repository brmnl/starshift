package planner

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/state"
)

// Mode states what a plan is computed for.
type Mode int

// The modes of a plan.
const (
	// ModeDeploy is the plan of a deployment
	// (docs/spec/04-deployment-and-releases.md, REL-013). It needs the
	// observation of every targeted server.
	ModeDeploy Mode = iota + 1
	// ModeDryRun is the plan of deploy --dry-run (REL-043): the plan that
	// a deployment would compute at that moment. A server that could not
	// be observed is shown as such, and the other servers are planned.
	ModeDryRun
	// ModeOffline is the plan of deploy --dry-run --offline (REL-042). No
	// server was read, so it cannot show what will change.
	ModeOffline
	// ModeRollback is the plan of a rollback (REL-038), which
	// PrepareRollback computes. It needs the observation of every targeted
	// server.
	ModeRollback
	// ModeRollbackDryRun is the plan of rollback --dry-run (REL-043): the
	// checks and the plan that a rollback would compute at that moment.
	ModeRollbackDryRun
)

// word returns the mode as a document writes it.
func (m Mode) word() string {
	switch m {
	case ModeDeploy:
		return "deploy"
	case ModeDryRun:
		return "dry_run"
	case ModeOffline:
		return "offline"
	case ModeRollback:
		return "rollback"
	case ModeRollbackDryRun:
		return "rollback_dry_run"
	default:
		return ""
	}
}

// Release is the release that a command deploys, as far as the command
// knows it before a server was read (REL-001). The identifier is decided
// from what the servers hold (REL-003).
type Release struct {
	// Version is the version of the release.
	Version string
	// ManifestHash is the manifest hash of the release, written sha256:
	// and 64 lower-case hexadecimal characters. An offline plan may leave
	// it empty where it is not known without a registry.
	ManifestHash string
	// Images holds the image of every application service by the name of
	// the service, each by its digest. An offline plan shows the image of
	// a service without an entry as unresolved. The image of a stateful
	// service is the digest that its reference resolves to now (DAT-003):
	// a run handles a stateful service only with it, and lists the service
	// and leaves it as it is without it.
	Images map[string]definition.Image
	// Operator is the identity that the operator machine declares, and
	// ToolVersion the version of starshift. Both go into the release
	// record of a run.
	Operator    string
	ToolVersion string
}

// Options holds the options of deploy that change a plan (REL-011). The
// options of later milestones, such as --update-stateful and --skip-hook,
// come with the features that they concern.
type Options struct {
	// Recreate is the option --recreate: a new release that replaces
	// every selected service, also where nothing changed (REL-020).
	Recreate bool
	// LimitedToServers states that --servers was given (REL-025), and
	// LimitedToServices that --services was given (REL-026).
	LimitedToServers  bool
	LimitedToServices bool
}

// Records is what the release records of a project and environment state
// on one server: the plain form of what the reading of the records of a
// server returns. The fields have the meaning that they have there.
type Records struct {
	// Missing states that nothing was deployed for the project and
	// environment on the server yet.
	Missing bool
	// Highest is the highest sequence number of a record, or 0.
	Highest uint64
	// Newest is the record with the highest sequence number, whatever its
	// status, or nil when there is none or when it cannot be read.
	Newest *state.Release
	// Newer holds the records that are newer than the current release and
	// can be read, the newest first. Each is pending or failed.
	Newer []state.Release
	// Current is the newest record with the status succeeded, or nil.
	Current *state.Release
	// CurrentUnknown states that a record that is newer than Current
	// cannot be read: the current release of the server is not known.
	CurrentUnknown bool
	// Unreadable are the files of the records that cannot be parsed, the
	// newest first.
	Unreadable []string
}

// current returns the identifier of the current release of the server. It
// reports false when no release is current or when it is not known.
func (r Records) current() (string, bool) {
	if r.Current == nil || r.CurrentUnknown {
		return "", false
	}
	return r.Current.Release, true
}

// pending reports whether a record that is newer than the current release
// is pending: a run is open there or was interrupted.
func (r Records) pending() bool {
	return slices.ContainsFunc(r.Newer, func(record state.Release) bool { return record.Status == state.StatusPending })
}

// read returns the records that can describe what runs on the server, the
// newest first: those that are newer than the current release, then the
// record of the current release.
func (r Records) read() []state.Release {
	records := slices.Clone(r.Newer)
	if r.Current != nil {
		records = append(records, *r.Current)
	}
	return records
}

// Observation is what a command observed on one targeted server.
type Observation struct {
	// Unobserved states that the server could not be observed, and Cause
	// why, in one sentence. The planner then states nothing about the
	// server.
	Unobserved bool
	Cause      string
	// Records is what the release records of the server state.
	Records Records
	// Left names the stateful services of the server that a run leaves as
	// they are although they are not ready: an update of them was
	// interrupted or has failed (REL-023). The services that need one are
	// held back. A command that compares its stateful services leaves it
	// empty: the comparison of a service states the same.
	Left []string
}

// Compared is what a selected service on a server is, compared with its
// wanted state: the plain form of what the comparison of a service on a
// server returns.
type Compared struct {
	// Action is what the procedure of the service would do, apart from
	// the removal of leftovers: unchanged, create, replace, routes,
	// record or stop.
	Action string
	// Leftovers is the number of leftovers of the service, which a run
	// removes first.
	Leftovers int
	// Stopped states that the service is stopped on purpose. The plan
	// then shows the action record, also where the action of the
	// comparison is unchanged because the stop is complete (REL-013).
	Stopped bool
	// Stateful holds what the comparison of a stateful service states
	// beside its action, which is create, create_from_record, stop or
	// none. It is nil for an application service.
	Stateful *Found
}

// Found is what the comparison of a stateful service on its server
// states beside the action: the plain form of what that comparison
// returns.
type Found struct {
	// State is the state that the service was found in, by its name in
	// docs/spec/14-operations.md, OPR-003, with underscores.
	State string
	// Left states that an update of the service was interrupted or has
	// failed: the service is left as it is, and the services that need it
	// are held back.
	Left bool
	// Differs names what differs between the configuration and the record
	// of the service: definition and image.
	Differs []string
	// Image is the reference of the image, with its digest, that the
	// container of the service runs or is created from, or empty where
	// the record of the service could not be read.
	Image string
	// Volumes holds, for a creation, the volumes of the service.
	Volumes []Volume
}

// The actions of a comparison.
const (
	comparedUnchanged = "unchanged"
	comparedCreate    = "create"
	comparedReplace   = "replace"
	comparedRecord    = "record"
	comparedStop      = "stop"
	comparedRoutes    = "routes"
)

// settled reports whether a run would change nothing for the service.
func (c Compared) settled() bool {
	return c.Action == comparedUnchanged && c.Leftovers == 0
}

// Request is everything that a plan is computed from. Every field is a
// plain value: the planner reads nothing else.
type Request struct {
	// Mode states what the plan is computed for.
	Mode Mode
	// Effective is the effective configuration of the environment, and
	// Inventory the inventory of that configuration.
	Effective *config.Effective
	Inventory *inventory.Inventory
	// Scope holds the targeted servers and the selected services, as the
	// inventory evaluated --servers and --services.
	Scope inventory.Scope
	// Options holds the options that change a plan.
	Options Options
	// Release is the release to deploy.
	Release Release
	// Now is the time on the operator machine. The identifier of a new
	// release is composed from it (REL-001).
	Now time.Time
	// Accounts holds the effective account of each server by its name,
	// where it was resolved. The plan shows the account of the
	// configuration for a server without an entry.
	Accounts map[string]string
	// Observed holds the observation of every targeted server by its
	// name. An offline plan has none.
	Observed map[string]Observation
}

// InputError reports a value of a request that is not valid. It is an
// error of the calling code and never one of the configuration: a
// configuration that passed its validation gives none.
type InputError struct {
	// Field names the value.
	Field string
	// Problem states what is wrong with it.
	Problem string
}

// Error names the value and the problem.
func (e *InputError) Error() string {
	return fmt.Sprintf("planner: %s: %s", e.Field, e.Problem)
}

// manifestPrefix begins a manifest hash.
const manifestPrefix = "sha256:"

// validManifest reports whether a text is a manifest hash: sha256: and 64
// lower-case hexadecimal characters.
func validManifest(hash string) bool {
	digits, found := strings.CutPrefix(hash, manifestPrefix)
	if !found || len(digits) != 64 {
		return false
	}
	for i := range len(digits) {
		if c := digits[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// check checks a request, apart from its observations.
func (r Request) check() error {
	switch {
	case r.Mode != ModeDeploy && r.Mode != ModeDryRun && r.Mode != ModeOffline:
		return &InputError{Field: "mode", Problem: "is none of the modes of a plan"}
	case r.Effective == nil || r.Effective.Document == nil || r.Inventory == nil:
		return &InputError{Field: "configuration", Problem: "the effective configuration or the inventory is missing"}
	case r.Effective.Server != "":
		return &InputError{Field: "configuration", Problem: "the effective configuration is that of one server, not that of the environment"}
	case r.Inventory.Environment != r.Effective.Environment:
		return &InputError{Field: "configuration", Problem: "the inventory is not that of the effective configuration"}
	case len(r.Scope.Servers) == 0:
		return &InputError{Field: "scope", Problem: "no server is targeted"}
	case r.Release.Version == "":
		return &InputError{Field: "release", Problem: "the version is empty"}
	}
	for _, server := range r.Scope.Servers {
		if _, found := r.Inventory.Server(server.Name); !found {
			return &InputError{Field: "scope", Problem: "the inventory holds no server " + server.Name}
		}
	}
	for _, service := range r.Scope.Services {
		if held, found := r.Inventory.Service(service.Name); !found || !held.Enabled {
			return &InputError{Field: "scope", Problem: "the inventory holds no enabled service " + service.Name}
		}
	}
	if r.Mode == ModeOffline {
		if r.Release.ManifestHash != "" && !validManifest(r.Release.ManifestHash) {
			return &InputError{Field: "release", Problem: "the manifest hash has not its form"}
		}
		return nil
	}
	switch {
	case !validManifest(r.Release.ManifestHash):
		return &InputError{Field: "release", Problem: "the manifest hash has not its form"}
	case r.Now.IsZero():
		return &InputError{Field: "now", Problem: "the time is missing"}
	}
	for _, server := range r.Scope.Servers {
		if _, given := r.Observed[server.Name]; !given {
			return &InputError{Field: "observed", Problem: "the observation of the targeted server " + server.Name + " is missing"}
		}
	}
	return nil
}
