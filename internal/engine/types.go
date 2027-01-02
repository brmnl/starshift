package engine

import (
	"io"
	"io/fs"
	"time"
)

// Secret is a secret value as a request takes it: a value of the type
// secret.Value, which renders itself as a fixed text wherever it is
// formatted, logged or serialised. The interface names that type by its
// methods, so that the packages that only describe a container do not
// reach the package that resolves secrets. Nil stands for no secret.
type Secret interface {
	// Reveal returns the bytes of the secret. An implementation of the
	// engine interface calls it where the value enters its request, and
	// nothing else does.
	Reveal() []byte
	// IsZero reports whether the value holds no secret.
	IsZero() bool
}

// held reports whether a secret holds a value.
func held(s Secret) bool {
	return s != nil && !s.IsZero()
}

// Info describes the engine of a server.
type Info struct {
	// ID is the identifier of the daemon, which it keeps for its life
	// (F-112).
	ID string
	// Version is the version of Docker Engine, for example "29.8.2".
	Version string
	// ContainerdImageStore states that the daemon reports the containerd
	// image store (F-580). Without it no image is deleted (design, section
	// 7.2, rule 5).
	ContainerdImageStore bool
	// Name is the host name that the daemon reports, and Kernel the
	// release of the kernel that it runs on. Both are compared with what
	// the server itself states (docs/spec/02-servers-and-ssh.md,
	// HST-032).
	Name   string
	Kernel string
	// CgroupVersion is the version of the control groups of the server,
	// "1" or "2".
	CgroupVersion string
	// SecurityOptions holds the security options that the daemon lists,
	// each as the daemon writes it: "name=seccomp,profile=builtin" and
	// "name=cgroupns" for a daemon with its default settings, and
	// "name=userns" as well for one that remaps user namespaces (F-950).
	// HasSecurityFeature looks one up by its name.
	SecurityOptions []string
	// Swarm is the state of the node in a swarm, "inactive" for a daemon
	// that is no part of one.
	Swarm string
	// InsecureRegistries holds what the daemon lists as insecure
	// registries, in ascending order: the address of each registry that
	// it reaches without verified TLS, and each address range, written as
	// a prefix, of which the same holds. A daemon whose settings name no
	// insecure registry lists the loopback ranges "127.0.0.0/8" and
	// "::1/128"; with entries in its settings, Docker Engine 29.8.2 still
	// lists the two ranges and 29.10.2 does not (F-951).
	InsecureRegistries []string
	// Platform is the name of the product as the answer to the request
	// for the version states it, such as "Docker Engine - Community". A
	// daemon that was built without that name states none. Components
	// names the components that the same answer lists, in its order: a
	// Docker Engine lists the component "Engine" first (F-960). Both are
	// empty where the daemon answered that request with an error.
	Platform   string
	Components []string
	// OperatingSystem is the name of the operating system as the daemon
	// reports it, such as "Debian GNU/Linux 13 (trixie)", OSType its
	// kind, "linux", and Architecture the architecture of the machine,
	// such as "x86_64" or "aarch64" (F-961).
	OperatingSystem string
	OSType          string
	Architecture    string
	// CPUs is the number of processors and Memory the memory of the
	// server in bytes, as the daemon reports them.
	CPUs   int
	Memory int64
	// DataRoot is the data directory of the daemon.
	DataRoot string
	// CgroupDriver is the driver of the control groups, "systemd" or
	// "cgroupfs". StorageDriver and LoggingDriver name the storage driver
	// and the default logging driver, LiveRestore states that containers
	// keep running while the daemon is stopped, and FirewallBackend names
	// the firewall backend, "iptables" or "nftables", or is empty where
	// the daemon states none (F-961).
	CgroupDriver    string
	StorageDriver   string
	LoggingDriver   string
	LiveRestore     bool
	FirewallBackend string
	// Warnings holds the warnings that the daemon returns with its system
	// information.
	Warnings []string
}

// ComponentEngine is the name of the component that a Docker Engine
// lists for itself in the answer to the request for the version (F-960).
const ComponentEngine = "Engine"

