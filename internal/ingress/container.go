package ingress

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// State is the state of the ingress of a server (docs/spec/06-ingress.md,
// ING-040).
type State string

// The states of an ingress.
const (
	// NotInstalled: no ingress exists on the server, or a first creation
	// did not end.
	NotInstalled State = "not installed"
	// Running: the ingress container runs and the outcome of the last
	// change is known.
	Running State = "running"
	// NotRunning: the ingress is installed and its container is absent or
	// does not run, or a file that it starts from cannot be read.
	NotRunning State = "not running"
	// Interrupted: the outcome of the last change is unknown.
	Interrupted State = "activation interrupted"
)

// The steps that an error of this package names.
const (
	stepObserve  = "observe the ingress"
	stepCreate   = "create the ingress container"
	stepRemove   = "remove the ingress container"
	stepNetwork  = "create a network of the ingress"
	stepVolume   = "create a volume of the ingress"
	stepAttach   = "attach the ingress to a network"
	stepWrite    = "write the ingress configuration"
	stepActivate = "load the ingress configuration"
	stepSwitch   = "make the traffic switch"
	stepImage    = "check the image of the ingress"
	stepExec     = "start a process in the ingress container"
)

// The safety settings of the ingress container, which are constants of
// the release and not configurable (ING-008), and its kernel settings
// (ING-008, NET-006).
const (
	user      = "10001:10001"
	pidsLimit = 4096

	sysctlPorts       = "net.ipv4.ip_unprivileged_port_start"
	sysctlMigrate     = "net.ipv4.tcp_migrate_req"
	sysctlForwardIPv4 = "net.ipv4.ip_forward"
	sysctlForwardIPv6 = "net.ipv6.conf.all.forwarding"

	// The sizes of the subnets of the edge network (NET-001), and the
	// gateway priority of the attachment that carries the default route
	// and the published ports (NET-004).
	prefixIPv4   = 24
	prefixIPv6   = 64
	priorityEdge = 100
)

// Observed is what Observe read of the ingress of a server.
type Observed struct {
	// State is the state of the ingress.
	State State
	// Live is the live generation, or zero where none could be read.
	Live state.Generation
	// Settings holds the settings of the live generation, or nil where
	// they could not be read.
	Settings *Settings
	// Marker is the marker of the last activation, or nil where none
	// exists or it cannot be read.
	Marker *Marker
	// Container is the ingress container, or nil where none exists.
	Container *engine.ContainerSummary
	// Helpers are the helper containers that exist.
	Helpers []engine.ContainerSummary
	// Collision names a container that has the name of the ingress
	// container without its label, or is empty.
	Collision string
	// Problem states why an installed ingress is not running or why its
	// last change counts as interrupted, or is empty.
	Problem string
}

// FindingError is the error of a condition that the specification names
// as a finding of the ingress.
type FindingError struct {
	Finding check.Finding
}

// Error states what was found.
func (e *FindingError) Error() string {
	return e.Finding.ID + ": " + e.Finding.Observed
}

// finding returns the error of a blocking finding on the server.
func (s *Server) finding(id, observed, expected, remedy string) *FindingError {
	return &FindingError{Finding: check.Finding{
		ID: id, Result: check.Fail, Server: s.Name, Observed: observed, Expected: expected, Remediation: remedy,
	}}
}

// NotRunning returns the finding of an installed ingress whose container
// is absent or does not run (ING-001).
func (s *Server) NotRunning(problem string) *FindingError {
	if problem == "" {
		problem = "its container is absent or does not run"
	}
	return s.finding(check.IngNotRunning,
		"the ingress of "+s.Name+" is installed and does not run: "+problem,
		"an ingress container that runs",
		"run `starshift ingress setup`, which is the command that repairs the ingress; no operation of a project creates, starts or repairs it")
}

// read reads a file of the state directory. found is false for a file
// that does not exist.
func (s *Server) read(ctx context.Context, file string) (content []byte, found bool, err error) {
	content, err = s.Reader.ReadFile(ctx, file)
	switch {
	case err == nil:
		return content, true, nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	}
	return nil, false, err
}

// owned reports whether a container is the ingress container or the helper
// container of starshift: it has the label of the component and the fixed
// name, and no label of a project or environment
// (docs/spec/16-security.md, SEC-023). Any other container with one of
// these labels, such as one that inherited it from its image, is never
// changed or removed.
func owned(c engine.ContainerSummary, component string) bool {
	names := map[string]string{ComponentIngress: ContainerName, ComponentHelper: HelperName}
	_, project := c.Labels[LabelProject]
	_, environment := c.Labels[LabelEnvironment]
	return c.Labels[LabelComponent] == component && c.Name == names[component] && !project && !environment
}

