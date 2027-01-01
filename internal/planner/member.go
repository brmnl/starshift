package planner

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/state"
)

// Member is one application service of a release that is placed on a
// server: what the run of that server takes for the service.
type Member struct {
	// Name is the name of the service.
	Name string
	// Container is the complete definition of the container of the
	// service on the server. For a selected service it is the definition
	// of the release. For a service that the operation does not select it
	// is the definition of the container that keeps running, as the
	// records of the server hold it.
	Container definition.Container
	// Needs names the services that the service needs, in the order of
	// the configuration.
	Needs []string
	// NotSelected states that the operation was limited to services and
	// does not name this one (REL-026).
	NotSelected bool
	// Recreate makes the service count as different while its current
	// container was not created for the release of the run, also where
	// the definition hash and the image are equal (REL-020).
	Recreate bool
	// Former is the definition that the records of the server hold for
	// the container that a stop-first replacement retires, or nil. Its
	// field Release is the release of the record that holds it. A run
	// uses it when that is the release that created the retired
	// container, or when that container has the definition hash and the
	// image of the definition: an earlier release created it then, and
	// the release of the record left it unchanged (REL-016).
	Former *definition.Container
	// RoutedBefore states that the current record of the server, or a
	// newer one, holds routes for the service: the ingress of the server
	// may hold an entry for it, which a run withdraws where the service
	// has no route any more (docs/spec/04-deployment-and-releases.md,
	// REL-021).
	RoutedBefore bool
	// Withheld names the secrets that the definition which the records of
	// the server hold for the container of a stop-first replacement names
	// and the configuration does not give to the service on the server
	// (docs/spec/12-secrets.md, SCT-026). Where it names any, Former is
	// nil: a failed replacement does not start that definition again, and
	// the plan states it (REL-016).
	Withheld []string
	// Platform is the platform of the image on the server.
	Platform string
	// Rendered is the rendered definition as the release record holds
	// it: the JSON form of the definition.
	Rendered json.RawMessage
	// Routes holds the routes of a selected service with a route, as a
	// JSON list, and is empty for a selected service without one. Files
	// and Assets are empty for a selected service, because neither is
	// planned yet.
	//
	// Files, Assets and Routes are what the release record holds for the
	// provisioned files, the asset file list and the routes of the
	// service. They are empty for a selected service, because none of the
	// three is planned yet, and those of the record for a service that
	// the operation does not select.
	Files  json.RawMessage
	Assets json.RawMessage
	Routes json.RawMessage
}

// Stateful is one stateful service that is placed on a server: what a
// plan states for it (REL-013, REL-023), and what the run of that server
// takes for it.
type Stateful struct {
	// Name is the name of the service.
	Name string
	// Action is what the run does with the service: create for a first
	// creation from the configuration, create_from_record for a container
	// that is created again from the record of the service, stop for a
	// recorded stop that is completed, none for a service that is left as
	// it is, and unknown where the server was not read. A draft states
	// none: the action follows from the comparison of the service.
	Action string
	// Left states that the run leaves the service as it is although it is
	// not ready, so that the services that need it are held back: an
	// update of it was interrupted or has failed.
	Left bool
	// Why is the code of the reason of the action, and Reason the reason
	// in one sentence. A draft states neither.
	Why    string
	Reason string
	// Compared states that the service was compared with what its server
	// holds, so that the plan states what the run does for it. A service
	// that was not compared is left as it is by the run.
	Compared bool
	// Differs names what differs between the configuration and the record
	// of the service and is not applied: definition and image.
	Differs []string
	// Volumes holds, for a creation, the volumes of the service.
	Volumes []Volume
	// Leftovers is the number of leftovers of the service, which a run
	// removes first.
	Leftovers int
	// Image is the reference of the image, with its digest, that the
	// container of the service runs or is created from, as the comparison
	// of the service states it: that of its record, and for a first
	// creation that of the configuration. It is empty where the service
	// was not compared or its record could not be read.
	Image string
	// Needs names the stateful services that the service needs.
	Needs []string
	// Container is the complete definition of the container of the
	// service on the server, as the configuration renders it, or nil for a
	// service that the run does not handle: one whose image the command
	// did not give, and one that the operation does not select.
	Container *definition.Container
	// RecordOnly states that the run handles the service from its record
	// alone, as a rollback does: it creates again what has a record and no
	// container, and never makes a first creation (DAT-007). Such a service
	// has no Container.
	RecordOnly bool
	// Platform is the platform of the image on the server, and Rendered
	// the rendered definition as the record of the service holds it. Both
	// are empty without a Container.
	Platform string
	Rendered json.RawMessage
}