// The texts that the checks of a server compare as a whole (HST-033).
const (
	// SecuritySeccompBuiltin is the security option of a daemon whose
	// built-in seccomp profile is active. The name alone is not enough:
	// the requirement is the profile.
	SecuritySeccompBuiltin = "name=seccomp,profile=builtin"
	// SwarmInactive is the state of a node that is no part of a swarm.
	SwarmInactive = "inactive"
)

// State is the state of a container, as the engine names it.
type State string

// The states of a container.
const (
	// StateCreated is the state of a container that was never started.
	StateCreated State = "created"
	// StateRunning is the state of a container whose process runs.
	StateRunning State = "running"
	// StateRestarting is the state between an exit and the start that the
	// restart policy has scheduled.
	StateRestarting State = "restarting"
	// StateExited is the state of a container whose process has ended and
	// that nothing will start.
	StateExited State = "exited"
	// StatePaused is the state of a container that was paused. starshift
	// pauses no container.
	StatePaused State = "paused"
	// StateRemoving is the state of a container while it is removed.
	StateRemoving State = "removing"
	// StateDead is the state of a container that the engine could not
	// remove completely.
	StateDead State = "dead"
)

// Health is the result of the health check of a container (F-123).
type Health string

// The health states.
const (
	// HealthNone is the health of a container without a health check.
	HealthNone Health = "none"
	// HealthStarting is the health before the first check passed.
	HealthStarting Health = "starting"
	// HealthHealthy is the health after a check passed.
	HealthHealthy Health = "healthy"
	// HealthUnhealthy is the health after the checks failed.
	HealthUnhealthy Health = "unhealthy"
)

// RestartPolicy is the name of a restart policy.
type RestartPolicy string

// The restart policies.
const (
	// RestartNo never lets the daemon start the container (F-535).
	RestartNo RestartPolicy = "no"
	// RestartAlways restarts the container whenever its process ends.
	RestartAlways RestartPolicy = "always"
	// RestartUnlessStopped restarts the container unless a request has
	// stopped or killed it.
	RestartUnlessStopped RestartPolicy = "unless-stopped"
	// RestartOnFailure restarts the container after an exit status other
	// than zero.
	RestartOnFailure RestartPolicy = "on-failure"
)

// The signals that the design names.
const (
	// SignalTerminate is the stop signal of a container that names none
	// (F-521).
	SignalTerminate = "SIGTERM"
	// SignalKill ends a process that ignores its stop signal.
	SignalKill = "SIGKILL"
)

// MountType is the kind of a mount.
type MountType string

// The kinds of a mount.
const (
	// MountVolume is a volume of the engine.
	MountVolume MountType = "volume"
	// MountBind is a directory or file of the server.
	MountBind MountType = "bind"
	// MountTmpfs is a file system in memory.
	MountTmpfs MountType = "tmpfs"
)

// Mount is one mount of a container.
type Mount struct {
	Type MountType
	// Source is the name of the volume or the path on the server. The
	// mount of an anonymous volume has no source when it is requested and
	// the generated name of the volume when it is observed. A tmpfs mount
	// has none.
	Source string
	// Target is the path in the container.
	Target string
	// ReadOnly states that the container cannot write to the mount.
	ReadOnly bool
	// Size is the size of a tmpfs mount in bytes. Zero means the default
	// of the kernel. Every other mount has none.
	Size int64
}

// Attachment is the connection of a container to one network.
type Attachment struct {
	// Network is the name of the network. In a ContainerSpec it may be the
	// identifier in its place.
	Network string
	// NetworkID is the identifier of the network. The engine sets it; a
	// ContainerSpec leaves it empty.
	NetworkID string
	// Aliases are the further names of the container on this network.
	// They are set at creation only (F-186).
	Aliases []string
	// GatewayPriority selects the network that carries the default route
	// and the published ports: the highest value wins (F-681).
	GatewayPriority int
}

