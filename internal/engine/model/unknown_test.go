package model

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
)

// A request that names a container which does not exist is answered with
// 404 and changes nothing (F-740 to F-746), and so is the attachment of a
// container that runs to a network which does not exist (F-747). The
// answers for a start, a kill, a removal, an exec and a disconnect are
// tested with their requests.
func TestUnknownObject(t *testing.T) {
	ctx := context.Background()
	const missing = "0000000000000000000000000000000000000000000000000000000000000000"
	tests := []struct {
		name    string
		kind    engine.Kind
		request func(ctx context.Context, s *Server, container, network string) error
	}{
		{"inspect", engine.KindContainer, func(ctx context.Context, s *Server, _, _ string) error {
			_, err := s.ContainerInspect(ctx, missing)
			return err
		}},
		{"update", engine.KindContainer, func(ctx context.Context, s *Server, _, _ string) error {
			return s.ContainerUpdate(ctx, missing, engine.RestartNo)
		}},
		{"wait", engine.KindContainer, func(ctx context.Context, s *Server, _, _ string) error {
			_, err := s.ContainerWait(ctx, missing)
			return err
		}},
		{"logs", engine.KindContainer, func(ctx context.Context, s *Server, _, _ string) error {
			_, err := s.ContainerLogs(ctx, missing, 200)
			return err
		}},
		{"follow", engine.KindContainer, func(ctx context.Context, s *Server, _, _ string) error {
			return s.ContainerFollow(ctx, missing, engine.Streams{})
		}},
		{"tail", engine.KindContainer, func(ctx context.Context, s *Server, _, _ string) error {
			return s.ContainerTail(ctx, missing, engine.LogSelection{Tail: 1}, engine.Streams{})
		}},
		{"path_status", engine.KindContainer, func(ctx context.Context, s *Server, _, _ string) error {
			_, err := s.ContainerStatPath(ctx, missing, "/run")
			return err
		}},
		{"file_read", engine.KindContainer, func(ctx context.Context, s *Server, _, _ string) error {
			_, _, err := s.ContainerReadFile(ctx, missing, "/etc/passwd", 1024)
			return err
		}},
		{"upload", engine.KindContainer, func(ctx context.Context, s *Server, _, _ string) error {
			return s.ContainerUpload(ctx, missing, "/run", bytes.NewReader(nil))
		}},
		{"connect_of_an_unknown_container", engine.KindContainer, func(ctx context.Context, s *Server, _, network string) error {
			return s.NetworkConnect(ctx, network, missing)
		}},
		{"connect_of_an_unknown_container_to_an_unknown_network", engine.KindContainer, func(ctx context.Context, s *Server, _, _ string) error {
			return s.NetworkConnect(ctx, missing, missing)
		}},
		{"connect_of_a_running_container_to_an_unknown_network", engine.KindNetwork, func(ctx context.Context, s *Server, container, _ string) error {
			return s.NetworkConnect(ctx, missing, container)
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
			before := describe(ctx, t, s, container)
			err = test.request(ctx, s, container, network)
			expect(t, "request", err, wantNotFound)
			var notFound *engine.NotFoundError
			if errors.As(err, &notFound) && (notFound.Kind != test.kind || notFound.ID != missing) {
				t.Errorf("object of the error: got the %s %q, want the %s %q", notFound.Kind, notFound.ID, test.kind, missing)
			}
			if after := describe(ctx, t, s, container); after != before {
				t.Errorf("server after the request: got %q, want %q as before", after, before)
			}
		})
	}
}

// describe returns the containers and the networks of a server and the
// attachments of one container in one line.
func describe(ctx context.Context, t *testing.T, s *Server, container string) string {
	t.Helper()
	containers, err := s.ContainerList(ctx, nil)
	if err != nil {
		t.Fatalf("ContainerList: got %v, want no error", err)
	}
	networks, err := s.NetworkList(ctx, nil)
	if err != nil {
		t.Fatalf("NetworkList: got %v, want no error", err)
	}
	inspected, err := s.ContainerInspect(ctx, container)
	if err != nil {
		t.Fatalf("ContainerInspect: got %v, want no error", err)
	}
	return fmt.Sprint(containers, networks, inspected.Networks, len(s.Uploads(container)))
}
