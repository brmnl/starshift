package model

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/secret"
)

// The references of the registry of the tests.
const (
	webTag      = "registry.example.com/shop/web:1.4.0"
	webDigest   = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	indexTag    = "registry.example.com/shop/worker:1.4.0"
	indexDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	absentImage = "registry.example.com/shop/web@sha256:3333333333333333333333333333333333333333333333333333333333333333"
	refused     = "refused.example.com:5000"
)

// messageOf returns the message of a ResponseError, or the empty text for
// another error.
func messageOf(err error) string {
	var response *engine.ResponseError
	if !errors.As(err, &response) {
		return ""
	}
	return response.Message
}

// The registry states the digest of an image by a tag and by a digest. It
// lists platforms for an image index only. What it does not hold answers
// 404, and a registry that refuses the connection 500 (F-953).
func TestImageResolve(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	s.Publish(Image{}, webTag, webImage)
	s.PublishIndex(Image{Platform: "linux/arm64"}, indexTag, otherImage)
	s.PublishIndex(Image{}, "registry.example.com/shop/default:1", "registry.example.com/shop/default@"+indexDigest)
	s.Publish(Image{}, "registry.example.com/shop/untagged:1")
	s.RefuseRegistry(refused)
	tests := []struct {
		name      string
		reference string
		want      engine.Descriptor
	}{
		{"tag_of_a_single_manifest", webTag, engine.Descriptor{Digest: webDigest}},
		{"digest_of_a_single_manifest", webImage, engine.Descriptor{Digest: webDigest}},
		{"tag_of_an_index", indexTag, engine.Descriptor{Digest: indexDigest, Platforms: []string{"linux/arm64"}}},
		{"digest_of_an_index", otherImage, engine.Descriptor{Digest: indexDigest, Platforms: []string{"linux/arm64"}}},
		{"index_of_the_default_platform", "registry.example.com/shop/default:1", engine.Descriptor{Digest: indexDigest, Platforms: []string{DefaultPlatform}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := s.ImageResolve(ctx, test.reference, engine.RegistryAuth{})
			if err != nil || got.Digest != test.want.Digest || !slices.Equal(got.Platforms, test.want.Platforms) {
				t.Errorf("ImageResolve(%s): got %+v and %v, want %+v", test.reference, got, err, test.want)
			}
		})
	}
	failures := []struct {
		name      string
		reference string
		want      string
		message   string
	}{
		{"tag_that_the_registry_does_not_hold", "registry.example.com/shop/web:1.5.0", wantResponse404, "manifest unknown: manifest unknown"},
		{"digest_that_the_registry_does_not_hold", absentImage, wantResponse404, "manifest unknown: manifest unknown"},
		{"repository_that_the_registry_does_not_hold", "registry.example.com/shop/absent:1.4.0", wantResponse404, "manifest unknown: manifest unknown"},
		{"registry_that_refuses_the_connection", refused + "/shop/web:1.4.0", wantResponse500, "connect: connection refused"},
		{"image_without_a_reference_that_names_its_digest", "registry.example.com/shop/untagged:1", wantNotModelled, ""},
	}
	for _, test := range failures {
		t.Run(test.name, func(t *testing.T) {
			_, err := s.ImageResolve(ctx, test.reference, engine.RegistryAuth{})
			expect(t, "ImageResolve", err, test.want)
			if message := messageOf(err); !strings.HasSuffix(message, test.message) {
				t.Errorf("ImageResolve(%s): got the message %q, want one that ends with %q", test.reference, message, test.message)
			}
		})
	}
	// The question pulls nothing.
	_, err := s.ImageInspect(ctx, webImage)
	expect(t, "ImageInspect after the questions", err, wantNoSuchImage)
}