// Port publishes one port of a container on the server.
type Port struct {
	// HostIP is the address on the server, or empty for every address.
	HostIP string
	// HostPort is the port on the server.
	HostPort int
	// ContainerPort is the port in the container.
	ContainerPort int
	// Protocol is "tcp" or "udp".
	Protocol string
}

// Variable is one environment variable of a container.
type Variable struct {
	// Name is the name of the variable.
	Name string
	// Value is its value, which reaches the process as it is.
	Value string
	// Secret is the value of a variable that receives a secret
	// (docs/spec/12-secrets.md, SCT-016), or nil. When it holds a value,
	// that is the value of the variable and Value is empty. It is set
	// only in what a container is created from: the engine keeps the
	// value in the configuration of the container and returns it as
	// Value (F-147, F-956).
	Secret Secret `json:"-"`
}

// IsSecret reports whether the variable receives a secret.
func (v Variable) IsSecret() bool {
	return held(v.Secret)
}

// HealthCheck is the health check that a container is created with. The
// zero value leaves the health check of the image as it is.
type HealthCheck struct {
	// Disable turns the health check of the image off in the container
	// (F-125). The other fields are then not used.
	Disable bool
	// Command replaces the command of the health check of the image when
	// it is not empty (F-125). The exit status zero means healthy.
	Command []string
	// Shell states that Command is one text, which the shell of the image
	// runs. Without it Command is a program with its arguments, which is
	// run directly.
	Shell bool
	// Interval is the time between two checks after the start period,
	// and Timeout the time that one check may take. Zero means the value
	// of the image, or the default of the engine where the image states
	// none (F-124, F-125).
	Interval time.Duration
	Timeout  time.Duration
	// Retries is the number of failed checks in a row after which the
	// health is unhealthy (F-123). Zero means the value of the image, or
	// the default of the engine (F-124).
	Retries int
	// StartPeriod is the time after a start in which a failed check does
	// not count, and StartInterval the time between two checks in that
	// period (F-124). Zero means the value of the image, or the default of
	// the engine.
	StartPeriod   time.Duration
	StartInterval time.Duration
}

// Resources are the resource limits of a container.
type Resources struct {
	// Memory is the hard limit of the memory in bytes. Zero means no
	// limit. On a server with swap space the container may use swap of the
	// same amount (F-135).
	Memory int64
	// NanoCPUs is the limit of the processor time in billionths of one
	// processor: 1500000000 allows the time of one and a half processors.
	// Zero means no limit.
	NanoCPUs int64
	// PidsLimit is the highest number of processes and threads in the
	// container. Zero means that the container gets no limit of its own;
	// the engine documents no default (F-136).
	PidsLimit int64
}

// Security holds the settings of a container that limit what its
// processes may do. The system call filter and the mandatory access
// control of the engine are no part of it: the default profiles apply to
// every container that is not privileged (F-141).
type Security struct {
	// NoNewPrivileges keeps the processes from gaining privileges through
	// set-user-ID programs and file capabilities, so that programs which
	// switch the user do not work (F-140).
	NoNewPrivileges bool
	// CapDrop holds the capabilities that are taken from the default set
	// of the engine (F-138), without the prefix CAP_. ALL takes every
	// capability.
	CapDrop []string
	// CapAdd holds the capabilities that are added, without the prefix
	// CAP_.
	CapAdd []string
	// ReadOnly mounts the root file system of the container read-only.
	ReadOnly bool
	// Privileged gives the container every capability and the devices of
	// the server. The default profiles of the engine do not apply to such
	// a container (F-141).
	Privileged bool
	// PIDMode is PIDModeHost for a container that shares the process
	// namespace of the server, and empty for a container with its own.
	PIDMode string
	// Sysctls holds the kernel settings of the namespaces of the
	// container, each by its name, for example
	// net.ipv4.ip_unprivileged_port_start. The engine refuses the start of
	// a container with a setting that the kernel of the server does not
	// provide.
	Sysctls map[string]string
}

// PIDModeHost is the PIDMode of a container that shares the process
// namespace of the server.
const PIDModeHost = "host"

