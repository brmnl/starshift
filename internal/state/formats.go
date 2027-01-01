package state

import (
	"encoding/json"
	"errors"
	"time"
)

// Every type of this file keeps the members of its JSON object that this
// version does not know and writes them again. The zero value of a field
// stands for a member that is missing.

// Version is the content of the file VERSION, which "server setup" writes
// last.
type Version struct {
	Format int `json:"format"`
	// MinTool is the minimum version of starshift that reads this state
	// directory.
	MinTool string `json:"min_tool"`
	// EngineID is the identity of the Docker Engine that the state
	// directory was set up for.
	EngineID string `json:"engine_id"`

	rest unknown
}

type plainVersion Version

// UnmarshalJSON reads the object and keeps the members it does not know.
func (v *Version) UnmarshalJSON(data []byte) error {
	return decodeObject(data, (*plainVersion)(v), &v.rest)
}

// MarshalJSON writes the object with the members it does not know.
func (v Version) MarshalJSON() ([]byte, error) { return encodeObject(plainVersion(v), v.rest) }

func (v Version) check() error {
	switch {
	case v.Format != Format:
		return invalid("format")
	case !validToolVersion(v.MinTool):
		return invalid("min_tool")
	case v.EngineID == "":
		return invalid("engine_id")
	}
	return nil
}

// DecodeVersion reads the content of the file VERSION. For a format that
// is higher than this version supports it returns an
// UnsupportedFormatError that names the minimum version of starshift,
// where the file states one.
func DecodeVersion(file string, data []byte) (Version, error) {
	var v Version
	err := decodeFile(KindVersion, file, data, &v)
	var unsupported *UnsupportedFormatError
	if errors.As(err, &unsupported) {
		var probe struct {
			MinTool string `json:"min_tool"`
		}
		if json.Unmarshal(data, &probe) == nil && validToolVersion(probe.MinTool) {
			unsupported.MinTool = probe.MinTool
		}
	}
	if err != nil {
		return Version{}, err
	}
	return v, nil
}

// Encode returns the content of the file.
func (v Version) Encode() ([]byte, error) { return encodeFile(v) }

// validToolVersion reports whether s can be a version of starshift: it
// starts with a digit and holds at most 64 letters, digits, dots, hyphens
// and plus signs. A value of this form is safe in a message.
func validToolVersion(s string) bool {
	if len(s) < 1 || len(s) > 64 || s[0] < '0' || s[0] > '9' {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '.', c == '-', c == '+':
		default:
			return false
		}
	}
	return true
}

// The values of the fields of a release record.
const (
	ReleaseDeploy   = "deploy"
	ReleaseRollback = "rollback"

	StatusPending   = "pending"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"

	ReasonError      = "error"
	ReasonAborted    = "aborted"
	ReasonSuperseded = "superseded"
	ReasonNotStarted = "not_started"

	ModeStartFirst = "start-first"
	ModeStopFirst  = "stop-first"

	ResultDone       = "done"
	ResultFailed     = "failed"
	ResultNotStarted = "not_started"
	ResultStopped    = "stopped"
)

// Release is a release record: the complete rendered definition of a
// release on one server, and what one deployment or rollback did with it.
type Release struct {
	Format  int    `json:"format"`
	Release string `json:"release"`
	// Seq is the sequence number of the record, from 1.
	Seq uint64 `json:"seq"`
	// Kind is ReleaseDeploy or ReleaseRollback.
	Kind string `json:"kind"`
	// Status is StatusPending, StatusSucceeded or StatusFailed.
	Status string `json:"status"`
	// Reason is nil unless the status is StatusFailed.
	Reason       *string `json:"reason"`
	ManifestHash string  `json:"manifest_hash"`
	Version      string  `json:"version"`
	// Previous is the current release of the server when the record was
	// created, or nil.
	Previous *string `json:"previous"`
	Scope    Scope   `json:"scope"`
	// Services holds every application service that is placed on the
	// server, by its name.
	Services map[string]ReleaseService `json:"services"`
	// Stateful holds every stateful service that is placed on the server,
	// by its name. It is for information only.
	Stateful    map[string]ReleaseStateful `json:"stateful"`
	Operation   string                     `json:"operation"`
	Operator    string                     `json:"operator"`
	ToolVersion string                     `json:"tool_version"`
	Created     time.Time                  `json:"created"`
	// Finished is nil while the status is StatusPending.
	Finished *time.Time `json:"finished"`
	// Error describes the failure of a failed record, or is null.
	Error json.RawMessage `json:"error"`

	rest unknown
}

