package operation

import (
	"context"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/script"
)

// Delivery is the local registry of a deployment that delivers its images
// without a registry (docs/spec/03-build-and-images.md, IMG-032 to
// IMG-034). It runs on the operator machine in read-only mode by the
// time the operation begins, and the images of the request that name its
// registry address lie in it.
type Delivery interface {
	// Registry returns the registry address, 127.0.0.1:<port>.
	Registry() string
	// Port returns the port of the local registry, which is the port of
	// the forwarding on each server as well.
	Port() int
	// Auth returns the credential of the invocation for the registry
	// address, which every pull from the local registry carries.
	Auth() engine.RegistryAuth
	// Delivered is called once, when the preflight phase has made sure
	// that every targeted server holds the images, or has failed to: the
	// local registry is then no longer needed (IMG-037).
	Delivered(ctx context.Context)
}

// Forwarder adds and cancels the one forwarding of the shared connection
// to a server (docs/spec/02-servers-and-ssh.md, HST-016).
// *transport.Connection is one.
type Forwarder interface {
	Forward(ctx context.Context, port int) error
	CancelForward(ctx context.Context, port int) error
}

// cancelLimit is the deadline of the cancellation of a forwarding, which
// runs also after the work of the invocation ended.
const cancelLimit = 30 * time.Second

// The steps of a delivery through the local registry.
const (
	stepForward output.Step = "forward"
	stepVerify  output.Step = "verify_forwarding"
)

// delivers reports whether a reference is one of the local registry.
func (d *deployment) delivers(reference string) bool {
	return d.request.Delivery != nil && strings.HasPrefix(reference, d.request.Delivery.Registry()+"/")
}

// deliveryConditions returns the conditions of IMG-036 that a server
// shows before a forwarding is requested: registry settings of its engine
// that do not reach 127.0.0.1 without TLS, and a port of the forwarding
// that a socket of the server listens on already. Each is one error, and
// all that are found are returned.
func (d *deployment) deliveryConditions(ctx context.Context, s *site) []error {
	var found []error
	if !coversLoopback(s.observed.Info.InsecureRegistries, d.request.Delivery.Registry()) {
		found = append(found, d.insecureMissing(s))
	}
	port := d.request.Delivery.Port()
	listeners, err := script.ReadListeners(ctx, s.link.Runner, port)
	switch {
	case err != nil:
		found = append(found, d.notVerified(s, err))
	case len(listeners) > 0:
		found = append(found, d.portInUse(s, port, listeners))
	}
	return found
}

// coversLoopback reports whether the registry settings of an engine
// reach the registry address on 127.0.0.1 without TLS: a range that holds
// 127.0.0.1, or the registry address itself (F-951).
func coversLoopback(insecure []string, registry string) bool {
	loopback := netip.MustParseAddr("127.0.0.1")
	for _, entry := range insecure {
		if entry == registry {
			return true
		}
		if prefix, err := netip.ParsePrefix(entry); err == nil && prefix.Contains(loopback) {
			return true
		}
	}
	return false
}

// deliver pulls one image from the local registry onto a server
// (IMG-034): it adds the forwarding, verifies that the listener of the
// forwarding on the server is bound to 127.0.0.1 alone, pulls the image
// by its digest with the credential of the invocation, and cancels the
// forwarding, in every case. A listener on any other address cancels the
// forwarding at once, before the server is asked to pull anything.
func (d *deployment) deliver(ctx context.Context, s *site, reference string) error {
	if found := d.deliveryConditions(ctx, s); len(found) > 0 {
		return errors.Join(found...)
	}
	if s.link.Forward == nil {
		return d.internal(errors.New("the server " + s.server.Name + " is reached without a connection that can forward"))
	}
	port := d.request.Delivery.Port()
	place := output.Place{Phase: output.PhasePreflight, Server: s.server.Name}
	d.emit(output.StepStarted{Place: place, Step: stepForward, Waits: d.request.Delivery.Registry()})
	err := s.link.Forward.Forward(ctx, port)
	d.emit(output.StepFinished{Place: place, Step: stepForward, State: stateOf(err), Detail: d.request.Delivery.Registry()})
	if err != nil {
		// A refused forwarding may still have been added; it is cancelled
		// as every other one.
		return errors.Join(d.forwardingRefused(s, port, err), d.cancelForward(ctx, s, port))
	}
	d.emit(output.StepStarted{Place: place, Step: stepVerify, Waits: d.request.Delivery.Registry()})
	listeners, err := script.ReadListeners(ctx, s.link.Runner, port)
	exposed := err == nil && !onlyLoopback(listeners)
	verified := err == nil && !exposed
	state := output.StateDone
	if !verified {
		state = output.StateFailed
	}
	d.emit(output.StepFinished{Place: place, Step: stepVerify, State: state, Detail: d.request.Delivery.Registry()})
	if !verified {
		cancelled := d.cancelForward(ctx, s, port)
		if exposed {
			return errors.Join(d.forwardingExposed(s, port, listeners), cancelled)
		}
		return errors.Join(d.notVerified(s, err), cancelled)
	}
	pulled := d.pull(ctx, s, reference)
	return errors.Join(pulled, d.cancelForward(ctx, s, port))
}