// Volume is one volume of a stateful service that a plan creates.
type Volume struct {
	// Name is the name of the volume on the server.
	Name string
	// External is true for a volume that starshift does not manage.
	External bool
	// Exists states that the volume exists and is reused. A managed
	// volume that does not exist is created new and empty.
	Exists bool
}

// The actions of a stateful service in a plan.
const (
	// statefulNone is the action of a stateful service that a run leaves
	// as it is.
	statefulNone = "none"
	// statefulCreate creates the service from the configuration.
	statefulCreate = "create"
	// statefulFromRecord creates the container of the service again from
	// its record.
	statefulFromRecord = "create_from_record"
	// statefulStop completes a stop that the record of the service
	// states.
	statefulStop = "stop"
	// statefulUnknown is the action of a service whose server was not
	// read.
	statefulUnknown = "unknown"
)

// The states that the comparison of a stateful service names
// (docs/spec/14-operations.md, OPR-003).
const (
	foundNotDeployed = "not_deployed"
	foundNoContainer = "no_container"
	foundRunning     = "running"
	foundDown        = "down"
	foundStopped     = "stopped"
	foundUpdate      = "update_interrupted"
	foundNoRecord    = "record_missing"
	foundRemoval     = "removal_interrupted"
)

// The codes of the reasons of the action of a stateful service.
const (
	whyFirstCreation = "first_creation"
	whyNoContainer   = "no_container"
	whyStop          = "stop_completed"
	whyRuns          = "container_runs"
	whyDown          = "container_does_not_run"
	whyStopped       = "stopped_on_purpose"
	whyUpdate        = "update_interrupted"
	whyNoRecord      = "record_missing"
	whyRemoval       = "removal_interrupted"
	whyNotCreated    = "first_creation_by_deploy"
	whyNoImage       = "image_not_given"
)

// Unplanned is one application service on a server that the planner
// cannot plan yet, because it uses a feature of a later milestone.
type Unplanned struct {
	// Service is the name of the service.
	Service string
	// Key is the key of the service that needs the feature.
	Key string
	// Feature names the feature, and Milestone the milestone that builds
	// it, or is empty for a feature that no milestone of the Core tier
	// holds.
	Feature   string
	Milestone string
}

// Removal is one application service that the records of a server name
// and that the configuration no longer places there (REL-022).
type Removal struct {
	// Service is the name of the service.
	Service string
	// Declared states that the configuration still declares the service,
	// on other servers.
	Declared bool
	// Release is the release of the record that names the service.
	Release string
}

// placeholderRelease stands for the release identifier while a
// definition is built before the release is decided. A definition and its
// hash do not depend on the identifier.
const placeholderRelease = "00000000-000000-00000000"

// placeholderDigest stands for the digest of an image that an offline
// plan does not know.
const placeholderDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

// unresolved is how a plan writes an image whose digest is not known
// without a registry (REL-042).
const unresolved = "unresolved"

