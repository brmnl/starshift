package stream

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/secret"
)

const (
	// authHeader is the header that carries the credentials of a registry
	// (F-258).
	authHeader = "X-Registry-Auth"

	registryAddress = "registry.example.com"
	imageDigest     = "sha256:" + containerID
	taggedImage     = registryAddress + "/shop/web:1.4.0"
	pinnedImage     = registryAddress + "/shop/web@" + imageDigest
)

// credentials returns credentials of the registry of the tests.
func credentials() engine.RegistryAuth {
	return engine.RegistryAuth{
		Registry: registryAddress,
		Username: secret.New([]byte("deploy")),
		Password: secret.New([]byte("a password = with signs")),
	}
}

// sentCredentials decodes the header of a request that carries the
// credentials of a registry: JSON in the URL-safe base64 alphabet (F-258).
func sentCredentials(t *testing.T, request received) map[string]string {
	t.Helper()
	values := request.header.Values(authHeader)
	if len(values) != 1 {
		t.Fatalf("header %s: got %d values, want one", authHeader, len(values))
	}
	decoded, err := base64.URLEncoding.DecodeString(values[0])
	if err != nil {
		t.Fatalf("header %s: got a value that is no base64 text in the URL-safe alphabet: %v", authHeader, err)
	}
	var sent map[string]string
	if err := json.Unmarshal(decoded, &sent); err != nil {
		t.Fatalf("header %s: got a value that is no JSON object of texts: %v", authHeader, err)
	}
	return sent
}

// wantCredentials returns the members of the header for credentials().
func wantCredentials() map[string]string {
	return map[string]string{"username": "deploy", "password": "a password = with signs", "serveraddress": registryAddress}
}

// The registry is asked through the engine of the server, by a request
// that pulls nothing, with the credentials of the registry in its header
// and with no such header where there are none. The answer gives the
// digest of the top-level descriptor and, for an image index, its
// platforms without the entries that are no image (F-912, F-953).
//
// Spec: IMG-007, IMG-008, IMG-028, IMG-031, SCT-022
func TestImageResolve_Request(t *testing.T) {
	ctx := context.Background()
	const resolve = "GET /distribution/" + taggedImage + "/json"
	const index = `{"Descriptor":{"mediaType":"application/vnd.oci.image.index.v1+json","digest":"` + imageDigest + `","size":8980},"Platforms":[` +
		`{"architecture":"arm64","os":"linux","variant":"v8"},{"architecture":"unknown","os":"unknown"},` +
		`{"architecture":"arm","os":"linux","variant":"v6"},{"architecture":"unknown","os":"unknown"},` +
		`{"architecture":"arm","os":"linux","variant":"v7"},{"architecture":"amd64","os":"linux"},{"architecture":"","os":""}]}`
	const manifest = `{"Descriptor":{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + imageDigest + `","size":405},"Platforms":null}`
	tests := []struct {
		name string
		body string
		auth engine.RegistryAuth
		want engine.Descriptor
		// sent is the content of the header, or nil for a request without
		// the header.
		sent map[string]string
	}{
		{
			name: "index_with_credentials", body: index, auth: credentials(),
			want: engine.Descriptor{Digest: imageDigest, Platforms: []string{"linux/amd64", "linux/arm", "linux/arm64"}},
			sent: wantCredentials(),
		},
		{name: "single_manifest_without_credentials", body: manifest, want: engine.Descriptor{Digest: imageDigest}},
		{
			name: "credentials_of_a_registry_alone", body: manifest, auth: engine.RegistryAuth{Registry: registryAddress},
			want: engine.Descriptor{Digest: imageDigest}, sent: map[string]string{"serveraddress": registryAddress},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newStandin(t, map[string]reply{resolve: {status: 200, body: test.body}})
			got, err := s.engine().ImageResolve(ctx, taggedImage, test.auth)
			if err != nil || !reflect.DeepEqual(got, test.want) {
				t.Errorf("ImageResolve: got %+v and %v, want %+v", got, err, test.want)
			}
			if sent := s.sent(); len(sent) != 1 || sent[0] != resolve {
				t.Fatalf("requests: got %q, want the one request %q", sent, resolve)
			}
			request := s.last(resolve)
			if test.sent == nil {
				if values := request.header.Values(authHeader); len(values) != 0 {
					t.Errorf("header %s without credentials: got %d values, want no such header", authHeader, len(values))
				}
				return
			}
			if sent := sentCredentials(t, request); !reflect.DeepEqual(sent, test.sent) {
				t.Errorf("header %s: got the members %v, want %v", authHeader, keys(sent), keys(test.sent))
			}
		})
	}
	t.Run("no_reference", func(t *testing.T) {
		s := newStandin(t, nil)
		_, err := s.engine().ImageResolve(ctx, "", engine.RegistryAuth{})
		if !sameError(err, &engine.NoSuchImageError{}) {
			t.Errorf("ImageResolve without a reference: got %v, want a NoSuchImageError", err)
		}
		if opened, _, _ := s.streams(); opened != 0 {
			t.Errorf("streams: got %d opened, want none", opened)
		}
	})
}

