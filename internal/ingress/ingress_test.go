package ingress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/state"
)

// The creation of an ingress: the edge network, the two volumes, a
// configuration without routes and the container, with the recorded
// digest of the image, the mounts, the published ports, the restart and
// log settings and the safety settings that the specification fixes.
//
// Spec: ING-001, ING-002, ING-004, ING-005, ING-006, ING-007, ING-008, ING-009, ING-012, ING-014, NET-006
func TestCreate(t *testing.T) {
	w := newWorld(t)
	if got := w.observe().State; got != NotInstalled {
		t.Fatalf("state before the creation: got %q, want %q", got, NotInstalled)
	}
	if err := w.shared.Create(t.Context(), settings()); err != nil {
		t.Fatalf("Create: got %v, want no error", err)
	}
	observed := w.observe()
	if observed.State != Running || observed.Live != 1 || observed.Settings == nil || observed.Settings.Image != firstImage {
		t.Fatalf("ingress: got the state %q, the generation %d and the settings %+v, want running, 1 and the recorded digest", observed.State, observed.Live, observed.Settings)
	}
	if marker := w.marker(); marker.State != MarkerDone || marker.Kind != KindContainer || marker.Previous != nil {
		t.Errorf("marker: got %+v, want done, of the kind container and without a previous generation", marker)
	}
	c := w.inspect()
	if c.Name != ContainerName || c.Labels[LabelComponent] != ComponentIngress || c.Labels[LabelOperation] != operation || c.Labels[LabelHash] == "" {
		t.Errorf("container: got the name %q and the labels %v, want %q with the labels of a shared ingress object", c.Name, c.Labels, ContainerName)
	}
	if _, project := c.Labels[LabelProject]; project {
		t.Errorf("container: got a label of a project, want none")
	}
	if want := "caddy run --config /etc/caddy/live.caddy --adapter caddyfile"; strings.Join(c.Command, " ") != want {
		t.Errorf("command: got %q, want %q", strings.Join(c.Command, " "), want)
	}
	if c.User != "10001:10001" || c.RestartPolicy != engine.RestartUnlessStopped || c.StopTimeout != 30*time.Second {
		t.Errorf("container: got the user %q, the restart policy %q and the stop timeout %s, want 10001:10001, unless-stopped and 30s", c.User, c.RestartPolicy, c.StopTimeout)
	}
	security := c.Security
	if !security.NoNewPrivileges || !security.ReadOnly || security.Privileged || security.PIDMode != "" ||
		!slices.Equal(security.CapDrop, []string{"ALL"}) || len(security.CapAdd) != 0 {
		t.Errorf("safety settings: got %+v, want no new privileges, a read-only root file system, every capability dropped and none added", security)
	}
	wantSysctls := map[string]string{
		"net.ipv4.ip_unprivileged_port_start": "0", "net.ipv4.tcp_migrate_req": "1",
		"net.ipv4.ip_forward": "0", "net.ipv6.conf.all.forwarding": "0",
	}
	for name, value := range wantSysctls {
		if security.Sysctls[name] != value {
			t.Errorf("kernel setting %s: got %q, want %q", name, security.Sysctls[name], value)
		}
	}
	if len(security.Sysctls) != len(wantSysctls) {
		t.Errorf("kernel settings: got %v, want exactly %v", security.Sysctls, wantSysctls)
	}
	if c.Resources.PidsLimit != 4096 || c.Resources.Memory != 0 {
		t.Errorf("limits: got %+v, want the process limit 4096 and no memory limit", c.Resources)
	}
	if c.Logging.Driver != "local" || c.Logging.Options["max-file"] != "5" || c.Logging.Options["max-size"] != "20971520" {
		t.Errorf("log settings: got %+v, want the driver local with 5 files of 20 MiB", c.Logging)
	}
	mounts := map[string]engine.Mount{}
	for _, mount := range c.Mounts {
		mounts[mount.Target] = mount
	}
	wantMounts := map[string]engine.Mount{
		"/data":      {Type: engine.MountVolume, Source: DataVolume, Target: "/data"},
		"/config":    {Type: engine.MountVolume, Source: ConfigVolume, Target: "/config"},
		"/etc/caddy": {Type: engine.MountBind, Source: w.server.Files().Root() + "/ingress", Target: "/etc/caddy", ReadOnly: true},
		"/tmp":       {Type: engine.MountTmpfs, Target: "/tmp"},
	}
	if len(mounts) != len(wantMounts) {
		t.Errorf("mounts: got %+v, want exactly %+v", c.Mounts, wantMounts)
	}
	for target, want := range wantMounts {
		if mounts[target] != want {
			t.Errorf("mount at %s: got %+v, want %+v", target, mounts[target], want)
		}
	}
	wantPorts := []string{"0.0.0.0:443->443/tcp", "0.0.0.0:443->443/udp", "0.0.0.0:80->80/tcp", ":::443->443/tcp", ":::443->443/udp", ":::80->80/tcp"}
	if got := bindings(c.Ports); !slices.Equal(got, wantPorts) {
		t.Errorf("port bindings: got %v, want %v: the port 2019 is never published", got, wantPorts)
	}
	if len(c.Networks) != 1 || c.Networks[0].Network != EdgeNetwork || c.Networks[0].GatewayPriority != 100 {
		t.Errorf("networks: got %+v, want the edge network alone, with the gateway priority 100", c.Networks)
	}
	for _, name := range []string{DataVolume, ConfigVolume} {
		volume, err := w.server.VolumeInspect(t.Context(), name)
		if err != nil || volume.Labels[LabelComponent] != ComponentIngress {
			t.Errorf("volume %s: got %+v and the error %v, want the label of the ingress", name, volume, err)
		}
	}
	main, err := w.server.Files().ReadFile(t.Context(), state.LiveFile)
	if err != nil || string(main) != MainFile(1, *observed.Settings) {
		t.Errorf("live.caddy: got %q and the error %v, want a copy of the main file of generation 1", main, err)
	}
	if w.caddy.Loaded() != 1 {
		t.Errorf("loaded generation: got %d, want 1", w.caddy.Loaded())
	}
}

