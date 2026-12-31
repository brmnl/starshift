//go:build integration

package switchtest

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// envForm selects the form of the test: "short", 10 switches, or
	// "full", the 100 switches of ING-036. Without it the test is skipped:
	// the measurement lasts minutes, loads the machine and runs on request.
	envForm = "STARSHIFT_SWITCHTEST_FORM"
	// envFamily selects the address family between the clients and the
	// ingress: "ipv4", the default, or "ipv6".
	envFamily = "STARSHIFT_SWITCHTEST_FAMILY"
	// envLatency sets the delay that stands in for the added latency of
	// the arrangement. The default is the 20ms of ING-036.
	envLatency = "STARSHIFT_SWITCHTEST_LATENCY"
	// envMechanism selects the way in which a switch changes the upstream
	// of a route: "reload", the default and the mechanism of the design, or
	// one of the other values that the file mechanism_test.go names. With
	// "module" the ingress runs the image with the switch module, which the
	// variable STARSHIFT_SWITCHTEST_IMAGE can name.
	envMechanism = "STARSHIFT_SWITCHTEST_MECHANISM"

	// warmUp is the time of load before the first change of a period, and
	// coolDown the time of load after the last. The cool-down is longer
	// than the window, so that requests after the window are observed.
	warmUp   = 5 * time.Second
	coolDown = 3 * time.Second
	// drainTimeout is the default drain timeout of ING-032.
	drainTimeout = 30 * time.Second
	// slowShortest and slowLongest bound the duration of a slow response.
	slowShortest = 2 * time.Second
	slowLongest  = 10 * time.Second
	// requestTimeout is the time after which a request without a complete
	// response has failed.
	requestTimeout = slowLongest + 10*time.Second
	// readinessTimeout is the time in which a new application must pass
	// its readiness check.
	readinessTimeout = 30 * time.Second
	// unreadyFor is the time for which the new application of the second
	// negative control is not ready after its start.
	unreadyFor = 3 * time.Second
	// shownFailures is the number of failed requests that the result
	// lists one by one.
	shownFailures = 40

	// releaseB is the release identifier of application B.
	releaseB = "b"
)

// form holds the parameters of a run.
type form struct {
	name     string
	switches int
	// interval is the time from the start of one switch to the next.
	interval time.Duration
	ipv6     bool
	latency  time.Duration
	// mechanism is the way in which a switch changes the upstream.
	mechanism mechanism
}

// readForm reads the parameters of the run from the environment.
func readForm(t *testing.T) form {
	t.Helper()
	f := form{name: "short", switches: 10, interval: 15 * time.Second, latency: 20 * time.Millisecond, mechanism: byReload}
	switch value := os.Getenv(envForm); value {
	case "":
		t.Skipf("the measurement runs on request: set %s to \"short\" or \"full\"", envForm)
	case "short":
	case "full":
		f.name, f.switches, f.interval = "full", 100, 45*time.Second
	default:
		t.Fatalf("%s: got %q, want \"short\" or \"full\"", envForm, value)
	}
	switch value := os.Getenv(envFamily); value {
	case "", "ipv4":
	case "ipv6":
		f.ipv6 = true
	default:
		t.Fatalf("%s: got %q, want \"ipv4\" or \"ipv6\"", envFamily, value)
	}
	if value := os.Getenv(envLatency); value != "" {
		latency, err := time.ParseDuration(value)
		if err != nil || latency < 0 {
			t.Fatalf("%s: got %q, want a duration that is not negative", envLatency, value)
		}
		f.latency = latency
	}
	if value := os.Getenv(envMechanism); value != "" {
		f.mechanism = mechanism(value)
		if !slices.Contains(mechanisms(), f.mechanism) {
			t.Fatalf("%s: got %q, want one of %q", envMechanism, value, mechanisms())
		}
	}
	return f
}