type plainRelease Release

// UnmarshalJSON reads the object and keeps the members it does not know.
func (r *Release) UnmarshalJSON(data []byte) error {
	return decodeObject(data, (*plainRelease)(r), &r.rest)
}

// MarshalJSON writes the object with the members it does not know.
func (r Release) MarshalJSON() ([]byte, error) { return encodeObject(plainRelease(r), r.rest) }

func (r Release) check() error {
	switch {
	case r.Format != Format:
		return invalid("format")
	case !ValidRelease(r.Release):
		return invalid("release")
	case r.Seq < 1:
		return invalid("seq")
	case !oneOf(r.Kind, ReleaseDeploy, ReleaseRollback):
		return invalid("kind")
	case !oneOf(r.Status, StatusPending, StatusSucceeded, StatusFailed):
		return invalid("status")
	case r.Status == StatusFailed && (r.Reason == nil || !oneOf(*r.Reason, ReasonError, ReasonAborted, ReasonSuperseded, ReasonNotStarted)):
		return invalid("reason")
	case r.Status != StatusFailed && r.Reason != nil:
		return invalid("reason")
	case r.Previous != nil && !ValidRelease(*r.Previous):
		return invalid("previous")
	case !ValidOperation(r.Operation):
		return invalid("operation")
	}
	if err := r.Scope.check(); err != nil {
		return err
	}
	for name, service := range r.Services {
		if !ValidName(name) {
			return invalid("services")
		}
		if err := service.check(); err != nil {
			return err
		}
	}
	for name, service := range r.Stateful {
		if !ValidName(name) {
			return invalid("stateful")
		}
		if err := service.check(); err != nil {
			return err
		}
	}
	return nil
}

// DecodeRelease reads a release record.
func DecodeRelease(file string, data []byte) (Release, error) {
	var r Release
	if err := decodeFile(KindRelease, file, data, &r); err != nil {
		return Release{}, err
	}
	return r, nil
}

// Encode returns the content of the file.
func (r Release) Encode() ([]byte, error) { return encodeFile(r) }

// Scope is the scope of a release record: every service, or the selected
// services. In JSON it is the text "all" or a list of service names.
type Scope struct {
	// All is true for a record of every service.
	All bool
	// Services holds the selected services when All is false.
	Services []string
}

// UnmarshalJSON reads the text "all" or a list of service names.
func (s *Scope) UnmarshalJSON(data []byte) error {
	var all string
	if err := json.Unmarshal(data, &all); err == nil {
		if all != "all" {
			return invalid("scope")
		}
		*s = Scope{All: true}
		return nil
	}
	var services []string
	if err := json.Unmarshal(data, &services); err != nil || services == nil {
		return invalid("scope")
	}
	*s = Scope{Services: services}
	return nil
}

// MarshalJSON writes the text "all" or the list of service names.
func (s Scope) MarshalJSON() ([]byte, error) {
	if s.All {
		return []byte(`"all"`), nil
	}
	if s.Services == nil {
		return []byte(`[]`), nil
	}
	return marshal(s.Services)
}

func (s Scope) check() error {
	if s.All != (s.Services == nil) {
		return invalid("scope")
	}
	for _, name := range s.Services {
		if !ValidName(name) {
			return invalid("scope")
		}
	}
	return nil
}