// A new ingress container that fails its check is removed, and the
// ingress stays not installed. A later creation starts from its first
// step.
//
// Spec: ING-012, ING-043
func TestCreate_ContainerFailsItsCheck(t *testing.T) {
	w := newWorld(t)
	w.caddy.Reject = func(string) string { return "the configuration is refused by the test" }
	err := w.shared.Create(t.Context(), settings())
	var failed *CreationError
	if !errors.As(err, &failed) {
		t.Fatalf("Create: got %v, want a *CreationError", err)
	}
	observed := w.observe()
	if observed.State != NotInstalled || observed.Container != nil {
		t.Errorf("ingress: got the state %q and the container %v, want not installed and no container", observed.State, observed.Container)
	}
	w.caddy.Reject = nil
	if err := w.shared.Create(t.Context(), settings()); err != nil {
		t.Fatalf("second Create: got %v, want no error", err)
	}
	if again := w.observe(); again.State != Running || again.Live != 2 {
		t.Errorf("ingress after the second creation: got the state %q and the generation %d, want running and 2", again.State, again.Live)
	}
}

// An object that holds a name of the ingress without its label is never
// used, changed or removed.
//
// Spec: ING-001, ING-008, NET-002
func TestCreate_NameCollision(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, w *world)
	}{
		{"a container", func(t *testing.T, w *world) {
			t.Helper()
			w.server.AddImage(model.Image{}, "registry.example.com/other@"+nextDigest)
			if _, err := w.server.ContainerCreate(t.Context(), engine.ContainerSpec{Name: ContainerName, Image: "registry.example.com/other@" + nextDigest}); err != nil {
				t.Fatalf("ContainerCreate: got %v, want no error", err)
			}
		}},
		{"the edge network", func(t *testing.T, w *world) {
			t.Helper()
			if _, err := w.server.NetworkCreate(t.Context(), engine.NetworkSpec{Name: EdgeNetwork}); err != nil {
				t.Fatalf("NetworkCreate: got %v, want no error", err)
			}
		}},
		{"a volume", func(t *testing.T, w *world) {
			t.Helper()
			if _, err := w.server.VolumeCreate(t.Context(), engine.VolumeSpec{Name: DataVolume}); err != nil {
				t.Fatalf("VolumeCreate: got %v, want no error", err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			tt.setup(t, w)
			findingOf(t, w.shared.Create(t.Context(), settings()), check.NameCollision)
			if got := w.observe(); got.State != NotInstalled || got.Container != nil {
				t.Errorf("ingress: got the state %q, want not installed", got.State)
			}
		})
	}
}

// An activation whose outcome was not recorded is never trusted: the
// next holder of the server-wide lock replaces the ingress container
// before it does anything else, and the new container starts from the
// generation that live.caddy names.
//
// Spec: ING-018, ING-015, ING-019
func TestSettle_ReplacesTheContainerAfterAnUnknownOutcome(t *testing.T) {
	tests := []struct {
		name string
		// promoted states that the interrupted run had replaced live.caddy.
		promoted bool
		want     string
	}{
		{"the run died before live.caddy was replaced", false, MarkerRejected},
		{"the run died after live.caddy was replaced", true, MarkerDone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := installed(t)
			before := w.observe()
			// The interrupted run wrote generation 2 and the marker.
			second := state.Generation(2)
			files := w.server.Files()
			main := MainFile(second, *before.Settings)
			content, _ := before.Settings.Encode()
			files.WriteFile(t, second.MainFile(), []byte(main))
			files.WriteFile(t, second.SettingsFile(), content)
			first := before.Live
			marker, _ := Marker{Format: state.Format, Operation: operation, Kind: KindReload, Generation: second, Previous: &first, State: MarkerStarted, Written: w.clock.Now()}.Encode()
			files.WriteFile(t, state.ActivationFile, marker)
			if tt.promoted {
				files.WriteFile(t, state.LiveFile, []byte(main))
			}
			if got := w.observe().State; got != Interrupted {
				t.Fatalf("state: got %q, want %q", got, Interrupted)
			}
			settled, err := w.shared.Settle(t.Context())
			if err != nil {
				t.Fatalf("Settle: got %v, want no error", err)
			}
			if settled.State != Running || settled.Container == nil || settled.Container.ID == before.Container.ID {
				t.Errorf("ingress: got the state %q and the container %v, want running with a new container", settled.State, settled.Container)
			}
			if got := w.marker().State; got != tt.want {
				t.Errorf("marker: got %q, want %q", got, tt.want)
			}
			wantLive := first
			if tt.promoted {
				wantLive = second
			}
			if settled.Live != wantLive || w.caddy.Loaded() != uint64(wantLive) {
				t.Errorf("generation: got the live generation %d and the loaded one %d, want %d", settled.Live, w.caddy.Loaded(), wantLive)
			}
		})
	}
}

// The states of an ingress whose files cannot be read, and of one whose
// container does not run.
//
// Spec: ING-019, ING-001, ING-040
func TestObserve_States(t *testing.T) {
	tests := []struct {
		name string
		harm func(t *testing.T, w *world)
		want State
	}{
		{"a marker that cannot be read", func(t *testing.T, w *world) {
			t.Helper()
			w.server.Files().WriteFile(t, state.ActivationFile, []byte("{"))
		}, Interrupted},
		{"live.caddy that names no generation", func(t *testing.T, w *world) {
			t.Helper()
			w.server.Files().WriteFile(t, state.LiveFile, []byte("# changed by hand\n"))
		}, NotRunning},
		{"settings that cannot be read", func(t *testing.T, w *world) {
			t.Helper()
			w.server.Files().WriteFile(t, state.Generation(1).SettingsFile(), []byte("{}"))
		}, NotRunning},
		{"a container that was removed", func(t *testing.T, w *world) {
			t.Helper()
			if err := w.server.ContainerRemove(t.Context(), w.observe().Container.ID, engine.RemoveOptions{Force: true}); err != nil {
				t.Fatalf("ContainerRemove: got %v, want no error", err)
			}
		}, NotRunning},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := installed(t)
			tt.harm(t, w)
			observed := w.observe()
			if observed.State != tt.want || observed.Problem == "" {
				t.Errorf("state: got %q with the problem %q, want %q with a problem that names the file or the container", observed.State, observed.Problem, tt.want)
			}
		})
	}
}

