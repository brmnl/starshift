package model

import (
	"context"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
)

// The identifier of the daemon stays the same (F-112); the version and
// the image store are those of the options (F-580).
func TestInfo(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		options Options
		want    engine.Info
	}{
		{"default", Options{}, engine.Info{Version: "29.8.2", ContainerdImageStore: true}},
		{"other_version", Options{Version: "29.10.2"}, engine.Info{Version: "29.10.2", ContainerdImageStore: true}},
		{"classic_image_store", Options{ClassicImageStore: true}, engine.Info{Version: "29.8.2"}},
		{"changed_by_the_test", Options{Engine: func(info *engine.Info) { info.Swarm = "active" }}, engine.Info{Version: "29.8.2", ContainerdImageStore: true, Swarm: "active"}},
	}
	// What a server that passes its checks reports (HST-033): the security
	// options of a daemon with its default settings (F-950), which lists
	// the loopback ranges as insecure registries and nothing else (F-951).
	for i := range tests {
		tests[i].want.CgroupVersion = "2"
		tests[i].want.SecurityOptions = []string{engine.SecuritySeccompBuiltin, "name=cgroupns"}
		tests[i].want.InsecureRegistries = []string{"127.0.0.0/8", "::1/128"}
		// The product and the settings of a Docker Engine (F-960, F-961).
		tests[i].want.Platform = "Docker Engine - Community"
		tests[i].want.Components = []string{engine.ComponentEngine, "containerd", "runc", "docker-init"}
		tests[i].want.OperatingSystem, tests[i].want.OSType, tests[i].want.Architecture = "Debian GNU/Linux 13 (trixie)", "linux", "x86_64"
		tests[i].want.CPUs, tests[i].want.Memory, tests[i].want.DataRoot = 2, 4<<30, "/var/lib/docker"
		tests[i].want.CgroupDriver, tests[i].want.StorageDriver, tests[i].want.LoggingDriver = "systemd", "overlayfs", "json-file"
		tests[i].want.FirewallBackend = "iptables"
		if tests[i].want.Swarm == "" {
			tests[i].want.Swarm = engine.SwarmInactive
		}
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := New(t, NewClock(), test.options)
			first, err := s.Info(ctx)
			if err != nil {
				t.Fatalf("Info: got %v, want no error", err)
			}
			second, err := s.Info(ctx)
			if err != nil {
				t.Fatalf("Info: got %v, want no error", err)
			}
			if first.ID == "" || first.ID != second.ID {
				t.Errorf("identifier: got %q and %q, want one identifier that stays", first.ID, second.ID)
			}
			// The host name and the kernel release are those of the machine
			// of the test, on which the fixed scripts of the model run. The
			// release is read from /proc, which only Linux has, and the
			// scripts that compare it run on Linux only.
			if first.Name == "" || (first.Kernel == "" && runtime.GOOS == "linux") {
				t.Errorf("Info: got the host name %q and the kernel release %q, want both", first.Name, first.Kernel)
			}
			first.ID, first.Name, first.Kernel = "", "", ""
			if !reflect.DeepEqual(first, test.want) {
				t.Errorf("Info: got %+v, want %+v", first, test.want)
			}
			if other, err := newServer(t).Info(ctx); err != nil || other.ID == second.ID {
				t.Errorf("identifier of another server: got %q and %v, want another identifier", other.ID, err)
			}
		})
	}
}