// Container returns the ingress container of the server, in whatever
// state it is, or nil where the server has none. It reads only the list of
// containers, so it needs no state directory.
func (s *Server) Container(ctx context.Context) (*engine.ContainerSummary, error) {
	ctx, cancel := s.deadline(ctx)
	defer cancel()
	listed, err := s.Engine.ContainerList(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, c := range listed {
		if owned(c, ComponentIngress) {
			return &c, nil
		}
	}
	return nil, nil
}

// Observe reads the state of the ingress of the server. It changes
// nothing and needs no lock.
func (s *Server) Observe(ctx context.Context) (Observed, error) {
	var obs Observed
	requestCtx, cancel := s.deadline(ctx)
	listed, err := s.Engine.ContainerList(requestCtx, nil)
	cancel()
	if err != nil {
		return obs, err
	}
	// A file of the state directory that could not be read, for example
	// because the connection was lost, leaves the state unknown.
	read := func(file string) ([]byte, bool, error) {
		content, found, err := s.read(ctx, file)
		if err != nil {
			return nil, false, s.unknown(stepObserve, false, err)
		}
		return content, found, nil
	}
	for _, c := range listed {
		switch {
		case owned(c, ComponentIngress):
			obs.Container = &c
		case owned(c, ComponentHelper):
			obs.Helpers = append(obs.Helpers, c)
		case c.Name == ContainerName:
			obs.Collision = c.ID
		}
	}

	markerText, hasMarker, err := read(state.ActivationFile)
	if err != nil {
		return obs, err
	}
	liveText, hasLive, err := read(state.LiveFile)
	if err != nil {
		return obs, err
	}
	markerReadable := false
	if hasMarker {
		if marker, err := DecodeMarker(markerText); err == nil {
			obs.Marker, markerReadable = &marker, true
		}
	}
	if hasLive {
		if live, ok := generationOf(liveText); ok {
			obs.Live = live
			if text, found, err := read(live.SettingsFile()); err != nil {
				return obs, err
			} else if found {
				if settings, err := DecodeSettings(live.SettingsFile(), text); err == nil {
					obs.Settings = &settings
				}
			}
		}
	}
	switch {
	case !hasMarker && !hasLive:
		obs.State = NotInstalled
	case markerReadable && obs.Marker.State == MarkerStarted && obs.Marker.Previous == nil:
		// A first creation that did not end.
		obs.State = NotInstalled
	case !markerReadable:
		obs.State, obs.Problem = Interrupted, "the record of the last change, "+state.ActivationFile+", is missing or cannot be read"
	case obs.Marker.State == MarkerStarted:
		obs.State, obs.Problem = Interrupted, "the outcome of the last change of the ingress was not recorded"
	case obs.Live == 0:
		obs.State, obs.Problem = NotRunning, "the file "+state.LiveFile+", which the ingress starts from, is missing or cannot be read"
	case obs.Settings == nil:
		obs.State, obs.Problem = NotRunning, "the settings of the active generation, "+obs.Live.SettingsFile()+", are missing or cannot be read"
	case obs.Container == nil:
		obs.State, obs.Problem = NotRunning, "its container is absent"
	case obs.Container.State != engine.StateRunning:
		obs.State, obs.Problem = NotRunning, fmt.Sprintf("its container is in the state %q", obs.Container.State)
	default:
		obs.State = Running
	}
	return obs, nil
}

// Settle is the first act of every operation that has obtained the
// server-wide lock (docs/design/ingress.md, section 4.1). It removes a
// helper container, and it replaces the ingress container when the
// outcome of the last change is unknown (ING-018). It returns what the
// ingress is afterwards: the caller creates an ingress that is not
// installed where it needs one, and refuses one that does not run.
func (s *Server) Settle(ctx context.Context) (Observed, error) {
	obs, err := s.Observe(ctx)
	if err != nil {
		if lost(err) {
			return obs, s.unknown(stepObserve, false, err)
		}
		return obs, err
	}
	for _, helper := range obs.Helpers {
		if err := s.removeForced(ctx, helper.ID); err != nil {
			return obs, err
		}
	}
	obs.Helpers = nil
	if obs.Collision != "" {
		return obs, s.finding(check.NameCollision,
			"a container named "+ContainerName+" exists on "+s.Name+" without the label "+LabelComponent+"="+ComponentIngress+", or with the label of a project or environment",
			"the name "+ContainerName+" is free, or held by the ingress container of starshift",
			"remove or rename that container on the server; starshift never uses, changes or removes it")
	}
	if obs.State != Interrupted {
		return obs, nil
	}
	if err := s.replace(ctx, obs); err != nil {
		return obs, err
	}
	again, err := s.Observe(ctx)
	if err != nil {
		return again, s.unknown(stepObserve, true, err)
	}
	return again, nil
}

// removeForced removes a container with force, until the daemon confirms
// (docs/design/design.md, rule R2, step 3): it is the barrier after which
// no process in the container runs or starts (F-658, F-665). A container
// that does not exist counts as removed.
func (s *Server) removeForced(ctx context.Context, id string) error {
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		if err := s.Lock.Check(ctx); err != nil {
			return s.unknown(stepRemove, false, err)
		}
		requestCtx, cancel := s.deadline(ctx)
		err := s.Engine.ContainerRemove(requestCtx, id, engine.RemoveOptions{Force: true, Volumes: true})
		cancel()
		var missing *engine.NotFoundError
		switch {
		case err == nil, errors.As(err, &missing):
			return nil
		case lost(err):
			return s.unknown(stepRemove, true, err)
		}
		last = err
		if err := s.Clock.Sleep(ctx, pause); err != nil {
			return s.unknown(stepRemove, true, err)
		}
	}
	return s.unknown(stepRemove, true, fmt.Errorf("the removal was not confirmed in 3 attempts: %w", last))
}

