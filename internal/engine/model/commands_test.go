package model

import (
	"context"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// A test scripts the process of a container by the first argument of the
// command that the container is created with: a task container has the
// image of its base service and a command of its own. A container without
// a scripted command runs the process of the image.
func TestImage_Commands(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	s.AddImage(Image{
		Process: Process{Output: []string{"service"}},
		Commands: map[string]Process{
			"bin/migrate": {Exit: &Exit{After: 3 * time.Second, Code: 4}, Output: []string{"migrating"}},
		},
	}, webImage)
	tests := []struct {
		name    string
		command []string
		// exits states that the process ends by itself, with the code.
		exits bool
		code  int
		log   string
	}{
		{name: "service", log: "service"},
		{name: "other", command: []string{"bin/other", "bin/migrate"}, log: "service"},
		{name: "task", command: []string{"bin/migrate", "--verbose"}, exits: true, code: 4, log: "migrating"},
	}
	ids := map[string]string{}
	for _, test := range tests {
		ids[test.name] = run(ctx, t, s, engine.ContainerSpec{Name: test.name, Image: webImage, Command: test.command}, Process{})
	}
	s.Clock().Advance(time.Minute)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := inspect(ctx, t, s, ids[test.name])
			wantState := engine.StateRunning
			if test.exits {
				wantState = engine.StateExited
			}
			if c.State != wantState || c.ExitCode != test.code {
				t.Errorf("state and exit status: got %s and %d, want %s and %d", c.State, c.ExitCode, wantState, test.code)
			}
			log, err := s.ContainerLogs(ctx, ids[test.name], 10)
			if err != nil {
				t.Fatalf("ContainerLogs: got %v, want no error", err)
			}
			if want := "2026-12-29T14:30:15Z " + test.log + "\n"; string(log) != want {
				t.Errorf("log: got %q, want %q", log, want)
			}
		})
	}
}