// stepTag is the step that gives a delivered image its stable tag.
const stepTag output.Step = "tag_image"

// stableTag gives an image that a server holds from the local registry
// its stable tag there (IMG-035). The tag names the repository of the
// image without the registry address, so it does not change with the
// port, and the version of the release.
func (d *deployment) stableTag(ctx context.Context, s *site, image engine.Image, reference string) error {
	name, _, _ := strings.Cut(strings.TrimPrefix(reference, d.request.Delivery.Registry()+"/"), "@")
	repository := deploy.StableRepository(d.namespace, name)
	for _, held := range image.References {
		if strings.HasPrefix(held, repository+":") {
			return nil
		}
	}
	place := output.Place{Phase: output.PhasePreflight, Server: s.server.Name}
	d.emit(output.StepStarted{Place: place, Step: stepTag, Waits: reference})
	tag, err := s.reached.StableTag(ctx, image, reference, repository, d.request.Plan.Release.Version)
	d.emit(output.StepFinished{Place: place, Step: stepTag, State: stateOf(err), Detail: tag})
	return err
}

// onlyLoopback reports whether the listeners of a forwarding are bound to
// 127.0.0.1 and to no other address: at least one listener, and none
// elsewhere.
func onlyLoopback(listeners []netip.Addr) bool {
	if len(listeners) == 0 {
		return false
	}
	loopback := netip.MustParseAddr("127.0.0.1")
	for _, address := range listeners {
		if address.Unmap() != loopback {
			return false
		}
	}
	return true
}

// cancelForward cancels the forwarding of a server, also after the work
// of the invocation ended, with a deadline of its own. A failure is
// returned as a refusal: nothing was touched on any server.
func (d *deployment) cancelForward(ctx context.Context, s *site, port int) error {
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelLimit)
	defer cancel()
	if err := s.link.Forward.CancelForward(limited, port); err != nil {
		return &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.ImageDeliveryRefused,
			Message:  "the forwarding to the local registry on " + s.server.Name + " could not be cancelled",
			Scope:    exit.Scope{Server: s.server.Name, Operation: d.request.Operation},
			Cause:    err.Error(),
			Observed: "no service was touched on any server; the forwarding ends with the connection when the command ends",
			Next:     []exit.Action{{Action: "run the command again"}},
		}
	}
	return nil
}

// pull pulls an image from the local registry, with the credential of the
// invocation, and reports the step.
func (d *deployment) pull(ctx context.Context, s *site, reference string) error {
	place := output.Place{Phase: output.PhasePreflight, Server: s.server.Name}
	d.emit(output.StepStarted{Place: place, Step: output.StepPullImage, Waits: reference})
	err := s.reached.PullImage(ctx, reference)
	state := stateOf(err)
	if err != nil && ctx.Err() != nil {
		state = output.StateFailed
	}
	d.emit(output.StepFinished{Place: place, Step: output.StepPullImage, State: state, Detail: reference})
	return err
}

// twoWays is the second way forward of every condition of IMG-036.
const twoWays = "or configure a registry for the project (registry.server), so that no image is delivered through the local registry"