// keys returns the names of the members of a decoded header, so that a
// failure states no value of it.
func keys(members map[string]string) []string {
	names := make([]string, 0, len(members))
	for name := range members {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// A pull names the image by its repository and its digest and carries the
// credentials of the registry in its header, which the server does not
// keep (F-258).
//
// Spec: IMG-008, IMG-031, SCT-022
func TestImagePull_Request(t *testing.T) {
	ctx := context.Background()
	const pull = "POST /images/create"
	progress := reply{status: 200, body: `{"status":"Pulling from shop/web"}` + "\n" + `{"status":"Digest: ` + imageDigest + `"}` + "\n"}
	t.Run("with_credentials", func(t *testing.T) {
		s := newStandin(t, map[string]reply{pull: progress})
		if err := s.engine().ImagePull(ctx, pinnedImage, credentials()); err != nil {
			t.Fatalf("ImagePull: got %v, want no error", err)
		}
		request := s.last(pull)
		if sent := sentCredentials(t, request); !reflect.DeepEqual(sent, wantCredentials()) {
			t.Errorf("header %s: got the members %v, want %v", authHeader, keys(sent), keys(wantCredentials()))
		}
		if image, tag := request.query.Get("fromImage"), request.query.Get("tag"); image != registryAddress+"/shop/web" || tag != imageDigest {
			t.Errorf("parameters of the pull: got the image %q and the tag %q, want %q and the digest %q", image, tag, registryAddress+"/shop/web", imageDigest)
		}
	})
	t.Run("without_credentials", func(t *testing.T) {
		s := newStandin(t, map[string]reply{pull: progress})
		if err := s.engine().ImagePull(ctx, pinnedImage, engine.RegistryAuth{}); err != nil {
			t.Fatalf("ImagePull: got %v, want no error", err)
		}
		if values := s.last(pull).header.Values(authHeader); len(values) != 0 && (len(values) != 1 || values[0] != "") {
			t.Errorf("header %s without credentials: got %d values, want no credentials", authHeader, len(values))
		}
	})
}

// A tag request names the image by its reference in the path and the
// repository and the tag of the target as parameters. An image that the
// server does not hold is answered with 404 (F-1115). A target that is no
// repository with a tag, or that names a digest, is refused before a
// stream is opened.
//
// Spec: IMG-035
func TestImageTag_Request(t *testing.T) {
	ctx := context.Background()
	const (
		stable = "starshift.invalid/shop-production/shop:1.4.0"
		tag    = "POST /images/" + pinnedImage + "/tag"
	)
	t.Run("tag", func(t *testing.T) {
		s := newStandin(t, map[string]reply{tag: {status: 201}})
		if err := s.engine().ImageTag(ctx, pinnedImage, stable); err != nil {
			t.Fatalf("ImageTag: got %v, want no error", err)
		}
		request := s.last(tag)
		if repo, version := request.query.Get("repo"), request.query.Get("tag"); repo != "starshift.invalid/shop-production/shop" || version != "1.4.0" {
			t.Errorf("parameters of the tag: got the repository %q and the tag %q, want %q and %q", repo, version, "starshift.invalid/shop-production/shop", "1.4.0")
		}
	})
	t.Run("image_that_the_server_does_not_hold", func(t *testing.T) {
		s := newStandin(t, map[string]reply{tag: {status: 404, body: message("No such image: " + pinnedImage)}})
		err := s.engine().ImageTag(ctx, pinnedImage, stable)
		if !sameError(err, &engine.NoSuchImageError{Reference: pinnedImage}) {
			t.Errorf("ImageTag: got %v, want a NoSuchImageError for %s", err, pinnedImage)
		}
	})
	for name, target := range map[string]string{
		"target_with_a_digest":        "starshift.invalid/shop-production/shop@" + imageDigest,
		"target_with_capitals":        "starshift.invalid/Shop/shop:1.4.0",
		"target_that_is_no_reference": "no reference",
	} {
		t.Run(name, func(t *testing.T) {
			s := newStandin(t, nil)
			err := s.engine().ImageTag(ctx, pinnedImage, target)
			var response *engine.ResponseError
			if !errors.As(err, &response) || response.Status != 0 {
				t.Errorf("ImageTag to %q: got %v, want a ResponseError without a status", target, err)
			}
			if sent := s.sent(); len(sent) != 0 {
				t.Errorf("requests: got %q, want none", sent)
			}
		})
	}
	t.Run("no_image", func(t *testing.T) {
		s := newStandin(t, nil)
		err := s.engine().ImageTag(ctx, "", stable)
		if !sameError(err, &engine.NoSuchImageError{}) {
			t.Errorf("ImageTag without an image: got %v, want a NoSuchImageError", err)
		}
		if opened, _, _ := s.streams(); opened != 0 {
			t.Errorf("streams: got %d opened, want none", opened)
		}
	})
}

// A network is a local network of the driver bridge. A subnet is asked
// for by its size alone, as the unspecified address with the length of
// the prefix, and the gateway mode as the two options of the driver
// (F-171, F-559, F-955).
//
// Spec: NET-001
func TestNetworkCreate_Request(t *testing.T) {
	ctx := context.Background()
	const create = "POST /networks/create"
	type body struct {
		Name       string
		Driver     string
		Internal   bool
		EnableIPv6 *bool
		IPAM       *struct {
			Driver string
			Config []struct {
				Subnet  string
				IPRange string
				Gateway string
			}
		}
		Options map[string]string
		Labels  map[string]string
	}
	labels := map[string]string{"dev.starshift.project": "shop"}
	tests := []struct {
		name    string
		spec    engine.NetworkSpec
		ipv6    bool
		subnets []string
		options map[string]string
	}{
		{
			name: "sized_with_a_gateway_mode", ipv6: true, subnets: []string{"0.0.0.0/24", "::/64"},
			spec:    engine.NetworkSpec{Name: "shop-production-default", Labels: labels, IPv4Prefix: 24, IPv6Prefix: 64, GatewayMode: engine.GatewayNAT},
			options: map[string]string{"com.docker.network.bridge.gateway_mode_ipv4": "nat", "com.docker.network.bridge.gateway_mode_ipv6": "nat"},
		},
		{name: "internal", spec: engine.NetworkSpec{Name: "shop-production-ingress", Labels: labels, Internal: true, IPv4Prefix: 24}, subnets: []string{"0.0.0.0/24"}},
		{name: "without_options", spec: engine.NetworkSpec{Name: "shop-production-plain", Labels: labels}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newStandin(t, map[string]reply{create: {status: 201, body: `{"Id":"` + otherID + `","Warning":""}`}})
			id, err := s.engine().NetworkCreate(ctx, test.spec)
			if err != nil || id != otherID {
				t.Fatalf("NetworkCreate: got %q and %v, want the identifier of the answer", id, err)
			}
			var sent body
			if err := json.Unmarshal([]byte(s.last(create).body), &sent); err != nil {
				t.Fatalf("body of the request: got %v, want a JSON object", err)
			}
			if sent.Name != test.spec.Name || sent.Driver != "bridge" || sent.Internal != test.spec.Internal || !reflect.DeepEqual(sent.Labels, labels) {
				t.Errorf("body of the request: got %+v, want the name, the driver bridge, internal %t and the labels", sent, test.spec.Internal)
			}
			if got := sent.EnableIPv6 != nil && *sent.EnableIPv6; got != test.ipv6 {
				t.Errorf("body of the request, IPv6: got %t, want %t", got, test.ipv6)
			}
			var subnets []string
			if sent.IPAM != nil {
				for _, pool := range sent.IPAM.Config {
					subnets = append(subnets, pool.Subnet)
					// No address range and no gateway are named.
					if pool.IPRange != "" || pool.Gateway != "" {
						t.Errorf("body of the request, address pool: got the range %q and the gateway %q, want neither", pool.IPRange, pool.Gateway)
					}
				}
				// No address management driver is named.
				if sent.IPAM.Driver != "" && sent.IPAM.Driver != "default" {
					t.Errorf("body of the request, address management driver: got %q, want none", sent.IPAM.Driver)
				}
			}
			if !slices.Equal(subnets, test.subnets) {
				t.Errorf("body of the request, subnets: got %q, want %q", subnets, test.subnets)
			}
			if !maps.Equal(sent.Options, test.options) {
				t.Errorf("body of the request, options: got %v, want %v", sent.Options, test.options)
			}
		})
	}
}

// A listed network states its driver, whether it has IPv6, its subnets and
// the gateway modes of its options (F-559, F-955).
//
// Spec: NET-001
func TestNetworkList_Answer(t *testing.T) {
	const list = "GET /networks"
	const body = `[{"Name":"sized","Id":"` + otherID + `","Scope":"local","Driver":"bridge","EnableIPv4":true,"EnableIPv6":true,` +
		`"IPAM":{"Driver":"default","Options":null,"Config":[{"Subnet":"172.19.0.0/24","Gateway":"172.19.0.1"},{"Subnet":"fdae:e379:32aa::/64","Gateway":"fdae:e379:32aa::1"}]},` +
		`"Internal":true,"Options":{"com.docker.network.bridge.gateway_mode_ipv4":"nat","com.docker.network.bridge.gateway_mode_ipv6":"nat"},"Labels":{"dev.starshift.project":"shop"}},` +
		`{"Name":"plain","Id":"` + containerID + `","Scope":"local","Driver":"bridge","EnableIPv4":true,"EnableIPv6":false,` +
		`"IPAM":{"Driver":"default","Options":null,"Config":[{"Subnet":"172.18.0.0/16","Gateway":"172.18.0.1"}]},"Internal":false,"Options":{},"Labels":{}},` +
		`{"Name":"none","Id":"7d84","Scope":"local","Driver":"null","EnableIPv4":true,"EnableIPv6":false,"IPAM":{"Driver":"default","Options":null,"Config":null},"Internal":false,"Options":{},"Labels":{}}]`
	s := newStandin(t, map[string]reply{list: {status: 200, body: body}})
	got, err := s.engine().NetworkList(context.Background(), nil)
	want := []engine.Network{
		{
			ID: otherID, Name: "sized", Labels: map[string]string{"dev.starshift.project": "shop"}, Internal: true, Driver: "bridge", Scope: "local", IPv6: true,
			Subnets: []string{"172.19.0.0/24", "fdae:e379:32aa::/64"}, GatewayModeIPv4: "nat", GatewayModeIPv6: "nat",
		},
		{ID: containerID, Name: "plain", Labels: map[string]string{}, Driver: "bridge", Scope: "local", Subnets: []string{"172.18.0.0/16"}},
		{ID: "7d84", Name: "none", Labels: map[string]string{}, Driver: "null", Scope: "local"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("NetworkList: got %+v and %v, want %+v", got, err, want)
	}
}

// What the checks of a server read from the engine: its host name, its
// kernel release, the version of its control groups, its security
// options, the state of its swarm and the registries that it lists as
// insecure, by their addresses and as address ranges (F-950, F-951).
//
// Spec: HST-032, HST-033, IMG-004
func TestInfo_Answer(t *testing.T) {
	const info = "GET /info"
	tests := []struct {
		name string
		body string
		want engine.Info
	}{
		{
			name: "default_settings",
			body: `{"ID":"7512431c-77ec-4274-a949-b8f2ed66ec77","ServerVersion":"29.10.2","Name":"web1","KernelVersion":"6.12.57-amd64","CgroupVersion":"2",` +
				`"DriverStatus":[["driver-type","io.containerd.snapshotter.v1"]],"SecurityOptions":["name=seccomp,profile=builtin","name=cgroupns"],` +
				`"Swarm":{"NodeID":"","LocalNodeState":"inactive"},` +
				`"RegistryConfig":{"InsecureRegistryCIDRs":["127.0.0.0/8","::1/128"],"IndexConfigs":{"docker.io":{"Name":"docker.io","Mirrors":[],"Secure":true,"Official":true}},"Mirrors":[]}}`,
			want: engine.Info{
				ID: "7512431c-77ec-4274-a949-b8f2ed66ec77", Version: "29.10.2", ContainerdImageStore: true, Name: "web1", Kernel: "6.12.57-amd64", CgroupVersion: "2",
				SecurityOptions: []string{engine.SecuritySeccompBuiltin, "name=cgroupns"}, Swarm: engine.SwarmInactive,
				InsecureRegistries: []string{"127.0.0.0/8", "::1/128"},
			},
		},
		{
			name: "remapping_swarm_and_insecure_registries",
			body: `{"ID":"79614034-fe43-4574-b05a-0f31ecab2640","ServerVersion":"29.8.2","Name":"web2","KernelVersion":"6.8.0","CgroupVersion":"1",` +
				`"DriverStatus":[["Backing Filesystem","extfs"]],"SecurityOptions":["name=seccomp,profile=builtin","name=userns","name=cgroupns"],` +
				`"Swarm":{"NodeID":"x","LocalNodeState":"active"},` +
				`"RegistryConfig":{"InsecureRegistryCIDRs":["10.1.0.0/16","127.0.0.0/8","::1/128"],"IndexConfigs":{"docker.io":{"Name":"docker.io","Mirrors":[],"Secure":true,"Official":true},` +
				`"registry.example.com:5000":{"Name":"registry.example.com:5000","Mirrors":[],"Secure":false,"Official":false}},"Mirrors":[]}}`,
			want: engine.Info{
				ID: "79614034-fe43-4574-b05a-0f31ecab2640", Version: "29.8.2", Name: "web2", Kernel: "6.8.0", CgroupVersion: "1",
				SecurityOptions: []string{engine.SecuritySeccompBuiltin, "name=userns", "name=cgroupns"}, Swarm: "active",
				InsecureRegistries: []string{"10.1.0.0/16", "127.0.0.0/8", "::1/128", "registry.example.com:5000"},
			},
		},
		{
			name: "no_ranges",
			body: `{"ID":"x","ServerVersion":"29.10.2","RegistryConfig":{"InsecureRegistryCIDRs":null,"IndexConfigs":{"docker.io":{"Name":"docker.io","Mirrors":[],"Secure":true,"Official":true}},"Mirrors":[]}}`,
			want: engine.Info{ID: "x", Version: "29.10.2"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newStandin(t, map[string]reply{info: {status: 200, body: test.body}})
			got, err := s.engine().Info(context.Background())
			if err != nil || !reflect.DeepEqual(got, test.want) {
				t.Errorf("Info: got %+v and %v, want %+v", got, err, test.want)
			}
		})
	}
}

// Info asks for the version as well: the answer names the product and its
// components, of which a Docker Engine lists "Engine" (F-960), and the
// system information states the platform, the resources and the settings
// of the daemon (F-961). An engine that answers the request for the
// version with an error states no product, which the check of the engine
// reports; an engine that does not answer it is an error of Info.
//
// Spec: HST-033, HST-044
func TestInfo_ProductAndSettings(t *testing.T) {
	const (
		info    = "GET /info"
		version = "GET /version"
		body    = `{"ID":"x","ServerVersion":"29.10.2","OperatingSystem":"Debian GNU/Linux 13 (trixie)","OSType":"linux","Architecture":"x86_64","NCPU":4,"MemTotal":8589934592,` +
			`"DockerRootDir":"/var/lib/docker","CgroupDriver":"systemd","Driver":"overlayfs","LoggingDriver":"json-file","LiveRestoreEnabled":true,` +
			`"FirewallBackend":{"Driver":"nftables"},"Warnings":["WARNING: No swap limit support"]}`
	)
	settings := engine.Info{
		ID: "x", Version: "29.10.2", OperatingSystem: "Debian GNU/Linux 13 (trixie)", OSType: "linux", Architecture: "x86_64", CPUs: 4, Memory: 8 << 30,
		DataRoot: "/var/lib/docker", CgroupDriver: "systemd", StorageDriver: "overlayfs", LoggingDriver: "json-file", LiveRestore: true,
		FirewallBackend: "nftables", Warnings: []string{"WARNING: No swap limit support"},
	}
	named := settings
	named.Platform, named.Components = "Docker Engine - Community", []string{engine.ComponentEngine, "containerd", "runc", "docker-init"}
	other := settings
	other.Platform, other.Components = "linux/amd64/fedora-43", []string{"Podman Engine", "Conmon", "OCI Runtime (crun)"}
	tests := []struct {
		name    string
		version reply
		want    engine.Info
	}{
		{
			name: "docker_engine",
			version: reply{status: 200, body: `{"Platform":{"Name":"Docker Engine - Community"},"Version":"29.10.2","Components":[{"Name":"Engine","Version":"29.10.2"},` +
				`{"Name":"containerd","Version":"v2.4.3"},{"Name":"runc","Version":"1.5.3"},{"Name":"docker-init","Version":"0.19.0"}]}`},
			want: named,
		},
		{
			name:    "another_engine",
			version: reply{status: 200, body: `{"Platform":{"Name":"linux/amd64/fedora-43"},"Components":[{"Name":"Podman Engine"},{"Name":"Conmon"},{"Name":"OCI Runtime (crun)"}]}`},
			want:    other,
		},
		{name: "version_refused", version: reply{status: 500, body: `{"message":"no version"}`}, want: settings},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newStandin(t, map[string]reply{info: {status: 200, body: body}, version: test.version})
			got, err := s.engine().Info(context.Background())
			if err != nil || !reflect.DeepEqual(got, test.want) {
				t.Errorf("Info: got %+v and %v, want %+v", got, err, test.want)
			}
		})
	}
	t.Run("version_not_answered", func(t *testing.T) {
		s := newStandin(t, map[string]reply{info: {status: 200, body: body}, version: {raw: "HTTP/1.1 200 OK\r\nContent-Length: 50\r\n\r\n{"}})
		_, err := s.engine().Info(context.Background())
		var unanswered *engine.NoAnswerError
		if !errors.As(err, &unanswered) {
			t.Errorf("Info: got %v, want an error that states that the engine did not answer", err)
		}
	})
}