// writeMarker writes the marker of an activation.
func (s *Server) writeMarker(ctx context.Context, kind string, generation state.Generation, previous *state.Generation, markerState string) error {
	content, err := Marker{
		Format: state.Format, Operation: s.Operation, Kind: kind, Generation: generation, Previous: previous,
		State: markerState, Written: s.Clock.Now().UTC().Truncate(time.Second),
	}.Encode()
	if err != nil {
		return err
	}
	return s.Directory.WriteFile(ctx, state.ActivationFile, content)
}

// replace replaces the ingress container after a change with unknown
// outcome (docs/design/ingress.md, section 4.3). The new container starts
// from the generation that live.caddy names, and the change counts as
// made or as not made by that generation.
func (s *Server) replace(ctx context.Context, obs Observed) error {
	// Step C1.
	if obs.Live == 0 || obs.Settings == nil {
		return s.NotRunning(obs.Problem + "; the file " + state.LiveFile + " or the settings of its generation cannot be read")
	}
	marker := Marker{Kind: KindContainer, Generation: obs.Live, Previous: &obs.Live}
	if obs.Marker != nil && obs.Marker.State == MarkerStarted {
		marker = *obs.Marker
	} else if err := s.writeMarker(ctx, KindContainer, obs.Live, &obs.Live, MarkerStarted); err != nil {
		return s.unknown(stepWrite, false, err)
	}
	// Step C2: the barrier. No reload of an earlier holder can run or
	// start afterwards.
	if obs.Container != nil {
		if err := s.removeForced(ctx, obs.Container.ID); err != nil {
			return err
		}
	}
	// Steps C3 and C4, and C5 with the previous generation.
	live, settings := obs.Live, *obs.Settings
	failure := s.run(ctx, live, settings)
	var stopped *UnknownError
	if errors.As(failure, &stopped) {
		return failure
	}
	if failure != nil && marker.Previous != nil && *marker.Previous != live {
		previous := *marker.Previous
		text, found, err := s.read(ctx, previous.MainFile())
		settingsText, hasSettings, errSettings := s.read(ctx, previous.SettingsFile())
		if err == nil && errSettings == nil && found && hasSettings {
			if earlier, err := DecodeSettings(previous.SettingsFile(), settingsText); err == nil {
				if err := s.Directory.WriteFile(ctx, state.LiveFile, text); err != nil {
					return s.unknown(stepWrite, true, err)
				}
				live, settings = previous, earlier
				failure = s.run(ctx, live, settings)
				if errors.As(failure, &stopped) {
					return failure
				}
			}
		}
	}
	// Step C6.
	if failure != nil {
		return s.NotRunning("a new ingress container failed its check: " + failure.Error())
	}
	outcome := MarkerRejected
	if live == marker.Generation {
		outcome = MarkerDone
	}
	if err := s.writeMarker(ctx, marker.Kind, marker.Generation, marker.Previous, outcome); err != nil {
		return s.unknown(stepWrite, true, err)
	}
	return nil
}

