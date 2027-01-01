package definition

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"github.com/brmnl/starshift/internal/duration"
)

// Definition is the rendered definition of the container of one service on
// one server: what a release record holds for the service, and what the
// definition hash covers (docs/spec/04-deployment-and-releases.md, REL-002
// and REL-004). Build and Decode return it in its normal form.
//
// The comment of each field names the key of a service that states it and
// the requirement that owns the key.
type Definition struct {
	// ImageDigest is the digest of the image, such as "sha256:" and 64
	// hexadecimal characters. The repository of the image is no part of a
	// definition: a container matches by the digest (REL-002).
	ImageDigest string `json:"image_digest"`
	// Entrypoint replaces the entry point of the image (entrypoint,
	// SVC-004). Null means the entry point of the image, and an empty list
	// removes it.
	Entrypoint []string `json:"entrypoint"`
	// Command replaces the command of the image (command, SVC-004). Null
	// means the command of the image.
	Command []string `json:"command"`
	// WorkingDir is the working directory (working_dir, SVC-004). Empty
	// means that of the image.
	WorkingDir string `json:"working_dir"`
	// Environment holds the environment variables in effect on the server
	// (environment and server_environment, SVC-005 and SVC-006), in the
	// order of their names. The release metadata variables of SVC-007 are
	// no part of it.
	Environment []Variable `json:"environment"`
	// User is the user of the process (user, SVC-041). Empty means the
	// user of the image.
	User string `json:"user"`
	// Hostname is the host name of the container (hostname, SVC-013).
	Hostname string `json:"hostname"`
	// Labels holds the labels of the user (labels, SVC-014). The labels of
	// the namespace dev.starshift. are no part of it.
	Labels map[string]string `json:"labels"`
	// Init runs the init process of Docker in the container (init,
	// SVC-027).
	Init bool `json:"init"`
	// Health holds the settings of the readiness check (health, SVC-015
	// to SVC-020).
	Health Health `json:"health"`
	// Restart is the restart policy (restart, SVC-028).
	Restart Restart `json:"restart"`
	// Stop holds the stop signal and the stop timeout (stop_signal and
	// stop_timeout, SVC-026).
	Stop Stop `json:"stop"`
	// Resources holds the resource limits (mem_limit and cpus, SVC-036;
	// pids_limit, SVC-038).
	Resources Resources `json:"resources"`
	// Safety holds the safety settings (SVC-038 to SVC-042).
	Safety Safety `json:"safety"`
	// Logging is the logging configuration (logging, SVC-034 and
	// SVC-035).
	Logging Logging `json:"logging"`
	// Networks holds the networks of the container with its aliases
	// (docs/spec/11-networking.md, NET-004 and NET-011; network, NET-023
	// and NET-024): the default network first, then the others in the
	// order of their names.
	Networks []Network `json:"networks"`
	// Mounts holds the volumes and bind mounts (volumes,
	// docs/spec/09-stateful-services-and-storage.md, DAT-021) and the file
	// systems in memory (tmpfs, SVC-040), in the order of their targets.
	Mounts []Mount `json:"mounts"`
	// SecretFiles holds the secrets that the container receives as files
	// (secrets, docs/spec/12-secrets.md, SCT-017), in the order of their
	// target paths. A definition without one has no member of it in the
	// JSON form and in the canonical form, so that the hash of such a
	// definition is the one of scheme 1 as it was.
	SecretFiles []SecretFile `json:"secret_files,omitempty"`
}

// SecretFile is one secret that a container receives as a file: the name
// of the secret, the path of the file in the container and its mode
// (docs/spec/12-secrets.md, SCT-017 and SCT-018). It never holds the
// value of the secret.
type SecretFile struct {
	// Secret is the name of the secret.
	Secret string `json:"secret"`
	// Target is the absolute path of the file in the container:
	// /run/secrets/<name> for a target that is a file name.
	Target string `json:"target"`
	// Mode is the mode of the file as the configuration writes it, four
	// octal digits such as "0400".
	Mode string `json:"mode"`
}