// A change of the ingress configuration is one complete generation that
// Caddy checks and then loads as a whole. A change that would produce
// the configuration in effect is not made.
//
// Spec: ING-016, ING-014, ING-015, ING-023
func TestActivate(t *testing.T) {
	w := installed(t)
	ctx := t.Context()
	activated, err := w.shared.Activate(ctx, w.observe(), w.route("shop.example.com", "web-r1-k3x9"))
	if err != nil || !activated.Changed || activated.Generation != 2 {
		t.Fatalf("Activate: got %+v and the error %v, want the generation 2", activated, err)
	}
	observed := w.observe()
	if observed.State != Running || observed.Live != 2 || w.caddy.Loaded() != 2 {
		t.Errorf("ingress: got the state %q, the live generation %d and the loaded one %d, want running and 2", observed.State, observed.Live, w.caddy.Loaded())
	}
	if marker := w.marker(); marker.State != MarkerDone || marker.Kind != KindReload || marker.Generation != 2 || marker.Previous == nil || *marker.Previous != 1 {
		t.Errorf("marker: got %+v, want done, of the kind reload, for the generation 2 after 1", marker)
	}
	site, found, err := w.shared.Site(ctx, 2, w.namespace)
	if err != nil || !found || !site.Services["web"].Forwards() || site.Network != "shop-production-ingress" {
		t.Errorf("site record: got %+v (found %t) and the error %v, want the entry of web that forwards", site, found, err)
	}
	text, err := w.server.Files().ReadFile(ctx, state.Generation(2).SiteFile(w.namespace))
	if err != nil || strings.Contains(string(text), "web-r1-k3x9") || !strings.Contains(string(text), "starshift shop-production web") {
		t.Errorf("site file: got %q and the error %v, want the service named to the switch module and no container", text, err)
	}
	if alias, found, err := w.shared.Pointer(ctx, w.namespace, "web"); err != nil || !found || alias != "web-r1-k3x9" {
		t.Errorf("pointer file: got %q (found %t) and the error %v, want web-r1-k3x9", alias, found, err)
	}
	if got := w.caddy.Current("shop-production", "web"); got != "web-r1-k3x9" {
		t.Errorf("target of the switch module: got %q, want web-r1-k3x9", got)
	}
	// The same change again is not made.
	reloads := w.caddy.Reloads()
	again, err := w.shared.Activate(ctx, w.observe(), w.route("shop.example.com", "web-r1-k3x9"))
	if err != nil || again.Changed || again.Generation != 2 || w.caddy.Reloads() != reloads {
		t.Errorf("same change again: got %+v, the error %v and %d reloads, want no change and %d reloads", again, err, w.caddy.Reloads(), reloads)
	}
}

// A configuration that Caddy rejects, at the check or when it loads, is
// discarded: what is served is unchanged and the active generation
// stays.
//
// Spec: ING-016
func TestActivate_Rejected(t *testing.T) {
	tests := []struct {
		name string
		// atLoad lets the check pass and the load fail.
		atLoad bool
		marker string
	}{
		{"at the check", false, MarkerDone},
		{"when it loads", true, MarkerRejected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := installed(t)
			checks := 0
			w.caddy.Reject = func(text string) string {
				if !strings.Contains(text, "refused.example.com") {
					return ""
				}
				if checks++; tt.atLoad && checks == 1 {
					return ""
				}
				return "/etc/caddy/gen/2/sites/shop-production.caddy:2: refused by the test"
			}
			_, err := w.shared.Activate(t.Context(), w.observe(), w.route("refused.example.com", "web-r1-k3x9"))
			var rejected *RejectedError
			if !errors.As(err, &rejected) || !strings.Contains(rejected.Message, "shop-production.caddy:2") {
				t.Fatalf("Activate: got %v, want a *RejectedError with the message of Caddy", err)
			}
			observed := w.observe()
			if observed.State != Running || observed.Live != 1 || w.caddy.Loaded() != 1 {
				t.Errorf("ingress: got the state %q, the live generation %d and the loaded one %d, want running and 1", observed.State, observed.Live, w.caddy.Loaded())
			}
			if got := w.marker().State; got != tt.marker {
				t.Errorf("marker: got %q, want %q", got, tt.marker)
			}
			if _, err := w.server.Files().ReadFile(t.Context(), state.Generation(2).MainFile()); err == nil {
				t.Errorf("generation 2: got its main file, want the generation discarded")
			}
		})
	}
}