// A network name in use answers 409 (F-677). Networks are found by their
// labels.
func TestNetworkCreateAndList(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	labels := map[string]string{"dev.starshift.project": "shop", "dev.starshift.environment": "production"}
	ingress, err := s.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop-production-ingress", Labels: labels, Internal: true})
	expect(t, "NetworkCreate", err, wantOK)
	edge, err := s.NetworkCreate(ctx, engine.NetworkSpec{Name: "starshift-edge", Labels: map[string]string{"dev.starshift.component": "ingress"}})
	expect(t, "NetworkCreate", err, wantOK)
	_, err = s.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop-production-ingress"})
	expect(t, "NetworkCreate under a name in use", err, wantNameInUse)
	_, err = s.NetworkCreate(ctx, engine.NetworkSpec{})
	expect(t, "NetworkCreate without a name", err, wantResponse400)

	tests := []struct {
		name   string
		labels map[string]string
		want   []engine.Network
	}{
		{"every_network", nil, []engine.Network{
			{ID: ingress, Name: "shop-production-ingress", Internal: true},
			{ID: edge, Name: "starshift-edge"},
		}},
		{"by_label", map[string]string{"dev.starshift.project": "shop"}, []engine.Network{{ID: ingress, Name: "shop-production-ingress", Internal: true}}},
		{"no_match", map[string]string{"dev.starshift.project": "blog"}, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			listed, err := s.NetworkList(ctx, test.labels)
			if err != nil {
				t.Fatalf("NetworkList: got %v, want no error", err)
			}
			var got []engine.Network
			for _, n := range listed {
				n.Labels = nil
				got = append(got, n)
			}
			if !slices.EqualFunc(got, test.want, func(a, b engine.Network) bool {
				return a.ID == b.ID && a.Name == b.Name && a.Internal == b.Internal
			}) {
				t.Errorf("NetworkList(%v): got %v, want %v", test.labels, got, test.want)
			}
		})
	}
}

// The answers of the attachment requests: a connect for a container that
// runs and is attached answers 403, for a stopped one 200 without a
// change (F-679); a disconnect for a container that is not attached
// answers 500, for an unknown network or container 404 (F-680); the
// removal of a network with an active endpoint answers 403, of an unknown
// network 404 (F-678).
func TestNetworkAttachment(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	network, err := s.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop-production-ingress", Internal: true})
	if err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	other, err := s.NetworkCreate(ctx, engine.NetworkSpec{Name: "blog-default-ingress", Internal: true})
	if err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	running := run(ctx, t, s, engine.ContainerSpec{Name: "starshift-ingress"}, Process{})
	stopped := create(ctx, t, s, engine.ContainerSpec{Name: "helper"}, Process{})
	attached := func(container string) []string {
		var names []string
		for _, attachment := range inspect(ctx, t, s, container).Networks {
			names = append(names, attachment.Network)
		}
		return names
	}

	expect(t, "NetworkDisconnect of a container that is not attached", s.NetworkDisconnect(ctx, network, running), wantResponse500)
	expect(t, "NetworkConnect", s.NetworkConnect(ctx, network, running), wantOK)
	expect(t, "NetworkConnect to a second network", s.NetworkConnect(ctx, other, running), wantOK)
	if got, want := attached(running), []string{"blog-default-ingress", "shop-production-ingress"}; !slices.Equal(got, want) {
		t.Errorf("networks of the container: got %v, want %v", got, want)
	}
	expect(t, "NetworkConnect a second time, running", s.NetworkConnect(ctx, network, running), wantResponse403)
	expect(t, "NetworkConnect, stopped", s.NetworkConnect(ctx, network, stopped), wantOK)
	expect(t, "NetworkConnect a second time, stopped", s.NetworkConnect(ctx, network, stopped), wantOK)

	expect(t, "NetworkRemove with an active endpoint", s.NetworkRemove(ctx, network), wantResponse403)
	expect(t, "NetworkDisconnect of an unknown network", s.NetworkDisconnect(ctx, "4f1c", running), wantNotFound)
	expect(t, "NetworkDisconnect of an unknown container", s.NetworkDisconnect(ctx, network, "4f1c"), wantNotFound)
	expect(t, "NetworkDisconnect", s.NetworkDisconnect(ctx, network, running), wantOK)
	if got, want := attached(running), []string{"blog-default-ingress"}; !slices.Equal(got, want) {
		t.Errorf("networks of the container after the disconnect: got %v, want %v", got, want)
	}
	// A network to which only a container that was never started is
	// attached is removed. The container keeps its entry, and its start
	// fails (F-789, F-780).
	expect(t, "NetworkRemove while a container that was never started is attached", s.NetworkRemove(ctx, network), wantOK)
	if got, want := attached(stopped), []string{"shop-production-ingress"}; !slices.Equal(got, want) {
		t.Errorf("networks of the container after the removal of its network: got %v, want %v", got, want)
	}
	expect(t, "ContainerStart with a network that was removed", s.ContainerStart(ctx, stopped), wantResponse404)
	if got := stateOf(ctx, t, s, stopped); got != engine.StateCreated {
		t.Errorf("state after the failed start: got %q, want %q", got, engine.StateCreated)
	}
	expect(t, "NetworkRemove a second time", s.NetworkRemove(ctx, network), wantNotFound)
	_, err = s.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop-production-ingress"})
	expect(t, "NetworkCreate under the freed name", err, wantOK)
}

