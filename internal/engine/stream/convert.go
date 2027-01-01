package stream

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/brmnl/starshift/internal/engine"
)

const (
	// The forms of the test of a health check.
	healthNone  = "NONE"
	healthExec  = "CMD"
	healthShell = "CMD-SHELL"

	// noNewPrivileges is the security option that the request sends, and
	// noNewPrivilegesShort the form without a value, which means the
	// same.
	noNewPrivileges      = "no-new-privileges:true"
	noNewPrivilegesShort = "no-new-privileges"

	// capabilityPrefix begins the name of a capability as the library
	// sends it and as an inspection returns it.
	capabilityPrefix = "CAP_"

	variableSeparator = "="
	nameSeparator     = "/"

	maxPort = 65535
)

// networkNone is the network mode of a container without a network.
const networkNone = "none"

// unsendable returns the error for a specification that the library has
// no form for. The request is not sent.
func unsendable(format string, arguments ...any) error {
	return &engine.ResponseError{Message: "the request was not sent: " + fmt.Sprintf(format, arguments...)}
}

// createOptions turns the specification of a container into the request
// of the library.
func createOptions(spec engine.ContainerSpec) (client.ContainerCreateOptions, error) {
	config := &container.Config{
		Hostname:    spec.Hostname,
		User:        spec.User,
		Cmd:         spec.Command,
		Image:       spec.Image,
		WorkingDir:  spec.WorkingDir,
		Entrypoint:  spec.Entrypoint,
		Labels:      spec.Labels,
		StopSignal:  spec.StopSignal,
		Healthcheck: healthConfig(spec.HealthCheck),
	}
	for _, variable := range spec.Environment {
		value := variable.Value
		if variable.IsSecret() {
			// The value of a secret leaves its type here: the request
			// that creates the container is its consumer (SCT-016).
			value = string(variable.Secret.Reveal())
		}
		config.Env = append(config.Env, variable.Name+variableSeparator+value)
	}
	if spec.StopTimeout != 0 {
		seconds := int(spec.StopTimeout / time.Second)
		config.StopTimeout = &seconds
	}

	policy := spec.RestartPolicy
	if policy == "" {
		policy = engine.RestartNo
	}
	host := &container.HostConfig{
		LogConfig:      container.LogConfig{Type: spec.Logging.Driver, Config: spec.Logging.Options},
		RestartPolicy:  container.RestartPolicy{Name: container.RestartPolicyMode(policy), MaximumRetryCount: spec.RestartRetries},
		CapAdd:         spec.Security.CapAdd,
		CapDrop:        spec.Security.CapDrop,
		PidMode:        container.PidMode(spec.Security.PIDMode),
		Privileged:     spec.Security.Privileged,
		ReadonlyRootfs: spec.Security.ReadOnly,
		Sysctls:        spec.Security.Sysctls,
		Resources:      container.Resources{Memory: spec.Resources.Memory, NanoCPUs: spec.Resources.NanoCPUs},
	}
	if spec.Init {
		host.Init = &spec.Init
	}
	if spec.Security.NoNewPrivileges {
		host.SecurityOpt = []string{noNewPrivileges}
	}
	if spec.Resources.PidsLimit != 0 {
		host.PidsLimit = &spec.Resources.PidsLimit
	}
	for _, m := range spec.Mounts {
		requested := mount.Mount{Type: mount.Type(m.Type), Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly}
		if m.Type == engine.MountTmpfs && m.Size != 0 {
			requested.TmpfsOptions = &mount.TmpfsOptions{SizeBytes: m.Size}
		}
		host.Mounts = append(host.Mounts, requested)
	}
	for _, p := range spec.Ports {
		port, binding, err := portBinding(p)
		if err != nil {
			return client.ContainerCreateOptions{}, err
		}
		if config.ExposedPorts == nil {
			config.ExposedPorts = network.PortSet{}
			host.PortBindings = network.PortMap{}
		}
		config.ExposedPorts[port] = struct{}{}
		host.PortBindings[port] = append(host.PortBindings[port], binding)
	}

	var networking *network.NetworkingConfig
	if len(spec.Networks) == 0 && spec.NoNetwork {
		host.NetworkMode = networkNone
	}
	if len(spec.Networks) > 0 {
		// The first network is the one that the container is created in;
		// the request names every network with its settings (F-175).
		host.NetworkMode = container.NetworkMode(spec.Networks[0].Network)
		networking = &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{}}
		for _, attachment := range spec.Networks {
			networking.EndpointsConfig[attachment.Network] = &network.EndpointSettings{
				Aliases:    attachment.Aliases,
				GwPriority: attachment.GatewayPriority,
			}
		}
	}
	return client.ContainerCreateOptions{Name: spec.Name, Config: config, HostConfig: host, NetworkingConfig: networking}, nil
}