// A pull of a reference that no registry of the model holds answers 404,
// and one from a registry that refuses the connection 500 (F-952). Neither
// stores an image. The image of an index is pulled as every other image.
func TestImagePull_Failures(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	s.Publish(Image{}, webTag, webImage)
	s.PublishIndex(Image{}, indexTag, otherImage)
	s.RefuseRegistry(refused)
	const elsewhere = refused + "/shop/web@" + webDigest
	tests := []struct {
		name      string
		reference string
		want      string
		message   string
	}{
		{"digest_that_the_registry_does_not_hold", absentImage, wantResponse404, absentImage + ": not found"},
		{"registry_that_holds_nothing", "other.example.com/shop/web@" + webDigest, wantResponse404, ": not found"},
		{"registry_that_refuses_the_connection", elsewhere, wantResponse500, "connect: connection refused"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := s.ImagePull(ctx, test.reference, engine.RegistryAuth{})
			expect(t, "ImagePull", err, test.want)
			if message := messageOf(err); !strings.HasSuffix(message, test.message) {
				t.Errorf("ImagePull(%s): got the message %q, want one that ends with %q", test.reference, message, test.message)
			}
			_, err = s.ImageInspect(ctx, test.reference)
			expect(t, "ImageInspect after the failed pull", err, wantNoSuchImage)
		})
	}
	expect(t, "ImagePull of the image of an index", s.ImagePull(ctx, otherImage, engine.RegistryAuth{}), wantOK)
	if inspected, err := s.ImageInspect(ctx, otherImage); err != nil || !slices.Equal(inspected.References, []string{otherImage}) {
		t.Errorf("ImageInspect of the image of an index: got %+v and %v, want the one reference", inspected, err)
	}
}

// Requests returns the requests to a registry that the server was asked
// to make, in their order and with their credentials. A request that the
// model does not answer, and one that did not reach the server, is not
// among them.
func TestRequests(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	s.Publish(Image{}, webTag, webImage)
	if got := s.Requests(); len(got) != 0 {
		t.Fatalf("Requests of a new server: got %d, want none", len(got))
	}
	auth := engine.RegistryAuth{Registry: "registry.example.com", Username: secret.New([]byte("deploy")), Password: secret.New([]byte("a password"))}
	if _, err := s.ImageResolve(ctx, webTag, auth); err != nil {
		t.Fatalf("ImageResolve: got %v, want no error", err)
	}
	expect(t, "ImagePull", s.ImagePull(ctx, webImage, auth), wantOK)
	expect(t, "ImagePull without credentials", s.ImagePull(ctx, absentImage, engine.RegistryAuth{}), wantResponse404)
	expect(t, "ImagePull by a tag", s.ImagePull(ctx, webTag, auth), wantNotModelled)
	ended, cancel := context.WithCancel(ctx)
	cancel()
	_, err := s.ImageResolve(ended, webTag, auth)
	expect(t, "ImageResolve with a context that has ended", err, wantNoAnswer)

	got := s.Requests()
	want := []struct {
		op, reference string
		credentials   bool
	}{
		{"ImageResolve", webTag, true},
		{"ImagePull", webImage, true},
		{"ImagePull", absentImage, false},
	}
	if len(got) != len(want) {
		t.Fatalf("Requests: got %d requests, want %d", len(got), len(want))
	}
	for i, request := range got {
		if request.Op != want[i].op || request.Reference != want[i].reference || request.Auth.IsZero() == want[i].credentials {
			t.Errorf("request %d: got %s of %s, with credentials %t, want %s of %s, with credentials %t",
				i+1, request.Op, request.Reference, !request.Auth.IsZero(), want[i].op, want[i].reference, want[i].credentials)
		}
		if !want[i].credentials {
			continue
		}
		if request.Auth.Registry != auth.Registry || string(request.Auth.Username.Reveal()) != "deploy" || string(request.Auth.Password.Reveal()) != "a password" {
			t.Errorf("request %d: got other credentials than those of the request for the registry %s, want them as they were given", i+1, request.Auth.Registry)
		}
	}
	// The answer is a copy.
	got[0].Reference = "changed"
	if again := s.Requests(); again[0].Reference != webTag {
		t.Errorf("Requests after a change of the answer: got the reference %q, want %q", again[0].Reference, webTag)
	}
}