// A creation under the name of an existing volume returns that volume
// with its own labels (F-667). A volume without a name is anonymous
// (F-669). The deletion of a volume that a container references is
// refused, also when the container has stopped (F-539).
func TestVolume(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	labels := map[string]string{"dev.starshift.project": "shop"}
	first, err := s.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-data", Labels: labels})
	expect(t, "VolumeCreate", err, wantOK)
	second, err := s.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-data", Labels: map[string]string{"dev.starshift.project": "blog"}})
	expect(t, "VolumeCreate under an existing name", err, wantOK)
	if first.Name != second.Name || second.Labels["dev.starshift.project"] != "shop" {
		t.Errorf("volume of the second creation: got %+v, want the first volume with its own labels", second)
	}
	anonymous, err := s.VolumeCreate(ctx, engine.VolumeSpec{})
	expect(t, "VolumeCreate without a name", err, wantOK)
	if _, ok := anonymous.Labels[anonymousLabel]; !ok || len(anonymous.Name) != 64 {
		t.Errorf("anonymous volume: got %+v, want a generated name and the label %s", anonymous, anonymousLabel)
	}
	inspected, err := s.VolumeInspect(ctx, "shop-production-data")
	if err != nil || inspected.Labels["dev.starshift.project"] != "shop" {
		t.Errorf("VolumeInspect: got %+v and %v, want the volume with its labels", inspected, err)
	}
	listed, err := s.VolumeList(ctx, labels)
	if err != nil || len(listed) != 1 || listed[0].Name != "shop-production-data" {
		t.Errorf("VolumeList(%v): got %v and %v, want the one volume with the label", labels, listed, err)
	}

	mount := []engine.Mount{{Type: engine.MountVolume, Source: "shop-production-data", Target: "/var/lib/data", ReadOnly: true}}
	id := run(ctx, t, s, engine.ContainerSpec{Name: "db-a", Mounts: mount}, Process{})
	expect(t, "VolumeRemove while a container that runs uses it", s.VolumeRemove(ctx, "shop-production-data"), wantInUse)
	expect(t, "ContainerKill", s.ContainerKill(ctx, id, "SIGKILL"), wantOK)
	expect(t, "VolumeRemove while a stopped container uses it", s.VolumeRemove(ctx, "shop-production-data"), wantInUse)
	expect(t, "ContainerRemove", s.ContainerRemove(ctx, id, engine.RemoveOptions{Volumes: true}), wantOK)
	if _, err := s.VolumeInspect(ctx, "shop-production-data"); err != nil {
		t.Errorf("VolumeInspect after the removal of the container: got %v, want the named volume", err)
	}
	expect(t, "VolumeRemove", s.VolumeRemove(ctx, "shop-production-data"), wantOK)
	listed, err = s.VolumeList(ctx, labels)
	if err != nil || len(listed) != 0 {
		t.Errorf("VolumeList after the deletion: got %v and %v, want no volume", listed, err)
	}
}

// A creation uses the local image only (F-547); a pull by digest stores
// the image under the reference that was pulled (F-549).
func TestImagePull(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	s.Publish(Image{Volumes: []string{"/var/lib/data"}}, webImage)
	_, err := s.ContainerCreate(ctx, engine.ContainerSpec{Name: "web-a", Image: webImage})
	expect(t, "ContainerCreate before the pull", err, wantNoSuchImage)
	expect(t, "ImagePull", s.ImagePull(ctx, webImage, engine.RegistryAuth{}), wantOK)
	expect(t, "ImagePull a second time", s.ImagePull(ctx, webImage, engine.RegistryAuth{}), wantOK)
	inspected, err := s.ImageInspect(ctx, webImage)
	if err != nil || !slices.Equal(inspected.References, []string{webImage}) || !slices.Equal(inspected.Volumes, []string{"/var/lib/data"}) {
		t.Errorf("ImageInspect: got %+v and %v, want the reference and the volume path", inspected, err)
	}
	_, err = s.ContainerCreate(ctx, engine.ContainerSpec{Name: "web-a", Image: webImage})
	expect(t, "ContainerCreate after the pull", err, wantOK)
}