// run creates the ingress container from the settings of a generation,
// starts it and checks it (steps C3 and C4). When a step fails, the
// container is removed with force. An error that is no *UnknownError
// states the failed check.
func (s *Server) run(ctx context.Context, live state.Generation, settings Settings) error {
	id, err := s.start(ctx, settings)
	if err != nil {
		var stopped *UnknownError
		if errors.As(err, &stopped) {
			return err
		}
		if id != "" {
			if removal := s.removeForced(ctx, id); removal != nil {
				return removal
			}
		}
		return err
	}
	if err := s.verify(ctx, id, live, settings); err != nil {
		var stopped *UnknownError
		if errors.As(err, &stopped) {
			return err
		}
		if removal := s.removeForced(ctx, id); removal != nil {
			return removal
		}
		return err
	}
	return nil
}

// networks returns the networks that a new ingress container is attached
// to: the edge network with the highest gateway priority, and the ingress
// network of every project and environment that starshift manages on the
// server, found by label (docs/design/ingress.md, section 7.1; NET-005).
// A network without the labels, or one that is not internal, is never
// attached.
func (s *Server) networks(ctx context.Context) ([]engine.Attachment, error) {
	requestCtx, cancel := s.deadline(ctx)
	listed, err := s.Engine.NetworkList(requestCtx, nil)
	cancel()
	if err != nil {
		return nil, err
	}
	attachments := []engine.Attachment{{Network: EdgeNetwork, GatewayPriority: priorityEdge}}
	var names []string
	for _, network := range listed {
		project, environment := network.Labels[LabelProject], network.Labels[LabelEnvironment]
		if project == "" || environment == "" || !network.Internal || network.Name != project+"-"+environment+"-ingress" {
			continue
		}
		names = append(names, network.Name)
	}
	slices.Sort(names)
	for _, name := range names {
		attachments = append(attachments, engine.Attachment{Network: name})
	}
	return attachments, nil
}

// Ports returns the port bindings that the settings define (ING-005).
func (s Settings) Ports() []engine.Port {
	if !s.Publish {
		return nil
	}
	var ports []engine.Port
	for _, address := range s.Addresses {
		ports = append(ports,
			engine.Port{HostIP: address, HostPort: s.HTTPPort, ContainerPort: httpPort, Protocol: "tcp"},
			engine.Port{HostIP: address, HostPort: s.HTTPSPort, ContainerPort: httpsPort, Protocol: "tcp"})
		if s.HTTP3 {
			ports = append(ports, engine.Port{HostIP: address, HostPort: s.HTTPSPort, ContainerPort: httpsPort, Protocol: "udp"})
		}
	}
	return ports
}

// spec returns what the ingress container is created from
// (docs/design/ingress.md, section 7.1; ING-004 to ING-008): the settings
// of the live generation, the constants of the release, and the networks
// found on the server.
func (s *Server) spec(settings Settings, networks []engine.Attachment) engine.ContainerSpec {
	sysctls := map[string]string{sysctlPorts: "0", sysctlMigrate: "1", sysctlForwardIPv4: "0"}
	if settings.IPv6 {
		sysctls[sysctlForwardIPv6] = "0"
	}
	content, _ := settings.Encode()
	return engine.ContainerSpec{
		Name:    ContainerName,
		Image:   settings.Image,
		Command: []string{"caddy", "run", "--config", ConfigDir + "/live.caddy", "--adapter", "caddyfile"},
		User:    user,
		Labels: map[string]string{
			LabelComponent: ComponentIngress,
			LabelHash:      "1:" + digestOf(content),
			LabelOperation: s.Operation,
		},
		RestartPolicy: engine.RestartUnlessStopped,
		StopTimeout:   settings.Stop(),
		Resources:     engine.Resources{Memory: settings.MemLimit, PidsLimit: pidsLimit},
		Security: engine.Security{
			NoNewPrivileges: true,
			CapDrop:         []string{"ALL"},
			ReadOnly:        true,
			Sysctls:         sysctls,
		},
		Logging: engine.Logging{Driver: "local", Options: map[string]string{
			"max-size": strconv.FormatInt(settings.LogMaxSize, 10),
			"max-file": strconv.Itoa(settings.LogMaxFiles),
			"compress": "true",
		}},
		Networks: networks,
		Mounts: []engine.Mount{
			{Type: engine.MountVolume, Source: DataVolume, Target: "/data"},
			{Type: engine.MountVolume, Source: ConfigVolume, Target: "/config"},
			{Type: engine.MountBind, Source: strings.TrimSuffix(s.Root, "/") + "/" + state.IngressDir, Target: ConfigDir, ReadOnly: true},
			{Type: engine.MountTmpfs, Target: "/tmp"},
		},
		Ports: settings.Ports(),
	}
}