// A host name belongs to exactly one project and environment on a
// server.
//
// Spec: ING-025
func TestActivate_HostConflict(t *testing.T) {
	w := installed(t)
	ctx := t.Context()
	if _, err := w.shared.Activate(ctx, w.observe(), w.route("shop.example.com", "web-r1-k3x9")); err != nil {
		t.Fatalf("Activate: got %v, want no error", err)
	}
	other, err := state.NewNamespace("blog", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	activation := w.route("shop.example.com", "web-r2-a1b2")
	activation.Namespace = other
	_, err = w.shared.Activate(ctx, w.observe(), activation)
	finding := findingOf(t, err, check.IngHostConflict)
	if !strings.Contains(finding.Observed, "shop.example.com") || !strings.Contains(finding.Observed, "shop production") {
		t.Errorf("finding: got %q, want the host name and the project and environment that has it", finding.Observed)
	}
	if got := w.observe().Live; got != 2 {
		t.Errorf("live generation: got %d, want 2: nothing was written", got)
	}
	findings, err := w.shared.Conflicts(ctx, 2, other, []string{"shop.example.com", "blog.example.com"})
	if err != nil || len(findings) != 1 || findings[0].ID != check.IngHostConflict {
		t.Errorf("Conflicts: got %+v and the error %v, want one finding for shop.example.com", findings, err)
	}
	// Another host name of another project is added beside the first.
	activation = w.route("blog.example.com", "web-r2-a1b2")
	activation.Namespace = other
	if _, err := w.shared.Activate(ctx, w.observe(), activation); err != nil {
		t.Fatalf("Activate of another project: got %v, want no error", err)
	}
	for _, namespace := range []state.Namespace{w.namespace, other} {
		if _, found, err := w.shared.Site(ctx, 3, namespace); err != nil || !found {
			t.Errorf("site of %s in generation 3: got found %t and the error %v, want it", namespace.Project(), found, err)
		}
	}
}

// The active generation and the 5 generations before it are kept; the
// files of older ones are deleted after a successful change.
//
// Spec: ING-014
func TestActivate_KeepsFiveGenerations(t *testing.T) {
	w := installed(t)
	ctx := t.Context()
	for n := 1; n <= 7; n++ {
		host := "shop" + string(rune('a'+n)) + ".example.com"
		if _, err := w.shared.Activate(ctx, w.observe(), w.route(host, "web-r1-k3x9")); err != nil {
			t.Fatalf("Activate %d: got %v, want no error", n, err)
		}
	}
	// The live generation is 8: 3 to 7 are kept, 1 and 2 are not.
	if live := w.observe().Live; live != 8 {
		t.Fatalf("live generation: got %d, want 8", live)
	}
	for n := state.Generation(1); n <= 8; n++ {
		_, err := w.server.Files().ReadFile(ctx, n.MainFile())
		if kept := n >= 3; (err == nil) != kept {
			t.Errorf("main file of generation %d: got the error %v, want it kept: %t", n, err, kept)
		}
	}
}

// A traffic switch is the durable replacement of the pointer file and its
// confirmation by the switch module.
//
// Spec: ING-030, ING-049
func TestSwitch(t *testing.T) {
	w := installed(t)
	ctx := t.Context()
	if _, err := w.shared.Activate(ctx, w.observe(), w.route("shop.example.com", "web-r1-k3x9")); err != nil {
		t.Fatalf("Activate: got %v, want no error", err)
	}
	id := w.observe().Container.ID
	w.caddy.Hold("shop-production", "web", "web-r1-k3x9", 2, 0)
	if err := w.shared.Point(ctx, w.namespace, "web", "web-r2-a1b2"); err != nil {
		t.Fatalf("Point: got %v, want no error", err)
	}
	// The module reads the file on the request, and not before.
	if got := w.caddy.Current("shop-production", "web"); got != "web-r1-k3x9" {
		t.Errorf("target before the request load: got %q, want web-r1-k3x9", got)
	}
	loaded, at, err := w.shared.Confirm(ctx, id, "shop-production", "web", "web-r2-a1b2")
	if err != nil || loaded.Current.Upstream != "web-r2-a1b2" || at.IsZero() {
		t.Fatalf("Confirm: got %+v and the error %v, want web-r2-a1b2 as the current target", loaded, err)
	}
	former, held := loaded.Former("web-r1-k3x9")
	if !held || former.Leases != 2 || loaded.Replaced == nil || loaded.Replaced.ID != former.ID {
		t.Errorf("replaced target: got %+v (held %t), want the former container with its 2 leases", former, held)
	}
	// A repeated request changes nothing, and still lists the former
	// target while it has a lease.
	again, err := w.shared.Load(ctx, id, "shop-production", "web")
	if err != nil || again.Replaced != nil || again.Current.ID != loaded.Current.ID {
		t.Errorf("second load: got %+v and the error %v, want no replaced target and the same current one", again, err)
	}
	if target, held := again.Former("web-r1-k3x9"); !held || target.ID != former.ID {
		t.Errorf("draining targets of the second load: got %+v, want the former target", again.Draining)
	}
	// The drain ends when the requests have ended.
	w.caddy.Hold("shop-production", "web", "web-r1-k3x9", 2, 7*time.Second)
	begin := w.clock.Now()
	drained, err := w.shared.Drain(ctx, id, "shop-production", "web", former, 30*time.Second, nil)
	if err != nil || !drained.Idle {
		t.Errorf("Drain: got %+v and the error %v, want idle", drained, err)
	}
	if waited := w.clock.Now().Sub(begin); waited < 7*time.Second || waited > 15*time.Second {
		t.Errorf("time of the drain: got %s, want about 7s", waited)
	}
}

// A switch that the ingress does not confirm within 60s is reported, and
// a drain that ends by its timeout reports the requests still in flight.
//
// Spec: ING-030, ING-032, ING-033
func TestSwitch_NotConfirmedAndDrainTimeout(t *testing.T) {
	w := installed(t)
	ctx := t.Context()
	if _, err := w.shared.Activate(ctx, w.observe(), w.route("shop.example.com", "web-r1-k3x9")); err != nil {
		t.Fatalf("Activate: got %v, want no error", err)
	}
	id := w.observe().Container.ID
	loaded, err := w.shared.Load(ctx, id, "shop-production", "web")
	if err != nil {
		t.Fatalf("Load: got %v, want no error", err)
	}
	// A pointer file that was cut short: the module answers 422 and keeps
	// its target.
	w.server.Files().WriteFile(t, PointerFile(w.namespace, "web"), []byte("web-r2-a1b2"))
	begin := w.clock.Now()
	_, _, err = w.shared.Confirm(ctx, id, "shop-production", "web", "web-r2-a1b2")
	var unconfirmed *UnconfirmedError
	if !errors.As(err, &unconfirmed) {
		t.Fatalf("Confirm: got %v, want an *UnconfirmedError", err)
	}
	if waited := w.clock.Now().Sub(begin); waited < 60*time.Second || waited > 90*time.Second {
		t.Errorf("time until the switch was given up: got %s, want 60s", waited)
	}
	if got := w.caddy.Current("shop-production", "web"); got != "web-r1-k3x9" {
		t.Errorf("target of the switch module: got %q, want the former container", got)
	}
	var fault *FaultError
	if _, err := w.shared.Load(ctx, id, "shop-production", "web"); !errors.As(err, &fault) {
		t.Errorf("Load with a damaged pointer file: got %v, want a *FaultError", err)
	}
	if _, _, err := w.shared.Pointer(ctx, w.namespace, "web"); err == nil {
		t.Errorf("Pointer: got no error, want the finding of a file that holds no line feed")
	} else {
		findingOf(t, err, check.IngPointerUnreadable)
	}

	// A target with requests that never end: the drain lasts its timeout.
	w.caddy.Hold("shop-production", "web", "web-r1-k3x9", 4, 0)
	current := loaded.Current
	begin = w.clock.Now()
	// The current target is never idle, so the drain of it shows the
	// timeout as well.
	drained, err := w.shared.Drain(ctx, id, "shop-production", "web", current, 12*time.Second, nil)
	if err != nil || drained.Idle || drained.Leases != 4 {
		t.Errorf("Drain: got %+v and the error %v, want not idle with 4 requests in flight", drained, err)
	}
	if waited := w.clock.Now().Sub(begin); waited < 12*time.Second || waited > 20*time.Second {
		t.Errorf("time of the drain: got %s, want the timeout of 12s", waited)
	}
	// A container that no longer runs ends the drain.
	drained, err = w.shared.Drain(ctx, id, "shop-production", "web", current, time.Minute, func(context.Context) bool { return false })
	if err != nil || drained.Idle {
		t.Errorf("Drain of a container that does not run: got %+v and the error %v, want it ended", drained, err)
	}
}

// The image of an ingress is established once: the digest that the tag
// of the supported line names, as the registry answers the engine of the
// server, or the fixed image of the configuration.
//
// Spec: ING-002, ING-003, DST-043
func TestResolve(t *testing.T) {
	precise := repository + ":2.11.9-1.0.0-20270104T0915Z"
	tests := []struct {
		name  string
		fixed string
		setup func(w *world)
		want  Image
		// finding is the identifier of the finding of a refusal.
		finding string
		// asked is the reference of the question to the registry, or
		// empty where none is asked.
		asked string
	}{
		{name: "the tag of the line", want: Image{Reference: firstImage, Line: 1, Project: true}, asked: repository + ":line-1"},
		{name: "the tag of the line after it moved", setup: func(w *world) {
			w.server.Publish(w.caddy.Image(), repository+":line-1", nextImage)
		}, want: Image{Reference: nextImage, Line: 1, Project: true}, asked: repository + ":line-1"},
		{name: "a fixed digest", fixed: nextImage, want: Image{Reference: nextImage, Setting: nextImage, Project: true}},
		{name: "a fixed digest with a tag", fixed: precise + "@" + nextDigest, want: Image{Reference: precise + "@" + nextDigest, Setting: precise + "@" + nextDigest, Project: true}},
		{name: "a fixed digest of another image", fixed: "registry.example.com/caddy@" + nextDigest, want: Image{Reference: "registry.example.com/caddy@" + nextDigest, Setting: "registry.example.com/caddy@" + nextDigest}},
		{name: "a precise tag", fixed: precise, setup: func(w *world) {
			w.server.Publish(w.caddy.Image(), precise, nextImage)
		}, want: Image{Reference: nextImage, Setting: precise, Project: true}, asked: precise},
		{name: "a registry that does not answer", setup: func(w *world) {
			w.server.RefuseRegistry("registry.example.com")
		}, finding: check.IngImageUnresolved, asked: repository + ":line-1"},
		{name: "a tag that the registry does not hold", fixed: repository + ":0.0.0-0.0.0-20270101T0000Z", finding: check.IngImageUnresolved, asked: repository + ":0.0.0-0.0.0-20270101T0000Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			if tt.setup != nil {
				tt.setup(w)
			}
			got, err := w.shared.Resolve(t.Context(), repository, tt.fixed)
			if tt.finding != "" {
				finding := findingOf(t, err, tt.finding)
				if !strings.Contains(finding.Observed, "registry.example.com") || !strings.Contains(finding.Remediation, "ingress.image") {
					t.Errorf("finding: got %+v, want the registry and the key ingress.image named", finding)
				}
			} else if err != nil || got != tt.want {
				t.Errorf("Resolve: got %+v and the error %v, want %+v", got, err, tt.want)
			}
			var asked []string
			for _, request := range w.server.Requests() {
				asked = append(asked, request.Op+" "+request.Reference)
			}
			want := []string{}
			if tt.asked != "" {
				want = append(want, "ImageResolve "+tt.asked)
			}
			// The question pulls nothing.
			if !slices.Equal(asked, want) && len(asked)+len(want) > 0 {
				t.Errorf("requests to the registry: got %v, want %v", asked, want)
			}
		})
	}
	if got, err := newWorld(t).shared.Resolve(t.Context(), Repository, ""); err == nil || got.Project {
		// The registry of the model does not hold the image of the
		// project: only the flag is looked at.
		t.Errorf("Resolve with the repository of the project: got %+v and the error %v, want the finding of a question without an answer", got, err)
	}
}

