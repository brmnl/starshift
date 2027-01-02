package model

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// requests returns every request of the interface, each with arguments
// that name objects of the server: a container that runs, an exec in it,
// a network, a volume and an image.
func requests(t *testing.T, s *Server) map[string]func(context.Context) error {
	t.Helper()
	ctx := context.Background()
	s.AddImage(Image{
		Process: Process{Exec: scripted},
		Paths:   map[string]engine.PathStat{"/run": {Name: "run", Mode: 1 << 31}},
	}, webImage)
	s.Publish(Image{}, otherImage)
	container := run(ctx, t, s, engine.ContainerSpec{Name: "web-a", Image: webImage}, Process{})
	execID, err := s.ExecCreate(ctx, container, engine.ExecSpec{Command: []string{"cat"}})
	if err != nil {
		t.Fatalf("ExecCreate: got %v, want no error", err)
	}
	network, err := s.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop-production-default"})
	if err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	if _, err := s.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-data"}); err != nil {
		t.Fatalf("VolumeCreate: got %v, want no error", err)
	}
	return map[string]func(context.Context) error{
		"Info":          func(ctx context.Context) error { _, err := s.Info(ctx); return err },
		"ContainerList": func(ctx context.Context) error { _, err := s.ContainerList(ctx, nil); return err },
		"ContainerInspect": func(ctx context.Context) error {
			_, err := s.ContainerInspect(ctx, container)
			return err
		},
		"ContainerCreate": func(ctx context.Context) error {
			_, err := s.ContainerCreate(ctx, engine.ContainerSpec{Name: "web-b", Image: webImage})
			return err
		},
		"ContainerStart":  func(ctx context.Context) error { return s.ContainerStart(ctx, container) },
		"ContainerKill":   func(ctx context.Context) error { return s.ContainerKill(ctx, container, "SIGTERM") },
		"ContainerUpdate": func(ctx context.Context) error { return s.ContainerUpdate(ctx, container, engine.RestartNo) },
		"ContainerWait":   func(ctx context.Context) error { _, err := s.ContainerWait(ctx, container); return err },
		"ContainerRemove": func(ctx context.Context) error {
			return s.ContainerRemove(ctx, container, engine.RemoveOptions{Force: true})
		},
		"ContainerLogs":   func(ctx context.Context) error { _, err := s.ContainerLogs(ctx, container, 200); return err },
		"ContainerMemory": func(ctx context.Context) error { _, err := s.ContainerMemory(ctx, container); return err },
		"ContainerFollow": func(ctx context.Context) error { return s.ContainerFollow(ctx, container, engine.Streams{}) },
		"ContainerTail": func(ctx context.Context) error {
			return s.ContainerTail(ctx, container, engine.LogSelection{Tail: engine.AllLines}, engine.Streams{})
		},
		"ContainerStatPath": func(ctx context.Context) error {
			_, err := s.ContainerStatPath(ctx, container, "/run")
			return err
		},
		"ContainerReadFile": func(ctx context.Context) error {
			_, _, err := s.ContainerReadFile(ctx, container, "/etc/passwd", 1024)
			return err
		},
		"ContainerUpload": func(ctx context.Context) error {
			return s.ContainerUpload(ctx, container, "/run", bytes.NewReader(nil))
		},
		"ExecCreate": func(ctx context.Context) error {
			_, err := s.ExecCreate(ctx, container, engine.ExecSpec{Command: []string{"cat"}})
			return err
		},
		"ExecStart": func(ctx context.Context) error {
			return s.ExecStart(ctx, execID, engine.Streams{Stdin: strings.NewReader("input")})
		},
		"ExecInspect": func(ctx context.Context) error { _, err := s.ExecInspect(ctx, execID); return err },
		"NetworkCreate": func(ctx context.Context) error {
			_, err := s.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop-production-ingress"})
			return err
		},
		"NetworkList":       func(ctx context.Context) error { _, err := s.NetworkList(ctx, nil); return err },
		"NetworkConnect":    func(ctx context.Context) error { return s.NetworkConnect(ctx, network, container) },
		"NetworkDisconnect": func(ctx context.Context) error { return s.NetworkDisconnect(ctx, network, container) },
		"NetworkRemove":     func(ctx context.Context) error { return s.NetworkRemove(ctx, network) },
		"VolumeCreate": func(ctx context.Context) error {
			_, err := s.VolumeCreate(ctx, engine.VolumeSpec{Name: "shop-production-cache"})
			return err
		},
		"VolumeInspect": func(ctx context.Context) error {
			_, err := s.VolumeInspect(ctx, "shop-production-data")
			return err
		},
		"VolumeList":   func(ctx context.Context) error { _, err := s.VolumeList(ctx, nil); return err },
		"VolumeSizes":  func(ctx context.Context) error { _, err := s.VolumeSizes(ctx); return err },
		"VolumeRemove": func(ctx context.Context) error { return s.VolumeRemove(ctx, "shop-production-data") },
		"ImagePull":    func(ctx context.Context) error { return s.ImagePull(ctx, otherImage, engine.RegistryAuth{}) },
		"ImageResolve": func(ctx context.Context) error {
			_, err := s.ImageResolve(ctx, otherImage, engine.RegistryAuth{})
			return err
		},
		"ImageInspect": func(ctx context.Context) error { _, err := s.ImageInspect(ctx, webImage); return err },
		"ImageTag":     func(ctx context.Context) error { return s.ImageTag(ctx, webImage, stableTag) },
		"ImageRemove":  func(ctx context.Context) error { return s.ImageRemove(ctx, otherImage) },
	}
}