// Logging is the logging configuration of a container. It belongs to the
// container: a change of the configuration of the daemon never affects a
// container that exists (F-131).
type Logging struct {
	// Driver is the name of the logging driver, such as local, which
	// rotates and compresses its files by default (F-133), or json-file,
	// which rotates nothing unless an option says so (F-130). Empty means
	// that the container states none, and the default of the daemon
	// applies.
	Driver string
	// Options are the options of the driver, by their names as the engine
	// writes them, such as max-size.
	Options map[string]string
}

// ContainerSpec is what a container is created from. It holds the
// properties that the procedures of the design set and those that the
// definition of a service states.
type ContainerSpec struct {
	// Name is the name of the container, which no other container of the
	// server has. It has no maximum length (F-718).
	Name string
	// Image is the reference of the image, which the server must hold.
	Image string
	// Entrypoint replaces the entry point of the image when it is not
	// nil. An empty list that is not nil removes the entry point.
	Entrypoint []string
	// Command replaces the command of the image when it is not empty.
	Command []string
	// WorkingDir is the working directory of the process. Empty means
	// that of the image.
	WorkingDir string
	// Environment holds the environment variables that are set in
	// addition to those of the image. The values are stored in the
	// configuration of the container and returned by an inspection
	// (F-147).
	Environment []Variable
	// User is the user of the process, as <user> or <user>:<group>. Empty
	// means the user of the image.
	User string
	// Hostname is the host name of the container. Without one the engine
	// uses the short identifier (F-721). A name of more than 64 bytes
	// fails the creation (F-722).
	Hostname string
	// Labels state what the container is. They cannot be changed later
	// (F-113).
	Labels map[string]string
	// Init runs the init process of the engine as the first process of
	// the container, which forwards signals and collects ended child
	// processes (F-099).
	Init bool
	// HealthCheck is the health check of the container.
	HealthCheck HealthCheck
	// RestartPolicy is the restart policy (F-089). Empty means RestartNo.
	RestartPolicy RestartPolicy
	// RestartRetries is the highest number of restarts in a row under
	// RestartOnFailure (F-089). Zero means no limit. Every other policy
	// has none.
	RestartRetries int
	// StopSignal is the stop signal. Empty means that of the image, or
	// SIGTERM where the image names none (F-521).
	StopSignal string
	// StopTimeout is the time that a stop gives the process after its
	// stop signal, before the engine kills it (F-096, F-097). Zero means
	// that the container names none.
	StopTimeout time.Duration
	// Resources are the resource limits.
	Resources Resources
	// Security holds the settings that limit the processes.
	Security Security
	// Logging is the logging configuration.
	Logging Logging
	// Networks are all the networks of the container, each with its
	// aliases (F-175).
	Networks []Attachment
	// NoNetwork creates a container without a network: it has a loopback
	// interface and nothing else. It applies to a container without
	// Networks, which the engine would otherwise attach to its default
	// network.
	NoNetwork bool
	// Mounts are the volumes and the paths of the server that the
	// container uses, and its file systems in memory, whose content is
	// lost when the container stops (F-129).
	Mounts []Mount
	// Ports are the published ports. They are bound at the start (F-552).
	Ports []Port
}

// ContainerSummary is one container of a listing.
type ContainerSummary struct {
	ID   string
	Name string
	// Image is the reference that the container was created from.
	Image  string
	Labels map[string]string
	State  State
	Mounts []Mount
	// Created is the time at which the container was created, in whole
	// seconds (F-1030).
	Created time.Time
}