// The checks of an image before it is used to create an ingress: the
// switch module, its line, the minimum version of Caddy, and that the
// image accepts the generated configuration.
//
// Spec: ING-002, ING-003, ING-048, ING-049
func TestCheck(t *testing.T) {
	tests := []struct {
		name  string
		setup func(w *world)
		want  []string
	}{
		{"the image of the project", func(*world) {}, nil},
		{"an image without the switch module", func(w *world) { w.caddy.Module = false }, []string{check.IngModuleMissing}},
		{"a module of another line", func(w *world) { w.caddy.Line = 2 }, []string{check.IngModuleIncompatible}},
		{"a version of Caddy below the minimum", func(w *world) { w.caddy.Version = "2.10.2" }, []string{check.IngVersionBelowMinimum}},
		{"a configuration that the image rejects", func(w *world) {
			w.caddy.Reject = func(string) string { return "unrecognized global option: skip_install_trust" }
		}, []string{check.IngImageIncompatible}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			tt.setup(w)
			checked, err := w.shared.Check(t.Context(), Image{Reference: firstImage, Line: 1}, settings(), "linux/amd64")
			if err != nil {
				t.Fatalf("Check: got %v, want no error", err)
			}
			var got []string
			for _, finding := range checked.Findings {
				got = append(got, finding.ID)
				if !finding.Blocking() || finding.Remediation == "" || finding.Server != serverName {
					t.Errorf("finding %s: got %+v, want a blocking finding of the server with a remedy", finding.ID, finding)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("findings: got %v, want %v", got, tt.want)
			}
			// The image was pulled by its digest, and no helper container
			// is left.
			if _, err := w.server.ImageInspect(t.Context(), firstImage); err != nil {
				t.Errorf("image: got %v, want it held by its digest", err)
			}
			listed, err := w.server.ContainerList(t.Context(), nil)
			if err != nil || len(listed) != 0 {
				t.Errorf("containers after the checks: got %v and the error %v, want none", listed, err)
			}
		})
	}
	t.Run("an image for another platform", func(t *testing.T) {
		w := newWorld(t)
		checked, err := w.shared.Check(t.Context(), Image{Reference: firstImage, Line: 1}, settings(), "linux/arm64")
		if err != nil || len(checked.Findings) != 1 || checked.Findings[0].ID != check.IngImageIncompatible {
			t.Errorf("Check: got %+v and the error %v, want the finding %s", checked.Findings, err, check.IngImageIncompatible)
		}
	})
}