// A request whose context has ended does not reach the server: it ends
// without an answer and changes nothing.
func TestRequests_EndedContext(t *testing.T) {
	s := newServer(t)
	all := requests(t, s)
	// Every request of the interface is among them, so that a new request
	// is not forgotten here.
	methods := reflect.TypeFor[engine.Engine]()
	for i := range methods.NumMethod() {
		if _, tested := all[methods.Method(i).Name]; !tested {
			t.Errorf("requests of the test: got none for the request %s of the interface, want one", methods.Method(i).Name)
		}
	}
	if len(all) != methods.NumMethod() {
		t.Fatalf("requests of the test: got %d, want the %d of the interface", len(all), methods.NumMethod())
	}
	before := snapshot(t, s)
	asked := len(s.Requests())
	ended, cancel := s.Clock().WithTimeout(context.Background(), time.Second)
	defer cancel()
	s.Clock().Advance(time.Second)
	for name, request := range all {
		t.Run(name, func(t *testing.T) {
			err := request(ended)
			expect(t, name, err, wantNoAnswer)
			var noAnswer *engine.NoAnswerError
			if errors.As(err, &noAnswer) && noAnswer.Request != name {
				t.Errorf("request that the error names: got %q, want %q", noAnswer.Request, name)
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("cause: got %v, want an error that wraps context.DeadlineExceeded", err)
			}
		})
	}
	if after := snapshot(t, s); after != before {
		t.Errorf("server after the requests: got %q, want %q as before", after, before)
	}
	if got := len(s.Requests()); got != asked {
		t.Errorf("requests to a registry after the requests: got %d, want %d as before", got, asked)
	}
}

// snapshot describes the objects of a server in one line.
func snapshot(t *testing.T, s *Server) string {
	t.Helper()
	ctx := context.Background()
	var parts []string
	containers, err := s.ContainerList(ctx, nil)
	if err != nil {
		t.Fatalf("ContainerList: got %v, want no error", err)
	}
	for _, c := range containers {
		parts = append(parts, "container "+c.Name+" "+string(c.State))
	}
	networks, err := s.NetworkList(ctx, nil)
	if err != nil {
		t.Fatalf("NetworkList: got %v, want no error", err)
	}
	for _, n := range networks {
		parts = append(parts, "network "+n.Name)
	}
	volumes, err := s.VolumeList(ctx, nil)
	if err != nil {
		t.Fatalf("VolumeList: got %v, want no error", err)
	}
	for _, v := range volumes {
		parts = append(parts, "volume "+v.Name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for reference := range s.images {
		parts = append(parts, "image "+reference)
	}
	return strings.Join(parts, "; ")
}

// The cases that returned a NotModelledError until a fact stated what the
// engine does. Each now has the answer of its fact.
func TestAnswered(t *testing.T) {
	ctx := context.Background()
	const missing = "0000000000000000000000000000000000000000000000000000000000000000"
	tests := []struct {
		name    string
		request func(ctx context.Context, s *Server, container string) error
		want    string
	}{
		// F-792.
		{"start_of_a_container_that_runs", func(ctx context.Context, s *Server, container string) error {
			return s.ContainerStart(ctx, container)
		}, wantOK},
		{"start_of_a_container_that_has_exited", func(ctx context.Context, s *Server, container string) error {
			if err := s.ContainerKill(ctx, container, "SIGKILL"); err != nil {
				return err
			}
			return s.ContainerStart(ctx, container)
		}, wantOK},
		// F-780.
		{"create_with_an_unknown_network", func(ctx context.Context, s *Server, _ string) error {
			_, err := s.ContainerCreate(ctx, engine.ContainerSpec{Name: "web-b", Image: webImage, Networks: []engine.Attachment{{Network: "blog-default"}}})
			return err
		}, wantOK},
		// F-794.
		{"create_with_an_unknown_volume", func(ctx context.Context, s *Server, _ string) error {
			_, err := s.ContainerCreate(ctx, engine.ContainerSpec{Name: "web-b", Image: webImage, Mounts: []engine.Mount{{Type: engine.MountVolume, Source: "blog-data", Target: "/data"}}})
			if err != nil {
				return err
			}
			_, err = s.VolumeInspect(ctx, "blog-data")
			return err
		}, wantOK},
		// F-748.
		{"connect_of_a_container_that_does_not_run_to_an_unknown_network", func(ctx context.Context, s *Server, container string) error {
			if err := s.ContainerKill(ctx, container, "SIGKILL"); err != nil {
				return err
			}
			return s.NetworkConnect(ctx, missing, container)
		}, wantOK},
		// F-784.
		{"inspect_of_an_unknown_volume", func(ctx context.Context, s *Server, _ string) error {
			_, err := s.VolumeInspect(ctx, "blog-data")
			return err
		}, wantNotFound},
		{"removal_of_an_unknown_volume", func(ctx context.Context, s *Server, _ string) error {
			return s.VolumeRemove(ctx, "blog-data")
		}, wantNotFound},
		// F-785.
		{"inspect_of_an_unknown_image", func(ctx context.Context, s *Server, _ string) error {
			_, err := s.ImageInspect(ctx, otherImage)
			return err
		}, wantNoSuchImage},
		{"removal_of_an_unknown_image", func(ctx context.Context, s *Server, _ string) error {
			return s.ImageRemove(ctx, otherImage)
		}, wantNoSuchImage},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			s.AddImage(Image{}, webImage)
			container := run(ctx, t, s, engine.ContainerSpec{Name: "web-a", Image: webImage}, Process{})
			expect(t, "request", test.request(ctx, s, container), test.want)
		})
	}
	// The start of a container with a network that does not exist fails
	// and leaves the container as it is (F-780).
	t.Run("start_with_an_unknown_network", func(t *testing.T) {
		s := newServer(t)
		s.AddImage(Image{}, webImage)
		id := create(ctx, t, s, engine.ContainerSpec{Name: "web-b", Image: webImage, Networks: []engine.Attachment{{Network: "blog-default"}}}, Process{})
		err := s.ContainerStart(ctx, id)
		var response *engine.ResponseError
		if !errors.As(err, &response) || response.Status != 404 {
			t.Errorf("ContainerStart: got %v, want a ResponseError with the status 404", err)
		}
		if got := stateOf(ctx, t, s, id); got != engine.StateCreated {
			t.Errorf("state after the failed start: got %q, want %q", got, engine.StateCreated)
		}
	})
}