// ReleaseService is the entry of an application service in a release
// record. The rendered definition, the provisioned files, the asset file
// list and the routes are kept as they are written.
type ReleaseService struct {
	Image          string          `json:"image"`
	Platform       string          `json:"platform"`
	DefinitionHash string          `json:"definition_hash"`
	Definition     json.RawMessage `json:"definition"`
	Files          json.RawMessage `json:"files"`
	Assets         json.RawMessage `json:"assets"`
	Routes         json.RawMessage `json:"routes"`
	// Mode is ModeStartFirst or ModeStopFirst.
	Mode string `json:"mode"`
	// Recreate records the intent to create a new container although
	// nothing differs. It applies until the result is ResultDone.
	Recreate bool `json:"recreate"`
	// Result is nil until the service has an outcome, then one of the
	// four results.
	Result *string `json:"result"`

	rest unknown
}

type plainReleaseService ReleaseService

// UnmarshalJSON reads the object and keeps the members it does not know.
func (s *ReleaseService) UnmarshalJSON(data []byte) error {
	return decodeObject(data, (*plainReleaseService)(s), &s.rest)
}

// MarshalJSON writes the object with the members it does not know.
func (s ReleaseService) MarshalJSON() ([]byte, error) {
	return encodeObject(plainReleaseService(s), s.rest)
}

func (s ReleaseService) check() error {
	switch {
	case !oneOf(s.Mode, ModeStartFirst, ModeStopFirst):
		return invalid("mode")
	case !validResult(s.Result):
		return invalid("result")
	}
	return nil
}

// ReleaseStateful is the entry of a stateful service in a release record:
// what the operation did with the service, and the result.
type ReleaseStateful struct {
	Action string  `json:"action"`
	Result *string `json:"result"`

	rest unknown
}

type plainReleaseStateful ReleaseStateful

// UnmarshalJSON reads the object and keeps the members it does not know.
func (s *ReleaseStateful) UnmarshalJSON(data []byte) error {
	return decodeObject(data, (*plainReleaseStateful)(s), &s.rest)
}

// MarshalJSON writes the object with the members it does not know.
func (s ReleaseStateful) MarshalJSON() ([]byte, error) {
	return encodeObject(plainReleaseStateful(s), s.rest)
}

func (s ReleaseStateful) check() error {
	switch {
	case s.Action == "":
		return invalid("action")
	case !validResult(s.Result):
		return invalid("result")
	}
	return nil
}

func validResult(result *string) bool {
	return result == nil || oneOf(*result, ResultDone, ResultFailed, ResultNotStarted, ResultStopped)
}

// The values of the field "wanted" of a record of a service.
const (
	WantedRunning = "running"
	WantedStopped = "stopped"
	WantedRemoved = "removed"
)

// Container names the container that a record of a service holds.
type Container struct {
	ID   string `json:"id"`
	Name string `json:"name"`

	rest unknown
}

type plainContainer Container

// UnmarshalJSON reads the object and keeps the members it does not know.
func (c *Container) UnmarshalJSON(data []byte) error {
	return decodeObject(data, (*plainContainer)(c), &c.rest)
}

// MarshalJSON writes the object with the members it does not know.
func (c Container) MarshalJSON() ([]byte, error) { return encodeObject(plainContainer(c), c.rest) }

// checkContainer checks the container and the mark of a record. The mark
// is set only while the record names no container.
func checkContainer(container *Container, replacing bool) error {
	switch {
	case container != nil && (container.ID == "" || container.Name == ""):
		return invalid("container")
	case container != nil && replacing:
		return invalid("replacing")
	}
	return nil
}

// Service is the record of an application service.
type Service struct {
	Format  int    `json:"format"`
	Service string `json:"service"`
	// Wanted is WantedRunning, WantedStopped or WantedRemoved.
	Wanted string `json:"wanted"`
	// Release applies while the service has no current container.
	Release string `json:"release"`
	// Container is the current container of a service without a route, or
	// nil.
	Container *Container `json:"container"`
	// Replacing is the mark: the service is being replaced and has no
	// current container.
	Replacing bool      `json:"replacing"`
	Operation string    `json:"operation"`
	Time      time.Time `json:"time"`

	rest unknown
}

type plainService Service