// The labels of an image are read before a container is created from it. A
// reserved label that the containers of the ingress do not set ends the
// checks, because a container would inherit it; the three that they set
// are replaced and noted.
//
// Spec: SEC-022
func TestCheck_ReservedLabels(t *testing.T) {
	tests := []struct {
		name                string
		labels              map[string]string
		replaced, inherited []string
	}{
		{name: "no_reserved_label", labels: map[string]string{"org.example.title": "proxy"}},
		{name: "replaced", labels: map[string]string{LabelComponent: "other", LabelHash: "1:x", LabelOperation: "x"}, replaced: []string{LabelComponent, LabelHash, LabelOperation}},
		{name: "inherited", labels: map[string]string{LabelProject: "other", "dev.starshift.run": "", LabelComponent: "other"}, replaced: []string{LabelComponent}, inherited: []string{LabelProject, "dev.starshift.run"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			image := w.caddy.Image()
			image.Labels = tt.labels
			w.server.Publish(image, firstImage)
			counter := &creations{Engine: w.server}
			w.shared.Engine = counter
			checked, err := w.shared.Check(t.Context(), Image{Reference: firstImage, Line: 1}, settings(), "linux/amd64")
			if err != nil || len(checked.Findings) != 0 || !slices.Equal(checked.Replaced, tt.replaced) || !slices.Equal(checked.Inherited, tt.inherited) {
				t.Errorf("Check: got %+v and the error %v, want the replaced labels %q and the inherited %q", checked, err, tt.replaced, tt.inherited)
			}
			if (len(counter.specs) == 0) != (len(tt.inherited) > 0) {
				t.Errorf("containers created from the image: got %d, want none only for an inherited label", len(counter.specs))
			}
			for _, spec := range counter.specs {
				if spec.Labels[LabelComponent] != ComponentHelper || spec.Labels[LabelHash] == "" || spec.Labels[LabelOperation] != operation || len(spec.Labels) != 3 {
					t.Errorf("labels of the helper container: got %v, want the three of a shared ingress object", spec.Labels)
				}
			}
		})
	}
}

// creations is an engine that notes the containers that are created.
type creations struct {
	engine.Engine
	specs []engine.ContainerSpec
}

func (c *creations) ContainerCreate(ctx context.Context, spec engine.ContainerSpec) (string, error) {
	c.specs = append(c.specs, spec)
	return c.Engine.ContainerCreate(ctx, spec)
}

// A container is one of the ingress only by its label, its fixed name and
// the absence of the labels of a project and environment. One that fails a
// check is never removed, by no act that removes the ingress container or
// a helper container: a container of a project can have the label from its
// image.
//
// Case SEC-023-12.
//
// Spec: SEC-023, SEC-024, ING-001
func TestOwnedContainers(t *testing.T) {
	const other = "registry.example.com/other@" + nextDigest
	project := map[string]string{LabelProject: "shop", LabelEnvironment: "production"}
	tests := []struct {
		name      string
		component string
		container string
		more      map[string]string
		// collides states that the container holds a name of the ingress.
		collides bool
	}{
		{name: "helper_label_and_another_name", component: ComponentHelper, container: "shop-production-web-1"},
		{name: "helper_label_of_a_project", component: ComponentHelper, container: "shop-production-web-1", more: project},
		{name: "ingress_label_and_another_name", component: ComponentIngress, container: "shop-production-web-1", more: project},
		{name: "helper_name_of_a_project", component: ComponentHelper, container: HelperName, more: project, collides: true},
		{name: "ingress_name_of_a_project", component: ComponentIngress, container: ContainerName, more: project, collides: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.server.AddImage(model.Image{}, other)
			labels := map[string]string{LabelComponent: tt.component}
			maps.Copy(labels, tt.more)
			id, err := w.server.ContainerCreate(t.Context(), engine.ContainerSpec{Name: tt.container, Image: other, Labels: labels})
			if err != nil {
				t.Fatalf("ContainerCreate: got %v, want no error", err)
			}
			_, settled := w.shared.Settle(t.Context())
			_, checked := w.shared.Check(t.Context(), Image{Reference: firstImage, Line: 1}, settings(), "linux/amd64")
			created := w.shared.Create(t.Context(), settings())
			if !tt.collides {
				if settled != nil || checked != nil || created != nil {
					t.Errorf("Settle, Check and Create: got %v, %v and %v, want no error", settled, checked, created)
				}
			} else if tt.container == HelperName {
				findingOf(t, checked, check.NameCollision)
			} else {
				findingOf(t, settled, check.NameCollision)
				findingOf(t, created, check.NameCollision)
			}
			if _, err := w.server.ContainerInspect(t.Context(), id); err != nil {
				t.Errorf("container %s: got %v, want it untouched", tt.container, err)
			}
		})
	}
}

// A running ingress states its Caddy version and the line of its switch
// module.
//
// Spec: ING-002, ING-048
func TestInspect(t *testing.T) {
	tests := []struct {
		name  string
		setup func(w *world)
		want  []string
	}{
		{"the image of the project", func(*world) {}, nil},
		{"an ingress without the switch module", func(w *world) { w.caddy.Module = false }, []string{check.IngModuleMissing}},
		{"a module of another line", func(w *world) { w.caddy.Line = 3 }, []string{check.IngModuleIncompatible}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := installed(t)
			// The ingress was created by a build that supported its
			// image, and is read by this one.
			tt.setup(w)
			program, findings, err := w.shared.Inspect(t.Context(), w.observe().Container.ID)
			if err != nil {
				t.Fatalf("Inspect: got %v, want no error", err)
			}
			var got []string
			for _, finding := range findings {
				got = append(got, finding.ID)
				if !strings.Contains(finding.Remediation, "starshift ingress upgrade") {
					t.Errorf("finding %s: got the remedy %q, want the command starshift ingress upgrade", finding.ID, finding.Remediation)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("findings: got %v, want %v", got, tt.want)
			}
			if tt.want == nil && (program.Caddy != "2.11.9" || program.Module.Line != 1) {
				t.Errorf("program: got %+v, want Caddy 2.11.9 and the line 1", program)
			}
		})
	}
}