// An inspected image states its platform, whether it declares a health
// check and whether that check has a start period. A health check whose
// test is NONE is switched off (F-954). The reference of an image that
// was pulled by digest stands among its tags and among its digests, and is
// returned once (F-959).
//
// Spec: IMG-042, SVC-015, SVC-018
func TestImageInspect_Answer(t *testing.T) {
	const inspect = "GET /images/" + pinnedImage + "/json"
	image := func(config string) string {
		return `{"Id":"` + imageDigest + `","RepoTags":["` + pinnedImage + `"],"RepoDigests":["` + pinnedImage + `"],"Config":` + config + `,"Architecture":"arm64","Os":"linux"}`
	}
	tests := []struct {
		name               string
		config             string
		check, startPeriod bool
		volumes            []string
	}{
		{name: "no_health_check", config: `{}`},
		{name: "health_check", config: `{"Healthcheck":{"Test":["CMD-SHELL","/usr/bin/true"]}}`, check: true},
		{name: "health_check_with_a_start_period", config: `{"Healthcheck":{"Test":["CMD","/usr/bin/true"],"Interval":7000000000,"StartPeriod":5000000000},"Volumes":{"/data":{}}}`, check: true, startPeriod: true, volumes: []string{"/data"}},
		{name: "health_check_switched_off", config: `{"Healthcheck":{"Test":["NONE"]}}`},
		{name: "start_period_without_a_test", config: `{"Healthcheck":{"StartPeriod":5000000000}}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newStandin(t, map[string]reply{inspect: {status: 200, body: image(test.config)}})
			got, err := s.engine().ImageInspect(context.Background(), pinnedImage)
			want := engine.Image{
				ID: imageDigest, References: []string{pinnedImage}, Volumes: test.volumes, OS: "linux", Architecture: "arm64",
				HealthCheck: test.check, StartPeriod: test.startPeriod,
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("ImageInspect: got %+v and %v, want %+v", got, err, want)
			}
		})
	}
}

// The value of a variable that receives a secret reaches the engine as
// the plain value of the variable, in the body of the request that
// creates the container and nowhere else (F-956).
//
// Spec: SCT-016
func TestContainerCreate_SecretVariable(t *testing.T) {
	const create = "POST /containers/create"
	const value = "a value = with signs\nand a second line"
	s := newStandin(t, map[string]reply{create: {status: 201, body: `{"Id":"` + containerID + `","Warnings":[]}`}})
	id, err := s.engine().ContainerCreate(context.Background(), engine.ContainerSpec{
		Name: "web", Image: pinnedImage,
		Environment: []engine.Variable{
			{Name: "PLAIN", Value: "shown"},
			{Name: "TOKEN", Secret: secret.New([]byte(value))},
			{Name: "EMPTY", Secret: secret.New(nil)},
		},
	})
	if err != nil || id != containerID {
		t.Fatalf("ContainerCreate: got %q and %v, want the identifier of the answer", id, err)
	}
	request := s.last(create)
	var sent struct {
		Env []string
	}
	if err := json.Unmarshal([]byte(request.body), &sent); err != nil {
		t.Fatalf("body of the request: got %v, want a JSON object", err)
	}
	if want := []string{"PLAIN=shown", "TOKEN=" + value, "EMPTY="}; !slices.Equal(sent.Env, want) {
		t.Errorf("variables in the body of the request: got %d entries that differ from the wanted ones, want the plain variable, the value of the secret and the empty variable", len(sent.Env))
	}
	if name := request.query.Get("name"); name != "web" {
		t.Errorf("name of the container: got %q, want %q", name, "web")
	}
	for name, values := range request.header {
		for _, header := range values {
			if header == value {
				t.Errorf("header %s: got the value of the secret, want it in the body alone", name)
			}
		}
	}
}