// A network is a network of the driver bridge. A subnet that is asked for
// by its size comes from the address pools (F-171, F-955), a network
// without IPv6 has an IPv4 subnet alone, and the listing states the
// gateway mode that the request named for both address families (F-559).
func TestNetworkCreate_Options(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	tests := []struct {
		name string
		spec engine.NetworkSpec
		// ipv4 and ipv6 are the endings of the subnets. An empty ipv6 is a
		// network without IPv6.
		ipv4, ipv6 string
	}{
		{"sized", engine.NetworkSpec{IPv4Prefix: 24, IPv6Prefix: 64, GatewayMode: engine.GatewayNAT}, "/24", "/64"},
		{"sized_again", engine.NetworkSpec{IPv4Prefix: 24, IPv6Prefix: 64, GatewayMode: engine.GatewayNAT}, "/24", "/64"},
		{"plain", engine.NetworkSpec{}, "/16", ""},
		{"ipv4_alone", engine.NetworkSpec{IPv4Prefix: 24, GatewayMode: engine.GatewayNAT}, "/24", ""},
		{"ipv6_alone", engine.NetworkSpec{IPv6Prefix: 64}, "/16", "/64"},
	}
	seen := map[string]string{}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.spec.Name = "shop-production-" + test.name
			test.spec.Labels = map[string]string{"dev.starshift.network": test.name}
			id, err := s.NetworkCreate(ctx, test.spec)
			expect(t, "NetworkCreate", err, wantOK)
			listed, err := s.NetworkList(ctx, test.spec.Labels)
			if err != nil || len(listed) != 1 || listed[0].ID != id {
				t.Fatalf("NetworkList: got %+v and %v, want the one network", listed, err)
			}
			got := listed[0]
			want := 1
			if test.ipv6 != "" {
				want = 2
			}
			if got.Driver != "bridge" || got.IPv6 != (test.ipv6 != "") || len(got.Subnets) != want || !strings.HasSuffix(got.Subnets[0], test.ipv4) ||
				(want == 2 && !strings.HasSuffix(got.Subnets[1], test.ipv6)) || got.GatewayModeIPv4 != test.spec.GatewayMode || got.GatewayModeIPv6 != test.spec.GatewayMode {
				t.Errorf("listed network: got %+v, want the driver bridge, the subnets %q and %q and the gateway modes %q", got, test.ipv4, test.ipv6, test.spec.GatewayMode)
			}
			for _, subnet := range got.Subnets {
				if other, taken := seen[subnet]; taken {
					t.Errorf("subnet %s: got it for the networks %s and %s, want a subnet of its own for each network", subnet, other, test.name)
				}
				seen[subnet] = test.name
			}
		})
	}
}

// An inspected image states its platform, and its health check with its
// start period where its process scripts a health check (F-954).
func TestImageInspect_HealthCheckAndPlatform(t *testing.T) {
	ctx := context.Background()
	checked := Process{Health: engine.HealthHealthy}
	tests := []struct {
		name               string
		image              Image
		system, arch       string
		check, startPeriod bool
	}{
		{name: "no_health_check", image: Image{}, system: "linux", arch: "amd64"},
		{name: "health_check", image: Image{Process: checked}, system: "linux", arch: "amd64", check: true},
		{name: "health_check_with_a_start_period", image: Image{Process: checked, StartPeriod: true, Platform: "linux/arm64"}, system: "linux", arch: "arm64", check: true, startPeriod: true},
		{name: "start_period_without_a_health_check", image: Image{StartPeriod: true}, system: "linux", arch: "amd64"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			s.Publish(test.image, webImage)
			expect(t, "ImagePull", s.ImagePull(ctx, webImage, engine.RegistryAuth{}), wantOK)
			got, err := s.ImageInspect(ctx, webImage)
			if err != nil || got.OS != test.system || got.Architecture != test.arch || got.HealthCheck != test.check || got.StartPeriod != test.startPeriod {
				t.Errorf("ImageInspect: got %+v and %v, want the platform %s/%s, a health check %t and a start period %t", got, err, test.system, test.arch, test.check, test.startPeriod)
			}
		})
	}
}

// The engine knows no secret: a variable that receives one is kept with
// the value of the secret as its value, and an inspection returns it so
// (F-147, F-956).
func TestContainerCreate_SecretVariable(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	const value = "a value = with signs\nand a second line"
	id := create(ctx, t, s, engine.ContainerSpec{
		Name: "web-a",
		Environment: []engine.Variable{
			{Name: "PLAIN", Value: "shown"},
			{Name: "TOKEN", Secret: secret.New([]byte(value))},
		},
	}, Process{})
	got := inspect(ctx, t, s, id).Environment
	if len(got) != 2 || got[0].IsSecret() || got[1].IsSecret() || got[0] != (engine.Variable{Name: "PLAIN", Value: "shown"}) || got[1].Name != "TOKEN" || got[1].Value != value {
		t.Errorf("inspected container, environment: got %d variables that differ from the wanted ones, want the plain variable and the variable with the value of the secret", len(got))
	}
}