// The notice of a newer image: the tag of the line names another digest
// than the recorded one. The question pulls nothing, a fixed image gets
// no notice, and a registry that does not answer gives none.
//
// Spec: ING-002, ING-003, ING-048
func TestNotice(t *testing.T) {
	w := installed(t)
	ctx := t.Context()
	recorded := *w.observe().Settings
	if notice := w.shared.Notice(ctx, recorded); notice != nil {
		t.Errorf("notice while the tag names the recorded digest: got %+v, want none", notice)
	}
	w.server.Publish(w.caddy.Image(), repository+":line-1", nextImage)
	notice := w.shared.Notice(ctx, recorded)
	if notice == nil || notice.ID != check.IngImageUpdateAvailable || notice.Severity() != check.Info {
		t.Fatalf("notice after the tag moved: got %+v, want the finding %s of the severity info", notice, check.IngImageUpdateAvailable)
	}
	for _, want := range []string{firstDigest, nextDigest, serverName} {
		if !strings.Contains(notice.Observed, want) {
			t.Errorf("notice: got %q, want %q in it", notice.Observed, want)
		}
	}
	if !strings.Contains(notice.Remediation, "starshift ingress upgrade") {
		t.Errorf("notice: got the remedy %q, want the command starshift ingress upgrade", notice.Remediation)
	}
	if _, err := w.server.ImageInspect(ctx, nextImage); err == nil {
		t.Errorf("image of the new digest: got it on the server, want nothing pulled")
	}
	if got := w.observe().Settings.Image; got != firstImage {
		t.Errorf("recorded image: got %q, want %q: an existing ingress keeps its image", got, firstImage)
	}
	fixed := recorded
	setting := firstImage
	fixed.ImageSetting, fixed.ImageLine = &setting, 0
	if notice := w.shared.Notice(ctx, fixed); notice != nil {
		t.Errorf("notice for a fixed image: got %+v, want none", notice)
	}
	w.server.RefuseRegistry("registry.example.com")
	if notice := w.shared.Notice(ctx, recorded); notice != nil {
		t.Errorf("notice while the registry does not answer: got %+v, want none", notice)
	}
}

// The ingress container is attached to the ingress network of a project
// and environment, and a container that replaces it is attached to every
// such network on the server, found by label.
//
// Spec: ING-004, NET-005, NET-002, NET-003
func TestAttach(t *testing.T) {
	w := installed(t)
	ctx := t.Context()
	network, err := w.shared.EnsureNetwork(ctx, w.namespace, true)
	if err != nil || !network.Internal || network.Labels[LabelProject] != "shop" || network.Labels[LabelEnvironment] != "production" {
		t.Fatalf("EnsureNetwork: got %+v and the error %v, want an internal network with the labels of the project and environment", network, err)
	}
	if again, err := w.shared.EnsureNetwork(ctx, w.namespace, true); err != nil || again.ID != network.ID {
		t.Errorf("EnsureNetwork again: got %+v and the error %v, want the same network", again, err)
	}
	id := w.observe().Container.ID
	for range 2 {
		if err := w.shared.Attach(ctx, id, network); err != nil {
			t.Fatalf("Attach: got %v, want no error", err)
		}
	}
	names := func() []string {
		var names []string
		for _, attachment := range w.inspect().Networks {
			names = append(names, attachment.Network)
		}
		slices.Sort(names)
		return names
	}
	if got := names(); !slices.Equal(got, []string{"shop-production-ingress", EdgeNetwork}) {
		t.Errorf("networks: got %v, want the edge network and the ingress network", got)
	}
	// A network of that name without the labels, and one that is not
	// internal, are never attached.
	if _, err := w.server.NetworkCreate(ctx, engine.NetworkSpec{Name: "blog-production-ingress"}); err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	other, _ := state.NewNamespace("blog", "production")
	findingOf(t, func() error { _, err := w.shared.EnsureNetwork(ctx, other, true); return err }(), check.NameCollision)
	// A replacement attaches the new container to the same networks.
	first := state.Generation(1)
	marker, _ := Marker{Format: state.Format, Operation: operation, Kind: KindContainer, Generation: first, Previous: &first, State: MarkerStarted, Written: w.clock.Now()}.Encode()
	w.server.Files().WriteFile(t, state.ActivationFile, marker)
	settled, err := w.shared.Settle(ctx)
	if err != nil || settled.Container == nil || settled.Container.ID == id {
		t.Fatalf("Settle: got %+v and the error %v, want a new container", settled, err)
	}
	if got := names(); !slices.Equal(got, []string{"shop-production-ingress", EdgeNetwork}) {
		t.Errorf("networks of the new container: got %v, want the edge network and the ingress network", got)
	}
}

// The ingress container is never created without the kernel setting that
// passes waiting connections to a new listener.
//
// Spec: ING-008, ING-048
func TestKernel(t *testing.T) {
	w := newWorld(t)
	tests := []struct {
		kernel  string
		missing bool
	}{
		{"5.10.0-28-amd64", true},
		{"4.19.0", true},
		{"5.13.19", true},
		{"5.14.0-1-amd64", false},
		{"6.8.0-45-generic", false},
		{"7.0.0-43-generic", false},
		{"", false},
		{"unknown", false},
	}
	for _, tt := range tests {
		t.Run(tt.kernel, func(t *testing.T) {
			findings := w.shared.Kernel(tt.kernel)
			if (len(findings) == 1) != tt.missing {
				t.Fatalf("Kernel(%q): got %+v, want a finding: %t", tt.kernel, findings, tt.missing)
			}
			if tt.missing {
				f := findings[0]
				if f.ID != check.IngKernelSettingMissing || !f.Blocking() || !strings.Contains(f.Observed, "net.ipv4.tcp_migrate_req") || !strings.Contains(f.Observed, tt.kernel) {
					t.Errorf("finding: got %+v, want the blocking finding %s that names the setting and the kernel version", f, check.IngKernelSettingMissing)
				}
			}
		})
	}
}

