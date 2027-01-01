package model

import (
	"bytes"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// A process that is scripted by Begin runs as the function states, for
// the command of its container and the archives that were extracted into
// it before its start, at every start. A container without a network
// keeps that setting.
func TestProcess_Begin(t *testing.T) {
	ctx := t.Context()
	s := newServer(t)
	var seen [][]string
	process := Process{
		Output: []string{"the output of the image"},
		Begin: func(command []string, uploads []Upload) Begun {
			seen = append(seen, append([]string{}, command...))
			if len(command) > 1 && command[1] == "validate" {
				status := 1
				if len(uploads) == 1 && bytes.Contains(uploads[0].Archive, []byte("valid")) {
					status = 0
				}
				return Begun{Output: []string{"validated"}, Exit: &Exit{After: time.Second, Code: status}}
			}
			return Begun{Output: []string{"serving"}}
		},
	}
	image := "registry.example.com/shop/program@sha256:" + strings.Repeat("c", 64)
	s.AddImage(Image{Process: process, Commands: map[string]Process{"caddy": process}, Paths: map[string]engine.PathStat{"/etc/caddy": {Name: "caddy", Mode: fs.ModeDir | 0o755}}}, image)

	// A helper: its course follows from its command and its file.
	helper, err := s.ContainerCreate(ctx, engine.ContainerSpec{Name: "helper", Image: image, Command: []string{"caddy", "validate"}, NoNetwork: true})
	if err != nil {
		t.Fatalf("ContainerCreate: got %v, want no error", err)
	}
	if err := s.ContainerUpload(ctx, helper, "/etc/caddy", strings.NewReader("a valid file")); err != nil {
		t.Fatalf("ContainerUpload: got %v, want no error", err)
	}
	if err := s.ContainerStart(ctx, helper); err != nil {
		t.Fatalf("ContainerStart: got %v, want no error", err)
	}
	code, err := s.ContainerWait(ctx, helper)
	if err != nil || code != 0 {
		t.Errorf("ContainerWait: got the status %d and the error %v, want 0", code, err)
	}
	log, err := s.ContainerLogs(ctx, helper, 10)
	if err != nil || !strings.HasSuffix(string(log), " validated\n") || strings.Contains(string(log), "the output of the image") {
		t.Errorf("ContainerLogs: got %q and the error %v, want the output that Begin returned and not that of the image", log, err)
	}
	if got := inspect(ctx, t, s, helper); len(got.Networks) != 0 {
		t.Errorf("networks of a container without a network: got %+v, want none", got.Networks)
	}

	// A server: it runs until it is stopped, and Begin is called at every
	// start, also at one of the restart policy.
	server := run(ctx, t, s, engine.ContainerSpec{Name: "server", Image: image, Command: []string{"caddy", "run"}, RestartPolicy: engine.RestartUnlessStopped}, process)
	if got := stateOf(ctx, t, s, server); got != engine.StateRunning {
		t.Errorf("state of the server: got %q, want running", got)
	}
	if len(seen) != 2 || strings.Join(seen[0], " ") != "caddy validate" || strings.Join(seen[1], " ") != "caddy run" {
		t.Errorf("calls of Begin: got %v, want one for each start, with the command of the container", seen)
	}
}
