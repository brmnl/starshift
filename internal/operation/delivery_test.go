package operation

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/secret"
)

// The deliveries through the local registry
// (docs/spec/03-build-and-images.md, IMG-032 to IMG-037). The local
// registry, the forwarding of each connection and the listener that the
// forwarding opens on a server stand in for the real ones: the
// forwarding of a server is open between its request and its
// cancellation, and the fixed script that reads the listeners of the port
// answers from it. The model server of each server holds the images in
// its registry under the references of the local registry.

const (
	// deliveryPort is registry.transfer.port of the tests.
	deliveryPort = 15050
	// stableShop is the repository of the stable tags of the image of the
	// tests: project shop, environment default, image shop (IMG-035).
	stableShop = "starshift.invalid/shop-default/shop"
	// manifestThree is the manifest hash of a third release.
	manifestThree = "sha256:5e1b8d4f00000000000000000000000000000000000000000000000000000003"
)

// delivered returns the reference by which a server pulls an image of
// the tests from the local registry on a port: the digest is 64 times
// the hexadecimal digit.
func delivered(port int, digit string) string {
	return "127.0.0.1:" + strconv.Itoa(port) + "/shop@sha256:" + strings.Repeat(digit, 64)
}

// localRegistry stands for the local registry of an invocation.
type localRegistry struct {
	port int

	mu        sync.Mutex
	delivered int
}

var _ Delivery = (*localRegistry)(nil)

func (r *localRegistry) Registry() string { return "127.0.0.1:" + strconv.Itoa(r.port) }
func (r *localRegistry) Port() int        { return r.port }

func (r *localRegistry) Auth() engine.RegistryAuth {
	return engine.RegistryAuth{Registry: r.Registry(), Username: secret.New([]byte("starshift")), Password: secret.New([]byte("the credential of the tests"))}
}

func (r *localRegistry) Delivered(context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.delivered++
}

// forwarder stands for the forwarding of the shared connection to one
// server.
type forwarder struct {
	mu       sync.Mutex
	open     map[int]bool
	forwards int
}

func (f *forwarder) Forward(_ context.Context, port int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open[port] = true
	f.forwards++
	return nil
}

func (f *forwarder) CancelForward(_ context.Context, port int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.open, port)
	return nil
}

// counts returns the number of forwardings that were requested and the
// number that are open.
func (f *forwarder) counts() (requested, open int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.forwards, len(f.open)
}

// listening runs the fixed scripts of a server and answers the script
// that reads the listeners of the port of the forwarding itself: a
// listener on 127.0.0.1 while the forwarding is open, and none otherwise.
type listening struct {
	lock.Runner
	forwarder *forwarder
}

func (l listening) Run(ctx context.Context, s script.Script, values []byte) (script.Output, error) {
	if s.Name() != script.ServerListeners().Name() {
		return l.Runner.Run(ctx, s, values)
	}
	if err := ctx.Err(); err != nil {
		return script.Output{}, err
	}
	if _, open := l.forwarder.counts(); open > 0 {
		// 127.0.0.1 as the kernel writes it on a little-endian machine
		// (F-1110).
		return script.Output{Stdout: []byte("starshift listeners 1 0100007F\n")}, nil
	}
	return script.Output{Stdout: []byte("starshift listeners 0\n")}, nil
}

// delivering gives every link of a way to the servers a forwarding and
// returns the forwarding of each server.
func delivering(reach fleet) (fleet, map[string]*forwarder) {
	forwarders := map[string]*forwarder{}
	for name, link := range reach.links {
		f := &forwarder{open: map[int]bool{}}
		link.Runner = listening{Runner: link.Runner, forwarder: f}
		link.Forward = f
		reach.links[name] = link
		forwarders[name] = f
	}
	return reach, forwarders
}

// deliveryWorld returns the world of the tests whose servers find the
// given references in their registry, and hold none of them.
func deliveryWorld(tb testing.TB, references ...string) *world {
	tb.Helper()
	w := newWorld(tb, shop)
	w.publish(references...)
	return w
}