// Container is one container as an inspection shows it.
type Container struct {
	ID   string
	Name string
	// Image is the reference that the container was created from.
	Image  string
	Labels map[string]string
	State  State
	// Health is the result of the health check, or HealthNone.
	Health Health
	// ExitCode is the exit status of the last process of the container.
	ExitCode int
	// StartedAt is the time of the last start, or the zero time for a
	// container that was never started.
	StartedAt time.Time
	// FinishedAt is the time at which the process of the container last
	// ended, or the zero time for a container whose process never ended.
	// An exited container states it until it is removed (F-121). The
	// retention of task containers goes by it (TSK-017).
	FinishedAt time.Time
	// Created is the time at which the container was created (F-1030).
	Created time.Time
	// RestartCount is the number of times that the restart manager of the
	// engine has started the container again (F-1031).
	RestartCount int
	// Entrypoint, Command, WorkingDir, Environment and User state what
	// the container runs, as it was created.
	Entrypoint  []string
	Command     []string
	WorkingDir  string
	Environment []Variable
	User        string
	// Hostname is the host name of the container.
	Hostname string
	// Init states that the init process of the engine is the first
	// process of the container (F-099).
	Init bool
	// HealthCheck is the health check that the container was created
	// with.
	HealthCheck   HealthCheck
	RestartPolicy RestartPolicy
	// RestartRetries is the highest number of restarts in a row under
	// RestartOnFailure, or zero.
	RestartRetries int
	// StopSignal is the stop signal of the container, or empty: then
	// SIGTERM is its stop signal (F-521).
	StopSignal string
	// StopTimeout is the stop timeout of the container, or zero where it
	// names none.
	StopTimeout time.Duration
	Resources   Resources
	Security    Security
	Logging     Logging
	Networks    []Attachment
	Mounts      []Mount
	Ports       []Port
}

// PathStat describes a path in the file system of a container (F-077).
type PathStat struct {
	// Name is the last component of the path.
	Name string
	// Mode is the mode of the file. A symbolic link carries
	// fs.ModeSymlink: it is reported as the link itself (F-076).
	Mode fs.FileMode
	// LinkTarget is the resolved target of a symbolic link inside the
	// container, or empty for any other file.
	LinkTarget string
	// Size is the size of the file in bytes. ContainerStatPath leaves it
	// zero.
	Size int64
}

// ExecSpec is what an exec is created from.
type ExecSpec struct {
	// Command is the program and its arguments.
	Command []string
	// Stdin states that ExecStart sends a standard input.
	Stdin bool
	// User is the user of the container as whom the process runs, by name
	// or by number. Empty means the user of the container. No member asks
	// for the privileged option of the engine: a process has no more
	// privileges than its container (TSK-024).
	User string
	// WorkingDir is the working directory of the process. Empty means
	// that of the container.
	WorkingDir string
}

// Streams are the streams of the process of an exec, and the two output
// streams of a container whose log is followed. A nil stream is not
// connected.
type Streams struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// LogSelection selects the part of the log of a container that
// ContainerTail copies.
type LogSelection struct {
	// Since selects the lines that the engine stamped at this time or
	// later. The zero time selects from the beginning of the log.
	Since time.Time
	// Until selects the lines that the engine stamped at this time or
	// earlier (F-1033). The zero time selects to the end of the log.
	Until time.Time
	// Tail limits the copy to the last lines that the log holds: that
	// many, or every line for a negative number. The engine counts the
	// lines before it applies Until (F-1034).
	Tail int
	// Follow keeps the copy open for the lines that the container writes
	// later, until the container has stopped.
	Follow bool
}

// AllLines is the value of LogSelection.Tail that selects every line.
const AllLines = -1

// Exec is the state of an exec.
type Exec struct {
	ID string
	// Running states that the process runs.
	Running bool
	// Started states that the process was started. An exec that has an
	// exit status and was not started is one whose process could not be
	// started in the container (F-786).
	Started bool
	// ExitCode is the exit status of the process, or nil until the
	// process has ended (F-662).
	ExitCode *int
}

// GatewayNAT is the gateway mode of a network whose published ports are
// reached through address translation, and whose other ports are not
// reached from outside the server (F-559).
const GatewayNAT = "nat"