// start creates the ingress container and starts it once (step C3). It
// returns the identifier of a container that was created, also with an
// error of the start.
func (s *Server) start(ctx context.Context, settings Settings) (string, error) {
	networks, err := s.networks(ctx)
	if err != nil {
		if lost(err) {
			return "", s.unknown(stepCreate, true, err)
		}
		return "", fmt.Errorf("the networks of the server could not be listed: %w", err)
	}
	if err := s.Lock.Check(ctx); err != nil {
		return "", s.unknown(stepCreate, true, err)
	}
	requestCtx, cancel := s.deadline(ctx)
	id, err := s.Engine.ContainerCreate(requestCtx, s.spec(settings, networks))
	cancel()
	var unanswered *engine.NoAnswerError
	switch {
	case err == nil:
	case errors.As(err, &unanswered):
		// The container may exist (F-514): the next holder of the lock
		// finds the marker and replaces it.
		return "", s.unknown(stepCreate, true, err)
	default:
		return "", fmt.Errorf("the ingress container could not be created: %w", err)
	}
	if err := s.Lock.Check(ctx); err != nil {
		return id, s.unknown(stepCreate, true, err)
	}
	requestCtx, cancel = s.deadline(ctx)
	err = s.Engine.ContainerStart(requestCtx, id)
	cancel()
	switch {
	case err == nil:
		return id, nil
	case errors.As(err, &unanswered):
		return id, s.unknown(stepCreate, true, err)
	}
	return id, fmt.Errorf("the ingress container could not be started: %w", err)
}

// reload returns the command that loads a generation by the path of its
// own main file (docs/design/ingress.md, section 3).
func reload(n state.Generation) []string {
	return []string{"caddy", "reload", "--config", ConfigDir + "/gen/" + strconv.FormatUint(uint64(n), 10) + "/Caddyfile", "--adapter", "caddyfile"}
}

// verify checks a new ingress container (step C4; ING-043): it has
// loaded the stored configuration within 30s, it runs and has not
// restarted 5s after its start, and its port bindings are those that the
// settings define. No binding refers to the port of the administration
// endpoint (ING-009).
func (s *Server) verify(ctx context.Context, id string, live state.Generation, settings Settings) error {
	inspect := func() (engine.Container, error) {
		requestCtx, cancel := s.deadline(ctx)
		defer cancel()
		return s.Engine.ContainerInspect(requestCtx, id)
	}
	first, err := inspect()
	switch {
	case lost(err):
		return s.unknown(stepCreate, true, err)
	case err != nil:
		return fmt.Errorf("the new ingress container could not be observed: %w", err)
	case first.State != engine.StateRunning:
		return fmt.Errorf("the new ingress container is in the state %q, with the exit code %d", first.State, first.ExitCode)
	}
	// An unchanged configuration is answered with success (F-683), so
	// the status 0 shows that Caddy runs the live generation.
	began := s.Clock.Now()
	var last string
	for loaded := false; !loaded; {
		result, err := s.exec(ctx, id, requestTimeout, false, reload(live)...)
		switch {
		case err == nil && result.code == 0:
			loaded = true
			continue
		case lost(err):
			return s.unknown(stepCreate, true, err)
		case err != nil:
			last = err.Error()
		default:
			last = lastLine(result.stderr)
		}
		if s.Clock.Now().Sub(began) >= loadTime {
			return fmt.Errorf("the new ingress container did not load the stored configuration within %s: %s", loadTime, last)
		}
		if err := s.Clock.Sleep(ctx, pause); err != nil {
			return s.unknown(stepCreate, true, err)
		}
	}
	if rest := settleTime - s.Clock.Now().Sub(began); rest > 0 {
		if err := s.Clock.Sleep(ctx, rest); err != nil {
			return s.unknown(stepCreate, true, err)
		}
	}
	second, err := inspect()
	switch {
	case lost(err):
		return s.unknown(stepCreate, true, err)
	case err != nil:
		return fmt.Errorf("the new ingress container could not be observed: %w", err)
	case second.State != engine.StateRunning || !second.StartedAt.Equal(first.StartedAt):
		return fmt.Errorf("the new ingress container restarted or stopped within %s of its start", settleTime)
	}
	return s.bound(second, settings)
}