// UnmarshalJSON reads the object and keeps the members it does not know.
func (s *Service) UnmarshalJSON(data []byte) error {
	return decodeObject(data, (*plainService)(s), &s.rest)
}

// MarshalJSON writes the object with the members it does not know.
func (s Service) MarshalJSON() ([]byte, error) { return encodeObject(plainService(s), s.rest) }

func (s Service) check() error {
	switch {
	case s.Format != Format:
		return invalid("format")
	case !ValidName(s.Service):
		return invalid("service")
	case !oneOf(s.Wanted, WantedRunning, WantedStopped, WantedRemoved):
		return invalid("wanted")
	case !ValidRelease(s.Release):
		return invalid("release")
	case !ValidOperation(s.Operation):
		return invalid("operation")
	}
	return checkContainer(s.Container, s.Replacing)
}

// DecodeService reads the record of an application service.
func DecodeService(file string, data []byte) (Service, error) {
	var s Service
	if err := decodeFile(KindService, file, data, &s); err != nil {
		return Service{}, err
	}
	return s, nil
}

// Encode returns the content of the file.
func (s Service) Encode() ([]byte, error) { return encodeFile(s) }

// Definition is one definition of a stateful service in its record. The
// rendered definition, the provisioned files and the routes are kept as
// they are written.
type Definition struct {
	Image          string          `json:"image"`
	Platform       string          `json:"platform"`
	DefinitionHash string          `json:"definition_hash"`
	Definition     json.RawMessage `json:"definition"`
	Files          json.RawMessage `json:"files"`
	Routes         json.RawMessage `json:"routes"`
	Operation      string          `json:"operation"`
	Operator       string          `json:"operator"`
	Time           time.Time       `json:"time"`

	rest unknown
}

type plainDefinition Definition

// UnmarshalJSON reads the object and keeps the members it does not know.
func (d *Definition) UnmarshalJSON(data []byte) error {
	return decodeObject(data, (*plainDefinition)(d), &d.rest)
}

// MarshalJSON writes the object with the members it does not know.
func (d Definition) MarshalJSON() ([]byte, error) { return encodeObject(plainDefinition(d), d.rest) }

func (d Definition) check(field string) error {
	if d.Image == "" || d.DefinitionHash == "" || !ValidOperation(d.Operation) {
		return invalid(field)
	}
	return nil
}

// Stateful is the record of a stateful service.
type Stateful struct {
	Format  int    `json:"format"`
	Service string `json:"service"`
	// Wanted is WantedRunning, WantedStopped or WantedRemoved.
	Wanted string `json:"wanted"`
	// Current is the authorised definition.
	Current Definition `json:"current"`
	// Previous is the last definition that an update replaced after a
	// container of it had become ready, or nil.
	Previous *Definition `json:"previous"`
	// Earlier is, while an update is open, the previous definition that
	// the update displaced, and nil otherwise.
	Earlier *Definition `json:"earlier"`
	// Returning is the definition hash that an open return to the
	// previous definition leads to, or nil.
	Returning *string `json:"returning"`
	// Updating is true from the point of no return of an update until a
	// container of its target is current.
	Updating  bool       `json:"updating"`
	Container *Container `json:"container"`
	Replacing bool       `json:"replacing"`

	rest unknown
}

type plainStateful Stateful

// UnmarshalJSON reads the object and keeps the members it does not know.
func (s *Stateful) UnmarshalJSON(data []byte) error {
	return decodeObject(data, (*plainStateful)(s), &s.rest)
}

// MarshalJSON writes the object with the members it does not know.
func (s Stateful) MarshalJSON() ([]byte, error) { return encodeObject(plainStateful(s), s.rest) }

func (s Stateful) check() error {
	switch {
	case s.Format != Format:
		return invalid("format")
	case !ValidName(s.Service):
		return invalid("service")
	case !oneOf(s.Wanted, WantedRunning, WantedStopped, WantedRemoved):
		return invalid("wanted")
	case s.Returning != nil && *s.Returning == "":
		return invalid("returning")
	}
	if err := s.Current.check("current"); err != nil {
		return err
	}
	if s.Previous != nil {
		if err := s.Previous.check("previous"); err != nil {
			return err
		}
	}
	if s.Earlier != nil {
		if err := s.Earlier.check("earlier"); err != nil {
			return err
		}
	}
	return checkContainer(s.Container, s.Replacing)
}

