package definition

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/state"
)

// Image is the image of a service in a release, with what is known of
// its configuration.
type Image struct {
	// Reference is the reference of the image, which names a digest:
	// <repository>@sha256:<64 hexadecimal characters>.
	Reference string
	// HealthCheck is true for an image that declares a health check, and
	// StartPeriod for one whose health check has a start period. Both
	// decide the readiness check of a service without a route and without
	// health.command (docs/spec/08-services.md, SVC-015 and SVC-018). They
	// are no part of the definition and of its hash: a caller that has not
	// read the image leaves them false and still gets the definition and
	// the hash of the service.
	HealthCheck bool
	StartPeriod bool
}

// Release identifies the release that a container is created for
// (docs/spec/04-deployment-and-releases.md, REL-001).
type Release struct {
	// ID is the release identifier.
	ID string
	// Version is the version of the release.
	Version string
}

// Request names the container whose definition Build returns.
type Request struct {
	// Effective is the effective configuration of the environment, as
	// Resolve of the package config returned it: not the configuration of
	// one server. Build applies the server itself.
	Effective *config.Effective
	// Inventory is the inventory of that configuration.
	Inventory *inventory.Inventory
	// Service is the name of an enabled service, and Server the name of a
	// server on which it is placed.
	Service string
	Server  string
	// Image is the image of the service in the release.
	Image Image
	// Release identifies the release. A stateful service belongs to no
	// release, and Build does not read the field for one.
	Release Release
}

// The keys of a service whose part of the definition is not built yet,
// each with the requirement that owns it.
func unsupported() [][2]string {
	return [][2]string{
		{"files", "DAT-031: provisioned files"},
		{"assets", "SVC-045: the asset volume"},
		{"publish", "NET-017 and NET-018: published ports and their bindings"},
	}
}

// keySecrets is the key of the secret files of a service or a task
// (docs/spec/12-secrets.md, SCT-017).
const keySecrets = "secrets"

// taskSecrets returns the key of the secret files with the requirement of
// the part that is not built yet for a task: a service delivers them, and
// a task that would receive them is refused.
func taskSecrets() [2]string {
	return [2]string{keySecrets, "SCT-017: secrets delivered as files to a task container"}
}

// readOnlySecrets returns the requirement of the part that is not built
// yet for the secret files of a service with a read-only root
// filesystem, which receives them in a volume of its own (SCT-020,
// Release 1).
func readOnlySecrets() string {
	return "SCT-020: secret files of a service with a read-only root filesystem"
}

// Build returns the complete definition of the container of one service
// on one server. It reads every value from the effective configuration,
// which holds the built-in default of every key that has one; a key
// without a default and without a value is left as its owning requirement
// states: that of the image, or no limit.
//
// An error is an *InputError for a request that names something the
// inventory does not hold, an *UnsupportedError for a service that uses a
// key whose part of the definition is not built yet, and otherwise an
// error that wraps ErrNotValid.
func Build(request Request) (Container, error) {
	return build(request, false)
}