// The certificate check is made by the subcommand starshift-probe in the
// ingress container against the HTTPS port of the ingress. It trusts the
// roots of the container, and the root certificate that the certificate
// authority of a test names only where that authority is named.
//
// Spec: TLS-005
func TestCertificate(t *testing.T) {
	w := installed(t)
	ctx := t.Context()
	id := w.observe().Container.ID
	const acmeRoot = "/etc/caddy/acme-root.pem"
	tests := []struct {
		name string
		acme *ACME
		root string
	}{
		{"no certificate authority of a test", nil, ""},
		{"certificate authority of a test with its root", &ACME{Directory: "https://pebble:14000/dir", Root: acmeRoot}, acmeRoot},
		{"certificate authority of a test without a root", &ACME{Directory: "https://pebble:14000/dir"}, ""},
		{"root without a directory", &ACME{Root: acmeRoot}, ""},
	}
	for _, tt := range tests {
		var asked []string
		w.caddy.Certificate = func(host, root string) bool {
			asked = append(asked, host+" "+root)
			return root == tt.root
		}
		w.shared.ACME = tt.acme
		held, detail, err := w.shared.Certificate(ctx, id, "shop.example.com")
		if err != nil || !held || detail != "" {
			t.Errorf("%s: got %t, %q and the error %v, want held", tt.name, held, detail, err)
		}
		if want := []string{"shop.example.com " + tt.root}; !slices.Equal(asked, want) {
			t.Errorf("%s: got the checks %q, want %q", tt.name, asked, want)
		}
	}
	w.shared.ACME = nil
	w.caddy.Certificate = func(string, string) bool { return false }
	if held, detail, err := w.shared.Certificate(ctx, id, "shop.example.com"); err != nil || held || detail == "" {
		t.Errorf("no certificate: got %t, %q and the error %v, want not held with the reason", held, detail, err)
	}
}

// The probe and the connection check are sent by the subcommand
// starshift-probe of the switch module in the ingress container: the
// status is that of the first response, a redirect among them, and a
// port without a listener is reported with the reason.
//
// Spec: ING-031, SVC-016
func TestProbe(t *testing.T) {
	w := installed(t)
	ctx := t.Context()
	id := w.observe().Container.ID
	var asked []string
	w.caddy.Probe = func(alias string, port int, path string) int {
		asked = append(asked, fmt.Sprintf("%s:%d%s", alias, port, path))
		switch port {
		case 8080:
			return 308
		case 8081:
			return 204
		}
		return 0
	}
	tests := []struct {
		name   string
		probe  Probe
		status int
		detail string
	}{
		{"a redirect is reported with its own status", Probe{Alias: "web-r1-k3x9", Port: 8080, Path: "/ready?deep=1", Headers: map[string]string{"Host": "shop.example.com"}, Timeout: 5 * time.Second}, 308, ""},
		{"HEAD", Probe{Alias: "web-r1-k3x9", Port: 8081, Path: "/", Head: true, Timeout: 5 * time.Second}, 204, ""},
		{"no listener", Probe{Alias: "web-r1-k3x9", Port: 9090, Path: "/", Timeout: 5 * time.Second}, 0, "connection refused"},
	}
	for _, tt := range tests {
		answer, err := w.shared.Probe(ctx, id, tt.probe)
		if err != nil || answer.Status != tt.status || (tt.detail == "") != (answer.Detail == "") || !strings.Contains(answer.Detail, tt.detail) {
			t.Errorf("%s: got %+v and the error %v, want the status %d and the detail %q", tt.name, answer, err, tt.status, tt.detail)
		}
	}
	if want := []string{"web-r1-k3x9:8080/ready?deep=1", "web-r1-k3x9:8081/", "web-r1-k3x9:9090/"}; !slices.Equal(asked, want) {
		t.Errorf("probes: got %q, want %q", asked, want)
	}
	if opened, detail, err := w.shared.Connect(ctx, id, "web-r1-k3x9", 8081, 5*time.Second); err != nil || !opened || detail != "" {
		t.Errorf("Connect to a listener: got %t, %q and the error %v, want opened", opened, detail, err)
	}
	if opened, detail, err := w.shared.Connect(ctx, id, "web-r1-k3x9", 9090, 5*time.Second); err != nil || opened || !strings.Contains(detail, "connection refused") {
		t.Errorf("Connect to no listener: got %t, %q and the error %v, want not opened with the reason", opened, detail, err)
	}
	// An ingress whose program holds no switch module has no probe: the
	// answer that cannot be read is an error.
	w.caddy.Module = false
	if _, err := w.shared.Probe(ctx, id, tests[0].probe); err == nil || !strings.Contains(err.Error(), "starshift-probe") {
		t.Errorf("Probe without the module: got the error %v, want one that names the subcommand", err)
	}
}

// losing is an engine that notes the changing requests of a helper
// container, and the lock of its server, which is lost once the request
// with the given name was sent.
type losing struct {
	engine.Engine
	after string
	sent  []string
}

func (l *losing) Check(context.Context) error {
	if slices.Contains(l.sent, l.after) {
		return errors.New("the lock of the test is lost")
	}
	return nil
}

func (l *losing) ContainerCreate(ctx context.Context, spec engine.ContainerSpec) (string, error) {
	l.sent = append(l.sent, "create")
	return l.Engine.ContainerCreate(ctx, spec)
}

func (l *losing) ContainerUpload(ctx context.Context, id, path string, archive io.Reader) error {
	l.sent = append(l.sent, "upload")
	return l.Engine.ContainerUpload(ctx, id, path, archive)
}

func (l *losing) ContainerStart(ctx context.Context, id string) error {
	l.sent = append(l.sent, "start")
	return l.Engine.ContainerStart(ctx, id)
}

// The lock is checked before each request that fills and starts the
// helper container: after it was lost, no further one is sent.
//
// Spec: STA-012
func TestHelper_LockLost(t *testing.T) {
	for _, tt := range []struct {
		name, after string
		archive     []byte
		want        []string
	}{
		{"before the start", "create", nil, []string{"create"}},
		{"before the files are sent", "create", []byte("archive"), []string{"create"}},
		{"between the files and the start", "upload", mustArchive(t), []string{"create", "upload"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			if err := w.shared.hold(t.Context(), firstImage); err != nil {
				t.Fatalf("pull the image: got %v, want no error", err)
			}
			lock := &losing{Engine: w.server, after: tt.after}
			w.shared.Lock, w.shared.Engine = lock, lock
			_, err := w.shared.helper(t.Context(), firstImage, tt.archive, "caddy", "list-modules")
			var stopped *UnknownError
			if !errors.As(err, &stopped) {
				t.Errorf("helper: got %v, want an *UnknownError", err)
			}
			if !slices.Equal(lock.sent, tt.want) {
				t.Errorf("requests: got %v, want %v", lock.sent, tt.want)
			}
		})
	}
}

// mustArchive returns an archive with one file.
func mustArchive(t *testing.T) []byte {
	t.Helper()
	archive, err := archiveOf("Caddyfile", []byte("{\n}\n"))
	if err != nil {
		t.Fatalf("make the archive: got %v, want no error", err)
	}
	return archive
}