// SecretsFolder is the folder of the secret files whose target is a file
// name (SCT-017).
const SecretsFolder = "/run/secrets"

// Permissions returns the mode of the file as permission bits. A mode
// that is not four octal digits gives 0400, the default of SCT-017: the
// validation of the configuration accepts no other.
func (f SecretFile) Permissions() fs.FileMode {
	if len(f.Mode) != 4 || f.Mode[0] != '0' {
		return 0o400
	}
	var mode fs.FileMode
	for i := 1; i < 4; i++ {
		c := f.Mode[i]
		if c < '0' || c > '7' {
			return 0o400
		}
		mode = mode<<3 | fs.FileMode(c-'0')
	}
	return mode
}

// Variable is one environment variable of a definition: a plain value, or
// a reference to a secret (docs/spec/12-secrets.md, SCT-016). It never
// holds the value of a secret.
type Variable struct {
	Name string `json:"name"`
	// Value is the plain value. It is empty for a reference to a secret.
	Value string `json:"value"`
	// Secret is the name of the secret whose value the variable receives
	// when the container is created, or empty for a plain value.
	Secret string `json:"secret"`
}

// Health holds the keys under health of a service, each with the value in
// effect. A duration of zero and a count of zero mean that the key has no
// value: the health check of the image, or Docker Engine, then gives it.
type Health struct {
	// Command is the command of the command check (health.command,
	// SVC-017), or null for a service that declares none.
	Command []string `json:"command"`
	// Shell states that Command is one text, which the shell of the image
	// runs: the configuration wrote the command as a string.
	Shell bool `json:"shell"`
	// Disable turns the health check of the image off (health.disable,
	// SVC-018).
	Disable bool `json:"disable"`
	// Interval, Timeout, Retries, StartPeriod and StartInterval are the
	// settings of the health check that Docker runs (SVC-017, SVC-018).
	Interval      Duration `json:"interval"`
	Timeout       Duration `json:"timeout"`
	Retries       int      `json:"retries"`
	StartPeriod   Duration `json:"start_period"`
	StartInterval Duration `json:"start_interval"`
	// StablePeriod is the period of the running-period check
	// (health.stable_period, SVC-019).
	StablePeriod Duration `json:"stable_period"`
	// ReadinessTimeout bounds every readiness check
	// (health.readiness_timeout, SVC-020).
	ReadinessTimeout Duration `json:"readiness_timeout"`
	// HTTP holds the keys of the HTTP probe of a service with a route
	// (SVC-016), whose interval and timeout are Interval and Timeout. It
	// is nil for a service without a route, and the member is then absent
	// from the JSON form and from the canonical form, so that the hash of
	// such a definition is the one of scheme 1 as it was.
	HTTP *Probe `json:"http,omitempty"`
}

// Restart is the restart policy of a container.
type Restart struct {
	// Policy is "no", "always", "unless-stopped" or "on-failure".
	Policy string `json:"policy"`
	// Retries is the <n> of on-failure:<n>, or zero.
	Retries int `json:"retries"`
}

// Stop holds how a container is stopped.
type Stop struct {
	// Signal is the stop signal. Empty means the stop signal that the
	// image declares, otherwise SIGTERM.
	Signal string `json:"signal"`
	// Timeout is the time that the process gets after the stop signal.
	Timeout Duration `json:"timeout"`
}

// Resources holds the resource limits of a container.
type Resources struct {
	// Memory is the limit of the memory in bytes, or zero for no limit.
	Memory int64 `json:"memory"`
	// NanoCPUs is the limit of the processor time in billionths of one
	// processor, or zero for no limit.
	NanoCPUs int64 `json:"nano_cpus"`
	// PidsLimit is the highest number of processes and threads, or zero
	// for pids_limit: unlimited.
	PidsLimit int64 `json:"pids_limit"`
}