// site is one targeted server with what a plan needs of it.
type site struct {
	server inventory.Server
	// observed is false for a server that could not be observed and in an
	// offline plan.
	observed bool
	obs      Observation
	// members holds the application services that are placed on the
	// server and can be planned, in the order of the configuration.
	members []Member
	// placed holds the names of all application services that are placed
	// on the server, in the order of the configuration.
	placed    []string
	unplanned []Unplanned
	stateful  []Stateful
	removals  []Removal
	// disabled holds the services that the records name and that are
	// disabled in the environment.
	disabled []string
	// undescribed holds the services that the operation does not select
	// and whose container no record of the server describes.
	undescribed []string
	// unresolved holds the services whose image an offline plan does not
	// know.
	unresolved []string
	// fixed is the state of the server in the plan where the comparison of
	// its services does not decide it, and cause the reason. Only the plan
	// of a rollback sets it: for a server on which a check failed, and for
	// one on which the selection restores nothing.
	fixed Status
	cause string
}

// selected returns the names of the members that the operation selects,
// in the order of the configuration.
func (s *site) selected() []string {
	var names []string
	for _, member := range s.members {
		if !member.NotSelected {
			names = append(names, member.Name)
		}
	}
	return names
}

// member returns the member of a name.
func (s *site) member(name string) (Member, bool) {
	for _, member := range s.members {
		if member.Name == name {
			return member, true
		}
	}
	return Member{}, false
}

// child returns the value under a key of a map, or nil.
func child(n *config.Node, key string) *config.Node {
	if n == nil || n.Kind != config.KindMap {
		return nil
	}
	if entry, found := n.Entry(key); found {
		return entry.Value
	}
	return nil
}

// text returns the text of a scalar under a key of a map, or empty.
func text(n *config.Node, key string) string {
	if value := child(n, key); value != nil && value.Kind == config.KindScalar {
		return value.Text
	}
	return ""
}

// needsOf returns the services that a service needs, as its key needs
// lists them.
func needsOf(document *config.Node, service string) []string {
	list := child(child(child(document, "services"), service), "needs")
	if list == nil {
		return nil
	}
	var names []string
	for _, item := range list.Items {
		if item != nil && item.Kind == config.KindScalar {
			names = append(names, item.Text)
		}
	}
	return names
}

// featureOf names the feature and the milestone of a key of a service
// whose part of the definition is not built, by the requirement that the
// definition names for it.
func featureOf(key, requirement string) (feature, milestone string) {
	if key == "routes" || strings.HasPrefix(key, "routes[") {
		return "a part of routes and of the ingress", "M6"
	}
	switch key {
	case "secrets":
		if strings.Contains(requirement, "stateful") {
			return "secret files of a stateful service", "M8"
		}
		return "secret files of a service with a read-only root filesystem", "Release 1"
	case "files":
		return "provisioned files", ""
	case "assets":
		return "asset folders", ""
	case "publish":
		return "published ports", ""
	default:
		return "the key " + key, ""
	}
}

// sites returns the targeted servers of a request with their members.
// Every definition is built with the placeholder of the release
// identifier.
func sites(r Request) ([]*site, error) {
	selected := map[string]bool{}
	for _, service := range r.Scope.Services {
		selected[service.Name] = true
	}
	project := text(r.Effective.Document, "project")
	if !state.ValidName(project) || !state.ValidName(r.Effective.Environment) {
		return nil, &InputError{Field: "configuration", Problem: "the project or the environment has no valid name"}
	}
	var all []*site
	for _, target := range r.Scope.Servers {
		server, _ := r.Inventory.Server(target.Name)
		s := &site{server: server}
		if obs, given := r.Observed[server.Name]; given && r.Mode != ModeOffline {
			s.obs, s.observed = obs, !obs.Unobserved
		}
		for _, service := range r.Inventory.Services {
			if !service.Enabled || !slices.Contains(service.Servers, server.Name) {
				continue
			}
			if service.Stateful {
				entry, skipped, err := stateful(r, s, service.Name, !r.Options.LimitedToServices || selected[service.Name])
				switch {
				case err != nil:
					return nil, err
				case skipped != nil:
					s.unplanned = append(s.unplanned, *skipped)
				}
				s.stateful = append(s.stateful, entry)
				continue
			}
			s.placed = append(s.placed, service.Name)
			if r.Options.LimitedToServices && !selected[service.Name] {
				if member, described := notSelected(project, r.Effective.Environment, service.Name, server.Name, s.obs.Records); described {
					member.Needs = needsOf(r.Effective.Document, service.Name)
					s.members = append(s.members, member)
				} else {
					s.undescribed = append(s.undescribed, service.Name)
				}
				continue
			}
			member, skipped, err := wanted(r, s, service.Name)
			switch {
			case err != nil:
				return nil, err
			case skipped != nil:
				s.unplanned = append(s.unplanned, *skipped)
			default:
				s.members = append(s.members, member)
			}
		}
		if s.observed {
			s.removals, s.disabled = removals(r, s)
		}
		all = append(all, s)
	}
	return all, nil
}