// DecodeStateful reads the record of a stateful service.
func DecodeStateful(file string, data []byte) (Stateful, error) {
	var s Stateful
	if err := decodeFile(KindStateful, file, data, &s); err != nil {
		return Stateful{}, err
	}
	return s, nil
}

// Encode returns the content of the file.
func (s Stateful) Encode() ([]byte, error) { return encodeFile(s) }

// WhereOperator is the field where of an entry of a gate that ran on the
// operator machine. Every other value is the name of a server.
const WhereOperator = "operator"

// The states of an entry of a gate.
const (
	EntryStarted   = "started"
	EntryCompleted = "completed"
	EntryFailed    = "failed"
	EntrySkipped   = "skipped"
)

// Gate records the hook entries of one subject: the pre-switch entries of
// a release, or the pre_update entries of the open update of a stateful
// service. An entry that never started and was not skipped is not listed.
type Gate struct {
	Format int `json:"format"`
	// Subject is the release, or the target of the update.
	Subject string      `json:"subject"`
	Servers []string    `json:"servers"`
	Entries []GateEntry `json:"entries"`
	// Completed states that every entry of the subject is completed,
	// whatever its name: the answer of the operator for a gate that could
	// not be read and so did not name its entries.
	Completed bool `json:"completed,omitempty"`

	rest unknown
}

type plainGate Gate

// UnmarshalJSON reads the object and keeps the members it does not know.
func (g *Gate) UnmarshalJSON(data []byte) error {
	return decodeObject(data, (*plainGate)(g), &g.rest)
}

// MarshalJSON writes the object with the members it does not know.
func (g Gate) MarshalJSON() ([]byte, error) { return encodeObject(plainGate(g), g.rest) }

func (g Gate) check() error {
	switch {
	case g.Format != Format:
		return invalid("format")
	case g.Subject == "":
		return invalid("subject")
	case g.Servers == nil:
		return invalid("servers")
	case g.Entries == nil:
		return invalid("entries")
	}
	for _, entry := range g.Entries {
		if err := entry.check(); err != nil {
			return err
		}
	}
	return nil
}

// DecodeGate reads a gate.
func DecodeGate(file string, data []byte) (Gate, error) {
	var g Gate
	if err := decodeFile(KindGate, file, data, &g); err != nil {
		return Gate{}, err
	}
	return g, nil
}

// Encode returns the content of the file.
func (g Gate) Encode() ([]byte, error) { return encodeFile(g) }

// GateEntry is one hook entry of a gate.
type GateEntry struct {
	// Name is the name of the declaration or, for a declaration without
	// one, its position in the declared list.
	Name string `json:"name"`
	// Where names where the entry ran.
	Where string `json:"where"`
	// Run is the run identifier of the entry, or nil.
	Run *string `json:"run"`
	// State is EntryStarted, EntryCompleted, EntryFailed or EntrySkipped.
	State     string    `json:"state"`
	Operation string    `json:"operation"`
	Time      time.Time `json:"time"`

	rest unknown
}

type plainGateEntry GateEntry

// UnmarshalJSON reads the object and keeps the members it does not know.
func (e *GateEntry) UnmarshalJSON(data []byte) error {
	return decodeObject(data, (*plainGateEntry)(e), &e.rest)
}

// MarshalJSON writes the object with the members it does not know.
func (e GateEntry) MarshalJSON() ([]byte, error) { return encodeObject(plainGateEntry(e), e.rest) }

func (e GateEntry) check() error {
	switch {
	case e.Name == "":
		return invalid("name")
	case !oneOf(e.State, EntryStarted, EntryCompleted, EntryFailed, EntrySkipped):
		return invalid("state")
	case !ValidOperation(e.Operation):
		return invalid("operation")
	}
	return nil
}