// Safety holds the safety settings of a container.
type Safety struct {
	// NoNewPrivileges is the key no_new_privileges (SVC-038).
	NoNewPrivileges bool `json:"no_new_privileges"`
	// CapDrop and CapAdd are the keys cap_drop and cap_add (SVC-039), each
	// in the order of the names.
	CapDrop []string `json:"cap_drop"`
	CapAdd  []string `json:"cap_add"`
	// ReadOnly is the key read_only (SVC-040).
	ReadOnly bool `json:"read_only"`
	// Privileged is the key privileged, and PID the key pid: "host" or
	// empty (SVC-042). The validation of the configuration accepts either
	// only together with its named exception.
	Privileged bool   `json:"privileged"`
	PID        string `json:"pid"`
	// Exceptions holds the declared exceptions (exceptions, SVC-042), in
	// the order of their names, so that the record of a release states
	// them (SVC-043).
	Exceptions []string `json:"exceptions"`
}

// DriverEngineDefault is the logging driver of a service for which
// starshift sets no logging configuration (SVC-035).
const DriverEngineDefault = "engine-default"

// Logging is the logging configuration of a container.
type Logging struct {
	// Driver is "local", "json-file", "journald" or DriverEngineDefault.
	Driver string `json:"driver"`
	// Options holds the options of the driver, as they are passed to
	// Docker Engine.
	Options map[string]string `json:"options"`
}

// The gateway priorities of the attachments of a service container
// (NET-004).
const (
	// PriorityDefault is the priority of the default network, which gives
	// the container its default route.
	PriorityDefault = 100
	// PriorityOther is the priority of every other network.
	PriorityOther = 0
)

// Network is the attachment of a container to one network.
type Network struct {
	// Name is the name of the network on the server.
	Name string `json:"name"`
	// Aliases holds the names of the container on the network, in their
	// order.
	Aliases []string `json:"aliases"`
	// GatewayPriority is PriorityDefault or PriorityOther.
	GatewayPriority int `json:"gateway_priority"`
}

// The types of a mount.
const (
	MountVolume = "volume"
	MountBind   = "bind"
	MountTmpfs  = "tmpfs"
)

// Mount is one mount of a container.
type Mount struct {
	// Type is MountVolume, MountBind or MountTmpfs.
	Type string `json:"type"`
	// Source is the name of the volume on the server, or the path of a
	// bind mount. A managed volume has the name
	// <project>-<environment>-<volume> (DAT-022). A file system in memory
	// has no source.
	Source string `json:"source"`
	// Target is the path in the container.
	Target string `json:"target"`
	// ReadOnly states that the container cannot write to the mount.
	ReadOnly bool `json:"read_only"`
	// Shared states that several containers may have the mount mounted
	// for writing at the same time (DAT-026).
	Shared bool `json:"shared"`
	// External is true for a volume that starshift does not manage.
	External bool `json:"external"`
	// Size is the size of a file system in memory in bytes, or zero for
	// the default of the kernel.
	Size int64 `json:"size"`
}

// Duration is a duration of a definition. Its JSON form is a string in
// the form of the configuration, such as "30s" and "1m30s".
type Duration time.Duration

// String writes the duration in the form of the configuration.
func (d Duration) String() string {
	return duration.Format(time.Duration(d))
}

// MarshalJSON writes the duration as a JSON string.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.String())
}

// UnmarshalJSON reads the duration from a JSON string.
func (d *Duration) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return fmt.Errorf("definition: a duration is a string such as \"30s\": %w", err)
	}
	parsed, err := duration.Parse(text)
	if err != nil {
		return fmt.Errorf("definition: %w", err)
	}
	*d = Duration(parsed)
	return nil
}