// portBinding turns a published port into the forms of the library.
func portBinding(p engine.Port) (network.Port, network.PortBinding, error) {
	if p.ContainerPort < 1 || p.ContainerPort > maxPort || p.HostPort < 1 || p.HostPort > maxPort {
		return network.Port{}, network.PortBinding{}, unsendable("the published port %d to %d is out of range", p.HostPort, p.ContainerPort)
	}
	port, ok := network.PortFrom(uint16(p.ContainerPort), network.IPProtocol(p.Protocol))
	if !ok {
		return network.Port{}, network.PortBinding{}, unsendable("the protocol %s of a published port is not valid", strconv.Quote(p.Protocol))
	}
	binding := network.PortBinding{HostPort: strconv.Itoa(p.HostPort)}
	if p.HostIP != "" {
		address, err := netip.ParseAddr(p.HostIP)
		if err != nil {
			return network.Port{}, network.PortBinding{}, unsendable("the address of a published port is not valid")
		}
		binding.HostIP = address
	}
	return port, binding, nil
}

// healthConfig turns a health check into the form of the library. The
// zero value leaves the health check of the image as it is.
func healthConfig(check engine.HealthCheck) *container.HealthConfig {
	if check.Disable {
		return &container.HealthConfig{Test: []string{healthNone}}
	}
	config := &container.HealthConfig{
		Interval:      check.Interval,
		Timeout:       check.Timeout,
		StartPeriod:   check.StartPeriod,
		StartInterval: check.StartInterval,
		Retries:       check.Retries,
	}
	switch {
	case len(check.Command) == 0:
		if check.Interval == 0 && check.Timeout == 0 && check.StartPeriod == 0 && check.StartInterval == 0 && check.Retries == 0 {
			return nil
		}
	case check.Shell:
		config.Test = append([]string{healthShell}, check.Command...)
	default:
		config.Test = append([]string{healthExec}, check.Command...)
	}
	return config
}

// containerOf turns the answer of an inspection into a container. The
// engine sends every part of it; an answer without one is refused.
func containerOf(inspected container.InspectResponse) (engine.Container, error) {
	if inspected.State == nil || inspected.Config == nil || inspected.HostConfig == nil {
		return engine.Container{}, errors.New("the inspection of the container lacks its state or its configuration")
	}
	config, host := inspected.Config, inspected.HostConfig
	result := engine.Container{
		ID:             inspected.ID,
		Name:           strings.TrimPrefix(inspected.Name, nameSeparator),
		Image:          config.Image,
		Labels:         config.Labels,
		State:          engine.State(inspected.State.Status),
		Health:         engine.HealthNone,
		ExitCode:       inspected.State.ExitCode,
		Entrypoint:     config.Entrypoint,
		Command:        config.Cmd,
		WorkingDir:     config.WorkingDir,
		User:           config.User,
		Hostname:       config.Hostname,
		Init:           host.Init != nil && *host.Init,
		RestartPolicy:  engine.RestartPolicy(host.RestartPolicy.Name),
		RestartRetries: host.RestartPolicy.MaximumRetryCount,
		StopSignal:     config.StopSignal,
		Resources:      engine.Resources{Memory: host.Memory, NanoCPUs: host.NanoCPUs},
		Security: engine.Security{
			CapAdd:     capabilities(host.CapAdd),
			CapDrop:    capabilities(host.CapDrop),
			ReadOnly:   host.ReadonlyRootfs,
			Privileged: host.Privileged,
			PIDMode:    string(host.PidMode),
			Sysctls:    host.Sysctls,
		},
		Logging:      engine.Logging{Driver: host.LogConfig.Type, Options: host.LogConfig.Config},
		RestartCount: inspected.RestartCount,
	}
	if created, err := time.Parse(time.RFC3339Nano, inspected.Created); err == nil {
		result.Created = created
	}
	if inspected.State.Health != nil {
		result.Health = engine.Health(inspected.State.Health.Status)
	}
	// A container that was never started has the zero time of the engine,
	// the year 1, which is the zero time of Go as well.
	if started, err := time.Parse(time.RFC3339Nano, inspected.State.StartedAt); err == nil {
		result.StartedAt = started
	}
	// The same holds for a container whose process never ended.
	if finished, err := time.Parse(time.RFC3339Nano, inspected.State.FinishedAt); err == nil {
		result.FinishedAt = finished
	}
	for _, entry := range config.Env {
		name, value, _ := strings.Cut(entry, variableSeparator)
		result.Environment = append(result.Environment, engine.Variable{Name: name, Value: value})
	}
	if config.StopTimeout != nil {
		result.StopTimeout = time.Duration(*config.StopTimeout) * time.Second
	}
	if host.PidsLimit != nil {
		result.Resources.PidsLimit = *host.PidsLimit
	}
	for _, option := range host.SecurityOpt {
		if option == noNewPrivileges || option == noNewPrivilegesShort {
			result.Security.NoNewPrivileges = true
		}
	}
	if config.Healthcheck != nil {
		result.HealthCheck = healthCheckOf(*config.Healthcheck)
	}
	result.Mounts = mountsOf(inspected.Mounts, host.Mounts)
	for port, bindings := range host.PortBindings {
		for _, binding := range bindings {
			published := engine.Port{ContainerPort: int(port.Num()), Protocol: string(port.Proto())}
			if binding.HostIP.IsValid() {
				published.HostIP = binding.HostIP.String()
			}
			// A binding without a host port gets one at the start.
			published.HostPort, _ = strconv.Atoi(binding.HostPort)
			result.Ports = append(result.Ports, published)
		}
	}
	slices.SortFunc(result.Ports, func(a, b engine.Port) int {
		return cmp.Or(cmp.Compare(a.ContainerPort, b.ContainerPort), cmp.Compare(a.Protocol, b.Protocol), cmp.Compare(a.HostPort, b.HostPort), cmp.Compare(a.HostIP, b.HostIP))
	})
	if inspected.NetworkSettings != nil {
		for name, endpoint := range inspected.NetworkSettings.Networks {
			if endpoint == nil {
				continue
			}
			result.Networks = append(result.Networks, engine.Attachment{
				Network:         name,
				NetworkID:       endpoint.NetworkID,
				Aliases:         endpoint.Aliases,
				GatewayPriority: endpoint.GwPriority,
			})
		}
		// The engine sends the networks as a map. They are returned in
		// the order of their names.
		slices.SortFunc(result.Networks, func(a, b engine.Attachment) int { return cmp.Compare(a.Network, b.Network) })
	}
	return result, nil
}