// publish puts images of the tests into the registry of every server.
func (w *world) publish(references ...string) {
	for _, name := range w.names {
		for _, reference := range references {
			w.servers[name].Publish(servedImage(), reference)
		}
	}
}

// deliverOnce runs one deployment of a release whose images the local
// registry delivers, against the servers themselves, and returns its
// result, what it reported and the forwarding of each server.
func (w *world) deliverOnce(run int, release planner.Release, registry *localRegistry) (Result, *recorder, map[string]*forwarder) {
	w.tb.Helper()
	events := &recorder{}
	reach, forwarders := delivering(w.direct())
	request := w.request(run, release, reach, events)
	request.Delivery = registry
	result := Deploy(w.tb.Context(), request)
	w.locksFree(w.tb.Context())
	w.consistent(result)
	return result, events, forwarders
}

// tagsOf returns the stable tags of the image that a server holds under a
// reference. The repository of a tag with the digest of the image, which
// the engine lists as well (F-1114), is no tag.
func (w *world) tagsOf(ctx context.Context, name, reference string) []string {
	w.tb.Helper()
	image, err := w.servers[name].ImageInspect(ctx, reference)
	if err != nil {
		w.tb.Errorf("ImageInspect(%s) on %s: got %v, want the image", reference, name, err)
		return nil
	}
	var tags []string
	for _, held := range image.References {
		if strings.HasPrefix(held, "starshift.invalid/") && !strings.Contains(held, "@") {
			tags = append(tags, held)
		}
	}
	return tags
}

// imagesOf returns the images from which the containers of the project
// on a server were created, each once.
func (w *world) imagesOf(name string) []string {
	w.tb.Helper()
	listed, err := w.servers[name].ContainerList(w.tb.Context(), map[string]string{deploy.LabelProject: "shop"})
	if err != nil {
		w.tb.Fatalf("ContainerList: got %v, want no error", err)
	}
	var images []string
	for _, c := range listed {
		if !slices.Contains(images, c.Image) {
			images = append(images, c.Image)
		}
	}
	slices.Sort(images)
	return images
}

// stepsOf returns the steps that the preflight phase reported for a
// server, in their order.
func (r *recorder) stepsOf(server string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var steps []string
	for _, e := range r.events {
		if started, is := e.(output.StepStarted); is && started.Server == server && started.Phase == output.PhasePreflight {
			steps = append(steps, string(started.Step))
		}
	}
	return strings.Join(steps, " ")
}