// bound compares the port bindings of the ingress container with those that
// the settings define (ING-005). No binding refers to the port of the
// administration endpoint (ING-009).
func (s *Server) bound(container engine.Container, settings Settings) error {
	if want, got := bindings(settings.Ports()), bindings(container.Ports); !slices.Equal(want, got) {
		return &FindingError{Finding: check.Finding{
			ID: check.NetBindingMismatch, Result: check.Fail, Server: s.Name,
			Observed:    "the ingress container of " + s.Name + " has the port bindings " + strings.Join(got, ", "),
			Expected:    "the port bindings " + strings.Join(want, ", "),
			Remediation: "free the ports on the server, or change the keys bind, http_port and https_port under ingress, then run the command again",
		}}
	}
	for _, port := range container.Ports {
		if port.ContainerPort == 2019 {
			return s.finding(check.IngAdminExposed,
				"the ingress container of "+s.Name+" has a binding for the port 2019 of the administration endpoint",
				"no binding refers to the container port 2019",
				"run `starshift ingress setup`, which replaces the ingress container")
		}
	}
	return nil
}

// bindings returns port bindings as sorted texts, each once.
func bindings(ports []engine.Port) []string {
	texts := make([]string, 0, len(ports))
	for _, port := range ports {
		texts = append(texts, fmt.Sprintf("%s:%d->%d/%s", port.HostIP, port.HostPort, port.ContainerPort, port.Protocol))
	}
	slices.Sort(texts)
	return slices.Compact(texts)
}

// edge returns what the edge network is created from (NET-001).
func (s *Server) edge(ipv6 bool) engine.NetworkSpec {
	spec := engine.NetworkSpec{Name: EdgeNetwork, IPv4Prefix: prefixIPv4, GatewayMode: engine.GatewayNAT}
	if ipv6 {
		spec.IPv6Prefix = prefixIPv6
	}
	text := "bridge|internal=false|ipv4=/" + strconv.Itoa(spec.IPv4Prefix) + "|ipv6=/" + strconv.Itoa(spec.IPv6Prefix) + "|gateway=" + spec.GatewayMode
	spec.Labels = map[string]string{LabelComponent: ComponentIngress, LabelOperation: s.Operation, LabelHash: "1:" + digestOf([]byte(text))}
	return spec
}

// collision returns the finding of an object that has a needed name and
// not the labels of its owner (ING-001, NET-002).
func (s *Server) collision(kind, name, owner string) *FindingError {
	return s.finding(check.NameCollision,
		"the "+kind+" "+name+" exists on "+s.Name+" without the labels of "+owner,
		"the name "+name+" is free, or held by the "+kind+" of "+owner,
		"remove or rename the "+kind+" on the server; starshift never uses, changes or removes it")
}

// network returns the network of a name, or nil where none exists.
func (s *Server) network(ctx context.Context, name string) (*engine.Network, error) {
	requestCtx, cancel := s.deadline(ctx)
	listed, err := s.Engine.NetworkList(requestCtx, nil)
	cancel()
	if err != nil {
		return nil, err
	}
	for _, network := range listed {
		if network.Name == name {
			return &network, nil
		}
	}
	return nil, nil
}

// ensureNetwork creates a network where it is missing and returns the
// network. owned reports whether a network that exists under the name is
// the wanted one. A network that another request created in the meantime
// is used when it is owned (F-677).
func (s *Server) ensureNetwork(ctx context.Context, spec engine.NetworkSpec, kind, owner string, owned func(engine.Network) bool) (engine.Network, error) {
	for attempt := 1; ; attempt++ {
		existing, err := s.network(ctx, spec.Name)
		switch {
		case lost(err):
			return engine.Network{}, s.unknown(stepNetwork, false, err)
		case err != nil:
			return engine.Network{}, fmt.Errorf("the networks of the server could not be listed: %w", err)
		case existing != nil && !owned(*existing):
			return engine.Network{}, s.collision(kind, spec.Name, owner)
		case existing != nil:
			return *existing, nil
		}
		if err := s.Lock.Check(ctx); err != nil {
			return engine.Network{}, s.unknown(stepNetwork, false, err)
		}
		requestCtx, cancel := s.deadline(ctx)
		_, err = s.Engine.NetworkCreate(requestCtx, spec)
		cancel()
		var conflict *engine.ConflictError
		switch {
		case err == nil:
		case lost(err):
			return engine.Network{}, s.unknown(stepNetwork, true, err)
		case errors.As(err, &conflict) && conflict.Reason == engine.ConflictNameInUse && attempt < 3:
		default:
			return engine.Network{}, fmt.Errorf("the network %s could not be created: %w", spec.Name, err)
		}
	}
}