// build returns the definition as Build does. For the base service of a
// task it does not refuse a key whose part of the definition is not built
// yet: a task takes over none of these keys as the service holds it
// (docs/spec/10-tasks-and-commands.md, TSK-002), and BuildTask refuses
// those that the task itself would receive.
func build(request Request, base bool) (Container, error) {
	if request.Effective == nil || request.Effective.Document == nil || request.Inventory == nil {
		return Container{}, &InputError{Field: "configuration", Problem: "the effective configuration or the inventory is missing"}
	}
	if request.Effective.Server != "" {
		return Container{}, &InputError{Field: "configuration", Problem: "the effective configuration is that of one server, not that of the environment"}
	}
	if request.Inventory.Environment != request.Effective.Environment {
		return Container{}, &InputError{Field: "configuration", Problem: "the inventory is not that of the effective configuration"}
	}
	placed, found := request.Inventory.Service(request.Service)
	switch {
	case !found:
		return Container{}, &InputError{Field: "service", Problem: "the configuration holds no service " + strconv.Quote(request.Service)}
	case !placed.Enabled:
		return Container{}, &InputError{Field: "service", Problem: "the service " + request.Service + " is disabled in the environment " + request.Inventory.Environment}
	case !slices.Contains(placed.Servers, request.Server):
		return Container{}, &InputError{Field: "server", Problem: "the service " + request.Service + " is not placed on a server " + strconv.Quote(request.Server)}
	}
	digest, ok := Digest(request.Image.Reference)
	if !ok {
		return Container{}, &InputError{Field: "image", Problem: "the reference does not end with @sha256: and 64 lower-case hexadecimal characters"}
	}
	if !placed.Stateful {
		switch {
		case !state.ValidRelease(request.Release.ID):
			return Container{}, &InputError{Field: "release", Problem: "the release identifier has not its form"}
		case request.Release.Version == "":
			return Container{}, &InputError{Field: "release", Problem: "the version is empty"}
		}
	}

	// Step 7 of the order of evaluation: the environment of the service
	// as it applies to the server.
	applied, ok := request.Effective.OnServer(request.Server)
	if !ok {
		return Container{}, &InputError{Field: "server", Problem: "the configuration holds no server " + strconv.Quote(request.Server)}
	}
	top := &reader{}
	project := top.required(applied.Document, "project")
	if top.err != nil {
		return Container{}, top.err
	}
	r := &reader{path: "services." + request.Service}
	service := child(child(applied.Document, "services"), request.Service)
	if service == nil || service.Kind != config.KindMap {
		return Container{}, r.invalid("", "is no map")
	}
	for _, key := range unsupported() {
		if held := child(service, key[0]); !base && held != nil && (len(held.Items) > 0 || len(held.Entries) > 0 || held.Kind == config.KindScalar) {
			return Container{}, &UnsupportedError{Service: request.Service, Key: key[0], Requirement: key[1]}
		}
	}

	names := names{project: project, environment: applied.Environment, service: request.Service}
	d := r.render(service, names, digest, !base && routed(service))
	if !base && len(d.SecretFiles) > 0 && d.Safety.ReadOnly {
		return Container{}, &UnsupportedError{Service: request.Service, Key: keySecrets, Requirement: readOnlySecrets()}
	}
	// The creation of a stateful service copies no file into its
	// container yet.
	if !base && len(d.SecretFiles) > 0 && placed.Stateful {
		return Container{}, &UnsupportedError{Service: request.Service, Key: keySecrets, Requirement: "SCT-017: the secret files of a stateful service"}
	}
	mode := state.ModeStopFirst
	if !placed.Stateful {
		switch r.required(service, "replacement") {
		case "overlap":
			mode = state.ModeStartFirst
		case "stop-first":
		default:
			r.fail("replacement", "is neither overlap nor stop-first")
		}
	}
	var routes []Route
	var drain Duration
	if routed(service) && !base {
		// The routes of a service whose container is replaced stop-first,
		// and those of a stateful service, need the routes that answer 503
		// while the service has no container (ING-024, ING-027).
		switch {
		case placed.Stateful:
			return Container{}, &UnsupportedError{Service: request.Service, Key: "routes", Requirement: "ING-027: the routes of a stateful service"}
		case mode == state.ModeStopFirst:
			return Container{}, &UnsupportedError{Service: request.Service, Key: "routes", Requirement: "ING-024: the routes of a service that is replaced stop-first"}
		}
		var err error
		if routes, err = r.routes(request.Service, service); err != nil {
			return Container{}, err
		}
		drain = r.period(service, "drain_timeout", false)
	}
	if r.err != nil {
		return Container{}, r.err
	}

	d = d.normal()
	c := Container{
		Project:     project,
		Environment: applied.Environment,
		Service:     request.Service,
		Server:      request.Server,
		Stateful:    placed.Stateful,
		Image:       request.Image.Reference,
		Mode:        mode,
		Definition:  d,
		Hash:        d.Hash(),
		Routes:      routes,
		Drain:       time.Duration(drain),
	}
	if !placed.Stateful {
		c.Release, c.Version = request.Release.ID, request.Release.Version
	}
	c.Readiness, c.HealthCheck = d.Check(request.Image)
	return c, nil
}