// A deployment without a registry: each server pulls the image from the
// local registry through its forwarding, which is cancelled afterwards,
// and gives the image the stable tag of its version; the containers are
// created from the reference of the local registry. A second deployment
// of the same version with another release digest leaves the tag of the
// version on the first image and tags the second with its digest. After
// registry.transfer.port changed, the stable tag has the same form, and a
// rollback to the first release creates its containers without a
// forwarding.
//
// Cases IMG-035-1, IMG-035-2, IMG-035-3, IMG-037-1.
//
// Spec: IMG-032, IMG-034, IMG-035, IMG-037, IMG-042, IMG-043
func TestDeploy_DeliveredImage(t *testing.T) {
	t.Parallel()
	first, second, third := delivered(deliveryPort, "a"), delivered(deliveryPort, "b"), delivered(15060, "c")
	w := deliveryWorld(t, first, second)
	registry := &localRegistry{port: deliveryPort}

	result, events, forwarders := w.deliverOnce(1, w.release(versionOne, manifestOne, first), registry)
	if result.Class != exit.Success {
		t.Fatalf("first deployment: got the exit class %d with %s, want 0", result.Class, codes(result))
	}
	w.settled(result.Release)
	firstRelease := result.Release
	for _, name := range w.names {
		if got := events.stepsOf(name); !strings.Contains(got, "forward verify_forwarding pull_image tag_image") {
			t.Errorf("steps of %s in the preflight phase: got %q, want the forwarding, its verification, the pull and the tag", name, got)
		}
		if requested, open := forwarders[name].counts(); requested != 1 || open != 0 {
			t.Errorf("forwardings of %s: got %d requested and %d open, want one requested and none open", name, requested, open)
		}
		if got := w.tagsOf(t.Context(), name, first); !slices.Equal(got, []string{stableShop + ":" + versionOne}) {
			t.Errorf("stable tags of the image on %s: got %q, want %s:%s", name, got, stableShop, versionOne)
		}
		if got := w.imagesOf(name); !slices.Equal(got, []string{first}) {
			t.Errorf("images of the containers on %s: got %q, want %s", name, got, first)
		}
	}
	if registry.delivered != 1 {
		t.Errorf("end of the delivery reported to the local registry: got %d times, want once", registry.delivered)
	}

	// The same version again, with another release digest.
	result, _, _ = w.deliverOnce(2, w.release(versionOne, manifestTwo, second), registry)
	if result.Class != exit.Success {
		t.Fatalf("second deployment of the version: got the exit class %d with %s, want 0", result.Class, codes(result))
	}
	for _, name := range w.names {
		if got := w.tagsOf(t.Context(), name, first); !slices.Equal(got, []string{stableShop + ":" + versionOne}) {
			t.Errorf("stable tags of the first image on %s after the second deployment: got %q, want %s:%s", name, got, stableShop, versionOne)
		}
		if got, want := w.tagsOf(t.Context(), name, second), stableShop+":sha256-"+strings.Repeat("b", 64); !slices.Equal(got, []string{want}) {
			t.Errorf("stable tags of the second image on %s: got %q, want %s", name, got, want)
		}
	}

	// Another port of the local registry.
	w.publish(third)
	result, _, _ = w.deliverOnce(3, w.release(versionTwo, manifestThree, third), &localRegistry{port: 15060})
	if result.Class != exit.Success {
		t.Fatalf("deployment after the change of the port: got the exit class %d with %s, want 0", result.Class, codes(result))
	}
	for _, name := range w.names {
		if got := w.tagsOf(t.Context(), name, third); !slices.Equal(got, []string{stableShop + ":" + versionTwo}) {
			t.Errorf("stable tags of the third image on %s: got %q, want %s:%s", name, got, stableShop, versionTwo)
		}
	}
	// The rollback has no local registry and no forwarding.
	back, _ := w.rollbackOnce(4, firstRelease, func(request *RollbackRequest) {
		request.Plan.Images[first] = definition.Image{HealthCheck: true, StartPeriod: true}
	})
	if back.Class != exit.Success {
		t.Fatalf("rollback to the first release: got the exit class %d with %s, want 0", back.Class, codes(back))
	}
	for _, name := range w.names {
		if got := w.imagesOf(name); !slices.Equal(got, []string{first}) {
			t.Errorf("images of the containers on %s after the rollback: got %q, want %s", name, got, first)
		}
	}
}

// A server that holds the delivered image without its stable tag, as a
// run that ended after the pull leaves it: the deployment requests no
// forwarding there and gives the image its tag.
//
// Case IMG-035-4.
//
// Spec: IMG-035, IMG-042
func TestDeploy_DeliveredImageWithoutItsTag(t *testing.T) {
	t.Parallel()
	first := delivered(deliveryPort, "a")
	w := deliveryWorld(t, first)
	w.servers[web2].AddImage(servedImage(), first)
	result, events, forwarders := w.deliverOnce(1, w.release(versionOne, manifestOne, first), &localRegistry{port: deliveryPort})
	if result.Class != exit.Success {
		t.Fatalf("deployment: got the exit class %d with %s, want 0", result.Class, codes(result))
	}
	for _, name := range w.names {
		want := 1
		if name == web2 {
			want = 0
		}
		if requested, _ := forwarders[name].counts(); requested != want {
			t.Errorf("forwardings of %s: got %d, want %d", name, requested, want)
		}
		if got := w.tagsOf(t.Context(), name, first); !slices.Equal(got, []string{stableShop + ":" + versionOne}) {
			t.Errorf("stable tags of the image on %s: got %q, want %s:%s", name, got, stableShop, versionOne)
		}
	}
	if steps := events.stepsOf(web2); strings.Contains(steps, "pull_image") || !strings.HasSuffix(steps, "tag_image") {
		t.Errorf("steps of %s in the preflight phase: got %q, want no pull and the tag", web2, steps)
	}
}