// capabilities returns the names of capabilities without their prefix, as
// package engine writes them. The library sends each with the prefix, and
// an inspection returns what was sent.
func capabilities(names []string) []string {
	if names == nil {
		return nil
	}
	plain := make([]string, len(names))
	for i, name := range names {
		plain[i] = strings.TrimPrefix(name, capabilityPrefix)
	}
	return plain
}

// healthCheckOf turns the health check of a configuration into the form
// of package engine.
func healthCheckOf(config container.HealthConfig) engine.HealthCheck {
	check := engine.HealthCheck{
		Interval:      config.Interval,
		Timeout:       config.Timeout,
		Retries:       config.Retries,
		StartPeriod:   config.StartPeriod,
		StartInterval: config.StartInterval,
	}
	if len(config.Test) == 0 {
		return check
	}
	switch config.Test[0] {
	case healthNone:
		return engine.HealthCheck{Disable: true}
	case healthShell:
		check.Command, check.Shell = config.Test[1:], true
	case healthExec:
		check.Command = config.Test[1:]
	}
	return check
}

// mountsOf returns the mounts of a container as the engine mounted them.
// The size of a file system in memory is stated among the requested
// mounts only, which an inspection returns and a listing does not.
func mountsOf(points []container.MountPoint, requested []mount.Mount) []engine.Mount {
	var mounts []engine.Mount
	for _, point := range points {
		m := engine.Mount{Type: engine.MountType(point.Type), Source: point.Source, Target: point.Destination, ReadOnly: !point.RW}
		switch point.Type {
		case mount.TypeVolume:
			// The source of a volume is its name; the engine states the
			// path of its data on the server as the source.
			m.Source = point.Name
		case mount.TypeTmpfs:
			m.Source = ""
			for _, r := range requested {
				if r.Type == mount.TypeTmpfs && r.Target == point.Destination && r.TmpfsOptions != nil {
					m.Size = r.TmpfsOptions.SizeBytes
				}
			}
		}
		mounts = append(mounts, m)
	}
	return mounts
}

// summaryOf turns one container of a listing into a summary.
func summaryOf(item container.Summary) engine.ContainerSummary {
	summary := engine.ContainerSummary{
		ID:     item.ID,
		Image:  item.Image,
		Labels: item.Labels,
		State:  engine.State(item.State),
		Mounts: mountsOf(item.Mounts, nil),
	}
	if item.Created > 0 {
		summary.Created = time.Unix(item.Created, 0).UTC()
	}
	if len(item.Names) > 0 {
		summary.Name = strings.TrimPrefix(item.Names[0], nameSeparator)
	}
	return summary
}