// NetworkSpec is what a network is created from: a local network of the
// driver bridge (docs/spec/11-networking.md, NET-001).
type NetworkSpec struct {
	Name   string
	Labels map[string]string
	// Internal makes a network without a route to other networks (F-183).
	Internal bool
	// IPv4Prefix is the length of the prefix of the IPv4 subnet that the
	// engine takes from its address pools, for example 24 (F-171, F-955).
	// Zero leaves the size to the engine.
	IPv4Prefix int
	// IPv6Prefix is the length of the prefix of the IPv6 subnet that the
	// engine takes from its address pools, for example 64 (F-955). Zero
	// makes a network without IPv6. A network with an IPv6 subnet has an
	// IPv4 subnet in every case.
	IPv6Prefix int
	// GatewayMode is the gateway mode that is requested for every address
	// family of the network, for example GatewayNAT. Empty requests none:
	// the default of the daemon applies (F-559), and a listing states no
	// gateway mode for the network (F-955).
	GatewayMode string
}

// Network is one network of a server.
type Network struct {
	ID       string
	Name     string
	Labels   map[string]string
	Internal bool
	// Driver is the driver of the network, for example "bridge".
	Driver string
	// Scope is the scope of the network: "local" for one that belongs to
	// this engine alone.
	Scope string
	// IPv6 states that the network has IPv6.
	IPv6 bool
	// Subnets holds the subnets of the network, each as a prefix, in the
	// order in which the engine lists them. The form of a prefix tells
	// its address family (F-955).
	Subnets []string
	// GatewayModeIPv4 and GatewayModeIPv6 are the gateway modes that the
	// options of the network state, or empty where it states none: the
	// engine lists an option only where the request named it, also the
	// one for IPv6 on a network without IPv6 (F-955).
	GatewayModeIPv4 string
	GatewayModeIPv6 string
}

// RegistryAuth holds the credentials of one registry, which are sent with
// a request that makes the daemon contact that registry and are stored
// nowhere on the server (docs/spec/03-build-and-images.md, IMG-031;
// F-258). The zero value sends none.
type RegistryAuth struct {
	// Registry is the address of the registry that the credentials are
	// for.
	Registry string
	// Username and Password are the credentials.
	Username Secret
	Password Secret
}

// IsZero reports whether the value holds no credentials.
func (a RegistryAuth) IsZero() bool {
	return a.Registry == "" && !held(a.Username) && !held(a.Password)
}

// Descriptor is what a registry states about an image that a reference
// names (F-912, F-953).
type Descriptor struct {
	// Digest is the digest of the top-level descriptor of the image: the
	// image index when the image is one, and otherwise the image manifest
	// (docs/spec/03-build-and-images.md, IMG-007).
	Digest string
	// Platforms holds the platforms that an image index names, each as
	// <operating system>/<architecture>, in ascending order. Entries
	// without a platform, such as attestations, are left out. It is empty
	// for an image that is a single image manifest: the engine states no
	// platform for such an image, which is known only once the server
	// holds the image (Image.OS and Image.Architecture; F-953).
	Platforms []string
}

// VolumeSpec is what a volume is created from.
type VolumeSpec struct {
	Name   string
	Labels map[string]string
}

// Volume is one volume of a server. Its name is its only identifier
// (F-669).
type Volume struct {
	Name   string
	Labels map[string]string
}

// Image is one image that a server holds.
type Image struct {
	ID string
	// References are the references under which the server holds the
	// image, each once and in ascending order. An image that was pulled
	// by digest has the reference of the pull (F-959).
	References []string
	// Volumes are the paths that the image declares as volumes. A path
	// that no mount covers gets an anonymous volume (F-128).
	Volumes []string
	// Labels are the labels of the image. A container inherits each of
	// them that its creation does not set itself.
	Labels map[string]string
	// OS and Architecture are the platform of the image as the server
	// holds it, for example "linux" and "amd64".
	OS           string
	Architecture string
	// HealthCheck states that the image declares a health check, and
	// StartPeriod that this health check has a start period
	// (docs/spec/08-services.md, SVC-015 and SVC-018). An image whose
	// health check is switched off declares none (F-954).
	HealthCheck bool
	StartPeriod bool
}