// A server on which both stable tags of the delivered image name other
// images, set by another party: the tag is not moved, the preflight phase
// fails on that server, and no service is touched on any server.
//
// Case IMG-035-5.
//
// Spec: IMG-035, IMG-042
func TestDeploy_StableTagsOfOtherImages(t *testing.T) {
	t.Parallel()
	first := delivered(deliveryPort, "a")
	w := deliveryWorld(t, first)
	w.servers[web1].AddImage(servedImage(), stableShop+":"+versionOne)
	w.servers[web1].AddImage(servedImage(), stableShop+":sha256-"+strings.Repeat("a", 64))
	result, _, _ := w.deliverOnce(1, w.release(versionOne, manifestOne, first), &localRegistry{port: deliveryPort})
	if result.Class != exit.Refused || codes(result) != string(exit.ImageDeliveryRefused)+"/4@"+web1 {
		t.Fatalf("deployment: got the exit class %d with %s, want 4 with %s for %s", result.Class, codes(result), exit.ImageDeliveryRefused, web1)
	}
	for _, name := range w.names {
		if got := w.serving(name); got != "" {
			t.Errorf("containers of %s: got %q, want none", name, got)
		}
	}
	if got := w.tagsOf(t.Context(), web1, first); len(got) != 0 {
		t.Errorf("stable tags of the image on %s: got %q, want none", web1, got)
	}
}

// The deployment of a delivered image, interrupted on web1 at the pull
// and at the tag: after every run that succeeds, each server holds the
// image with exactly one stable tag, and running the deployment again
// converges. With the flag -full every kind of interruption is applied at
// every boundary.
//
// Spec: IMG-035, IMG-042, REL-032, STA-011
func TestScenario_DeliveredImage(t *testing.T) {
	t.Parallel()
	first := delivered(deliveryPort, "a")
	s := scenarioIn(func(tb testing.TB) *world {
		tb.Helper()
		return deliveryWorld(tb, first)
	}, func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result {
		reach, _ = delivering(reach)
		request := w.request(attempt, w.release(versionOne, manifestOne, first), reach, events)
		request.take = held.take
		request.Delivery = &localRegistry{port: deliveryPort}
		result := Deploy(ctx, request)
		if result.Class == exit.Success {
			for _, name := range w.names {
				if got := w.tagsOf(context.WithoutCancel(ctx), name, first); !slices.Equal(got, []string{stableShop + ":" + versionOne}) {
					w.tb.Errorf("stable tags of the image on %s after a run that succeeded: got %q, want %s:%s", name, got, stableShop, versionOne)
				}
			}
		}
		return result
	})
	at := func(call fault.Call) bool {
		return call.Server == web1 && (call.Op == "ImagePull" || call.Op == "ImageTag")
	}
	result := run(t, s, part{kinds: []fault.Kind{fault.DeathBefore, fault.DeathAfter, fault.LostAfter}, only: at})
	if ops := boundariesOf(result.Calls, web1); !strings.Contains(ops, "ImagePull ImageInspect ImageInspect ImageTag") {
		t.Errorf("boundaries of %s in the run without an interruption: got %q, want the pull, the look-ups of the image and of the tag of its version, and the tag", web1, ops)
	}
}
