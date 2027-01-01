package deploy

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/secret"
)

// defaultName is the name of the default network of the project and
// environment of the tests.
const defaultName = project + "-" + environment + "-default"

// networksOf returns the networks of the server of a world.
func (w *world) networksOf() []engine.Network {
	w.tb.Helper()
	listed, err := w.server.NetworkList(w.tb.Context(), nil)
	if err != nil {
		w.tb.Fatalf("NetworkList: got %v, want no error", err)
	}
	return listed
}

// The default network of a project and environment is created where it is
// missing, as a bridge network that is not internal, with a /24 IPv4
// subnet, the gateway mode nat for both address families, a /64 IPv6
// subnet on a server with IPv6, and the labels of the project. A network
// that exists is used unchanged.
//
// Spec: NET-001, NET-002, NET-026, NET-027
func TestCreateNetworks(t *testing.T) {
	scripttest.Require(t)
	for _, ipv6 := range []bool{true, false} {
		name := map[bool]string{true: "server_with_ipv6", false: "server_without_ipv6"}[ipv6]
		t.Run(name, func(t *testing.T) {
			w := newBareWorld(t)
			s := w.direct(1)
			observed, err := s.Networks(t.Context(), w.namespace, ipv6)
			if err != nil || observed.Default != nil || len(observed.Findings) != 0 {
				t.Fatalf("Networks before the first deployment: got %+v and %v, want no network and no finding", observed, err)
			}
			created, err := s.CreateNetworks(t.Context(), w.namespace, ipv6)
			if err != nil || !slices.Equal(created, []string{defaultName}) {
				t.Fatalf("CreateNetworks: got %v and %v, want the default network created", created, err)
			}
			listed := w.networksOf()
			if len(listed) != 1 {
				t.Fatalf("networks: got %+v, want one", listed)
			}
			network := listed[0]
			if network.Name != defaultName || network.Driver != "bridge" || network.Internal || network.IPv6 != ipv6 ||
				network.GatewayModeIPv4 != engine.GatewayNAT || network.GatewayModeIPv6 != engine.GatewayNAT {
				t.Errorf("network: got %+v, want a bridge network that is not internal, with the gateway mode nat and IPv6: %t", network, ipv6)
			}
			sizes := map[string]int{}
			for _, subnet := range network.Subnets {
				sizes[subnet[strings.LastIndexByte(subnet, '/'):]]++
			}
			if sizes["/24"] != 1 || (sizes["/64"] == 1) != ipv6 || len(network.Subnets) != len(sizes) {
				t.Errorf("subnets: got %v, want one /24 and, with IPv6, one /64", network.Subnets)
			}
			labels := network.Labels
			if labels[LabelProject] != project || labels[LabelEnvironment] != environment || labels[LabelOperation] != operationOf(1) || !strings.HasPrefix(labels[LabelHash], "1:") || len(labels) != 4 {
				t.Errorf("labels: got %v, want the project, the environment, the operation and the definition hash, and no other", labels)
			}

			// A second operation reuses the network unchanged.
			again := w.direct(2)
			observed, err = again.Networks(t.Context(), w.namespace, ipv6)
			if err != nil || observed.Default == nil || observed.Default.ID != network.ID || len(observed.Findings) != 0 {
				t.Errorf("Networks after the creation: got %+v and %v, want the network without a finding", observed, err)
			}
			created, err = again.CreateNetworks(t.Context(), w.namespace, ipv6)
			if err != nil || len(created) != 0 || len(w.networksOf()) != 1 || w.networksOf()[0].ID != network.ID {
				t.Errorf("CreateNetworks a second time: got %v and %v with the networks %+v, want nothing created and the network unchanged", created, err, w.networksOf())
			}
		})
	}
}

