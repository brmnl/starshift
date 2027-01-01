package definition

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/inventory"
)

// manifestPrefix begins a manifest hash.
const manifestPrefix = "sha256:"

// ManifestRequest names the release whose manifest Manifest returns.
type ManifestRequest struct {
	// Effective is the effective configuration of the environment, and
	// Inventory the inventory of that configuration.
	Effective *config.Effective
	Inventory *inventory.Inventory
	// Version is the version of the release.
	Version string
	// Images holds the image of every enabled application service by the
	// name of the service, each by its digest.
	Images map[string]Image
}

// Manifest is the manifest of a release: the parts that identify it
// (docs/spec/04-deployment-and-releases.md, REL-001).
type Manifest struct {
	// Hash is the manifest hash, written sha256: and 64 lower-case
	// hexadecimal characters.
	Hash string
	// Canonical is the canonical serialisation that the hash is taken
	// over.
	Canonical []byte
}

// NewManifest returns the manifest of a release. Its hash is the SHA-256
// digest of one text, the canonical serialisation of the parts that
// REL-001 names, so that it is the same on every server:
//
//   - the project name, the environment name and the version;
//   - the route definitions, which are none while no service with a
//     route is rendered;
//   - for every enabled application service, in the order of the names:
//     its name, its image digest, its rendered definition as the
//     configuration states it for every server, and the whole map
//     server_environment as the configuration writes it, unresolved;
//   - the entries of the hook point pre-switch, in the order of their
//     list, each as the configuration states it.
//
// The text is encoded by the rules of the canonical form of a definition
// (REL-002, scheme 1): JSON without white space outside strings, with
// the members of every object in the ascending order of the bytes of
// their names. A value of the configuration that is no part of a
// rendered definition, which is the map server_environment and the
// entries of pre-switch, is written as the configuration holds it after
// substitution: a scalar as a string, a map as an object and a list as a
// list.
//
// The servers, the inventory, the placement of the services, the
// stateful services, the values of secrets and the entries of every other
// hook point are no part of it. A definition names a secret and never
// holds its value, so two releases that differ in the value of a secret
// alone have one manifest hash.
//
// An error is an *InputError for a request that is not complete, an
// *UnsupportedError for a service that uses a key whose part of the
// definition is not built yet, and otherwise an error that wraps
// ErrNotValid.
func NewManifest(request ManifestRequest) (Manifest, error) {
	if request.Effective == nil || request.Effective.Document == nil || request.Inventory == nil {
		return Manifest{}, &InputError{Field: "configuration", Problem: "the effective configuration or the inventory is missing"}
	}
	if request.Effective.Server != "" {
		return Manifest{}, &InputError{Field: "configuration", Problem: "the effective configuration is that of one server, not that of the environment"}
	}
	if request.Version == "" {
		return Manifest{}, &InputError{Field: "release", Problem: "the version is empty"}
	}
	document := request.Effective.Document
	top := &reader{}
	project := top.required(document, "project")
	if top.err != nil {
		return Manifest{}, top.err
	}

	var services []string
	for _, service := range request.Inventory.Services {
		if service.Enabled && !service.Stateful {
			services = append(services, service.Name)
		}
	}
	slices.Sort(services)
	rendered := make(list, 0, len(services))
	routes := list{}
	for _, name := range services {
		image, known := request.Images[name]
		digest, named := Digest(image.Reference)
		if !known || !named {
			return Manifest{}, &InputError{Field: "image", Problem: "the image of the service " + strconv.Quote(name) + " is missing or names no digest"}
		}
		r := &reader{path: "services." + name}
		service := child(child(document, "services"), name)
		if service == nil || service.Kind != config.KindMap {
			return Manifest{}, r.invalid("", "is no map")
		}
		if err := refused(name, service); err != nil {
			return Manifest{}, err
		}
		d := r.render(service, names{project: project, environment: request.Effective.Environment, service: name}, digest, routed(service))
		if len(d.SecretFiles) > 0 && d.Safety.ReadOnly {
			return Manifest{}, &UnsupportedError{Service: name, Key: keySecrets, Requirement: readOnlySecrets()}
		}
		// The routes of a service that is replaced stop-first are refused
		// as in the definition of its container.
		if routed(service) && r.word(service, "replacement") == "stop-first" {
			return Manifest{}, &UnsupportedError{Service: name, Key: "routes", Requirement: "ING-024: the routes of a service that is replaced stop-first"}
		}
		declared, err := r.routes(name, service)
		if err != nil {
			return Manifest{}, err
		}
		if r.err != nil {
			return Manifest{}, r.err
		}
		for _, route := range declared {
			routes = append(routes, route.tree(name))
		}
		rendered = append(rendered, object{
			"name":               name,
			"image_digest":       digest,
			"definition":         d.normal().tree(),
			"server_environment": plain(child(service, "server_environment"), object{}),
		})
	}
	manifest := object{
		"project":     project,
		"environment": request.Effective.Environment,
		"version":     request.Version,
		"routes":      routes,
		"services":    rendered,
		"pre_switch":  plain(child(child(document, "hooks"), "pre-switch"), list{}),
	}
	canonical := appendValue(nil, manifest)
	sum := sha256.Sum256(canonical)
	return Manifest{Hash: manifestPrefix + hex.EncodeToString(sum[:]), Canonical: canonical}, nil
}

// plain returns a value of the configuration as a value of the canonical
// form: a scalar as a string, a map as an object and a list as a list.
// A value that is missing is written as empty.
func plain(n *config.Node, empty any) any {
	if n == nil {
		return empty
	}
	switch n.Kind {
	case config.KindMap:
		members := make(object, len(n.Entries))
		for _, entry := range n.Entries {
			members[entry.Key] = plain(entry.Value, nil)
		}
		return members
	case config.KindList:
		items := make(list, 0, len(n.Items))
		for _, item := range n.Items {
			items = append(items, plain(item, nil))
		}
		return items
	default:
		return n.Text
	}
}