// Decode reads the JSON form of a definition, as a release record holds
// it, and returns the definition in its normal form. A member that this
// version does not know is ignored.
func Decode(data []byte) (Definition, error) {
	var d Definition
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&d); err != nil {
		return Definition{}, fmt.Errorf("definition: the recorded definition cannot be read: %w", err)
	}
	return d.normal(), nil
}

// Encode writes the JSON form of the definition, as a release record
// holds it: the normal form, with the members in the order of the fields.
func (d Definition) Encode() ([]byte, error) {
	encoded, err := json.Marshal(d.normal())
	if err != nil {
		return nil, fmt.Errorf("definition: the definition cannot be written: %w", err)
	}
	return encoded, nil
}

// normal returns the definition in its normal form, in which two
// definitions of the same container are equal. A list whose order decides
// nothing is sorted and holds no entry twice. A list or map without
// content is empty and not nil, with three exceptions: a nil entry point
// and a nil command mean those of the image, and a nil health command
// means that the service declares none. An empty command means the same
// as none. The result shares nothing with d.
func (d Definition) normal() Definition {
	n := d
	if d.Entrypoint != nil {
		n.Entrypoint = append([]string{}, d.Entrypoint...)
	}
	n.Command = optional(d.Command)
	n.Health.Command = optional(d.Health.Command)
	if d.Health.HTTP != nil {
		probe := *d.Health.HTTP
		probe.Headers = make(map[string]string, len(d.Health.HTTP.Headers))
		for key, value := range d.Health.HTTP.Headers {
			probe.Headers[key] = value
		}
		probe.Status = set(d.Health.HTTP.Status)
		n.Health.HTTP = &probe
	}

	n.Environment = append([]Variable{}, d.Environment...)
	slices.SortStableFunc(n.Environment, func(a, b Variable) int { return cmp.Compare(a.Name, b.Name) })

	n.Labels = make(map[string]string, len(d.Labels))
	for key, value := range d.Labels {
		n.Labels[key] = value
	}
	n.Logging.Options = make(map[string]string, len(d.Logging.Options))
	for key, value := range d.Logging.Options {
		n.Logging.Options[key] = value
	}

	n.Safety.CapDrop = set(d.Safety.CapDrop)
	n.Safety.CapAdd = set(d.Safety.CapAdd)
	n.Safety.Exceptions = set(d.Safety.Exceptions)

	n.Networks = make([]Network, 0, len(d.Networks))
	for _, network := range d.Networks {
		network.Aliases = set(network.Aliases)
		n.Networks = append(n.Networks, network)
	}
	slices.SortStableFunc(n.Networks, func(a, b Network) int {
		return cmp.Or(cmp.Compare(b.GatewayPriority, a.GatewayPriority), cmp.Compare(a.Name, b.Name))
	})

	n.Mounts = append([]Mount{}, d.Mounts...)
	slices.SortStableFunc(n.Mounts, func(a, b Mount) int {
		return cmp.Or(cmp.Compare(a.Target, b.Target), cmp.Compare(a.Source, b.Source), cmp.Compare(a.Type, b.Type))
	})

	// A definition without secret files holds none, not an empty list, so
	// that its JSON form has no member of them.
	n.SecretFiles = nil
	if len(d.SecretFiles) > 0 {
		n.SecretFiles = slices.Clone(d.SecretFiles)
		slices.SortStableFunc(n.SecretFiles, func(a, b SecretFile) int {
			return cmp.Or(cmp.Compare(a.Target, b.Target), cmp.Compare(a.Secret, b.Secret), cmp.Compare(a.Mode, b.Mode))
		})
	}
	return n
}

// optional returns a copy of a list, or nil for a list without content.
func optional(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	return slices.Clone(list)
}

// set returns the entries of a list in ascending order, each once. The
// result is never nil.
func set(list []string) []string {
	sorted := append([]string{}, list...)
	slices.Sort(sorted)
	return slices.Compact(sorted)
}