// An object that holds the name of the default network without the
// labels of the project and environment is never used: it is the finding
// name.collision, which names the owner where the object has one. A
// labelled network with other options is reported and never changed.
//
// Spec: NET-002, NET-003, OPR-023
func TestNetworks_Findings(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name string
		spec engine.NetworkSpec
		want string
		// names is what the finding names.
		names string
	}{
		{"created_by_hand", engine.NetworkSpec{Name: defaultName}, check.NameCollision, "carries no labels"},
		{
			"of_another_project",
			engine.NetworkSpec{Name: defaultName, Labels: map[string]string{LabelProject: "shop-production", LabelEnvironment: "default"}},
			check.NameCollision, "project shop-production, environment default",
		},
		{
			"own_network_with_another_gateway_mode",
			engine.NetworkSpec{Name: defaultName, Labels: map[string]string{LabelProject: project, LabelEnvironment: environment}, IPv4Prefix: 24, IPv6Prefix: 64, GatewayMode: "nat-unprotected"},
			check.NetGatewayMode, "nat-unprotected",
		},
		{
			"own_network_without_ipv6",
			engine.NetworkSpec{Name: defaultName, Labels: map[string]string{LabelProject: project, LabelEnvironment: environment}, IPv4Prefix: 24, GatewayMode: engine.GatewayNAT},
			check.NetIPv6Mismatch, "has no IPv6",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newBareWorld(t)
			id, err := w.server.NetworkCreate(t.Context(), tt.spec)
			if err != nil {
				t.Fatalf("NetworkCreate: got %v, want no error", err)
			}
			s := w.direct(1)
			observed, err := s.Networks(t.Context(), w.namespace, true)
			if err != nil || len(observed.Findings) != 1 || observed.Findings[0].ID != tt.want || !strings.Contains(observed.Findings[0].Observed, tt.names) {
				t.Fatalf("Networks: got %+v and %v, want the finding %s that names %q", observed, err, tt.want, tt.names)
			}
			blocking := observed.Findings[0].Blocking()
			_, err = s.CreateNetworks(t.Context(), w.namespace, true)
			var refusal *exit.StructuredError
			if blocking && (!errors.As(err, &refusal) || string(refusal.Code) != tt.want || refusal.Class != exit.Failed) {
				t.Errorf("CreateNetworks beside a blocking finding: got %v, want the error of the finding with exit class 1", err)
			}
			if !blocking && err != nil {
				t.Errorf("CreateNetworks beside a warning: got %v, want no error", err)
			}
			if listed := w.networksOf(); len(listed) != 1 || listed[0].ID != id {
				t.Errorf("networks afterwards: got %+v, want the one network untouched", listed)
			}
		})
	}
}

// refusing is an engine that answers the creation of a network with an
// error, or not at all.
type refusing struct {
	engine.Engine
	err error
}

func (r refusing) NetworkCreate(context.Context, engine.NetworkSpec) (string, error) {
	return "", r.err
}

// A creation that the engine refuses fails with exit class 1 and names
// the network; a creation without an answer stops the work on the server;
// and no creation is sent without the lock.
//
// Spec: NET-002, REL-029, STA-012
func TestCreateNetworks_Failures(t *testing.T) {
	scripttest.Require(t)
	t.Run("refused_by_the_engine", func(t *testing.T) {
		w := newBareWorld(t)
		s := w.direct(1)
		s.Engine = refusing{Engine: s.Engine, err: &engine.ResponseError{Status: 403, Message: "all predefined address pools have been fully subnetted"}}
		_, err := s.CreateNetworks(t.Context(), w.namespace, true)
		failure := structured(t, err)
		if failure.Class != exit.Failed || failure.Code != exit.NetworkCreateFailed || !strings.Contains(failure.Message, defaultName) || !strings.Contains(failure.Cause, "address pools") {
			t.Errorf("error: got %+v, want exit class 1, the code network.create_failed, the network and the cause", failure)
		}
	})
	t.Run("without_an_answer", func(t *testing.T) {
		w := newBareWorld(t)
		s := w.direct(1)
		s.Engine = refusing{Engine: s.Engine, err: &engine.NoAnswerError{Request: "NetworkCreate", Err: errors.New("the connection is lost")}}
		_, err := s.CreateNetworks(t.Context(), w.namespace, true)
		var stopped *UnknownError
		if !errors.As(err, &stopped) || !stopped.Changed || stopped.Server != serverName {
			t.Errorf("error: got %v, want an *UnknownError that states that the server may have changed", err)
		}
	})
	t.Run("without_the_lock", func(t *testing.T) {
		w := newBareWorld(t)
		s := w.direct(1)
		if err := w.hold.Release(); err != nil {
			t.Fatalf("release the lock: got %v, want no error", err)
		}
		w.hold = nil
		_, err := s.CreateNetworks(t.Context(), w.namespace, true)
		var stopped *UnknownError
		if !errors.As(err, &stopped) || stopped.Changed || len(w.networksOf()) != 0 {
			t.Errorf("CreateNetworks without the lock: got %v and the networks %+v, want an *UnknownError and no network", err, w.networksOf())
		}
	})
}

