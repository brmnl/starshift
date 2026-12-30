package engine

import (
	"io"
	"io/fs"
	"time"
)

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
}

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

// ContainerSpec is what a container is created from. It holds the
// properties that the procedures of the design set.
type ContainerSpec struct {
	// Name is the name of the container, which no other container of the
	// server has. It has no maximum length (F-718).
	Name string
	// Image is the reference of the image, which the server must hold.
	Image string
	// Command replaces the command of the image when it is not empty.
	Command []string
	// Hostname is the host name of the container. Without one the engine
	// uses the short identifier (F-721).
	Hostname string
	// Labels state what the container is. They cannot be changed later
	// (F-113).
	Labels map[string]string
	// RestartPolicy is the restart policy. Empty means RestartNo.
	RestartPolicy RestartPolicy
	// StopSignal is the stop signal. Empty means that of the image, or
	// SIGTERM where the image names none (F-521).
	StopSignal string
	// StopTimeout is the time that a stop gives the process after its
	// stop signal. Zero means that the container names none.
	StopTimeout time.Duration
	// Networks are all the networks of the container, each with its
	// aliases (F-175).
	Networks []Attachment
	// Mounts are the volumes and the paths of the server that the
	// container uses.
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
	StartedAt     time.Time
	RestartPolicy RestartPolicy
	// StopSignal is the stop signal of the container, or empty: then
	// SIGTERM is its stop signal (F-521).
	StopSignal string
	// StopTimeout is the stop timeout of the container, or zero where it
	// names none.
	StopTimeout time.Duration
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
}

// ExecSpec is what an exec is created from.
type ExecSpec struct {
	// Command is the program and its arguments.
	Command []string
	// Stdin states that ExecStart sends a standard input.
	Stdin bool
}

// Streams are the streams of the process of an exec. A nil stream is not
// connected.
type Streams struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Exec is the state of an exec.
type Exec struct {
	ID string
	// Running states that the process runs.
	Running bool
	// ExitCode is the exit status of the process, or nil until the
	// process has ended (F-662).
	ExitCode *int
}

// NetworkSpec is what a network is created from.
type NetworkSpec struct {
	Name   string
	Labels map[string]string
	// Internal makes a network without a route to other networks (F-183).
	Internal bool
}

// Network is one network of a server.
type Network struct {
	ID       string
	Name     string
	Labels   map[string]string
	Internal bool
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
	// image.
	References []string
	// Volumes are the paths that the image declares as volumes. A path
	// that no mount covers gets an anonymous volume (F-128).
	Volumes []string
}