// String describes the form and the machine of the run.
func (f form) String() string {
	family := "IPv4"
	if f.ipv6 {
		family = "IPv6"
	}
	return fmt.Sprintf("form %s: %d switches, one every %s; clients over %s; %s/%s with %d processors, the server on processors %s; "+
		"%s of latency on what the clients write, added in the test process; no HTTP/3",
		f.name, f.switches, f.interval, family, runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), serverCPUs, f.latency)
}

// duration estimates how long the run takes.
func (f form) duration() time.Duration {
	period := warmUp + coolDown + requestTimeout
	return time.Minute + period + time.Duration(f.switches)*f.interval + 3*(period+drainTimeout)
}

// bench is the arrangement: the server with its ingress, application A in
// its current release, and application B.
type bench struct {
	form   form
	server *server
	// current is the release of A that the route points to.
	current string
	// releases is the number of releases of A that were started.
	releases int
	// running holds the applications that were started and not stopped.
	running []string
	// admitted holds the time at which the readiness check of each
	// application passed.
	admitted map[string]time.Time
}

// newBench starts the server and both applications and adds their sites.
// Everything is stopped and removed when the test ends.
func newBench(ctx context.Context, t *testing.T, f form) *bench {
	t.Helper()
	b := &bench{form: f, admitted: map[string]time.Time{}}
	b.server = startServer(ctx, t, f.ipv6, f.mechanism)
	t.Cleanup(func() {
		ctx := context.WithoutCancel(ctx)
		for _, release := range slices.Clone(b.running) {
			if t.Failed() {
				t.Logf("log of application %s:\n%s", release, logTail(ctx, b.server.name+"-"+release))
			}
			if err := b.stop(ctx, release); err != nil {
				t.Errorf("stop application %s: %v", release, err)
			}
		}
	})
	var err error
	if err = b.start(ctx, releaseB, 0); err != nil {
		t.Fatal(err)
	}
	if b.current, err = b.startRelease(ctx, 0); err != nil {
		t.Fatal(err)
	}
	for _, release := range []string{releaseB, b.current} {
		if _, err := b.await(ctx, release); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.activate(ctx, b.current); err != nil {
		t.Fatalf("first sites: %v", err)
	}
	return b
}

// start starts an application.
func (b *bench) start(ctx context.Context, release string, startup time.Duration) error {
	// The application counts as running before its container exists, so
	// that the container of a start that failed half way is removed too.
	b.running = append(b.running, release)
	if err := b.server.startApp(ctx, release, startup); err != nil {
		return fmt.Errorf("start application %s: %w", release, err)
	}
	return nil
}

// startRelease starts the next release of A and returns its identifier.
// The releases alternate between two images, which differ in their name
// only.
func (b *bench) startRelease(ctx context.Context, startup time.Duration) (string, error) {
	release := fmt.Sprintf("a-%03d-image%d", b.releases, b.releases%2+1)
	b.releases++
	return release, b.start(ctx, release, startup)
}

// stop ends an application at once.
func (b *bench) stop(ctx context.Context, release string) error {
	b.running = slices.DeleteFunc(b.running, func(running string) bool { return running == release })
	return b.server.stopApp(ctx, release)
}

// check makes the readiness check of an application from inside the
// ingress container and returns the time at which it passed.
func (b *bench) check(ctx context.Context, release string) (time.Time, error) {
	if err := b.server.probe(ctx, upstreamOf(release)); err != nil {
		return time.Time{}, fmt.Errorf("readiness of %s: %w", release, err)
	}
	passed := time.Now()
	b.admitted[release] = passed
	return passed, nil
}

// await repeats the readiness check of an application until it passes, as
// the readiness timeout of a deployment allows.
func (b *bench) await(ctx context.Context, release string) (time.Time, error) {
	for deadline := time.Now().Add(readinessTimeout); ; {
		passed, err := b.check(ctx, release)
		if err == nil || time.Now().After(deadline) {
			return passed, err
		}
		if !sleep(ctx, 100*time.Millisecond) {
			return passed, context.Cause(ctx)
		}
	}
}

// activate makes the given release of A the upstream of its route, by the
// mechanism of the run, and returns the reported time of the switch.
func (b *bench) activate(ctx context.Context, release string) (time.Time, error) {
	return b.server.change(ctx, []site{
		{name: "a", host: hostA, upstream: upstreamOf(release)},
		{name: "b", host: hostB, upstream: upstreamOf(releaseB)},
	})
}

// replace replaces A as ING-030 states: the new release is started and
// checked, the route is switched, the old release is drained and stopped.
// It returns the times of the switch and the number of requests that were
// still in flight on the old release when the drain ended.
func (b *bench) replace(ctx context.Context) (switchTime, int, error) {
	next, err := b.startRelease(ctx, 0)
	s := switchTime{release: next}
	if err != nil {
		return s, 0, err
	}
	if s.ready, err = b.await(ctx, next); err != nil {
		return s, 0, err
	}
	if s.reported, err = b.activate(ctx, next); err != nil {
		return s, 0, err
	}
	old := b.current
	b.current = next
	left, err := b.server.drain(ctx, "a", upstreamOf(old), drainTimeout)
	return s, left, errors.Join(err, b.stop(ctx, old))
}

// stopFirst is the first negative control: the old release is stopped
// before the new one is started.
func (b *bench) stopFirst(ctx context.Context) (switchTime, error) {
	if err := b.stop(ctx, b.current); err != nil {
		return switchTime{}, err
	}
	next, err := b.startRelease(ctx, 0)
	s := switchTime{release: next}
	if err != nil {
		return s, err
	}
	b.current = next
	if s.ready, err = b.await(ctx, next); err != nil {
		return s, err
	}
	s.reported, err = b.activate(ctx, next)
	return s, err
}

// switchUnready is the second negative control: the switch is made before
// the new release is ready. The new release answers with status 503 until
// it has started.
func (b *bench) switchUnready(ctx context.Context) (switchTime, error) {
	next, err := b.startRelease(ctx, unreadyFor)
	s := switchTime{release: next}
	if err != nil {
		return s, err
	}
	if s.reported, err = b.activate(ctx, next); err != nil {
		return s, err
	}
	// No readiness check passed before the switch.
	s.ready = s.reported
	old := b.current
	b.current = next
	// The arrangement is left with a release that is ready.
	if _, err = b.await(ctx, next); err != nil {
		return s, err
	}
	_, err = b.server.drain(ctx, "a", upstreamOf(old), drainTimeout)
	return s, errors.Join(err, b.stop(ctx, old))
}

// stopUndrained is the third negative control: the old release is stopped
// immediately after the switch, without drain, while slow responses are
// in progress.
func (b *bench) stopUndrained(ctx context.Context) (switchTime, error) {
	next, err := b.startRelease(ctx, 0)
	s := switchTime{release: next}
	if err != nil {
		return s, err
	}
	if s.ready, err = b.await(ctx, next); err != nil {
		return s, err
	}
	if s.reported, err = b.activate(ctx, next); err != nil {
		return s, err
	}
	old := b.current
	b.current = next
	return s, b.stop(ctx, old)
}

// readRecords reads the files in which the applications recorded the
// requests they received. For the identifiers with the given prefix it
// returns the number of times each was received, and the number of
// requests that an application received before its readiness check passed.
func (b *bench) readRecords(prefix string) (map[string]int, int, error) {
	entries, err := os.ReadDir(b.server.records)
	if err != nil {
		return nil, 0, err
	}
	received := map[string]int{}
	early := 0
	for _, entry := range entries {
		admitted, checked := b.admitted[entry.Name()]
		content, err := os.ReadFile(filepath.Join(b.server.records, entry.Name()))
		if err != nil {
			return nil, 0, err
		}
		for line := range strings.Lines(string(content)) {
			at, id, found := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
			if !found || !strings.HasPrefix(id, prefix) {
				continue
			}
			nanoseconds, err := strconv.ParseInt(at, 10, 64)
			if err != nil {
				return nil, 0, fmt.Errorf("record of %s: %w", entry.Name(), err)
			}
			received[id]++
			if !checked || time.Unix(0, nanoseconds).Before(admitted) {
				early++
			}
		}
	}
	return received, early, nil
}

// period puts load on the arrangement, runs the scenario after the warm-up,
// and returns the summary of the load and a list of its failed requests.
func (b *bench) period(ctx context.Context, name string, longLived bool, scenario func(context.Context) ([]switchTime, error)) (summary, string, error) {
	address := netip.AddrPortFrom(b.server.address, 443).String()
	l := startLoad(ctx, name, address, b.form.latency, requestTimeout, b.server.roots, longLived)
	var switches []switchTime
	var err error
	if sleep(ctx, warmUp) {
		switches, err = scenario(ctx)
		sleep(ctx, coolDown)
	}
	l.finish()
	if err == nil {
		err = context.Cause(ctx)
	}
	if err != nil {
		return summary{}, "", err
	}

	// The load has ended, so nothing else reads or writes its results,
	// and the applications have recorded every request they received.
	received, early, err := b.readRecords(name + "-")
	if err != nil {
		return summary{}, "", err
	}
	for i := range l.requests {
		l.requests[i].recorded = received[l.requests[i].id]
	}
	o := other{early: early, streams: len(l.streams), sockets: len(l.refused)}
	notes := append(slices.Clone(l.streams), l.refused...)
	closed := 0
	for _, c := range l.connections {
		if c.regular(switches) {
			closed++
			continue
		}
		o.sockets++
		notes = append(notes, fmt.Sprintf("WebSocket connection ended at %s, close frame %t", c.ended.Format(time.TimeOnly), c.closeFrame))
	}
	sum := summarise(l.requests, switches, o)
	sum.closed = closed
	return sum, listFailures(l.requests, switches, notes), nil
}

// listFailures describes the first failed requests one by one, each with
// the time between the nearest reported time of a switch and its sending.
func listFailures(requests []request, switches []switchTime, notes []string) string {
	slices.SortFunc(requests, func(x, y request) int { return x.sent.Compare(y.sent) })
	var text strings.Builder
	shown := 0
	for _, r := range requests {
		if !r.failed() {
			continue
		}
		if shown++; shown > shownFailures {
			text.WriteString("  further failed requests are not listed\n")
			break
		}
		method := "GET"
		if r.post {
			method = "POST"
		}
		offset, number := time.Duration(0), 0
		for i, s := range switches {
			if d := r.sent.Sub(s.reported); number == 0 || d.Abs() < offset.Abs() {
				offset, number = d, i+1
			}
		}
		fmt.Fprintf(&text, "  %s, %s, %s, sent %s from the reported time of switch %d, written %d times, recorded %d times, %s: %s %s\n",
			r.target, r.kind, method, offset.Round(time.Millisecond), number, r.attempts, r.recorded, classify(r, switches), r.cause(), r.detail)
	}
	for _, note := range notes {
		text.WriteString("  " + note + "\n")
	}
	return text.String()
}

// Spec: ING-036
func TestTrafficSwitch(t *testing.T) {
	f := readForm(t)
	if deadline, limited := t.Deadline(); limited && time.Until(deadline) < f.duration() {
		t.Fatalf("time until the deadline of the test: got %s, want %s or more; set -timeout", time.Until(deadline).Round(time.Second), f.duration())
	}
	// An interrupt ends the test in order, so that its containers and
	// networks are removed.
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt)
	defer stop()
	b := newBench(ctx, t, f)

	loadBefore := machineLoad()
	measured, failures, err := b.period(ctx, "m", true, func(ctx context.Context) ([]switchTime, error) {
		var switches []switchTime
		start := time.Now()
		for i := range f.switches {
			if !sleep(ctx, time.Until(start.Add(time.Duration(i)*f.interval))) {
				return switches, context.Cause(ctx)
			}
			began := time.Now()
			s, left, err := b.replace(ctx)
			if err != nil {
				return switches, fmt.Errorf("switch %d: %w", i+1, err)
			}
			switches = append(switches, s)
			t.Logf("switch %d to %s: reported %s after the readiness check, old release stopped %s after the start, %d requests in flight at the end of the drain",
				i+1, s.release, s.reported.Sub(s.ready).Round(time.Millisecond), time.Since(began).Round(time.Millisecond), left)
		}
		return switches, nil
	})
	if err != nil {
		t.Fatalf("measurement: %v", err)
	}
	var result strings.Builder
	fmt.Fprintf(&result, "traffic switch by %s, with %s\n%s\nload of the machine over 1, 5 and 15 minutes: %s before the measurement, %s after it\n%s%s",
		f.mechanism, b.server.describeImage(ctx), f, loadBefore, machineLoad(), measured.table(), failures)

	controls := []struct {
		name string
		run  func(context.Context) (switchTime, error)
	}{
		{name: "old_release_stopped_before_the_new_one_is_started", run: b.stopFirst},
		{name: "switch_before_the_new_release_is_ready", run: b.switchUnready},
		{name: "old_release_stopped_without_drain", run: b.stopUndrained},
	}
	for i, control := range controls {
		t.Run(control.name, func(t *testing.T) {
			s, _, err := b.period(ctx, fmt.Sprintf("c%d", i+1), false, func(ctx context.Context) ([]switchTime, error) {
				s, err := control.run(ctx)
				return []switchTime{s}, err
			})
			if err != nil {
				t.Fatalf("negative control: %v", err)
			}
			sum := s.total()
			fmt.Fprintf(&result, "negative control %d, %s: %d requests sent, %d failed (%d passed to an upstream, %d not recorded outside the window, %d before an upstream), %d received before readiness, %d answered by an old release after the switch\n",
				i+1, control.name, sum.sent, sum.failed, sum.passed, sum.outside, sum.before, s.other.early, s.other.stale)
			// The harness is valid only if each negative control
			// records at least one failure.
			if got := s.failures(); got == 0 {
				t.Errorf("failures that the negative control recorded: got 0, want at least 1")
			}
		})
	}
	t.Logf("\n%s", result.String())

	// A request that failed before it reached an upstream does not fail
	// the test: its number is the measured value of the result.
	t.Logf("measured value: %d requests failed before they reached an upstream, in %d switches", measured.total().before, f.switches)
	if got := measured.total().sent; got == 0 {
		t.Errorf("requests sent: got 0, want more")
	}
	if got := measured.passedToUpstream(); got != 0 {
		t.Errorf("failed requests that were passed to an upstream: got %d, want 0", got)
	}
	if got := measured.other.total(); got != 0 {
		t.Errorf("other failures: got %d, want 0", got)
	}
	if f.mechanism == byModule {
		// A traffic switch by the module changes no configuration: every
		// failed request fails the test, and so does every WebSocket
		// connection of B that is closed (ING-036).
		if got := measured.total().failed; got != 0 {
			t.Errorf("failed requests in %d switches: got %d, want 0", f.switches, got)
		}
		if got := measured.closed; got != 0 {
			t.Errorf("WebSocket connections of B that were closed in %d switches: got %d, want 0", f.switches, got)
		}
	}
}

// machineLoad returns the load averages of the machine over 1, 5 and 15
// minutes, so that a run beside other work can be recognised. The harness
// reports the value and asserts nothing on it.
func machineLoad() string {
	content, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return "unknown"
	}
	fields := strings.Fields(string(content))
	if len(fields) < 3 {
		return "unknown"
	}
	return strings.Join(fields[:3], " ")
}
