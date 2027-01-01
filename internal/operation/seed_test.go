package operation

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/handoff"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
)

// The starting state of most tests of a rollback is two releases that
// were deployed one after the other. A deployment through the fixed
// scripts, the locks and the audit log takes about two seconds under the
// race detector, most of it for the start of the shell. seed reaches the
// same state by the same procedures of package deploy, which here read
// and change the state directory of a model server directly.
// TestSeed_LeavesWhatDeploymentsLeave compares the two.

// seeding changes the state directory of a model server directly, for
// the starting state of a test.
type seeding struct {
	tb    testing.TB
	files model.Files
}

func (s seeding) MakeDir(_ context.Context, path string) error {
	return os.MkdirAll(filepath.Join(s.files.Root(), filepath.FromSlash(path)), 0o750)
}

func (s seeding) WriteFile(_ context.Context, path string, content []byte) error {
	s.files.WriteFile(s.tb, path, content)
	return nil
}

func (s seeding) RemoveFile(_ context.Context, path string) error {
	err := os.Remove(filepath.Join(s.files.Root(), filepath.FromSlash(path)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (s seeding) RemoveDirectory(_ context.Context, path string) error {
	return os.RemoveAll(filepath.Join(s.files.Root(), filepath.FromSlash(path)))
}

// alone is the lock of a starting state: no operation runs beside the
// set-up of a test.
type alone struct{}

func (alone) Check(context.Context) error { return nil }

// seed brings every server of the world to a release, as a deployment
// that succeeded leaves them, apart from the audit log and the files of
// the locks: it computes the plan of the deployment and runs it on each
// server by the procedures of package deploy.
func (w *world) seed(run int, release planner.Release) {
	w.tb.Helper()
	ctx := w.tb.Context()
	scope, err := w.inventory.Scope(nil, nil)
	if err != nil {
		w.tb.Fatalf("Scope: got error %v, want a scope", err)
	}
	request := planner.Request{
		Mode:      planner.ModeDeploy,
		Effective: w.effective,
		Inventory: w.inventory,
		Scope:     scope,
		Release:   release,
		Now:       w.clock.Now(),
		Observed:  map[string]planner.Observation{},
	}
	reached := map[string]*deploy.Server{}
	records := map[string]deploy.Records{}
	for _, server := range scope.Servers {
		held := w.servers[server.Name]
		reached[server.Name] = &deploy.Server{
			Name:      server.Name,
			Engine:    held,
			Lock:      alone{},
			Directory: seeding{tb: w.tb, files: held.Files()},
			Reader:    held.Files(),
			Clock:     held.Clock(),
			Operation: operationOf(run),
		}
		read, err := reached[server.Name].Records(ctx, w.namespace)
		if err != nil {
			w.tb.Fatalf("records of %s: got %v, want no error", server.Name, err)
		}
		records[server.Name] = read
		request.Observed[server.Name] = handoff.Observation(read)
	}
	draft, err := planner.Prepare(request)
	if err != nil {
		w.tb.Fatalf("Prepare: got error %v, want a draft", err)
	}
	compared := map[string]map[string]planner.Compared{}
	for _, run := range draft.Runs {
		compared[run.Server] = map[string]planner.Compared{}
		services, err := handoff.Services(run)
		if err != nil {
			w.tb.Fatalf("Services: got error %v, want the services of %s", err, run.Server)
		}
		for _, service := range services {
			comparison, err := reached[run.Server].Compare(ctx, service)
			if err != nil {
				w.tb.Fatalf("Compare: got error %v, want the comparison of %s on %s", err, service.Name, run.Server)
			}
			compared[run.Server][service.Name] = handoff.Compared(comparison)
		}
	}
	plan, err := draft.Plan(compared)
	if err != nil {
		w.tb.Fatalf("Plan: got error %v, want a plan", err)
	}
	for _, server := range scope.Servers {
		run, runs := plan.Run(server.Name)
		if !runs {
			continue
		}
		wanted, err := handoff.Plan(run, nil)
		if err != nil {
			w.tb.Fatalf("handoff.Plan: got error %v, want the plan of %s", err, server.Name)
		}
		rollout, err := reached[server.Name].Open(ctx, wanted, records[server.Name])
		if err != nil {
			w.tb.Fatalf("Open: got error %v, want the run of %s", err, server.Name)
		}
		// The network of the project, which the first deployment creates
		// after its pending record.
		if _, err := reached[server.Name].CreateNetworks(ctx, w.namespace, kernelIPv6()); err != nil {
			w.tb.Fatalf("CreateNetworks: got error %v, want the default network of %s", err, server.Name)
		}
		if report, err := rollout.Run(ctx); err != nil || report.Outcome != deploy.ServerSucceeded {
			w.tb.Fatalf("run of the starting state on %s: got the outcome %s and %v, want succeeded", server.Name, report.Outcome, err)
		}
	}
}

// kernelIPv6 reports whether the machine of the test has IPv6, as the
// fixed script of the facts states it for a model server.
func kernelIPv6() bool {
	info, err := os.Stat("/proc/sys/net/ipv6")
	return err == nil && info.IsDir()
}

// seeded returns a world whose servers hold the first release of the
// tests and, over it, the second one.
func seeded(tb testing.TB, text string) *world {
	tb.Helper()
	w := newWorld(tb, text)
	w.seed(0, w.one())
	w.seed(90, w.two())
	return w
}

// The starting state that seed builds is the state that deployments
// leave: the same containers, the same records of the services and the
// same release records, apart from what is new by design in every run.
// The audit log and the files of the locks, which only an operation
// writes, are no part of that state.
func TestSeed_LeavesWhatDeploymentsLeave(t *testing.T) {
	t.Parallel()
	deployed := newWorld(t, shop)
	deployed.upgraded()
	built := seeded(t, shop)
	for _, name := range deployed.names {
		want, err := fault.Snapshot(t.Context(), deployed.servers[name], deployed.servers[name].Files())
		if err != nil {
			t.Fatalf("Snapshot: got %v, want no error", err)
		}
		got, err := fault.Snapshot(t.Context(), built.servers[name], built.servers[name].Files())
		if err != nil {
			t.Fatalf("Snapshot: got %v, want no error", err)
		}
		if difference := fault.Diff(want, got); len(difference) > 0 || len(want) == 0 {
			t.Errorf("state of %s after seed:\n got %s\nwant what two deployments leave, %d lines", name, strings.Join(difference, "\n"), len(want))
		}
		if got, want := built.records(name), deployed.records(name); got != want || got != completed {
			t.Errorf("records of %s after seed: got %q, want %q", name, got, want)
		}
		if got, want := built.created(name), deployed.created(name); got != want {
			t.Errorf("containers of %s after seed:\n got %q\nwant %q", name, got, want)
		}
	}
	built.settled(releaseTwo)
}

// noting is the test of a world that keeps what a check reports and
// fails nothing: the test of a check reads what the check found.
type noting struct {
	testing.TB
	found []string
}

func (n *noting) Helper() {}

func (n *noting) Errorf(format string, arguments ...any) {
	n.found = append(n.found, fmt.Sprintf(format, arguments...))
}

// The check returned, which states that a rollback reached the first
// release, finds servers that are not back on it: servers that run the
// second release, and a server whose newest record is pending. It finds
// nothing on servers that hold the first release and nothing else.
func TestReturned_FindsServersThatAreNotBack(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(w *world)
		want  []string
	}{
		{name: "first_release", setup: func(w *world) { w.seed(0, w.one()) }},
		{
			name:  "second_release",
			setup: func(w *world) { w.seed(0, w.one()); w.seed(90, w.two()) },
			want: []string{
				`containers of web1: got "web:two:running worker:two:running", want "web:one:running worker:one:running"`,
				`current release of web3: got "` + releaseTwo + `"`,
			},
		},
		{
			name: "pending_record",
			setup: func(w *world) {
				w.seed(0, w.one())
				pending := w.history(web2)[0]
				pending.Seq, pending.Release, pending.Status, pending.Finished = 2, releaseTwo, state.StatusPending, nil
				services := map[string]state.ReleaseService{}
				for name, entry := range pending.Services {
					entry.Result = nil
					services[name] = entry
				}
				pending.Services = services
				content, err := pending.Encode()
				if err != nil {
					w.tb.Fatalf("encode the record: got %v, want no error", err)
				}
				file, err := w.namespace.ReleaseFile(pending.Seq, pending.Release)
				if err != nil {
					w.tb.Fatalf("ReleaseFile: got %v, want no error", err)
				}
				w.servers[web2].Files().WriteFile(w.tb, file, content)
			},
			want: []string{
				"web2 after the rollback: got ",
				`records of web2: got "1:one:succeeded 2:two:pending", want no pending record`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			tt.setup(w)
			found := &noting{TB: t}
			w.tb = found
			w.returned()
			if (len(found.found) == 0) != (len(tt.want) == 0) {
				t.Errorf("returned: got %q, want findings exactly for servers that are not back", found.found)
			}
			for _, want := range tt.want {
				if !slices.ContainsFunc(found.found, func(line string) bool { return strings.Contains(line, want) }) {
					t.Errorf("returned: got %q, want a finding with %q", found.found, want)
				}
			}
		})
	}
}