// wanted returns the member of a selected service on a server, or the
// reason for which the service cannot be planned yet.
func wanted(r Request, s *site, service string) (Member, *Unplanned, error) {
	image, known := r.Release.Images[service]
	if !known || image.Reference == "" {
		if r.Mode != ModeOffline {
			return Member{}, nil, &InputError{Field: "release", Problem: "the image of the service " + service + " is missing"}
		}
		// The definition of an offline plan is rendered without the
		// digest, which the plan shows as unresolved.
		image = definition.Image{Reference: unresolved + "@" + placeholderDigest}
		s.unresolved = append(s.unresolved, service)
	}
	container, err := definition.Build(definition.Request{
		Effective: r.Effective,
		Inventory: r.Inventory,
		Service:   service,
		Server:    s.server.Name,
		Image:     image,
		Release:   definition.Release{ID: placeholderRelease, Version: r.Release.Version},
	})
	var unsupported *definition.UnsupportedError
	switch {
	case errors.As(err, &unsupported):
		feature, milestone := featureOf(unsupported.Key, unsupported.Requirement)
		return Member{}, &Unplanned{Service: service, Key: unsupported.Key, Feature: feature, Milestone: milestone}, nil
	case err != nil:
		return Member{}, nil, &InputError{Field: "service " + service + " on " + s.server.Name, Problem: err.Error()}
	}
	if !known || image.Reference == "" {
		container.Image, container.Hash = unresolved, ""
		container.Definition.ImageDigest = unresolved
	}
	// A definition names the secrets that its environment refers to and
	// holds no value: the command resolves them in its preflight phase and
	// gives each to the containers of its service on that server alone
	// (docs/spec/12-secrets.md, SCT-010, SCT-013).
	rendered, err := container.Definition.Encode()
	if err != nil {
		return Member{}, nil, &InputError{Field: "service " + service + " on " + s.server.Name, Problem: err.Error()}
	}
	member := Member{
		Name:      service,
		Container: container,
		Needs:     needsOf(r.Effective.Document, service),
		Platform:  s.server.Platform,
		Rendered:  rendered,
	}
	// The routes of the service, as the release record holds them
	// (REL-004). A service without a route records an empty list.
	if len(container.Routes) > 0 {
		if member.Routes, err = json.Marshal(container.Routes); err != nil {
			return Member{}, nil, &InputError{Field: "service " + service + " on " + s.server.Name, Problem: err.Error()}
		}
	}
	member.RoutedBefore = routedBefore(s.obs.Records, service)
	if container.Mode == state.ModeStopFirst {
		if entry, record, found := describing(s.obs.Records, service); found {
			if former, usable := recorded(container.Project, container.Environment, service, s.server.Name, record, entry); usable {
				member.Former, member.Withheld = withheld(r, s.server.Name, service, former)
			}
		}
	}
	return member, nil, nil
}