// render reads the definition of the container of a service from the map
// of the service. The map is that of the service as it applies to one
// server, or, for the manifest of a release, as the configuration states
// it for every server. routed states that the container is one of a
// service with a route: the container of a task is none, also where its
// base service has a route (NET-004).
func (r *reader) render(service *config.Node, names names, digest string, routed bool) Definition {
	return Definition{
		ImageDigest: digest,
		Entrypoint:  r.command(service, "entrypoint", true),
		Command:     r.command(service, "command", false),
		WorkingDir:  r.word(service, "working_dir"),
		Environment: r.environment(service),
		User:        r.word(service, "user"),
		Hostname:    r.required(service, "hostname"),
		Labels:      r.strings(service, "labels"),
		Init:        r.flag(service, "init"),
		Health:      r.health(service, routed),
		Restart:     r.restart(service),
		Stop:        Stop{Signal: r.word(service, "stop_signal"), Timeout: r.period(service, "stop_timeout", true)},
		Resources:   r.resources(service),
		Safety:      r.safety(service),
		Logging:     r.logging(service),
		Networks:    r.networks(service, names, routed),
		Mounts:      r.mounts(service, names),
		SecretFiles: r.secretFiles(service),
	}
}

// secretFiles reads the secrets that a service receives as files
// (docs/spec/12-secrets.md, SCT-017): an entry is the name of a secret,
// which equals a map with only source, or a map with source, target and
// mode. A target that is a file name lies in /run/secrets, and the mode
// is "0400" where the entry names none.
func (r *reader) secretFiles(service *config.Node) []SecretFile {
	held := child(service, keySecrets)
	if held == nil {
		return nil
	}
	if held.Kind != config.KindList {
		r.fail(keySecrets, "is no list")
		return nil
	}
	files := make([]SecretFile, 0, len(held.Items))
	for index, item := range held.Items {
		at := keySecrets + "[" + strconv.Itoa(index) + "]"
		file := SecretFile{Mode: "0400"}
		switch {
		case item != nil && item.Kind == config.KindScalar:
			file.Secret = item.Text
		case item != nil && item.Kind == config.KindMap:
			keys := r.below(at)
			file.Secret = keys.required(item, "source")
			file.Target = keys.word(item, "target")
			if mode := keys.word(item, "mode"); mode != "" {
				file.Mode = mode
			}
			r.take(keys)
		default:
			r.fail(at, "is neither the name of a secret nor a map")
			continue
		}
		if file.Secret == "" {
			r.fail(at, "names no secret")
			continue
		}
		switch {
		case file.Target == "":
			file.Target = SecretsFolder + "/" + file.Secret
		case !strings.HasPrefix(file.Target, "/"):
			file.Target = SecretsFolder + "/" + file.Target
		}
		files = append(files, file)
	}
	return files
}

// refused returns the error of a service that uses a key whose part of
// the definition is not built yet, or nil.
func refused(name string, service *config.Node) error {
	for _, key := range unsupported() {
		if held := child(service, key[0]); held != nil && (len(held.Items) > 0 || len(held.Entries) > 0 || held.Kind == config.KindScalar) {
			return &UnsupportedError{Service: name, Key: key[0], Requirement: key[1]}
		}
	}
	return nil
}

// digestPrefix begins the digest of an image.
const digestPrefix = "sha256:"

// Digest returns the digest that the reference of an image names: what
// follows its last "@", when that is "sha256:" and 64 lower-case
// hexadecimal characters. It reports false for every other reference. The
// part before the "@" is not looked at.
func Digest(reference string) (string, bool) {
	at := strings.LastIndexByte(reference, '@')
	if at <= 0 {
		return "", false
	}
	digest := reference[at+1:]
	characters, found := strings.CutPrefix(digest, digestPrefix)
	if !found || len(characters) != 64 {
		return "", false
	}
	for i := range len(characters) {
		if c := characters[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", false
		}
	}
	return digest, true
}

// names holds the names that the names of networks and volumes are
// composed from (docs/spec/00-overview.md, section 4.1).
type names struct {
	project     string
	environment string
	service     string
}

// namespace returns the beginning of every name of the project and
// environment on a server.
func (n names) namespace() string {
	return n.project + "-" + n.environment + "-"
}

// environment reads the environment variables of a service as they apply
// to the server: plain values and references to secrets.
func (r *reader) environment(service *config.Node) []Variable {
	held := child(service, "environment")
	if held == nil {
		return nil
	}
	if held.Kind != config.KindMap {
		r.fail("environment", "is no map")
		return nil
	}
	variables := make([]Variable, 0, len(held.Entries))
	for _, entry := range held.Entries {
		variable := Variable{Name: entry.Key}
		switch value := entry.Value; {
		case value.Kind == config.KindScalar:
			variable.Value = value.Text
		case value.Kind == config.KindMap && len(value.Entries) == 1 && value.Entries[0].Key == "secret" &&
			value.Entries[0].Value.Kind == config.KindScalar && value.Entries[0].Value.Text != "":
			variable.Secret = value.Entries[0].Value.Text
		default:
			r.fail("environment."+entry.Key, "is neither a string nor a reference to a secret")
		}
		variables = append(variables, variable)
	}
	return variables
}