// NetworkName returns the name of the ingress network of a project and
// environment (docs/spec/00-overview.md, section 4.1).
func NetworkName(namespace state.Namespace) string {
	return namespace.Project() + "-" + namespace.Environment() + "-ingress"
}

// EnsureNetwork creates the ingress network of a project and environment
// where the server holds none (NET-002): an internal network with the
// labels of the project and environment. A network of that name that is
// not internal or lacks the labels is never used (NET-003).
func (s *Server) EnsureNetwork(ctx context.Context, namespace state.Namespace, ipv6 bool) (engine.Network, error) {
	spec := engine.NetworkSpec{Name: NetworkName(namespace), Internal: true, IPv4Prefix: prefixIPv4}
	if ipv6 {
		spec.IPv6Prefix = prefixIPv6
	}
	text := "bridge|internal=true|ipv4=/" + strconv.Itoa(spec.IPv4Prefix) + "|ipv6=/" + strconv.Itoa(spec.IPv6Prefix) + "|gateway="
	spec.Labels = map[string]string{
		LabelProject: namespace.Project(), LabelEnvironment: namespace.Environment(),
		LabelOperation: s.Operation, LabelHash: "1:" + digestOf([]byte(text)),
	}
	network, err := s.ensureNetwork(ctx, spec, "network", "the project and environment", func(n engine.Network) bool {
		return n.Labels[LabelProject] == namespace.Project() && n.Labels[LabelEnvironment] == namespace.Environment()
	})
	if err != nil {
		return engine.Network{}, err
	}
	if !network.Internal {
		return engine.Network{}, s.finding(check.NetIngressNotInternal,
			"the ingress network "+network.Name+" on "+s.Name+" is not internal",
			"an internal network",
			"remove the project and environment from the server with `starshift remove`, then deploy again: the network is created anew")
	}
	return network, nil
}

// Attach attaches the ingress container to an ingress network
// (docs/design/ingress.md, section 7.5; NET-005). The request gives no
// gateway priority, so the default route and the port bindings stay on
// the edge network (F-681). After the request, answered or not, the
// container is inspected, and the inspection decides.
func (s *Server) Attach(ctx context.Context, container string, network engine.Network) error {
	attached := func() (bool, error) {
		requestCtx, cancel := s.deadline(ctx)
		defer cancel()
		inspected, err := s.Engine.ContainerInspect(requestCtx, container)
		if err != nil {
			return false, err
		}
		for _, attachment := range inspected.Networks {
			if attachment.NetworkID == network.ID || attachment.Network == network.Name {
				return true, nil
			}
		}
		return false, nil
	}
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		done, err := attached()
		switch {
		case lost(err):
			return s.unknown(stepAttach, attempt > 1, err)
		case err != nil:
			return fmt.Errorf("the ingress container could not be observed: %w", err)
		case done:
			return nil
		}
		if err := s.Lock.Check(ctx); err != nil {
			return s.unknown(stepAttach, attempt > 1, err)
		}
		requestCtx, cancel := s.deadline(ctx)
		last = s.Engine.NetworkConnect(requestCtx, network.ID, container)
		cancel()
		if lost(last) {
			return s.unknown(stepAttach, true, last)
		}
	}
	if done, err := attached(); err == nil && done {
		return nil
	}
	return fmt.Errorf("the ingress container could not be attached to the network %s: %w", network.Name, last)
}

// Addresses returns the addresses of the server that the ports of the
// ingress are bound to, for a value of ingress.bind: "public",
// "loopback", or a list of addresses separated by commas. On a server
// without IPv6 only the address of IPv4 is bound (NET-027).
func Addresses(bind string, ipv6 bool) []string {
	switch bind {
	case "public":
		if ipv6 {
			return []string{"0.0.0.0", "::"}
		}
		return []string{"0.0.0.0"}
	case "loopback":
		if ipv6 {
			return []string{"127.0.0.1", "::1"}
		}
		return []string{"127.0.0.1"}
	}
	var addresses []string
	for _, address := range strings.Split(bind, ",") {
		if address = strings.TrimSpace(address); address != "" {
			addresses = append(addresses, address)
		}
	}
	return addresses
}