// withheld returns the definition that a failed stop-first replacement of
// a service on a server returns to, or nil with the secrets that the
// definition names and the configuration does not give to the service on
// that server. A record is data of a server, and a secret that it names
// is delivered only where the configuration gives it (SCT-026): the
// deployment goes ahead and does not return to such a definition
// (REL-016).
func withheld(r Request, server, service string, former definition.Container) (*definition.Container, []string) {
	given := definition.Given(r.Effective, r.Inventory, service, server)
	var names []string
	for _, name := range former.Definition.Secrets() {
		if !slices.Contains(given, name) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		slices.Sort(names)
		return nil, names
	}
	return &former, nil
}

// stateful returns a stateful service of a server as a draft holds it,
// with the definition of its container where the run handles the service:
// the operation selects it, and the command gave its image by its digest
// (DAT-003). A service that uses a feature which is not planned yet has no
// definition, and the reason is returned with it.
func stateful(r Request, s *site, service string, selected bool) (Stateful, *Unplanned, error) {
	entry := Stateful{
		Name:   service,
		Action: statefulNone,
		Left:   slices.Contains(s.obs.Left, service),
		Needs:  needsOf(r.Effective.Document, service),
	}
	image, known := r.Release.Images[service]
	if !selected || !known || image.Reference == "" {
		return entry, nil, nil
	}
	container, err := definition.Build(definition.Request{
		Effective: r.Effective,
		Inventory: r.Inventory,
		Service:   service,
		Server:    s.server.Name,
		Image:     image,
	})
	var unsupported *definition.UnsupportedError
	switch {
	case errors.As(err, &unsupported):
		feature, milestone := featureOf(unsupported.Key, unsupported.Requirement)
		return entry, &Unplanned{Service: service, Key: unsupported.Key, Feature: feature, Milestone: milestone}, nil
	case err != nil:
		return Stateful{}, nil, &InputError{Field: "service " + service + " on " + s.server.Name, Problem: err.Error()}
	}
	rendered, err := container.Definition.Encode()
	if err != nil {
		return Stateful{}, nil, &InputError{Field: "service " + service + " on " + s.server.Name, Problem: err.Error()}
	}
	entry.Container, entry.Platform, entry.Rendered = &container, s.server.Platform, rendered
	return entry, nil, nil
}

// describing returns the entry of the records of a server that describes
// the container of a service which runs there: the entry of the newest
// record that the service was brought to, or that describes it as a
// service outside its scope. A record whose run did not bring the service
// to its release describes a container that never became current.
func describing(records Records, service string) (state.ReleaseService, state.Release, bool) {
	for _, record := range records.read() {
		entry, held := record.Services[service]
		if !held {
			continue
		}
		inScope := record.Scope.All || slices.Contains(record.Scope.Services, service)
		reached := entry.Result != nil && (*entry.Result == state.ResultDone || *entry.Result == state.ResultStopped)
		if inScope && !reached {
			continue
		}
		return entry, record, true
	}
	return state.ReleaseService{}, state.Release{}, false
}

// routedBefore reports whether the current record of a server, or a newer
// one, holds a route for the service.
func routedBefore(records Records, service string) bool {
	for _, record := range records.read() {
		entry, held := record.Services[service]
		if !held || len(entry.Routes) == 0 {
			continue
		}
		var routes []json.RawMessage
		if json.Unmarshal(entry.Routes, &routes) == nil && len(routes) > 0 {
			return true
		}
	}
	return false
}