// health reads the keys under health of a service, among them those of
// the HTTP probe where the service has a route.
func (r *reader) health(service *config.Node, routed bool) Health {
	held := child(service, "health")
	if held == nil {
		r.fail("health", "has no value")
		return Health{}
	}
	keys := r.below("health")
	defer r.take(keys)
	h := Health{
		Disable:          keys.flag(held, "disable"),
		Interval:         keys.period(held, "interval", false),
		Timeout:          keys.period(held, "timeout", false),
		Retries:          keys.count(held, "retries"),
		StartPeriod:      keys.period(held, "start_period", false),
		StartInterval:    keys.period(held, "start_interval", false),
		StablePeriod:     keys.period(held, "stable_period", false),
		ReadinessTimeout: keys.period(held, "readiness_timeout", true),
	}
	// A command that is written as a list is run directly. One that is
	// written as a string is run by the shell of the image, and is one
	// text (SVC-017).
	if command := child(held, "command"); command != nil && command.Kind == config.KindScalar {
		h.Command, h.Shell = []string{command.Text}, true
	} else {
		h.Command = keys.command(held, "command", false)
	}
	if routed {
		sub := &reader{path: r.path}
		h.HTTP = sub.probe(service)
		r.take(sub)
	}
	return h
}

// restart reads the restart policy of a service: one of the four
// policies, or on-failure:<n>.
func (r *reader) restart(service *config.Node) Restart {
	text := r.required(service, "restart")
	policy, retries, limited := strings.Cut(text, ":")
	restart := Restart{Policy: policy}
	switch {
	case !slices.Contains([]string{"no", "always", "unless-stopped", "on-failure"}, policy), limited && policy != "on-failure":
		r.fail("restart", "is no restart policy")
	case limited:
		number, err := strconv.Atoi(retries)
		if err != nil || number < 1 {
			r.fail("restart", "has no number of restarts after on-failure:")
		}
		restart.Retries = number
	}
	return restart
}

// unlimited is the value of pids_limit for a container without a limit of
// processes.
const unlimited = "unlimited"

// resources reads the resource limits of a service. A key without a value
// means no limit (SVC-036).
func (r *reader) resources(service *config.Node) Resources {
	resources := Resources{Memory: r.size(service, "mem_limit")}
	if text := r.word(service, "cpus"); text != "" {
		nano, ok := nanoCPUs(text)
		if !ok {
			r.fail("cpus", "is no decimal number above zero with at most two decimal places")
		}
		resources.NanoCPUs = nano
	}
	if text := r.required(service, "pids_limit"); text != unlimited {
		resources.PidsLimit = r.number(service, "pids_limit")
		if resources.PidsLimit < 1 {
			r.fail("pids_limit", "is neither a number above zero nor unlimited")
		}
	}
	return resources
}

// nanoCPUs returns a number of processors with at most two decimal places
// in billionths of one processor.
func nanoCPUs(text string) (int64, bool) {
	whole, fraction, _ := strings.Cut(text, ".")
	if len(fraction) > 2 || len(whole) > 6 {
		return 0, false
	}
	units, err := strconv.ParseUint(whole, 10, 32)
	if err != nil {
		return 0, false
	}
	hundredths := uint64(0)
	if fraction != "" {
		hundredths, err = strconv.ParseUint((fraction + "0")[:2], 10, 32)
		if err != nil {
			return 0, false
		}
	}
	const billion, hundredth = 1_000_000_000, 10_000_000
	// The number has at most six digits before its point, so the product
	// is far below the largest int64.
	nano := int64(units)*billion + int64(hundredths)*hundredth
	return nano, nano > 0
}

// safety reads the safety settings of a service.
func (r *reader) safety(service *config.Node) Safety {
	safety := Safety{
		NoNewPrivileges: r.flag(service, "no_new_privileges"),
		CapDrop:         r.list(service, "cap_drop"),
		CapAdd:          r.list(service, "cap_add"),
		ReadOnly:        r.flag(service, "read_only"),
		Privileged:      r.flag(service, "privileged"),
		PID:             r.word(service, "pid"),
		Exceptions:      r.list(service, "exceptions"),
	}
	if safety.PID != "" && safety.PID != "host" {
		r.fail("pid", "is not host")
	}
	return safety
}