// Create creates the ingress of a server that has none
// (docs/design/ingress.md, section 7.2; ING-012): the edge network, the
// two volumes, a configuration without routes and the container. It
// always starts from its first step: what an earlier attempt left is
// removed or used again. The digest of the image was established before,
// and settings names it. If the new container fails its check, it is
// removed and the ingress stays not installed.
func (s *Server) Create(ctx context.Context, settings Settings) error {
	// Step 1.
	requestCtx, cancel := s.deadline(ctx)
	listed, err := s.Engine.ContainerList(requestCtx, nil)
	cancel()
	switch {
	case lost(err):
		return s.unknown(stepObserve, false, err)
	case err != nil:
		return fmt.Errorf("the containers of the server could not be listed: %w", err)
	}
	for _, c := range listed {
		switch {
		case owned(c, ComponentIngress), owned(c, ComponentHelper):
			if err := s.removeForced(ctx, c.ID); err != nil {
				return err
			}
		case c.Name == ContainerName:
			return s.collision("container", ContainerName, "the ingress")
		}
	}
	if _, err := s.ensureNetwork(ctx, s.edge(settings.IPv6), "network", "the ingress", func(n engine.Network) bool {
		return n.Labels[LabelComponent] == ComponentIngress
	}); err != nil {
		return err
	}
	for _, name := range []string{DataVolume, ConfigVolume} {
		if err := s.Lock.Check(ctx); err != nil {
			return s.unknown(stepVolume, true, err)
		}
		requestCtx, cancel := s.deadline(ctx)
		volume, err := s.Engine.VolumeCreate(requestCtx, engine.VolumeSpec{Name: name, Labels: map[string]string{
			LabelComponent: ComponentIngress, LabelOperation: s.Operation, LabelHash: "1:" + digestOf([]byte("volume|"+name)),
		}})
		cancel()
		switch {
		case lost(err):
			return s.unknown(stepVolume, true, err)
		case err != nil:
			return fmt.Errorf("the volume %s could not be created: %w", name, err)
		case volume.Labels[LabelComponent] != ComponentIngress:
			// An existing volume is returned with its own labels (F-667).
			return s.collision("volume", name, "the ingress")
		}
	}
	if err := s.hold(ctx, settings.Image); err != nil {
		return err
	}

	// Step 2. The number is the highest present plus 1, which is 1 on a
	// server that never had an ingress.
	n, err := s.next(ctx)
	if err != nil {
		return s.unknown(stepWrite, true, err)
	}
	settings.Format, settings.Operation = state.Format, s.Operation
	content, err := settings.Encode()
	if err != nil {
		return err
	}
	main := []byte(mainFile(n, settings, s.ACME))
	writes := []func() error{
		func() error { return s.Directory.MakeDir(ctx, n.SitesDir()) },
		func() error { return s.Directory.MakeDir(ctx, UpstreamsDir) },
		func() error { return s.Directory.WriteFile(ctx, n.MainFile(), main) },
		func() error { return s.Directory.WriteFile(ctx, n.SettingsFile(), content) },
		func() error { return s.writeMarker(ctx, KindContainer, n, nil, MarkerStarted) },
		func() error { return s.Directory.WriteFile(ctx, state.LiveFile, main) },
	}
	for _, write := range writes {
		if err := write(); err != nil {
			return s.unknown(stepWrite, true, err)
		}
	}

	// Step 3.
	if err := s.run(ctx, n, settings); err != nil {
		var stopped *UnknownError
		if errors.As(err, &stopped) {
			return err
		}
		if removal := s.Directory.RemoveFile(ctx, state.LiveFile); removal != nil {
			return s.unknown(stepWrite, true, removal)
		}
		return &CreationError{Server: s.Name, Cause: err}
	}
	if err := s.writeMarker(ctx, KindContainer, n, nil, MarkerDone); err != nil {
		return s.unknown(stepWrite, true, err)
	}
	return nil
}

// CreationError reports that the new ingress container of a creation
// failed its check. It was removed, and the ingress is not installed
// (ING-012).
type CreationError struct {
	Server string
	Cause  error
}

// Error names the server and the failed check.
func (e *CreationError) Error() string {
	return fmt.Sprintf("the ingress of %s was not created: %v", e.Server, e.Cause)
}

// Unwrap returns the failed check.
func (e *CreationError) Unwrap() error { return e.Cause }

// next returns the number of the next generation: the highest number
// present plus 1 (docs/design/ingress.md, section 2).
func (s *Server) next(ctx context.Context) (state.Generation, error) {
	names, err := s.Reader.ReadDir(ctx, state.GenerationsDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	var highest uint64
	for _, name := range names {
		if n, err := strconv.ParseUint(name, 10, 63); err == nil && n > highest {
			highest = n
		}
	}
	return state.Generation(highest + 1), nil
}