// recorded returns the definition of a container as an entry of a release
// record holds it. It reports false for an entry from which no container
// can be created: its definition cannot be read or is not complete.
func recorded(project, environment, service, server string, record state.Release, entry state.ReleaseService) (definition.Container, bool) {
	held, err := definition.Decode(entry.Definition)
	if err != nil {
		return definition.Container{}, false
	}
	digest, named := definition.Digest(entry.Image)
	complete := held.Restart.Policy != "" && time.Duration(held.Stop.Timeout) > 0 && time.Duration(held.Health.ReadinessTimeout) > 0
	if !named || digest != held.ImageDigest || !complete || entry.DefinitionHash == "" {
		return definition.Container{}, false
	}
	if entry.Mode != state.ModeStartFirst && entry.Mode != state.ModeStopFirst {
		return definition.Container{}, false
	}
	container := definition.Container{
		Project:     project,
		Environment: environment,
		Service:     service,
		Server:      server,
		Release:     record.Release,
		Version:     record.Version,
		Image:       entry.Image,
		Mode:        entry.Mode,
		Definition:  held,
		Hash:        entry.DefinitionHash,
	}
	// What the image declares is not recorded. The check is that of an
	// image without a health check.
	container.Readiness, container.HealthCheck = held.Check(definition.Image{Reference: entry.Image})
	// The routes of the service are recorded beside its definition. A
	// definition with an HTTP probe belongs to a service with a route.
	if len(entry.Routes) > 0 {
		if err := json.Unmarshal(entry.Routes, &container.Routes); err != nil {
			return definition.Container{}, false
		}
	}
	if (held.Health.HTTP != nil) != (len(container.Routes) > 0) {
		return definition.Container{}, false
	}
	return container, true
}

// notSelected returns the member of a service that the operation does
// not select: the definition of the container that keeps running, as the
// records of the server hold it. It reports false when no record
// describes the container.
func notSelected(project, environment, service, server string, records Records) (Member, bool) {
	entry, record, found := describing(records, service)
	if !found {
		return Member{}, false
	}
	container, usable := recorded(project, environment, service, server, record, entry)
	if !usable {
		return Member{}, false
	}
	return Member{
		Name:        service,
		Container:   container,
		NotSelected: true,
		Platform:    entry.Platform,
		Rendered:    entry.Definition,
		Files:       entry.Files,
		Assets:      entry.Assets,
		Routes:      entry.Routes,
	}, true
}

// removals returns the application services that the records of a server
// name and that the configuration no longer places there, in the order
// of their names, and those among them that are disabled in the
// environment. A run that is limited to services removes nothing
// (REL-026), so it has none.
func removals(r Request, s *site) (removed []Removal, disabled []string) {
	seen := map[string]bool{}
	for _, record := range s.obs.Records.read() {
		for name := range record.Services {
			if seen[name] || slices.Contains(s.placed, name) {
				continue
			}
			_, holder, describes := describing(s.obs.Records, name)
			if !describes {
				continue
			}
			seen[name] = true
			service, declared := r.Inventory.Service(name)
			switch {
			case declared && service.Stateful:
				// A deployment never removes a stateful service.
			case declared && !service.Enabled:
				disabled = append(disabled, name)
			case !r.Options.LimitedToServices:
				removed = append(removed, Removal{Service: name, Declared: declared, Release: holder.Release})
			}
		}
	}
	slices.SortFunc(removed, func(a, b Removal) int { return bytes.Compare([]byte(a.Service), []byte(b.Service)) })
	slices.Sort(disabled)
	return removed, disabled
}

// settings returns the names of the members of a rendered definition that
// differ between two definitions, in ascending order. It returns nil when
// one of them cannot be read.
func settings(recorded, wanted json.RawMessage) []string {
	var before, after map[string]json.RawMessage
	if json.Unmarshal(recorded, &before) != nil || json.Unmarshal(wanted, &after) != nil {
		return nil
	}
	var names []string
	for name, value := range after {
		if !sameJSON(before[name], value) {
			names = append(names, name)
		}
	}
	for name := range before {
		if _, held := after[name]; !held {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// sameJSON reports whether two JSON values are equal, whatever their
// white space and the order of the members of their objects.
func sameJSON(a, b json.RawMessage) bool {
	var first, second any
	if json.Unmarshal(a, &first) != nil || json.Unmarshal(b, &second) != nil {
		return false
	}
	left, errLeft := json.Marshal(first)
	right, errRight := json.Marshal(second)
	return errLeft == nil && errRight == nil && bytes.Equal(left, right)
}