// logging reads the logging configuration of a service. The effective
// configuration holds the default of every option of the driver.
func (r *reader) logging(service *config.Node) Logging {
	held := child(service, "logging")
	if held == nil {
		r.fail("logging", "has no value")
		return Logging{}
	}
	keys := r.below("logging")
	defer r.take(keys)
	return Logging{Driver: keys.required(held, "driver"), Options: keys.strings(held, "options")}
}

// networks returns the networks of a service (NET-004): the default
// network of the project and environment, on which the container carries
// the name of its service and its further aliases (NET-011, NET-023), the
// external networks, on each of which it carries the alias
// <project>-<environment>-<service> (NET-024), and, for a service with a
// route, the ingress network of the project and environment. The
// definition names no alias there: the upstream alias belongs to one
// container and is set when that container is created (NET-012).
func (r *reader) networks(service *config.Node, names names, routed bool) []Network {
	held := child(service, "network")
	keys := r.below("network")
	defer r.take(keys)
	aliases := append([]string{names.service}, keys.list(held, "aliases")...)
	networks := []Network{{Name: names.namespace() + "default", Aliases: aliases, GatewayPriority: PriorityDefault}}
	for _, external := range keys.list(held, "external") {
		networks = append(networks, Network{Name: external, Aliases: []string{names.namespace() + names.service}, GatewayPriority: PriorityOther})
	}
	if routed {
		networks = append(networks, Network{Name: IngressNetwork(names.project, names.environment), Aliases: []string{}, GatewayPriority: PriorityOther})
	}
	return networks
}

// mounts returns the volumes and bind mounts of a service (DAT-021) and
// its file systems in memory (SVC-040).
func (r *reader) mounts(service *config.Node, names names) []Mount {
	var mounts []Mount
	if volumes := child(service, "volumes"); volumes != nil {
		for i, entry := range volumes.Items {
			at := "volumes[" + strconv.Itoa(i) + "]"
			var mount Mount
			switch entry.Kind {
			case config.KindScalar:
				// SOURCE:TARGET or SOURCE:TARGET:ACCESS. A source that
				// starts with "/" is a path of the server.
				fields := strings.Split(entry.Text, ":")
				if len(fields) != 2 && len(fields) != 3 || (len(fields) == 3 && fields[2] != "ro" && fields[2] != "rw") {
					r.fail(at, "is not of the form SOURCE:TARGET or SOURCE:TARGET:ACCESS")
					continue
				}
				mount = Mount{Type: MountVolume, Source: fields[0], Target: fields[1], ReadOnly: len(fields) == 3 && fields[2] == "ro"}
				if strings.HasPrefix(mount.Source, "/") {
					mount.Type = MountBind
				}
			case config.KindMap:
				entries := r.below(at)
				mount = Mount{
					Type:     entries.required(entry, "type"),
					Source:   entries.required(entry, "source"),
					Target:   entries.required(entry, "target"),
					ReadOnly: entries.flag(entry, "read_only"),
					Shared:   entries.flag(entry, "shared"),
					External: entries.flag(entry, "external"),
				}
				if mount.Type != MountVolume && mount.Type != MountBind {
					entries.fail("type", "is neither volume nor bind")
				}
				r.take(entries)
			default:
				r.fail(at, "is neither a string nor a map")
				continue
			}
			// A managed volume has the name of the project and environment
			// before its own (DAT-022). An external volume and a path of
			// the server are named as they are written.
			if mount.Type == MountVolume && !mount.External {
				mount.Source = names.namespace() + mount.Source
			}
			mounts = append(mounts, mount)
		}
	}
	if tmpfs := child(service, "tmpfs"); tmpfs != nil {
		for i, entry := range tmpfs.Items {
			at := "tmpfs[" + strconv.Itoa(i) + "]"
			mount := Mount{Type: MountTmpfs}
			switch entry.Kind {
			case config.KindScalar:
				mount.Target = entry.Text
			case config.KindMap:
				entries := r.below(at)
				mount.Target = entries.required(entry, "path")
				mount.Size = entries.size(entry, "size")
				r.take(entries)
			default:
				r.fail(at, "is neither a path nor a map")
				continue
			}
			mounts = append(mounts, mount)
		}
	}
	return mounts
}