// The cases for which no fact states what the engine does. Each returns a
// NotModelledError and changes nothing, until a fact is added and the
// model answers the case.
func TestNotModelled(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		request func(ctx context.Context, s *Server, container, network string) error
	}{
		{"create_with_a_limit_of_restarts", func(ctx context.Context, s *Server, _, _ string) error {
			_, err := s.ContainerCreate(ctx, engine.ContainerSpec{Name: "web-b", Image: webImage, RestartPolicy: engine.RestartOnFailure, RestartRetries: 3})
			return err
		}},
		{"network_with_a_subnet_of_another_size", func(ctx context.Context, s *Server, _, _ string) error {
			_, err := s.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop-production-other", IPv4Prefix: 20})
			return err
		}},
		{"pull_by_a_tag", func(ctx context.Context, s *Server, _, _ string) error {
			return s.ImagePull(ctx, "registry.example.com/shop/web:1.4.0", engine.RegistryAuth{})
		}},
		{"exec_without_a_script", func(ctx context.Context, s *Server, container, _ string) error {
			id, err := s.ExecCreate(ctx, container, engine.ExecSpec{Command: []string{"true"}})
			if err != nil {
				return err
			}
			return s.ExecStart(ctx, id, engine.Streams{})
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			s.AddImage(Image{}, webImage)
			container := run(ctx, t, s, engine.ContainerSpec{Name: "web-a", Image: webImage}, Process{})
			network, err := s.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop-production-default"})
			if err != nil {
				t.Fatalf("NetworkCreate: got %v, want no error", err)
			}
			err = test.request(ctx, s, container, network)
			expect(t, "request", err, wantNotModelled)
			if err != nil && !strings.HasPrefix(err.Error(), "model: not modelled: ") {
				t.Errorf("message: got %q, want one that starts with %q", err.Error(), "model: not modelled: ")
			}
		})
	}
	t.Run("removal_of_an_image_from_the_classic_image_store", func(t *testing.T) {
		s := New(t, NewClock(), Options{ClassicImageStore: true})
		s.AddImage(Image{}, webImage)
		expect(t, "ImageRemove", s.ImageRemove(ctx, webImage), wantNotModelled)
		expect(t, "ImageTag", s.ImageTag(ctx, webImage, stableTag), wantNotModelled)
	})
	t.Run("tag_that_is_no_repository_with_a_tag", func(t *testing.T) {
		s := newServer(t)
		s.AddImage(Image{}, webImage)
		for _, target := range []string{"starshift.invalid/shop-production/shop", "127.0.0.1:15050/shop", webImage} {
			expect(t, "ImageTag to "+target, s.ImageTag(ctx, webImage, target), wantNotModelled)
		}
	})
	t.Run("wait_for_a_container_that_restarts", func(t *testing.T) {
		s := newServer(t)
		id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a", RestartPolicy: engine.RestartAlways}, Process{Exit: &Exit{After: time.Second, Code: 1}})
		_, err := s.ContainerWait(ctx, id)
		expect(t, "ContainerWait", err, wantNotModelled)
	})
}