// An image is looked up by its digest, pulled where the server does not
// hold it, with the credentials of its registry, and not pulled without
// the lock. A pull that the registry refuses is the refusal
// image.pull_failed, which names the image and the cause.
//
// Spec: IMG-042, IMG-031, IMG-008
func TestImages(t *testing.T) {
	scripttest.Require(t)
	const absent = "registry.example.com/shop/absent@sha256:4444444444444444444444444444444444444444444444444444444444444444"
	const published = "registry.example.com/shop/published@sha256:5555555555555555555555555555555555555555555555555555555555555555"
	w := newBareWorld(t)
	w.server.Publish(model.Image{Process: model.Process{Output: []string{"starts"}}}, published)
	s := w.direct(1)
	s.Auth = func(string) engine.RegistryAuth {
		return engine.RegistryAuth{Registry: "registry.example.com", Username: secret.New([]byte("ci")), Password: secret.New([]byte("password-of-the-registry"))}
	}

	image, held, err := s.ImageHeld(t.Context(), oldImage)
	if err != nil || !held || PlatformOf(image) != "linux/amd64" || !image.HealthCheck {
		t.Errorf("ImageHeld of an image that the server holds: got %+v, %t and %v, want the image with its platform and its health check", image, held, err)
	}
	if _, held, err := s.ImageHeld(t.Context(), published); err != nil || held {
		t.Errorf("ImageHeld of an image that the server does not hold: got %t and %v, want false", held, err)
	}
	if err := s.PullImage(t.Context(), published); err != nil {
		t.Fatalf("PullImage: got %v, want no error", err)
	}
	if _, held, err := s.ImageHeld(t.Context(), published); err != nil || !held {
		t.Errorf("ImageHeld after the pull: got %t and %v, want the image", held, err)
	}
	requests := w.server.Requests()
	if len(requests) != 1 || requests[0].Reference != published || requests[0].Auth.Registry != "registry.example.com" || string(requests[0].Auth.Password.Reveal()) != "password-of-the-registry" {
		t.Errorf("requests to the registry: got %d, want the one pull by the digest with the credentials of the registry", len(requests))
	}

	err = s.PullImage(t.Context(), absent)
	failure := structured(t, err)
	if failure.Class != exit.Refused || failure.Code != exit.ImagePullFailed || !strings.Contains(failure.Message, absent) || failure.Cause == "" || strings.Contains(failure.Error()+failure.Cause, "password-of-the-registry") {
		t.Errorf("error of a pull that the registry refuses: got %+v, want exit class 4, the code image.pull_failed, the image, the cause and no credential", failure)
	}

	if err := w.hold.Release(); err != nil {
		t.Fatalf("release the lock: got %v, want no error", err)
	}
	w.hold = nil
	var stopped *UnknownError
	if err := s.PullImage(t.Context(), absent); !errors.As(err, &stopped) || len(w.server.Requests()) != 2 {
		t.Errorf("PullImage without the lock: got %v after %d requests to the registry, want an *UnknownError and no further request", err, len(w.server.Requests()))
	}
	if PlatformOf(engine.Image{}) != "" {
		t.Errorf("PlatformOf an image that states none: got a platform, want none")
	}
}
