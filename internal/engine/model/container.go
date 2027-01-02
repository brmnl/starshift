package model

import (
	"bytes"
	"cmp"
	"context"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// anonymousLabel is the label that the engine sets on a volume that was
// created without a name (F-669).
const anonymousLabel = "com.docker.volume.anonymous"

// maxHostname is the highest number of bytes of a host name (F-722).
const maxHostname = 64

// unreadableDriver is the logging driver whose log is never readable
// (F-674).
const unreadableDriver = "none"

// container is one container of the model.
type container struct {
	id   string
	name string
	// seq orders the containers by their creation.
	seq         int
	image       string
	imageID     string
	labels      map[string]string
	policy      engine.RestartPolicy
	stopSignal  string
	stopTimeout time.Duration
	// definition holds the properties that the model keeps as the request
	// gave them and returns with an inspection: those that kept copies.
	// Every other property of a request has a field of its own here.
	definition engine.ContainerSpec
	// networks holds the aliases and the gateway priority of the
	// container on each network, by the identifier of the network.
	// absent holds the same for each network that does not exist, by the
	// name or the identifier under which a request named it (F-748,
	// F-780, F-789).
	networks map[string]engine.Attachment
	absent   map[string]engine.Attachment
	mounts   []engine.Mount
	ports    []engine.Port
	program  Process
	paths    map[string]engine.PathStat
	// complete, files and imageUser are Complete, Files and User of the
	// image.
	complete  bool
	files     map[string]string
	imageUser string

	state      engine.State
	health     engine.Health
	exitCode   int
	startedAt  time.Time
	finishedAt time.Time
	// createdAt is the time of the creation, and restartCount the number
	// of starts by the restart manager (F-1030, F-1031).
	createdAt    time.Time
	restartCount int
	// exitDue states that the process ends at exitAt with exitCodeDue.
	exitDue     bool
	exitAt      time.Time
	exitCodeDue int
	// cancelled states that a request cancelled the restart manager
	// (F-522); manual that a request killed the container (F-524).
	cancelled bool
	manual    bool
	backoff   time.Duration
	restartAt time.Time

	log     []string
	uploads []Upload
}

// Upload is one archive that a request extracted into a container.
type Upload struct {
	// Path is the directory of the container that received the archive.
	Path string
	// Archive is the archive as it was sent.
	Archive []byte
}

// lookup returns the container with an identifier. A request names a
// container by its identifier (design, rule R1): the model knows no
// container by its name.
func (s *Server) lookup(id string) (*container, bool) {
	c, ok := s.containers[id]
	return c, ok
}

// missing returns the answer of a request that names a container which
// does not exist: 404 with the identifier that the request gave.
func missing(id string) error {
	return &engine.NotFoundError{Kind: engine.KindContainer, ID: id}
}

// ContainerList returns the containers in every state that carry the
// labels, in the order of their creation.
func (s *Server) ContainerList(ctx context.Context, labels map[string]string) ([]engine.ContainerSummary, error) {
	if err := s.enter(ctx, "ContainerList"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	var found []*container
	for _, c := range s.containers {
		if matches(c.labels, labels) {
			found = append(found, c)
		}
	}
	slices.SortFunc(found, func(a, b *container) int { return cmp.Compare(a.seq, b.seq) })
	summaries := make([]engine.ContainerSummary, 0, len(found))
	for _, c := range found {
		summaries = append(summaries, engine.ContainerSummary{
			ID:      c.id,
			Name:    c.name,
			Image:   c.image,
			Labels:  copyLabels(c.labels),
			State:   c.state,
			Mounts:  slices.Clone(c.mounts),
			Created: c.createdAt.Truncate(time.Second),
		})
	}
	return summaries, nil
}

// ContainerInspect returns a container. The state, the exit status and
// the start time of a container that has exited stay readable until it is
// removed (F-121).
func (s *Server) ContainerInspect(ctx context.Context, id string) (engine.Container, error) {
	if err := s.enter(ctx, "ContainerInspect"); err != nil {
		return engine.Container{}, err
	}
	defer s.mu.Unlock()
	// An unknown container answers 404 (F-740).
	c, ok := s.lookup(id)
	if !ok {
		return engine.Container{}, missing(id)
	}
	inspected := engine.Container{
		ID:            c.id,
		Name:          c.name,
		Image:         c.image,
		Labels:        copyLabels(c.labels),
		State:         c.state,
		Health:        c.healthAt(s.clock.Now()),
		ExitCode:      c.exitCode,
		StartedAt:     c.startedAt,
		FinishedAt:    c.finishedAt,
		Created:       c.createdAt,
		RestartCount:  c.restartCount,
		RestartPolicy: c.policy,
		StopSignal:    c.stopSignal,
		StopTimeout:   c.stopTimeout,
		Mounts:        slices.Clone(c.mounts),
		Ports:         slices.Clone(c.ports),
	}
	// The properties of the definition are returned as the creation gave
	// them. An image of the model states no entry point, command, working
	// directory or environment, so nothing of these is merged in; the
	// user of an image that states one is the user of a container that
	// names none (F-1203). The environment is stored in the configuration
	// of the container and returned by an inspection (F-147).
	definition := kept(c.definition)
	inspected.Entrypoint = definition.Entrypoint
	inspected.Command = definition.Command
	inspected.WorkingDir = definition.WorkingDir
	inspected.Environment = definition.Environment
	inspected.User = definition.User
	if inspected.User == "" {
		inspected.User = c.imageUser
	}
	inspected.Hostname = definition.Hostname
	inspected.Init = definition.Init
	inspected.HealthCheck = definition.HealthCheck
	inspected.Resources = definition.Resources
	inspected.Security = definition.Security
	inspected.Logging = definition.Logging
	for id, attachment := range c.networks {
		// The engine states the identifier of a network once the
		// container was started (F-790).
		if !c.startedAt.IsZero() {
			attachment.NetworkID = id
		}
		attachment.Network = s.networks[id].name
		attachment.Aliases = slices.Clone(attachment.Aliases)
		inspected.Networks = append(inspected.Networks, attachment)
	}
	// A network that does not exist stays an entry of the container,
	// under the name that a request gave (F-748, F-780, F-789).
	for name, attachment := range c.absent {
		attachment.Network = name
		attachment.Aliases = slices.Clone(attachment.Aliases)
		inspected.Networks = append(inspected.Networks, attachment)
	}
	slices.SortFunc(inspected.Networks, func(a, b engine.Attachment) int { return cmp.Compare(a.Network, b.Network) })
	return inspected, nil
}

// ContainerCreate creates a container in the state created.
func (s *Server) ContainerCreate(ctx context.Context, spec engine.ContainerSpec) (string, error) {
	const request = "ContainerCreate"
	if err := s.enter(ctx, request); err != nil {
		return "", err
	}
	defer s.mu.Unlock()
	// The engine checks the pattern of a name and no maximum length
	// (F-718), and answers 400 for a name that breaks it (F-793).
	if !validName(spec.Name) {
		return "", &engine.ResponseError{Status: 400, Message: "Invalid container name (" + spec.Name + "), only [a-zA-Z0-9][a-zA-Z0-9_.-] are allowed"}
	}
	// An explicit host name of more than 64 bytes fails the creation
	// (F-722) with the status 400 (F-793).
	if len(spec.Hostname) > maxHostname {
		return "", &engine.ResponseError{Status: 400, Message: "hostname " + strconv.Quote(spec.Hostname) + " is too long (maximum 64 bytes)"}
	}
	// The policy on-failure takes a limit of restarts (F-089). No fact
	// states what the restart manager does at the limit, or what the
	// engine answers to a limit under another policy.
	if spec.RestartRetries != 0 {
		return "", &NotModelledError{Request: request, Case: "a limit of the restarts of a restart policy"}
	}
	// A name in use answers 409 (F-116).
	for _, other := range s.containers {
		if other.name == spec.Name {
			return "", &engine.ConflictError{
				Reason:  engine.ConflictNameInUse,
				Message: "Conflict. The container name \"/" + spec.Name + "\" is already in use by container \"" + other.id + "\".",
			}
		}
	}
	// The creation uses the local image only and pulls nothing (F-547).
	img, ok := s.images[spec.Image]
	if !ok {
		return "", &engine.NoSuchImageError{Reference: spec.Image}
	}
	// A container is created with all its networks, each with its
	// aliases, which are set at creation only (F-175, F-186).
	networks, absent := map[string]engine.Attachment{}, map[string]engine.Attachment{}
	for _, attachment := range spec.Networks {
		settings := engine.Attachment{Aliases: slices.Clone(attachment.Aliases), GatewayPriority: attachment.GatewayPriority}
		// A network that does not exist does not fail the creation: the
		// container keeps its name, and its start fails (F-780).
		if n, ok := s.findNetwork(attachment.Network); ok {
			networks[n.id] = settings
		} else {
			absent[attachment.Network] = settings
		}
	}
	// A volume mount whose source names a volume that does not exist
	// creates that volume, without labels (F-794).
	for _, mount := range spec.Mounts {
		if _, exists := s.volumes[mount.Source]; mount.Type == engine.MountVolume && mount.Source != "" && !exists {
			s.seq++
			s.volumes[mount.Source] = &volume{name: mount.Source, seq: s.seq, labels: map[string]string{}}
		}
	}

	c := &container{
		id:          s.newID("container"),
		name:        spec.Name,
		seq:         s.seq,
		createdAt:   s.clock.Now(),
		image:       spec.Image,
		imageID:     img.id,
		labels:      mergedLabels(img.definition.Labels, spec.Labels),
		policy:      spec.RestartPolicy,
		stopSignal:  spec.StopSignal,
		stopTimeout: spec.StopTimeout,
		definition:  kept(spec),
		networks:    networks,
		absent:      absent,
		ports:       slices.Clone(spec.Ports),
		program:     img.definition.processOf(spec.Command),
		paths:       img.definition.Paths,
		complete:    img.definition.Complete,
		files:       img.definition.Files,
		imageUser:   img.definition.User,
		state:       engine.StateCreated,
		health:      engine.HealthStarting,
	}
	// The stop signal of the image is copied into a container that names
	// none (F-521).
	if c.stopSignal == "" {
		c.stopSignal = img.definition.StopSignal
	}
	if c.policy == "" {
		c.policy = engine.RestartNo
	}
	// A volume mount without a source, and a volume path of the image
	// that no mount covers (F-128), get an anonymous volume: a volume with
	// a generated name and the label of the engine (F-669).
	covered := map[string]bool{}
	for _, mount := range spec.Mounts {
		covered[mount.Target] = true
		if mount.Type == engine.MountVolume && mount.Source == "" {
			mount.Source = s.anonymousVolume()
		}
		c.mounts = append(c.mounts, mount)
	}
	for _, target := range img.definition.Volumes {
		if !covered[target] {
			c.mounts = append(c.mounts, engine.Mount{Type: engine.MountVolume, Source: s.anonymousVolume(), Target: target})
		}
	}
	s.containers[c.id] = c
	return c.id, nil
}

// kept returns a copy of the properties of a definition that the model
// keeps as they are and returns with an inspection: what the container
// runs, its host name, its health check, its resources, its security
// settings and its logging configuration. The copy shares nothing with
// the definition given.
//
// The engine knows no secret: the request that creates a container carries
// every variable as its name and its plain value, the configuration of
// the container holds that value, and an inspection returns it (F-147,
// F-956). So the copy holds a variable that receives a secret with the
// value of the secret as its value, as the engine holds it.
func kept(spec engine.ContainerSpec) engine.ContainerSpec {
	copied := engine.ContainerSpec{
		Entrypoint:  slices.Clone(spec.Entrypoint),
		Command:     slices.Clone(spec.Command),
		WorkingDir:  spec.WorkingDir,
		Environment: plain(spec.Environment),
		User:        spec.User,
		Hostname:    spec.Hostname,
		Init:        spec.Init,
		HealthCheck: spec.HealthCheck,
		Resources:   spec.Resources,
		Security:    spec.Security,
		Logging:     spec.Logging,
	}
	copied.HealthCheck.Command = slices.Clone(spec.HealthCheck.Command)
	copied.Security.CapDrop = slices.Clone(spec.Security.CapDrop)
	copied.Security.CapAdd = slices.Clone(spec.Security.CapAdd)
	copied.Security.Sysctls = maps.Clone(spec.Security.Sysctls)
	copied.Logging.Options = maps.Clone(spec.Logging.Options)
	return copied
}

// plain returns the variables as the configuration of a container holds
// them: each with its name and its value, and none with a secret.
func plain(variables []engine.Variable) []engine.Variable {
	if variables == nil {
		return nil
	}
	held := make([]engine.Variable, len(variables))
	for i, variable := range variables {
		held[i] = engine.Variable{Name: variable.Name, Value: variable.Value}
		if variable.IsSecret() {
			held[i].Value = string(variable.Secret.Reveal())
		}
	}
	return held
}

// anonymousVolume creates an anonymous volume and returns its name.
func (s *Server) anonymousVolume() string {
	name := s.newID("volume")
	s.volumes[name] = &volume{name: name, seq: s.seq, labels: map[string]string{anonymousLabel: ""}}
	return name
}

// ContainerStart starts a container that does not run.
func (s *Server) ContainerStart(ctx context.Context, id string) error {
	const request = "ContainerStart"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	// A start that arrives after the removal of its container gets 404
	// (F-534).
	c, ok := s.lookup(id)
	if !ok {
		return &engine.NotFoundError{Kind: engine.KindContainer, ID: id}
	}
	switch c.state {
	case engine.StateCreated, engine.StateExited:
		// A container that has exited is started again (F-792).
	case engine.StateRunning:
		// The start of a container that runs answers 304 and changes
		// nothing (F-792).
		return nil
	default:
		return &NotModelledError{Request: request, Case: "the container is in the state " + string(c.state)}
	}
	// A network of the container that does not exist fails the start
	// with the status 404, and the container stays as it is (F-780).
	if len(c.absent) > 0 {
		names := slices.Sorted(maps.Keys(c.absent))
		return &engine.ResponseError{Status: 404, Message: "failed to set up container networking: network " + names[0] + " not found"}
	}
	// Host ports are bound during the start (F-552). When a port is in
	// use, the answer is 500 (F-781) and the container stays in the
	// state created (F-558).
	for _, port := range c.ports {
		if s.portInUse(port) {
			return &engine.ResponseError{Status: 500, Message: "failed to set up container networking: driver failed programming external connectivity on endpoint " + c.name +
				" (" + c.id + "): Bind for " + port.HostIP + ":" + strconv.Itoa(port.HostPort) + " failed: port is already allocated"}
		}
	}
	// A start resets the restart manager and the mark of a manual stop
	// (F-526).
	c.cancelled = false
	c.manual = false
	c.backoff = 0
	s.startProcess(c, s.clock.Now())
	return nil
}

// portInUse reports whether a program outside the engine or a container
// that runs has bound the port of the server.
func (s *Server) portInUse(port engine.Port) bool {
	same := func(other engine.Port) bool {
		return other.HostPort == port.HostPort && other.Protocol == port.Protocol &&
			(other.HostIP == port.HostIP || other.HostIP == "" || port.HostIP == "")
	}
	if slices.ContainsFunc(s.bound, same) {
		return true
	}
	for _, other := range s.containers {
		if other.state == engine.StateRunning && slices.ContainsFunc(other.ports, same) {
			return true
		}
	}
	return false
}

// ContainerKill sends a signal to a container.
func (s *Server) ContainerKill(ctx context.Context, id, signal string) error {
	const request = "ContainerKill"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	// An unknown container answers 404 (F-672).
	c, ok := s.lookup(id)
	if !ok {
		return &engine.NotFoundError{Kind: engine.KindContainer, ID: id}
	}
	if !strings.HasPrefix(signal, "SIG") {
		return &NotModelledError{Request: request, Case: "a signal that is not written with its prefix"}
	}
	// The restart manager is cancelled by SIGKILL, by the stop signal of
	// the container and, for a container without a stop signal, by every
	// signal (F-522).
	cancels := signal == engine.SignalKill || c.stopSignal == "" || signal == c.stopSignal
	switch c.state {
	case engine.StateRunning:
	case engine.StateRestarting:
		// In the state restarting the answer is 204 and no signal is
		// sent; a signal that cancels the restart manager cancels the
		// pending restart (F-671). Every kill request marks the manual
		// stop (F-524).
		c.manual = true
		if cancels {
			c.cancelled = true
			c.state = engine.StateExited
		}
		return nil
	default:
		// A container in the state created or exited answers 409
		// (F-672).
		return &engine.ConflictError{Reason: engine.ConflictNotRunning, Message: "container " + c.id + " is not running"}
	}

	now := s.clock.Now()
	if signal == engine.SignalKill {
		// For SIGKILL the daemon waits up to 10 s for the exit (F-511).
		// No fact states its answer when the process still runs then.
		if c.program.Unkillable {
			return &NotModelledError{Request: request, Case: "SIGKILL for a process that cannot be killed"}
		}
		c.manual, c.cancelled = true, true
		s.endProcess(c, now, exitKilled)
		return nil
	}
	reaction, scripted := c.program.Signals[signal]
	if !scripted && signal != engine.SignalTerminate {
		return &NotModelledError{Request: request, Case: "the process has no reaction to " + signal}
	}
	// Every kill request with any signal marks the manual stop (F-524).
	c.manual = true
	if cancels {
		c.cancelled = true
	}
	switch {
	case !scripted:
		// A process that does not handle SIGTERM ends with 143 (F-531).
		s.endProcess(c, now, exitTerminated)
	case reaction.Ignore:
	case reaction.After == 0:
		s.endProcess(c, now, reaction.Code)
	case !c.exitDue || now.Add(reaction.After).Before(c.exitAt):
		c.exitDue = true
		c.exitAt = now.Add(reaction.After)
		c.exitCodeDue = reaction.Code
	}
	return nil
}

// ContainerUpdate sets the restart policy of a container.
func (s *Server) ContainerUpdate(ctx context.Context, id string, policy engine.RestartPolicy) error {
	const request = "ContainerUpdate"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	// An unknown container answers 404 (F-741).
	c, ok := s.lookup(id)
	if !ok {
		return missing(id)
	}
	// A policy with an empty name is not applied (F-087).
	if policy == "" {
		return nil
	}
	// The policy is accepted for a stopped container too (F-086) and
	// applies to the live restart manager (F-536). A restart that is
	// already scheduled is not cancelled by the update (F-537): the
	// container in the state restarting keeps its pending start.
	c.policy = policy
	return nil
}

// ContainerWait waits until a container does not run.
func (s *Server) ContainerWait(ctx context.Context, id string) (int, error) {
	const request = "ContainerWait"
	if err := s.enter(ctx, request); err != nil {
		return 0, err
	}
	defer s.mu.Unlock()
	for {
		// An unknown container answers 404 at once (F-742).
		c, ok := s.lookup(id)
		if !ok {
			return 0, missing(id)
		}
		switch c.state {
		case engine.StateRunning:
		case engine.StateRestarting:
			return 0, &NotModelledError{Request: request, Case: "the container is in the state restarting"}
		default:
			// The wait returns at once for a container that does not
			// run, also for one that was never started (F-530).
			return c.exitCode, nil
		}
		limit, limited := s.clock.deadline(ctx)
		switch {
		case c.exitDue && (!limited || !c.exitAt.After(limit)):
			s.clock.advanceTo(c.exitAt)
		case limited:
			// When the client gives up, only the observation ends; the
			// container is not affected (F-512).
			s.clock.advanceTo(limit)
			return 0, &engine.NoAnswerError{Request: request, Err: context.DeadlineExceeded}
		default:
			return 0, ErrNoEnd
		}
		s.settle()
	}
}

// ContainerRemove removes a container.
func (s *Server) ContainerRemove(ctx context.Context, id string, options engine.RemoveOptions) error {
	const request = "ContainerRemove"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	// An unknown container answers 404 (F-656).
	c, ok := s.lookup(id)
	if !ok {
		return &engine.NotFoundError{Kind: engine.KindContainer, ID: id}
	}
	if c.state == engine.StateRunning || c.state == engine.StateRestarting {
		// Without force a container that runs or restarts answers 409
		// (F-656).
		if !options.Force {
			return &engine.ConflictError{
				Reason:  engine.ConflictRunning,
				Message: "cannot remove container \"" + c.name + "\": container is " + string(c.state) + ": stop the container before removing or force remove",
			}
		}
		// With force one request kills and removes: SIGKILL, a wait of
		// up to 10 s, a direct kill and a further 2 s. When the process
		// still runs, the answer is 500 and the container is not removed
		// (F-658).
		if c.state == engine.StateRunning && c.program.Unkillable {
			s.clock.Advance(killWait + directKillWait)
			return &engine.ResponseError{Status: 500, Message: "cannot remove container \"" + c.name + "\": could not kill container"}
		}
	}
	// The answer is given after the removal, so it means that the
	// container is gone (F-658). Every process in it has ended, also one
	// started by exec, whose record goes with the container (F-665). A
	// start that arrives later finds no container (F-534).
	delete(s.containers, c.id)
	for execID, e := range s.execs {
		if e.container == c.id {
			delete(s.execs, execID)
		}
	}
	// With v=true only the volumes without a source in their mount are
	// removed, the anonymous ones; one that another container still
	// references stays (F-654).
	if options.Volumes {
		for _, mount := range c.mounts {
			v, exists := s.volumes[mount.Source]
			if mount.Type != engine.MountVolume || !exists {
				continue
			}
			if _, anonymous := v.labels[anonymousLabel]; anonymous && !s.volumeInUse(v.name) {
				delete(s.volumes, v.name)
			}
		}
	}
	return nil
}

// ContainerLogs returns the last lines of the log of a container.
func (s *Server) ContainerLogs(ctx context.Context, id string, tail int) ([]byte, error) {
	const request = "ContainerLogs"
	if err := s.enter(ctx, request); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	// An unknown container answers 404 (F-743).
	c, ok := s.lookup(id)
	if !ok {
		return nil, missing(id)
	}
	// A logging driver that does not support reading answers 501, and
	// the driver none never supports it (F-674).
	if s.options.UnreadableLogs || c.definition.Logging.Driver == unreadableDriver {
		return nil, &engine.ResponseError{Status: 501, Message: "configured logging driver does not support reading"}
	}
	if tail < 1 {
		return nil, &NotModelledError{Request: request, Case: "a tail of less than one line"}
	}
	// The log of a container that has stopped is readable (F-673).
	lines := c.log
	if len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	return []byte(strings.Join(lines, "")), nil
}

// ContainerMemory returns the memory that the process of a container uses, and
// zero for a container that does not run (F-2910).
func (s *Server) ContainerMemory(ctx context.Context, id string) (int64, error) {
	if err := s.enter(ctx, "ContainerMemory"); err != nil {
		return 0, err
	}
	defer s.mu.Unlock()
	c, ok := s.lookup(id)
	if !ok {
		return 0, missing(id)
	}
	if c.state != engine.StateRunning {
		return 0, nil
	}
	if c.program.Memory == 0 {
		return 1 << 20, nil
	}
	return c.program.Memory, nil
}

// ContainerFollow copies the log of a container to the standard output
// of the streams, without the timestamps, and returns when the container
// does not run: the model keeps one log and does not tell the two output
// streams apart. The process of a container of the model writes its
// output when it starts, so the whole log is copied before the wait. The
// wait is that of ContainerWait: it ends at the deadline of ctx with a
// NoAnswerError and leaves the container as it is (F-986).
func (s *Server) ContainerFollow(ctx context.Context, id string, streams engine.Streams) error {
	const request = "ContainerFollow"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	copied := 0
	for {
		// An unknown container answers 404 (F-743).
		c, ok := s.lookup(id)
		if !ok {
			return missing(id)
		}
		// A logging driver that does not support reading answers 501, and
		// the driver none never supports it (F-674).
		if s.options.UnreadableLogs || c.definition.Logging.Driver == unreadableDriver {
			return &engine.ResponseError{Status: 501, Message: "configured logging driver does not support reading"}
		}
		for ; copied < len(c.log); copied++ {
			_, text, _ := strings.Cut(c.log[copied], " ")
			if streams.Stdout == nil {
				continue
			}
			if _, err := io.WriteString(streams.Stdout, text); err != nil {
				return err
			}
		}
		switch c.state {
		case engine.StateRunning:
		case engine.StateRestarting:
			return &NotModelledError{Request: request, Case: "the container is in the state restarting"}
		default:
			// The log of a container that does not run has ended (F-673).
			return nil
		}
		limit, limited := s.clock.deadline(ctx)
		switch {
		case c.exitDue && (!limited || !c.exitAt.After(limit)):
			s.clock.advanceTo(c.exitAt)
		case limited:
			s.clock.advanceTo(limit)
			return &engine.NoAnswerError{Request: request, Err: context.DeadlineExceeded}
		default:
			return ErrNoEnd
		}
		s.settle()
	}
}

// ContainerTail copies the selected part of the log of a container to the
// standard output of the streams, each line with its timestamp: the model
// keeps one log and does not tell the two output streams apart. The last
// lines are counted first, and the bounds of the selection are applied to
// them (F-1034). With Follow it waits as ContainerFollow does and copies
// what the container wrote meanwhile.
func (s *Server) ContainerTail(ctx context.Context, id string, selection engine.LogSelection, streams engine.Streams) error {
	const request = "ContainerTail"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	copied, first := 0, true
	for {
		// An unknown container answers 404 (F-743).
		c, ok := s.lookup(id)
		if !ok {
			return missing(id)
		}
		// A logging driver that does not support reading answers 501, and
		// the driver none never supports it (F-674).
		if s.options.UnreadableLogs || c.definition.Logging.Driver == unreadableDriver {
			return &engine.ResponseError{Status: 501, Message: "configured logging driver does not support reading"}
		}
		if first && selection.Tail >= 0 && len(c.log) > selection.Tail {
			copied = len(c.log) - selection.Tail
		}
		first = false
		for ; copied < len(c.log); copied++ {
			line := c.log[copied]
			stamp, _, _ := strings.Cut(line, " ")
			at, err := time.Parse(time.RFC3339Nano, stamp)
			if err != nil {
				return &NotModelledError{Request: request, Case: "a line of the log without a timestamp"}
			}
			if !selection.Since.IsZero() && at.Before(selection.Since) || !selection.Until.IsZero() && at.After(selection.Until) {
				continue
			}
			if streams.Stdout == nil {
				continue
			}
			if _, err := io.WriteString(streams.Stdout, line); err != nil {
				return err
			}
		}
		if !selection.Follow {
			return nil
		}
		switch c.state {
		case engine.StateRunning:
		case engine.StateRestarting:
			return &NotModelledError{Request: request, Case: "the container is in the state restarting"}
		default:
			// The log of a container that does not run has ended (F-673).
			return nil
		}
		limit, limited := s.clock.deadline(ctx)
		switch {
		case c.exitDue && (!limited || !c.exitAt.After(limit)):
			s.clock.advanceTo(c.exitAt)
		case limited:
			s.clock.advanceTo(limit)
			return &engine.NoAnswerError{Request: request, Err: context.DeadlineExceeded}
		default:
			return ErrNoEnd
		}
		s.settle()
	}
}

// ContainerStatPath describes a path that the image of the container
// scripts. A symbolic link is reported as the link itself, with its
// resolved target (F-076, F-077).
func (s *Server) ContainerStatPath(ctx context.Context, id, path string) (engine.PathStat, error) {
	const request = "ContainerStatPath"
	if err := s.enter(ctx, request); err != nil {
		return engine.PathStat{}, err
	}
	defer s.mu.Unlock()
	// An unknown container answers 404 (F-744).
	c, ok := s.lookup(id)
	if !ok {
		return engine.PathStat{}, missing(id)
	}
	stat, ok := c.paths[path]
	switch {
	case !ok && c.complete:
		// The answer to a HEAD request has no message (F-783).
		return engine.PathStat{}, &engine.ResponseError{Status: 404}
	case !ok:
		return engine.PathStat{}, &NotModelledError{Request: request, Case: "a path that the image of the model does not script"}
	}
	return stat, nil
}

// ContainerReadFile returns the content of a regular file of the image of
// a container that its definition scripts. The state of the container is
// not checked, as for the upload (F-1202).
func (s *Server) ContainerReadFile(ctx context.Context, id, path string, limit int64) (engine.PathStat, []byte, error) {
	const request = "ContainerReadFile"
	if err := s.enter(ctx, request); err != nil {
		return engine.PathStat{}, nil, err
	}
	defer s.mu.Unlock()
	c, ok := s.lookup(id)
	if !ok {
		return engine.PathStat{}, nil, missing(id)
	}
	stat, ok := c.paths[path]
	switch {
	case !ok && c.complete:
		return engine.PathStat{}, nil, &engine.ResponseError{Status: 404, Message: "Could not find the file " + path + " in container " + id}
	case !ok:
		return engine.PathStat{}, nil, &NotModelledError{Request: request, Case: "a path that the image of the model does not script"}
	case !stat.Mode.IsRegular():
		return stat, nil, nil
	}
	content := c.files[path]
	stat.Size = int64(len(content))
	if int64(len(content)) > limit {
		content = content[:max(limit, 0)]
	}
	return stat, []byte(content), nil
}

// ContainerUpload keeps an archive that a request extracts into a
// directory of a container. The state of the container is not checked:
// the upload works before the first start (F-069) and on a container that
// runs or has stopped (F-070).
func (s *Server) ContainerUpload(ctx context.Context, id, path string, archive io.Reader) error {
	const request = "ContainerUpload"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	// An unknown container answers 404 (F-745).
	c, ok := s.lookup(id)
	if !ok {
		return missing(id)
	}
	stat, ok := c.paths[path]
	switch {
	case !ok && c.complete:
		return &engine.ResponseError{Status: 404, Message: "Could not find the file " + path + " in container " + id}
	case !ok:
		return &NotModelledError{Request: request, Case: "a path that the image of the model does not script"}
	}
	// The destination must be a directory (F-075): otherwise the answer
	// is 400 (F-782).
	if stat.Mode&fs.ModeDir == 0 {
		return &engine.ResponseError{Status: 400, Message: "extraction point is not a directory"}
	}
	var content bytes.Buffer
	if _, err := content.ReadFrom(archive); err != nil {
		return &engine.NoAnswerError{Request: request, Err: err}
	}
	c.uploads = append(c.uploads, Upload{Path: path, Archive: content.Bytes()})
	return nil
}

// Uploads returns the archives that requests extracted into a container,
// in their order.
func (s *Server) Uploads(id string) []Upload {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.lookup(id)
	if !ok {
		return nil
	}
	return slices.Clone(c.uploads)
}

// validName reports whether a name matches the pattern of the engine for
// the name of a container: a letter or digit, then one or more letters,
// digits, underscores, dots or hyphens (F-718).
func validName(name string) bool {
	if len(name) < 2 {
		return false
	}
	for i := range len(name) {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case i > 0 && (c == '_' || c == '.' || c == '-'):
		default:
			return false
		}
	}
	return true
}