// insecureMissing is the condition of a server whose engine does not
// reach 127.0.0.1 without TLS.
func (d *deployment) insecureMissing(s *site) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ImageDeliveryRefused,
		Message:  "the Docker Engine of " + s.server.Name + " does not accept the local registry on 127.0.0.1 without TLS",
		Scope:    exit.Scope{Server: s.server.Name, Operation: d.request.Operation, Phase: string(output.PhasePreflight)},
		Cause:    "its registry settings list no range of insecure registries that holds 127.0.0.1 (insecure-registries: " + strings.Join(s.observed.Info.InsecureRegistries, ", ") + ")",
		Observed: "no service was touched on any server",
		Next: []exit.Action{
			{Action: "add the entry 127.0.0.0/8 to insecure-registries in the settings of the Docker daemon of the server"},
			{Action: twoWays},
		},
	}
}

// portInUse is the condition of a server on which a socket listens on
// the port of the forwarding already.
func (d *deployment) portInUse(s *site, port int, listeners []netip.Addr) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ImageDeliveryRefused,
		Message:  "the port " + strconv.Itoa(port) + " of the forwarding to the local registry is in use on " + s.server.Name,
		Scope:    exit.Scope{Server: s.server.Name, Operation: d.request.Operation, Phase: string(output.PhasePreflight)},
		Cause:    "a socket listens on " + addresses(listeners, port) + ", of another program or of another deployment",
		Observed: "no forwarding was requested, and no service was touched on any server",
		Next: []exit.Action{
			{Action: "choose a free port with the key registry.transfer.port, or wait for the other deployment to end"},
			{Action: twoWays},
		},
	}
}

// forwardingRefused is the condition of a server whose SSH server refused
// the forwarding.
func (d *deployment) forwardingRefused(s *site, port int, err error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ImageDeliveryRefused,
		Message:  "the SSH server of " + s.server.Name + " refused the forwarding to the local registry",
		Scope:    exit.Scope{Server: s.server.Name, Operation: d.request.Operation, Phase: string(output.PhasePreflight)},
		Cause:    err.Error(),
		Observed: "no image was pulled, and no service was touched on any server",
		Next: []exit.Action{
			{Action: "allow the remote forwarding in the SSH server: AllowTcpForwarding, DisableForwarding and PermitListen; for a key with restrict, add port-forwarding and permitlisten=\"127.0.0.1:" + strconv.Itoa(port) + "\""},
			{Action: twoWays},
		},
	}
}

// forwardingExposed is the condition of a server that bound the listener
// of the forwarding to another address than 127.0.0.1.
func (d *deployment) forwardingExposed(s *site, port int, listeners []netip.Addr) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ImageDeliveryRefused,
		Message:  "the SSH server of " + s.server.Name + " bound the forwarding to the local registry to another address than 127.0.0.1",
		Scope:    exit.Scope{Server: s.server.Name, Operation: d.request.Operation, Phase: string(output.PhasePreflight)},
		Cause:    "sockets listen on " + addresses(listeners, port) + "; the setting GatewayPorts of the SSH server binds a remote forwarding to every address",
		Observed: "the forwarding was cancelled at once, the local registry served nothing through it, and no service was touched on any server",
		Next: []exit.Action{
			{Action: "set GatewayPorts to no or to clientspecified in the settings of the SSH server"},
			{Action: twoWays},
		},
	}
}

// notVerified is the failure to read the listeners of a server.
func (d *deployment) notVerified(s *site, err error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ImageDeliveryRefused,
		Message:  "the sockets of " + s.server.Name + " that listen on the port of the forwarding could not be read",
		Scope:    exit.Scope{Server: s.server.Name, Operation: d.request.Operation, Phase: string(output.PhasePreflight)},
		Cause:    err.Error(),
		Observed: "the local registry served nothing to the server, and no service was touched on any server",
		Next:     []exit.Action{{Action: "check that the account can read /proc/net/tcp on the server, then run the command again"}, {Action: twoWays}},
	}
}

// addresses names the addresses of listeners with the port.
func addresses(listeners []netip.Addr, port int) string {
	names := make([]string, 0, len(listeners))
	for _, address := range listeners {
		names = append(names, netip.AddrPortFrom(address, uint16(port)).String()) //nolint:gosec // The port is from 1024 to 65535.
	}
	return strings.Join(names, ", ")
}