// A tag is one further reference of an image: the image keeps its other
// references, a second tag request changes nothing, and a tag that names
// another image is moved to the image of the request (F-1114). An image
// that the server does not hold answers 404 (F-1115).
//
// Spec: IMG-035
func TestImageTag(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	s.AddImage(Image{}, webImage)
	s.AddImage(Image{}, otherImage)
	expect(t, "ImageTag of an image that the server does not hold", s.ImageTag(ctx, "registry.example.com/shop/absent@sha256:"+strings.Repeat("3", 64), stableTag), wantNoSuchImage)
	_, err := s.ImageInspect(ctx, stableTag)
	expect(t, "ImageInspect of the tag after the failed request", err, wantNoSuchImage)
	for _, attempt := range []string{"first", "second"} {
		expect(t, "ImageTag, "+attempt+" request", s.ImageTag(ctx, webImage, stableTag), wantOK)
		inspected, err := s.ImageInspect(ctx, webImage)
		// The engine lists the repository of the tag with the digest of
		// the image as well.
		repository, _, _ := strings.Cut(stableTag, ":")
		if err != nil || !slices.Equal(inspected.References, []string{webImage, stableTag, repository + "@" + inspected.ID}) {
			t.Errorf("ImageInspect after the %s request: got %+v and %v, want the references %s and %s, and the repository of the tag with the digest", attempt, inspected, err, webImage, stableTag)
		}
		tagged, err := s.ImageInspect(ctx, stableTag)
		if err != nil || tagged.ID != inspected.ID {
			t.Errorf("ImageInspect by the tag after the %s request: got %+v and %v, want the image %s", attempt, tagged, err, inspected.ID)
		}
	}
	expect(t, "ImageTag of another image", s.ImageTag(ctx, otherImage, stableTag), wantOK)
	other, _ := s.ImageInspect(ctx, otherImage)
	if tagged, err := s.ImageInspect(ctx, stableTag); err != nil || tagged.ID != other.ID {
		t.Errorf("ImageInspect by the moved tag: got %+v and %v, want the image %s", tagged, err, other.ID)
	}
	if first, err := s.ImageInspect(ctx, webImage); err != nil || !slices.Equal(first.References, []string{webImage}) {
		t.Errorf("ImageInspect of the image that lost the tag: got %+v and %v, want the one reference %s", first, err, webImage)
	}
}

// A deletion by reference removes only the reference while others exist,
// and the image with its last reference (F-541). The last reference of an
// image that a container uses, running or stopped, answers 409 (F-542).
func TestImageRemove(t *testing.T) {
	ctx := context.Background()
	const tag = stableTag
	tests := []struct {
		name string
		// used states that a container uses the image; stopped that it
		// has stopped.
		used    bool
		stopped bool
		// first and second are the answers to the deletion of the tag
		// and then of the digest reference.
		first  string
		second string
	}{
		{name: "unused", first: wantOK, second: wantOK},
		{name: "used_by_a_running_container", used: true, first: wantOK, second: wantInUse},
		{name: "used_by_a_stopped_container", used: true, stopped: true, first: wantOK, second: wantInUse},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			s.AddImage(Image{}, webImage, tag)
			if test.used {
				id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a", Image: webImage}, Process{})
				if test.stopped {
					expect(t, "ContainerKill", s.ContainerKill(ctx, id, "SIGKILL"), wantOK)
				}
			}
			expect(t, "ImageRemove of one of two references", s.ImageRemove(ctx, tag), test.first)
			inspected, err := s.ImageInspect(ctx, webImage)
			if err != nil || !slices.Equal(inspected.References, []string{webImage}) {
				t.Errorf("ImageInspect after the first deletion: got %+v and %v, want the image with one reference", inspected, err)
			}
			expect(t, "ImageRemove of the last reference", s.ImageRemove(ctx, webImage), test.second)
			_, err = s.ImageInspect(ctx, webImage)
			want := wantNoSuchImage
			if test.second != wantOK {
				want = wantOK
			}
			expect(t, "ImageInspect after the second deletion", err, want)
		})
	}
}
